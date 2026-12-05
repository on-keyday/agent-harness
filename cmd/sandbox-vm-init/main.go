//go:build linux

// sandbox-vm-init is PID 1 of a Firecracker sandbox guest: it makes the
// read-only image a writable root (an overlay on tmpfs), mounts the run's
// disks at their host paths, brings up eth0, dials the host over vsock, and
// runs the agent the host's manifest names (session.go), reaping every orphan
// meanwhile. When the agent ends and its changes are sent, it reboots the
// guest, which ends the VM (reboot=k). Built static (CGO_ENABLED=0) into the
// rootfs by `sandbox-vm rootfs`. Design:
// docs/superpowers/specs/2026-12-05-sandbox-firecracker-runtime-design.md §4.5.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/on-keyday/agent-harness/sandboxvm"
	"golang.org/x/sys/unix"
)

// vsockPort is where the host listens (its uds_path + "_1024").
const vsockPort = 1024

func main() {
	if os.Getpid() != 1 {
		fmt.Fprintln(os.Stderr, "sandbox-vm-init: runs only as the guest's PID 1")
		os.Exit(2)
	}
	// The kernel starts init with no PATH; the helpers it runs (ip) and the
	// agent's own lookups need one.
	os.Setenv("PATH", "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin")
	r := &reaper{done: map[int]int{}}
	r.cond = sync.NewCond(&r.mu)
	go r.loop()
	waitPID = r.wait

	if err := setupRoot(); err != nil {
		fatal("root: %v", err)
	}
	conn, err := dialHost()
	if err != nil {
		fatal("vsock: %v", err)
	}
	t, b, err := sandboxvm.ReadFrame(conn)
	if err != nil || t != sandboxvm.FrameManifest {
		fatal("manifest: frame %v, %v", t, err)
	}
	var m sandboxvm.Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		fatal("manifest: %v", err)
	}
	var ra sandboxvm.RecordAssembler
	for {
		t, b, err := sandboxvm.ReadFrame(conn)
		if err != nil {
			fatal("record: %v", err)
		}
		if t == sandboxvm.FrameRecordDone {
			break
		}
		if t == sandboxvm.FrameRecord {
			ra.Add(b)
		}
	}
	rec, err := ra.Record()
	if err != nil {
		fatal("%v", err)
	}
	if err := netUp(m.Addr, m.Gateway); err != nil {
		sandboxvm.WriteFrame(conn, sandboxvm.FrameLog, []byte("sandbox-vm-init: network: "+err.Error()))
	}
	err = mountDisks(m.Mounts)
	if err == nil {
		// A program that is not where the agent expects it would fail later
		// and obscurely; it stops the run as a disk does (plan ruling S5).
		isDir := func(p string) bool { fi, err := os.Stat(p); return err == nil && fi.IsDir() }
		err = bindAll(m.Binds, isDir, func(src, dst string) error { return unix.Mount(src, dst, "", unix.MS_BIND, "") })
	}
	if err != nil {
		// No agent and no sync: an unmounted worktree path is an empty
		// directory, which a sync would read as "everything was deleted".
		sandboxvm.WriteFrame(conn, sandboxvm.FrameLog, []byte("sandbox-vm-init: disks: "+err.Error()+"; the agent is not started"))
		b, _ := sandboxvm.Exit{Code: 125}.Encode()
		sandboxvm.WriteFrame(conn, sandboxvm.FrameExit, b)
		conn.Close()
		end()
	}
	syncRequiresMount = true
	if _, err := runSession(conn, m, rec, startAgent); err != nil {
		fmt.Fprintf(os.Stderr, "sandbox-vm-init: session: %v\n", err)
	}
	conn.Close()
	end()
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "sandbox-vm-init: "+format+"\n", args...)
	end()
}

// end flushes the disks and reboots, which ends a Firecracker VM.
func end() {
	unix.Sync()
	unix.Reboot(unix.LINUX_REBOOT_CMD_RESTART)
	select {}
}

// setupRoot puts a tmpfs-backed overlay over the read-only image and pivots
// into it, then mounts the pseudo filesystems.
func setupRoot() error {
	steps := []struct {
		src, dst, fstype string
		flags            uintptr
		data             string
	}{
		{"tmpfs", "/run", "tmpfs", 0, "mode=0755"},
	}
	for _, s := range steps {
		if err := unix.Mount(s.src, s.dst, s.fstype, s.flags, s.data); err != nil {
			return fmt.Errorf("mount %s: %w", s.dst, err)
		}
	}
	for _, d := range []string{"/run/ov/upper", "/run/ov/work", "/run/ov/root"} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	if err := unix.Mount("overlay", "/run/ov/root", "overlay", 0,
		"lowerdir=/,upperdir=/run/ov/upper,workdir=/run/ov/work"); err != nil {
		return fmt.Errorf("overlay: %w", err)
	}
	if err := os.MkdirAll("/run/ov/root/oldroot", 0o755); err != nil {
		return err
	}
	if err := unix.PivotRoot("/run/ov/root", "/run/ov/root/oldroot"); err != nil {
		return fmt.Errorf("pivot_root: %w", err)
	}
	if err := unix.Chdir("/"); err != nil {
		return err
	}
	if err := unix.Unmount("/oldroot", unix.MNT_DETACH); err != nil {
		return fmt.Errorf("detach old root: %w", err)
	}
	os.Remove("/oldroot")
	for _, s := range []struct {
		src, dst, fstype string
		flags            uintptr
		data             string
	}{
		{"proc", "/proc", "proc", 0, ""},
		{"sysfs", "/sys", "sysfs", 0, ""},
		{"devtmpfs", "/dev", "devtmpfs", 0, "mode=0755"},
		{"devpts", "/dev/pts", "devpts", 0, "gid=5,mode=620,ptmxmode=666"},
		{"tmpfs", "/tmp", "tmpfs", 0, "mode=1777"},
		{"tmpfs", "/run", "tmpfs", 0, "mode=0755"},
	} {
		if err := os.MkdirAll(s.dst, 0o755); err != nil {
			return err
		}
		if err := unix.Mount(s.src, s.dst, s.fstype, s.flags, s.data); err != nil {
			return fmt.Errorf("mount %s: %w", s.dst, err)
		}
	}
	return nil
}

func dialHost() (*os.File, error) {
	var last error
	for i := 0; i < 50; i++ {
		fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		if err != nil {
			return nil, err
		}
		if err = unix.Connect(fd, &unix.SockaddrVM{CID: unix.VMADDR_CID_HOST, Port: vsockPort}); err == nil {
			return os.NewFile(uintptr(fd), "vsock"), nil
		}
		unix.Close(fd)
		last = err
		time.Sleep(100 * time.Millisecond)
	}
	return nil, last
}

func netUp(addr, gw string) error {
	for _, args := range [][]string{
		{"link", "set", "lo", "up"},
		{"addr", "add", addr, "dev", "eth0"},
		{"link", "set", "eth0", "up"},
		{"route", "add", "default", "via", gw},
	} {
		if out, code := helper("ip", args...); code != 0 {
			return fmt.Errorf("ip %v: exit %d: %s", args, code, out)
		}
	}
	return nil
}

// helper runs a command and waits through the reaper, whose wait4(-1) would
// otherwise race exec.Cmd.Wait (review 2, M1).
func helper(name string, args ...string) (string, int) {
	r, w, err := os.Pipe()
	if err != nil {
		return err.Error(), -1
	}
	cmd := exec.Command(name, args...)
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Start(); err != nil {
		w.Close()
		r.Close()
		return err.Error(), -1
	}
	w.Close()
	out, _ := io.ReadAll(r)
	r.Close()
	return string(out), waitPID(cmd.Process.Pid)
}

// mountDisks mounts each disk at its host path. A read-write disk (the
// worktree) commits its journal every second, so a VM that is killed has
// left as much as possible on the image for the rescue (plan ruling R7).
func mountDisks(ms []sandboxvm.Mount) error {
	for _, m := range ms {
		if err := os.MkdirAll(m.Path, 0o755); err != nil {
			return err
		}
		var flags uintptr
		// commit=1,nodelalloc: data reaches the image within a second, not at
		// the 30 s writeback (review 3, I7), for the rescue of a killed VM.
		data := "commit=1,nodelalloc"
		if m.ReadOnly {
			flags, data = unix.MS_RDONLY, "noload"
		}
		if err := unix.Mount(m.Device, m.Path, "ext4", flags, data); err != nil {
			return fmt.Errorf("mount %s on %s: %w", m.Device, m.Path, err)
		}
		if !m.ReadOnly {
			// mkfs.ext4 made it; the host's tree has none, and the sync
			// would otherwise bring it back.
			os.Remove(m.Path + "/lost+found")
		}
	}
	return nil
}

// bindAll binds each program onto its path, creating the path (an empty
// file, or a directory for a directory program such as pi's package) when
// the image has none.
func bindAll(binds []sandboxvm.Bind, isDir func(string) bool, mount func(src, dst string) error) error {
	for _, b := range binds {
		if err := os.MkdirAll(filepath.Dir(b.Dst), 0o755); err != nil {
			return err
		}
		if isDir(b.Src) {
			if err := os.MkdirAll(b.Dst, 0o755); err != nil {
				return err
			}
			if err := mount(b.Src, b.Dst); err != nil {
				return fmt.Errorf("bind %s on %s: %w", b.Src, b.Dst, err)
			}
			continue
		}
		// O_RDONLY: an existing file of the image is not copied up.
		f, err := os.OpenFile(b.Dst, os.O_CREATE|os.O_RDONLY, 0o755)
		if err != nil {
			return err
		}
		f.Close()
		if err := mount(b.Src, b.Dst); err != nil {
			return fmt.Errorf("bind %s on %s: %w", b.Src, b.Dst, err)
		}
	}
	return nil
}

// reaper collects every child of PID 1 and keeps the statuses for wait.
type reaper struct {
	mu   sync.Mutex
	cond *sync.Cond
	done map[int]int
}

func (r *reaper) loop() {
	ch := make(chan os.Signal, 16)
	signal.Notify(ch, syscall.SIGCHLD)
	for {
		for {
			var ws syscall.WaitStatus
			pid, err := syscall.Wait4(-1, &ws, syscall.WNOHANG, nil)
			if pid <= 0 || err != nil {
				break
			}
			r.mu.Lock()
			r.done[pid] = statusCode(ws)
			r.cond.Broadcast()
			r.mu.Unlock()
		}
		<-ch
	}
}

func (r *reaper) wait(pid int) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	for {
		if c, ok := r.done[pid]; ok {
			delete(r.done, pid)
			return c
		}
		r.cond.Wait()
	}
}
