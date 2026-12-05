//go:build linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNftRulesOnlyProxyPortFromTap(t *testing.T) {
	r := nftRules(18080, 0, nil)
	accept := strings.Index(r, `iifname "tap0" ip daddr 169.254.200.1 tcp dport 18080 accept`)
	drop := strings.Index(r, `iifname "tap0" drop`)
	if accept < 0 || drop < 0 || drop < accept {
		t.Fatalf("input chain wrong:\n%s", r)
	}
	fwd := r[strings.Index(r, "chain forward"):]
	if !strings.Contains(fwd, "policy drop") || strings.Contains(fwd, "accept") {
		t.Fatalf("forward chain must drop everything in stage 1:\n%s", r)
	}
}

// userNamespaces skips a test that needs an unprivileged user namespace
// mapping its root, where the host forbids one (GitHub's Ubuntu runners:
// "unshare: write failed /proc/self/uid_map: Operation not permitted").
func userNamespaces(t *testing.T) {
	t.Helper()
	if out, err := exec.Command("unshare", "--user", "--map-root-user", "true").CombinedOutput(); err != nil {
		t.Skipf("no unprivileged user namespace here: %v %s", err, out)
	}
}

func TestNftRulesParse(t *testing.T) {
	if _, err := exec.LookPath("nft"); err != nil {
		t.Skip("no nft")
	}
	userNamespaces(t)
	cmd := exec.Command("unshare", "--user", "--map-root-user", "--net", "nft", "-c", "-f", "-")
	cmd.Stdin = strings.NewReader(nftRules(18080, 0, nil))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("nft -c: %v\n%s", err, out)
	}
}

// The stage-1 ruleset, verbatim: with no server to forward, a run's rules
// are exactly what stage 1 loaded.
const stage1Rules = `table inet sandboxvm {
	chain input {
		type filter hook input priority 0; policy accept;
		iifname "tap0" ip daddr 169.254.200.1 tcp dport 18080 accept
		iifname "tap0" drop
	}
	chain forward {
		type filter hook forward priority 0; policy drop;
	}
}
`

func TestNftRulesStage1Unchanged(t *testing.T) {
	if got := nftRules(18080, 0, nil); got != stage1Rules {
		t.Fatalf("got:\n%s\nwant:\n%s", got, stage1Rules)
	}
}

func TestNftRulesForwardOnlyServer(t *testing.T) {
	r := nftRules(18080, 0, &forward{"udp", "10.0.2.2", 7000})
	fwd := r[strings.Index(r, "chain forward"):]
	fwd = fwd[:strings.Index(fwd, "}")]
	for _, want := range []string{"policy drop", "ct state established,related accept",
		`iifname "tap0" ip saddr 169.254.200.2 ip daddr 10.0.2.2 udp dport 7000 accept`} {
		if !strings.Contains(fwd, want) {
			t.Fatalf("forward chain lacks %q:\n%s", want, r)
		}
	}
	if n := strings.Count(fwd, "accept"); n != 2 {
		t.Fatalf("forward chain has %d accepts, want 2:\n%s", n, r)
	}
	if !strings.Contains(r, `ip saddr 169.254.200.0/30 oifname != "tap0" masquerade`) ||
		!strings.Contains(r, "type nat hook postrouting priority 100;") {
		t.Fatalf("no masquerade:\n%s", r)
	}
	if !strings.Contains(r, `iifname "tap0" ip daddr 169.254.200.1 tcp dport 18080 accept`) {
		t.Fatalf("input chain changed:\n%s", r)
	}
}

func TestNftRulesForwardParse(t *testing.T) {
	if _, err := exec.LookPath("nft"); err != nil {
		t.Skip("no nft")
	}
	userNamespaces(t)
	for _, f := range []*forward{{"tcp", "192.0.2.10", 8549}, {"udp", "10.0.2.2", 7000}} {
		cmd := exec.Command("unshare", "--user", "--map-root-user", "--net", "nft", "-c", "-f", "-")
		cmd.Stdin = strings.NewReader(nftRules(18080, 0, f))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("nft -c %+v: %v\n%s", f, err, out)
		}
	}
}

func TestServerForwardLoopbackUsesGateway(t *testing.T) {
	c := testConfig()
	if f := serverForward(c, "10.0.2.2"); f != nil {
		t.Fatalf("no server: %+v", f)
	}
	c.Server = &Server{Transport: "udp", Proto: "udp", HostLoopback: true, Port: 7000, ID: "*"}
	if f := serverForward(c, "10.0.2.2"); f == nil || *f != (forward{"udp", "10.0.2.2", 7000}) {
		t.Fatalf("loopback: %+v", f)
	}
	c.Server = &Server{Transport: "ws", Proto: "tcp", IP: "192.0.2.10", Port: 8549, ID: "*"}
	if f := serverForward(c, "10.0.2.2"); f == nil || *f != (forward{"tcp", "192.0.2.10", 8549}) {
		t.Fatalf("lan: %+v", f)
	}
	// A server at the netns gateway's address is not reachable as itself:
	// pasta maps that address to the host's 127.0.0.1 (final review, 1).
	c.Server = &Server{Transport: "ws", Proto: "tcp", IP: "10.0.2.2", Port: 8549, ID: "*"}
	if f := serverForward(c, "10.0.2.2"); f != nil {
		t.Fatalf("server at the gateway address forwarded: %+v", f)
	}
}

// TestLiveNetnsProxy builds the run's netns with pasta and the jailed proxy
// for real and tunnels through it. SANDBOX_VM_LIVE=1 and SANDBOX_VM_PROXY
// (a static sandbox-connect-proxy) turn it on; it needs network access.
func TestLiveNetnsProxy(t *testing.T) {
	proxy := os.Getenv("SANDBOX_VM_PROXY")
	if os.Getenv("SANDBOX_VM_LIVE") != "1" || proxy == "" {
		t.Skip("live check: SANDBOX_VM_LIVE=1 SANDBOX_VM_PROXY=<static proxy>")
	}
	runDir := t.TempDir()
	n, err := startNetns(runDir, selfForTest(t))
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	if err := n.setup(18080, 0, nil); err != nil {
		t.Fatal(err)
	}
	c := testConfig()
	c.RunDir, c.ProxyBin, c.ProxyLog, c.ProxyEnv = runDir, proxy, filepath.Join(runDir, "proxy.log"), nil
	p, err := startProxy(n, selfForTest(t), c)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Process.Kill()
	out, err := n.command("curl", "-s", "-o", "/dev/null", "-w", "%{http_code}", "-m", "15", "-x", "http://169.254.200.1:18080", "https://github.com/").Output()
	if err != nil || string(out) != "200" {
		log, _ := os.ReadFile(filepath.Join(runDir, "proxy.log"))
		t.Fatalf("via proxy: %q %v\n%s", out, err, log)
	}
}

// selfForTest is the test binary, which runs main under SANDBOX_VM_TEST_MAIN.
func selfForTest(t *testing.T) string {
	t.Setenv("SANDBOX_VM_TEST_MAIN", "1")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return self
}

func TestNftRulesInjectPort(t *testing.T) {
	r := nftRules(18080, 18081, nil)
	accept := strings.Index(r, `iifname "tap0" ip daddr 169.254.200.1 tcp dport 18081 accept`)
	drop := strings.Index(r, `iifname "tap0" drop`)
	if accept < 0 || drop < accept {
		t.Fatalf("no inject accept before the drop:\n%s", r)
	}
	if nftRules(18080, 0, nil) != stage1Rules {
		t.Fatal("no injector: the ruleset changed")
	}
}

// The injector dials an https upstream itself (pi), and the jail has no CA
// roots of its own: the host's bundle is bound in, read-only, only then
// (live check, 2026-12-06: x509 unknown authority without it).
func TestProxyJailArgsCABundle(t *testing.T) {
	ca := filepath.Join(t.TempDir(), "ca.pem")
	os.WriteFile(ca, []byte("pem"), 0o644)
	has := func(args []string) bool {
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "--bind" && args[i+1] == ca+":/etc/ssl/certs/ca-certificates.crt:ro" {
				return true
			}
		}
		return false
	}
	c := testConfig()
	if has(proxyJailArgs(c, "10.0.2.2", ca)) {
		t.Fatal("CA roots bound with no injector")
	}
	c.InjectPort = 18081
	c.ProxyEnv = []string{"SANDBOX_INJECT_UPSTREAM=https://openrouter.ai"}
	if !has(proxyJailArgs(c, "10.0.2.2", ca)) {
		t.Fatalf("no CA roots for an https upstream: %v", proxyJailArgs(c, "10.0.2.2", ca))
	}
}

func TestHostCABundle(t *testing.T) {
	p, err := hostCABundle()
	if err != nil {
		t.Skip("no CA bundle on this host:", err)
	}
	if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() || !filepath.IsAbs(p) {
		t.Fatalf("%s: %v %v", p, fi, err)
	}
}
