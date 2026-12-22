package server

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"log/slog"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// runner update and runner maint — gated on runner_maint by
// authority.CentralCap (docs/superpowers/specs/2026-12-19-runner-update-design.md
// §4; the bit and its reach: 2026-12-22-runner-maint-bit-design.md). The
// server names a target to the runner that can update its machine; that
// runner runs the argv its own roots file names. No command travels.

const defaultUpdateReturnWindow = 30 * time.Minute

// SetUpdateTargets records the targets a runner's roots file can update, as
// it last sent them. Reports whether id is a registered runner.
func (r *Registry) SetUpdateTargets(id objproto.ConnectionID, targets []string) (RunnerEntry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.runners[id]
	if !ok {
		return RunnerEntry{}, false
	}
	e.UpdateTargets = append([]string(nil), targets...)
	return e.snapshot(), true
}

// resolveUpdateTarget is the key an advertised target names: "self" is the
// advertiser's own; else a label exactly one enrolled key holds; else 8-64
// hex that prefixes exactly one key. Anything else names none.
func resolveUpdateTarget(s string, self ed25519.PublicKey, keys []RunnerKeyRecord) (ed25519.PublicKey, bool) {
	if s == "self" {
		return self, self != nil
	}
	var hit ed25519.PublicKey
	n := 0
	for _, k := range keys {
		if k.Label == s {
			hit, n = k.Key, n+1
		}
	}
	if n == 1 {
		return hit, true
	}
	if n > 1 {
		return nil, false
	}
	p := strings.ToLower(s)
	if len(p) < 8 || len(p) > 64 {
		return nil, false
	}
	if _, err := hex.DecodeString(p[:len(p)&^1]); err != nil {
		return nil, false
	}
	for _, k := range keys {
		if strings.HasPrefix(hex.EncodeToString(k.Key), p) {
			hit, n = k.Key, n+1
		}
	}
	return hit, n == 1
}

// MaintTarget is one entry a runner advertises: a machine (target, as its
// roots file names it), an operation of it, and whether that operation
// restarts the machine's runners (maintenance-operations spec §4.3).
type MaintTarget struct {
	Target   string
	Name     string
	Restarts bool
}

// SetMaintenanceTargets records the entries a runner sent in
// maintenance_targets, replacing the last list. Reports whether id is a
// registered runner.
func (r *Registry) SetMaintenanceTargets(id objproto.ConnectionID, entries []MaintTarget) (RunnerEntry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.runners[id]
	if !ok {
		return RunnerEntry{}, false
	}
	e.Maintenance = append([]MaintTarget{}, entries...)
	return e.snapshot(), true
}

// maintTargets is what e offers to run: the entries it sent, or, for a runner
// from before maintenance operations (or one that has not sent them yet), its
// update targets as the operation "update", restarting. Only what e can be
// sent: run_maintenance needs RunnerMaintenance, run_update RunnerUpdate.
func maintTargets(e RunnerEntry) []MaintTarget {
	if e.RunnerMaintenance && e.Maintenance != nil {
		return e.Maintenance
	}
	if !e.RunnerUpdate {
		return nil
	}
	out := make([]MaintTarget, 0, len(e.UpdateTargets))
	for _, t := range e.UpdateTargets {
		out = append(out, MaintTarget{Target: t, Name: protocol.DefaultMaintenanceName, Restarts: true})
	}
	return out
}

// maintChoice is who offers key's operations among the connected runners:
// each runner with an entry resolving to key, with those entries, and the
// advertised strings that resolve to no key.
type maintChoice struct {
	updaters   []RunnerEntry
	entries    [][]MaintTarget
	unresolved []string
}

func maintUpdatersOf(key ed25519.PublicKey, runners []RunnerEntry, keys []RunnerKeyRecord) maintChoice {
	var c maintChoice
	seenUnresolved := map[string]bool{}
	for _, r := range runners {
		var mine []MaintTarget
		for _, mt := range maintTargets(r) {
			k, ok := resolveUpdateTarget(mt.Target, r.Key, keys)
			if !ok {
				if !seenUnresolved[mt.Target] {
					seenUnresolved[mt.Target] = true
					c.unresolved = append(c.unresolved, mt.Target)
				}
				continue
			}
			if key != nil && bytes.Equal(k, key) {
				mine = append(mine, mt)
			}
		}
		if len(mine) > 0 {
			c.updaters = append(c.updaters, r)
			c.entries = append(c.entries, mine)
		}
	}
	sort.Strings(c.unresolved)
	return c
}

func maintOps(entries []MaintTarget) []protocol.MaintenanceOp {
	out := make([]protocol.MaintenanceOp, 0, len(entries))
	for _, e := range entries {
		var op protocol.MaintenanceOp
		op.Name.SetName([]byte(e.Name))
		op.SetRestarts(e.Restarts)
		out = append(out, op)
	}
	return out
}

func keyUser(e RunnerEntry) protocol.RunnerKeyUser {
	u := protocol.RunnerKeyUser{Id: e.Identity}
	u.SetHostname([]byte(e.Hostname))
	return u
}

func updateTargetNames(ss []string) []protocol.UpdateTargetName {
	out := make([]protocol.UpdateTargetName, 0, len(ss))
	for _, s := range ss {
		var n protocol.UpdateTargetName
		n.SetName([]byte(s))
		out = append(out, n)
	}
	return out
}

// labelIn names a runner in the log: its key's label among keys,
// else its hostname.
func labelIn(keys []RunnerKeyRecord, key ed25519.PublicKey, hostname string) string {
	for _, k := range keys {
		if key != nil && bytes.Equal(k.Key, key) && k.Label != "" {
			return k.Label
		}
	}
	return hostname
}

// handleRunnerUpdate answers a client from before maintenance operations:
// runner_maint of the operation "update", in runner_update's words.
func (h *TaskHandler) handleRunnerUpdate(conn ConnHandle, requestID uint32, p gate.Principal, r *protocol.RunnerUpdateRequest) {
	st, mb := h.runnerMaint(conn, p, string(r.Prefix), protocol.DefaultMaintenanceName, r.Force())
	var status protocol.RunnerUpdateStatus
	switch st {
	case protocol.MaintStatus_Started:
		status = protocol.RunnerUpdateStatus_Started
	case protocol.MaintStatus_NotFound:
		status = protocol.RunnerUpdateStatus_NotFound
	case protocol.MaintStatus_AmbiguousPrefix:
		status = protocol.RunnerUpdateStatus_AmbiguousPrefix
	case protocol.MaintStatus_InUse:
		status = protocol.RunnerUpdateStatus_InUse
	case protocol.MaintStatus_AmbiguousUpdater:
		status = protocol.RunnerUpdateStatus_AmbiguousUpdater
	case protocol.MaintStatus_AlreadyRunning:
		status = protocol.RunnerUpdateStatus_AlreadyRunning
	case protocol.MaintStatus_OutsideCondition:
		status = protocol.RunnerUpdateStatus_OutsideCondition
	default: // unknown_operation: the machine's updater offers no "update"
		status = protocol.RunnerUpdateStatus_NoUpdater
	}
	var body *protocol.RunnerUpdateBody
	if mb != nil {
		body = &protocol.RunnerUpdateBody{Runner: mb.Runner, HiddenTasks: mb.HiddenTasks}
		body.SetTasks(mb.Tasks)
		body.SetUpdaters(mb.Updaters)
		body.SetUnresolved(mb.Unresolved)
	}
	send := func(streamID uint64) {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_RunnerUpdate, RequestId: requestID}
		resp.SetRunnerUpdate(protocol.RunnerUpdateResponse{RequestId: requestID, Status: status, StreamId: streamID})
		respondAgent(conn, resp)
	}
	if body == nil {
		send(0)
		return
	}
	respondWithBody(conn, "runner_update", body, send)
}

// handleRunnerMaint answers runner_maint.
func (h *TaskHandler) handleRunnerMaint(conn ConnHandle, requestID uint32, p gate.Principal, r *protocol.RunnerMaintRequest) {
	st, body := h.runnerMaint(conn, p, string(r.Prefix), string(r.Name.Name), r.Force())
	send := func(streamID uint64) {
		resp := protocol.TaskControlResponse{Kind: protocol.TaskControlKind_RunnerMaint, RequestId: requestID}
		resp.SetRunnerMaint(protocol.MaintResponse{RequestId: requestID, Status: st, StreamId: streamID})
		respondAgent(conn, resp)
	}
	if body == nil {
		send(0)
		return
	}
	respondWithBody(conn, "runner_maint", body, send)
}

// runnerMaint runs the operation name of the machine the runner prefix names
// (maintenance-operations spec §4.4), as runner update did its update: the
// server names a target and a name to the runner whose roots file offers
// them; that runner runs the argv its own file names.
func (h *TaskHandler) runnerMaint(conn ConnHandle, p gate.Principal, prefix, name string, force bool) (protocol.MaintStatus, *protocol.RunnerMaintBody) {
	prefix = strings.ToLower(prefix)
	reach := p.MaintReach()
	reached, every, keys := h.maintRunners(reach)
	var matches []RunnerEntry
	if len(prefix) >= 8 && len(prefix) <= 32 {
		for _, e := range reached {
			if strings.HasPrefix(e.Identity.Hex(), prefix) {
				matches = append(matches, e)
			}
		}
	}
	switch len(matches) {
	case 0:
		return protocol.MaintStatus_NotFound, nil
	case 1:
	default:
		return protocol.MaintStatus_AmbiguousPrefix, nil
	}
	e := matches[0]
	body := &protocol.RunnerMaintBody{Runner: keyUser(e)}
	admits := func(op string) bool { return reach.Admits(e.Key, e.boundTaskIDs(), op) }

	// One updater per machine (spec D12): every runner advertising an entry
	// for the key counts, whatever the name, and whether or not the caller
	// reaches it: a roots file names the updater, not the caller. A caller
	// that may not be told about it gets no name for it: told covers all of
	// them and what the roots files name, the caller's runner view and its
	// runner_maint reach the ones they each cover.
	choice := maintUpdatersOf(e.Key, every, keys)
	rv := p.RunnerView()
	told := rv.All() || reach.Everything()
	users := make([]protocol.RunnerKeyUser, 0, len(choice.updaters))
	for _, u := range choice.updaters {
		if told || rv.Shows(u.Key) || reach.Covers(u.Key, u.boundTaskIDs()) {
			users = append(users, keyUser(u))
		}
	}
	body.SetUpdaters(users)
	if told {
		body.SetUnresolved(updateTargetNames(choice.unresolved))
	}
	if len(choice.updaters) == 1 {
		var offered []MaintTarget
		for _, x := range choice.entries[0] {
			if admits(x.Name) {
				offered = append(offered, x)
			}
		}
		body.SetOffered(maintOps(offered))
	}
	if name != "" && !admits(name) {
		return protocol.MaintStatus_OutsideCondition, body
	}

	// The unit is the key: every runner of it is on the machine the command
	// acts on (runner update D13), and so are the runners relayed through any
	// of them. Every live task there gates and ends; the caller is shown the
	// ids of those it sees and the number of the rest.
	tasks := machineLiveTasks(e, every)
	var visible []protocol.TaskID
	for _, id := range tasks {
		if p.Visible(hex.EncodeToString(id.Id[:])) {
			visible = append(visible, id)
		}
	}
	body.SetTasks(visible)
	body.HiddenTasks = uint16(min(len(tasks)-len(visible), math.MaxUint16))

	switch {
	case e.Key == nil || len(choice.updaters) == 0:
		return protocol.MaintStatus_NoUpdater, body
	case len(choice.updaters) > 1:
		return protocol.MaintStatus_AmbiguousUpdater, body
	}
	updater, entries := choice.updaters[0], choice.entries[0]
	var entry MaintTarget
	found := false
	for _, x := range entries {
		if x.Name == name {
			entry, found = x, true
			break
		}
	}
	if !found {
		return protocol.MaintStatus_UnknownOperation, body
	}

	// Only an operation that restarts ends the machine's tasks (spec G3).
	if entry.Restarts && len(tasks) > 0 && !force {
		return protocol.MaintStatus_InUse, body
	}
	label := labelIn(keys, e.Key, e.Hostname)
	prevRev := ""
	if e.Build != nil {
		prevRev = string(e.Build.Revision)
	}
	if !h.updates.start(h, hex.EncodeToString(e.Key), name, entry.Restarts, label, updater.ID, prevRev) {
		return protocol.MaintStatus_AlreadyRunning, body
	}

	by := h.enrolledBy(conn.ConnectionID())
	var req *protocol.RunnerRequest
	if updater.RunnerMaintenance {
		rm := protocol.RunMaintenanceRequest{}
		rm.Target.SetName([]byte(entry.Target))
		rm.Name.SetName([]byte(name))
		rm.SetBy([]byte(by))
		req = &protocol.RunnerRequest{Kind: protocol.RunnerRequestType_RunMaintenance}
		req.SetRunMaintenance(rm)
	} else {
		// A runner from before maintenance operations: maintTargets offered
		// it "update" only.
		ru := protocol.RunUpdateRequest{}
		ru.Target.SetName([]byte(entry.Target))
		ru.SetBy([]byte(by))
		req = &protocol.RunnerRequest{Kind: protocol.RunnerRequestType_RunUpdate}
		req.SetRunUpdate(ru)
	}
	if err := sendRunnerRequest(updater.Conn, req); err != nil {
		slog.Warn("runner maintenance: send failed", "updater", updater.Identity.Hex(), "err", err)
	}
	slog.Warn("runner maintenance started", "runner", e.Identity.Hex(), "label", label, "name", name,
		"restarts", entry.Restarts, "updater", updater.Identity.Hex(), "target", entry.Target, "by", by, "tasks", len(tasks))
	return protocol.MaintStatus_Started, body
}

// machineLiveTasks is the live tasks a restart of e's machine ends: those of
// every runner on its key and of every runner relayed through one of them, or
// e's own when it registered without a key.
func machineLiveTasks(e RunnerEntry, every []RunnerEntry) []protocol.TaskID {
	if e.Key == nil {
		return activeTaskIDs(e)
	}
	onKey := func(x *RunnerEntry) bool { return x.Key != nil && bytes.Equal(x.Key, e.Key) }
	var tasks []protocol.TaskID
	for i := range every {
		if x := &every[i]; onKey(x) || slices.ContainsFunc(viaChain(x), onKey) {
			tasks = append(tasks, activeTaskIDs(*x)...)
		}
	}
	return tasks
}

// updateRun is one operation the server started on a machine. It holds the
// machine's lock while it is in runs and, for a restarting one, watches for
// the key's return while it is in waiting; the two end apart (the command's
// exit ends the lock, the return or the window ends the watch). rec is the
// record it fills in.
type updateRun struct {
	label    string
	name     string
	restarts bool
	updater  objproto.ConnectionID
	prevRev  string
	timer    *time.Timer
	rec      *protocol.MaintenanceRecord
}

// updateWatch holds, per key (hex), the run holding the machine's lock -- one
// at a time per machine, whatever its name (spec D6) -- the restarting runs
// waiting for the key's return, per name, so starting another operation does
// not drop a watch, and the last record of each (key, name) since the server
// started: the outcome is read on the key's runner rows, not notified
// (operator, 2026-12-19). The zero value is ready.
type updateWatch struct {
	mu      sync.Mutex
	runs    map[string]*updateRun
	waiting map[string]map[string]*updateRun
	last    map[string]map[string]*protocol.MaintenanceRecord
}

// maintRecords is the records of key's machine, by name.
func (h *TaskHandler) maintRecords(key ed25519.PublicKey) []protocol.MaintenanceRecord {
	h.updates.mu.Lock()
	defer h.updates.mu.Unlock()
	byName := h.updates.last[hex.EncodeToString(key)]
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]protocol.MaintenanceRecord, 0, len(names))
	for _, n := range names {
		out = append(out, *byName[n])
	}
	return out
}

// lastUpdate is the record of key's "update", in runner update's shape, for
// clients from before maintenance operations.
func (h *TaskHandler) lastUpdate(key ed25519.PublicKey) (protocol.RunnerUpdateRecord, bool) {
	h.updates.mu.Lock()
	defer h.updates.mu.Unlock()
	rec, ok := h.updates.last[hex.EncodeToString(key)][protocol.DefaultMaintenanceName]
	if !ok {
		return protocol.RunnerUpdateRecord{}, false
	}
	out := protocol.RunnerUpdateRecord{StartedMs: rec.StartedMs, Command: rec.Command, ExitCode: rec.ExitCode, Returned: rec.Returned}
	out.SetRev(append([]byte(nil), rec.Rev...))
	out.SetSameBuild(rec.SameBuild())
	return out, true
}

// start opens a run of name on key unless one holds the machine's lock.
func (w *updateWatch) start(h *TaskHandler, key, name string, restarts bool, label string, updater objproto.ConnectionID, prevRev string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.runs == nil {
		w.runs = map[string]*updateRun{}
		w.waiting = map[string]map[string]*updateRun{}
	}
	if _, ok := w.runs[key]; ok {
		return false
	}
	if old := w.waiting[key][name]; old != nil { // a new run of the name replaces its record and its watch
		old.timer.Stop()
		delete(w.waiting[key], name)
	}
	window := h.UpdateReturnWindow
	if window == 0 {
		window = defaultUpdateReturnWindow
	}
	if w.last == nil {
		w.last = map[string]map[string]*protocol.MaintenanceRecord{}
	}
	if w.last[key] == nil {
		w.last[key] = map[string]*protocol.MaintenanceRecord{}
	}
	rec := &protocol.MaintenanceRecord{StartedMs: uint64(time.Now().UnixMilli()),
		Command: protocol.UpdateCommandState_Pending, Returned: protocol.UpdateReturnState_Waiting}
	rec.Name.SetName([]byte(name))
	rec.SetRestarts(restarts)
	w.last[key][name] = rec
	run := &updateRun{label: label, name: name, restarts: restarts, updater: updater, prevRev: prevRev, rec: rec}
	run.timer = time.AfterFunc(window, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.runs[key] == run {
			delete(w.runs, key)
		}
		if w.waiting[key][name] == run {
			delete(w.waiting[key], name)
			run.rec.Returned = protocol.UpdateReturnState_NotBack
			slog.Warn("runner maintenance: not back", "label", label, "name", name, "window", window)
		}
	})
	w.runs[key] = run
	if restarts {
		if w.waiting[key] == nil {
			w.waiting[key] = map[string]*updateRun{}
		}
		w.waiting[key][name] = run
	}
	return true
}

// updateEnded is an updater's report from before maintenance operations:
// the end of its "update".
func (h *TaskHandler) updateEnded(updater RunnerEntry, ue protocol.UpdateEnded) {
	h.opEnded(updater, string(ue.Target.Name), protocol.DefaultMaintenanceName, ue.Outcome, ue.ExitCode, string(ue.LogPath))
}

// maintEnded is an updater's maintenance_ended.
func (h *TaskHandler) maintEnded(updater RunnerEntry, me protocol.MaintenanceEnded) {
	h.opEnded(updater, string(me.Target.Name), string(me.Name.Name), me.Outcome, me.ExitCode, string(me.LogPath))
}

// opEnded releases the machine's lock and goes on the (key, name) record.
// A restarting run's watch for the return goes on.
func (h *TaskHandler) opEnded(updater RunnerEntry, target, name string, outcome protocol.UpdateOutcome, exit int32, logPath string) {
	var keys []RunnerKeyRecord
	if h.RunnerKeys != nil {
		keys = h.RunnerKeys.List()
	}
	key, ok := resolveUpdateTarget(target, updater.Key, keys)
	slog.Info("runner maintenance: the command ended", "target", target, "name", name, "updater", updater.Identity.Hex(),
		"outcome", outcome.String(), "exit", exit, "log", logPath)
	if !ok {
		return
	}
	kh := hex.EncodeToString(key)
	h.updates.mu.Lock()
	defer h.updates.mu.Unlock()
	if run, ok := h.updates.runs[kh]; ok && run.updater == updater.ID && run.name == name {
		delete(h.updates.runs, kh)
		if !run.restarts { // a restarting run's timer is its watch's
			run.timer.Stop()
		}
	}
	rec, ok := h.updates.last[kh][name]
	if !ok || rec.Command != protocol.UpdateCommandState_Pending {
		return
	}
	switch outcome {
	case protocol.UpdateOutcome_Exited:
		rec.Command, rec.ExitCode = protocol.UpdateCommandState_Exited, exit
	case protocol.UpdateOutcome_NotConfigured:
		rec.Command = protocol.UpdateCommandState_NotConfigured
	default:
		rec.Command = protocol.UpdateCommandState_SpawnFailed
	}
}

// updateRunnerAdded is the registry's OnAdd: a runner of a key that
// restarting runs watch came back, which ends each of them (and the lock,
// when one of them still holds it: its exit was not seen).
func (h *TaskHandler) updateRunnerAdded(e RunnerEntry) {
	if e.Key == nil {
		return
	}
	key := hex.EncodeToString(e.Key)
	h.updates.mu.Lock()
	defer h.updates.mu.Unlock()
	rev := ""
	if e.Build != nil {
		rev = string(e.Build.Revision)
	}
	for name, run := range h.updates.waiting[key] {
		run.timer.Stop()
		delete(h.updates.waiting[key], name)
		if h.updates.runs[key] == run {
			delete(h.updates.runs, key)
		}
		run.rec.Returned = protocol.UpdateReturnState_Back
		run.rec.SetRev([]byte(rev))
		run.rec.SetSameBuild(rev != "" && rev == run.prevRev)
		slog.Info("runner maintenance: back", "label", run.label, "name", run.name, "rev", rev)
	}
}

// updateRunnerRemoved is the registry's OnRemove: an updater that went away
// releases the lock of what it was running (a self-update ends it this way).
// A non-restarting run it held is lost: nothing will report its end.
func (h *TaskHandler) updateRunnerRemoved(id objproto.ConnectionID) {
	h.updates.mu.Lock()
	defer h.updates.mu.Unlock()
	for key, run := range h.updates.runs {
		if run.updater != id {
			continue
		}
		delete(h.updates.runs, key)
		if run.restarts { // its watch goes on
			continue
		}
		run.timer.Stop()
		if run.rec.Command == protocol.UpdateCommandState_Pending {
			run.rec.Command = protocol.UpdateCommandState_Lost
		}
	}
}

// maintRow is the one connected runner that offers a key's operations, and
// what it offers.
type maintRow struct {
	updater RunnerEntry
	entries []MaintTarget
}

// maintUpdaterRows is, per runner key (hex), the one connected runner that
// offers its operations; a key two runners claim has none (refused
// ambiguous_updater).
func maintUpdaterRows(runners []RunnerEntry, keys []RunnerKeyRecord) map[string]maintRow {
	claims := map[string][]maintRow{}
	for _, r := range runners {
		mine := map[string][]MaintTarget{}
		var order []string
		for _, mt := range maintTargets(r) {
			if k, ok := resolveUpdateTarget(mt.Target, r.Key, keys); ok {
				kh := hex.EncodeToString(k)
				if _, seen := mine[kh]; !seen {
					order = append(order, kh)
				}
				mine[kh] = append(mine[kh], mt)
			}
		}
		for _, kh := range order {
			claims[kh] = append(claims[kh], maintRow{updater: r, entries: mine[kh]})
		}
	}
	out := map[string]maintRow{}
	for k, rs := range claims {
		if len(rs) == 1 {
			out[k] = rs[0]
		}
	}
	return out
}
