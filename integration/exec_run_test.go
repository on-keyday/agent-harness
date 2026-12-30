//go:build integration

package integration

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/cli"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// TestExecRunE2E drives `exec` end to end against a live server + runner + a
// task with a worktree.
func TestExecRunE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("E2E test skipped in -short mode")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the commands here are POSIX shell — skipping on Windows")
	}
	clearAgentEnv(t)

	serverCID := startServer(t)
	repo := tempRepo(t)
	runnerLog := &syncBuf{}
	startRunner(t, serverCID, runnerOpts{
		// Four: the main task, plus the dirty and clean ones the terminal-task
		// cases open. At two, the last openLiveSession got runner_busy and the
		// case failed for capacity rather than for what it asserts.
		MaxTasks: 4,
		Roots:    []string{repo},
		AgentBin: fakeClaudeSlowPath(t),
		Logger:   slog.New(slog.NewTextHandler(io.MultiWriter(os.Stderr, runnerLog), nil)),
	})

	c := dialClient(t, serverCID)
	taskID := openLiveSession(t, c, repo)
	worktree := filepath.Join(repo, ".harness-worktrees", taskID)

	t.Run("streams_are_separate", func(t *testing.T) {
		// The defect this whole feature exists to avoid is the two streams
		// merging. A test that read one combined buffer would pass on
		// `session exec`, which is the thing being replaced.
		var out, errb bytes.Buffer
		res, err := c.ExecRun(context.Background(), taskID,
			[]string{"sh", "-c", "echo OUT; echo ERR 1>&2"},
			cli.ExecRunOpts{Stdout: &out, Stderr: &errb})
		if err != nil {
			t.Fatalf("ExecRun: %v", err)
		}
		if res.Kind != protocol.ExecEventKind_Exited || res.ExitCode != 0 {
			t.Fatalf("result = %+v, want exited/0", res)
		}
		if !strings.Contains(out.String(), "OUT") {
			t.Errorf("stdout = %q, want OUT", out.String())
		}
		if strings.Contains(out.String(), "ERR") {
			t.Errorf("stdout = %q, must NOT carry the stderr line", out.String())
		}
		if !strings.Contains(errb.String(), "ERR") {
			t.Errorf("stderr = %q, want ERR", errb.String())
		}
		if strings.Contains(errb.String(), "OUT") {
			t.Errorf("stderr = %q, must NOT carry the stdout line", errb.String())
		}
	})

	t.Run("exit_code", func(t *testing.T) {
		res, err := c.ExecRun(context.Background(), taskID,
			[]string{"sh", "-c", "exit 7"}, cli.ExecRunOpts{})
		if err != nil {
			t.Fatalf("ExecRun: %v", err)
		}
		if res.Kind != protocol.ExecEventKind_Exited || res.ExitCode != 7 {
			t.Errorf("result = %+v, want exited with 7", res)
		}
	})

	// The child gets a terminal: stdin is a tty, TERM is the one asked for, and
	// the size sent right after the stream opened is the one it reads.
	t.Run("pty_gives_the_child_a_terminal", func(t *testing.T) {
		pr, pw := io.Pipe()
		defer pw.Close() // stdin stays open: its EOF would hang the child up
		var out, errb bytes.Buffer
		res, err := c.ExecRun(context.Background(), taskID,
			// sleep: the size is a frame that lands just after the child starts
			// (spec D3), so the first moment reads 0 0.
			[]string{"sh", "-c", `test -t 0 && echo IS-TTY; echo "TERM=$TERM"; sleep 0.5; stty size`},
			cli.ExecRunOpts{Pty: true, Term: "xterm-e2e", Stdin: pr, Stdout: &out, Stderr: &errb,
				InitialRows: 33, InitialCols: 101})
		if err != nil {
			t.Fatalf("ExecRun: %v", err)
		}
		if res.Kind != protocol.ExecEventKind_Exited || res.ExitCode != 0 {
			t.Fatalf("result = %+v, want exited/0", res)
		}
		for _, want := range []string{"IS-TTY", "TERM=xterm-e2e", "33 101"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("stdout = %q, want %q", out.String(), want)
			}
		}
		if errb.Len() != 0 {
			t.Errorf("stderr = %q, want nothing: under a PTY it all arrives on stdout", errb.String())
		}
	})

	// A resize reaches the PTY. The resize frame and the newline that releases
	// `read` travel the same stream in that order, so the child reads the size
	// only after it has changed.
	t.Run("pty_follows_a_resize", func(t *testing.T) {
		pr, pw := io.Pipe()
		defer pw.Close()
		resized := make(chan struct{})
		go func() { <-resized; _, _ = pw.Write([]byte("go\n")) }()
		var out bytes.Buffer
		res, err := c.ExecRun(context.Background(), taskID,
			[]string{"sh", "-c", "read x; stty size"},
			cli.ExecRunOpts{Pty: true, Stdin: pr, Stdout: &out,
				OnResizer: func(resize func(rows, cols, w, h uint16) error) {
					if err := resize(40, 120, 0, 0); err != nil {
						t.Errorf("resize: %v", err)
					}
					close(resized)
				}})
		if err != nil {
			t.Fatalf("ExecRun: %v", err)
		}
		if res.Kind != protocol.ExecEventKind_Exited {
			t.Fatalf("result = %+v, want exited", res)
		}
		if !strings.Contains(out.String(), "40 120") {
			t.Errorf("stdout = %q, want the resized 40 120", out.String())
		}
	})

	// The caller's stdin ending hangs the terminal up; the exec must END and
	// report it, not hang.
	t.Run("pty_stdin_eof_ends_the_exec", func(t *testing.T) {
		done := make(chan error, 1)
		go func() {
			_, err := c.ExecRun(context.Background(), taskID,
				[]string{"sh", "-c", "sleep 30"},
				cli.ExecRunOpts{Pty: true, Stdin: strings.NewReader("")})
			done <- err
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("ExecRun: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("a PTY exec whose stdin ended was still running 10s later")
		}
	})

	t.Run("missing_binary_is_failed_not_exited", func(t *testing.T) {
		res, err := c.ExecRun(context.Background(), taskID,
			[]string{"definitely-not-a-real-binary-xyz"}, cli.ExecRunOpts{})
		if err != nil {
			t.Fatalf("ExecRun: %v", err)
		}
		// NOT exited with an invented 127: there is no shell here to have that
		// convention, and reporting one would be a lie about what happened.
		if res.Kind != protocol.ExecEventKind_Failed {
			t.Errorf("kind = %v, want failed", res.Kind)
		}
		if res.Detail == "" {
			t.Error("a failed exec must say why")
		}
	})

	t.Run("cwd_is_the_worktree", func(t *testing.T) {
		var out bytes.Buffer
		if _, err := c.ExecRun(context.Background(), taskID,
			[]string{"pwd"}, cli.ExecRunOpts{Stdout: &out}); err != nil {
			t.Fatalf("ExecRun: %v", err)
		}
		got := strings.TrimSpace(out.String())
		// Compare the resolved paths: a repo under /tmp is a symlink on macOS.
		wantResolved, _ := filepath.EvalSymlinks(worktree)
		gotResolved, _ := filepath.EvalSymlinks(got)
		if gotResolved != wantResolved {
			t.Errorf("pwd = %q, want the task's worktree %q", got, worktree)
		}
	})

	t.Run("stdin_is_carried", func(t *testing.T) {
		var out bytes.Buffer
		if _, err := c.ExecRun(context.Background(), taskID,
			[]string{"cat"},
			cli.ExecRunOpts{Stdin: strings.NewReader("hello-stdin\n"), Stdout: &out}); err != nil {
			t.Fatalf("ExecRun: %v", err)
		}
		if !strings.Contains(out.String(), "hello-stdin") {
			t.Errorf("stdout = %q, want what was written to stdin", out.String())
		}
	})

	// A caller with NO stdin must still leave the child with one that is at
	// EOF. This is the TUI's and the WebUI's path — neither passes a Stdin —
	// and it hung forever against a live runner: `exec <task> -- bash` sat with
	// the shell waiting on an EOF nobody was going to send, the child still
	// alive minutes later and the row still in `exec ls`.
	//
	// The wire says as much (stdin_enabled=0) and nothing on the runner reads
	// that flag, so the close comes from the client. A timeout, not a plain
	// call: the failure mode is a hang, which without one takes the whole
	// package's deadline instead of this case.
	t.Run("no_stdin_gives_the_child_dev_null", func(t *testing.T) {
		var out bytes.Buffer
		done := make(chan cli.ExecRunResult, 1)
		go func() {
			// The child asserts and reports which assertion failed as its exit
			// code. Asserting only that it TERMINATES would pass on a pipe the
			// client closed a few ms later, which is the weaker thing this
			// replaced: that leaves a window where stdin is open and empty.
			res, err := c.ExecRun(context.Background(), taskID,
				[]string{"sh", "-c", `
					cat; [ $? = 0 ] || exit 21
					[ -r /dev/stdin ] || exit 22
					[ -t 0 ] && exit 23
					readlink /proc/self/fd/0
					exit 0`},
				cli.ExecRunOpts{Stdout: &out})
			if err != nil {
				t.Errorf("ExecRun: %v", err)
			}
			done <- res
		}()
		select {
		case res := <-done:
			if res.Kind != protocol.ExecEventKind_Exited || res.ExitCode != 0 {
				t.Fatalf("result = %+v (21=cat failed, 22=fd0 not readable, 23=fd0 is a tty)", res)
			}
			// Linux-only detail, so it is checked when it is there rather than
			// asserted unconditionally: the exit-code checks above carry the
			// property on every platform.
			if got := strings.TrimSpace(out.String()); got != "" && got != os.DevNull {
				t.Errorf("the child's stdin is %q, want %s", got, os.DevNull)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("a command that reads stdin never ended: its stdin was left open")
		}
	})

	// ShellLine hands the runner one LINE for its own shell, which is what makes
	// a pipe mean anything. The choice of shell belongs to the runner: a caller
	// handed an opaque command line — the ssh gateway — cannot know what the far
	// side has, and hard-coding `sh -c` worked on one Windows box only because
	// Git for Windows had put sh on PATH.
	t.Run("shell_line_is_interpreted_by_the_runners_shell", func(t *testing.T) {
		var out bytes.Buffer
		res, err := c.ExecRun(context.Background(), taskID,
			[]string{`echo one; echo two`}, cli.ExecRunOpts{ShellLine: true, Stdout: &out})
		if err != nil {
			t.Fatalf("ExecRun: %v", err)
		}
		if res.Kind != protocol.ExecEventKind_Exited || res.ExitCode != 0 {
			t.Fatalf("result = %+v, want exited/0", res)
		}
		// Two lines means the `;` was interpreted rather than passed to echo.
		if got := strings.Fields(out.String()); len(got) != 2 || got[0] != "one" || got[1] != "two" {
			t.Errorf("output = %q, want the two lines a shell would produce", out.String())
		}
	})

	// Without it the words reach the child untouched — which is the right
	// default, and the reason ShellLine is a mode rather than always-on.
	t.Run("without_shell_line_the_argv_reaches_the_child_verbatim", func(t *testing.T) {
		var out bytes.Buffer
		if _, err := c.ExecRun(context.Background(), taskID,
			[]string{"echo", "one; echo two"}, cli.ExecRunOpts{Stdout: &out}); err != nil {
			t.Fatalf("ExecRun: %v", err)
		}
		if got := strings.TrimSpace(out.String()); got != "one; echo two" {
			t.Errorf("output = %q, want the semicolon printed rather than obeyed", got)
		}
	})

	// A caller that built an argv AND asked for shell interpretation cannot
	// have meant both. Refused at the client, before a round trip.
	t.Run("shell_line_with_a_multi_word_argv_is_refused", func(t *testing.T) {
		_, err := c.ExecRun(context.Background(), taskID,
			[]string{"sh", "-c", "true"}, cli.ExecRunOpts{ShellLine: true})
		if err == nil {
			t.Fatal("want a refusal for ShellLine with more than one argv element")
		}
		if !strings.Contains(err.Error(), "exactly one") {
			t.Errorf("error = %v, want it to name the one-element rule", err)
		}
	})

	// An exec that is stopped must stop everything it STARTED. A command that
	// forks leaves the grandchild running otherwise — and the grandchild
	// inherits the child's stdout, so the runner's own call never returns
	// either. Measured live against `sh -c 'sleep N; :'` before the fix.
	t.Run("killing_an_exec_kills_what_it_forked", func(t *testing.T) {
		pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = c.ExecRun(context.Background(), taskID,
				[]string{"sh", "-c", "sleep 60 & echo $! > " + pidFile + "; wait"},
				cli.ExecRunOpts{})
		}()

		var pid int
		eventually(t, func() bool {
			b, rerr := os.ReadFile(pidFile)
			if rerr != nil {
				return false
			}
			p, cerr := strconv.Atoi(strings.TrimSpace(string(b)))
			if cerr != nil || p <= 0 {
				return false
			}
			pid = p
			return true
		}, 15*time.Second, 100*time.Millisecond, "the forked grandchild to report its pid")
		t.Cleanup(func() {
			if pid > 0 {
				if p, err := os.FindProcess(pid); err == nil {
					_ = p.Kill()
				}
			}
		})

		var execID uint64
		eventually(t, func() bool {
			execs, lerr := c.ExecRunListWith(context.Background(), "")
			if lerr != nil || len(execs) == 0 {
				return false
			}
			execID = execs[0].ExecId
			return true
		}, 10*time.Second, 100*time.Millisecond, "the exec to register")

		if err := c.ExecRunKillWith(context.Background(), execID); err != nil {
			t.Fatalf("ExecRunKill: %v", err)
		}

		// The tree kill is TERM then KILL after a grace, so allow for both.
		eventually(t, func() bool {
			p, err := os.FindProcess(pid) // not syscall.Kill: this file is compiled for Windows too
			return err != nil || p.Signal(syscall.Signal(0)) != nil
		}, 15*time.Second, 200*time.Millisecond, "the grandchild to be killed with its parent")

		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Fatal("the exec call never returned: the orphan still holds its stdout")
		}
	})

	t.Run("ls_shows_a_running_exec_and_the_task_reports_it", func(t *testing.T) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = c.ExecRun(context.Background(), taskID,
				[]string{"sh", "-c", "sleep 5"}, cli.ExecRunOpts{})
		}()

		var execID uint64
		eventually(t, func() bool {
			execs, err := c.ExecRunListWith(context.Background(), "")
			if err != nil || len(execs) == 0 {
				return false
			}
			execID = execs[0].ExecId
			return true
		}, 10*time.Second, 100*time.Millisecond, "the running exec to appear in exec ls")

		if n := getTask(t, c, taskID).ExecCount; n != 1 {
			t.Errorf("TaskInfo.ExecCount = %d, want 1 while an exec runs", n)
		}

		if err := c.ExecRunKillWith(context.Background(), execID); err != nil {
			t.Fatalf("ExecRunKill: %v", err)
		}
		<-done

		eventually(t, func() bool {
			execs, err := c.ExecRunListWith(context.Background(), "")
			return err == nil && len(execs) == 0
		}, 10*time.Second, 100*time.Millisecond, "the killed exec to leave exec ls")
	})

	t.Run("exec_count_is_zero_not_absent", func(t *testing.T) {
		// Zero is a measurement. A row that elided it would read as "this row
		// does not report execs", which is the ambiguity the count exists to
		// remove — and a non-zero-only assertion cannot tell the two apart.
		if n := getTask(t, c, taskID).ExecCount; n != 0 {
			t.Errorf("ExecCount = %d with nothing running, want 0", n)
		}
	})

	t.Run("a_second_client_sees_it", func(t *testing.T) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = c.ExecRun(context.Background(), taskID,
				[]string{"sh", "-c", "sleep 5"}, cli.ExecRunOpts{})
		}()
		other := dialClient(t, serverCID)

		var execID uint64
		eventually(t, func() bool {
			execs, err := other.ExecRunListWith(context.Background(), "")
			if err != nil || len(execs) == 0 {
				return false
			}
			execID = execs[0].ExecId
			return true
		}, 10*time.Second, 100*time.Millisecond, "the exec to be visible to a client that did not start it")

		// And it can stop it: the registry is shared, so `exec kill` reaches
		// another client's exec exactly as `forward kill` does.
		if err := other.ExecRunKillWith(context.Background(), execID); err != nil {
			t.Errorf("a second client must be able to kill it: %v", err)
		}
		<-done
	})

	// An exec dies with its client's CONNECTION (DropExecRunsForConn), and
	// nothing else ends this one: the stream's end only closes the child's
	// input, and sleep 30 outlives the wait. The teardown ends it with a
	// permit minted from the connection having no identity any more, so this
	// fails if the identity is forgotten after the drop instead of before it
	// (authz gate P2a, Review Focus 1).
	t.Run("an_exec_ends_with_its_clients_connection", func(t *testing.T) {
		leaver, err := cli.Dial(context.Background(), serverCID, protocol.ClientSurface_Cli)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		go func() {
			_, _ = leaver.ExecRun(context.Background(), taskID,
				[]string{"sh", "-c", "sleep 30"}, cli.ExecRunOpts{})
		}()
		eventually(t, func() bool {
			execs, err := c.ExecRunListWith(context.Background(), "")
			return err == nil && len(execs) == 1
		}, 10*time.Second, 100*time.Millisecond, "the leaving client's exec to appear in exec ls")

		leaver.Close()

		eventually(t, func() bool {
			execs, err := c.ExecRunListWith(context.Background(), "")
			return err == nil && len(execs) == 0
		}, 10*time.Second, 100*time.Millisecond, "the exec to leave exec ls when its client's connection ended")
	})

	// A bare exec is bound to the task's run (exec-place spec P11): once the task
	// has ended it is refused, whatever is left on disk. exec --host is not: its
	// gate is the worktree, not the status. A task that ended with uncommitted
	// work keeps its tree, and running git status or make test in it is exactly
	// what an operator wants then.
	t.Run("ended_DIRTY_task_refuses_exec_run_and_serves_exec_host", func(t *testing.T) {
		dirtyID := openLiveSession(t, c, repo)
		dirtyWT := filepath.Join(repo, ".harness-worktrees", dirtyID)
		if err := os.WriteFile(filepath.Join(dirtyWT, "uncommitted.txt"), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		readIt := func(host bool) (cli.ExecRunResult, string, error) {
			var out bytes.Buffer
			res, err := c.ExecRun(context.Background(), dirtyID,
				[]string{"cat", "uncommitted.txt"}, cli.ExecRunOpts{Host: host, Stdout: &out})
			return res, out.String(), err
		}
		wantRead := func(when string, res cli.ExecRunResult, out string, err error) {
			t.Helper()
			if err != nil {
				t.Fatalf("%s must run: %v", when, err)
			}
			if res.Kind != protocol.ExecEventKind_Exited || res.ExitCode != 0 {
				t.Errorf("%s: result = %+v, want exited/0", when, res)
			}
			if !strings.Contains(out, "x") {
				t.Errorf("%s: stdout = %q, want the file in the task's worktree", when, out)
			}
		}
		// The control for the refusal below: the same exec, while the task runs.
		res, out, err := readIt(false)
		wantRead("exec_run on the running task", res, out, err)

		if err := c.Cancel(context.Background(), dirtyID); err != nil {
			t.Fatalf("cancel: %v", err)
		}
		eventually(t, func() bool {
			return isTerminalStatus(getTask(t, c, dirtyID).Status)
		}, 15*time.Second, 200*time.Millisecond, "the dirty task to reach a terminal status")

		// The setup only means something if the worktree actually survived; a
		// removed one would make exec_run's refusal pass for the wrong reason.
		// The runner decides that after the task reads terminal (a cancel sets the
		// status at once), so wait for its decision before looking at the disk.
		eventually(t, func() bool {
			for _, l := range strings.Split(runnerLog.String(), "\n") {
				if strings.Contains(l, "worktree retained") && strings.Contains(l, "task_id="+dirtyID) {
					return true
				}
			}
			return false
		}, 20*time.Second, 100*time.Millisecond, "the runner to decide to retain the dirty worktree")
		if st, err := os.Stat(dirtyWT); err != nil || !st.IsDir() {
			t.Fatalf("the dirty worktree is gone: %v", err)
		}

		_, out, err = readIt(false)
		wantTaskEndedRefusal(t, err)
		if out != "" {
			t.Errorf("a refused exec_run printed %q", out)
		}

		res, out, err = readIt(true)
		wantRead("exec --host on the ended, dirty task", res, out, err)
	})

	t.Run("ended_task_with_no_worktree_is_refused_both_ways", func(t *testing.T) {
		cleanID := openLiveSession(t, c, repo)
		cleanWT := filepath.Join(repo, ".harness-worktrees", cleanID)
		if err := c.Cancel(context.Background(), cleanID); err != nil {
			t.Fatalf("cancel: %v", err)
		}
		eventually(t, func() bool {
			_, err := os.Stat(cleanWT)
			return os.IsNotExist(err)
		}, 20*time.Second, 200*time.Millisecond, "the clean worktree to be removed")

		// exec_run: refused by the server on the status, as with a tree.
		_, err := c.ExecRun(context.Background(), cleanID, []string{"pwd"}, cli.ExecRunOpts{})
		wantTaskEndedRefusal(t, err)

		// exec --host: the refusal arrives as a FAILED outcome, not as a
		// transport error and not as a status on the open response: the server
		// has no way to know whether the tree is on disk — that is the runner's
		// host — so the gate necessarily runs there and reports back the same way
		// a child that could not start does.
		res, err := c.ExecRun(context.Background(), cleanID, []string{"pwd"}, cli.ExecRunOpts{Host: true})
		if err != nil {
			t.Fatalf("ExecRun --host: %v", err)
		}
		if res.Kind != protocol.ExecEventKind_Failed {
			t.Errorf("kind = %v, want failed for a task with no worktree", res.Kind)
		}
		if !strings.Contains(res.Detail, "no worktree") {
			t.Errorf("detail = %q, want it to name the missing worktree", res.Detail)
		}
	})
}

// wantTaskEndedRefusal checks that an exec_run was refused because its task has
// ended (ExecRunStatus task_ended), and not for some other reason.
func wantTaskEndedRefusal(t *testing.T, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "is not running") {
		t.Errorf("exec_run on an ended task: err = %v, want the task_ended refusal", err)
	}
}

// openLiveSession opens a detachable session and waits for it to run, so its
// worktree exists on disk. The stream is drained in the background; closing it
// would detach, which is not what these cases are about.
func openLiveSession(t *testing.T, c *cli.Client, repo string) string {
	t.Helper()
	sel := protocol.RunnerSelector{Kind: protocol.RunnerSelectorKind_Any}
	stream, taskID, err := c.OpenInteractive(context.Background(), repo, cli.SessionOpts{
		Selector: sel, RunOpts: cli.RunOpts{SizeSet: true, Rows: 24, Cols: 80},
	})
	if err != nil {
		t.Fatalf("OpenInteractive: %v", err)
	}
	go func() { _, _ = io.Copy(io.Discard, stream.Stdout()) }()
	t.Cleanup(func() { _ = stream.Close() })

	eventually(t, func() bool {
		return getTask(t, c, taskID).Status == protocol.TaskStatus_Running
	}, 20*time.Second, 100*time.Millisecond, "the session to reach Running")

	// Running is reported by the runner and the worktree appears alongside it,
	// so a caller that writes into the tree the instant Running lands can lose
	// the race — which it did, as "uncommitted.txt: no such file or directory".
	eventually(t, func() bool {
		st, err := os.Stat(filepath.Join(repo, ".harness-worktrees", taskID))
		return err == nil && st.IsDir()
	}, 20*time.Second, 100*time.Millisecond, "the task's worktree to exist on disk")
	return taskID
}

func isTerminalStatus(s protocol.TaskStatus) bool {
	switch s {
	case protocol.TaskStatus_Succeeded, protocol.TaskStatus_Failed, protocol.TaskStatus_Cancelled:
		return true
	}
	return false
}
