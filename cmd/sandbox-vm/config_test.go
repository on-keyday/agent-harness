//go:build linux

package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/on-keyday/agent-harness/sandboxvm"
)

func testConfig() RunConfig {
	return RunConfig{RunDir: "/r", Worktree: "/home/u/repo/.harness-worktrees/t", GitCommon: "/home/u/repo/.git",
		Kernel: "/k/vmlinux", Firecracker: "/fc/firecracker", Rootfs: "/c/rootfs-x.ext4", ProxyBin: "/b/proxy",
		ProxyLog: "/l/proxy.log", RescueDir: "/s/rescue/t", TaskID: "t", ProxyEnv: []string{"SANDBOX_PROXY_ALLOW=a.example"},
		Env: []string{"TERM=xterm"}, Argv: []string{"/bin/bash"}, UID: 1000, GID: 1000, Vcpus: 2, MemMiB: 3072,
		ProxyPort: 18080, Home: "/home/node", ByteLimit: 2 << 30}
}

func TestFirecrackerConfigShape(t *testing.T) {
	b, err := firecrackerConfig(testConfig(), false, false)
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Boot struct {
			Kernel string `json:"kernel_image_path"`
			Args   string `json:"boot_args"`
		} `json:"boot-source"`
		Drives []struct {
			ID   string `json:"drive_id"`
			Path string `json:"path_on_host"`
			Root bool   `json:"is_root_device"`
			RO   bool   `json:"is_read_only"`
		} `json:"drives"`
		Machine struct {
			Vcpus int `json:"vcpu_count"`
			Mem   int `json:"mem_size_mib"`
		} `json:"machine-config"`
		Net []struct {
			Dev string `json:"host_dev_name"`
		} `json:"network-interfaces"`
		Vsock struct {
			CID  int    `json:"guest_cid"`
			Path string `json:"uds_path"`
		} `json:"vsock"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	if v.Boot.Kernel != "/kernel" || v.Boot.Args != "console=ttyS0 reboot=k panic=1 pci=off quiet init=/sbin/sandbox-vm-init" {
		t.Fatalf("boot %+v", v.Boot)
	}
	want := []struct {
		path     string
		root, ro bool
	}{{"/disks/rootfs.ext4", true, true}, {"/disks/worktree.ext4", false, false}, {"/disks/git.ext4", false, true}}
	if len(v.Drives) != 3 {
		t.Fatalf("drives %+v", v.Drives)
	}
	for i, w := range want {
		d := v.Drives[i]
		if d.Path != w.path || d.Root != w.root || d.RO != w.ro {
			t.Fatalf("drive %d = %+v, want %+v", i, d, w)
		}
	}
	if v.Machine.Vcpus != 2 || v.Machine.Mem != 3072 || len(v.Net) != 1 || v.Net[0].Dev != "tap0" ||
		v.Vsock.CID != 3 || v.Vsock.Path != "/run/vsock/v.sock" {
		t.Fatalf("machine %+v net %+v vsock %+v", v.Machine, v.Net, v.Vsock)
	}
}

func TestManifestFromConfig(t *testing.T) {
	c := testConfig()
	c.Writable = []string{"src"}
	m := manifestFor(c, true, 30, 100, nil)
	env := strings.Join(m.Env, "\n")
	for _, want := range []string{"TERM=xterm", "HTTPS_PROXY=http://169.254.200.1:18080", "https_proxy=http://169.254.200.1:18080",
		"HTTP_PROXY=http://169.254.200.1:18080", "http_proxy=http://169.254.200.1:18080", "NO_PROXY=", "no_proxy="} {
		if !strings.Contains("\n"+env+"\n", "\n"+want+"\n") {
			t.Fatalf("env lacks %q:\n%s", want, env)
		}
	}
	if len(m.Mounts) != 2 || m.Mounts[0].Device != "/dev/vdb" || m.Mounts[0].Path != c.Worktree || m.Mounts[0].ReadOnly ||
		m.Mounts[1].Device != "/dev/vdc" || m.Mounts[1].Path != c.GitCommon || !m.Mounts[1].ReadOnly {
		t.Fatalf("mounts %+v", m.Mounts)
	}
	if m.Cwd != c.Worktree || m.Addr != "169.254.200.2/30" || m.Gateway != "169.254.200.1" || !m.TTY || m.Rows != 30 || m.Cols != 100 ||
		m.UID != 1000 || m.Home != "/home/node" || m.Writable[0] != "src" {
		t.Fatalf("manifest %+v", m)
	}
}

func TestManifestPassesEnvByName(t *testing.T) {
	t.Setenv("HARNESS_TASK_ID", "abc")
	os.Unsetenv("HARNESS_UNSET_X")
	c := testConfig()
	c.PassEnv = []string{"HARNESS_TASK_ID", "HARNESS_UNSET_X"}
	c.Server = &Server{Transport: "udp", Proto: "udp", HostLoopback: true, Port: 7000, ID: "*"}
	m := manifestFor(c, false, 0, 0, serverForward(c, "10.0.2.2"))
	env := "\n" + strings.Join(m.Env, "\n") + "\n"
	for _, want := range []string{"\nHARNESS_TASK_ID=abc\n", "\nHARNESS_SERVER_CID=udp:10.0.2.2:7000-*\n"} {
		if !strings.Contains(env, want) {
			t.Fatalf("env lacks %q:%s", want, env)
		}
	}
	if strings.Contains(env, "HARNESS_UNSET_X") {
		t.Fatalf("an unset name was passed:%s", env)
	}
	// Without a server, no CID at all (the guest must not dial a host-side address).
	c.Server = nil
	if m := manifestFor(c, false, 0, 0, nil); strings.Contains(strings.Join(m.Env, "\n"), "HARNESS_SERVER_CID") {
		t.Fatalf("CID without a server: %v", m.Env)
	}
}

func TestLoadConfigRefusesBadBridge(t *testing.T) {
	ok := testConfig()
	ok.PassEnv = []string{"HARNESS_TASK_ID"}
	ok.Server = &Server{Transport: "tcp", Proto: "tcp", IP: "192.0.2.10", Port: 8549, ID: "*"}
	write := func(c RunConfig) string {
		b, _ := json.Marshal(c)
		p := filepath.Join(t.TempDir(), "c.json")
		os.WriteFile(p, b, 0o600)
		return p
	}
	if _, err := loadConfig(write(ok)); err != nil {
		t.Fatalf("good config refused: %v", err)
	}
	for name, mut := range map[string]func(*RunConfig){
		"not HARNESS_":       func(c *RunConfig) { c.PassEnv = []string{"PATH"} },
		"the CID by name":    func(c *RunConfig) { c.PassEnv = []string{"HARNESS_SERVER_CID"} },
		"port 0":             func(c *RunConfig) { c.Server.Port = 0 },
		"port 65536":         func(c *RunConfig) { c.Server.Port = 65536 },
		"proto sctp":         func(c *RunConfig) { c.Server.Proto = "sctp" },
		"host name":          func(c *RunConfig) { c.Server.IP = "example.com" },
		"ipv6":               func(c *RunConfig) { c.Server.IP = "::1" },
		"no transport":       func(c *RunConfig) { c.Server.Transport = "" },
		"no id":              func(c *RunConfig) { c.Server.ID = "" },
		"transport with ':'": func(c *RunConfig) { c.Server.Transport = "a:b" },
	} {
		c := ok
		s := *ok.Server
		c.Server = &s
		mut(&c)
		if _, err := loadConfig(write(c)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestFirecrackerConfigProgsDrive(t *testing.T) {
	b, err := firecrackerConfig(testConfig(), true, false)
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Drives []struct {
			ID   string `json:"drive_id"`
			Path string `json:"path_on_host"`
			Root bool   `json:"is_root_device"`
			RO   bool   `json:"is_read_only"`
		} `json:"drives"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Drives) != 4 {
		t.Fatalf("drives %+v", v.Drives)
	}
	if d := v.Drives[3]; d.ID != "progs" || d.Path != "/disks/progs.ext4" || d.Root || !d.RO {
		t.Fatalf("progs drive %+v", d)
	}
}

func TestManifestProgsBinds(t *testing.T) {
	c := testConfig()
	c.Programs = []Program{{"/x/bin/harness-cli", "/usr/local/bin/harness-cli"}}
	m := manifestFor(c, false, 0, 0, nil)
	if len(m.Mounts) != 3 {
		t.Fatalf("mounts %+v", m.Mounts)
	}
	if last := m.Mounts[2]; last.Device != "/dev/vdd" || last.Path != "/run/sandbox-progs" || !last.ReadOnly {
		t.Fatalf("progs mount %+v", last)
	}
	if len(m.Binds) != 1 || m.Binds[0] != (sandboxvm.Bind{Src: "/run/sandbox-progs/0/harness-cli", Dst: "/usr/local/bin/harness-cli"}) {
		t.Fatalf("binds %+v", m.Binds)
	}
	c.Programs = nil
	if m := manifestFor(c, false, 0, 0, nil); len(m.Mounts) != 2 || m.Binds != nil {
		t.Fatalf("no programs: mounts %+v binds %+v", m.Mounts, m.Binds)
	}
}

func TestDiskLetters(t *testing.T) {
	for _, c := range []struct {
		progs, state bool
		p, s         string
	}{{false, false, "", ""}, {true, false, "/dev/vdd", ""}, {false, true, "", "/dev/vdd"}, {true, true, "/dev/vdd", "/dev/vde"}} {
		if p, s := diskLetters(c.progs, c.state); p != c.p || s != c.s {
			t.Errorf("diskLetters(%v, %v) = %q, %q; want %q, %q", c.progs, c.state, p, s, c.p, c.s)
		}
	}
}

func TestFirecrackerConfigStateDrive(t *testing.T) {
	b, err := firecrackerConfig(testConfig(), false, true)
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Drives []struct {
			ID   string `json:"drive_id"`
			Path string `json:"path_on_host"`
			RO   bool   `json:"is_read_only"`
		} `json:"drives"`
	}
	json.Unmarshal(b, &v)
	if len(v.Drives) != 4 || v.Drives[3].ID != "state" || v.Drives[3].Path != "/disks/state.ext4" || v.Drives[3].RO {
		t.Fatalf("drives %+v", v.Drives)
	}
}

func TestManifestStateFirst(t *testing.T) {
	c := testConfig()
	c.Home = "/home/u"
	c.StateDir = "/r/home"
	m := manifestFor(c, false, 0, 0, nil)
	if len(m.Mounts) != 3 || m.Mounts[0] != (sandboxvm.Mount{Device: "/dev/vdd", Path: "/home/u"}) || m.Mounts[1].Path != c.Worktree {
		t.Fatalf("mounts %+v", m.Mounts)
	}
	c.Programs = []Program{{"/x/bin/harness-cli", "/usr/local/bin/harness-cli"}}
	m = manifestFor(c, false, 0, 0, nil)
	if m.Mounts[0].Device != "/dev/vde" || m.Mounts[3] != (sandboxvm.Mount{Device: "/dev/vdd", Path: "/run/sandbox-progs", ReadOnly: true}) {
		t.Fatalf("mounts with progs %+v", m.Mounts)
	}
}

func TestManifestNoProxyWhenInjecting(t *testing.T) {
	c := testConfig()
	c.InjectPort = 18081
	env := "\n" + strings.Join(manifestFor(c, false, 0, 0, nil).Env, "\n") + "\n"
	for _, want := range []string{"\nNO_PROXY=169.254.200.1\n", "\nno_proxy=169.254.200.1\n"} {
		if !strings.Contains(env, want) {
			t.Fatalf("env lacks %q:%s", want, env)
		}
	}
	if strings.Contains(env, "\nNO_PROXY=\n") {
		t.Fatalf("an empty NO_PROXY is left:%s", env)
	}
}

func TestProxyPassEnvNotInManifest(t *testing.T) {
	t.Setenv("SANDBOX_INJECT_KEY", "K-123")
	c := testConfig()
	c.ProxyPassEnv = []string{"SANDBOX_INJECT_KEY"}
	c.PassEnv = []string{"HARNESS_TASK_ID"}
	if env := strings.Join(manifestFor(c, false, 0, 0, nil).Env, "\n"); strings.Contains(env, "K-123") {
		t.Fatalf("the key reached the guest's env:\n%s", env)
	}
	found := false
	for _, e := range proxyEnv(c, "10.0.2.2") {
		found = found || e == "SANDBOX_INJECT_KEY=K-123"
	}
	if !found {
		t.Fatalf("the proxy lacks the key: %v", proxyEnv(c, "10.0.2.2"))
	}
}

func TestLoadConfigRefusesBadInject(t *testing.T) {
	write := func(c RunConfig) string {
		b, _ := json.Marshal(c)
		p := filepath.Join(t.TempDir(), "c.json")
		os.WriteFile(p, b, 0o600)
		return p
	}
	for name, mut := range map[string]func(*RunConfig){
		"pass HOME":       func(c *RunConfig) { c.ProxyPassEnv = []string{"HOME"} },
		"port 70000":      func(c *RunConfig) { c.InjectPort = 70000 },
		"relative socket": func(c *RunConfig) { c.RelaySocket = "sock" },
		"port = proxy's":  func(c *RunConfig) { c.InjectPort = c.ProxyPort },
	} {
		c := testConfig()
		mut(&c)
		if _, err := loadConfig(write(c)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// injectConfig is a consistent injecting config: a relay socket that exists.
func injectConfig(t *testing.T) RunConfig {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	c := testConfig()
	c.InjectPort, c.RelaySocket = 18081, sock
	c.ProxyEnv = append(c.ProxyEnv, "SANDBOX_INJECT_UPSTREAM=unix:/run/harness-relay/sock", "SANDBOX_INJECT_PORT=18081")
	return c
}

// Review of 386dd88d, M1, M2, M4: a config the wrapper should never write
// is refused rather than half-run.
func TestLoadConfigRefusesInconsistentInject(t *testing.T) {
	write := func(c RunConfig) string {
		b, _ := json.Marshal(c)
		p := filepath.Join(t.TempDir(), "c.json")
		os.WriteFile(p, b, 0o600)
		return p
	}
	if _, err := loadConfig(write(injectConfig(t))); err != nil {
		t.Fatalf("a consistent injecting config refused: %v", err)
	}
	notSock := filepath.Join(t.TempDir(), "file")
	os.WriteFile(notSock, nil, 0o600)
	for name, mut := range map[string]func(*RunConfig){
		"relay is not a socket":   func(c *RunConfig) { c.RelaySocket = notSock },
		"relay is a directory":    func(c *RunConfig) { c.RelaySocket = t.TempDir() },
		"key value in env":        func(c *RunConfig) { c.Env = append(c.Env, "SANDBOX_INJECT_KEY=x") },
		"key value in proxy_env":  func(c *RunConfig) { c.ProxyEnv = append(c.ProxyEnv, "SANDBOX_INJECT_KEY=x") },
		"port without upstream":   func(c *RunConfig) { c.ProxyEnv = []string{"SANDBOX_PROXY_ALLOW=a"} },
		"upstream without port":   func(c *RunConfig) { c.InjectPort = 0 },
		"unix upstream, no relay": func(c *RunConfig) { c.RelaySocket = "" },
		"relay, https upstream":   func(c *RunConfig) { c.ProxyEnv = []string{"SANDBOX_INJECT_UPSTREAM=https://x.example"} },
		"unix upstream elsewhere": func(c *RunConfig) { c.ProxyEnv = []string{"SANDBOX_INJECT_UPSTREAM=unix:/tmp/other"} },
	} {
		c := injectConfig(t)
		mut(&c)
		if _, err := loadConfig(write(c)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// M4: the injector's port is the config's, whatever proxy_env says.
func TestProxyEnvSetsInjectPort(t *testing.T) {
	c := injectConfig(t)
	c.InjectPort = 18085
	last := ""
	for _, e := range proxyEnv(c, "10.0.2.2") {
		if strings.HasPrefix(e, "SANDBOX_INJECT_PORT=") {
			last = e
		}
	}
	if last != "SANDBOX_INJECT_PORT=18085" {
		t.Fatalf("the proxy's inject port is %q", last)
	}
}

// pasta maps the namespace's gateway to the host's 127.0.0.1, so the proxy is
// told never to dial it, whatever proxy_env says: an --allow-net of the LAN
// covers that address.
func TestProxyEnvNamesTheHostLoopback(t *testing.T) {
	c := testConfig()
	c.ProxyEnv = append(c.ProxyEnv, "SANDBOX_PROXY_ALLOW_NET=10.0.0.0/8", "SANDBOX_PROXY_HOST_LOOPBACK=192.0.2.9")
	last, nets := "", false
	for _, e := range proxyEnv(c, "10.0.2.2") {
		if v, ok := strings.CutPrefix(e, "SANDBOX_PROXY_HOST_LOOPBACK="); ok {
			last = v
		}
		nets = nets || e == "SANDBOX_PROXY_ALLOW_NET=10.0.0.0/8"
	}
	if last != "10.0.2.2" || !nets {
		t.Fatalf("host loopback %q, allow-net passed %v", last, nets)
	}
}

// M3: the key leaves this process's environment before any child starts.
func TestTakeProxyPassEnvUnsets(t *testing.T) {
	t.Setenv("SANDBOX_INJECT_KEY", "K-9")
	c := testConfig()
	c.ProxyPassEnv = []string{"SANDBOX_INJECT_KEY"}
	c.takeProxyPassEnv()
	if v, ok := os.LookupEnv("SANDBOX_INJECT_KEY"); ok {
		t.Fatalf("still in the environment: %q", v)
	}
	found := false
	for _, e := range proxyEnv(c, "10.0.2.2") {
		found = found || e == "SANDBOX_INJECT_KEY=K-9"
	}
	if !found {
		t.Fatal("the proxy lost the key")
	}
}

func TestManifestSyncInterval(t *testing.T) {
	c := testConfig()
	c.SyncInterval = 5
	if m := manifestFor(c, false, 0, 0, nil); m.SyncInterval != 5 {
		t.Fatalf("manifest interval %d", m.SyncInterval)
	}
	write := func(c RunConfig) string {
		b, _ := json.Marshal(c)
		p := filepath.Join(t.TempDir(), "c.json")
		os.WriteFile(p, b, 0o600)
		return p
	}
	for _, v := range []int{-1, 3601} {
		c := testConfig()
		c.SyncInterval = v
		if _, err := loadConfig(write(c)); err == nil {
			t.Errorf("sync_interval %d accepted", v)
		}
	}
}
