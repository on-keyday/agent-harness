package server

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
)

func boolPtr(b bool) *bool { return &b }

func createForMode(t *testing.T, s *TaskStore, repo string, layout *LayoutChoice, mode protocol.RunMode) string {
	t.Helper()
	run := RunSpec{Mode: mode, Layout: layout}
	if mode == protocol.RunMode_Background {
		run.Cond = RunConditions{Deadline: time.Hour}
	}
	id, err := s.CreateWithinLimits(gate.RecordOnBy(gate.TestPermit[gate.RecordOnClause]("", 0)), repo, "p", protocol.TaskKind_Interactive, protocol.ClientKind_Cli,
		protocol.TaskID{}, "", protocol.RunnerSelector{}, nil, authority.Grant{}, "claude", run)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

var rid = protocol.RunnerID{Id: [16]byte{0x71}}

func TestModeStampedAtFirstAssignFromRoot(t *testing.T) {
	s := NewTaskStore()
	id := createForMode(t, s, "/n", nil, protocol.RunMode_Foreground)
	s.Assign(id, rid, "", &WorkMode{NoWorktree: true, Inject: false}, true)
	e, _ := s.Get(id)
	if e.Mode == nil || !e.Mode.NoWorktree || e.Mode.Inject || e.SkillsInjected {
		t.Fatalf("mode = %+v skills = %v; want the root's {no worktree, no inject}", e.Mode, e.SkillsInjected)
	}
}

// The next run on a runner whose root changed mode keeps the task's mode.
func TestModeKeptAcrossResume(t *testing.T) {
	s := NewTaskStore()
	id := createForMode(t, s, "/r", nil, protocol.RunMode_Foreground)
	s.Assign(id, rid, "", &WorkMode{NoWorktree: false, Inject: true}, true)
	s.Assign(id, rid, "", &WorkMode{NoWorktree: true, Inject: false}, false)
	e, _ := s.Get(id)
	if e.Mode == nil || e.Mode.NoWorktree || !e.Mode.Inject || !e.SkillsInjected {
		t.Fatalf("mode = %+v skills = %v; want the first run's", e.Mode, e.SkillsInjected)
	}
}

func TestChosenModeOnCreate(t *testing.T) {
	s := NewTaskStore()
	id := createForMode(t, s, "/r", &LayoutChoice{Worktree: boolPtr(false), Inject: boolPtr(true)}, protocol.RunMode_Foreground)
	s.Assign(id, rid, "", &WorkMode{NoWorktree: false, Inject: true}, true)
	if e, _ := s.Get(id); e.Mode == nil || !e.Mode.NoWorktree {
		t.Fatalf("mode = %+v, want the opener's choice", e.Mode)
	}
}

// An old runner declares no per-root modes: the task gets none recorded and
// the runner-wide skills flag, as before.
func TestOldRunnerLeavesModeUnrecorded(t *testing.T) {
	s := NewTaskStore()
	id := createForMode(t, s, "/r", nil, protocol.RunMode_Foreground)
	s.Assign(id, rid, "", nil, true)
	if e, _ := s.Get(id); e.Mode != nil || !e.SkillsInjected {
		t.Fatalf("mode = %+v skills = %v; want none and the runner-wide value", e.Mode, e.SkillsInjected)
	}
}

// Review Focus 3: a queued background task's choice survives a restart
// before it is placed.
func TestQueuedChoiceSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.log")
	w, err := OpenWAL(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewTaskStore()
	s.SetWAL(w)
	id := createForMode(t, s, "/r", &LayoutChoice{Worktree: boolPtr(false), Inject: boolPtr(true)}, protocol.RunMode_Background)
	_ = w.Close()
	events, _, err := ReadWAL(path)
	if err != nil {
		t.Fatal(err)
	}
	r := NewTaskStore()
	r.ReplayEvents(events)
	r.Assign(id, rid, "", &WorkMode{NoWorktree: false, Inject: true}, true)
	if e, _ := r.Get(id); e.Mode == nil || !e.Mode.NoWorktree {
		t.Fatalf("mode after replay = %+v, want the queued choice", e.Mode)
	}
}

func TestAssignedModeSurvivesReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.log")
	w, err := OpenWAL(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewTaskStore()
	s.SetWAL(w)
	id := createForMode(t, s, "/r", nil, protocol.RunMode_Foreground)
	s.Assign(id, rid, "", &WorkMode{NoWorktree: true, Inject: true}, true)
	_ = w.Close()
	events, _, _ := ReadWAL(path)
	r := NewTaskStore()
	r.ReplayEvents(events)
	if e, _ := r.Get(id); e.Mode == nil || !e.Mode.NoWorktree || !e.Mode.Inject {
		t.Fatalf("mode after replay = %+v", e.Mode)
	}
}

// Review Focus 2: a task recorded before modes existed is read from where
// it ran.
func TestLegacyModeInferred(t *testing.T) {
	for _, tc := range []struct {
		dir  string
		want *WorkMode
	}{
		{"/r", &WorkMode{NoWorktree: true, Inject: false}},
		{"/r/.harness-worktrees/ab", &WorkMode{NoWorktree: false, Inject: false}},
		{"", nil},
	} {
		e := TaskEntry{RepoPath: "/r", WorktreeDir: tc.dir}
		got := e.recordedMode()
		if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
			t.Errorf("WorktreeDir %q: mode %+v, want %+v", tc.dir, got, tc.want)
		}
	}
}

func TestRequestsCarryMode(t *testing.T) {
	m := &WorkMode{NoWorktree: true, Inject: true}
	g := runnerGitRequest(&protocol.GitQueryRequest{}, "/r", 1, m)
	if !g.ModePresent() || !g.NoWorktree() {
		t.Fatal("git query request lost the mode")
	}
	if g2 := runnerGitRequest(&protocol.GitQueryRequest{}, "/r", 1, nil); g2.ModePresent() {
		t.Fatal("git query request claims a mode the task has none of")
	}
	tr := runnerTranscriptRequest(protocol.TaskID{}, protocol.TranscriptOp_Get, nil, nil, "/r", false, 1, m)
	if !tr.ModePresent() || !tr.NoWorktree() {
		t.Fatal("transcript request lost the mode")
	}
	env, _ := runnerExecRunMessages(&protocol.ExecRunBody{}, &protocol.ExecRunRequest{}, 1, "/r", 2, 3, [16]byte{}, m)
	if !env.ModePresent() || !env.NoWorktree() {
		t.Fatal("exec run request lost the mode")
	}
}

func TestOpenExecModeOnlyToDeclaringRunner(t *testing.T) {
	m := &WorkMode{NoWorktree: true, Inject: false}
	var oer protocol.OpenExecRunnerRequest
	setOpenExecMode(&oer, RunnerEntry{}, m)
	if oer.ModePresent() {
		t.Fatal("a runner without per-root modes was sent a mode")
	}
	setOpenExecMode(&oer, RunnerEntry{RootModes: []protocol.TaskWorkMode{{}}}, m)
	if got := oer.Mode(); !oer.ModePresent() || got == nil || !got.NoWorktree() || got.Inject() {
		t.Fatalf("declaring runner: mode %+v present %v", got, oer.ModePresent())
	}
	var none protocol.OpenExecRunnerRequest
	setOpenExecMode(&none, RunnerEntry{RootModes: []protocol.TaskWorkMode{{}}}, nil)
	if none.ModePresent() {
		t.Fatal("a task without a recorded mode sent one")
	}
}

// A choice naming one half takes the other from the root's mode.
func TestPartialChoiceFillsFromRoot(t *testing.T) {
	s := NewTaskStore()
	id := createForMode(t, s, "/r", &LayoutChoice{Inject: boolPtr(false)}, protocol.RunMode_Foreground)
	s.Assign(id, rid, "", &WorkMode{NoWorktree: true, Inject: true}, true)
	if e, _ := s.Get(id); e.Mode == nil || !e.Mode.NoWorktree || e.Mode.Inject {
		t.Fatalf("mode = %+v, want the root's worktree mode with inject off", e.Mode)
	}
}

// A resume's choice applies over the recorded mode, not the root's.
func TestChosenModeOnResumeReplaces(t *testing.T) {
	s := NewTaskStore()
	id := createForMode(t, s, "/r", nil, protocol.RunMode_Foreground)
	s.Assign(id, rid, "", &WorkMode{NoWorktree: false, Inject: true}, true)
	s.mu.Lock()
	s.tasks[id].applyRunSpec(RunSpec{Layout: &LayoutChoice{Worktree: boolPtr(false)}}, 0)
	s.mu.Unlock()
	s.Assign(id, rid, "", &WorkMode{NoWorktree: false, Inject: false}, false)
	if e, _ := s.Get(id); e.Mode == nil || !e.Mode.NoWorktree || !e.Mode.Inject {
		t.Fatalf("mode = %+v, want no worktree with the recorded inject", e.Mode)
	}
}
