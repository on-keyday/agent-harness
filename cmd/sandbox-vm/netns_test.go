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
	r := nftRules(18080)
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

func TestNftRulesParse(t *testing.T) {
	if _, err := exec.LookPath("nft"); err != nil {
		t.Skip("no nft")
	}
	cmd := exec.Command("unshare", "--user", "--map-root-user", "--net", "nft", "-c", "-f", "-")
	cmd.Stdin = strings.NewReader(nftRules(18080))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("nft -c: %v\n%s", err, out)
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
	if err := n.setup(18080); err != nil {
		t.Fatal(err)
	}
	p, err := startProxy(n, runDir, selfForTest(t), proxy, filepath.Join(runDir, "proxy.log"), nil, 18080)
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
