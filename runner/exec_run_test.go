package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/trsf"
)

// The gate is the DIRECTORY existing, not the task's status: a task that ended
// dirty keeps its worktree and is a valid target, while one that ended clean
// had it removed and is not.
func TestExecRunDir(t *testing.T) {
	s := &Session{}
	repo := t.TempDir()
	id := "0123456789abcdef0123456789abcdef"
	wt := filepath.Join(repo, ".harness-worktrees", id)

	dir, ok := s.execRunDir(repo, id, false)
	if dir != wt {
		t.Errorf("dir = %q, want the task's worktree %q", dir, wt)
	}
	if ok {
		t.Fatal("a repo with no worktrees must report none")
	}

	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	// A directory alone is NOT enough: an orphan left by a crashed cleanup
	// exists and holds no .git, and a command run in it would act on something
	// that is not the task's tree while reporting success. Same predicate
	// git_query uses (isWorktreeRoot).
	if _, ok := s.execRunDir(repo, id, false); ok {
		t.Error("a directory with no .git entry must not count as a worktree")
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: /elsewhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.execRunDir(repo, id, false); !ok {
		t.Error("a real worktree checkout must be reported")
	}
}

// A plain FILE at the worktree path is not a worktree. Reporting it as one
// would send the runner into an exec with a cwd that cannot be entered, and
// the failure would surface as an opaque chdir error instead of no_worktree.
func TestExecRunDirRejectsAFile(t *testing.T) {
	s := &Session{}
	repo := t.TempDir()
	id := "ffffffffffffffffffffffffffffffff"
	wt := filepath.Join(repo, ".harness-worktrees", id)
	if err := os.MkdirAll(filepath.Dir(wt), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wt, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.execRunDir(repo, id, false); ok {
		t.Error("a plain file must not count as a worktree")
	}
}

// Under NoWorktree the runner never creates one and every task runs directly in
// the repo, so the repo IS the task's working directory. A runner configured
// that way refused every exec until this branch existed — found by running the
// verb against the dummy harness, whose runner is exactly that shape.
func TestExecRunDirNoWorktreeMode(t *testing.T) {
	repo := t.TempDir()
	id := "0123456789abcdef0123456789abcdef"
	s := &Session{}

	dir, ok := s.execRunDir(repo, id, true)
	if dir != repo {
		t.Errorf("dir = %q, want the repo itself %q", dir, repo)
	}
	if !ok {
		t.Error("the repo exists, so an exec has somewhere to run")
	}

	// No .git required here: the repo is the agent's cwd in this mode whether
	// or not it is a checkout, and demanding one would refuse the very setup
	// the mode exists for.
	if _, ok := (&Session{}).execRunDir(filepath.Join(repo, "nope"), id, true); ok {
		t.Error("a repo path that does not exist must still be refused")
	}
}

// take() must hand the cancel over exactly once: a second close_exec_run for
// the same id — the operator pressing kill twice — must not cancel whatever
// reused that id later.
func TestExecCancelsTakeIsOnce(t *testing.T) {
	var c execCancels
	calls := 0
	c.put(7, func() { calls++ })

	if cancel := c.take(7); cancel == nil {
		t.Fatal("take on a live id must return the cancel")
	} else {
		cancel()
	}
	if cancel := c.take(7); cancel != nil {
		t.Error("take twice must return nil the second time")
	}
	if calls != 1 {
		t.Errorf("cancel called %d times, want 1", calls)
	}
}

func TestExecCancelsUnknownIDIsNil(t *testing.T) {
	var c execCancels
	if cancel := c.take(1); cancel != nil {
		t.Error("take on an id that was never put must return nil")
	}
	// And the same through the handler, which is what a kill arriving after
	// the exec already finished hits.
	s := &Session{}
	s.handleCloseExecRun(&protocol.CloseExecRunRequest{ExecId: 1})
}

func TestExecCancelsCancelsTheContext(t *testing.T) {
	var c execCancels
	ctx, cancel := context.WithCancel(context.Background())
	c.put(3, cancel)
	c.take(3)()
	select {
	case <-ctx.Done():
	default:
		t.Error("the stored cancel did not cancel its context")
	}
}

// shell_line hands the runner ONE line for ITS OWN shell. The choice is made
// here because this is the only party that knows what the far side has: the ssh
// gateway hard-coded `sh -c` and it worked on one Windows box only because Git
// for Windows had put sh on PATH.
func TestShellLineArgvPicksThePlatformShell(t *testing.T) {
	got, err := shellLineArgv([]string{"echo hi | wc -l"}, false)
	if err != nil {
		t.Fatalf("shellLineArgv: %v", err)
	}
	var want []string
	if runtime.GOOS == "windows" {
		want = []string{"cmd", "/c", "echo hi | wc -l"}
	} else {
		want = []string{"sh", "-c", "echo hi | wc -l"}
	}
	if len(got) != len(want) {
		t.Fatalf("argv = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("argv = %q, want %q", got, want)
		}
	}
}

// The line is passed WHOLE. Splitting it would defeat the point: the caller
// asked for shell interpretation precisely because quotes, pipes and
// redirections are in there.
func TestShellLineArgvDoesNotSplitTheLine(t *testing.T) {
	got, err := shellLineArgv([]string{`echo "one two" > out.txt`}, false)
	if err != nil {
		t.Fatal(err)
	}
	if got[len(got)-1] != `echo "one two" > out.txt` {
		t.Errorf("last element = %q, want the line intact", got[len(got)-1])
	}
}

// Anything but one element is a caller that built an argv AND asked for shell
// interpretation, which cannot both be meant. Refused rather than guessed at:
// picking either reading silently would run something the caller did not write.
func TestShellLineArgvRefusesAnythingButOneElement(t *testing.T) {
	for _, argv := range [][]string{nil, {}, {"sh", "-c", "true"}, {"a", "b"}} {
		if _, err := shellLineArgv(argv, false); err == nil {
			t.Errorf("shellLineArgv(%q) = nil error, want a refusal", argv)
		}
	}
}

// sshd_parent renames the SHELL, so off Windows there is nothing it can mean.
// Refused rather than ignored: a runner that ran the command anyway would
// report success for a property the command does not have, and the caller —
// a bootstrap that checks its own ancestry — would fail later and somewhere
// else.
func TestShellLineArgvRefusesSshdParentOffWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Windows path stages a shim instead of refusing")
	}
	_, err := shellLineArgv([]string{"echo hi"}, true)
	if err == nil {
		t.Fatal("shellLineArgv(sshdParent=true) = nil error, want a refusal naming the platform")
	}
	if !strings.Contains(err.Error(), runtime.GOOS) {
		t.Errorf("error %q does not name the platform it refused on", err)
	}
}

// sshd_parent must not disturb the ordinary path. A runner that started
// staging a shim for every shell line would put an unnecessary file copy in
// front of every `exec --shell`.
func TestShellLineArgvWithoutSshdParentIsUnchanged(t *testing.T) {
	got, err := shellLineArgv([]string{"echo hi"}, false)
	if err != nil {
		t.Fatalf("shellLineArgv: %v", err)
	}
	want := "sh"
	if runtime.GOOS == "windows" {
		want = "cmd"
	}
	if got[0] != want {
		t.Errorf("shell = %q, want %q", got[0], want)
	}
}

func TestExecPtyRefusal(t *testing.T) {
	type in struct {
		req  *protocol.RunnerExecRunRequest
		term []byte
	}
	mk := func(pty, stdin bool, term string) in {
		r := &protocol.RunnerExecRunRequest{}
		r.SetPty(pty)
		r.SetStdinEnabled(stdin)
		return in{r, []byte(term)}
	}
	for _, c := range []struct {
		name string
		req  in
		want string // substring; "" = accepted
	}{
		{"pipe", mk(false, false, ""), ""},
		{"pty", mk(true, true, ""), ""},
		{"pty with term", mk(true, true, "xterm-256color"), ""},
		{"pty without stdin", mk(true, false, ""), "stdin"},
		{"term without pty", mk(false, true, "xterm"), "pty"},
		{"bad term", mk(true, true, "xterm 256"), "term"},
	} {
		got := execPtyRefusal(c.req.req, c.req.term)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: refusal = %q, want %q", c.name, got, c.want)
		}
	}
}

// TERM goes LAST, so it beats whatever BuildAgentEnv inherited: the child's
// exec (os/exec on Unix, go-pty's dedupEnvCase on Windows) keeps the last
// duplicate.
func TestExecPtyEnvAppendsTermOnlyUnderAPty(t *testing.T) {
	base := []string{"TERM=dumb", "PATH=/bin"}
	r := &protocol.RunnerExecRunRequest{}
	r.SetPty(true)
	got := execPtyEnv(append([]string(nil), base...), r, []byte("xterm-256color"))
	if got[len(got)-1] != "TERM=xterm-256color" {
		t.Fatalf("env = %q, want TERM=xterm-256color last", got)
	}
	if got := execPtyEnv(append([]string(nil), base...), r, nil); len(got) != len(base) {
		t.Fatalf("empty term changed the env: %q", got)
	}
}

// The exec id is in the envelope, so a body that never arrives is still
// reported — returning silently would leave the client waiting on the outcome
// forever.
func TestExecRunReportsAnUnreadableBody(t *testing.T) {
	ms := &mockSender{}
	s := &Session{Sender: ms}
	s.handleExecRun(context.Background(), &protocol.RunnerExecRunRequest{ExecId: 5, StreamId: 9, BodyStreamId: 0})
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if len(ms.sent) != 1 {
		t.Fatalf("sent %d messages, want one ExecRunFinished", len(ms.sent))
	}
	var m protocol.RunnerMessage
	if err := m.DecodeExactCopy(ms.sent[0][1:]); err != nil {
		t.Fatal(err)
	}
	fin := m.ExecRunFinished()
	if fin == nil || fin.ExecId != 5 || fin.Kind != protocol.ExecEventKind_Failed || len(fin.Detail) == 0 {
		t.Fatalf("finish = %+v, want failed with a reason for exec 5", fin)
	}
}

type failingRecv struct{ trsf.ReceiveStream }

func (failingRecv) ReadDirect(uint64) ([]byte, bool, error) { return nil, false, errors.New("reset") }

type closingBidi struct {
	trsf.BidirectionalStream
	closed bool
}

func (c *closingBidi) CloseBoth() error { c.closed = true; return nil }

type bodyLookup struct {
	recv trsf.ReceiveStream
	data *closingBidi
}

func (l bodyLookup) GetReceiveStream(trsf.StreamID) trsf.ReceiveStream { return l.recv }
func (l bodyLookup) GetBidirectionalStream(trsf.StreamID) trsf.BidirectionalStream {
	return l.data
}

// A body whose read FAILS mid-way (not only one that was never announced) is
// reported, and the data stream is closed so the server's relay ends too.
func TestExecRunReportsABodyReadFailure(t *testing.T) {
	ms := &mockSender{}
	data := &closingBidi{}
	s := &Session{Sender: ms, Streams: bodyLookup{recv: failingRecv{}, data: data}}
	s.handleExecRun(context.Background(), &protocol.RunnerExecRunRequest{ExecId: 6, StreamId: 9, BodyStreamId: 11})
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if len(ms.sent) != 1 {
		t.Fatalf("sent %d messages, want one ExecRunFinished", len(ms.sent))
	}
	var m protocol.RunnerMessage
	if err := m.DecodeExactCopy(ms.sent[0][1:]); err != nil {
		t.Fatal(err)
	}
	fin := m.ExecRunFinished()
	if fin == nil || fin.ExecId != 6 || fin.Kind != protocol.ExecEventKind_Failed || !strings.Contains(string(fin.Detail), "reset") {
		t.Fatalf("finish = %+v, want failed naming the read error", fin)
	}
	if !data.closed {
		t.Error("the data stream was left open")
	}
}

func execPlaceReq(t *testing.T, host bool, profile string, argv ...string) (*protocol.RunnerExecRunRequest, *protocol.RunnerExecRunBody) {
	t.Helper()
	req := &protocol.RunnerExecRunRequest{}
	req.SetHost(host)
	body := &protocol.RunnerExecRunBody{}
	for _, a := range argv {
		var one protocol.ExecArg
		one.SetArg([]byte(a))
		body.Argv.Argv = append(body.Argv.Argv, one)
	}
	body.Argv.ArgvLen = uint16(len(body.Argv.Argv))
	body.SetAgentProfile([]byte(profile))
	return req, body
}

// Where an exec runs is the runner's own reading of the task's profile
// (exec-place spec P3): through the entry of an isolated profile, on the host
// for one that is not isolated, and nowhere when the profile is isolated with
// no entry or is not this runner's. --host is the request's argv as it is,
// whatever the profile says: the server admitted it through exec_host.
func TestExecPlaceArgv(t *testing.T) {
	ps, err := NewProfileSet(AgentProfile{Name: "plain", Bin: "plain"}, []AgentProfile{
		{Name: "boxed", Bin: "launch", Isolated: true, ExecEntry: []string{"/opt/enter", "--"}},
		{Name: "sealed", Bin: "launch", Isolated: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, profile string
		host          bool
		want          []string
		refusal       string
	}{
		{"not isolated: the host is the task's place", "plain", false, []string{"ls", "-la"}, ""},
		{"the recorded default profile", "", false, []string{"ls", "-la"}, ""},
		{"isolated with an entry: through it", "boxed", false, []string{"/opt/enter", "--", "ls", "-la"}, ""},
		{"isolated with no entry: refused", "sealed", false, nil, "exec --host"},
		{"a profile this runner does not have: refused", "gone", false, nil, "exec --host"},
		{"--host on an isolated profile: the argv as it is", "boxed", true, []string{"ls", "-la"}, ""},
		{"--host with no entry", "sealed", true, []string{"ls", "-la"}, ""},
		{"--host on a profile this runner does not have", "gone", true, []string{"ls", "-la"}, ""},
	} {
		req, body := execPlaceReq(t, tc.host, tc.profile, "ls", "-la")
		got, why := execPlaceArgv(ps, req, body)
		if tc.refusal != "" {
			if got != nil || !strings.Contains(why, tc.refusal) {
				t.Errorf("%s: argv %q, refusal %q; want a refusal naming %q", tc.name, got, why, tc.refusal)
			}
			continue
		}
		if why != "" || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: argv %q (refusal %q), want %q", tc.name, got, why, tc.want)
		}
	}
}

// A shell line is wrapped for the shell first and the entry goes in front of
// that, so the shell that reads the line is the one where the task's agent
// runs, not this host's.
func TestExecPlaceArgvPutsTheEntryBeforeTheShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the wrapped form asserted here is the POSIX one")
	}
	ps, err := NewProfileSet(AgentProfile{Name: "boxed", Bin: "launch", Isolated: true, ExecEntry: []string{"/opt/enter", "--"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	req, body := execPlaceReq(t, false, "boxed", "ls | wc -l")
	req.SetShellLine(true)
	got, why := execPlaceArgv(ps, req, body)
	if want := []string{"/opt/enter", "--", "sh", "-c", "ls | wc -l"}; why != "" || !reflect.DeepEqual(got, want) {
		t.Errorf("argv %q (refusal %q), want %q", got, why, want)
	}
	req.SetSshdParent(true)
	if got, why := execPlaceArgv(ps, req, body); got != nil || !strings.Contains(why, "sshd_parent") {
		t.Errorf("sshd_parent through an entry: argv %q, refusal %q", got, why)
	}
}

// The value a task's listing shows is ExecPlace's own answer (exec-place spec
// P10): a profile the exec would be refused under reads refused, never host.
func TestProfileSetExecRunPlace(t *testing.T) {
	ps, err := NewProfileSet(AgentProfile{Name: "plain", Bin: "plain"}, []AgentProfile{
		{Name: "boxed", Bin: "launch", Isolated: true, ExecEntry: []string{"/opt/enter", "--"}},
		{Name: "sealed", Bin: "launch", Isolated: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]protocol.ExecRunPlace{
		"plain": protocol.ExecRunPlace_Host, "": protocol.ExecRunPlace_Host,
		"boxed": protocol.ExecRunPlace_Sandbox, "sealed": protocol.ExecRunPlace_Refused,
		"gone": protocol.ExecRunPlace_Refused,
	} {
		if got := ps.ExecRunPlace(name); got != want {
			t.Errorf("profile %q: %v, want %v", name, got, want)
		}
		_, refusal := ps.ExecPlace(name)
		if (refusal != "") != (want == protocol.ExecRunPlace_Refused) {
			t.Errorf("profile %q: listing says %v but ExecPlace's refusal is %q", name, want, refusal)
		}
	}
	if got := (ProfileSet{}).ExecRunPlace(""); got != protocol.ExecRunPlace_Unknown {
		t.Errorf("a set with no profile: %v, want unknown", got)
	}
}
