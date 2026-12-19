package server

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/runner/hostspawn"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

// The server's own maintenance operations
// (docs/superpowers/specs/2026-12-19-maintenance-operations-design.md §4.2,
// §4.4, §4.6). The commands are written in <data-dir>/maintenance.json, on the
// server's host; a request names one, never a command. The records go to
// <data-dir>/maintenance-last.json at every change, so the server that comes
// back after a restarting operation reads how it went.

const (
	serverMaintConfigName  = "maintenance.json"
	serverMaintRecordsName = "maintenance-last.json"
	serverMaintLogDir      = "maintenance"
	maxServerMaintEntries  = 16
)

// ServerMaintEntry is one operation of the server's maintenance.json.
type ServerMaintEntry struct {
	Name     string
	Restarts bool
	Argv     []string
}

type serverMaintConfigJSON struct {
	Maintenance []struct {
		Name     *string   `json:"name"`
		Restarts *bool     `json:"restarts,omitempty"`
		Argv     *[]string `json:"argv"`
	} `json:"maintenance"`
}

// LoadServerMaintConfig reads path. An absent file is no operations and no
// error; a file that does not read is an error naming why, and offers
// nothing. The rules are a roots file's `update` entries' (§4.1) without the
// target: a valid unique name, restarts default true, an absolute argv[0].
func LoadServerMaintConfig(path string) ([]ServerMaintEntry, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		// The file's name only: this text reaches the server row, which an
		// agent holding runner_view reads, and the data dir's path is not
		// something it needs.
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return nil, fmt.Errorf("%s: %w", serverMaintConfigName, err)
	}
	var f serverMaintConfigJSON
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("%s: %w", serverMaintConfigName, err)
	}
	if len(f.Maintenance) > maxServerMaintEntries {
		return nil, fmt.Errorf("%s: %d entries, at most %d", serverMaintConfigName, len(f.Maintenance), maxServerMaintEntries)
	}
	seen := map[string]bool{}
	out := make([]ServerMaintEntry, 0, len(f.Maintenance))
	for i, e := range f.Maintenance {
		if e.Name == nil || !protocol.ValidMaintenanceName(*e.Name) {
			return nil, fmt.Errorf("%s: entry %d: name is not 1-%d bytes of [a-z0-9-] starting with a letter",
				serverMaintConfigName, i, protocol.MaxMaintenanceNameLen)
		}
		n := *e.Name
		if seen[n] {
			return nil, fmt.Errorf("%s: name %q is listed twice", serverMaintConfigName, n)
		}
		seen[n] = true
		if e.Argv == nil || len(*e.Argv) == 0 || (*e.Argv)[0] == "" {
			return nil, fmt.Errorf("%s: %q has no \"argv\"", serverMaintConfigName, n)
		}
		if !filepath.IsAbs((*e.Argv)[0]) {
			return nil, fmt.Errorf("%s: %q: argv[0] %q is not an absolute path", serverMaintConfigName, n, (*e.Argv)[0])
		}
		restarts := true
		if e.Restarts != nil {
			restarts = *e.Restarts
		}
		out = append(out, ServerMaintEntry{Name: n, Restarts: restarts, Argv: append([]string(nil), (*e.Argv)...)})
	}
	return out, nil
}

// serverMaintRecord is a record as maintenance-last.json keeps it. PrevRev is
// the build the server ran when the operation started, for "the same build".
type serverMaintRecord struct {
	Name      string `json:"name"`
	Restarts  bool   `json:"restarts"`
	StartedMs uint64 `json:"started_ms"`
	Command   string `json:"command"`
	ExitCode  int32  `json:"exit_code"`
	Returned  string `json:"returned"`
	Rev       string `json:"rev,omitempty"`
	SameBuild bool   `json:"same_build,omitempty"`
	PrevRev   string `json:"prev_rev,omitempty"`
}

type serverMaintFile struct {
	Records []serverMaintRecord `json:"records"`
}

func (r serverMaintRecord) wire() protocol.MaintenanceRecord {
	var out protocol.MaintenanceRecord
	out.Name.SetName([]byte(r.Name))
	out.SetRestarts(r.Restarts)
	out.StartedMs, out.ExitCode = r.StartedMs, r.ExitCode
	for _, c := range []protocol.UpdateCommandState{protocol.UpdateCommandState_Pending, protocol.UpdateCommandState_Exited,
		protocol.UpdateCommandState_NotConfigured, protocol.UpdateCommandState_SpawnFailed, protocol.UpdateCommandState_Lost} {
		if c.String() == r.Command {
			out.Command = c
		}
	}
	for _, s := range []protocol.UpdateReturnState{protocol.UpdateReturnState_Waiting, protocol.UpdateReturnState_Back, protocol.UpdateReturnState_NotBack} {
		if s.String() == r.Returned {
			out.Returned = s
		}
	}
	out.SetRev([]byte(r.Rev))
	out.SetSameBuild(r.SameBuild)
	return out
}

// serverMaint is the server's operations: where its files are, the build it
// runs, its lock and its records. Nil on a TaskHandler with no data dir.
type serverMaint struct {
	dir   string
	rev   string
	spawn hostspawn.Spawn
	// window is how long the lock holds and a restart counts; 0 = 30 minutes.
	window time.Duration

	mu      sync.Mutex
	running *serverMaintRecord // the run holding the lock, nil = none; compared by identity, so a past run's timer or exit cannot release a later run of the same name
	records map[string]*serverMaintRecord
}

// newServerMaint is the server's operations over dir, reconciling the records
// a previous server left (spec §4.6): a restarting run started under the
// window ago came back on rev, its exit unseen (still pending); one started
// longer ago is not credited and ends as not back; a non-restarting one still
// pending never reported and is lost. A record file
// that does not read is logged and treated as empty: it never stops a server.
func newServerMaint(dir, rev string, now time.Time) *serverMaint {
	sm := &serverMaint{dir: dir, rev: rev, spawn: hostspawn.Default, records: map[string]*serverMaintRecord{}}
	b, err := os.ReadFile(sm.path(serverMaintRecordsName))
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("server maintenance: records unreadable; starting empty", "err", err)
		}
		return sm
	}
	var f serverMaintFile
	if err := json.Unmarshal(b, &f); err != nil {
		slog.Warn("server maintenance: records unreadable; starting empty", "err", err)
		return sm
	}
	changed := false
	for i := range f.Records {
		r := f.Records[i]
		age := now.Sub(time.UnixMilli(int64(r.StartedMs)))
		switch {
		case r.Restarts && r.Returned == protocol.UpdateReturnState_Waiting.String() && age < sm.windowLen():
			r.Returned, r.Rev, r.SameBuild = protocol.UpdateReturnState_Back.String(), rev, rev != "" && rev == r.PrevRev
			changed = true
		case r.Restarts && r.Returned == protocol.UpdateReturnState_Waiting.String():
			r.Returned = protocol.UpdateReturnState_NotBack.String()
			changed = true
		case !r.Restarts && r.Command == protocol.UpdateCommandState_Pending.String():
			r.Command = protocol.UpdateCommandState_Lost.String()
			changed = true
		}
		sm.records[r.Name] = &r
	}
	if changed {
		sm.mu.Lock()
		sm.saveLocked()
		sm.mu.Unlock()
	}
	return sm
}

func (sm *serverMaint) path(name string) string { return filepath.Join(sm.dir, name) }

func (sm *serverMaint) windowLen() time.Duration {
	if sm.window > 0 {
		return sm.window
	}
	return defaultUpdateReturnWindow
}

// saveLocked writes the records, 0600, through a rename. Caller holds sm.mu.
func (sm *serverMaint) saveLocked() {
	f := serverMaintFile{Records: make([]serverMaintRecord, 0, len(sm.records))}
	for _, r := range sm.records {
		f.Records = append(f.Records, *r)
	}
	sort.Slice(f.Records, func(i, j int) bool { return f.Records[i].Name < f.Records[j].Name })
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		slog.Error("server maintenance: records do not marshal", "err", err)
		return
	}
	tmp := sm.path(serverMaintRecordsName + ".tmp")
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		slog.Warn("server maintenance: records not written", "err", err)
		return
	}
	_ = os.Chmod(tmp, 0o600)
	if err := os.Rename(tmp, sm.path(serverMaintRecordsName)); err != nil {
		slog.Warn("server maintenance: records not written", "err", err)
	}
}

// info is the server row's MaintenanceInfo: what maintenance.json offers (or
// why it does not read) and the records.
func (sm *serverMaint) info() protocol.MaintenanceInfo {
	var info protocol.MaintenanceInfo
	entries, err := LoadServerMaintConfig(sm.path(serverMaintConfigName))
	if err != nil {
		info.SetErrorPresent(true)
		info.SetError([]byte(err.Error()))
	} else {
		info.SetOps(serverMaintOps(entries))
	}
	sm.mu.Lock()
	names := make([]string, 0, len(sm.records))
	for n := range sm.records {
		names = append(names, n)
	}
	sort.Strings(names)
	recs := make([]protocol.MaintenanceRecord, 0, len(names))
	for _, n := range names {
		recs = append(recs, sm.records[n].wire())
	}
	sm.mu.Unlock()
	info.SetRecords(recs)
	return info
}

func serverMaintOps(entries []ServerMaintEntry) []protocol.MaintenanceOp {
	out := make([]protocol.MaintenanceOp, 0, len(entries))
	for _, e := range entries {
		var op protocol.MaintenanceOp
		op.Name.SetName([]byte(e.Name))
		op.SetRestarts(e.Restarts)
		out = append(out, op)
	}
	return out
}

// handleServerMaint answers server_maint.
func (h *TaskHandler) handleServerMaint(conn ConnHandle, requestID uint32, p gate.Principal, r *protocol.ServerMaintRequest) {
	st, body := h.serverMaintRun(p, string(r.Name.Name), r.Force())
	send := func(streamID uint64) {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_ServerMaint, RequestId: requestID}
		resp.SetServerMaint(protocol.MaintResponse{RequestId: requestID, Status: st, StreamId: streamID})
		respondAgent(conn, resp)
	}
	if body == nil {
		send(0)
		return
	}
	respondWithBody(conn, "server_maint", body, send)
}

// serverLiveTasks is every live task on a connected runner -- what a restart
// of the server pauses (held, then re-adopted) -- and those of them p may see.
// Every runner, not the caller's runner reach: a restart pauses tasks whether
// or not the caller reaches their runners, so a narrower count would let a
// scoped holder of server_maint restart past tasks it cannot see (a test
// caught exactly that). Only the count gates; the ids a caller is shown are
// its visible ones, as a listing would show them.
func (h *TaskHandler) serverLiveTasks(p gate.Principal) (all, visible []protocol.TaskID) {
	for _, e := range h.Registry.List() {
		for _, id := range activeTaskIDs(e) {
			all = append(all, id)
			if p.Visible(hex.EncodeToString(id.Id[:])) {
				visible = append(visible, id)
			}
		}
	}
	return all, visible
}

// serverMaintRun runs the server's operation name (spec §4.4, "For the
// server").
func (h *TaskHandler) serverMaintRun(p gate.Principal, name string, force bool) (protocol.MaintStatus, *protocol.ServerMaintBody) {
	sm := h.ServerMaint
	body := &protocol.ServerMaintBody{}
	if sm == nil {
		body.SetError([]byte("this server has no --data-dir, so no " + serverMaintConfigName))
		return protocol.MaintStatus_NotConfigured, body
	}
	entries, err := LoadServerMaintConfig(sm.path(serverMaintConfigName))
	if err != nil {
		body.SetError([]byte(err.Error()))
		return protocol.MaintStatus_NotConfigured, body
	}
	if entries == nil {
		body.SetError([]byte("no " + serverMaintConfigName + " in the server's data dir"))
		return protocol.MaintStatus_NotConfigured, body
	}
	body.SetOffered(serverMaintOps(entries))
	var entry ServerMaintEntry
	found := false
	for _, e := range entries {
		if e.Name == name {
			entry, found = e, true
		}
	}
	if !found {
		return protocol.MaintStatus_UnknownOperation, body
	}
	// A restart holds every live task and re-adopts it, but its session
	// pauses; the operator is asked, as for a runner (spec D7).
	if entry.Restarts {
		all, visible := h.serverLiveTasks(p)
		body.SetTasks(visible)
		if len(all) > 0 && !force {
			return protocol.MaintStatus_InUse, body
		}
	}
	if !sm.begin(entry) {
		return protocol.MaintStatus_AlreadyRunning, body
	}
	return protocol.MaintStatus_Started, body
}

// begin takes the lock, writes the start record and starts the command
// detached; false when an operation already holds the lock.
func (sm *serverMaint) begin(e ServerMaintEntry) bool {
	sm.mu.Lock()
	if sm.running != nil {
		sm.mu.Unlock()
		return false
	}
	rec := &serverMaintRecord{Name: e.Name, Restarts: e.Restarts, StartedMs: uint64(time.Now().UnixMilli()),
		Command: protocol.UpdateCommandState_Pending.String(), Returned: protocol.UpdateReturnState_Waiting.String(), PrevRev: sm.rev}
	sm.running = rec
	sm.records[e.Name] = rec
	sm.saveLocked()
	sm.mu.Unlock()

	logPath := ""
	logDir := sm.path(serverMaintLogDir)
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		slog.Warn("server maintenance: log directory", "dir", logDir, "err", err)
	} else {
		logPath = filepath.Join(logDir, hostspawn.UnitPart(e.Name)+".log")
		if f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600); err == nil {
			fmt.Fprintf(f, "== %s server_maint %s: %s\n", time.Now().Format(time.RFC3339), e.Name, strings.Join(e.Argv, " "))
			f.Close()
		} else {
			slog.Warn("server maintenance: log file", "path", logPath, "err", err)
			logPath = ""
		}
	}
	unit := fmt.Sprintf("harness-server-maint-%s-%d", hostspawn.UnitPart(e.Name), time.Now().UnixNano())
	slog.Warn("server maintenance started", "name", e.Name, "restarts", e.Restarts, "argv", e.Argv, "log", logPath)
	wait, err := sm.spawn(e.Argv, logPath, unit)
	if err != nil {
		slog.Error("server maintenance: could not start", "name", e.Name, "err", err)
		sm.finish(rec, protocol.UpdateCommandState_SpawnFailed, 0)
		return true
	}
	// The window: the lock ends at the latest after it, and a restarting
	// operation whose server is still this process by then did not restart.
	timer := time.AfterFunc(sm.windowLen(), func() {
		sm.mu.Lock()
		defer sm.mu.Unlock()
		if sm.records[e.Name] == rec && rec.Restarts && rec.Returned == protocol.UpdateReturnState_Waiting.String() {
			rec.Returned = protocol.UpdateReturnState_NotBack.String()
			sm.saveLocked()
		}
		if sm.running == rec {
			sm.running = nil
		}
	})
	go func() {
		code, err := wait()
		slog.Info("server maintenance: ended", "name", e.Name, "exit", code, "err", err, "log", logPath)
		if !rec.Restarts {
			timer.Stop()
		}
		sm.finish(rec, protocol.UpdateCommandState_Exited, int32(code))
	}()
	return true
}

// finish records rec's end and releases the lock.
func (sm *serverMaint) finish(rec *serverMaintRecord, st protocol.UpdateCommandState, code int32) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if sm.records[rec.Name] == rec && rec.Command == protocol.UpdateCommandState_Pending.String() {
		rec.Command, rec.ExitCode = st.String(), code
		sm.saveLocked()
	}
	if sm.running == rec {
		sm.running = nil
	}
}

// newServerMaintIn is the server's operations over dataDir, or nil without
// one (nothing to read or write them in).
func newServerMaintIn(dataDir, rev string) *serverMaint {
	if dataDir == "" {
		return nil
	}
	return newServerMaint(dataDir, rev, time.Now())
}
