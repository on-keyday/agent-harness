//go:build linux && (amd64 || arm64)

package hostgit

import (
	"bytes"
	"debug/elf"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/on-keyday/agent-harness/harnessdirs"
	"github.com/on-keyday/agent-harness/internal/landlock"
	"github.com/on-keyday/agent-harness/runner/hostcmd"
)

// The confinement: git and everything it starts may execute git, and nothing
// else. Two kernel mechanisms, because neither is enough alone.
//
//   - Landlock grants EXECUTE on git's program file and on its ELF interpreter
//     (without which a dynamically linked git does not start), denies every
//     write but to /dev/null, and under LimitReads denies reads.
//   - A seccomp filter hands each execve to this process, which lets it
//     continue only when the path is git's. Landlock cannot tell the kernel
//     loading the interpreter for git from git being told to run the
//     interpreter by name, and the interpreter runs whatever file it is given:
//     with Landlock alone, `diff.external = /lib64/ld-linux-x86-64.so.2` ran a
//     program out of a submodule (measured 2026-12-24, git 2.56.1). The
//     kernel's own load of the interpreter is no system call, so the filter
//     never sees it.
//
// Letting a notified call continue after reading its arguments is unsafe
// against a caller that rewrites them meanwhile. The callers here are git
// processes only, which nothing else is running in; Landlock holds regardless.
//
// The filter has to be installed by the process that becomes git. Installing
// it on a thread of this one and starting git from there would stop this
// process: os/exec blocks the thread without giving up its P until the child's
// execve returns, and that execve waits for a goroutine here. So this binary
// is started as itself with argv[0] = trampolineArgv0; init below confines it
// and it execs git, keeping the pid the caller waits for.

const trampolineArgv0 = "harness-git-confined"

// trampolineSocket is the descriptor the trampoline sends the filter's
// listener over: the first of exec.Cmd.ExtraFiles.
const trampolineSocket = 3

// trampolineSpec is the trampoline's argv[1]. git's own argv follows it.
type trampolineSpec struct {
	Path string   // the git to exec
	Exec []string // files that may be executed
	// Read lists what may be read when LimitReads is set.
	LimitReads bool
	Read       []string
}

func init() {
	if len(os.Args) < 3 || os.Args[0] != trampolineArgv0 {
		return
	}
	err := trampoline(os.Args[1], os.Args[2:])
	fmt.Fprintf(os.Stderr, "hostgit: git was not started: %v\n", err)
	if transient(err) {
		os.Exit(exitTransient)
	}
	os.Exit(exitNotStarted)
}

// The trampoline's exit statuses when it could not become git.
const (
	exitTransient  = 124
	exitNotStarted = 125
)

// transient reports whether err says nothing about what this host can do: a
// resource that ran out, or a process that was killed.
func transient(err error) bool {
	for _, e := range []error{unix.EMFILE, unix.ENFILE, unix.ENOMEM, unix.EAGAIN, unix.EINTR, unix.ENOBUFS} {
		if errors.Is(err, e) {
			return true
		}
	}
	var exit *exec.ExitError
	return errors.As(err, &exit) && (!exit.Exited() || exit.ExitCode() == exitTransient)
}

// trampoline returns only on failure.
func trampoline(specJSON string, argv []string) error {
	runtime.LockOSThread()
	var spec trampolineSpec
	if err := json.Unmarshal([]byte(specJSON), &spec); err != nil {
		return err
	}
	const reads = unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR
	handled := landlock.HandledFS(landlock.ABI())
	if !spec.LimitReads {
		handled &^= reads
	}
	rules := []landlock.Rule{{Path: os.DevNull, Access: landlock.Dev}}
	for _, p := range spec.Exec {
		rules = append(rules, landlock.Rule{Path: p, Access: landlock.Read &^ unix.LANDLOCK_ACCESS_FS_READ_DIR})
	}
	if spec.LimitReads {
		for _, p := range spec.Read {
			rules = append(rules, landlock.Rule{Path: p, Access: reads})
		}
	}
	// No scoping: git signals nobody, and nothing here needs more.
	if err := landlock.RestrictThread(rules, handled, 0); err != nil {
		return err
	}
	listener, err := filterExecve()
	if err != nil {
		return err
	}
	if err := unix.Sendmsg(trampolineSocket, []byte{0}, unix.UnixRights(listener), nil, 0); err != nil {
		return fmt.Errorf("send the seccomp listener: %w", err)
	}
	unix.Close(listener)
	unix.Close(trampolineSocket)
	return fmt.Errorf("%s: %w", spec.Path, syscall.Exec(spec.Path, argv, os.Environ()))
}

// filterExecve installs, on the calling thread and all it starts, a filter
// that hands every execve to the returned listener and refuses the other ways
// to it: execveat, and system calls of another ABI (i386, x32), whose numbers
// differ. no_new_privs must be set.
func filterExecve() (int, error) {
	const (
		nrOff   = 0 // offsetof(struct seccomp_data, nr)
		archOff = 4 // offsetof(struct seccomp_data, arch)
		x32Bit  = 0x40000000
	)
	deny := uint32(unix.SECCOMP_RET_ERRNO | uint32(unix.EACCES))
	jeq := uint16(unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K)
	prog := []unix.SockFilter{
		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: archOff},
		{Code: jeq, K: auditArch, Jt: 0, Jf: 4}, // -> deny
		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: nrOff},
		{Code: jeq, K: unix.SYS_EXECVE, Jt: 3, Jf: 0},                             // -> notify
		{Code: jeq, K: unix.SYS_EXECVEAT, Jt: 1, Jf: 0},                           // -> deny
		{Code: unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K, K: x32Bit, Jt: 0, Jf: 2}, // -> allow
		{Code: unix.BPF_RET | unix.BPF_K, K: deny},                                // deny
		{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_USER_NOTIF},         // notify
		{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ALLOW},              // allow
	}
	fprog := unix.SockFprog{Len: uint16(len(prog)), Filter: &prog[0]}
	fd, _, e := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER,
		unix.SECCOMP_FILTER_FLAG_NEW_LISTENER, uintptr(unsafe.Pointer(&fprog)))
	runtime.KeepAlive(prog)
	if e != 0 {
		return -1, fmt.Errorf("seccomp user notification: %w", e)
	}
	return int(fd), nil
}

// gitProgram is what one `git` on PATH turned out to be.
type gitProgram struct {
	path string   // what is started
	argv []string // the paths an execve may name
	exec []string // the files Landlock lets be executed
	read []string // what git needs to read of itself

	// Why the confinement, or only its read limit, cannot be had. Empty when
	// it can.
	noExec, noReads string
}

var (
	programsMu sync.Mutex
	programs   = map[string]*gitProgram{}
)

// program resolves and probes the git found at path. The answer is a property
// of the kernel and the installation and is kept for the life of the process,
// until a file it names is gone (a git upgraded to another directory). A
// transient failure is an error and is not kept: git run unconfined from then
// on, because descriptors ran out once, is what must not happen.
func program(path string) (*gitProgram, error) {
	programsMu.Lock()
	defer programsMu.Unlock()
	if p := programs[path]; p != nil && p.present() {
		return p, nil
	}
	p, err := resolveProgram(path)
	if err == nil {
		err = p.probe()
	}
	if transient(err) {
		return nil, fmt.Errorf("hostgit: could not find out whether git can be confined: %w", err)
	}
	if err != nil {
		p = &gitProgram{noExec: err.Error(), noReads: err.Error()}
	}
	programs[path] = p
	switch {
	case p.noExec != "":
		slog.Warn(unconfinedWarning, "git", path, "reason", p.noExec)
	case p.noReads != "":
		slog.Warn("git on this host is confined to executing git, but what it reads in a nested repository is not limited", "git", path, "reason", p.noReads)
	default:
		slog.Info("git on this host is confined: it can execute nothing but git", "git", p.path)
	}
	return p, nil
}

func (p *gitProgram) present() bool {
	for _, f := range p.exec {
		if _, err := os.Stat(f); errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}

func resolveProgram(path string) (*gitProgram, error) {
	cmd := hostcmd.Command(path, "--exec-path")
	cmd.Dir = "/"
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s --exec-path: %w", path, err)
	}
	// The git that git itself starts for a second git command.
	execPath := strings.TrimSpace(string(out))
	own := filepath.Join(execPath, "git")

	p := &gitProgram{read: []string{execPath}}
	for _, f := range []string{path, own} {
		interp, err := elfInterpreter(f)
		if transient(err) {
			return nil, err
		}
		if err != nil {
			// A wrapper script on PATH needs a shell, which is what must not
			// start. The program it wraps is run instead.
			continue
		}
		if p.path == "" {
			p.path = f
		}
		p.argv = append(p.argv, f)
		p.exec = append(p.exec, f)
		if interp != "" {
			p.exec = append(p.exec, interp)
		}
	}
	if p.path == "" {
		return nil, fmt.Errorf("neither %s nor %s is an ELF program", path, own)
	}
	return p, nil
}

// elfInterpreter is the PT_INTERP of the ELF file at path, "" for a static one.
func elfInterpreter(path string) (string, error) {
	f, err := elf.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	for _, s := range f.Progs {
		if s.Type == elf.PT_INTERP {
			b, err := io.ReadAll(s.Open())
			return strings.TrimRight(string(b), "\x00"), err
		}
	}
	return "", nil
}

// probe runs `git --version` the way every later git will run. Kernel support
// is not enough to know: Landlock may be compiled in and not enabled, the
// notification refused by an outer container, git's memory unreadable
// (kernel.yama.ptrace_scope=2), a library somewhere systemRead does not list.
// The error is a transient one.
func (p *gitProgram) probe() error {
	try := func(limitReads bool) (string, error) {
		c := &Cmd{Cmd: hostcmd.Command(p.path, "--version"), confined: true, limitReads: limitReads}
		c.Dir = "/"
		var out bytes.Buffer
		c.Stdout, c.Stderr = &out, &out
		err := c.startIn(p)
		if err == nil {
			err = c.Wait()
			if e := <-c.listenerErr; err != nil && transient(e) {
				err = e
			}
		}
		if transient(err) {
			return "", err
		}
		if err != nil {
			return strings.TrimSpace(err.Error() + ": " + out.String()), nil
		}
		return "", nil
	}
	var err error
	if p.noExec, err = try(false); p.noExec != "" || err != nil {
		p.noReads = p.noExec
		return err
	}
	p.noReads, err = try(true)
	return err
}

// Confinement says why git started by Command is not confined on this host, or
// not limited in what it reads (LimitReads); each is "" when it is. The first
// call decides, and logs the answer.
func Confinement() (exec_, reads string) {
	if unconfinedByOperator() {
		return unconfinedEnv + " is set", unconfinedEnv + " is set"
	}
	path, err := exec.LookPath("git")
	if err != nil {
		return err.Error(), err.Error()
	}
	p, err := program(path)
	if err != nil {
		slog.Warn("cannot tell yet whether git on this host is confined; asked again at its next use", "err", err)
		return err.Error(), err.Error()
	}
	return p.noExec, p.noReads
}

var operatorWarnOnce sync.Once

func unconfinedByOperator() bool {
	if os.Getenv(unconfinedEnv) != "1" {
		return false
	}
	operatorWarnOnce.Do(func() { slog.Warn(unconfinedWarning, "reason", unconfinedEnv+"=1") })
	return true
}

func (c *Cmd) startConfined() error {
	if unconfinedByOperator() {
		return c.Cmd.Start()
	}
	p, err := program(c.Path)
	if err != nil {
		return err
	}
	if p.noExec != "" {
		return c.Cmd.Start()
	}
	if p.noReads != "" {
		c.limitReads = false
	}
	return c.startIn(p)
}

func (c *Cmd) startIn(p *gitProgram) error {
	spec := trampolineSpec{Path: p.path, Exec: p.exec, LimitReads: c.limitReads}
	if c.limitReads {
		for _, list := range [][]string{systemRead, p.read, hostConfigFiles(p.path), c.readable} {
			for _, f := range list {
				// Absolute: with no HOME the config paths would name files here.
				if _, err := os.Stat(f); err == nil && filepath.IsAbs(f) {
					spec.Read = append(spec.Read, f)
				}
			}
		}
	}
	b, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("hostgit: socketpair: %w", err)
	}
	dir := c.Dir
	if real, err := os.Readlink(dir); err == nil && strings.HasPrefix(dir, "/proc/self/fd/") {
		dir = real // for the log: the descriptor means nothing there
	}
	theirs := os.NewFile(uintptr(pair[1]), "hostgit-trampoline")
	defer theirs.Close()

	// /proc/self/exe is this process's own program even after `make build`
	// has replaced the file it came from.
	c.Path = "/proc/self/exe"
	c.Args = append([]string{trampolineArgv0, string(b)}, c.Args...)
	c.ExtraFiles = []*os.File{theirs}
	if c.Env == nil {
		c.Env = os.Environ()
	}
	// Nothing can be written, so the index is not refreshed on the way.
	c.Env = append(c.Env, "GIT_OPTIONAL_LOCKS=0")
	if err := c.Cmd.Start(); err != nil {
		unix.Close(pair[0])
		return err
	}
	c.listenerErr = make(chan error, 1)
	go c.supervise(pair[0], p.argv, dir)
	return nil
}

// supervise answers the execve notifications of one git and all it starts,
// until the last of them is gone. It ends by itself: the socket reads
// end-of-file when the trampoline died before sending the listener, and the
// listener hangs up with the filter's last user.
func (c *Cmd) supervise(sock int, allowed []string, dir string) {
	listener, err := receiveListener(sock)
	unix.Close(sock)
	c.listenerErr <- err
	if err != nil {
		return // the trampoline has said why on git's stderr
	}
	defer unix.Close(listener)

	refused := 0
	defer func() {
		if refused > 0 {
			slog.Warn("git on this host was refused a command its config names", "command", *c.refused.Load(), "refused", refused, "dir", dir)
		}
	}()
	// Closing the listener while git runs makes its next execve fail with
	// ENOSYS, so only the filter's last user ending (POLLHUP) ends this quietly.
	abandon := func(call string, err error) {
		slog.Warn("git's execve calls are no longer answered: it fails at its next one", "call", call, "err", err, "dir", dir)
	}
	for {
		fds := []unix.PollFd{{Fd: int32(listener), Events: unix.POLLIN}}
		if _, err := unix.Poll(fds, -1); err == unix.EINTR || err == unix.ENOMEM {
			continue
		} else if err != nil {
			abandon("poll", err)
			return
		}
		switch got := fds[0].Revents; {
		case got&unix.POLLIN != 0:
		case got&unix.POLLHUP != 0:
			return
		case got&unix.POLLNVAL != 0:
			abandon("poll", unix.EBADF)
			return
		default:
			// POLLERR alone is the listener's EINTR: a signal came while its poll
			// waited for the filter's lock (seccomp_notify_poll). This process
			// gets them all the time, for the scheduler and for ended children.
			continue
		}
		var req seccompNotif
		if e := ioctl(listener, unix.SECCOMP_IOCTL_NOTIF_RECV, unsafe.Pointer(&req)); e == unix.EINTR || e == unix.ENOENT {
			continue // ENOENT: the caller was killed while it waited
		} else if e != 0 {
			abandon("receive", e)
			return
		}
		resp := seccompNotifResp{ID: req.ID, Flags: unix.SECCOMP_USER_NOTIF_FLAG_CONTINUE}
		if ok, err := mayExec(int(req.PID), req.Args[0], allowed); !ok {
			resp.Flags, resp.Error = 0, -int32(unix.EACCES)
			if refused++; refused == 1 {
				cmd := fmt.Sprintf("unreadable: %v", err)
				if err == nil {
					cmd = describeExec(int(req.PID), req.Args[0], req.Args[1])
				}
				c.refused.Store(&cmd)
			}
		}
		// The caller may be gone by now, its pid another process's: then what
		// was read is not its, and the answer goes nowhere (ENOENT).
		e := unix.EINTR
		for e == unix.EINTR { // not delivered: git would wait for it forever
			e = ioctl(listener, unix.SECCOMP_IOCTL_NOTIF_SEND, unsafe.Pointer(&resp))
		}
		if e != 0 && e != unix.ENOENT {
			abandon("answer", e)
			return
		}
	}
}

func receiveListener(sock int) (int, error) {
	buf, oob := make([]byte, 1), make([]byte, unix.CmsgSpace(4))
	var n, oobn, flags int
	var err error
	for {
		n, oobn, flags, _, err = unix.Recvmsg(sock, buf, oob, unix.MSG_CMSG_CLOEXEC)
		if err != unix.EINTR {
			break
		}
	}
	if err != nil {
		return -1, err
	}
	if n == 0 {
		return -1, io.EOF
	}
	if flags&unix.MSG_CTRUNC != 0 {
		return -1, unix.EMFILE // no descriptor left to receive it in
	}
	msgs, err := unix.ParseSocketControlMessage(oob[:oobn])
	if err != nil || len(msgs) != 1 {
		return -1, errors.New("no listener in the message")
	}
	fds, err := unix.ParseUnixRights(&msgs[0])
	if err != nil || len(fds) != 1 {
		return -1, errors.New("no listener in the message")
	}
	return fds[0], nil
}

// struct seccomp_notif and seccomp_notif_resp (linux/seccomp.h).
type seccompNotif struct {
	ID         uint64
	PID, Flags uint32
	Nr         int32
	Arch       uint32
	IP         uint64
	Args       [6]uint64
}

type seccompNotifResp struct {
	ID    uint64
	Val   int64
	Error int32
	Flags uint32
}

func ioctl(fd int, req uintptr, arg unsafe.Pointer) unix.Errno {
	_, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), req, uintptr(arg))
	return e
}

func mayExec(pid int, pathAddr uint64, allowed []string) (bool, error) {
	path, err := readString(pid, pathAddr)
	return err == nil && slices.Contains(allowed, path), err
}

// describeExec is what a refused execve asked for, for the log: its argv, so
// that a command git gives to `sh -c` is named.
func describeExec(pid int, pathAddr, argvAddr uint64) string {
	path, err := readString(pid, pathAddr)
	if err != nil {
		return "unreadable: " + err.Error()
	}
	words := []string{path}
	for i := uint64(1); i < 4; i++ {
		ptr := make([]byte, 8)
		if n, err := readMemory(pid, argvAddr+8*i, ptr); err != nil || n != 8 {
			break
		}
		addr := *(*uint64)(unsafe.Pointer(&ptr[0]))
		if addr == 0 {
			break
		}
		s, err := readString(pid, addr)
		if err != nil {
			break
		}
		words = append(words, s)
	}
	s := strings.Join(words, " ")
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	return s
}

// readString reads a NUL-terminated string of at most PATH_MAX from pid, a
// page at a time: the string may end just before an unmapped one.
func readString(pid int, addr uint64) (string, error) {
	const page = 4096
	var s []byte
	for len(s) < unix.PathMax {
		buf := make([]byte, page-addr%page)
		n, err := readMemory(pid, addr, buf)
		if err != nil {
			return "", err
		}
		if n == 0 {
			break
		}
		if i := bytes.IndexByte(buf[:n], 0); i >= 0 {
			return string(append(s, buf[:i]...)), nil
		}
		s = append(s, buf[:n]...)
		addr += uint64(n)
	}
	return "", errors.New("string too long")
}

func readMemory(pid int, addr uint64, buf []byte) (int, error) {
	local := []unix.Iovec{{Base: &buf[0]}}
	local[0].SetLen(len(buf))
	return unix.ProcessVMReadv(pid, local, []unix.RemoteIovec{{Base: uintptr(addr), Len: len(buf)}}, 0)
}

// systemRead is what a dynamically linked git opens of the system. Of /etc
// only the files it needs: the rest is the host's configuration.
var systemRead = []string{
	"/usr", "/lib", "/lib32", "/lib64", "/libx32", "/bin", "/sbin", "/nix/store", "/gnu/store",
	"/etc/ld.so.cache", "/etc/ld.so.preload", "/etc/gitconfig", "/etc/gitattributes",
	"/etc/localtime", "/etc/locale.alias", "/etc/passwd", "/etc/nsswitch.conf",
	"/dev/null", "/dev/zero", "/dev/random", "/dev/urandom",
}

// hostConfigFiles is the host's own git config, with every file it names:
// git dies on a config file it may not open. Asked of git at each use, with no
// repository in reach, so an edit of the config needs no restart here.
func hostConfigFiles(git string) []string {
	home, _ := os.UserHomeDir()
	files := []string{filepath.Join(home, ".gitconfig")}
	if dir, err := harnessdirs.GitUserConfig(); err == nil {
		// Not the directory: a credential store may be beside them.
		for _, name := range []string{"config", "ignore", "attributes"} {
			files = append(files, filepath.Join(dir, name))
		}
	}
	for _, v := range []string{"GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM"} {
		if f := os.Getenv(v); f != "" {
			files = append(files, f)
		}
	}
	list := func(args ...string) string {
		cmd := hostcmd.Command(git, append([]string{"config", "--null", "--show-origin", "--includes", "--list"}, args...)...)
		cmd.Dir = "/"
		cmd.Env = append(os.Environ(), "GIT_DIR=/dev/null")
		out, _ := cmd.Output()
		return string(out)
	}
	found, conditional := namedByConfig(list(), home)
	files = append(files, found...)
	// An include whose condition did not hold here may hold where git is about
	// to run, so what it names in turn is wanted too. Bounded for a cycle.
	for i := 0; i < len(conditional) && i < 32; i++ {
		found, more := namedByConfig(list("--file", conditional[i]), home)
		files = append(append(files, conditional[i]), found...)
		for _, f := range more {
			if !slices.Contains(conditional, f) {
				conditional = append(conditional, f)
			}
		}
	}
	return files
}

// namedByConfig picks the files out of `git config --null --show-origin
// --list`: the origins, and the values that name a file git opens. Includes
// under a condition are apart: git may not have followed them.
func namedByConfig(list, home string) (files, conditional []string) {
	fields := strings.Split(list, "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		origin, isFile := strings.CutPrefix(fields[i], "file:")
		if isFile {
			files = append(files, origin)
		}
		key, value, _ := strings.Cut(fields[i+1], "\n")
		onCondition := strings.HasPrefix(key, "includeif.") && strings.HasSuffix(key, ".path")
		include := key == "include.path" || onCondition
		if value == "" || !(include || key == "core.excludesfile" || key == "core.attributesfile") {
			continue
		}
		if rest, ok := strings.CutPrefix(value, "~/"); ok {
			value = filepath.Join(home, rest)
		} else if !filepath.IsAbs(value) {
			if !isFile || !include {
				continue
			}
			value = filepath.Join(filepath.Dir(origin), value)
		}
		if onCondition {
			conditional = append(conditional, value)
		} else {
			files = append(files, value)
		}
	}
	return files, conditional
}
