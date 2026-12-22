package authority

import (
	"fmt"
	"net/netip"
	"strings"
)

// Hosts for the host_set grant condition
// (docs/superpowers/specs/2026-12-21-runner-admin-scope-and-host-conditions-design.md,
// R5, R6, R13-R15). An entry is a name, a ".domain" suffix, an IP address or
// an address range in CIDR form, each held in one canonical text form. Names
// and addresses are two kinds that never meet: a name entry admits no address
// and an address entry admits no name, since nothing here resolves a name.
// No canonical name parses as an address (a name holds no ':' or '/', and a
// numeric last label is refused), so an entry's kind is read off its text.

// MaxConditionHosts is a host_set's entry limit (as MaxConditionSpans).
const MaxConditionHosts = 8

// AnyHost is the host_port_set host that admits every host. The host is then
// not looked at: a name, an address, and a text with no canonical form (a
// zone, a numeric last label, a character no name holds) are all admitted,
// which is what port_range, whose pairs it now writes, always did. It
// contains every entry and no entry contains it. No canonical entry is "*".
const AnyHost = "*"

// CanonicalHostPortEntry is one host_port_set host: AnyHost, or a host_set
// entry (CanonicalHostEntry).
func CanonicalHostPortEntry(s string) (string, error) {
	if s == AnyHost {
		return AnyHost, nil
	}
	return CanonicalHostEntry(s)
}

// CanonicalHost is s as an exact host name: ASCII, lower-cased, one trailing
// dot dropped, labels of 1-63 bytes of [a-z0-9-] not starting or ending with
// '-', at most 253 bytes in all, and a last label that is not a number (R15).
// An IP address is refused: it is not a name (CanonicalAddr reads it).
func CanonicalHost(s string) (string, error) {
	name := strings.ToLower(strings.TrimSuffix(s, "."))
	if name == "" || len(name) > 253 {
		return "", fmt.Errorf("host %q: want a DNS name of 1-253 bytes", s)
	}
	if _, err := netip.ParseAddr(strings.Trim(name, "[]")); err == nil {
		return "", fmt.Errorf("host %q: an IP address, not a name", s)
	}
	labels := strings.Split(name, ".")
	for _, label := range labels {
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
	if numericLabel(labels[len(labels)-1]) {
		return "", fmt.Errorf("host %q: ends in a number, which a resolver reads as an address; write the address in its standard form", s)
	}
	return name, nil
}

// numericLabel reports a label inet_aton reads as a number: decimal (or
// octal) digits, or 0x and hex digits (R15).
func numericLabel(l string) bool {
	digits := l
	hex := false
	if len(l) > 2 && (l[:2] == "0x") {
		digits, hex = l[2:], true
	}
	for i := 0; i < len(digits); i++ {
		c := digits[i]
		if !(c >= '0' && c <= '9' || hex && c >= 'a' && c <= 'f') {
			return false
		}
	}
	return digits != ""
}

// CanonicalAddr is s as an IP address candidate host (R14): netip's text
// form, an IPv4-mapped IPv6 address read as its IPv4 address. A zone is
// refused: no entry can name it.
func CanonicalAddr(s string) (string, error) {
	a, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(s, "["), "]"))
	if err != nil {
		return "", fmt.Errorf("host %q: not an IP address", s)
	}
	if a.Zone() != "" {
		return "", fmt.Errorf("host %q: an address with a zone", s)
	}
	return a.Unmap().String(), nil
}

// canonicalAddrEntry is s as an address or range entry (R14), ok false when
// s is not one (then it is read as a name). Refused, not coerced: bits set
// below a range's length, a zone, an IPv4-mapped address or range. A range
// of full length is held as its address.
func canonicalAddrEntry(s string) (entry string, ok bool, err error) {
	if strings.Contains(s, "/") {
		p, perr := netip.ParsePrefix(s)
		if perr != nil {
			return "", true, fmt.Errorf("host entry %q: not an address range (want ADDR/LEN)", s)
		}
		if p.Addr().Zone() != "" {
			return "", true, fmt.Errorf("host entry %q: an address with a zone", s)
		}
		if p.Addr().Is4In6() {
			return "", true, fmt.Errorf("host entry %q: an IPv4-mapped range; write it in IPv4", s)
		}
		if p.Masked() != p {
			return "", true, fmt.Errorf("host entry %q: bits set below /%d; write %s", s, p.Bits(), p.Masked())
		}
		if p.IsSingleIP() {
			return p.Addr().String(), true, nil
		}
		return p.String(), true, nil
	}
	a, perr := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(s, "["), "]"))
	if perr != nil {
		return "", false, nil
	}
	if a.Zone() != "" {
		return "", true, fmt.Errorf("host entry %q: an address with a zone", s)
	}
	if a.Is4In6() {
		return "", true, fmt.Errorf("host entry %q: an IPv4-mapped address; write %s", s, a.Unmap())
	}
	return a.String(), true, nil
}

// CanonicalHostEntry is one host_set entry: an exact name, ".domain" for
// every name strictly below domain (R5), an address or an address range
// (R14), each canonical.
func CanonicalHostEntry(s string) (string, error) {
	if e, ok, err := canonicalAddrEntry(s); ok {
		return e, err
	}
	if rest, ok := strings.CutPrefix(s, "."); ok {
		name, err := CanonicalHost(rest)
		if err != nil {
			return "", err
		}
		return "." + name, nil
	}
	return CanonicalHost(s)
}

// CanonicalCandidateHost is a dial candidate's host as host_set compares it:
// an address by CanonicalAddr, any other host by CanonicalHost.
func CanonicalCandidateHost(host string) (string, error) {
	if _, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")); err == nil {
		return CanonicalAddr(host)
	}
	return CanonicalHost(host)
}

// entryPrefix is a canonical address entry as a range (an address as its
// full-length range); ok false for a name entry.
func entryPrefix(entry string) (netip.Prefix, bool) {
	if p, err := netip.ParsePrefix(entry); err == nil {
		return p, true
	}
	if a, err := netip.ParseAddr(entry); err == nil {
		return netip.PrefixFrom(a, a.BitLen()), true
	}
	return netip.Prefix{}, false
}

// hostEntryAdmits reports whether entry admits the canonical candidate host;
// host "" (no canonical form) is admitted by AnyHost alone.
func hostEntryAdmits(entry, host string) bool {
	if entry == AnyHost {
		return true
	}
	if host == "" {
		return false
	}
	hostAddr, addrErr := netip.ParseAddr(host)
	if p, ok := entryPrefix(entry); ok {
		return addrErr == nil && p.Contains(hostAddr)
	}
	if addrErr == nil {
		return false
	}
	if suffix, ok := strings.CutPrefix(entry, "."); ok {
		return strings.HasSuffix(host, "."+suffix)
	}
	return entry == host
}

// hostEntryContains reports whether every host entry d admits, entry c admits.
func hostEntryContains(c, d string) bool {
	if c == AnyHost {
		return true
	}
	if d == AnyHost {
		return false
	}
	cp, cAddr := entryPrefix(c)
	dp, dAddr := entryPrefix(d)
	switch {
	case cAddr && dAddr:
		return cp.Addr().Is4() == dp.Addr().Is4() && cp.Bits() <= dp.Bits() && cp.Contains(dp.Addr())
	case cAddr || dAddr:
		return false
	}
	if strings.HasPrefix(d, ".") {
		// A suffix is contained by an equal suffix or a wider one.
		return strings.HasPrefix(c, ".") && (c == d || strings.HasSuffix(d, c))
	}
	return hostEntryAdmits(c, d)
}
