package server

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/objtrsf/objproto"
)

// runner update — gated on runner_enroll by authority.CentralCap, as runner
// kick (docs/superpowers/specs/2026-12-19-runner-update-design.md §4). The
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

// updaterChoice is who can update key among the connected runners: the
// runners with the feature whose advertised list resolves to it (with the
// string they advertised), and the advertised strings that resolve to no key.
type updaterChoice struct {
	updaters   []RunnerEntry
	strings    []string
	unresolved []string
}

func updatersOf(key ed25519.PublicKey, runners []RunnerEntry, keys []RunnerKeyRecord) updaterChoice {
	var c updaterChoice
	seenUnresolved := map[string]bool{}
	for _, r := range runners {
		if !r.RunnerUpdate {
			continue
		}
		for _, s := range r.UpdateTargets {
			k, ok := resolveUpdateTarget(s, r.Key, keys)
			if !ok {
				if !seenUnresolved[s] {
					seenUnresolved[s] = true
					c.unresolved = append(c.unresolved, s)
				}
				continue
			}
			if key != nil && bytes.Equal(k, key) {
				c.updaters = append(c.updaters, r)
				c.strings = append(c.strings, s)
				break
			}
		}
	}
	sort.Strings(c.unresolved)
	return c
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

// labelIn names a runner in a notification: its key's label among keys,
// else its hostname.
func labelIn(keys []RunnerKeyRecord, key ed25519.PublicKey, hostname string) string {
	for _, k := range keys {
		if key != nil && bytes.Equal(k.Key, key) && k.Label != "" {
			return k.Label
		}
	}
	return hostname
}

func (h *TaskHandler) handleRunnerUpdate(conn ConnHandle, requestID uint32, p gate.Principal, r *protocol.RunnerUpdateRequest) {
	reply := func(status protocol.RunnerUpdateStatus, body *protocol.RunnerUpdateBody) {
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

	prefix := strings.ToLower(string(r.Prefix))
	reach := h.enrollReach(p)
	var matches []RunnerEntry
	if len(prefix) >= 8 && len(prefix) <= 32 {
		for _, e := range h.reachableRunners(reach) {
			if strings.HasPrefix(e.Identity.Hex(), prefix) {
				matches = append(matches, e)
			}
		}
	}
	switch len(matches) {
	case 0:
		reply(protocol.RunnerUpdateStatus_NotFound, nil)
		return
	case 1:
	default:
		reply(protocol.RunnerUpdateStatus_AmbiguousPrefix, nil)
		return
	}
	e := matches[0]
	body := &protocol.RunnerUpdateBody{Runner: keyUser(e)}

	// The unit of an update is the key: every runner of it is on the machine
	// the command updates (spec decision 13), and so are the runners relayed
	// through any of them.
	// The updater is chosen among the runners the caller's runner_enroll
	// reaches, as the target is: a bound enrollment cannot make a runner it
	// does not reach act.
	var tasks []protocol.TaskID
	reachable := h.reachableRunners(reach)
	keys := h.reachableRunnerKeys(reach)
	if e.Key != nil {
		for _, x := range reachable {
			if bytes.Equal(x.Key, e.Key) {
				tasks = append(tasks, activeTaskIDs(x)...)
			}
		}
		for _, x := range reachable {
			if x.Via != nil && x.Via.Key != nil && bytes.Equal(x.Via.Key, e.Key) {
				tasks = append(tasks, activeTaskIDs(x)...)
			}
		}
	} else {
		tasks = activeTaskIDs(e)
	}
	body.SetTasks(tasks)

	choice := updatersOf(e.Key, reachable, keys)
	body.SetUnresolved(updateTargetNames(choice.unresolved))
	users := make([]protocol.RunnerKeyUser, 0, len(choice.updaters))
	for _, u := range choice.updaters {
		users = append(users, keyUser(u))
	}
	switch {
	case e.Key == nil || len(choice.updaters) == 0:
		reply(protocol.RunnerUpdateStatus_NoUpdater, body)
		return
	case len(choice.updaters) > 1:
		body.SetUpdaters(users)
		reply(protocol.RunnerUpdateStatus_AmbiguousUpdater, body)
		return
	}
	updater, target := choice.updaters[0], choice.strings[0]
	body.SetUpdaters(users)

	if len(tasks) > 0 && !r.Force() {
		reply(protocol.RunnerUpdateStatus_InUse, body)
		return
	}
	label := labelIn(keys, e.Key, e.Hostname)
	prevRev := ""
	if e.Build != nil {
		prevRev = string(e.Build.Revision)
	}
	if !h.updates.start(h, hex.EncodeToString(e.Key), label, updater.ID, prevRev) {
		reply(protocol.RunnerUpdateStatus_AlreadyRunning, body)
		return
	}

	by := h.enrolledBy(conn.ConnectionID())
	ru := protocol.RunUpdateRequest{}
	ru.Target.SetName([]byte(target))
	ru.SetBy([]byte(by))
	req := &protocol.RunnerRequest{Kind: protocol.RunnerRequestType_RunUpdate}
	req.SetRunUpdate(ru)
	if err := sendRunnerRequest(updater.Conn, req); err != nil {
		slog.Warn("runner update: send run_update failed", "updater", updater.Identity.Hex(), "err", err)
	}
	slog.Warn("runner update started", "runner", e.Identity.Hex(), "label", label,
		"updater", updater.Identity.Hex(), "target", target, "by", by, "tasks", len(tasks))
	reply(protocol.RunnerUpdateStatus_Started, body)
}

// updateRun is one update the server started: the double-press lock (locked)
// and the watch for the key's return, which outlives the lock.
type updateRun struct {
	label   string
	updater objproto.ConnectionID
	prevRev string
	locked  bool
	timer   *time.Timer
}

// updateWatch holds the runs per key (hex). The zero value is ready.
type updateWatch struct {
	mu   sync.Mutex
	runs map[string]*updateRun
}

// start opens a run for key unless one holds the lock.
func (w *updateWatch) start(h *TaskHandler, key, label string, updater objproto.ConnectionID, prevRev string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.runs == nil {
		w.runs = map[string]*updateRun{}
	}
	if old, ok := w.runs[key]; ok {
		if old.locked {
			return false
		}
		old.timer.Stop()
	}
	window := h.UpdateReturnWindow
	if window == 0 {
		window = defaultUpdateReturnWindow
	}
	run := &updateRun{label: label, updater: updater, prevRev: prevRev, locked: true}
	run.timer = time.AfterFunc(window, func() {
		w.mu.Lock()
		cur, ok := w.runs[key]
		if ok && cur == run {
			delete(w.runs, key)
		}
		w.mu.Unlock()
		if ok && cur == run {
			h.notifyRunnerUpdate(protocol.NotifyLevel_Warn,
				fmt.Sprintf("runner update %s: not back after %s", label, compactWindow(window)))
		}
	})
	w.runs[key] = run
	return true
}

func compactWindow(d time.Duration) string {
	if d >= time.Minute && d%time.Minute == 0 {
		return fmt.Sprintf("%dm", int(d/time.Minute))
	}
	return d.String()
}

// updateEnded is an updater's report: it releases the lock and is notified.
// The watch for the return goes on.
func (h *TaskHandler) updateEnded(updater RunnerEntry, ue protocol.UpdateEnded) {
	target := string(ue.Target.Name)
	var keys []RunnerKeyRecord
	if h.RunnerKeys != nil {
		keys = h.RunnerKeys.List()
	}
	key, ok := resolveUpdateTarget(target, updater.Key, keys)
	label := target
	if ok {
		label = labelIn(keys, key, target)
		h.updates.mu.Lock()
		if run, ok := h.updates.runs[hex.EncodeToString(key)]; ok && run.updater == updater.ID {
			run.locked = false
		}
		h.updates.mu.Unlock()
	}
	updaterLabel := labelIn(keys, updater.Key, updater.Hostname)
	level := protocol.NotifyLevel_Info
	var text string
	switch ue.Outcome {
	case protocol.UpdateOutcome_Exited:
		text = fmt.Sprintf("runner update %s: command exited %d", label, ue.ExitCode)
		if ue.ExitCode != 0 {
			level = protocol.NotifyLevel_Warn
		}
	case protocol.UpdateOutcome_NotConfigured:
		text = fmt.Sprintf("runner update %s: %s's roots file names no such target now", label, updaterLabel)
		level = protocol.NotifyLevel_Warn
	default:
		text = fmt.Sprintf("runner update %s: the command could not be started", label)
		level = protocol.NotifyLevel_Error
	}
	if len(ue.LogPath) > 0 {
		text += fmt.Sprintf(" (log: %s:%s)", updaterLabel, ue.LogPath)
	}
	h.notifyRunnerUpdate(level, text)
}

// updateRunnerAdded is the registry's OnAdd: a runner of a watched key came
// back, which ends the run.
func (h *TaskHandler) updateRunnerAdded(e RunnerEntry) {
	if e.Key == nil {
		return
	}
	key := hex.EncodeToString(e.Key)
	h.updates.mu.Lock()
	run, ok := h.updates.runs[key]
	if ok {
		run.timer.Stop()
		delete(h.updates.runs, key)
	}
	h.updates.mu.Unlock()
	if !ok {
		return
	}
	rev := ""
	if e.Build != nil {
		rev = string(e.Build.Revision)
	}
	short := rev
	if len(short) > 8 {
		short = short[:8]
	}
	if short == "" {
		short = "an unknown build"
	}
	text := fmt.Sprintf("runner update %s: back on %s", run.label, short)
	if rev != "" && rev == run.prevRev {
		text += ", the same build as before"
	}
	h.notifyRunnerUpdate(protocol.NotifyLevel_Info, text)
}

// updateRunnerRemoved is the registry's OnRemove: an updater that went away
// releases the lock of what it was running (a self-update ends it this way).
func (h *TaskHandler) updateRunnerRemoved(id objproto.ConnectionID) {
	h.updates.mu.Lock()
	defer h.updates.mu.Unlock()
	for _, run := range h.updates.runs {
		if run.updater == id {
			run.locked = false
		}
	}
}

// notifyRunnerUpdate emits an operator notification, as fireIdleNotify does.
func (h *TaskHandler) notifyRunnerUpdate(level protocol.NotifyLevel, text string) {
	ts := time.Now().Unix()
	ev := protocol.NotifyEvent{Ts: uint64(ts), Level: level, Origin: protocol.NotifyOrigin_External}
	ev.SetTitle([]byte("runner update"))
	ev.SetText([]byte(text))
	if h.OnNotify != nil {
		ev = h.OnNotify(ev)
	}
	runNotifyHook(h.NotifyHook, notifyHookPayload{
		Level:  level.String(),
		Origin: protocol.NotifyOrigin_External.String(),
		Title:  "runner update",
		Text:   text,
		Ts:     ts,
	}.withIdentity(ev))
}

// updaterRows is, per runner key (hex), the one connected runner that can
// update it; a key two runners claim has none (an update would be refused
// ambiguous_updater).
func updaterRows(runners []RunnerEntry, keys []RunnerKeyRecord) map[string]RunnerEntry {
	claims := map[string][]RunnerEntry{}
	for _, r := range runners {
		if !r.RunnerUpdate {
			continue
		}
		mine := map[string]bool{} // "self" and its own label name one key once
		for _, s := range r.UpdateTargets {
			if k, ok := resolveUpdateTarget(s, r.Key, keys); ok {
				kh := hex.EncodeToString(k)
				if !mine[kh] {
					mine[kh] = true
					claims[kh] = append(claims[kh], r)
				}
			}
		}
	}
	out := map[string]RunnerEntry{}
	for k, rs := range claims {
		if len(rs) == 1 {
			out[k] = rs[0]
		}
	}
	return out
}
