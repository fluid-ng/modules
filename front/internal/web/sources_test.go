// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"net/netip"
	"strings"
	"testing"
)

func TestInternetAddress(t *testing.T) {
	refused := []string{"0.1.2.3", "10.1.2.3", "100.64.0.1", "100.127.255.254", "127.0.0.1", "169.254.169.254", "172.16.0.1", "172.31.255.255",
		"192.0.0.8", "192.0.2.1", "192.168.1.1", "198.18.0.1", "198.19.255.255", "198.51.100.1", "203.0.113.1", "224.0.0.1", "239.255.255.250",
		"240.0.0.1", "255.255.255.255", "::", "::1", "::10.0.0.1", "100::1", "fc00::1", "fd12:3456::1", "fe80::1", "fe80::1%eth0", "fec0::1",
		"ff02::1", "64:ff9b::a00:1", "64:ff9b:1::1", "2001::1", "2001:1ff::1", "2001:db8::1", "2002:a00:1::1", "3fff::1", "5f00::1",
		"::ffff:10.0.0.1", "::ffff:127.0.0.1", "::ffff:169.254.169.254", "2a00:1450::1%eth0"}
	for _, a := range refused {
		if internetAddress(netip.MustParseAddr(a)) {
			t.Errorf("%s passe pour une adresse d’Internet", a)
		}
	}
	for _, a := range []string{"8.8.8.8", "1.1.1.1", "100.63.255.255", "100.128.0.1", "172.15.255.255", "172.32.0.1", "198.17.255.255", "198.20.0.1",
		"223.255.255.255", "2a00:1450:4007::1", "2001:200::1", "2003::1", "::ffff:8.8.8.8"} {
		if !internetAddress(netip.MustParseAddr(a)) {
			t.Errorf("%s est refusée", a)
		}
	}
	if internetAddress(netip.Addr{}) {
		t.Error("l’adresse vide passe")
	}
}

func testPolicy(names map[string][]string) sourcePolicy {
	p := newSourcePolicy()
	p.resolve = func(_ context.Context, host string) ([]netip.Addr, error) {
		l, ok := names[host]
		if !ok {
			return nil, errors.New("introuvable")
		}
		var out []netip.Addr
		for _, a := range l {
			out = append(out, netip.MustParseAddr(a))
		}
		return out, nil
	}
	return p
}

// Every address of a name must be allowed: the server chooses among them, the front does not.
func TestCheckServer(t *testing.T) {
	p := testPolicy(map[string][]string{"pop.exemple.fr": {"8.8.8.8"}, "mixte.exemple.fr": {"8.8.8.8", "10.0.0.5"},
		"v6.exemple.fr": {"2a00:1450::1", "fd00::1"}, "vide.exemple.fr": {}, "mappe.exemple.fr": {"::ffff:192.168.1.1"}})
	ctx := t.Context()
	for _, c := range []struct {
		host string
		port int
		want string
	}{
		{"pop.exemple.fr", 995, ""},
		{"POP.exemple.fr", 995, "introuvable"}, // the form lowers it first
		{"pop.exemple.fr", 25, "port"},
		{"pop.exemple.fr", 8080, "port"},
		{"mixte.exemple.fr", 993, "publiques"},
		{"v6.exemple.fr", 993, "publiques"},
		{"mappe.exemple.fr", 993, "publiques"},
		{"vide.exemple.fr", 993, "introuvable"},
		{"absent.exemple.fr", 993, "introuvable"},
		{"8.8.8.8", 143, ""},
		{"[2a00:1450::1]", 143, ""},
		{"127.0.0.1", 143, "publiques"},
		{"[::1]", 143, "publiques"},
		{"localhost", 143, "valide"},
		{"pop_1.exemple.fr", 143, "valide"},
		{"-pop.exemple.fr", 143, "valide"},
		{"pop.exemple.fr:110", 143, "valide"},
		{"pop.exemple.fr/x", 143, "valide"},
		{"pop exemple.fr", 143, "valide"},
		{strings.Repeat("a", 60) + "." + strings.Repeat("b", 60) + "." + strings.Repeat("c", 10) + ".fr", 143, "valide"},
	} {
		got := p.checkServer(i18n.With(ctx, french), c.host, c.port)
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s:%d : %q, attendu %q", c.host, c.port, got, c.want)
		}
	}
	// The operator's ranges open what is not public, and only that.
	p.allowed = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")}
	if got := p.checkServer(i18n.With(ctx, french), "mixte.exemple.fr", 993); got != "" {
		t.Errorf("plage ouverte : %q", got)
	}
	if got := p.checkServer(i18n.With(ctx, french), "10.0.1.5", 993); got == "" {
		t.Error("hors de la plage ouverte : accepté")
	}
}

func TestAllowSources(t *testing.T) {
	s := testServer(t, nil, "")
	if err := s.AllowSourceRanges(" 10.1.2.0/24, 192.0.2.10 ,fd00::/8,"); err != nil {
		t.Fatal(err)
	}
	want := []string{"10.1.2.0/24", "192.0.2.10/32", "fd00::/8"}
	if len(s.sources.allowed) != len(want) {
		t.Fatalf("%v", s.sources.allowed)
	}
	for i, w := range want {
		if s.sources.allowed[i].String() != w {
			t.Errorf("%d : %s, attendu %s", i, s.sources.allowed[i], w)
		}
	}
	if err := s.AllowSourceRanges("10.0.0.300/8"); err == nil {
		t.Error("une plage illisible passe")
	}
	if err := s.AllowSourcePorts("2110, 995,1"); err != nil {
		t.Fatal(err)
	}
	if got := portsText(french, s.sources.ports); got != "les ports 995, 110, 993, 143, 2110 et 1" {
		t.Errorf("ports : %q", got)
	}
	for _, bad := range []string{"0", "65536", "pop", "-1"} {
		if err := s.AllowSourcePorts(bad); err == nil {
			t.Errorf("%q accepté", bad)
		}
	}
	if got := portsText(french, []int{993}); got != "le port 993" {
		t.Errorf("un port : %q", got)
	}
	// The standard ones stay the default, whatever a server did with its copy.
	if fresh := newSourcePolicy(); len(fresh.ports) != 4 || len(defaultSourcePorts) != 4 {
		t.Errorf("ports par défaut : %v %v", fresh.ports, defaultSourcePorts)
	}
}

func TestDefaultPort(t *testing.T) {
	for _, c := range []struct {
		kind, security string
		want           int
	}{{"pop3", "ssl", 995}, {"pop3", "tls", 110}, {"imap", "ssl", 993}, {"imap", "tls", 143}} {
		if got := defaultPort(c.kind, c.security); got != c.want {
			t.Errorf("%s %s : %d", c.kind, c.security, got)
		}
	}
}
