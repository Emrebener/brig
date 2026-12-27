// Package netrules holds what a VM may reach on the network: the public
// internet over IPv4, and nothing else.
package netrules

import "net/netip"

// Blocked is every IPv4 range that is not the public internet: private
// networks, Tailscale's range (100.64.0.0/10), link-local, loopback, multicast,
// and the ranges reserved for documentation and tests.
var Blocked = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

// IsBlocked reports whether a VM is refused connections to addr.
func IsBlocked(addr netip.Addr) bool {
	for _, p := range Blocked {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}
