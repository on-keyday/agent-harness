//go:build linux && (amd64 || arm64)

package hostgit

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/on-keyday/agent-harness/internal/landlock"
)

// needConfinement skips only where the kernel lacks it. Elsewhere its absence
// is the defect these tests are for.
func needConfinement(t *testing.T) {
	t.Helper()
	if exec, reads := Confinement(); exec != "" || reads != "" {
		if landlock.ABI() > 0 {
			t.Fatalf("this kernel has Landlock, but git is not confined: %s / %s", exec, reads)
		}
		t.Skipf("git cannot be confined on this host: %s / %s", exec, reads)
	}
}

func testRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "c1"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return dir
}

// An alias is the shortest way to have git start a command of one's choosing.
func TestConfinedGitExecutesNothingButGit(t *testing.T) {
	needConfinement(t)
	repo := testRepo(t)
	for _, tc := range []struct {
		name, alias string
		runs        bool
	}{
		{"a shell command", "!echo ran-it", false},
		{"a program by path", "!/bin/echo", false},
		{"control: git itself", "log -1 --format=tformat:ran-it", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"-c", "alias.planted=" + tc.alias, "planted"}
			if out, err := RootCommand(context.Background(), repo, args...).CombinedOutput(); err != nil {
				t.Fatalf("control: unconfined, the alias fails: %v %s", err, out)
			}
			out, err := Command(context.Background(), repo, args...).CombinedOutput()
			if ran := err == nil; ran != tc.runs {
				t.Fatalf("ran = %v, want %v: %v %s", ran, tc.runs, err, out)
			}
		})
	}
}

func TestConfinedGitWritesNothing(t *testing.T) {
	needConfinement(t)
	repo := testRepo(t)
	args := []string{"update-ref", "refs/heads/made", "HEAD"}
	if out, err := Command(context.Background(), repo, args...).CombinedOutput(); err == nil {
		t.Fatalf("a confined git made a ref: %s", out)
	}
	if out, err := RootCommand(context.Background(), repo, args...).CombinedOutput(); err != nil {
		t.Fatalf("control: %v %s", err, out)
	}
}

func TestLimitReads(t *testing.T) {
	needConfinement(t)
	repo, other := testRepo(t), testRepo(t)
	log := []string{"--git-dir", filepath.Join(other, ".git"), "log", "--format=%s"}
	if out, err := Command(context.Background(), repo, log...).LimitReads(repo).CombinedOutput(); err == nil {
		t.Fatalf("read a repository outside the limit: %s", out)
	}
	for name, cmd := range map[string]*Cmd{
		"no limit":    Command(context.Background(), repo, log...),
		"in the list": Command(context.Background(), repo, log...).LimitReads(repo, other),
	} {
		if out, err := cmd.Output(); err != nil || string(out) != "c1\n" {
			t.Errorf("control, %s: %v %q", name, err, out)
		}
	}
}

// The host's own config keeps applying under LimitReads, wherever the files it
// names are: git dies on an include it may not open.
func TestLimitReadsKeepsTheHostsConfig(t *testing.T) {
	needConfinement(t)
	repo, home, dotfiles := testRepo(t), t.TempDir(), t.TempDir()
	write := func(path, s string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	ignore := write(filepath.Join(dotfiles, "ignored"), "*.skip\n")
	write(filepath.Join(dotfiles, "more"), "[core]\n\texcludesFile = "+ignore+"\n")
	deeper := write(filepath.Join(dotfiles, "deeper"), "[user]\n\tname = conditional\n")
	conditional := write(filepath.Join(dotfiles, "conditional"), "[include]\n\tpath = "+deeper+"\n")
	config := write(filepath.Join(dotfiles, "gitconfig"), "[include]\n\tpath = more\n[includeIf \"gitdir:"+repo+"/\"]\n\tpath = "+conditional+"\n")
	if err := os.Symlink(config, filepath.Join(home, ".gitconfig")); err != nil {
		t.Fatal(err)
	}
	// An include is relative to the path git opened, here the link's.
	write(filepath.Join(home, "more"), "[core]\n\texcludesFile = "+ignore+"\n")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	write(filepath.Join(repo, "a.skip"), "")
	write(filepath.Join(repo, "b"), "")

	out, err := Command(context.Background(), repo, "status", "--porcelain").LimitReads(repo).CombinedOutput()
	if err != nil || string(out) != "?? b\n" {
		t.Fatalf("status = %v %q, want b alone untracked and no warning", err, out)
	}
	out, err = Command(context.Background(), repo, "config", "user.name").LimitReads(repo).CombinedOutput()
	if err != nil || string(out) != "conditional\n" {
		t.Fatalf("the conditional include does not apply: %v %q", err, out)
	}
}

func TestNamedByConfig(t *testing.T) {
	list := strings.Join([]string{
		"file:/h/.gitconfig", "user.name\nx",
		"file:/h/.gitconfig", "include.path\nsub/more",
		"file:/h/.gitconfig", "includeif.gitdir:~/w/.path\n~/work",
		"file:/etc/gitconfig", "core.excludesfile\n/x/ignore",
		"command line:", "core.attributesfile\n/x/attr",
		"file:/h/.gitconfig", "core.novalue",
		"file:/h/.gitconfig", "alias.path\n/not/a/config",
		"",
	}, "\x00")
	got, conditional := namedByConfig(list, "/h")
	if !slices.Equal(conditional, []string{"/h/work"}) {
		t.Errorf("conditional = %q", conditional)
	}
	for _, want := range []string{"/h/.gitconfig", "/h/sub/more", "/etc/gitconfig", "/x/ignore", "/x/attr"} {
		if !slices.Contains(got, want) {
			t.Errorf("%s is missing from %q", want, got)
		}
	}
	if slices.Contains(got, "/not/a/config") {
		t.Errorf("alias.path was taken for an include: %q", got)
	}
}

// The operator's way back, and the control for the refusals above: the same
// call runs the command once the confinement is off.
func TestTheOperatorCanTurnTheConfinementOff(t *testing.T) {
	repo := testRepo(t)
	args := []string{"-c", "alias.planted=!echo ran-it", "planted"}
	t.Setenv(unconfinedEnv, "1")
	if out, err := Command(context.Background(), repo, args...).Output(); err != nil || string(out) != "ran-it\n" {
		t.Fatalf("%v %q", err, out)
	}
	if exec, reads := Confinement(); exec == "" || reads == "" {
		t.Fatal("Confinement says git is confined")
	}
}

// A `git` on PATH that is a shell script needs a shell to start, which is what
// must not start: the git it wraps is run.
func TestAWrapperScriptOnPathIsGoneAround(t *testing.T) {
	needConfinement(t)
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	repo, dir := testRepo(t), t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte("#!/bin/sh\nexec "+real+" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	needConfinement(t)
	if out, err := Command(context.Background(), repo, "log", "--format=%s").Output(); err != nil || string(out) != "c1\n" {
		t.Fatalf("%v %q", err, out)
	}
	if out, err := Command(context.Background(), repo, "-c", "alias.planted=!echo ran-it", "planted").CombinedOutput(); err == nil {
		t.Fatalf("the wrapper opened the confinement: %s", out)
	}
}

// Where the confinement cannot be had git still runs, and Confinement says so.
func TestAGitThatCannotBeConfinedStillRunsAndIsReported(t *testing.T) {
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	repo, dir := testRepo(t), t.TempDir()
	// Answers --exec-path with a directory holding no git, so neither
	// candidate is a program.
	script := "#!/bin/sh\n[ \"$1\" = --exec-path ] && { echo " + dir + "/none; exit; }\nexec " + real + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	if exec, reads := Confinement(); exec == "" || reads == "" {
		t.Fatal("Confinement says git is confined")
	}
	if out, err := Command(context.Background(), repo, "log", "--format=%s").LimitReads(repo).Output(); err != nil || string(out) != "c1\n" {
		t.Fatalf("%v %q", err, out)
	}
}

// Running out of descriptors once must fail that git, not run it unconfined,
// nor every one after it.
func TestATransientFailureDoesNotTurnTheConfinementOff(t *testing.T) {
	needConfinement(t)
	repo := testRepo(t)
	programsMu.Lock()
	clear(programs)
	programsMu.Unlock()
	var old syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &old); err != nil {
		t.Fatal(err)
	}
	low := old
	low.Cur = 3
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &low); err != nil {
		t.Fatal(err)
	}
	args := []string{"-c", "alias.planted=!echo ran-it", "planted"}
	startErr := Command(context.Background(), repo, args...).Start()
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &old); err != nil {
		t.Fatal(err)
	}
	if startErr == nil {
		t.Fatal("git started with no descriptor to spare")
	}
	needConfinement(t)
	if out, err := Command(context.Background(), repo, args...).CombinedOutput(); err == nil {
		t.Fatalf("the confinement stayed off: %s", out)
	}
}

// Exit statuses, stderr and cancellation reach the caller through the
// trampoline as they do from git started directly.
func TestConfinedGitBehavesAsAProcess(t *testing.T) {
	needConfinement(t)
	repo := testRepo(t)
	_, err := Command(context.Background(), repo, "rev-parse", "--verify", "nosuch").Output()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 128 || !strings.Contains(string(exit.Stderr), "fatal") {
		t.Fatalf("a failing git: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := Command(ctx, repo, "cat-file", "--batch")
	stdin, err := cmd.StdinPipe() // held open: git waits for a name
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(200*time.Millisecond, cancel)
	start := time.Now()
	if err := cmd.Wait(); err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("cancelled git: %v after %v", err, time.Since(start))
	}
}

const (
	askerEnv   = "HOSTGIT_TEST_ASKER"
	askerCalls = 30000
)

// askForExecve is a process in git's place: it puts itself under the filter,
// sends the listener as the trampoline does, and asks as fast as it can.
func askForExecve() error {
	runtime.LockOSThread()
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return err
	}
	listener, err := filterExecve()
	if err != nil {
		return err
	}
	err = unix.Sendmsg(trampolineSocket, []byte{0}, unix.UnixRights(listener), nil, 0)
	unix.Close(listener)
	unix.Close(trampolineSocket)
	if err != nil {
		return err
	}
	path, err := unix.BytePtrFromString("/not/git")
	if err != nil {
		return err
	}
	for i := range askerCalls {
		_, _, e := unix.Syscall(unix.SYS_EXECVE, uintptr(unsafe.Pointer(path)), 0, 0)
		if e != unix.EACCES {
			return fmt.Errorf("execve %d of %d: %v, want the refusal %v", i, askerCalls, e, unix.EACCES)
		}
	}
	return nil
}

// Signals reach every thread of a Go process. One that lands in a call on the
// listener must neither close it (the execve then fails with ENOSYS and git
// does not start) nor lose an answer (the execve then never returns).
//
// The asking is another process, this test run again with askerEnv set. A
// thread of this one would not do: the filter lasts as long as its thread, and
// Go parks a main thread it should end, so the listener would never hang up.
func TestSignalsDoNotStopTheSupervisor(t *testing.T) {
	if os.Getenv(askerEnv) != "" {
		if err := askForExecve(); err != nil {
			t.Fatal(err)
		}
		return
	}
	needConfinement(t)
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	theirs := os.NewFile(uintptr(pair[1]), "asker")
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	asker := exec.CommandContext(ctx, "/proc/self/exe", "-test.run=^"+t.Name()+"$")
	asker.Env = append(os.Environ(), askerEnv+"=1")
	asker.ExtraFiles = []*os.File{theirs}
	var out bytes.Buffer
	asker.Stdout, asker.Stderr = &out, &out
	err = asker.Start()
	theirs.Close()
	if err != nil {
		unix.Close(pair[0])
		t.Fatal(err)
	}
	c := &Cmd{listenerErr: make(chan error, 1)}
	supervised := make(chan struct{})
	go func() {
		defer close(supervised)
		c.supervise(pair[0], nil, t.Name())
	}()
	asked := make(chan error, 1)
	go func() { asked <- asker.Wait() }()

	for {
		select {
		case err := <-asked:
			if ctx.Err() != nil {
				t.Fatalf("an execve got no answer: %d calls did not end in time", askerCalls)
			}
			if err != nil {
				t.Fatalf("%v\n%s", err, out.String())
			}
			select {
			case <-supervised:
			case <-time.After(5 * time.Second):
				t.Fatal("the supervisor outlived the filter's last user")
			}
			if err := <-c.listenerErr; err != nil || c.refused.Load() == nil {
				t.Fatalf("nothing was asked of the supervisor (listener: %v)", err)
			}
			return
		default:
		}
		for _, pid := range []int{os.Getpid(), asker.Process.Pid} {
			// The asker may have ended by now.
			threads, _ := os.ReadDir(fmt.Sprintf("/proc/%d/task", pid))
			for _, th := range threads {
				tid, _ := strconv.Atoi(th.Name())
				// What the Go scheduler itself sends to preempt a goroutine.
				_ = unix.Tgkill(pid, tid, unix.SIGURG)
			}
		}
		time.Sleep(20 * time.Microsecond)
	}
}

// Many at once, while the garbage collector stops the world: the notification
// is answered from this process, which must never be what waits for it. And
// every git leaves behind neither a descriptor nor a goroutine.
func TestConfinedGitsInParallelLeaveNothingBehind(t *testing.T) {
	needConfinement(t)
	repo := testRepo(t)
	count := func() (fds, gs int) {
		e, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Fatal(err)
		}
		return len(e), runtime.NumGoroutine()
	}
	if _, err := Command(context.Background(), repo, "status").Output(); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var gc sync.WaitGroup
	gc.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
				runtime.GC()
			}
		}
	})
	time.Sleep(50 * time.Millisecond)
	fds, gs := count()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 5 {
				if out, err := Command(context.Background(), repo, "status", "--porcelain").CombinedOutput(); err != nil {
					t.Errorf("%v %s", err, out)
				}
			}
		})
	}
	wg.Wait()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f, g := count()
		if f <= fds && g <= gs {
			break
		}
		if time.Now().After(deadline) {
			t.Errorf("descriptors %d -> %d, goroutines %d -> %d", fds, f, gs, g)
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	close(stop)
	gc.Wait()
}
