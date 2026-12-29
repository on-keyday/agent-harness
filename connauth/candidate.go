package connauth

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/on-keyday/agent-harness/cli/cliopts"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/transport"
)

// A candidate is one address in a list a process keeps dialing: a dial-mode
// runner's --server-cid, and a server's dial record. Both keep the TEXT and
// resolve it on every attempt, so a host name follows an address that moves.
// The runner and the server share these functions so the two lists cannot
// disagree about what a candidate is.

// SplitCandidates splits a comma-separated list into its ordered entries
// without resolving them. An empty entry is an error rather than something to
// skip: a stray or trailing comma is a typo, and dropping it silently would
// dial a list nobody wrote.
func SplitCandidates(spec string) ([]string, error) {
	parts := strings.Split(spec, ",")
	out := make([]string, 0, len(parts))
	for i, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			return nil, fmt.Errorf("candidate %d of %d is empty (stray or trailing comma in %q)", i+1, len(parts), spec)
		}
		out = append(out, p)
	}
	return out, nil
}

// ResolveCandidate turns one candidate into a dialable ConnectionID. DNS
// happens here, once per dial attempt, and `-*` draws a fresh id each time.
// The error names the candidate: with a list, objproto's own "invalid
// connection ID format" does not say which entry was mistyped.
func ResolveCandidate(spec string) (objproto.ConnectionID, error) {
	cid, err := objproto.ParseConnectionID(spec,
		objproto.ParseOption_AllowRandomID|objproto.ParseOption_ResolveAddr)
	if err != nil {
		return objproto.ConnectionID{}, fmt.Errorf("candidate %q: %w", spec, err)
	}
	if err := cliopts.RefuseNamedCID(spec, cid); err != nil {
		return objproto.ConnectionID{}, fmt.Errorf("candidate: %w", err)
	}
	return cid, nil
}

// ParseCandidate checks a candidate's grammar WITHOUT resolving it, so a host
// name that does not resolve yet is accepted where it will be dialed later. A
// literal address goes straight to objproto; a host name is checked by
// parsing the same text with the host replaced by a literal, which leaves
// every other part (transport, port, id) to objproto's own parser.
func ParseCandidate(spec string) error {
	if cid, err := objproto.ParseConnectionID(spec, objproto.ParseOption_AllowRandomID); err == nil {
		if err := cliopts.RefuseNamedCID(spec, cid); err != nil {
			return fmt.Errorf("candidate: %w", err)
		}
		return nil
	}
	bad := fmt.Errorf("candidate %q: want transport:host:port-id, e.g. ws:runner.example:8540-*", spec)
	// objproto's own first two cuts: transport at the first ':', id after the
	// last '-' (a host name may hold '-', an id never does).
	transport, rest, ok := strings.Cut(spec, ":")
	if !ok {
		return bad
	}
	sep := strings.LastIndexByte(rest, '-')
	if sep < 0 {
		return bad
	}
	addr, id := rest[:sep], rest[sep+1:]
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return bad
	}
	if _, err := objproto.ParseConnectionID(transport+":"+net.JoinHostPort("0.0.0.0", port)+"-"+id,
		objproto.ParseOption_AllowRandomID); err != nil {
		return fmt.Errorf("candidate %q: %w", spec, err)
	}
	return nil
}

// CandidateHostPort is a candidate's host as written and the port a dial
// would use (a URL with none: 80 for ws, 443 for wss), without resolving the
// host; literal reports that the host is an IP address. A runner_admin
// host_set condition is checked against these
// (docs/superpowers/specs/2026-12-21-runner-admin-scope-and-host-conditions-design.md).
// It cuts the text the way ParseCandidate does.
func CandidateHostPort(text string) (host string, port uint16, literal bool, err error) {
	if IsURLCandidate(text) {
		t, err := transport.ParseWebSocketTarget(text)
		if err != nil {
			return "", 0, false, err
		}
		u := t.URL()
		host = u.Hostname()
		p := u.Port()
		if p == "" {
			p = "80"
			if strings.EqualFold(u.Scheme, "wss") {
				p = "443"
			}
		}
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 {
			return "", 0, false, fmt.Errorf("candidate %q: port %q", text, p)
		}
		return host, uint16(n), net.ParseIP(host) != nil, nil
	}
	bad := fmt.Errorf("candidate %q: want transport:host:port-id", text)
	_, rest, ok := strings.Cut(text, ":")
	if !ok {
		return "", 0, false, bad
	}
	sep := strings.LastIndexByte(rest, '-')
	if sep < 0 {
		return "", 0, false, bad
	}
	h, p, err := net.SplitHostPort(rest[:sep])
	if err != nil || h == "" {
		return "", 0, false, bad
	}
	n, err := strconv.ParseUint(p, 10, 16)
	if err != nil || n == 0 {
		return "", 0, false, bad
	}
	return h, uint16(n), net.ParseIP(h) != nil, nil
}

// CandidateTransport is the text before the first ':' — the one part of a
// candidate that needs no resolution.
func CandidateTransport(spec string) string {
	t, _, _ := strings.Cut(spec, ":")
	return t
}

// maxStoredCandidateBytes is what RunnerDialCandidate.text can carry.
const maxStoredCandidateBytes = 255

// IsURLCandidate reports whether a candidate is a ws:// or wss:// URL rather
// than a transport:host:port-id. A dial record takes one, and the WebUI dials
// its server by one: the address is a named one, which means something only to
// the process that registered it (objproto.NamedAddrPort), so it is never
// handed to anyone else to dial.
func IsURLCandidate(text string) bool { return strings.Contains(text, "://") }

// ResolveURLCandidate registers a URL candidate in targets, the table of the
// endpoint that will dial it, and returns the named ConnectionID that stands
// for it. Nothing is looked up: the dial sends the host name as written.
func ResolveURLCandidate(spec string, targets *transport.WebSocketTargets) (objproto.ConnectionID, error) {
	t, err := transport.ParseWebSocketTarget(spec)
	if err != nil {
		return objproto.ConnectionID{}, fmt.Errorf("candidate %q: %w", spec, err)
	}
	return objproto.NewRandomConnectionID(t.Transport(), targets.Register(t))
}

// IsLiteralCandidate reports whether a candidate is a transport:ip:port-id with a literal
// address. A record that reaches its runner through a relay takes only these: the relay
// path refuses a named (URL) address, and a host name would be resolved on the server,
// which is not where the relay that dials it sits.
func IsLiteralCandidate(text string) bool {
	if text == "" || IsURLCandidate(text) {
		return false
	}
	cid, err := objproto.ParseConnectionID(text, objproto.ParseOption_AllowRandomID)
	return err == nil && !cid.IsNamed()
}

// CanonicalDialRecordCandidate checks one dial-record candidate and returns
// the text to store: a URL in canonical form (transport.ParseWebSocketTarget,
// which names the rule a refused URL broke), anything else as given once
// ParseCandidate accepts it.
func CanonicalDialRecordCandidate(text string) (string, error) {
	if IsURLCandidate(text) {
		t, err := transport.ParseWebSocketTarget(text)
		if err != nil {
			return "", err
		}
		// Escaping can grow a URL (é is %C3%A9) past what a stored
		// candidate carries on the wire (RunnerDialCandidate.text, u8 length).
		if n := len(t.String()); n > maxStoredCandidateBytes {
			return "", fmt.Errorf("ws target %q: its canonical form %q is %d bytes, over the %d-byte limit of a candidate", text, t.String(), n, maxStoredCandidateBytes)
		}
		return t.String(), nil
	}
	if err := ParseCandidate(text); err != nil {
		return "", err
	}
	return text, nil
}
