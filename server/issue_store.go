package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/datadir"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// The issue store (docs/superpowers/specs/2026-12-09-issue-tracker-design.md,
// D4): the server-kept list of issues, persisted as <data-dir>/issues.json,
// rewritten whole and atomically (writeFileAtomic, as schedules.json is) and not
// in the WAL. Its shape follows ScheduleStore on purpose: Load refuses a file
// it cannot read, Update rolls memory back when the save fails, and what is
// persisted is a file-only DTO with the states stored by name.
//
// What the file never holds is a grant: the started task's authority is
// computed at decide time and lives in memory only (D20), so a crash before
// the task exists loses the start, not a stored authority.

const (
	issueFileVersion = 1
	// issueMax is how many issues the live list keeps (D24). A bound on the
	// whole-file rewrite each change makes, counted in issues: the worst case
	// under D11 is about 50 KB an issue (50 MB at the cap), while the issues a
	// watcher and its workers filed measured about 4 KB each as `issue show`
	// prints them (about 4 MB at the cap). It was 200 until 2026-12-20: a list
	// full of OPEN issues, which the archive cannot move, refused every filer,
	// not the one that filled it (operator, 2026-12-20).
	issueMax = 1000
	// issueHistoryMax is how many history entries an issue keeps (D10).
	issueHistoryMax = 50
	// The archive (docs/superpowers/specs/2026-12-16-issue-archive-design.md):
	// closed issues moved out of the live list into issues-archive.json, which
	// the live cap does not count. issueArchiveMax bounds that file (A5), and
	// issueArchiveAfter is how long an issue stays closed before the server
	// archives it by itself (A2).
	issueArchiveFileVersion = 1
	issueArchiveMax         = 5000
	issueArchiveAfter       = 7 * 24 * time.Hour
	issueArchiveFileName    = "issues-archive.json"
)

var (
	ErrIssueNotFound = errors.New("no such issue")
	ErrIssueFull     = errors.New("the server holds its maximum number of issues")
	// ErrIssueArchiveFull is Archive's answer when the archive holds
	// issueArchiveMax issues.
	ErrIssueArchiveFull = errors.New("the archive holds its maximum number of issues")
	// ErrIssueNotArchivable is Archive's answer for an issue that is not closed.
	ErrIssueNotArchivable = errors.New("only a closed issue can be archived")
)

// ErrIssueKeyExists is Add's answer for a key already taken (D9); ID is the
// issue that holds it.
type ErrIssueKeyExists struct{ ID string }

func (e *ErrIssueKeyExists) Error() string { return "an issue with that key exists: " + e.ID }

// Issue is one server-kept issue.
type Issue struct {
	ID    string // 32 hex
	Key   string // optional dedupe key, unique across the store, never changed
	Title string
	Body  string
	// Filer is the filing task's hex id, "" = the operator. Clients cannot set it.
	Filer       string
	Repo, Agent string
	// AgentArgs are the issue's own agent args: a decision that names none
	// runs the issue's agent with them (a decision naming another agent does
	// not). nil = none, which is also what a file written before the field reads as.
	AgentArgs   []string
	State       protocol.IssueState
	CloseReason protocol.IssueCloseReason
	Proposals   []IssueProposal
	Decision    *IssueDecision
	TaskIDs     []string // every task a decision started or resumed, oldest first
	// TaskRuns is the run each TaskIDs entry started, index for index: 1 for a
	// task a decision created, the task's next run for one it resumed
	// (Amendment 4). Shorter than TaskIDs only in a file written before it
	// existed; a missing entry is 1. Read through runOf, written through
	// pushTask / popTask.
	TaskRuns  []uint32
	CreatedAt time.Time
	EditedAt  time.Time
	History   []IssueHistoryEntry // oldest first, len <= issueHistoryMax
}

// newestRun is the run the issue's newest task entry started, 0 when it has none.
func (i *Issue) newestRun() uint32 {
	if len(i.TaskIDs) == 0 {
		return 0
	}
	return i.runOf(len(i.TaskIDs) - 1)
}

func (i *Issue) runOf(n int) uint32 {
	if n < len(i.TaskRuns) && i.TaskRuns[n] != 0 {
		return i.TaskRuns[n]
	}
	return 1
}

// pushTask appends a task entry and the run it starts.
func (i *Issue) pushTask(taskID string, run uint32) {
	for len(i.TaskRuns) < len(i.TaskIDs) {
		i.TaskRuns = append(i.TaskRuns, 1)
	}
	i.TaskIDs = append(i.TaskIDs, taskID)
	i.TaskRuns = append(i.TaskRuns[:len(i.TaskIDs)-1], run)
}

// popTask removes the newest task entry: a start that did not happen.
func (i *Issue) popTask() {
	n := len(i.TaskIDs) - 1
	if n < 0 {
		return
	}
	i.TaskIDs = i.TaskIDs[:n]
	if len(i.TaskRuns) > n {
		i.TaskRuns = i.TaskRuns[:n]
	}
}

// runningFor reports whether i is running run `run` of taskID: state running,
// taskID its newest entry, and that entry's run the one asked about. Run 0 is
// unknown (an event built when the task was already gone from the store, which
// nothing can have resumed since) and matches whichever run the issue started.
func (i *Issue) runningFor(taskID string, run uint32) bool {
	return i.State == protocol.IssueState_Running && i.newestFor(taskID, run)
}

func (i *Issue) newestFor(taskID string, run uint32) bool {
	return len(i.TaskIDs) > 0 && i.TaskIDs[len(i.TaskIDs)-1] == taskID && (run == 0 || i.newestRun() == run)
}

// IssueProposal is one approach on an issue; By is the proposing task's hex id,
// "" = the operator.
type IssueProposal struct {
	Text     string
	ByCaller protocol.Caller
	By       string
}

// IssueDecision is the operator's answer. Proposal is an index into
// Issue.Proposals, -1 = none (free text only). Deliver is what the started task
// delivers (issue_deliver.go); a drop's, and a decision stored before the field
// existed, is none. Agent and AgentArgs are what the decision's run was started
// with: the decide's --agent, else the issue's, else a resumed task's recorded
// profile, and the decide's --agent-arg list; both empty for a drop.
type IssueDecision struct {
	Proposal  int
	Text      string
	Deliver   protocol.IssueDeliver
	ByCaller  protocol.Caller
	By        string
	At        time.Time
	Agent     string
	AgentArgs []string
}

// IssueHistoryEntry is one line of an issue's own history (D10). Agent and
// AgentArgs are set on a `decided` entry that started or resumed a task (the
// decision's), so a reopened issue's earlier decisions still say what ran.
type IssueHistoryEntry struct {
	Kind      protocol.IssueHistoryKind
	At        time.Time
	ByCaller  protocol.Caller
	By        string
	TaskID    string // the task the entry is about, "" = none
	Message   string
	Agent     string
	AgentArgs []string
}

// edited stamps EditedAt, always later than the last one. A decision names the
// EditedAt it read (IssueDecide.seen_edited_at) and is refused when the issue
// has another, so two edits must not share one: they would when the clock has
// not moved between them (it advances in steps of up to 15.6 ms on Windows) or
// was set back.
func (i *Issue) edited(now time.Time) {
	if now.UnixNano() <= i.EditedAt.UnixNano() { // the wall clock: what the wire carries
		now = i.EditedAt.Add(time.Nanosecond)
	}
	i.EditedAt = now
}

func (i *Issue) appendHistory(e IssueHistoryEntry) {
	i.History = append(i.History, e)
	if n := len(i.History) - issueHistoryMax; n > 0 {
		i.History = append([]IssueHistoryEntry(nil), i.History[n:]...)
	}
}

// IssueVerb names what a caller asks of an issue, for issueAllows.
type IssueVerb int

const (
	issueVerbEdit IssueVerb = iota + 1
	issueVerbPropose
	issueVerbDecide
	issueVerbClose
	issueVerbReopen
	issueVerbRm
)

// issueAllows is the one rule for which verb applies to which state (D5): edit,
// propose, decide and close need open; reopen and rm need closed; a running
// issue allows nothing — stopping it is cancelling its task, which closes it.
func issueAllows(from protocol.IssueState, v IssueVerb) bool {
	switch v {
	case issueVerbEdit, issueVerbPropose, issueVerbDecide, issueVerbClose:
		return from == protocol.IssueState_Open
	case issueVerbReopen, issueVerbRm:
		return from == protocol.IssueState_Closed
	}
	return false
}

func newIssueID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("crypto/rand.Read failed: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

// IssueStore is the set of issues, persisted as <data-dir>/issues.json, and
// beside it the archive <data-dir>/issues-archive.json (closed issues, see
// Archive). An id is in one of the two sets; a key is unique across both.
type IssueStore struct {
	mu   sync.Mutex
	path string // "" = memory only
	m    map[string]Issue
	// arch is the archive; archPath is its file, "" when path is.
	arch     map[string]Issue
	archPath string
	// writeFn writes the file; tests replace it to inject a failed save.
	writeFn func(path string, data []byte) error
	now     func() time.Time
}

// LoadIssueStore reads path (absent = empty). A file that does not parse, has
// another version, or names a state it does not know is an error: starting empty
// would drop every issue silently.
func LoadIssueStore(path string) (*IssueStore, error) {
	st := &IssueStore{path: path, m: map[string]Issue{}, arch: map[string]Issue{}, writeFn: writeFileAtomic, now: time.Now}
	if path == "" {
		return st, nil
	}
	st.archPath = filepath.Join(filepath.Dir(path), issueArchiveFileName)
	if err := st.loadArchive(); err != nil {
		return nil, err
	}
	data, err := datadir.At(path).ReadFile()
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, fmt.Errorf("issues %s: %w", path, err)
	}
	var f issueFileJSON
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("issues %s: %w", path, err)
	}
	if f.Version != issueFileVersion {
		return nil, fmt.Errorf("issues %s: version %d is not supported (this server reads version %d)", path, f.Version, issueFileVersion)
	}
	for _, j := range f.Issues {
		i, err := j.issue()
		if err != nil {
			return nil, fmt.Errorf("issues %s: issue %q: %w", path, j.ID, err)
		}
		st.m[i.ID] = i
	}
	// An id in both files is a move a crash cut between its two writes. The
	// archive is written first on a move to it and the live file first on a move
	// back, so the archived copy is always whole: keep it (a move back that was
	// cut is lost and asked for again, nothing else).
	for id := range st.arch {
		delete(st.m, id)
	}
	return st, nil
}

// loadArchive reads the archive file (absent = empty), refusing one it cannot
// read for the reason Load refuses issues.json.
func (st *IssueStore) loadArchive() error {
	data, err := datadir.At(st.archPath).ReadFile()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("issue archive %s: %w", st.archPath, err)
	}
	var f issueFileJSON
	if err := json.Unmarshal(data, &f); err != nil {
		return fmt.Errorf("issue archive %s: %w", st.archPath, err)
	}
	if f.Version != issueArchiveFileVersion {
		return fmt.Errorf("issue archive %s: version %d is not supported (this server reads version %d)", st.archPath, f.Version, issueArchiveFileVersion)
	}
	for _, j := range f.Issues {
		i, err := j.issue()
		if err != nil {
			return fmt.Errorf("issue archive %s: issue %q: %w", st.archPath, j.ID, err)
		}
		st.arch[i.ID] = i
	}
	return nil
}

func (st *IssueStore) Get(id string) (Issue, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	i, ok := st.m[id]
	return i.clone(), ok
}

// ByKey is the issue holding key, if any.
func (st *IssueStore) ByKey(key string) (Issue, bool) {
	if key == "" {
		return Issue{}, false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if i, ok := st.keyedLocked(key); ok {
		return i.clone(), true
	}
	return Issue{}, false
}

// keyedLocked is the issue holding key in the live list or the archive: an
// archived issue's key still answers `exists` (A7), or a watcher would file the
// same finding again the day after it was archived.
func (st *IssueStore) keyedLocked(key string) (Issue, bool) {
	for _, set := range []map[string]Issue{st.m, st.arch} {
		for _, i := range set {
			if i.Key == key {
				return i, true
			}
		}
	}
	return Issue{}, false
}

// List returns every issue, oldest created first.
func (st *IssueStore) List() []Issue {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.listLocked()
}

func (st *IssueStore) listLocked() []Issue {
	out := make([]Issue, 0, len(st.m))
	for _, i := range st.m {
		out = append(out, i.clone())
	}
	sort.Slice(out, func(a, b int) bool {
		if !out[a].CreatedAt.Equal(out[b].CreatedAt) {
			return out[a].CreatedAt.Before(out[b].CreatedAt)
		}
		return out[a].ID < out[b].ID
	})
	return out
}

// Add files i: it assigns the id and the times when they are empty and saves.
// A key that is taken answers *ErrIssueKeyExists (checked before the cap, so a
// watcher re-filing at the cap is told "exists", not "full"); a full store
// answers ErrIssueFull. A failed save leaves the store as it was.
func (st *IssueStore) Add(i Issue) (Issue, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if i.Key != "" {
		if o, ok := st.keyedLocked(i.Key); ok {
			return Issue{}, &ErrIssueKeyExists{ID: o.ID}
		}
	}
	if len(st.m) >= issueMax {
		// Make room the way the sweep would, before refusing: closed issues
		// already past their week.
		st.archiveDueLocked(st.now())
	}
	if len(st.m) >= issueMax {
		return Issue{}, ErrIssueFull
	}
	if i.ID == "" {
		i.ID = newIssueID()
	}
	if i.CreatedAt.IsZero() {
		i.CreatedAt = st.now().UTC()
	}
	if i.EditedAt.IsZero() {
		i.EditedAt = i.CreatedAt
	}
	st.m[i.ID] = i.clone()
	if err := st.saveLocked(); err != nil {
		delete(st.m, i.ID)
		return Issue{}, err
	}
	return i.clone(), nil
}

// Update runs f on the issue under the lock, then saves. An error from f, or
// from the save, leaves the stored issue unchanged. f may change neither the id
// nor the key (key uniqueness is the store's), and must not call a store method.
func (st *IssueStore) Update(id string, f func(*Issue) error) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	prev, ok := st.m[id]
	if !ok {
		return ErrIssueNotFound
	}
	cur := prev.clone()
	if err := f(&cur); err != nil {
		return err
	}
	if cur.ID != id {
		return errors.New("issue update changed the id")
	}
	if cur.Key != prev.Key {
		return errors.New("issue update changed the key")
	}
	st.m[id] = cur
	if err := st.saveLocked(); err != nil {
		st.m[id] = prev
		return err
	}
	return nil
}

// UpdateAny is Update for an issue in the live list or the archive: a landing is
// often reported after the week that archives a closed issue. An archived issue
// stays archived, so f must not reopen it.
func (st *IssueStore) UpdateAny(id string, f func(*Issue) error) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	set, save := st.m, st.saveLocked
	prev, ok := set[id]
	if !ok {
		set, save = st.arch, st.saveArchiveLocked
		if prev, ok = set[id]; !ok {
			return ErrIssueNotFound
		}
	}
	cur := prev.clone()
	if err := f(&cur); err != nil {
		return err
	}
	set[id] = cur
	if err := save(); err != nil {
		set[id] = prev
		return err
	}
	return nil
}

// UpdateRunningFor runs f on the issue that is running run `run` of task
// taskID (state running, taskID its newest task, started at that run), then
// saves when f reports a change; a failed save restores the issue. It returns
// the issue's id, "" when none matches. Like Update, f runs under the store
// lock and must not call a store method.
func (st *IssueStore) UpdateRunningFor(taskID string, run uint32, f func(*Issue) bool) (id string, err error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for k, i := range st.m {
		if i.runningFor(taskID, run) {
			id = k
			break
		}
	}
	if id == "" {
		return "", nil
	}
	prev := st.m[id]
	cur := prev.clone()
	if !f(&cur) {
		return id, nil
	}
	st.m[id] = cur
	if err := st.saveLocked(); err != nil {
		st.m[id] = prev
		return id, err
	}
	return id, nil
}

// UpdateCancelledFor is UpdateRunningFor for an issue already closed as
// task_cancelled whose newest task is taskID at run `run`: the one place a
// closed issue's reason may change, when the run the issue started reports its
// real outcome.
func (st *IssueStore) UpdateCancelledFor(taskID string, run uint32, f func(*Issue) bool) (id string, err error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for k, i := range st.m {
		if i.State == protocol.IssueState_Closed && i.CloseReason == protocol.IssueCloseReason_TaskCancelled && i.newestFor(taskID, run) {
			id = k
			break
		}
	}
	if id == "" {
		return "", nil
	}
	prev := st.m[id]
	cur := prev.clone()
	if !f(&cur) {
		return id, nil
	}
	st.m[id] = cur
	if err := st.saveLocked(); err != nil {
		st.m[id] = prev
		return id, err
	}
	return id, nil
}

// RemoveIf deletes the issue when ok holds for it as it stands under the lock,
// then saves; a failed save restores it. removed is false when ok refused.
func (st *IssueStore) RemoveIf(id string, ok func(Issue) bool) (removed bool, err error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	prev, found := st.m[id]
	if !found {
		return false, ErrIssueNotFound
	}
	if !ok(prev.clone()) {
		return false, nil
	}
	delete(st.m, id)
	if err := st.saveLocked(); err != nil {
		st.m[id] = prev
		return false, err
	}
	return true, nil
}

// IssueOfTask is the issue that started or resumed task id. Since a decision
// can resume an ended task (Amendment 4), one task may be in several issues'
// TaskIDs: see TaskIssueIDs for which one names it.
func (st *IssueStore) IssueOfTask(taskID string) (string, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	id, ok := st.taskIssueIDsLocked()[taskID]
	return id, ok
}

// TaskIssueIDs maps every task an issue started or resumed to that issue's id,
// for the task listing's issue column. A task in several issues maps to the
// one whose newest entry it is, and among those to the one whose decision
// started or resumed it last (the time of its newest `started` entry for the
// task; the issue's creation time when its history no longer holds one). Among
// issues that name the task but are not newest for it, the one created last.
//
// Creation order alone picked the wrong issue: a task resumed for an older
// issue than one it had served before kept naming the younger one, so the
// worker could not show the issue it had just been resumed for (2026-12-14).
func (st *IssueStore) TaskIssueIDs() map[string]string {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.taskIssueIDsLocked()
}

func (st *IssueStore) taskIssueIDsLocked() map[string]string {
	type pick struct {
		id     string
		newest bool
		at     time.Time
	}
	best := map[string]pick{}
	for _, i := range st.listAllLocked() { // oldest created first: a later issue wins a tie
		for n, t := range i.TaskIDs {
			c := pick{id: i.ID, newest: n == len(i.TaskIDs)-1, at: i.CreatedAt}
			if c.newest {
				for _, h := range i.History {
					if h.Kind == protocol.IssueHistoryKind_Started && h.TaskID == t && h.At.After(c.at) {
						c.at = h.At
					}
				}
			}
			if cur, ok := best[t]; ok {
				if cur.newest && !c.newest {
					continue
				}
				if cur.newest == c.newest && c.at.Before(cur.at) {
					continue
				}
			}
			best[t] = c
		}
	}
	out := make(map[string]string, len(best))
	for t, c := range best {
		out[t] = c.id
	}
	return out
}

// Remove deletes the issue and saves; a failed save restores it.
func (st *IssueStore) Remove(id string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	prev, ok := st.m[id]
	if !ok {
		return ErrIssueNotFound
	}
	delete(st.m, id)
	if err := st.saveLocked(); err != nil {
		st.m[id] = prev
		return err
	}
	return nil
}

// listAllLocked is the live list and the archive together, oldest created first.
func (st *IssueStore) listAllLocked() []Issue {
	out := st.listLocked()
	for _, i := range st.arch {
		out = append(out, i.clone())
	}
	sort.Slice(out, func(a, b int) bool {
		if !out[a].CreatedAt.Equal(out[b].CreatedAt) {
			return out[a].CreatedAt.Before(out[b].CreatedAt)
		}
		return out[a].ID < out[b].ID
	})
	return out
}

// ListArchived returns every archived issue, oldest created first.
func (st *IssueStore) ListArchived() []Issue {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]Issue, 0, len(st.arch))
	for _, i := range st.arch {
		out = append(out, i.clone())
	}
	sort.Slice(out, func(a, b int) bool {
		if !out[a].CreatedAt.Equal(out[b].CreatedAt) {
			return out[a].CreatedAt.Before(out[b].CreatedAt)
		}
		return out[a].ID < out[b].ID
	})
	return out
}

// GetAny is the issue with this id, live or archived; archived says which.
func (st *IssueStore) GetAny(id string) (i Issue, archived, ok bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if i, ok := st.m[id]; ok {
		return i.clone(), false, true
	}
	i, ok = st.arch[id]
	return i.clone(), true, ok
}

// Archive moves the closed issue id out of the live list into the archive
// (A1). ok is asked under the lock with the issue as it stands, as RemoveIf's
// is: false answers ErrIssueNotArchivable. A full archive answers
// ErrIssueArchiveFull. The archive file is written first, so a crash between the
// two writes leaves the issue in both and Load keeps the archived copy.
func (st *IssueStore) Archive(id string, ok func(Issue) bool) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	i, found := st.m[id]
	if !found {
		return ErrIssueNotFound
	}
	if !ok(i.clone()) {
		return ErrIssueNotArchivable
	}
	if len(st.arch) >= issueArchiveMax {
		return ErrIssueArchiveFull
	}
	return st.moveToArchiveLocked([]string{id})
}

// archiveDueLocked archives every closed issue whose close is older than
// issueArchiveAfter, oldest close first, while the archive has room. It
// returns how many moved; a failed save moves none.
func (st *IssueStore) archiveDueLocked(now time.Time) (int, error) {
	type due struct {
		id string
		at time.Time
	}
	var ds []due
	for id, i := range st.m {
		if i.State == protocol.IssueState_Closed {
			if at := issueClosedAt(i); now.Sub(at) >= issueArchiveAfter {
				ds = append(ds, due{id, at})
			}
		}
	}
	sort.Slice(ds, func(a, b int) bool {
		if !ds[a].at.Equal(ds[b].at) {
			return ds[a].at.Before(ds[b].at)
		}
		return ds[a].id < ds[b].id
	})
	if room := issueArchiveMax - len(st.arch); len(ds) > room {
		ds = ds[:max(room, 0)]
	}
	ids := make([]string, 0, len(ds))
	for _, d := range ds {
		ids = append(ids, d.id)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	if err := st.moveToArchiveLocked(ids); err != nil {
		return 0, err
	}
	return len(ids), nil
}

// ArchiveDue is the sweep: archive every closed issue past issueArchiveAfter
// (A2). It returns the ids it moved so the caller can tell subscribers.
func (st *IssueStore) ArchiveDue(now time.Time) ([]string, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	before := map[string]bool{}
	for id := range st.m {
		before[id] = true
	}
	if _, err := st.archiveDueLocked(now); err != nil {
		return nil, err
	}
	var moved []string
	for id := range before {
		if _, still := st.m[id]; !still {
			moved = append(moved, id)
		}
	}
	sort.Strings(moved)
	return moved, nil
}

// moveToArchiveLocked moves live issues ids to the archive: the archive file
// first, then the live one; a failed write restores memory.
func (st *IssueStore) moveToArchiveLocked(ids []string) error {
	moved := make(map[string]Issue, len(ids))
	for _, id := range ids {
		moved[id] = st.m[id]
	}
	for id, i := range moved {
		st.arch[id] = i
		delete(st.m, id)
	}
	undo := func() {
		for id, i := range moved {
			st.m[id] = i
			delete(st.arch, id)
		}
	}
	if err := st.saveArchiveLocked(); err != nil {
		undo()
		return err
	}
	if err := st.saveLocked(); err != nil {
		undo()
		// The archive file already names them; rewrite it without, best effort:
		// were it left, Load would keep the archived copies and the live list
		// would lose them silently.
		_ = st.saveArchiveLocked()
		return err
	}
	return nil
}

// Unarchive moves an archived issue back into the live list, closed (A6). A
// full live list answers ErrIssueFull. The live file is written first, so a
// crash between the two writes leaves it in both and Load keeps the archived
// copy: the move back is lost, never the issue.
func (st *IssueStore) Unarchive(id string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	i, ok := st.arch[id]
	if !ok {
		return ErrIssueNotFound
	}
	if len(st.m) >= issueMax {
		return ErrIssueFull
	}
	st.m[id] = i
	delete(st.arch, id)
	undo := func() {
		st.arch[id] = i
		delete(st.m, id)
	}
	if err := st.saveLocked(); err != nil {
		undo()
		return err
	}
	if err := st.saveArchiveLocked(); err != nil {
		undo()
		_ = st.saveLocked()
		return err
	}
	return nil
}

// RemoveArchived deletes the archived issue id and saves; a failed save restores it.
func (st *IssueStore) RemoveArchived(id string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	prev, ok := st.arch[id]
	if !ok {
		return ErrIssueNotFound
	}
	delete(st.arch, id)
	if err := st.saveArchiveLocked(); err != nil {
		st.arch[id] = prev
		return err
	}
	return nil
}

func (st *IssueStore) saveArchiveLocked() error {
	if st.archPath == "" {
		return nil
	}
	f := issueFileJSON{Version: issueArchiveFileVersion, Issues: []issueJSON{}}
	ids := make([]string, 0, len(st.arch))
	for id := range st.arch {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(a, b int) bool {
		x, y := st.arch[ids[a]], st.arch[ids[b]]
		if !x.CreatedAt.Equal(y.CreatedAt) {
			return x.CreatedAt.Before(y.CreatedAt)
		}
		return x.ID < y.ID
	})
	for _, id := range ids {
		f.Issues = append(f.Issues, st.arch[id].toJSON())
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("issue archive: %w", err)
	}
	return st.writeFn(st.archPath, append(data, '\n'))
}

func (st *IssueStore) saveLocked() error {
	if st.path == "" {
		return nil
	}
	f := issueFileJSON{Version: issueFileVersion, Issues: []issueJSON{}}
	for _, i := range st.listLocked() {
		f.Issues = append(f.Issues, i.toJSON())
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("issues: %w", err)
	}
	return st.writeFn(st.path, append(data, '\n'))
}

// clone copies what a caller could otherwise share with the store.
func (i Issue) clone() Issue {
	i.Proposals = append([]IssueProposal(nil), i.Proposals...)
	i.AgentArgs = append([]string(nil), i.AgentArgs...)
	i.TaskIDs = append([]string(nil), i.TaskIDs...)
	i.TaskRuns = append([]uint32(nil), i.TaskRuns...)
	i.History = append([]IssueHistoryEntry(nil), i.History...)
	if i.Decision != nil {
		d := *i.Decision
		d.AgentArgs = append([]string(nil), d.AgentArgs...)
		i.Decision = &d
	}
	return i
}

// The JSON shape: a file-only DTO with snake_case keys, so renaming a Go field
// cannot silently change what the file means. The state, the close reason and
// the history kind are stored by NAME. Times are UTC instants. There is no
// grant, caps or scope field, by design (D20).

type issueFileJSON struct {
	Version int         `json:"version"`
	Issues  []issueJSON `json:"issues"`
}

type issueProposalJSON struct {
	Text      string `json:"text"`
	ByKind    uint8  `json:"by_kind"`
	BySurface uint8  `json:"by_surface"`
	By        string `json:"by"`
}

// Agent / AgentArgs: absent in a file written before decide --agent; read as
// empty (the run's agent was not recorded).
type issueDecisionJSON struct {
	Proposal int    `json:"proposal"`
	Text     string `json:"text"`
	// Deliver is stored by name; absent (a file written before it existed) reads
	// as none, which is what such a decision asked of its task.
	Deliver   string    `json:"deliver"`
	ByKind    uint8     `json:"by_kind"`
	BySurface uint8     `json:"by_surface"`
	By        string    `json:"by"`
	At        time.Time `json:"at"`
	// Agent / AgentArgs: absent in a file written before decide --agent; read
	// as empty (the run's agent was not recorded).
	Agent     string   `json:"agent,omitempty"`
	AgentArgs []string `json:"agent_args,omitempty"`
}

type issueHistoryJSON struct {
	Kind      string    `json:"kind"`
	At        time.Time `json:"at"`
	ByKind    uint8     `json:"by_kind"`
	BySurface uint8     `json:"by_surface"`
	By        string    `json:"by"`
	TaskID    string    `json:"task_id"`
	Message   string    `json:"message"`
	Agent     string    `json:"agent,omitempty"`
	AgentArgs []string  `json:"agent_args,omitempty"`
}

type issueJSON struct {
	ID    string `json:"id"`
	Key   string `json:"key"`
	Title string `json:"title"`
	Body  string `json:"body"`
	Filer string `json:"filer"`
	Repo  string `json:"repo"`
	Agent string `json:"agent"`
	// AgentArgs: absent in a file written before issues had their own; none.
	AgentArgs   []string            `json:"agent_args,omitempty"`
	State       string              `json:"state"`
	CloseReason string              `json:"close_reason"`
	Proposals   []issueProposalJSON `json:"proposals"`
	Decision    *issueDecisionJSON  `json:"decision,omitempty"`
	TaskIDs     []string            `json:"task_ids"`
	// TaskRuns: absent in a file written before decide --task; every run is 1.
	TaskRuns  []uint32           `json:"task_runs,omitempty"`
	CreatedAt time.Time          `json:"created_at"`
	EditedAt  time.Time          `json:"edited_at"`
	History   []issueHistoryJSON `json:"history"`
}

var issueStateNames = map[protocol.IssueState]string{
	protocol.IssueState_Open: "open", protocol.IssueState_Running: "running", protocol.IssueState_Closed: "closed",
}

var issueCloseReasonNames = map[protocol.IssueCloseReason]string{
	protocol.IssueCloseReason_None:          "none",
	protocol.IssueCloseReason_TaskSucceeded: "task_succeeded",
	protocol.IssueCloseReason_TaskFailed:    "task_failed",
	protocol.IssueCloseReason_TaskCancelled: "task_cancelled",
	protocol.IssueCloseReason_Dropped:       "dropped",
	protocol.IssueCloseReason_Unfinished:    "unfinished",
}

var issueDeliverNames = map[protocol.IssueDeliver]string{
	protocol.IssueDeliver_None:   "none",
	protocol.IssueDeliver_Commit: "commit",
	protocol.IssueDeliver_Land:   "land",
}

var issueHistoryKindNames = map[protocol.IssueHistoryKind]string{
	protocol.IssueHistoryKind_Filed:        "filed",
	protocol.IssueHistoryKind_Edited:       "edited",
	protocol.IssueHistoryKind_Proposed:     "proposed",
	protocol.IssueHistoryKind_Decided:      "decided",
	protocol.IssueHistoryKind_StartRefused: "start_refused",
	protocol.IssueHistoryKind_StartLost:    "start_lost",
	protocol.IssueHistoryKind_Started:      "started",
	protocol.IssueHistoryKind_Ended:        "ended",
	protocol.IssueHistoryKind_Closed:       "closed",
	protocol.IssueHistoryKind_Reopened:     "reopened",
	protocol.IssueHistoryKind_Landed:       "landed",
}

// byName inverts one of the name tables; ok is false for a name the table lacks.
func byName[K comparable](names map[K]string, name string) (k K, ok bool) {
	for key, n := range names {
		if n == name {
			return key, true
		}
	}
	return k, false
}

func (i Issue) toJSON() issueJSON {
	utc := func(t time.Time) time.Time { return t.UTC() }
	j := issueJSON{
		ID: i.ID, Key: i.Key, Title: i.Title, Body: i.Body, Filer: i.Filer, Repo: i.Repo, Agent: i.Agent, AgentArgs: i.AgentArgs,
		State: issueStateNames[i.State], CloseReason: issueCloseReasonNames[i.CloseReason],
		TaskIDs: i.TaskIDs, TaskRuns: i.TaskRuns, CreatedAt: utc(i.CreatedAt), EditedAt: utc(i.EditedAt),
	}
	for _, p := range i.Proposals {
		j.Proposals = append(j.Proposals, issueProposalJSON{Text: p.Text, ByKind: uint8(p.ByCaller.Kind), BySurface: uint8(p.ByCaller.Surface), By: p.By})
	}
	if d := i.Decision; d != nil {
		j.Decision = &issueDecisionJSON{Proposal: d.Proposal, Text: d.Text, Deliver: issueDeliverNames[d.Deliver],
			ByKind: uint8(d.ByCaller.Kind), BySurface: uint8(d.ByCaller.Surface), By: d.By, At: utc(d.At), Agent: d.Agent, AgentArgs: d.AgentArgs}
	}
	for _, e := range i.History {
		j.History = append(j.History, issueHistoryJSON{Kind: issueHistoryKindNames[e.Kind], At: utc(e.At),
			ByKind: uint8(e.ByCaller.Kind), BySurface: uint8(e.ByCaller.Surface), By: e.By, TaskID: e.TaskID, Message: e.Message, Agent: e.Agent, AgentArgs: e.AgentArgs})
	}
	return j
}

func (j issueJSON) issue() (Issue, error) {
	if j.ID == "" {
		return Issue{}, errors.New("an issue has no id")
	}
	state, ok := byName(issueStateNames, j.State)
	if !ok {
		return Issue{}, fmt.Errorf("unknown state %q", j.State)
	}
	reason, ok := byName(issueCloseReasonNames, j.CloseReason)
	if !ok {
		return Issue{}, fmt.Errorf("unknown close reason %q", j.CloseReason)
	}
	i := Issue{
		ID: j.ID, Key: j.Key, Title: j.Title, Body: j.Body, Filer: j.Filer, Repo: j.Repo, Agent: j.Agent, AgentArgs: j.AgentArgs,
		State: state, CloseReason: reason, TaskIDs: j.TaskIDs, TaskRuns: j.TaskRuns, CreatedAt: j.CreatedAt, EditedAt: j.EditedAt,
	}
	if len(i.TaskRuns) > len(i.TaskIDs) {
		return Issue{}, fmt.Errorf("task_runs has %d entries, task_ids %d", len(i.TaskRuns), len(i.TaskIDs))
	}
	for _, p := range j.Proposals {
		i.Proposals = append(i.Proposals, IssueProposal{Text: p.Text, ByCaller: storedCaller(p.ByKind, p.BySurface), By: p.By})
	}
	if d := j.Decision; d != nil {
		deliver := protocol.IssueDeliver_None
		if d.Deliver != "" {
			if deliver, ok = byName(issueDeliverNames, d.Deliver); !ok {
				return Issue{}, fmt.Errorf("unknown deliver %q", d.Deliver)
			}
		}
		i.Decision = &IssueDecision{Proposal: d.Proposal, Text: d.Text, Deliver: deliver, ByCaller: storedCaller(d.ByKind, d.BySurface), By: d.By, At: d.At,
			Agent: d.Agent, AgentArgs: d.AgentArgs}
	}
	for _, e := range j.History {
		kind, ok := byName(issueHistoryKindNames, e.Kind)
		if !ok {
			return Issue{}, fmt.Errorf("unknown history kind %q", e.Kind)
		}
		i.History = append(i.History, IssueHistoryEntry{Kind: kind, At: e.At, ByCaller: storedCaller(e.ByKind, e.BySurface), By: e.By, TaskID: e.TaskID, Message: e.Message,
			Agent: e.Agent, AgentArgs: e.AgentArgs})
	}
	return i, nil
}

// recordStarted logs that taskID was created or resumed (msg says which run of
// a resumed one; "" for a creation). A task that ended at once closed the issue
// before this write: `started` then goes in front of that end, so the history
// reads in the order things happened. Only entries since the newest decision
// are looked at: a resumed task may have ended for an earlier decision too.
func (i *Issue) recordStarted(taskID string, at time.Time, msg string) {
	e := IssueHistoryEntry{Kind: protocol.IssueHistoryKind_Started, At: at, TaskID: taskID, Message: msg}
	for n := i.sinceDecided(); n < len(i.History); n++ {
		if h := i.History[n]; h.Kind == protocol.IssueHistoryKind_Ended && h.TaskID == taskID {
			i.History = append(i.History[:n:n], append([]IssueHistoryEntry{e}, i.History[n:]...)...)
			return
		}
	}
	i.appendHistory(e)
}

// startedLogged reports whether the history says taskID was started by the
// newest decision.
func (i *Issue) startedLogged(taskID string) bool {
	for _, h := range i.History[i.sinceDecided():] {
		if h.Kind == protocol.IssueHistoryKind_Started && h.TaskID == taskID {
			return true
		}
	}
	return false
}

// sinceDecided is the index of the newest `decided` entry, 0 when there is none
// (or it has been evicted: then the whole kept history is searched, as before
// decide --task existed).
func (i *Issue) sinceDecided() int {
	for n := len(i.History) - 1; n >= 0; n-- {
		if i.History[n].Kind == protocol.IssueHistoryKind_Decided {
			return n
		}
	}
	return 0
}
