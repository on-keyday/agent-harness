package connauth

import (
	"fmt"
	"net"
	"net/netip"
)

// UDPListenAddr turns a --udp-listen value ("host:port" or ":port") into the
// address the UDP leg binds. An empty or unspecified host (0.0.0.0, ::) gives
// an address that takes every interface and both families; any other host
// restricts the socket to that address. A host name is resolved here.
func UDPListenAddr(addr string) (netip.AddrPort, error) {
	ua, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("udp listen %q: %w", addr, err)
	}
	// ResolveUDPAddr hands back a 16-byte IP, which AddrPort reads as
	// IPv4-mapped IPv6 (::ffff:127.0.0.1); the bind address is the IPv4 one.
	ap := ua.AddrPort()
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()), nil
}
