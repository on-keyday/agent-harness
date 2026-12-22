//go:build linux

package main

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The guest's network (spec §4.2): tap0 in a user+network namespace of the
// run's own, pasta giving that namespace the host's egress, and nft letting
// the guest reach only the proxy's port on the tap's address.
const (
	tapName   = "tap0"
	tapHost   = "169.254.200.1"
	tapPrefix = "169.254.200.1/30"
	tapSubnet = "169.254.200.0/30"
	guestAddr = "169.254.200.2/30"
	guestIP   = "169.254.200.2"
)

// netns is the run's namespaces: a holder process that keeps them alive, and
// pasta attached to them. Both stay in the run's process group, which the
// reaper kills.
type netns struct {
	HolderPID int
	self      string
	holder    *exec.Cmd
	pasta     *exec.Cmd
}

func startNetns(runDir, self string) (*netns, error) {
	pidFile := filepath.Join(runDir, "holder.pid")
	holder := exec.Command("unshare", "--user", "--map-root-user", "--net", "--mount", "--fork", "--kill-child", "--",
		"sh", "-c", `echo $$ >"$1"; exec sleep infinity`, "sh", pidFile)
	// The run's processes form a group of their own, led by the holder: the
	// runner's group kill (a pipes-mode cancel) reaches only sandbox-vm,
	// which then hangs up the guest and syncs while the VM still runs
	// (review 3, I1). The reaper ends this group.
	holder.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	netLog, err := os.OpenFile(filepath.Join(runDir, "netns.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	defer netLog.Close()
	holder.Stderr = netLog
	if err := holder.Start(); err != nil {
		return nil, fmt.Errorf("netns holder: %w", err)
	}
	n := &netns{self: self, holder: holder}
	for i := 0; i < 100; i++ {
		if b, err := os.ReadFile(pidFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 0 {
				n.HolderPID = pid
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if n.HolderPID == 0 {
		n.Close()
		return nil, errors.New("netns holder did not start")
	}
	// No port forwarding either way (pasta's default -t/-u/-T/-U auto would
	// bind every port opened in the namespace on all the host's addresses,
	// measured, and let the namespace reach the host's loopback services).
	n.pasta = exec.Command("pasta", "--config-net", "--foreground", "--quiet",
		"-t", "none", "-u", "none", "-T", "none", "-U", "none", strconv.Itoa(n.HolderPID))
	n.pasta.Stderr = netLog
	n.pasta.SysProcAttr = n.groupAttr()
	if err := n.pasta.Start(); err != nil {
		n.Close()
		return nil, fmt.Errorf("pasta: %w", err)
	}
	// pasta configures the namespace before it serves; a default route is
	// the sign it is done.
	for i := 0; i < 100; i++ {
		if gw, err := n.gateway(); err == nil && gw != "" {
			return n, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	n.Close()
	return nil, errors.New("pasta did not configure the namespace")
}

// groupAttr puts a long-lived child into the run's process group.
func (n *netns) groupAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true, Pgid: n.holder.Process.Pid}
}

// Pgid is the run's process group (the holder leads it).
func (n *netns) Pgid() int { return n.holder.Process.Pid }

// command runs name inside the run's namespaces, as their root.
func (n *netns) command(name string, args ...string) *exec.Cmd {
	a := append([]string{"--target", strconv.Itoa(n.HolderPID), "--user", "--net", "--mount", "--preserve-credentials", "--", name}, args...)
	return exec.Command("nsenter", a...)
}

func (n *netns) gateway() (string, error) {
	out, err := n.command("ip", "route", "show", "default").Output()
	if err != nil {
		return "", err
	}
	f := strings.Fields(string(out))
	for i := 0; i+1 < len(f); i++ {
		if f[i] == "via" {
			return f[i+1], nil
		}
	}
	return "", errors.New("no default route")
}

// setup makes tap0 and the rules, through `sandbox-vm netns-setup`.
func (n *netns) setup(proxyPort, injectPort int, fwd *forward) error {
	args := []string{"netns-setup", "--proxy-port", strconv.Itoa(proxyPort)}
	if injectPort > 0 {
		args = append(args, "--inject-port", strconv.Itoa(injectPort))
	}
	if fwd != nil {
		args = append(args, "--forward", fmt.Sprintf("%s:%s:%d", fwd.Proto, fwd.IP, fwd.Port))
	}
	cmd := n.command(n.self, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("netns-setup: %v: %s", err, out)
	}
	return nil
}

func (n *netns) Close() {
	for _, c := range []*exec.Cmd{n.pasta, n.holder} {
		if c != nil && c.Process != nil {
			c.Process.Kill()
			c.Wait()
		}
	}
}

// nftRules: from tap0 only the proxy's port on the tap address, and, with
// fwd, the harness server's one ip:proto:port forwarded and masqueraded
// (the replies come back as established). With a host-loopback server fwd's
// ip is the netns gateway, which reaches every port on the host's loopback:
// the port in the rule is the whole limit. With injectPort the credential
// injector's port on the tap address is accepted too.
func nftRules(proxyPort, injectPort int, fwd *forward) string {
	var inject, fwdRules, nat string
	if injectPort > 0 {
		inject = fmt.Sprintf("\t\tiifname %q ip daddr %s tcp dport %d accept\n", tapName, tapHost, injectPort)
	}
	if fwd != nil {
		// The guest's own address only: a forged source would leave
		// unmasqueraded (review of 76f0cbf8, M1).
		fwdRules = fmt.Sprintf("\t\tct state established,related accept\n\t\tiifname %q ip saddr %s ip daddr %s %s dport %d accept\n",
			tapName, guestIP, fwd.IP, fwd.Proto, fwd.Port)
		nat = fmt.Sprintf("\tchain nat {\n\t\ttype nat hook postrouting priority 100;\n\t\tip saddr %s oifname != %q masquerade\n\t}\n",
			tapSubnet, tapName)
	}
	return fmt.Sprintf(`table inet sandboxvm {
	chain input {
		type filter hook input priority 0; policy accept;
		iifname "%[1]s" ip daddr %[2]s tcp dport %[3]d accept
%[6]s		iifname "%[1]s" drop
	}
	chain forward {
		type filter hook forward priority 0; policy drop;
%[4]s	}
%[5]s}
`, tapName, tapHost, proxyPort, fwdRules, nat, inject)
}

// parseForward reads netns-setup's --forward PROTO:IP:PORT.
func parseForward(v string) (*forward, error) {
	p := strings.Split(v, ":")
	if len(p) != 3 || (p[0] != "tcp" && p[0] != "udp") {
		return nil, fmt.Errorf("--forward %q: want tcp|udp:IPv4:PORT", v)
	}
	ip := net.ParseIP(p[1])
	port, err := strconv.Atoi(p[2])
	if ip == nil || ip.To4() == nil || err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("--forward %q: want tcp|udp:IPv4:PORT", v)
	}
	return &forward{Proto: p[0], IP: ip.String(), Port: port}, nil
}

// netnsSetupMain runs inside the namespaces (via nsenter).
func netnsSetupMain(args []string) error {
	fs := flag.NewFlagSet("netns-setup", flag.ContinueOnError)
	port := fs.Int("proxy-port", 0, "the proxy's port")
	fwdArg := fs.String("forward", "", "PROTO:IP:PORT the guest may reach past the tap")
	injectPort := fs.Int("inject-port", 0, "the credential injector's port, when injecting")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *port <= 0 || *port > 65535 {
		return errors.New("--proxy-port is required")
	}
	if *injectPort < 0 || *injectPort > 65535 {
		return errors.New("--inject-port out of range")
	}
	var fwd *forward
	if *fwdArg != "" {
		var err error
		if fwd, err = parseForward(*fwdArg); err != nil {
			return err
		}
		if err := os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1\n"), 0o644); err != nil {
			return fmt.Errorf("ip_forward: %w", err)
		}
	}
	for _, c := range [][]string{
		// Owned by the namespace's uid 0, so firecracker, jailed with no
		// capabilities, can still attach to it.
		{"ip", "tuntap", "add", "dev", tapName, "mode", "tap", "user", "0", "group", "0"},
		{"ip", "addr", "add", tapPrefix, "dev", tapName},
		{"ip", "link", "set", tapName, "up"},
	} {
		if out, err := exec.Command(c[0], c[1:]...).CombinedOutput(); err != nil {
			return fmt.Errorf("%s: %v: %s", strings.Join(c, " "), err, out)
		}
	}
	nft := exec.Command("nft", "-f", "-")
	nft.Stdin = strings.NewReader(nftRules(*port, *injectPort, fwd))
	if out, err := nft.CombinedOutput(); err != nil {
		return fmt.Errorf("nft: %v: %s", err, out)
	}
	return nil
}

// relayInJail is where the jailed proxy reaches claude's host relay; the
// wrapper's SANDBOX_INJECT_UPSTREAM names it.
const relayInJail = "/run/harness-relay/sock"

// proxyEnv is the proxy's environment: the wrapper's settings, the
// by-name variables (the injector's key) read from this process's
// environment, never from the config file, where to listen, and gw, the
// namespace's gateway, which pasta maps to the host's 127.0.0.1: the proxy
// never connects an agent there (cmd/sandbox-connect-proxy/dialguard.go).
func proxyEnv(c RunConfig, gw string) []string {
	env := append([]string{}, c.ProxyEnv...)
	for _, name := range c.ProxyPassEnv {
		v, ok := c.passVals[name]
		if c.passVals == nil {
			v, ok = os.LookupEnv(name)
		}
		if ok {
			env = append(env, name+"="+v)
		}
	}
	env = append(env, "PATH="+os.Getenv("PATH"), "SANDBOX_PROXY_BIND="+tapHost,
		"SANDBOX_PROXY_HOST_LOOPBACK="+gw,
		"SANDBOX_PROXY_PORT="+strconv.Itoa(c.ProxyPort), "SANDBOX_VM_TEST_MAIN="+os.Getenv("SANDBOX_VM_TEST_MAIN"))
	if c.InjectPort > 0 {
		// Last, so it wins: the port nft opens and the probe waits on.
		env = append(env, "SANDBOX_INJECT_PORT="+strconv.Itoa(c.InjectPort))
	}
	return env
}

// jailCA is where the jailed proxy finds the CA roots (Go's default for
// Debian-style hosts, so no SSL_CERT_FILE is needed).
const jailCA = "/etc/ssl/certs/ca-certificates.crt"

// httpsUpstream says whether the injector dials its upstream itself (pi's
// provider), which needs CA roots; claude's goes to the host relay.
func httpsUpstream(c RunConfig) bool {
	for _, e := range c.ProxyEnv {
		if strings.HasPrefix(e, "SANDBOX_INJECT_UPSTREAM=https://") {
			return true
		}
	}
	return false
}

// proxyJailArgs is what the proxy's jail holds besides its root: the proxy,
// a resolv.conf naming gw, the host relay's socket when claude injects, and
// the host's CA bundle (ca, "" for none) when the injector dials an https
// upstream.
func proxyJailArgs(c RunConfig, gw, ca string) []string {
	args := []string{"--bind", c.ProxyBin + ":/proxy:ro", "--resolv", gw}
	if c.RelaySocket != "" {
		args = append(args, "--bind", c.RelaySocket+":"+relayInJail)
	}
	if ca != "" && httpsUpstream(c) {
		args = append(args, "--bind", ca+":"+jailCA+":ro")
	}
	return args
}

// hostCABundle is the host's CA bundle, resolved (a bind needs the file,
// not a link into a directory the jail does not have): the first of the
// files Go's crypto/x509 reads on Linux that exists.
func hostCABundle() (string, error) {
	for _, p := range []string{os.Getenv("SSL_CERT_FILE"), "/etc/ssl/certs/ca-certificates.crt", "/etc/pki/tls/certs/ca-bundle.crt",
		"/etc/ssl/ca-bundle.pem", "/etc/pki/tls/cacert.pem", "/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem", "/etc/ssl/cert.pem"} {
		if p == "" {
			continue
		}
		if r, err := filepath.EvalSymlinks(p); err == nil {
			if fi, err := os.Stat(r); err == nil && fi.Mode().IsRegular() {
				return r, nil
			}
		}
	}
	return "", errors.New("no CA bundle on the host for the injector's https upstream")
}

// startProxy runs the CONNECT proxy in the namespaces, jailed: it sees only
// itself, a resolv.conf naming the namespace's gateway (pasta's DNS) and,
// for claude's injection, the host relay's socket; it listens on the tap
// address, the injector beside it when injecting. Its stderr is the run's
// proxy log, opened here outside the jail.
func startProxy(n *netns, self string, c RunConfig) (*exec.Cmd, error) {
	gw, err := n.gateway()
	if err != nil {
		return nil, err
	}
	root := filepath.Join(c.RunDir, "proxy-root")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	logf, err := os.OpenFile(c.ProxyLog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	defer logf.Close()
	ca := ""
	if httpsUpstream(c) {
		if ca, err = hostCABundle(); err != nil {
			return nil, err
		}
	}
	args := append([]string{"--mount", "--pid", "--fork", "--kill-child", "--propagation", "private", self, "jail", "--root", root},
		proxyJailArgs(c, gw, ca)...)
	cmd := n.command("unshare", append(args, "--", "/proxy")...)
	cmd.Env = proxyEnv(c, gw)
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = n.groupAttr()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	ports := []int{c.ProxyPort}
	if c.InjectPort > 0 {
		ports = append(ports, c.InjectPort)
	}
	for _, port := range ports {
		probe := fmt.Sprintf("exec 3<>/dev/tcp/%s/%d", tapHost, port)
		up := false
		for i := 0; i < 50 && !up; i++ {
			if up = n.command("bash", "-c", probe).Run() == nil; !up {
				time.Sleep(100 * time.Millisecond)
			}
		}
		if !up {
			cmd.Process.Kill()
			cmd.Wait()
			return nil, fmt.Errorf("the proxy did not listen on %s:%d: %s", tapHost, port, lastLine(c.ProxyLog))
		}
	}
	return cmd, nil
}

func lastLine(path string) string {
	b, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	return lines[len(lines)-1]
}
