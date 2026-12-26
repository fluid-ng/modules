// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func rrName(name string) dnsmessage.ResourceHeader {
	return dnsmessage.ResourceHeader{Name: dnsmessage.MustNewName(name + "."), Class: dnsmessage.ClassINET, TTL: 60}
}

func rrA(name, ip string) dnsmessage.Resource {
	h := rrName(name)
	h.Type = dnsmessage.TypeA
	return dnsmessage.Resource{Header: h, Body: &dnsmessage.AResource{A: netip.MustParseAddr(ip).As4()}}
}

func rrAAAA(name, ip string) dnsmessage.Resource {
	h := rrName(name)
	h.Type = dnsmessage.TypeAAAA
	return dnsmessage.Resource{Header: h, Body: &dnsmessage.AAAAResource{AAAA: netip.MustParseAddr(ip).As16()}}
}

// rrTXT: a record of another type, for a name that exists without an address.
func rrTXT(name, text string) dnsmessage.Resource {
	h := rrName(name)
	h.Type = dnsmessage.TypeTXT
	return dnsmessage.Resource{Header: h, Body: &dnsmessage.TXTResource{TXT: []string{text}}}
}

func rrCNAME(name, target string) dnsmessage.Resource {
	h := rrName(name)
	h.Type = dnsmessage.TypeCNAME
	return dnsmessage.Resource{Header: h, Body: &dnsmessage.CNAMEResource{CNAME: dnsmessage.MustNewName(target + ".")}}
}

// fakeServer is a DNS server in memory, with its faults.
type fakeServer struct {
	records []dnsmessage.Resource
	// extra records go into every answer, for names that were not asked.
	extra    []dnsmessage.Resource
	silent   map[dnsmessage.Type]bool // no answer for these types
	mute     bool                     // no answer at all
	rcode    dnsmessage.RCode
	truncate bool // over UDP: TC set and no answers
	lame     bool // neither authoritative nor recursive
	wrongID  bool
	wrongQ   bool
	shallow  bool // gives the first alias only, without following it
}

var errSilent = fmt.Errorf("muet : %w", os.ErrDeadlineExceeded)

// respond builds the server's answer to a query, checking first that the query is the one we send.
func (s *fakeServer) respond(network string, query []byte) ([]byte, error) {
	var q dnsmessage.Message
	if err := q.Unpack(query); err != nil {
		return nil, err
	}
	if !q.Header.RecursionDesired || len(q.Questions) != 1 || len(q.Additionals) != 1 ||
		q.Additionals[0].Header.Type != dnsmessage.TypeOPT {
		return nil, errors.New("requête mal formée")
	}
	question := q.Questions[0]
	if s.mute || s.silent[question.Type] {
		return nil, errSilent
	}
	m := dnsmessage.Message{
		Header:    dnsmessage.Header{ID: q.Header.ID, Response: true, RecursionDesired: true, RecursionAvailable: !s.lame, RCode: s.rcode},
		Questions: q.Questions,
	}
	if s.wrongID {
		m.Header.ID++
	}
	if s.wrongQ {
		m.Questions = []dnsmessage.Question{{Name: dnsmessage.MustNewName("autre.example.org."), Type: question.Type, Class: question.Class}}
	}
	if s.rcode == dnsmessage.RCodeSuccess && !s.lame {
		// As a recursive server: NXDOMAIN when the chain ends on a name that does not exist, with the
		// aliases that led there (RFC 6604).
		name := strings.ToLower(question.Name.String())
	chase:
		for range 20 {
			next, known := "", false
			for _, rr := range s.records {
				if strings.ToLower(rr.Header.Name.String()) != name {
					continue
				}
				known = true
				switch {
				case rr.Header.Type == dnsmessage.TypeCNAME:
					m.Answers = append(m.Answers, rr)
					next = strings.ToLower(rr.Body.(*dnsmessage.CNAMEResource).CNAME.String())
				case rr.Header.Type == question.Type:
					m.Answers = append(m.Answers, rr)
				}
			}
			if !known {
				m.Header.RCode = dnsmessage.RCodeNameError
			}
			if next == "" || s.shallow {
				break chase
			}
			name = next
		}
		m.Answers = append(m.Answers, s.extra...)
	}
	if s.truncate && network == "udp" {
		m.Header.Truncated, m.Answers = true, nil
	}
	return m.Pack()
}

// fakeNet routes queries to fake servers, and keeps the calls.
type fakeNet struct {
	mu      sync.Mutex
	servers map[netip.AddrPort]*fakeServer
	calls   []string
}

func (f *fakeNet) exchange(_ context.Context, network string, server netip.AddrPort, query []byte) ([]byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, network+" "+server.String())
	s := f.servers[server]
	f.mu.Unlock()
	if s == nil {
		return nil, errSilent
	}
	return s.respond(network, query)
}

var (
	ns1 = netip.MustParseAddrPort("192.0.2.53:53")
	ns2 = netip.MustParseAddrPort("192.0.2.54:53")
)

func zoneRecords() []dnsmessage.Resource {
	rr := []dnsmessage.Resource{
		rrA("mail.example.org", "192.0.2.10"),
		rrA("mail.example.org", "192.0.2.11"),
		rrAAAA("mail.example.org", "2001:db8::10"),
		rrCNAME("autodiscover.example.org", "mail.example.org"),
		rrCNAME("autoconfig.example.org", "mail.example.org"),
		rrCNAME("alias1.example.org", "alias2.example.org"),
		rrCNAME("alias2.example.org", "mail.example.org"),
		rrCNAME("boucle1.example.org", "boucle2.example.org"),
		rrCNAME("boucle2.example.org", "boucle1.example.org"),
		rrA("v4.example.org", "192.0.2.12"),
		rrCNAME("perdu.example.org", "absent.example.org"),
		rrTXT("texte.example.org", "sans adresse"),
	}
	for i := range 9 {
		rr = append(rr, rrCNAME(fmt.Sprintf("c%d.example.org", i), fmt.Sprintf("c%d.example.org", i+1)))
	}
	return append(rr, rrCNAME("c9.example.org", "mail.example.org"))
}

func sorted(addrs []netip.Addr) string {
	s := make([]string, len(addrs))
	for i, a := range addrs {
		s[i] = a.String()
	}
	slices.Sort(s)
	return strings.Join(s, " ")
}

const mailAddrs = "192.0.2.10 192.0.2.11 2001:db8::10"

func TestDNSLookup(t *testing.T) {
	good := &fakeServer{records: zoneRecords()}
	cases := []struct {
		what    string
		servers []*fakeServer
		host    string
		want    string // the addresses, "error", or "absent" when the name itself does not exist
		calls   []string
	}{
		{"plusieurs adresses", []*fakeServer{good}, "mail.example.org", mailAddrs, nil},
		{"casse et point final", []*fakeServer{good}, "Mail.Example.Org.", mailAddrs, nil},
		{"un alias", []*fakeServer{good}, "autodiscover.example.org", mailAddrs, nil},
		{"deux alias", []*fakeServer{good}, "alias1.example.org", mailAddrs, nil},
		{"alias en boucle", []*fakeServer{good}, "boucle1.example.org", "error", nil},
		{"dix alias", []*fakeServer{good}, "c0.example.org", "error", nil},
		{"A seulement", []*fakeServer{good}, "v4.example.org", "192.0.2.12", nil},
		{"nom absent : une seule question, A", []*fakeServer{good}, "absent.example.org", "absent", []string{"udp " + ns1.String()}},
		{"alias vers un nom absent : NXDOMAIN avec l'alias", []*fakeServer{good}, "perdu.example.org", "", nil},
		{"alias vers un nom absent, non suivi par le serveur", []*fakeServer{{records: zoneRecords(), shallow: true}}, "perdu.example.org", "", nil},
		{"nom sans adresse (NODATA)", []*fakeServer{good}, "texte.example.org", "", nil},
		{"alias non suivi par le serveur", []*fakeServer{{records: zoneRecords(), shallow: true}}, "alias1.example.org", mailAddrs, nil},
		{"tronquée, reprise en TCP", []*fakeServer{{records: zoneRecords(), truncate: true}}, "mail.example.org", mailAddrs,
			[]string{"udp 192.0.2.53:53", "tcp 192.0.2.53:53", "udp 192.0.2.53:53", "tcp 192.0.2.53:53"}},
		{"premier muet", []*fakeServer{{mute: true}, good}, "mail.example.org", mailAddrs,
			[]string{"udp 192.0.2.53:53", "udp 192.0.2.54:53", "udp 192.0.2.53:53", "udp 192.0.2.54:53"}},
		{"premier SERVFAIL", []*fakeServer{{rcode: dnsmessage.RCodeServerFailure}, good}, "mail.example.org", mailAddrs, nil},
		{"premier REFUSED", []*fakeServer{{rcode: dnsmessage.RCodeRefused}, good}, "mail.example.org", mailAddrs, nil},
		{"premier sans récursion", []*fakeServer{{records: zoneRecords(), lame: true}, good}, "mail.example.org", mailAddrs, nil},
		{"premier, autre identifiant", []*fakeServer{{records: zoneRecords(), wrongID: true}, good}, "mail.example.org", mailAddrs, nil},
		{"premier, autre question", []*fakeServer{{records: zoneRecords(), wrongQ: true}, good}, "mail.example.org", mailAddrs, nil},
		{"tous muets", []*fakeServer{{mute: true}, {mute: true}}, "mail.example.org", "error",
			[]string{"udp 192.0.2.53:53", "udp 192.0.2.54:53", "udp 192.0.2.53:53", "udp 192.0.2.54:53"}},
		{"AAAA sans réponse", []*fakeServer{{records: zoneRecords(), silent: map[dnsmessage.Type]bool{dnsmessage.TypeAAAA: true}}},
			"mail.example.org", "error", nil},
		{"des noms non demandés", []*fakeServer{{records: zoneRecords(), extra: []dnsmessage.Resource{
			rrA("autre.example.org", "192.0.2.99"), rrAAAA("autre.example.org", "2001:db8::99")}}}, "mail.example.org", mailAddrs, nil},
	}
	for _, c := range cases {
		f := &fakeNet{servers: map[netip.AddrPort]*fakeServer{}}
		d := &DNS{Exchange: f.exchange}
		for i, s := range c.servers {
			ns := []netip.AddrPort{ns1, ns2}[i]
			f.servers[ns] = s
			d.Servers = append(d.Servers, ns)
		}
		addrs, err := d.LookupNetIP(context.Background(), "ip", c.host)
		got := sorted(addrs)
		if err != nil {
			got = lookupError(t, c.what, c.host, err)
		}
		if got != c.want {
			t.Errorf("%s : %q (%v), attendu %q", c.what, got, err, c.want)
		}
		if c.calls != nil && !slices.Equal(f.calls, c.calls) {
			t.Errorf("%s : échanges %v, attendu %v", c.what, f.calls, c.calls)
		}
	}
}

// lookupError names an error of LookupNetIP: "absent" when the name itself does not exist, with
// IsNotFound alone, "error" for a temporary one. Anything else fails the test.
func lookupError(t *testing.T, what, host string, err error) string {
	t.Helper()
	var dnsErr *net.DNSError
	switch {
	case !errors.As(err, &dnsErr):
		t.Errorf("%s : %v, attendu une *net.DNSError", what, err)
	case dnsErr.IsNotFound && !dnsErr.IsTemporary && !dnsErr.IsTimeout && dnsErr.Name == dnsName(host):
		return "absent"
	case dnsErr.IsTemporary && !dnsErr.IsNotFound:
		return "error"
	default:
		t.Errorf("%s : %#v, attendu IsNotFound seul pour un nom absent, IsTemporary seul sinon", what, dnsErr)
	}
	return "?"
}

func TestDNSRefusals(t *testing.T) {
	if _, err := (&DNS{}).LookupNetIP(context.Background(), "ip", "mail.example.org"); !errors.Is(err, ErrNoServer) {
		t.Errorf("%v, attendu ErrNoServer", err)
	}
	f := &fakeNet{servers: map[netip.AddrPort]*fakeServer{ns1: {records: zoneRecords()}}}
	d := &DNS{Servers: []netip.AddrPort{ns1}, Exchange: f.exchange}
	if _, err := d.LookupNetIP(context.Background(), "tcp", "mail.example.org"); err == nil {
		t.Error("réseau tcp accepté")
	}
	if _, err := d.LookupNetIP(context.Background(), "ip", "."); err == nil {
		t.Error("empty name accepté")
	}
	if _, err := d.LookupNetIP(context.Background(), "ip", strings.Repeat("a", 300)); err == nil {
		t.Error("nom de 300 caractères accepté")
	}
	if a, err := d.LookupNetIP(context.Background(), "ip6", "mail.example.org"); err != nil || sorted(a) != "2001:db8::10" {
		t.Errorf("ip6 : %v, %v", a, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := d.LookupNetIP(ctx, "ip", "mail.example.org"); err == nil {
		t.Error("contexte annulé, et pourtant une réponse")
	}
}

// TestDNSBehindNAT: the server's name has its public address in DNS; autodiscover is an alias of
// it. Asked through DNS, the name is kept, whatever /etc/hosts holds.
func TestDNSBehindNAT(t *testing.T) {
	f := &fakeNet{servers: map[netip.AddrPort]*fakeServer{ns1: {records: []dnsmessage.Resource{
		rrA("mail.example.org", "198.51.100.10"),
		rrCNAME("autodiscover.example.org", "mail.example.org"),
	}}}}
	d := &DNS{Servers: []netip.AddrPort{ns1}, Exchange: f.exchange}
	res, err := internalRule(d).Point(context.Background(), Candidates("mail.example.org", []string{"example.org", "example.net"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if k := res.Kept(); !slices.Equal(k, []string{"mail.example.org", "autodiscover.example.org"}) {
		t.Fatalf("gardés %v : %+v", k, res.Names)
	}
	f.servers[ns1].silent = map[dnsmessage.Type]bool{dnsmessage.TypeAAAA: true}
	if _, err := internalRule(d).Point(context.Background(), Candidates("mail.example.org", nil, nil)); !errors.Is(err, ErrServerDNS) {
		t.Fatalf("%v, attendu ErrServerDNS", err)
	}
}

func TestSystemServers(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	missing := filepath.Join(dir, "absent")
	cases := []struct {
		what, conf, resolved string
		want                 string // the servers, then " (local)" for the last resort; or the error
	}{
		{"ordinaire", "# commentaire\n; autre\nsearch example.org\nnameserver 192.0.2.1\nnameserver 2001:db8::1\noptions edns0\nnameserver 192.0.2.1\n", missing,
			"192.0.2.1:53 [2001:db8::1]:53"},
		{"trois au plus", "nameserver 192.0.2.1\nnameserver 192.0.2.2\nnameserver 192.0.2.3\nnameserver 192.0.2.4\n", missing,
			"192.0.2.1:53 192.0.2.2:53 192.0.2.3:53"},
		{"relais seul", "nameserver 127.0.0.53\noptions edns0 trust-ad\n", write("r1", "nameserver 192.0.2.7\nnameserver 192.0.2.8\n"),
			"192.0.2.7:53 192.0.2.8:53"},
		{"relais et un autre", "nameserver 127.0.0.53\nnameserver 192.0.2.9\n", write("r2", "nameserver 192.0.2.7\n"),
			"192.0.2.9:53"},
		{"relais seul, sans fichier de systemd-resolved", "nameserver 127.0.0.53\n", missing, "127.0.0.53:53 (local)"},
		{"relais seul, systemd-resolved sans serveur", "nameserver 127.0.0.53\n", write("r3", "# rien\nnameserver 127.0.0.53\n"),
			"127.0.0.53:53 (local)"},
		{"cache local et un autre", "nameserver 127.0.0.1\nnameserver ::1\nnameserver 192.0.2.9\n", write("r4", "nameserver 192.0.2.7\n"),
			"192.0.2.9:53"},
		{"cache local seul, systemd-resolved présent", "nameserver 127.0.0.1\n", write("r5", "nameserver 192.0.2.7\n"),
			"192.0.2.7:53"},
		{"caches locaux seuls", "nameserver 127.0.0.1\nnameserver ::1\nnameserver ::ffff:127.0.0.54\n", missing,
			"127.0.0.1:53 [::1]:53 127.0.0.54:53 (local)"},
		{"aucun serveur", "search example.org\n", missing, "aucun serveur"},
		{"adresses écartées", "nameserver fe80::1%eth0\nnameserver fe80::1\nnameserver pas-une-adresse\nnameserver 0.0.0.0\nnameserver ff02::1\nnameserver ::ffff:169.254.169.254\nnameserver ::ffff:192.0.2.5\n", missing,
			"192.0.2.5:53"},
	}
	for i, c := range cases {
		servers, local, err := SystemServers(write(fmt.Sprintf("c%d", i), c.conf), c.resolved)
		var got []string
		for _, s := range servers {
			got = append(got, s.String())
		}
		res := strings.Join(got, " ")
		if local {
			res += " (local)"
		}
		if errors.Is(err, ErrNoServer) {
			res = "aucun serveur"
		} else if err != nil {
			res = err.Error()
		}
		if res != c.want {
			t.Errorf("%s : %q, attendu %q", c.what, res, c.want)
		}
	}
	if _, _, err := SystemServers(missing, missing); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%v, attendu un fichier absent", err)
	}
}

// TestNetExchange plays the real exchange on the loopback: a stray datagram first, then a truncated
// answer over UDP, then the whole answer over TCP on the same port.
func TestNetExchange(t *testing.T) {
	s := &fakeServer{records: zoneRecords(), truncate: true}
	var udp net.PacketConn
	var tcp net.Listener
	for range 10 {
		var err error
		if udp, err = net.ListenPacket("udp", "127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
		if tcp, err = net.Listen("tcp", udp.LocalAddr().String()); err == nil {
			break
		}
		udp.Close()
		udp = nil
	}
	if udp == nil {
		t.Fatal("aucun port libre en UDP et en TCP à la fois")
	}
	defer udp.Close()
	defer tcp.Close()
	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, err := udp.ReadFrom(buf)
			if err != nil {
				return
			}
			resp, err := s.respond("udp", buf[:n])
			if err != nil {
				continue
			}
			stray := slices.Clone(resp)
			stray[0] ^= 0xff
			udp.WriteTo(stray, from)
			udp.WriteTo(resp, from)
		}
	}()
	go func() {
		for {
			c, err := tcp.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				var size [2]byte
				if _, err := io.ReadFull(c, size[:]); err != nil {
					return
				}
				q := make([]byte, binary.BigEndian.Uint16(size[:]))
				if _, err := io.ReadFull(c, q); err != nil {
					return
				}
				resp, err := s.respond("tcp", q)
				if err != nil {
					return
				}
				c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(resp))), resp...))
			}()
		}
	}()
	d := &DNS{Servers: []netip.AddrPort{netip.MustParseAddrPort(udp.LocalAddr().String())}, Timeout: 2 * time.Second}
	addrs, err := d.LookupNetIP(context.Background(), "ip", "autodiscover.example.org")
	if err != nil || sorted(addrs) != mailAddrs {
		t.Fatalf("%v, %v", addrs, err)
	}
}
