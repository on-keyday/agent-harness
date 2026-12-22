package runner

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// fakeFile is the watched path: its content and the stamp a Stat reports.
type fakeFile struct {
	data    string
	mod     time.Time
	missing bool
}

type fakeInfo struct {
	size int64
	mod  time.Time
}

func (f fakeInfo) Name() string       { return "roots.json" }
func (f fakeInfo) Size() int64        { return f.size }
func (f fakeInfo) Mode() fs.FileMode  { return 0o644 }
func (f fakeInfo) ModTime() time.Time { return f.mod }
func (f fakeInfo) IsDir() bool        { return false }
func (f fakeInfo) Sys() any           { return nil }

type watchRig struct {
	file   *fakeFile
	sent   []protocol.RunnerConfig
	sendFn func(protocol.RunnerConfig) error
	w      *RootsWatcher
	st     *RootsState
	clock  time.Time
}

func newWatchRig(t *testing.T, initial string) *watchRig {
	t.Helper()
	r := &watchRig{clock: time.Unix(1000, 0)}
	r.file = &fakeFile{data: initial, mod: r.clock}
	c, err := ParseRootsConfig([]byte(initial))
	if err != nil {
		t.Fatal(err)
	}
	r.st = NewRootsState(c, 4)
	r.w = NewRootsWatcher("/cfg/roots.json", r.st, func(c protocol.RunnerConfig) error {
		if r.sendFn != nil {
			if err := r.sendFn(c); err != nil {
				return err
			}
		}
		r.sent = append(r.sent, c)
		return nil
	}, nil)
	r.w.Stat = func(string) (os.FileInfo, error) {
		if r.file.missing {
			return nil, fs.ErrNotExist
		}
		return fakeInfo{size: int64(len(r.file.data)), mod: r.file.mod}, nil
	}
	r.w.Read = func(string) ([]byte, error) {
		if r.file.missing {
			return nil, fs.ErrNotExist
		}
		return []byte(r.file.data), nil
	}
	r.w.Prime()
	return r
}

func (r *watchRig) write(data string) {
	r.clock = r.clock.Add(time.Second)
	r.file.data, r.file.mod, r.file.missing = data, r.clock, false
}

func paths(c RootsConfig) string {
	var p []string
	for _, r := range c.Roots {
		p = append(p, r.Path)
	}
	return strings.Join(p, ",")
}

var (
	fileA  = osRoots(`{"roots":[{"path":"/a"}]}`)
	fileAB = osRoots(`{"max_tasks":9,"roots":[{"path":"/a"},{"path":"/b","worktree":false}]}`)
)

// R2: a change is read once its stat held still for two polls.
func TestWatcherAppliesAfterTwoEqualPolls(t *testing.T) {
	r := newWatchRig(t, fileA)
	r.w.Poll()
	if len(r.sent) != 0 {
		t.Fatal("sent with no change")
	}
	r.write(fileAB)
	r.w.Poll()
	if paths(r.st.Load()) != osRoots("/a") || len(r.sent) != 0 {
		t.Fatal("applied on the first poll that saw the change")
	}
	r.w.Poll()
	if got := r.st.Load(); paths(got) != osRoots("/a,/b") || got.MaxTasks != 9 {
		t.Fatalf("not applied: %+v", got)
	}
	if len(r.sent) != 1 || r.sent[0].ErrorPresent() || r.sent[0].MaxTasks != 9 || len(r.sent[0].AllowedRoots) != 2 {
		t.Fatalf("sent %+v", r.sent)
	}
	r.w.Poll()
	r.w.Poll()
	if len(r.sent) != 1 {
		t.Fatal("applied again with no change")
	}
}

func TestWatcherWaitsWhileWriting(t *testing.T) {
	r := newWatchRig(t, fileA)
	for i := 0; i < 5; i++ {
		r.write(fileAB[:10+i])
		r.w.Poll()
	}
	if len(r.sent) != 0 || paths(r.st.Load()) != osRoots("/a") {
		t.Fatalf("read a file still being written: %+v", r.sent)
	}
}

// R3, R4: a bad file changes nothing; its reason is sent once; a good file
// clears it.
func TestWatcherBadFileKeepsState(t *testing.T) {
	r := newWatchRig(t, fileA)
	r.write(`{"roots":[`)
	r.w.Poll()
	r.w.Poll()
	if paths(r.st.Load()) != osRoots("/a") {
		t.Fatal("a bad file changed the roots")
	}
	if len(r.sent) != 1 || !r.sent[0].ErrorPresent() || len(r.sent[0].AllowedRoots) != 1 {
		t.Fatalf("sent %+v", r.sent)
	}
	r.write(`{"roots":[`) // touched again, same failure
	r.w.Poll()
	r.w.Poll()
	if len(r.sent) != 1 {
		t.Fatal("the same reason was sent twice")
	}
	r.write(fileAB)
	r.w.Poll()
	r.w.Poll()
	if n := len(r.sent); n != 2 || r.sent[1].ErrorPresent() {
		t.Fatalf("a good file did not clear the reason: %+v", r.sent)
	}
}

func TestWatcherReasonTruncated(t *testing.T) {
	r := newWatchRig(t, fileA)
	r.write(`{"roots":[{"path":"` + strings.Repeat("x", 400) + `"}]}`) // relative path: an error quoting it
	r.w.Poll()
	r.w.Poll()
	if len(r.sent) != 1 || r.sent[0].Error() == nil || len(*r.sent[0].Error()) > 256 {
		t.Fatalf("reason not truncated: %+v", r.sent)
	}
}

// Review Focus 1: an editor that saves by renaming a new file over the path.
func TestWatcherRenameSave(t *testing.T) {
	r := newWatchRig(t, fileA)
	r.write(fileAB) // a new inode at the path: new ModTime and size
	r.w.Poll()
	r.w.Poll()
	r.w.Poll()
	if len(r.sent) != 1 || paths(r.st.Load()) != osRoots("/a,/b") {
		t.Fatalf("rename save: %+v", r.sent)
	}
}

// Review Focus 2: deleted, then written.
func TestWatcherMissingThenWritten(t *testing.T) {
	r := newWatchRig(t, fileA)
	r.file.missing = true
	r.w.Poll()
	r.w.Poll()
	if len(r.sent) != 1 || r.sent[0].Error() == nil || !strings.Contains(string(*r.sent[0].Error()), "/cfg/roots.json") {
		t.Fatalf("missing file: %+v", r.sent)
	}
	if paths(r.st.Load()) != osRoots("/a") {
		t.Fatal("a missing file changed the roots")
	}
	r.write(fileAB)
	r.w.Poll()
	r.w.Poll()
	if len(r.sent) != 2 || r.sent[1].ErrorPresent() || paths(r.st.Load()) != osRoots("/a,/b") {
		t.Fatalf("rewritten: %+v", r.sent)
	}
}

// Review Focus 3: a failure while disconnected reaches the server after the
// next connection's hello; so does one the old connection already carried.
func TestWatcherResendsAfterConnect(t *testing.T) {
	r := newWatchRig(t, fileA)
	r.sendFn = func(protocol.RunnerConfig) error { return ErrNoConnection }
	r.write(`{"roots":[`)
	r.w.Poll()
	r.w.Poll()
	if len(r.sent) != 0 {
		t.Fatal("recorded a send that failed")
	}
	r.sendFn = nil
	r.w.OnConnected()
	if len(r.sent) != 1 || !r.sent[0].ErrorPresent() {
		t.Fatalf("after connect: %+v", r.sent)
	}
	r.w.OnConnected() // a later reconnect: the new registration lacks it too
	if len(r.sent) != 2 || !r.sent[1].ErrorPresent() {
		t.Fatalf("after a second connect: %+v", r.sent)
	}
	r.write(fileA)
	r.w.Poll()
	r.w.Poll()
	sent := len(r.sent)
	r.w.OnConnected()
	// Every answered connection gets the current configuration once: a
	// reread that landed between the hello's build and its answer was not
	// sendable, and the hello carried the roots from before it.
	if len(r.sent) != sent+1 || r.sent[sent].ErrorPresent() {
		t.Fatalf("on connect with no reason: %+v", r.sent[sent:])
	}
}

type smallSender struct {
	mockSender
	max int
}

func (s *smallSender) MaxDatagramSize() int      { return s.max }
func (s *smallSender) ID() objproto.ConnectionID { return objproto.ConnectionID{Transport: "udp"} }

// One datagram: an oversized config is refused, not sent.
func TestSendControlChecksSize(t *testing.T) {
	reg := NewTaskRegistry()
	small := &smallSender{max: 100}
	reg.setSender(small)
	if err := reg.sendControl(make([]byte, 101)); err == nil {
		t.Fatal("an oversized control message was accepted")
	}
	if len(small.sent) != 0 {
		t.Fatal("an oversized control message was sent")
	}
	if err := reg.sendControl(make([]byte, 50)); err != nil || len(small.sent) != 1 {
		t.Fatalf("a small one: %v", err)
	}
	if err := NewTaskRegistry().sendControl([]byte{1}); !errors.Is(err, ErrNoConnection) {
		t.Fatalf("no connection: %v", err)
	}
}

// The bytes SendRunnerConfig puts on the connection are a runner control
// message, framed as every other runner message: the AppKind byte, then the
// RunnerMessage. Found live: without the byte the server read the message
// kind as an AppKind, called it outside the runner's role and dropped the
// connection.
func TestSendRunnerConfigFramesAsRunnerControl(t *testing.T) {
	reg := NewTaskRegistry()
	ms := &mockSender{}
	reg.setSender(ms)
	reg.markHelloSeen(ms)
	if err := reg.SendRunnerConfig(RunnerConfigOf(rootsAt("/a"), "")); err != nil {
		t.Fatal(err)
	}
	if len(ms.sent) != 1 || len(ms.sent[0]) < 2 || ms.sent[0][0] != byte(appwire.AppKind_RunnerControl) {
		t.Fatalf("sent %v, want the RunnerControl byte first", ms.sent)
	}
	var m protocol.RunnerMessage
	if err := m.DecodeExact(ms.sent[0][1:]); err != nil || m.Kind != protocol.RunnerMessageType_RunnerConfig {
		t.Fatalf("decode: kind %v err %v", m.Kind, err)
	}
}

// A runner_config goes only on a connection whose hello the server answered:
// the server closes a connection whose first message is not its
// authentication (found by review).
func TestRunnerConfigWaitsForHello(t *testing.T) {
	reg := NewTaskRegistry()
	ms := &mockSender{}
	reg.setSender(ms)
	if err := reg.SendRunnerConfig(RunnerConfigOf(rootsAt("/a"), "")); !errors.Is(err, ErrNoConnection) || len(ms.sent) != 0 {
		t.Fatalf("before the hello's answer: err %v, sent %d", err, len(ms.sent))
	}
	reg.markHelloSeen(ms)
	if err := reg.SendRunnerConfig(RunnerConfigOf(rootsAt("/a"), "")); err != nil || len(ms.sent) != 1 {
		t.Fatalf("after: err %v, sent %d", err, len(ms.sent))
	}
	next := &mockSender{}
	reg.setSender(next) // a reconnect: not answered yet
	if err := reg.SendRunnerConfig(RunnerConfigOf(rootsAt("/a"), "")); !errors.Is(err, ErrNoConnection) || len(next.sent) != 0 {
		t.Fatalf("a new connection before its answer: err %v, sent %d", err, len(next.sent))
	}
	reg.markHelloSeen(ms) // a late answer for the old connection changes nothing
	if err := reg.SendRunnerConfig(RunnerConfigOf(rootsAt("/a"), "")); !errors.Is(err, ErrNoConnection) {
		t.Fatalf("the old connection's answer opened the new one: %v", err)
	}
}
