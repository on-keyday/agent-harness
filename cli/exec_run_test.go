//go:build !js

package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

func TestBuildExecArgv(t *testing.T) {
	got := buildExecArgv([]string{"sh", "-c", "echo 'a b'"})
	if got.ArgvLen != 3 {
		t.Fatalf("ArgvLen = %d, want 3", got.ArgvLen)
	}
	if s := string(got.Argv[2].Arg); s != "echo 'a b'" {
		t.Errorf("argv[2] = %q, want the whole third argument", s)
	}
	if got.Argv[0].ArgLen != 2 {
		t.Errorf("argv[0].ArgLen = %d, want 2", got.Argv[0].ArgLen)
	}
}

func TestBuildExecArgvEmpty(t *testing.T) {
	if got := buildExecArgv(nil); got.ArgvLen != 0 {
		t.Errorf("ArgvLen = %d, want 0 for no argv", got.ArgvLen)
	}
}

// The listing is what an operator reads to decide what to kill, so a two-word
// argument must not read as two arguments.
func TestExecRunArgvStringQuotesSpaces(t *testing.T) {
	got := ExecRunArgvString(buildExecArgv([]string{"sh", "-c", "echo hi"}))
	if got != `sh -c "echo hi"` {
		t.Errorf("ExecRunArgvString = %q, want the third argument quoted", got)
	}
	plain := ExecRunArgvString(buildExecArgv([]string{"make", "test"}))
	if plain != "make test" {
		t.Errorf("ExecRunArgvString = %q, want no quoting when none is needed", plain)
	}
}

// An empty listing says so rather than printing a bare header: "no running
// execs" is an answer, an empty table is ambiguous with a broken query.
func TestExecRunInfoLinesEmpty(t *testing.T) {
	lines := ExecRunInfoLines(nil)
	if len(lines) != 1 || !strings.Contains(lines[0], "no running execs") {
		t.Errorf("lines = %v, want one line saying there are none", lines)
	}
}

// The JSON form carries what the text form abbreviates: the FULL task id and
// the argv as a list, so a consumer never has to re-split a rendered string.
func TestExecRunInfoJSONLineCarriesTheFullRow(t *testing.T) {
	e := protocol.ExecRunInfo{
		ExecId:        4,
		StartedUnixMs: 1700000000000,
		Argv:          buildExecArgv([]string{"sh", "-c", "echo hi"}),
		Origin:        protocol.OperatorOn(protocol.ClientSurface_Cli),
	}
	e.TaskId.Id = [16]byte{0x00, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88, 0x99, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
	e.SetOriginCid([]byte("ws:127.0.0.1:8539-3"))

	line := ExecRunInfoJSONLine(&e)
	for _, want := range []string{
		`"exec_id":4`,
		`"task_id":"00112233445566778899aabbccddeeff"`,
		`"argv":["sh","-c","echo hi"]`,
		`"origin_cid":"ws:127.0.0.1:8539-3"`,
	} {
		if !strings.Contains(line, want) {
			t.Errorf("JSON line %s is missing %s", line, want)
		}
	}
}

func TestExecRunStatusErrorNamesTheReason(t *testing.T) {
	if err := execRunStatusError("abc", protocol.ExecRunStatus_Ok); err != nil {
		t.Errorf("ok must be no error, got %v", err)
	}
	// no_worktree is the one an operator will actually hit, and the message has
	// to say WHICH tasks still have one — otherwise it reads as "finished tasks
	// are unreachable", which is false.
	err := execRunStatusError("abc", protocol.ExecRunStatus_NoWorktree)
	if err == nil || !strings.Contains(err.Error(), "uncommitted work") {
		t.Errorf("no_worktree error = %v, want it to explain which tasks keep a worktree", err)
	}
	if err := execRunStatusError("abc", protocol.ExecRunStatus_Denied); err == nil ||
		!strings.Contains(err.Error(), "exec_run") {
		t.Errorf("denied error = %v, want it to name the capability", err)
	}
}

// SshdParent renames the shell, so a caller that supplied its own argv has
// asked for something with no shell in it to rename. Caught HERE rather than
// on the runner, which cannot tell that case from a caller that simply forgot
// ShellLine, and would have to guess which one was meant.
func TestExecRunRefusesSshdParentWithoutShellLine(t *testing.T) {
	c := &Client{}
	_, err := c.ExecRun(context.Background(),
		"0123456789abcdef0123456789abcdef",
		[]string{"powershell", "-Command", "echo hi"},
		ExecRunOpts{SshdParent: true})
	if err == nil {
		t.Fatal("ExecRun(SshdParent, no ShellLine) = nil error, want a refusal")
	}
	if !strings.Contains(err.Error(), "ShellLine") {
		t.Errorf("error %q does not name the flag that is missing", err)
	}
}

// The new flag reaches the wire. A setter that was declared but never
// called is invisible from the caller's side: the request encodes, the exec
// runs, and the property the caller asked for is simply absent.
func TestExecRunOptsReachTheRequestFlags(t *testing.T) {
	var body protocol.ExecRunRequest
	body.SetShellLine(true)
	body.SetSshdParent(true)
	if !body.ShellLine() || !body.SshdParent() {
		t.Fatalf("flags did not round-trip: shell=%v sshd=%v",
			body.ShellLine(), body.SshdParent())
	}
	// The bits share a byte with stdin_enabled, and a new flag declared BEFORE
	// an existing one shifts every bit behind it — an old peer then reads
	// shell_line as stdin_enabled, which decodes cleanly and means something
	// else. Setting one must not disturb another.
	body.SetStdinEnabled(false)
	if !body.ShellLine() || !body.SshdParent() {
		t.Error("setting stdin_enabled disturbed the flags declared after it")
	}
}

// Each refusal happens before anything is sent, so a zero Client is enough:
// reaching the network would panic on the nil transport, which is itself the
// failure this guards against.
func TestExecRunRefusesPtyWithoutStdin(t *testing.T) {
	_, err := (&Client{}).ExecRun(context.Background(), "0123456789abcdef0123456789abcdef",
		[]string{"bash", "-l"}, ExecRunOpts{Pty: true})
	if err == nil || !strings.Contains(err.Error(), "Stdin") {
		t.Fatalf("ExecRun(Pty, no Stdin) = %v, want a refusal naming Stdin", err)
	}
}

func TestExecRunRefusesTermWithoutPty(t *testing.T) {
	_, err := (&Client{}).ExecRun(context.Background(), "0123456789abcdef0123456789abcdef",
		[]string{"true"}, ExecRunOpts{Term: "xterm"})
	if err == nil || !strings.Contains(err.Error(), "Pty") {
		t.Fatalf("ExecRun(Term, no Pty) = %v, want a refusal naming Pty", err)
	}
}

func TestExecRunRefusesTerminalWithoutPty(t *testing.T) {
	_, err := (&Client{}).ExecRun(context.Background(), "0123456789abcdef0123456789abcdef",
		[]string{"true"}, ExecRunOpts{Terminal: true})
	if err == nil || !strings.Contains(err.Error(), "Pty") {
		t.Fatalf("ExecRun(Terminal, no Pty) = %v, want a refusal naming Pty", err)
	}
}

func TestExecRunRefusesAnInvalidTerm(t *testing.T) {
	_, err := (&Client{}).ExecRun(context.Background(), "0123456789abcdef0123456789abcdef",
		[]string{"true"}, ExecRunOpts{Pty: true, Stdin: strings.NewReader(""), Term: "xterm 256"})
	if err == nil || !strings.Contains(err.Error(), "term") {
		t.Fatalf("ExecRun(invalid Term) = %v, want a refusal naming term", err)
	}
}

type recordedSize struct{ rows, cols, w, h uint16 }

type sizeRecorder struct{ got []recordedSize }

func (r *sizeRecorder) SetTerminalWindowSize(rows, cols, w, h uint16) error {
	r.got = append(r.got, recordedSize{rows, cols, w, h})
	return nil
}

func TestExecRunSendsTheInitialSize(t *testing.T) {
	var r sizeRecorder
	if err := execInitialSize(&r, ExecRunOpts{Pty: true, InitialRows: 30, InitialCols: 100, InitialWidthPx: 800, InitialHeightPx: 600}); err != nil {
		t.Fatal(err)
	}
	if len(r.got) != 1 || r.got[0] != (recordedSize{30, 100, 800, 600}) {
		t.Fatalf("frames = %+v, want one 30x100 (800x600px)", r.got)
	}
}

// Both-or-nothing, as applyInitialWindowSize: a PTY sized 30x0 is not a smaller
// terminal, it is a broken one, and guessing the missing half would hide a
// client that sent only one.
func TestExecRunSendsNoInitialSizeWhenHalfIsZero(t *testing.T) {
	for _, o := range []ExecRunOpts{
		{Pty: true, InitialRows: 30},
		{Pty: true, InitialCols: 100},
		{Pty: false, InitialRows: 30, InitialCols: 100},
	} {
		var r sizeRecorder
		if err := execInitialSize(&r, o); err != nil {
			t.Fatal(err)
		}
		if len(r.got) != 0 {
			t.Errorf("opts %+v sent %+v, want nothing", o, r.got)
		}
	}
}

// A task's row says where an exec through exec_run runs once the task has
// started a run, "unknown" included (a runner that sent no report), and says
// nothing for a task that has started none (exec-place spec P10).
func TestTaskExecRunPlace(t *testing.T) {
	started := func(p protocol.ExecRunPlace) *protocol.TaskInfo {
		return &protocol.TaskInfo{StartedAt: 1, ExecRunPlace: p}
	}
	for _, tc := range []struct {
		p    protocol.ExecRunPlace
		want string
	}{
		{protocol.ExecRunPlace_Host, "host"}, {protocol.ExecRunPlace_Sandbox, "sandbox"},
		{protocol.ExecRunPlace_Refused, "refused"}, {protocol.ExecRunPlace_Unknown, "unknown"},
		// A value a later server knows and this client does not.
		{protocol.ExecRunPlace(200), "unknown"},
	} {
		p, want := tc.p, tc.want
		ti := started(p)
		if got := TaskExecRunPlace(ti); got != want {
			t.Errorf("place %d: %q, want %q", p, got, want)
		}
		if line := taskLine(*ti, nil, 0, nil, nil); !strings.Contains(line, "  exec_run="+want) {
			t.Errorf("place %d: ls row lacks exec_run=%s: %s", p, want, line)
		}
		if j := newTaskJSON(ti, nil); j.ExecRunPlace != want {
			t.Errorf("place %d: json exec_run_place %q, want %q", p, j.ExecRunPlace, want)
		}
	}
	// Withheld by the server (a confined caller's parent row): no word at
	// all, where "unknown" would claim the runner reported nothing.
	held := started(protocol.ExecRunPlace_Withheld)
	if got := TaskExecRunPlace(held); got != "" {
		t.Errorf("a withheld place reads %q, want none", got)
	}
	if line := taskLine(*held, nil, 0, nil, nil); strings.Contains(line, "exec_run=") {
		t.Errorf("a withheld place is on the ls row: %s", line)
	}
	never := &protocol.TaskInfo{}
	if got := TaskExecRunPlace(never); got != "" {
		t.Errorf("a task that has started no run: %q, want nothing", got)
	}
	if line := taskLine(*never, nil, 0, nil, nil); strings.Contains(line, "exec_run=") {
		t.Errorf("a task that has started no run prints a place: %s", line)
	}
	// A report without a start time (the report precedes TaskStarted) is shown.
	if got := TaskExecRunPlace(&protocol.TaskInfo{ExecRunPlace: protocol.ExecRunPlace_Sandbox}); got != "sandbox" {
		t.Errorf("a reported place before the start time: %q, want sandbox", got)
	}
}

// task_ended says what to do instead: exec --host, and the bit it needs.
func TestExecRunStatusErrorTaskEnded(t *testing.T) {
	err := execRunStatusError("abc", protocol.ExecRunStatus_TaskEnded)
	if err == nil || !strings.Contains(err.Error(), "is not running") ||
		!strings.Contains(err.Error(), "exec --host") || !strings.Contains(err.Error(), "exec_host") {
		t.Errorf("task_ended error = %v, want it to name exec --host and exec_host", err)
	}
}
