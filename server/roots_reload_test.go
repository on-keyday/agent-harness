package server

import (
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func runnerConfigMsg(paths []string, modes []protocol.TaskWorkMode, maxTasks uint16, errText string) *protocol.RunnerMessage {
	var c protocol.RunnerConfig
	c.MaxTasks = maxTasks
	roots := make([]protocol.AllowedRoot, len(paths))
	for i, p := range paths {
		roots[i].SetPath([]byte(p))
	}
	c.SetAllowedRoots(roots)
	c.SetRootModes(modes)
	c.SetSkillsInjected(true)
	if errText != "" {
		c.SetErrorPresent(true)
		c.SetError([]byte(errText))
	}
	m := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_RunnerConfig}
	m.SetRunnerConfig(c)
	return m
}

// reloadRig is one runner registered by its hello on a handler wired as the
// server wires it.
type reloadRig struct {
	h       *TaskHandler
	rh      *RunnerHandler
	conn    *fakeConn
	changes int
	updated []RunnerEntry
}

func newReloadRig(t *testing.T, paths []string, maxTasks uint16) *reloadRig {
	t.Helper()
	h := newTestHandler(t)
	r := &reloadRig{h: h, conn: &fakeConn{id: buildTestCID("ws:127.0.0.1:8539-91")}}
	r.rh = &RunnerHandler{Registry: h.Registry, Tasks: h.Tasks, Now: time.Now, Facts: gateFacts{h},
		OnChange:        func() { r.changes++ },
		OnRunnerUpdated: func(e RunnerEntry) { r.updated = append(r.updated, e) }}
	modes := make([]protocol.TaskWorkMode, len(paths))
	for i := range modes {
		modes[i] = workMode(false, true)
	}
	hello := helloWithRoots(paths, modes)
	hello.MaxTasks = maxTasks
	hello.RunnerId.Id[0] = 0x91
	m := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_Hello}
	m.SetHello(hello)
	r.rh.Handle(r.conn, encodeRunnerMessage(t, m))
	if _, ok := h.Registry.Get(r.conn.id); !ok {
		t.Fatal("the hello did not register the runner")
	}
	return r
}

func (r *reloadRig) send(t *testing.T, m *protocol.RunnerMessage) RunnerEntry {
	t.Helper()
	r.rh.Handle(r.conn, encodeRunnerMessage(t, m))
	e, _ := r.h.Registry.Get(r.conn.id)
	return e
}

// Roots-reload spec §5.4: runner_config replaces roots, modes, skills,
// max_tasks and the error, and nothing else.
func TestRunnerConfigReplacesEntry(t *testing.T) {
	r := newReloadRig(t, []string{"/a"}, 2)
	if !r.h.Registry.BindTask(r.conn.id, "t1") {
		t.Fatal("bind")
	}
	e := r.send(t, runnerConfigMsg([]string{"/a", "/b"}, []protocol.TaskWorkMode{workMode(false, true), workMode(true, true)}, 9, "bad edit"))
	if len(e.AllowedRoots) != 2 || e.MaxTasks != 9 || !e.SkillsInjected || e.RootsFileError != "bad edit" {
		t.Fatalf("entry %+v", e)
	}
	if m, ok := e.rootMode("/b"); !ok || !m.NoWorktree() {
		t.Fatalf("mode of /b: %+v %v", m, ok)
	}
	if _, ok := e.ActiveTasks["t1"]; !ok {
		t.Fatal("an active task was dropped")
	}
	if r.changes == 0 || len(r.updated) == 0 {
		t.Fatalf("OnChange %d, updates %d", r.changes, len(r.updated))
	}
	if e := r.send(t, runnerConfigMsg([]string{"/a"}, []protocol.TaskWorkMode{workMode(false, true)}, 0, "")); e.RootsFileError != "" || e.MaxTasks != 1 {
		t.Fatalf("an error-less config: error %q max %d (0 reads as 1)", e.RootsFileError, e.MaxTasks)
	}
}

func TestRunnerConfigPlacement(t *testing.T) {
	r := newReloadRig(t, []string{"/a"}, 2)
	if len(r.h.Registry.Candidates("/b", protocol.RunnerSelector{}, placedTask{})) != 0 {
		t.Fatal("a candidate for a repo no runner serves")
	}
	r.send(t, runnerConfigMsg([]string{"/a", "/b"}, []protocol.TaskWorkMode{workMode(false, true), workMode(false, true)}, 2, ""))
	if len(r.h.Registry.Candidates("/b", protocol.RunnerSelector{}, placedTask{})) != 1 {
		t.Fatal("an added root finds no candidate")
	}
	r.send(t, runnerConfigMsg([]string{"/b"}, []protocol.TaskWorkMode{workMode(false, true)}, 2, ""))
	if len(r.h.Registry.Candidates("/a", protocol.RunnerSelector{}, placedTask{})) != 0 {
		t.Fatal("a removed root is still a candidate")
	}
}

// R7: a lowered max_tasks stops nothing and refuses the next.
func TestLoweredMaxTasksAdmission(t *testing.T) {
	r := newReloadRig(t, []string{"/a"}, 2)
	r.h.Registry.BindTask(r.conn.id, "t1")
	r.h.Registry.BindTask(r.conn.id, "t2")
	e := r.send(t, runnerConfigMsg([]string{"/a"}, []protocol.TaskWorkMode{workMode(false, true)}, 1, ""))
	if len(e.ActiveTasks) != 2 {
		t.Fatalf("active %d after lowering, want 2", len(e.ActiveTasks))
	}
	if r.h.Registry.BindTask(r.conn.id, "t3") {
		t.Fatal("a slot over the lowered max_tasks")
	}
}

// Review Focus 5: a recorded task keeps its mode when its root's mode flips;
// a new task takes the new one.
func TestInjectFlipAffectsNewTasksOnly(t *testing.T) {
	r := newReloadRig(t, []string{"/a"}, 4)
	e, _ := r.h.Registry.Get(r.conn.id)
	old := createForMode(t, r.h.Tasks, "/a", nil, protocol.RunMode_Foreground)
	r.h.Tasks.Assign(old, e.Identity, RunnerHost{}, "", workModeOf(e, "/a"), e.SkillsInjected)
	e = r.send(t, runnerConfigMsg([]string{"/a"}, []protocol.TaskWorkMode{workMode(false, false)}, 4, ""))
	fresh := createForMode(t, r.h.Tasks, "/a", nil, protocol.RunMode_Foreground)
	r.h.Tasks.Assign(fresh, e.Identity, RunnerHost{}, "", workModeOf(e, "/a"), e.SkillsInjected)
	if o, _ := r.h.Tasks.Get(old); o.Mode == nil || !o.Mode.Inject {
		t.Fatalf("the recorded task's mode changed: %+v", o.Mode)
	}
	if f, _ := r.h.Tasks.Get(fresh); f.Mode == nil || f.Mode.Inject {
		t.Fatalf("a new task did not take the new mode: %+v", f.Mode)
	}
}

func TestRunnerInfoCarriesRootsFileError(t *testing.T) {
	r := newReloadRig(t, []string{"/a"}, 1)
	e := r.send(t, runnerConfigMsg([]string{"/a"}, []protocol.TaskWorkMode{workMode(false, true)}, 1, "why"))
	info := toRunnerInfo(e)
	if g := info.RootsFileError(); !info.RootsFileErrorPresent() || g == nil || string(*g) != "why" {
		t.Fatalf("info error %v", g)
	}
	e = r.send(t, runnerConfigMsg([]string{"/a"}, []protocol.TaskWorkMode{workMode(false, true)}, 1, ""))
	if info := toRunnerInfo(e); info.RootsFileErrorPresent() {
		t.Fatal("a cleared error still in the info")
	}
}

// Review Focus 4 (R10): a re-adoption binds every held task, past max_tasks.
func TestReadoptBindsPastMaxTasks(t *testing.T) {
	srv, reg, store, identity, cid, taskID := readoptFixture(t)
	e, _ := reg.Get(cid)
	reg.mu.Lock()
	reg.runners[cid].MaxTasks = 1
	reg.runners[cid].ActiveTasks["other"] = struct{}{}
	reg.mu.Unlock()
	_ = e
	srv.readoptHeldTasks(identity, heldReportFor(t, store, identity, taskID))
	got, _ := reg.Get(cid)
	if _, ok := got.ActiveTasks[taskID]; !ok {
		t.Fatalf("a held task re-adopted past max_tasks was left unbound: %v", got.ActiveTasks)
	}
}
