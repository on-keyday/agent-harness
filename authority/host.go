package authority

import (
	"fmt"
	"net"
	"strings"
)

// Host names for the host_set grant condition
// (docs/superpowers/specs/2026-12-21-runner-admin-scope-and-host-conditions-design.md,
// R4-R6). Only names are compared, each in one canonical form, so the spelling
// problem that kept host bounds off forwards (2026-11-26 spec, C14) does not
// arise: an IP literal is never admitted, and a name that is not already
// canonical after lower-casing and dropping one trailing dot is refused, not
// coerced.

// MaxConditionHosts is a host_set's entry limit (as MaxConditionSpans).
const MaxConditionHosts = 8

// CanonicalHost is s as an exact host name: ASCII, lower-cased, one trailing
// dot dropped, labels of 1-63 bytes of [a-z0-9-] not starting or ending with
// '-', at most 253 bytes in all. A name that parses as an IP address is
// refused too: it is a literal, not a name.
func CanonicalHost(s string) (string, error) {
	name := strings.ToLower(strings.TrimSuffix(s, "."))
	if name == "" || len(name) > 253 {
		return "", fmt.Errorf("host %q: want a DNS name of 1-253 bytes", s)
	}
	if net.ParseIP(strings.Trim(name, "[]")) != nil {
		return "", fmt.Errorf("host %q: an IP address is never admitted; name the host", s)
	}
	for _, label := range strings.Split(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", fmt.Errorf("host %q: label %q must be 1-63 bytes, not starting or ending with '-'", s, label)
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return "", fmt.Errorf("host %q: only a-z, 0-9 and '-' (write a non-ASCII name in its xn-- form)", s)
			}
		}
	}
	return name, nil
}

// CanonicalHostEntry is one host_set entry: an exact name, or ".domain" for
// every name strictly below domain (R5), each canonical.
func CanonicalHostEntry(s string) (string, error) {
	if rest, ok := strings.CutPrefix(s, "."); ok {
		name, err := CanonicalHost(rest)
		if err != nil {
			return "", err
		}
		return "." + name, nil
	}
	return CanonicalHost(s)
}

// hostEntryAdmits reports whether entry admits the canonical host name.
func hostEntryAdmits(entry, name string) bool {
	if suffix, ok := strings.CutPrefix(entry, "."); ok {
		return strings.HasSuffix(name, "."+suffix)
	}
	return entry == name
}

// hostEntryContains reports whether every name entry d admits, entry c admits.
func hostEntryContains(c, d string) bool {
	if strings.HasPrefix(d, ".") {
		// A suffix is contained by an equal suffix or a wider one.
		return strings.HasPrefix(c, ".") && (c == d || strings.HasSuffix(d, c))
	}
	return hostEntryAdmits(c, d)
}

// spansContain is Contains for a host_set's port bound: none = every port.
func spansContain(c, d []PortSpan) bool {
	if len(c) == 0 {
		return true
	}
	if len(d) == 0 {
		return false
	}
	for _, x := range d {
		in := false
		for _, s := range c {
			if s.Lo <= x.Lo && x.Hi <= s.Hi {
				in = true
				break
			}
		}
		if !in {
			return false
		}
	}
	return true
}

func spansAllow(spans []PortSpan, port uint16) bool {
	if len(spans) == 0 {
		return true
	}
	for _, s := range spans {
		if s.Lo <= port && port <= s.Hi {
			return true
		}
	}
	return false
}
