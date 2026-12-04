package main

// Host HTTP services (HARNESS_SANDBOX_HOST_HTTP): an HTTP service on the
// host's loopback, reached from the container at the same 127.0.0.1:PORT.
// See docs/superpowers/specs/2026-12-04-sandbox-host-http-design.md.
//
// The grammar lives here and nowhere else: the wrapper validates the runner's
// value with `sandbox-connect-proxy host-http-spec`, the host pipe and the
// container's proxy parse the normalised form with parseHostHTTP.

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// hostHTTPSocketDir is where the wrapper mounts the host pipe's sockets in
// the container; entrypoint.sh restricts it to the proxy uid.
const hostHTTPSocketDir = "/run/harness-host-http"

// hostHTTPPort is one host port and the path prefixes forwarded to it; no
// prefixes means every path.
type hostHTTPPort struct {
	Port     int
	Prefixes []string
}

var (
	hostHTTPPortRe   = regexp.MustCompile(`^[1-9][0-9]{0,4}$`)
	hostHTTPPrefixRe = regexp.MustCompile(`^/[A-Za-z0-9._~/-]+$`)
)

// validPrefix: a path under which requests are forwarded. "/" alone would mean
// every path, which is written as the bare port instead.
func validPrefix(p string) bool {
	if !hostHTTPPrefixRe.MatchString(p) {
		return false
	}
	segs := strings.Split(strings.TrimSuffix(p[1:], "/"), "/")
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return false
		}
	}
	return true
}

// parseHostHTTP parses PORT[/PREFIX][,PORT[/PREFIX]...]. The result is sorted
// by port, each port's prefixes sorted and de-duplicated. An empty or blank
// spec is no ports and no error.
func parseHostHTTP(spec string) ([]hostHTTPPort, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, nil
	}
	bare := map[int]bool{}
	prefixes := map[int]map[string]bool{}
	for _, raw := range strings.Split(spec, ",") {
		e := strings.TrimSpace(raw)
		if e == "" {
			return nil, fmt.Errorf("empty entry in %q", spec)
		}
		portStr, prefix, hasPrefix := strings.Cut(e, "/")
		if !hostHTTPPortRe.MatchString(portStr) {
			return nil, fmt.Errorf("%q: not a port (1-65535, no leading zero)", e)
		}
		port, _ := strconv.Atoi(portStr)
		if port > 65535 {
			return nil, fmt.Errorf("%q: not a port (1-65535, no leading zero)", e)
		}
		if !hasPrefix {
			bare[port] = true
		} else {
			prefix = "/" + prefix
			if !validPrefix(prefix) {
				return nil, fmt.Errorf("%q: the prefix must be a clean path of [A-Za-z0-9._~/-] other than /", e)
			}
			if prefixes[port] == nil {
				prefixes[port] = map[string]bool{}
			}
			prefixes[port][prefix] = true
		}
		if bare[port] && len(prefixes[port]) > 0 {
			return nil, fmt.Errorf("%q: port %d is listed both with and without a prefix", e, port)
		}
	}
	var out []hostHTTPPort
	for p := range bare {
		out = append(out, hostHTTPPort{Port: p})
	}
	for p, set := range prefixes {
		hp := hostHTTPPort{Port: p}
		for x := range set {
			hp.Prefixes = append(hp.Prefixes, x)
		}
		sort.Strings(hp.Prefixes)
		out = append(out, hp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out, nil
}

// formatHostHTTP is the normalised spec: one entry per prefix, in port order
// then prefix order.
func formatHostHTTP(ps []hostHTTPPort) string {
	var es []string
	for _, p := range ps {
		if len(p.Prefixes) == 0 {
			es = append(es, strconv.Itoa(p.Port))
		}
		for _, x := range p.Prefixes {
			es = append(es, strconv.Itoa(p.Port)+x)
		}
	}
	return strings.Join(es, ",")
}

func hostHTTPSocket(dir string, port int) string {
	return dir + "/" + strconv.Itoa(port) + ".sock"
}

// runHostHTTPSpec is `sandbox-connect-proxy host-http-spec SPEC`: line 1 the
// normalised spec, line 2 the ports, space-separated; exit 2 naming the bad
// entry.
func runHostHTTPSpec(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: sandbox-connect-proxy host-http-spec SPEC")
		return 2
	}
	ps, err := parseHostHTTP(args[0])
	if err != nil {
		fmt.Fprintf(os.Stderr, "host-http-spec: %v\n", err)
		return 2
	}
	var ports []string
	for _, p := range ps {
		ports = append(ports, strconv.Itoa(p.Port))
	}
	fmt.Println(formatHostHTTP(ps))
	fmt.Println(strings.Join(ports, " "))
	return 0
}
