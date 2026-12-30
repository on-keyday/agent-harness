package runner

import (
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/internal/testsh"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/trsf"
)

// finishHookSender calls onFinished, once, inside the send of the first
// TaskFinished: the moment from which the server lets the task be resumed.
type finishHookSender struct {
	*mockSender
	t          *testing.T
	onFinished func()
}

func (f *finishHookSender) Send(data []byte) error {
	err := f.mockSender.Send(data)
	if hook := f.onFinished; hook != nil && decodeRunnerMsg(f.t, data).Kind == protocol.RunnerMessageType_TaskFinished {
		f.onFinished = nil
		hook()
	}
	return err
}

// A run reports its end before it cleans up. A resume that arrives on that
// report must keep its registry entry (a cancel finds the run through it) and
// its worktree, which the ending run removes when it is clean.
func TestResumeOnTheFinishedReportKeepsItsEntryAndWorktree(t *testing.T) {
	repo := initRepo(t)
	gate, out := filepath.Join(t.TempDir(), "gate"), filepath.Join(t.TempDir(), "out")
	ps, err := NewProfileSet(AgentProfile{
		Name:        "default",
		Bin:         testsh.Shell(t),
		OneshotArgv: []string{"-c", "exit 0", "sh", "{prompt}"},
		ResumeOneshotArgv: []string{"-c", `while [ ! -e ` + testsh.Word(gate) + ` ]; do sleep 0.02; done; cat README > ` +
			testsh.Word(out), "sh", "{prompt}"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	lookup := &fakeBidiLookup{
		streams: map[trsf.StreamID]trsf.BidirectionalStream{},
		recv:    map[trsf.StreamID]trsf.ReceiveStream{},
	}
	open := func(id trsf.StreamID, resume bool) *protocol.OpenExecRunnerRequest {
		held := &heldStream{noopBidiStream: &noopBidiStream{streamID: id}, release: make(chan struct{})}
		t.Cleanup(held.Cancel)
		lookup.streams[id] = held
		lookup.recv[id+1] = &promptRecv{data: promptBodyBytes("p")}
		oer := &protocol.OpenExecRunnerRequest{StreamId: uint64(id)}
		oer.TaskId.Id[0] = 0xE1
		oer.SetRepoPath([]byte(repo))
		oer.SetOneshot(true)
		oer.SetNoPty(true)
		oer.SetResumeConversation(resume)
		oer.SetPromptPresent(true)
		oer.SetPromptStreamId(uint64(id + 1))
		return oer
	}
	first, second := open(100, false), open(200, true)
	taskIDHex := hex.EncodeToString(first.TaskId.Id[:])

	ms := &finishHookSender{mockSender: &mockSender{}, t: t}
	s := &Session{AllowedRoots: []string{repo}, Profiles: ps, Sender: ms, Streams: lookup, Now: time.Now}
	running := func() bool {
		e, _ := s.registry().get(taskIDHex)
		return e != nil && e.started.Load() && !e.exited.Load()
	}
	waitRunning := func(limit time.Duration) bool {
		for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if running() {
				return true
			}
		}
		return false
	}
	resumed := make(chan struct{})
	ms.onFinished = func() {
		go func() { defer close(resumed); s.handleOpenExec(context.Background(), second) }()
		// Give a resume that does not wait the time to get going, so that the
		// first run's cleanup lands on it.
		waitRunning(time.Second)
	}
	s.handleOpenExec(context.Background(), first)

	if !waitRunning(5 * time.Second) {
		t.Error("the resumed run is not in the registry: no cancel would reach it")
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-resumed:
	case <-time.After(5 * time.Second):
		t.Fatal("the resumed run did not end")
	}
	if got, err := os.ReadFile(out); err != nil || string(got) != "x\n" {
		t.Errorf("the resumed agent read its worktree's README as %q, %v", got, err)
	}
}

// A cancel that arrives while a resume waits for the run before it is for the
// resume, whose start it must refuse.
func TestCancelWhileWaitingForThePreviousRunReachesTheResume(t *testing.T) {
	r := NewTaskRegistry()
	old := &taskEntry{cancel: func() {}, over: make(chan struct{})}
	if !r.putUnlessCancelled("t1", old) {
		t.Fatal("the first run was refused")
	}
	r.beginPending("t1")
	if r.awaitPreviousRun(context.Background(), "t1", 10*time.Millisecond) {
		t.Fatal("did not wait for a run that has not cleaned up")
	}
	r.cancelTask("t1")
	r.remove("t1", old)
	r.runOver("t1", old)
	if !r.awaitPreviousRun(context.Background(), "t1", 10*time.Millisecond) {
		t.Fatal("still waiting for a run that has cleaned up")
	}
	if r.putUnlessCancelled("t1", &taskEntry{cancel: func() {}, over: make(chan struct{})}) {
		t.Fatal("the cancelled resume was started")
	}
}
