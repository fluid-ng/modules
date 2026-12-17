// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"net/netip"
	"testing"
)

func TestPublicAddr(t *testing.T) {
	cases := []struct {
		addr   string
		public bool
	}{
		// IPv4: around the edges of each range.
		{"0.0.0.0", false}, {"0.255.255.255", false}, {"1.0.0.0", true},
		{"9.255.255.255", true}, {"10.0.0.1", false}, {"10.255.255.255", false}, {"11.0.0.0", true},
		{"100.63.255.255", true}, {"100.64.0.1", false}, {"100.127.255.255", false}, {"100.128.0.0", true},
		{"127.0.0.1", false}, {"127.0.0.53", false},
		{"169.254.169.254", false}, {"169.255.0.0", true},
		{"172.15.255.255", true}, {"172.16.0.1", false}, {"172.31.255.255", false}, {"172.32.0.0", true},
		{"192.0.0.9", false}, {"192.0.1.1", true},
		{"192.0.2.10", false}, {"192.88.99.1", false}, {"192.88.100.1", true},
		{"192.167.255.255", true}, {"192.168.1.1", false}, {"192.169.0.0", true},
		{"198.17.255.255", true}, {"198.18.0.1", false}, {"198.19.255.255", false}, {"198.20.0.0", true},
		{"198.51.100.7", false}, {"203.0.113.7", false}, {"203.0.114.0", true},
		{"224.0.0.1", false}, {"239.255.255.255", false}, {"240.0.0.1", false}, {"255.255.255.255", false},
		{"8.8.8.8", true}, {"198.41.0.4", true}, {"170.247.170.2", true},
		// IPv6.
		{"::", false}, {"::1", false}, {"::ffff:10.0.0.1", false}, {"::ffff:8.8.8.8", true},
		{"64:ff9b::808:808", false}, {"64:ff9b:1::1", false}, {"100::1", false}, {"5f00::1", false},
		{"fc00::1", false}, {"fd12:3456::1", false}, {"fe80::1", false}, {"fec0::1", false}, {"ff02::1", false},
		{"1fff:ffff::1", false}, {"2000::1", true},
		{"2001::1", false}, {"2001:1ff:ffff::1", false}, {"2001:200::1", true},
		{"2001:db8::1", false}, {"2001:db9::1", true},
		{"2002::1", false}, {"2003::1", true},
		{"2001:503:ba3e::2:30", true}, {"2801:1b8:10::b", true}, {"2a00:1450::1", true},
		{"3ffe:ffff::1", true}, {"3fff::1", false}, {"3fff:fff::1", false}, {"3fff:1000::1", true},
		{"4000::1", false},
		{"fe80::1%eth0", false}, {"2001:db9::1%eth0", false},
	}
	for _, c := range cases {
		if got := PublicAddr(netip.MustParseAddr(c.addr)); got != c.public {
			t.Errorf("PublicAddr(%s) = %v, attendu %v", c.addr, got, c.public)
		}
	}
	if PublicAddr(netip.Addr{}) {
		t.Error("une adresse vide est publique")
	}
	for _, a := range rootServers {
		if !PublicAddr(a.Addr()) {
			t.Errorf("le serveur racine %s n'est pas public", a)
		}
	}
	if len(rootServers) != 26 || !rootServers[12].Addr().Is4() || !rootServers[13].Addr().Is6() {
		t.Errorf("%d racines, IPv4 d'abord attendu", len(rootServers))
	}
}
