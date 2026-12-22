package main

// The address check on what an allowlisted name resolves to.
//
// The allowlist is a list of names, and who answers for a name decides where it
// points: a "*." entry covers names nobody listed, and any name can be moved to
// 10.0.0.5 or 169.254.169.254 after it was allowed. The agent's own uid is
// blocked from those networks at L3, but this proxy's uid is not, so until
// 2026-12-22 such a name was a way past that block. The check runs on the
// address actually being connected to (net.Dialer.Control), not on a lookup of
// its own, so there is no second answer for a rebinding name to change.
//
// It covers what the agent chooses: the CONNECT dial, and under --firewall the
// addresses init-firewall.sh allowlists (runFilterIPs). It does not cover the
// injector's upstream, which the host's configuration names and the agent
// cannot, nor the host HTTP services, which are unix sockets here.

import (
	"bufio"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"syscall"
)

// neverNets are refused whatever --allow-net or the allowlist says. 0.0.0.0/8
// is here because Linux connects 0.0.0.0 to loopback. 169.254.0.0/16 holds the
// cloud metadata service and the addresses the sandboxes themselves map to the
// host (agent-in-podman.sh's loopback_map_addr, podman's host.containers.internal,
// firecracker's tap). HTTP services on the host's loopback have their own,
// per-slot way in: HARNESS_SANDBOX_HOST_HTTP.
var neverNets = prefixes("0.0.0.0/8", "127.0.0.0/8", "169.254.0.0/16")

// nonPublicNets are the other IPv4 blocks that are not globally reachable (IANA
// special-purpose registry), plus multicast and the reserved class E. Refused
// unless allowed.
var nonPublicNets = prefixes(
	"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", // private; local-identifier-ok: the RFC 1918 ranges
	"100.64.0.0/10",                                     // carrier-grade NAT, tailnets
	"192.0.0.0/24",                                      // protocol assignments
	"192.0.2.0/24", "198.51.100.0/24", "203.0.113.0/24", // documentation
	"198.18.0.0/15",              // benchmarking
	"224.0.0.0/4", "240.0.0.0/4", // multicast; reserved and broadcast
)

func prefixes(ss ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(ss))
	for i, s := range ss {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

func inAny(nets []netip.Prefix, ip netip.Addr) bool {
	for _, n := range nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// dialGuard decides which addresses may be connected to. Its zero value allows
// public IPv4 addresses only.
type dialGuard struct {
	allowNets []netip.Prefix
	// hostLoopback is one more address that is never allowed: under firecracker
	// pasta maps the network namespace's gateway to the host's 127.0.0.1
	// (cmd/sandbox-vm sets SANDBOX_PROXY_HOST_LOOPBACK), and that address is
	// usually a LAN one, which an --allow-net of the LAN would cover.
	hostLoopback netip.Addr
	// testUpstream exempts one loopback listener, for the tests that need an
	// upstream to tunnel to. guardFromEnv never sets it.
	testUpstream netip.AddrPort
}

// refuse returns why addr may not be connected to for a request that matched
// entry, or "" when it may.
func (g dialGuard) refuse(entry allowEntry, addr netip.AddrPort) string {
	ip := addr.Addr().Unmap()
	if g.testUpstream.IsValid() && netip.AddrPortFrom(ip, addr.Port()) == g.testUpstream {
		return ""
	}
	switch {
	case !ip.Is4():
		// The dial is tcp4. Should it become dual-stack, IPv6 stays closed until
		// its own non-public blocks are listed here.
		return "not an IPv4 address; never allowed"
	case inAny(neverNets, ip):
		return "loopback or link-local; never allowed"
	case ip == g.hostLoopback:
		return "the host's loopback as this sandbox reaches it; never allowed"
	case !inAny(nonPublicNets, ip) || inAny(g.allowNets, ip):
		return ""
	}
	// The task named this very address: there is no name for anyone to move.
	if lit, err := netip.ParseAddr(entry.host); err == nil && !entry.wildcard && lit == ip {
		return ""
	}
	return fmt.Sprintf("not a public address; --allow-net=%s/32 allows it", ip)
}

var errAddrRefused = errors.New("address refused")

// dialCheck is the guard over one request's dial, which tries a name's
// addresses in turn.
type dialCheck struct {
	guard   dialGuard
	entry   allowEntry
	denied  func(ip, why string) // told each refused address
	refused bool                 // at least one address was refused
	passed  bool                 // at least one was let through to the kernel
}

// onlyRefused: the dial failed because of the guard alone, not because an
// address it let through did not answer.
func (c *dialCheck) onlyRefused() bool { return c.refused && !c.passed }

// control is the net.Dialer.Control; an error makes the dialer go on to the
// name's next address.
func (c *dialCheck) control(_, address string, _ syscall.RawConn) error {
	why := "not an address"
	ap, err := netip.ParseAddrPort(address)
	if err == nil {
		address = ap.Addr().Unmap().String()
		why = c.guard.refuse(c.entry, ap)
	}
	if why != "" {
		c.refused = true
		c.denied(address, why)
		return errAddrRefused
	}
	c.passed = true
	return nil
}

// parseAllowNet parses CIDR[,CIDR...], IPv4 only. A blank spec is no networks
// and no error. A block inside neverNets is refused rather than accepted with no
// effect; a wider one that covers some of it is accepted, and those addresses
// stay refused.
func parseAllowNet(spec string) ([]netip.Prefix, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, nil
	}
	var out []netip.Prefix
	seen := map[netip.Prefix]bool{}
	for _, raw := range strings.Split(spec, ",") {
		e := strings.TrimSpace(raw)
		p, err := netip.ParsePrefix(e)
		if err != nil || !p.Addr().Is4() {
			return nil, fmt.Errorf("%q: not an IPv4 network (a.b.c.d/len; one address is a.b.c.d/32)", e)
		}
		if p != p.Masked() {
			return nil, fmt.Errorf("%q: has bits set past its length; the network is %s", e, p.Masked())
		}
		for _, n := range neverNets {
			if n.Bits() <= p.Bits() && n.Contains(p.Addr()) {
				return nil, fmt.Errorf("%q: loopback and link-local addresses are never allowed (%s)", e, n)
			}
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out, nil
}

func joinNets(nets []netip.Prefix) string {
	s := make([]string, len(nets))
	for i, n := range nets {
		s[i] = n.String()
	}
	return strings.Join(s, ",")
}

// guardFromEnv reads the settings the wrapper and sandbox-vm pass.
func guardFromEnv() (dialGuard, error) {
	var g dialGuard
	var err error
	if g.allowNets, err = parseAllowNet(os.Getenv("SANDBOX_PROXY_ALLOW_NET")); err != nil {
		return dialGuard{}, fmt.Errorf("SANDBOX_PROXY_ALLOW_NET: %w", err)
	}
	if v := os.Getenv("SANDBOX_PROXY_HOST_LOOPBACK"); v != "" {
		if g.hostLoopback, err = netip.ParseAddr(v); err != nil {
			return dialGuard{}, fmt.Errorf("SANDBOX_PROXY_HOST_LOOPBACK: %w", err)
		}
	}
	return g, nil
}

// runAllowNetSpec is `sandbox-connect-proxy allow-net-spec SPEC`, the wrapper's
// check of --allow-net and SANDBOX_PROXY_ALLOW_NET: the networks on one line;
// exit 2 naming the bad entry.
func runAllowNetSpec(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: sandbox-connect-proxy allow-net-spec SPEC")
		return 2
	}
	nets, err := parseAllowNet(args[0])
	if err != nil {
		fmt.Fprintf(os.Stderr, "allow-net-spec: %v\n", err)
		return 2
	}
	fmt.Println(joinNets(nets))
	return 0
}

// runFilterIPs is `sandbox-connect-proxy filter-ips NAME`: of the addresses on
// stdin, one per line, it prints those the guard lets NAME have, and names the
// others on stderr. init-firewall.sh (--firewall) allowlists addresses, not
// names, so what it adds to its set is what the agent may connect to.
func runFilterIPs(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: sandbox-connect-proxy filter-ips NAME <ADDRESSES")
		return 2
	}
	g, err := guardFromEnv()
	if err != nil {
		logf("FATAL %v", err)
		return 2
	}
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		ip, err := netip.ParseAddr(strings.TrimSpace(sc.Text()))
		if err != nil {
			continue
		}
		if why := g.refuse(allowEntry{host: args[0]}, netip.AddrPortFrom(ip, 0)); why != "" {
			logf("DENY  %s -> %s: %s", args[0], ip, why)
			continue
		}
		fmt.Println(ip)
	}
	if sc.Err() != nil {
		return 1
	}
	return 0
}
