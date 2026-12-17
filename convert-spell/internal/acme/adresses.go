// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import "net/netip"

// The ranges that are not reachable from the public Internet (docs/admin/certificats.md, § 5.2),
// from the IANA special-purpose address registries, with multicast, the reserved ranges and the
// NAT64 prefixes. A few hosts inside these ranges are reachable (anycast in 192.0.0.0/24 and
// 2001::/23): they are left out all the same, since no name to certify points at them.
var notPublic4 = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // this network
	netip.MustParsePrefix("10.0.0.0/8"),      // private
	netip.MustParsePrefix("100.64.0.0/10"),   // shared address space (carrier-grade NAT)
	netip.MustParsePrefix("127.0.0.0/8"),     // loopback
	netip.MustParsePrefix("169.254.0.0/16"),  // link-local
	netip.MustParsePrefix("172.16.0.0/12"),   // private
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // documentation
	netip.MustParsePrefix("192.88.99.0/24"),  // former 6to4 relay anycast
	netip.MustParsePrefix("192.168.0.0/16"),  // private
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // documentation
	netip.MustParsePrefix("203.0.113.0/24"),  // documentation
	netip.MustParsePrefix("224.0.0.0/4"),     // multicast
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved, and the limited broadcast
}

// Only 2000::/3 is global unicast in IPv6. Everything outside it is not public: the loopback, the
// NAT64 prefixes 64:ff9b::/96 and 64:ff9b:1::/48, discard 100::/64, 5f00::/16, unique local
// fc00::/7, link-local fe80::/10, site-local fec0::/10 and multicast ff00::/8 among them.
var (
	global6    = netip.MustParsePrefix("2000::/3")
	notPublic6 = []netip.Prefix{
		netip.MustParsePrefix("2001::/23"),     // IETF protocol assignments, Teredo included
		netip.MustParsePrefix("2001:db8::/32"), // documentation
		netip.MustParsePrefix("2002::/16"),     // 6to4
		netip.MustParsePrefix("3fff::/20"),     // documentation
	}
)

// PublicAddr reports whether a is reachable from the public Internet. An IPv4 address mapped in
// IPv6 is judged as IPv4; an address with a zone is link-local, and an invalid one is not an address.
func PublicAddr(a netip.Addr) bool {
	if !a.IsValid() || a.Zone() != "" {
		return false
	}
	a = a.Unmap()
	if a.Is4() {
		for _, p := range notPublic4 {
			if p.Contains(a) {
				return false
			}
		}
		return true
	}
	if !global6.Contains(a) {
		return false
	}
	for _, p := range notPublic6 {
		if p.Contains(a) {
			return false
		}
	}
	return true
}
