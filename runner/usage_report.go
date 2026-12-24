package runner

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/runner/transcriptproto"
)

// What a task used, reported to the server for its listings (issue 4da8d0ab,
// docs/superpowers/specs/2026-12-23-task-token-usage-design.md, stage 2):
// read when the server says a turn ended and when a run ends, never on a
// timer, each read going on from where the one before stopped.

// usageSettle is how long after a turn's end its transcript is read: the
// agent reports the end from a hook, which may run before its last record is
// on disk. A variable for tests.
var usageSettle = 2 * time.Second

// usageReadTimeout bounds one read, from when its turn came: reads of tasks
// that end together wait for each other, and none is given up for that.
const usageReadTimeout = 20 * time.Second

// usageEndedKept is how many ended tasks keep their last reading, the latest
// ones: it is sent again on a new connection (the first may have been lost with
// the old one), and a resume here reads on from it.
const usageEndedKept = 32

// usageReports is a runner process's usage reading, one task at a time. It
// lives in the TaskRegistry, above the connection: what was read is sent again
// to a server that has not seen it.
type usageReports struct {
	mu    sync.Mutex
	tasks map[string]*usageTrack
	// reading lets one helper run at a time, whatever number of turns end
	// together.
	reading sync.Mutex
	ends    int // runs ended so far, the order of usageTrack.ended
}

// usageTrack is one task's.
type usageTrack struct {
	id        protocol.TaskID
	dir       string
	shared    bool
	stores    func() []transcriptproto.Store // asked at each read: the profiles can be reread
	helper    string                         // Session.TranscriptHelper, resolved at each read
	env       []string
	state     json.RawMessage      // the helper's, passed back unread
	rows      []protocol.TaskUsage // the last reading, one per agent
	unsent    bool                 // rows has not left this runner on the current connection
	runs      int                  // of this task alive here
	ended     int                  // which end its last one was (usageReports.ends)
	scheduled bool                 // a turn's read is waiting out usageSettle
	lastErr   string               // logged once
}

// startUsage begins a run of the task in dir.
func (s *Session) startUsage(id protocol.TaskID, repo string, noWorktree bool) {
	u := &s.reg.usage
	key := hex.EncodeToString(id.Id[:])
	dir := repo
	if !noWorktree {
		dir = filepath.Join(repo, ".harness-worktrees", key)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	t := u.tasks[key]
	if t == nil {
		t = &usageTrack{id: id}
		if u.tasks == nil {
			u.tasks = map[string]*usageTrack{}
		}
		u.tasks[key] = t
	}
	if t.dir != dir {
		t.state = nil
	}
	t.dir, t.shared = dir, noWorktree
	// Not s: it is one connection's, and this outlives it.
	now, reg := s.profileSource(), s.reg
	t.stores = func() []transcriptproto.Store { return withLaunched(now(), reg, key).TranscriptStores() }
	t.helper, t.env = s.TranscriptHelper, s.transcriptEnv
	t.runs++
}

// endUsage reads what the task used once more, after a run of it ended, and
// reports it. TaskFinished has been sent: the server takes this for an ended
// task from the runner that ran it.
func (s *Session) endUsage(ctx context.Context, id protocol.TaskID) {
	key := hex.EncodeToString(id.Id[:])
	u := &s.reg.usage
	u.mu.Lock()
	t := u.tasks[key]
	if t == nil {
		u.mu.Unlock()
		return
	}
	t.runs--
	u.ends++
	t.ended = u.ends
	u.mu.Unlock()
	s.reg.readUsage(s.taskRootCtx(ctx), key, s.logger())
}

// handleSampleUsage answers a server's sample_usage: the task's turn ended.
func (s *Session) handleSampleUsage(ctx context.Context, req *protocol.SampleUsageRequest) {
	key := hex.EncodeToString(req.TaskId.Id[:])
	u := &s.registry().usage
	u.mu.Lock()
	t := u.tasks[key]
	if t == nil || t.runs <= 0 || t.scheduled {
		u.mu.Unlock()
		return
	}
	t.scheduled = true
	u.mu.Unlock()
	timer := time.NewTimer(usageSettle)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
	// Cleared before the read, so a turn that ends during it is read too.
	u.mu.Lock()
	t.scheduled = false
	u.mu.Unlock()
	if ctx.Err() == nil {
		s.reg.readUsage(ctx, key, s.logger())
	}
}

// readUsage reads one task's transcripts on from the last read, and sends
// what they add up to. When that fails, or the runner is stopping, the last
// reading is sent again as incomplete: the task used more than it says.
func (r *TaskRegistry) readUsage(ctx context.Context, key string, log *slog.Logger) {
	u := &r.usage
	u.reading.Lock()
	defer u.reading.Unlock()
	stopping := ctx.Err() != nil // every live task would log it at each stop
	ctx, cancel := context.WithTimeout(ctx, usageReadTimeout)
	defer cancel()
	u.mu.Lock()
	t := u.tasks[key]
	if t == nil {
		u.mu.Unlock()
		return
	}
	req := transcriptproto.Request{Op: transcriptproto.OpUsage, Dir: t.dir, State: t.state}
	id, shared, helper, env, stores := t.id, t.shared, t.helper, t.env, t.stores
	u.mu.Unlock()
	req.Stores = stores()

	var rows []protocol.TaskUsage
	state := req.State
	var err error
	if shared {
		// Its sessions cannot be told from other work's: say that instead.
		rows = []protocol.TaskUsage{{TaskId: id, Status: protocol.TaskUsageStatus_SharedDirectory, ReadAt: uint64(time.Now().UnixNano())}}
	} else if len(req.Stores) > 0 && r.usageWanted() {
		rows, state, err = askTaskUsage(ctx, id, helper, env, req)
	}

	u.mu.Lock()
	if err != nil {
		if msg := err.Error(); msg != t.lastErr && !stopping {
			t.lastErr = msg
			log.Warn("token usage not read", "task_id", key, "err", err)
		}
		for i := range t.rows {
			t.rows[i].SetIncomplete(true)
			t.unsent = true
		}
	} else {
		t.lastErr = ""
		t.state = state
		if len(rows) > 0 {
			t.rows, t.unsent = rows, true
		}
	}
	u.mu.Unlock()
	r.sendUsage(key, log)
}

// usageWanted is false toward a server from before task_usage: nothing is
// read for it. Without an answered connection it is true, so that what a run
// used is kept for the next one.
func (r *TaskRegistry) usageWanted() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.readsTaskUsage || r.sender == nil || r.sender != r.answered
}

// askTaskUsage has the transcript helper sum the directory's sessions, and
// adds them up per agent; no rows when there is no session.
func askTaskUsage(ctx context.Context, id protocol.TaskID, helper string, env []string, req transcriptproto.Request) ([]protocol.TaskUsage, json.RawMessage, error) {
	path, err := ResolveTranscriptHelper(helper)
	if err != nil {
		return nil, nil, err
	}
	readAt := uint64(time.Now().UnixNano())
	resp, body, err := askTranscriptHelper(ctx, path, env, req)
	if body != nil {
		body.Close()
	}
	if err != nil {
		return nil, nil, err
	}
	if resp.Status == transcriptproto.StatusNoSuchSession {
		return nil, req.State, nil // no agent here wrote one (bash, a turn not recorded yet)
	}
	if resp.Status != transcriptproto.StatusOK || resp.Usage == nil {
		return nil, nil, &usageRefused{status: resp.Status, message: resp.Message}
	}
	return taskUsageRows(id, resp.Usage, readAt), resp.Usage.State, nil
}

// usageRefused is a helper's answer that is not a reading.
type usageRefused struct {
	status  transcriptproto.Status
	message string
}

func (e *usageRefused) Error() string {
	return "transcript helper: " + string(e.status) + ": " + e.message
}

// taskUsageRows adds a reading's sessions up per agent.
func taskUsageRows(id protocol.TaskID, u *transcriptproto.Usage, readAt uint64) []protocol.TaskUsage {
	by := map[string][]transcriptproto.UsageSession{}
	var agents []string
	for _, s := range u.Sessions {
		if _, ok := by[s.Agent]; !ok {
			agents = append(agents, s.Agent)
		}
		by[s.Agent] = append(by[s.Agent], s)
	}
	slices.Sort(agents)
	rows := make([]protocol.TaskUsage, 0, len(agents))
	for _, a := range agents {
		sum := sumUsage(by[a], u.Incomplete)
		row := protocol.TaskUsage{TaskId: id, Status: protocol.TaskUsageStatus_AgentUnsupported, ReadAt: readAt}
		if !row.SetAgent([]byte(a)) {
			continue // a store's name; past 255 bytes there is none
		}
		if sum.measured {
			row.Status = protocol.TaskUsageStatus_Measured
			row.Total, row.Subagents, row.Cost = wireTokens(sum.total), wireTokens(sum.subagents), sum.cost
		}
		row.SetIncomplete(sum.incomplete)
		rows = append(rows, row)
	}
	return rows
}

// sendUsage sends the task's last reading if it has not left on this
// connection, toward a server that reads it. A task that has no run left is
// forgotten once it has, but for the last usageEndedKept.
func (r *TaskRegistry) sendUsage(key string, log *slog.Logger) {
	r.mu.Lock()
	reads, sender, answered := r.readsTaskUsage, r.sender, r.sender != nil && r.sender == r.answered
	r.mu.Unlock()
	u := &r.usage
	u.mu.Lock()
	defer u.mu.Unlock()
	t := u.tasks[key]
	if t == nil {
		return
	}
	if t.unsent && reads && sender != nil {
		t.unsent = false
		for _, row := range t.rows {
			m := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_TaskUsage}
			m.SetTaskUsage(row)
			if err := sender.Send(m.MustAppend([]byte{byte(appwire.AppKind_RunnerControl)})); err != nil {
				log.Warn("token usage not sent", "task_id", key, "err", err)
				t.unsent = true
				break
			}
		}
	}
	if answered && !reads {
		t.unsent = false // a server from before this message: nothing to keep it for
	}
	u.forgetLocked()
}

func (u *usageReports) forgetLocked() {
	var ended []string // sent, and no run alive
	for key, t := range u.tasks {
		if t.runs > 0 || t.unsent {
			continue
		}
		if len(t.rows) == 0 {
			delete(u.tasks, key)
			continue
		}
		ended = append(ended, key)
	}
	if over := len(ended) - usageEndedKept; over > 0 {
		slices.SortFunc(ended, func(a, b string) int { return u.tasks[a].ended - u.tasks[b].ended })
		for _, key := range ended[:over] {
			delete(u.tasks, key)
		}
	}
}

// resendUsage sends every task's last reading on a new connection: its server
// may be a new process, which has not seen them.
func (r *TaskRegistry) resendUsage(log *slog.Logger) {
	u := &r.usage
	u.mu.Lock()
	keys := make([]string, 0, len(u.tasks))
	for key, t := range u.tasks {
		t.unsent = t.unsent || len(t.rows) > 0
		keys = append(keys, key)
	}
	u.mu.Unlock()
	slices.Sort(keys)
	for _, key := range keys {
		r.sendUsage(key, log)
	}
}
