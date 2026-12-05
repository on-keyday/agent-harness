//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/on-keyday/agent-harness/sandboxvm"
)

// RunConfig is what the wrapper decided for one run, written as JSON and
// read by `sandbox-vm run --config FILE`. Writable is relative to Worktree.
type RunConfig struct {
	RunDir      string   `json:"run_dir"`
	Worktree    string   `json:"worktree"`
	GitCommon   string   `json:"git_common"`
	Kernel      string   `json:"kernel"`
	Firecracker string   `json:"firecracker"`
	Rootfs      string   `json:"rootfs"`
	ProxyBin    string   `json:"proxy_bin"`
	ProxyLog    string   `json:"proxy_log"`
	RescueDir   string   `json:"rescue_dir"`
	TaskID      string   `json:"task_id"`
	ProxyEnv    []string `json:"proxy_env"`
	Env         []string `json:"env"`
	Argv        []string `json:"argv"`
	Writable    []string `json:"writable"`
	UID         int      `json:"uid"`
	GID         int      `json:"gid"`
	Vcpus       int      `json:"vcpus"`
	MemMiB      int      `json:"mem_mib"`
	ProxyPort   int      `json:"proxy_port"`
	Home        string   `json:"home"`
	ByteLimit   int64    `json:"byte_limit"`
	// PassEnv names the HARNESS_* variables the guest gets; their values are
	// read from this process's environment (the wrapper execs it), so no
	// task credential is written into the config.
	PassEnv []string `json:"pass_env"`
	// Server is the harness server the guest's harness-cli dials, when
	// bridged: forwarded from the tap, one ip:proto:port (spec §4.2).
	Server *Server `json:"server,omitempty"`
	// Programs are host files the guest gets at their guest paths, from a
	// read-only disk cached under Cache by content (spec §4.4).
	Programs []Program `json:"programs"`
	Cache    string    `json:"cache"`
	// StateDir is the staged home the state disk is made from, mounted at
	// Home in the guest; empty = no state disk (spec §4.4, plan ruling T1).
	StateDir string `json:"state_dir"`
	// InjectPort is the credential injector's port on the tap address (0 =
	// no injection); RelaySocket is claude's host relay, bound into the
	// proxy's jail; ProxyPassEnv names what the proxy gets from this
	// process's environment (pi's key), never written to this file.
	InjectPort   int      `json:"inject_port"`
	RelaySocket  string   `json:"relay_socket"`
	ProxyPassEnv []string `json:"proxy_pass_env"`
	// SyncInterval is the live sync's period in seconds (stage 3); 0 syncs
	// at the end only.
	SyncInterval int `json:"sync_interval"`

	// passVals holds ProxyPassEnv's values once takeProxyPassEnv has moved
	// them out of this process's environment.
	passVals map[string]string
}

// takeProxyPassEnv moves the by-name proxy variables (the injector's key)
// out of this process's environment, so the netns holder, pasta and the
// helpers this process starts do not inherit them (review of 386dd88d, M3);
// proxyEnv hands them to the proxy alone.
func (c *RunConfig) takeProxyPassEnv() {
	c.passVals = map[string]string{}
	for _, name := range c.ProxyPassEnv {
		if v, ok := os.LookupEnv(name); ok {
			c.passVals[name] = v
			os.Unsetenv(name)
		}
	}
}

// Program is one host file (Host) the guest sees at Guest.
type Program struct {
	Host  string `json:"host"`
	Guest string `json:"guest"`
}

// Server is the harness server as the wrapper split it from
// HARNESS_SERVER_CID ("<transport>:<host>:<port>-<id>"). Proto is nft's
// (udp for a udp transport, else tcp). A server on the host's loopback has
// no IP: the guest reaches it at the netns gateway, which pasta maps to the
// host's loopback (spec §2 row 12).
type Server struct {
	Transport    string `json:"transport"`
	Proto        string `json:"proto"`
	IP           string `json:"ip"`
	Port         int    `json:"port"`
	ID           string `json:"id"`
	HostLoopback bool   `json:"host_loopback"`
}

func loadConfig(path string) (RunConfig, error) {
	var c RunConfig
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	for name, p := range map[string]string{"run_dir": c.RunDir, "worktree": c.Worktree, "git_common": c.GitCommon,
		"kernel": c.Kernel, "firecracker": c.Firecracker, "rootfs": c.Rootfs, "proxy_bin": c.ProxyBin, "proxy_log": c.ProxyLog} {
		if !filepath.IsAbs(p) {
			return c, fmt.Errorf("%s: %s must be an absolute path", path, name)
		}
	}
	if len(c.Argv) == 0 || c.Vcpus < 1 || c.MemMiB < 128 || c.ProxyPort < 1 {
		return c, errors.New("config: argv, vcpus, mem_mib (>= 128) and proxy_port are required")
	}
	for _, name := range c.PassEnv {
		if !strings.HasPrefix(name, "HARNESS_") || name == "HARNESS_SERVER_CID" || strings.ContainsAny(name, "= ") {
			return c, fmt.Errorf("config: pass_env: %q is not a HARNESS_* name the guest may get", name)
		}
	}
	for _, p := range c.Programs {
		if !filepath.IsAbs(p.Host) || !filepath.IsAbs(p.Guest) {
			return c, fmt.Errorf("config: program %+v: both paths must be absolute", p)
		}
		if fi, err := os.Stat(p.Host); err != nil || !(fi.Mode().IsRegular() || fi.IsDir()) {
			return c, fmt.Errorf("config: program %s is not a regular file or a directory", p.Host)
		}
	}
	for _, name := range c.ProxyPassEnv {
		if name != "SANDBOX_INJECT_KEY" {
			return c, fmt.Errorf("config: proxy_pass_env: %q (only SANDBOX_INJECT_KEY)", name)
		}
	}
	if c.InjectPort < 0 || c.InjectPort > 65535 || (c.InjectPort != 0 && c.InjectPort == c.ProxyPort) {
		return c, fmt.Errorf("config: inject_port %d", c.InjectPort)
	}
	if c.RelaySocket != "" {
		// Bound read-write into the proxy's jail: anything but a socket (a
		// directory by a wrapper bug) would open it to the proxy (review of
		// 386dd88d, M1).
		fi, err := os.Stat(c.RelaySocket)
		if !filepath.IsAbs(c.RelaySocket) || err != nil || fi.Mode()&os.ModeSocket == 0 {
			return c, fmt.Errorf("config: relay_socket %q is not an absolute path to a socket", c.RelaySocket)
		}
	}
	if err := checkInject(c); err != nil {
		return c, err
	}
	if c.SyncInterval < 0 || c.SyncInterval > 3600 {
		return c, fmt.Errorf("config: sync_interval %d (want 0-3600 seconds)", c.SyncInterval)
	}
	if c.StateDir != "" {
		if fi, err := os.Stat(c.StateDir); !filepath.IsAbs(c.StateDir) || err != nil || !fi.IsDir() {
			return c, fmt.Errorf("config: state_dir %q must be an absolute directory", c.StateDir)
		}
		if !filepath.IsAbs(c.Home) {
			return c, errors.New("config: a state disk needs an absolute home")
		}
	}
	if len(c.Programs) > 0 && !filepath.IsAbs(c.Cache) {
		return c, errors.New("config: cache must be an absolute path when there are programs")
	}
	if s := c.Server; s != nil {
		ip := net.ParseIP(s.IP)
		switch {
		case s.Proto != "tcp" && s.Proto != "udp":
			return c, fmt.Errorf("config: server proto %q (want tcp or udp)", s.Proto)
		case s.Port < 1 || s.Port > 65535:
			return c, fmt.Errorf("config: server port %d", s.Port)
		case s.Transport == "" || strings.ContainsAny(s.Transport, ":- ") || s.ID == "" || strings.ContainsAny(s.ID, " "):
			return c, fmt.Errorf("config: server transport %q / id %q", s.Transport, s.ID)
		case s.HostLoopback && s.IP != "":
			return c, errors.New("config: a host-loopback server has no ip")
		case !s.HostLoopback && (ip == nil || ip.To4() == nil || strings.Contains(s.IP, ":")):
			return c, fmt.Errorf("config: server ip %q is not IPv4", s.IP)
		}
	}
	return c, nil
}

// checkInject refuses a config whose injection settings disagree (review of
// 386dd88d, M2, M4): the key's value anywhere in the file, an injector port
// without an upstream or the reverse, a relay without a unix upstream at
// the jail's socket or the reverse.
func checkInject(c RunConfig) error {
	for _, e := range append(append([]string{}, c.Env...), c.ProxyEnv...) {
		if strings.HasPrefix(e, "SANDBOX_INJECT_KEY=") {
			return errors.New("config: SANDBOX_INJECT_KEY has a value in the file; it is passed by name (proxy_pass_env)")
		}
	}
	upstream := ""
	for _, e := range c.ProxyEnv {
		if v, ok := strings.CutPrefix(e, "SANDBOX_INJECT_UPSTREAM="); ok {
			upstream = v
		}
	}
	switch {
	case (c.InjectPort > 0) != (upstream != ""):
		return fmt.Errorf("config: inject_port %d and SANDBOX_INJECT_UPSTREAM %q disagree", c.InjectPort, upstream)
	case strings.HasPrefix(upstream, "unix:") && upstream != "unix:"+relayInJail:
		return fmt.Errorf("config: a unix injector upstream must be unix:%s", relayInJail)
	case (c.RelaySocket != "") != strings.HasPrefix(upstream, "unix:"):
		return fmt.Errorf("config: relay_socket %q and SANDBOX_INJECT_UPSTREAM %q disagree", c.RelaySocket, upstream)
	}
	return nil
}

// forward is the one destination the guest may reach past the tap.
type forward struct {
	Proto, IP string
	Port      int
}

// serverForward is c's server as the netns forwards it: a host-loopback
// server at the gateway, which pasta maps to the host's loopback; nil when
// there is none, or when the server is at the gateway's own address.
func serverForward(c RunConfig, gateway string) *forward {
	s := c.Server
	if s == nil {
		return nil
	}
	ip := s.IP
	if s.HostLoopback {
		ip = gateway
	} else if ip == gateway {
		// pasta maps the gateway's address to the host's 127.0.0.1: the
		// guest would reach a host-local port, not that server.
		return nil
	}
	return &forward{Proto: s.Proto, IP: ip, Port: s.Port}
}

// The disks as the jailed firecracker sees them.
const (
	jailKernel   = "/kernel"
	jailRootfs   = "/disks/rootfs.ext4"
	jailWorktree = "/disks/worktree.ext4"
	jailGit      = "/disks/git.ext4"
	jailVsockDir = "/run/vsock"
	jailProgs    = "/disks/progs.ext4"
	jailState    = "/disks/state.ext4"
	// progsMount is where the guest mounts the program disk (plan ruling S1).
	progsMount = "/run/sandbox-progs"
)

// diskLetters names the guest devices of the optional disks: they follow
// the three fixed drives in drive order, progs before state (plan ruling
// T3); "" for one that is absent.
func diskLetters(progs, state bool) (progsDev, stateDev string) {
	next := 'd'
	if progs {
		progsDev = "/dev/vd" + string(next)
		next++
	}
	if state {
		stateDev = "/dev/vd" + string(next)
	}
	return progsDev, stateDev
}

// firecrackerConfig is the VM's config; the program disk and the state disk
// follow the three fixed drives when present, in that order (diskLetters).
func firecrackerConfig(c RunConfig, progs, state bool) ([]byte, error) {
	type drive struct {
		ID   string `json:"drive_id"`
		Path string `json:"path_on_host"`
		Root bool   `json:"is_root_device"`
		RO   bool   `json:"is_read_only"`
	}
	drives := []drive{
		{"rootfs", jailRootfs, true, true},
		{"worktree", jailWorktree, false, false},
		{"git", jailGit, false, true},
	}
	if progs {
		drives = append(drives, drive{"progs", jailProgs, false, true})
	}
	if state {
		drives = append(drives, drive{"state", jailState, false, false})
	}
	v := map[string]any{
		"boot-source": map[string]string{
			"kernel_image_path": jailKernel,
			"boot_args":         "console=ttyS0 reboot=k panic=1 pci=off quiet init=/sbin/sandbox-vm-init",
		},
		"drives":             drives,
		"machine-config":     map[string]int{"vcpu_count": c.Vcpus, "mem_size_mib": c.MemMiB},
		"network-interfaces": []map[string]string{{"iface_id": "eth0", "guest_mac": "06:00:AC:10:00:02", "host_dev_name": tapName}},
		"vsock":              map[string]any{"guest_cid": 3, "uds_path": jailVsockDir + "/v.sock"},
	}
	return json.MarshalIndent(v, "", "  ")
}

// manifestFor is the guest's manifest: the agent's argv and env (with the
// proxy as entrypoint.sh points the agent at it, and the bridged HARNESS_*
// with the server's CID as the guest reaches it through fwd), and the disks
// at their host paths, so git's worktree links and cwd-keyed state resolve
// as on the host.
func manifestFor(c RunConfig, tty bool, rows, cols uint16, fwd *forward) sandboxvm.Manifest {
	proxy := "http://" + tapHost + ":" + strconv.Itoa(c.ProxyPort)
	// The injector is reached directly, not through the CONNECT proxy (as
	// entrypoint.sh does with 127.0.0.1 in a container).
	noProxy := ""
	if c.InjectPort > 0 {
		noProxy = tapHost
	}
	env := append(append([]string{}, c.Env...),
		"HTTPS_PROXY="+proxy, "HTTP_PROXY="+proxy, "https_proxy="+proxy, "http_proxy="+proxy, "NO_PROXY="+noProxy, "no_proxy="+noProxy)
	for _, name := range c.PassEnv {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	if fwd != nil {
		env = append(env, fmt.Sprintf("HARNESS_SERVER_CID=%s:%s:%d-%s", c.Server.Transport, fwd.IP, fwd.Port, c.Server.ID))
	}
	progsDev, stateDev := diskLetters(len(c.Programs) > 0, c.StateDir != "")
	var mounts []sandboxvm.Mount
	if stateDev != "" {
		// First: the worktree and the git dir sit inside the home.
		mounts = append(mounts, sandboxvm.Mount{Device: stateDev, Path: c.Home})
	}
	mounts = append(mounts,
		sandboxvm.Mount{Device: "/dev/vdb", Path: c.Worktree},
		sandboxvm.Mount{Device: "/dev/vdc", Path: c.GitCommon, ReadOnly: true})
	var binds []sandboxvm.Bind
	if progsDev != "" {
		mounts = append(mounts, sandboxvm.Mount{Device: progsDev, Path: progsMount, ReadOnly: true})
		for i, p := range c.Programs {
			binds = append(binds, sandboxvm.Bind{Src: fmt.Sprintf("%s/%d/%s", progsMount, i, filepath.Base(p.Host)), Dst: p.Guest})
		}
	}
	return sandboxvm.Manifest{
		UID: c.UID, GID: c.GID, Home: c.Home, Cwd: c.Worktree, Env: env, Argv: c.Argv,
		TTY: tty, Rows: rows, Cols: cols, Mounts: mounts, Binds: binds,
		Addr: guestAddr, Gateway: tapHost, Worktree: c.Worktree, Writable: c.Writable, SyncLimit: c.ByteLimit,
		SyncInterval: c.SyncInterval,
	}
}

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }
