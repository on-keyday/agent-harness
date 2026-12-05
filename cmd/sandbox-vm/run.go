//go:build linux

package main

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/on-keyday/agent-harness/sandboxvm"
	"golang.org/x/term"
)

const guestPort = 1024 // the guest dials CID 2 port 1024: <uds_path>_1024

// runMain is `sandbox-vm run --config FILE`: the whole run, in the
// foreground of the runner's terminal (the wrapper execs it). It exits with
// the agent's exit code.
func runMain(args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	cfgPath := fs.String("config", "", "the run config (JSON)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	code, err := runVM(c, self)
	if err != nil {
		return err
	}
	os.Exit(code)
	return nil
}

// runVM starts everything for c and relays until the guest exits. Every child
// stays in this process's group, which <RunDir>/pgid names for the reaper.
func runVM(c RunConfig, self string) (int, error) {
	// Lead a process group of its own (the runner's session leader already
	// does), so the reaper can end the VM, pasta and the proxy as one group,
	// and only those.
	if syscall.Getpgrp() != os.Getpid() {
		if err := syscall.Setpgid(0, 0); err != nil {
			return 0, fmt.Errorf("setpgid: %w", err)
		}
	}
	signal.Ignore(syscall.SIGPIPE) // a closed stdout must not end the run before the sync (review 3, M6)
	// The runner ends a session with SIGHUP, SIGTERM 1 s later and SIGKILL at
	// 2 s. Before the guest is up a signal ends the run at once; after, it is
	// passed on as a Hangup and the guest syncs at once (spec §4.6 "Cancel").
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(sigs)
	var cleanup []func()
	defer func() {
		for i := len(cleanup) - 1; i >= 0; i-- {
			cleanup[i]()
		}
	}()
	c.takeProxyPassEnv() // before any child: none but the proxy gets the key
	n, err := startNetns(c.RunDir, self)
	if err != nil {
		return 0, err
	}
	cleanup = append(cleanup, n.Close)
	if err := os.WriteFile(filepath.Join(c.RunDir, "pgid"), []byte(strconv.Itoa(n.Pgid())+"\n"), 0o600); err != nil {
		return 0, err
	}
	gw, err := n.gateway()
	if err != nil {
		return 0, err
	}
	fwd := serverForward(c, gw)
	if c.Server != nil && fwd == nil {
		fmt.Fprintf(os.Stderr, "[sandbox-vm] warning: the harness server is at %s, the address pasta maps to this host's loopback in the VM's network; it is not forwarded, and harness-cli in this task will not connect\n", c.Server.IP)
	}
	if err := n.setup(c.ProxyPort, c.InjectPort, fwd); err != nil {
		return 0, err
	}
	proxy, err := startProxy(n, self, c)
	if err != nil {
		return 0, err
	}
	cleanup = append(cleanup, func() { proxy.Process.Kill(); proxy.Wait() })

	wtImg, gitImg, rec, err := makeDisks(c)
	if err != nil {
		return 0, err
	}
	progsImg := ""
	if len(c.Programs) > 0 {
		if progsImg, err = progsImage(c.Cache, c.Programs, c.UID, c.GID); err != nil {
			return 0, fmt.Errorf("the program disk: %w", err)
		}
	}
	stateImg := ""
	if c.StateDir != "" {
		if stateImg, err = makeStateDisk(c); err != nil {
			return 0, fmt.Errorf("the state disk: %w", err)
		}
	}
	vmJSON, err := firecrackerConfig(c, progsImg != "", stateImg != "")
	if err != nil {
		return 0, err
	}
	vmPath := filepath.Join(c.RunDir, "vm.json")
	if err := os.WriteFile(vmPath, vmJSON, 0o600); err != nil {
		return 0, err
	}
	vsockDir := filepath.Join(c.RunDir, "vsock")
	if err := os.MkdirAll(vsockDir, 0o700); err != nil {
		return 0, err
	}
	// Bound through the directory's fd: the run directory's path is longer
	// than a unix socket path may be (108 bytes).
	dirf, err := os.Open(vsockDir)
	if err != nil {
		return 0, err
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: fmt.Sprintf("/proc/self/fd/%d/v.sock_%d", dirf.Fd(), guestPort), Net: "unix"})
	dirf.Close()
	if err != nil {
		return 0, err
	}
	ln.SetUnlinkOnClose(false) // the name was relative to a closed fd; the reaper removes the directory
	defer ln.Close()

	fcLog := filepath.Join(c.RunDir, "firecracker.log")
	logf, err := os.OpenFile(fcLog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, err
	}
	fcRoot := filepath.Join(c.RunDir, "fc-root")
	if err := os.MkdirAll(fcRoot, 0o700); err != nil {
		return 0, err
	}
	var diskBinds []string
	if progsImg != "" {
		diskBinds = []string{"--bind", progsImg + ":" + jailProgs + ":ro"}
	}
	if stateImg != "" {
		diskBinds = append(diskBinds, "--bind", stateImg+":"+jailState)
	}
	fcArgs := append([]string{"--mount", "--pid", "--fork", "--kill-child", "--propagation", "private", self, "jail", "--root", fcRoot,
		"--bind", c.Firecracker + ":/firecracker:ro"}, diskBinds...)
	fc := n.command("unshare", append(fcArgs,
		"--bind", c.Kernel+":"+jailKernel+":ro",
		"--bind", c.Rootfs+":"+jailRootfs+":ro",
		"--bind", wtImg+":"+jailWorktree,
		"--bind", gitImg+":"+jailGit+":ro",
		"--bind", vmPath+":/vm.json:ro",
		"--bind", vsockDir+":"+jailVsockDir,
		"--dev", "/dev/kvm:/dev/kvm",
		"--dev", "/dev/net/tun:/dev/net/tun",
		"--", "/firecracker", "--no-api", "--config-file", "/vm.json")...)
	fc.Env = []string{"PATH=" + os.Getenv("PATH"), "SANDBOX_VM_TEST_MAIN=" + os.Getenv("SANDBOX_VM_TEST_MAIN")}
	fc.Stdout, fc.Stderr = logf, logf
	fc.SysProcAttr = n.groupAttr()
	if err := fc.Start(); err != nil {
		logf.Close()
		return 0, fmt.Errorf("firecracker: %w", err)
	}
	logf.Close()
	fcDone := make(chan struct{})
	go func() { fc.Wait(); close(fcDone) }()
	cleanup = append(cleanup, func() {
		fc.Process.Kill()
		<-fcDone
	})

	conn, sig, err := waitGuest(ln, 30*time.Second, fcDone, sigs)
	if sig != nil {
		return 128 + int(sig.(syscall.Signal)), nil
	}
	if err != nil {
		return 0, fmt.Errorf("the guest did not connect: %v (firecracker log: %s)", err, lastLine(fcLog))
	}
	defer conn.Close()
	// The guest is up: from now on its disk is worth a rescue (review 3, I6).
	os.WriteFile(filepath.Join(c.RunDir, "connected"), nil, 0o600)
	// Every child is running: from here on this process writes only in the
	// worktree and the run directory (spec §4.3, the sync receiver).
	if err := restrictWrites([]string{c.Worktree, c.RunDir}); err != nil {
		return 0, err
	}

	stdinFd := int(os.Stdin.Fd())
	tty := term.IsTerminal(stdinFd)
	var rows, cols uint16
	var winch chan [2]uint16
	if tty {
		if w, h, err := term.GetSize(stdinFd); err == nil {
			cols, rows = uint16(w), uint16(h)
		}
		if old, err := term.MakeRaw(stdinFd); err == nil {
			defer term.Restore(stdinFd, old)
		}
		winch = make(chan [2]uint16, 4)
		sig := make(chan os.Signal, 4)
		signal.Notify(sig, syscall.SIGWINCH)
		defer signal.Stop(sig)
		go func() {
			for range sig {
				if w, h, err := term.GetSize(stdinFd); err == nil {
					winch <- [2]uint16{uint16(h), uint16(w)}
				}
			}
		}()
	}
	m := manifestFor(c, tty, rows, cols, fwd)
	if err := sendManifest(conn, m, rec); err != nil {
		return 0, err
	}
	recv := &sandboxvm.Receiver{Worktree: c.Worktree, Record: rec, Writable: c.Writable, Limit: c.ByteLimit,
		RecordPath: filepath.Join(c.RunDir, "record.json"),
		Log:        func(f string, a ...any) { fmt.Fprintf(os.Stderr, "[sandbox-vm] "+f+"\r\n", a...) }}
	hangup := make(chan struct{})
	go func() {
		if _, ok := <-sigs; ok {
			// Named now, while the runner log still takes lines: if the sync
			// does not finish before the runner's SIGKILL, the reaper keeps
			// what did not arrive there (review, I-2).
			if c.RescueDir != "" {
				fmt.Fprintf(os.Stderr, "[sandbox-vm] ending: changes that do not sync in time are kept in %s\r\n", c.RescueDir)
			}
			close(hangup)
		}
	}()
	code, synced, err := relay(conn, os.Stdin, os.Stdout, os.Stderr, winch, recv, hangup)
	if synced {
		// At once: the runner's SIGKILL may land in the wait below (review 3, M1).
		os.WriteFile(filepath.Join(c.RunDir, "synced"), nil, 0o600)
	}
	// The guest flushes its disks and reboots after Exit; killing the VM
	// first would lose what it had not yet written (the rescue reads the
	// image).
	select {
	case <-fcDone:
	case <-time.After(5 * time.Second):
	}
	if err != nil {
		return 0, err
	}
	return code, nil
}

func sendManifest(conn net.Conn, m sandboxvm.Manifest, rec sandboxvm.Record) error {
	b, err := jsonMarshal(m)
	if err != nil {
		return err
	}
	if err := sandboxvm.WriteFrame(conn, sandboxvm.FrameManifest, b); err != nil {
		return err
	}
	chunks, err := sandboxvm.EncodeRecordChunks(rec)
	if err != nil {
		return err
	}
	for _, ch := range chunks {
		if err := sandboxvm.WriteFrame(conn, sandboxvm.FrameRecord, ch); err != nil {
			return err
		}
	}
	return sandboxvm.WriteFrame(conn, sandboxvm.FrameRecordDone, nil)
}

// waitGuest waits for the guest's connection, or firecracker's end, or the
// timeout, or a signal (returned, with no error: the caller ends the run).
func waitGuest(ln *net.UnixListener, timeout time.Duration, fcDone <-chan struct{}, sigs <-chan os.Signal) (net.Conn, os.Signal, error) {
	type res struct {
		c   net.Conn
		err error
	}
	ch := make(chan res, 1)
	ln.SetDeadline(time.Now().Add(timeout))
	go func() { c, err := ln.Accept(); ch <- res{c, err} }()
	select {
	case r := <-ch:
		return r.c, nil, r.err
	case <-fcDone:
		return nil, nil, errors.New("firecracker exited")
	case s := <-sigs:
		return nil, s, nil
	}
}
