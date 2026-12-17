// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func rrNS(zone, ns string) dnsmessage.Resource {
	h := rrName(zone)
	if zone == "" {
		h.Name = dnsmessage.MustNewName(".")
	}
	h.Type = dnsmessage.TypeNS
	return dnsmessage.Resource{Header: h, Body: &dnsmessage.NSResource{NS: dnsmessage.MustNewName(ns + ".")}}
}

// authCut is a delegation an authoritative server gives.
type authCut struct {
	zone string
	ns   []string
	glue []dnsmessage.Resource
}

// authServer is an authoritative server in memory, for one zone, with its faults. It answers only
// queries without recursion.
type authServer struct {
	zone     string
	records  []dnsmessage.Resource // its zone's, and others to see that they are left out
	cuts     []authCut
	notAuth  bool // answers without the authoritative bit
	nxNoAuth bool // NXDOMAIN without the authoritative bit, for every name
	mute     bool
	wrongID  bool
	wrongQ   bool
	truncate bool                   // over UDP: TC set and no answers
	upward   bool                   // refers every query to the root
	raw      func(id uint16) []byte // answers these bytes as they are
}

func (s *authServer) respond(network string, query []byte) ([]byte, error) {
	var q dnsmessage.Message
	if err := q.Unpack(query); err != nil {
		return nil, err
	}
	if q.Header.RecursionDesired || len(q.Questions) != 1 {
		return nil, errors.New("requête mal formée")
	}
	if s.mute {
		return nil, errSilent
	}
	if s.raw != nil {
		return s.raw(q.Header.ID), nil
	}
	question := q.Questions[0]
	name := dnsName(question.Name.String())
	m := dnsmessage.Message{Header: dnsmessage.Header{ID: q.Header.ID, Response: true}, Questions: q.Questions}
	if s.wrongID {
		m.Header.ID++
	}
	if s.wrongQ {
		m.Questions = []dnsmessage.Question{{Name: dnsmessage.MustNewName("autre.example.org."), Type: question.Type, Class: question.Class}}
	}
	switch {
	case s.nxNoAuth:
		m.Header.RCode = dnsmessage.RCodeNameError
		return m.Pack()
	case s.upward:
		m.Authorities = []dnsmessage.Resource{rrNS("", "a.root-servers.net")}
		return m.Pack()
	case !within(name, s.zone):
		m.Header.RCode = dnsmessage.RCodeRefused
		return m.Pack()
	}
	for _, c := range s.cuts {
		if within(name, c.zone) {
			for _, ns := range c.ns {
				m.Authorities = append(m.Authorities, rrNS(c.zone, ns))
			}
			m.Additionals = c.glue
			return m.Pack()
		}
	}
	m.Header.Authoritative = !s.notAuth
	// NXDOMAIN when the chain ends on a name of the zone that does not exist, with the aliases that
	// led there (RFC 6604); a target out of the zone is not the server's to deny.
	for range 20 {
		next, known := "", false
		for _, rr := range s.records {
			if dnsName(rr.Header.Name.String()) != name {
				continue
			}
			known = true
			switch rr.Header.Type {
			case dnsmessage.TypeCNAME:
				m.Answers = append(m.Answers, rr)
				next = dnsName(rr.Body.(*dnsmessage.CNAMEResource).CNAME.String())
			case question.Type:
				m.Answers = append(m.Answers, rr)
			}
		}
		if !known && within(name, s.zone) {
			m.Header.RCode = dnsmessage.RCodeNameError
		}
		if next == "" {
			break
		}
		name = next
	}
	if s.truncate && network == "udp" {
		m.Header.Truncated, m.Answers = true, nil
	}
	return m.Pack()
}

// authNet routes queries to authoritative servers in memory, and keeps the calls.
type authNet struct {
	mu      sync.Mutex
	servers map[netip.AddrPort]*authServer
	calls   []string
}

func (f *authNet) exchange(_ context.Context, network string, server netip.AddrPort, query []byte) ([]byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, network+" "+server.Addr().String())
	s := f.servers[server]
	f.mu.Unlock()
	if s == nil {
		return nil, errSilent
	}
	return s.respond(network, query)
}

func (f *authNet) asked(addr string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.ContainsFunc(f.calls, func(c string) bool { return strings.HasSuffix(c, " "+addr) })
}

func ap(s string) netip.AddrPort { return netip.AddrPortFrom(netip.MustParseAddr(s), 53) }

// The silent root comes first: the walk goes on with the next one.
var testRoots = []netip.AddrPort{ap("198.51.100.2"), ap("198.51.100.1")}

// world is a small Internet: the root, org and net, their zones, and the faults to try.
func world() *authNet {
	good := func(zone string, rr ...dnsmessage.Resource) *authServer {
		return &authServer{zone: zone, records: rr}
	}
	www := func(zone string) *authServer { return good(zone, rrA("www."+zone, "198.51.100.100")) }
	orgCut := func(zone string, addrs ...string) authCut {
		c := authCut{zone: zone}
		for i, a := range addrs {
			ns := fmt.Sprintf("ns%d.%s", i+1, zone)
			c.ns = append(c.ns, ns)
			if netip.MustParseAddr(a).Is4() {
				c.glue = append(c.glue, rrA(ns, a))
			} else {
				c.glue = append(c.glue, rrAAAA(ns, a))
			}
		}
		return c
	}
	s := map[netip.AddrPort]*authServer{
		ap("198.51.100.1"): {zone: "", cuts: []authCut{
			{zone: "org", ns: []string{"a.nic.org"}, glue: []dnsmessage.Resource{rrA("a.nic.org", "198.51.100.10")}},
			{zone: "net", ns: []string{"a.nic.net"}, glue: []dnsmessage.Resource{rrA("a.nic.net", "198.51.100.20")}},
			{zone: "test", ns: []string{"ns.ailleurs.net"}},
			{zone: "priv", ns: []string{"ns.priv"}, glue: []dnsmessage.Resource{rrA("ns.priv", "10.0.0.53")}},
			// As com: its servers are in another zone, and the root gives their glue.
			{zone: "com", ns: []string{"a.tld-servers.net", "b.tld-servers.net"}, glue: []dnsmessage.Resource{
				rrA("a.tld-servers.net", "198.51.100.210"), rrA("b.tld-servers.net", "198.51.100.211")}},
		}},
		ap("198.51.100.10"): {zone: "org", cuts: []authCut{
			orgCut("example.org", "198.51.100.30", "198.51.100.31"),
			{zone: "colle.org", ns: []string{"ns2.example.net"}, glue: []dnsmessage.Resource{rrA("ns2.example.net", "198.51.100.66")}},
			orgCut("sansautorite.org", "198.51.100.32", "198.51.100.33"),
			orgCut("menteur.org", "198.51.100.34", "198.51.100.35", "198.51.100.36"),
			orgCut("illisible.org", "198.51.100.37", "198.51.100.38", "198.51.100.39"),
			orgCut("remonte.org", "198.51.100.43", "198.51.100.44"),
			orgCut("nxdomain.org", "198.51.100.45", "198.51.100.46"),
			orgCut("tronque.org", "198.51.100.47"),
			orgCut("cinq.org", "198.51.100.140", "198.51.100.141", "198.51.100.142", "198.51.100.143", "198.51.100.144"),
			orgCut("deux.org", "198.51.100.150", "198.51.100.151", "198.51.100.152", "198.51.100.153", "2001:db8::154"),
			orgCut("muette.org", "198.51.100.160", "198.51.100.161", "198.51.100.162", "198.51.100.163",
				"2001:db8::160", "2001:db8::161", "2001:db8::162", "2001:db8::163"),
			orgCut("lente.org", "198.51.100.170", "198.51.100.171", "198.51.100.172", "198.51.100.173",
				"2001:db8::170", "2001:db8::171", "2001:db8::172", "2001:db8::173"),
			{zone: "sanscolle.org", ns: []string{"ns.sanscolle.org"}},
			{zone: "aboucle.org", ns: []string{"ns.bboucle.net"}},
			{zone: "huit.org", ns: eight("huit.net")},
		}},
		ap("198.51.100.30"): {mute: true},
		ap("198.51.100.31"): good("example.org",
			rrA("mail.example.org", "198.51.100.100"),
			rrAAAA("mail.example.org", "2001:db8::100"),
			rrCNAME("autodiscover.example.org", "mail.example.org"),
			rrCNAME("webmail.example.org", "www.example.net"),
			rrCNAME("poison.example.org", "mail.example.net"),
			rrA("mail.example.net", "198.51.100.66"),
			rrCNAME("boucle1.example.org", "boucle2.example.org"),
			rrCNAME("boucle2.example.org", "boucle1.example.org"),
			rrCNAME("c0.example.org", "c1.example.org"), rrCNAME("c1.example.org", "c2.example.org"),
			rrCNAME("c2.example.org", "c3.example.org"), rrCNAME("c3.example.org", "c4.example.org"),
			rrCNAME("c4.example.org", "c5.example.org"), rrCNAME("c5.example.org", "c6.example.org"),
			rrCNAME("c6.example.org", "c7.example.org"), rrCNAME("c7.example.org", "c8.example.org"),
			rrCNAME("c8.example.org", "mail.example.org"),
			rrCNAME("x0.example.org", "x1.example.net"),
			rrCNAME("x2.example.org", "x0.example.org"),
			rrCNAME("perdu.example.org", "absent.example.org"),
			rrTXT("texte.example.org", "sans adresse"),
		),
		ap("198.51.100.20"): {zone: "net", cuts: []authCut{
			{zone: "example.net", ns: []string{"ns.example.net"}, glue: []dnsmessage.Resource{rrA("ns.example.net", "198.51.100.40")}},
			{zone: "ailleurs.net", ns: []string{"ns.ailleurs.net"}, glue: []dnsmessage.Resource{rrA("ns.ailleurs.net", "198.51.100.41")}},
			{zone: "bboucle.net", ns: []string{"ns.aboucle.org"}},
			{zone: "huit.net", ns: eight("huit.org")},
			// As gtld-servers.net: its servers are in com.
			{zone: "tld-servers.net", ns: []string{"av1.nstld.com", "av2.nstld.com"}},
		}},
		ap("198.51.100.40"): good("example.net",
			rrA("www.example.net", "198.51.100.100"),
			rrA("mail.example.net", "198.51.100.101"),
			rrA("ns2.example.net", "198.51.100.42"),
			rrCNAME("x1.example.net", "x2.example.org"),
		),
		ap("198.51.100.41"):  good("ailleurs.net", rrA("ns.ailleurs.net", "198.51.100.50")),
		ap("198.51.100.50"):  www("test"),
		ap("10.0.0.53"):      www("priv"),
		ap("198.51.100.42"):  www("colle.org"),
		ap("198.51.100.66"):  good("colle.org", rrA("www.colle.org", "198.51.100.99")),
		ap("198.51.100.32"):  {zone: "sansautorite.org", notAuth: true, records: []dnsmessage.Resource{rrA("www.sansautorite.org", "198.51.100.99")}},
		ap("198.51.100.33"):  www("sansautorite.org"),
		ap("198.51.100.34"):  {zone: "menteur.org", wrongID: true, records: []dnsmessage.Resource{rrA("www.menteur.org", "198.51.100.99")}},
		ap("198.51.100.35"):  {zone: "menteur.org", wrongQ: true, records: []dnsmessage.Resource{rrA("www.menteur.org", "198.51.100.99")}},
		ap("198.51.100.36"):  www("menteur.org"),
		ap("198.51.100.37"):  {raw: compressionLoop},
		ap("198.51.100.38"):  {raw: oversized},
		ap("198.51.100.39"):  www("illisible.org"),
		ap("198.51.100.43"):  {upward: true},
		ap("198.51.100.44"):  www("remonte.org"),
		ap("198.51.100.45"):  {nxNoAuth: true},
		ap("198.51.100.46"):  www("nxdomain.org"),
		ap("198.51.100.47"):  {zone: "tronque.org", truncate: true, records: []dnsmessage.Resource{rrA("www.tronque.org", "198.51.100.100")}},
		ap("198.51.100.144"): www("cinq.org"),
		ap("2001:db8::154"):  www("deux.org"),
		ap("2001:db8::173"):  www("lente.org"),
		ap("198.51.100.210"): {zone: "com", cuts: []authCut{
			orgCut("exemple.com", "198.51.100.212"),
			// A zone of com whose server is in another zone of com, with an address of com's choice.
			{zone: "evil.com", ns: []string{"ns.victim.com"}, glue: []dnsmessage.Resource{rrA("ns.victim.com", "198.51.100.215")}},
			{zone: "victim.com", ns: []string{"ns.victim.com"}, glue: []dnsmessage.Resource{rrA("ns.victim.com", "198.51.100.214")}},
		}},
		ap("198.51.100.212"): www("exemple.com"),
		ap("198.51.100.215"): www("evil.com"),
		ap("198.51.100.214"): good("victim.com", rrA("ns.victim.com", "198.51.100.214")),
	}
	return &authNet{servers: s}
}

// eight names eight servers in zone.
func eight(zone string) []string {
	var out []string
	for i := range 8 {
		out = append(out, fmt.Sprintf("ns%d.%s", i+1, zone))
	}
	return out
}

// compressionLoop is an answer whose question's name points at itself.
func compressionLoop(id uint16) []byte {
	b := binary.BigEndian.AppendUint16(nil, id)
	b = append(b, 0x84, 0x00, 0, 1, 0, 0, 0, 0, 0, 0)
	return append(b, 0xc0, 0x0c, 0, 1, 0, 1)
}

// oversized is more than a DNS message can hold.
func oversized(id uint16) []byte {
	b := make([]byte, 70000)
	binary.BigEndian.PutUint16(b, id)
	b[2] = 0x84
	return b
}

func newIterative(f *authNet) *Iterative {
	return &Iterative{Roots: testRoots, Exchange: f.exchange, IsPublic: docPublic}
}

func TestIterative(t *testing.T) {
	cases := []struct {
		what    string
		host    string
		want    string // the addresses, "erreur", or "absent" when the name itself does not exist
		never   string // a server that must not be asked
		network string
	}{
		{"deux familles, le premier serveur muet", "mail.example.org", "198.51.100.100 2001:db8::100", "", "ip"},
		{"un alias dans la zone", "autodiscover.example.org", "198.51.100.100 2001:db8::100", "", "ip"},
		{"un alias vers une autre zone", "webmail.example.org", "198.51.100.100", "", "ip4"},
		{"une adresse hors de la zone est ignorée", "poison.example.org", "198.51.100.101", "", "ip4"},
		{"NXDOMAIN qui fait autorité", "absent.example.org", "absent", "", "ip"},
		{"un alias vers un nom absent de la zone : NXDOMAIN avec l'alias", "perdu.example.org", "", "", "ip"},
		{"un nom sans adresse (NODATA)", "texte.example.org", "", "", "ip"},
		{"un serveur sans colle", "www.test", "198.51.100.100", "", "ip4"},
		{"une colle hors de la zone refusée", "www.colle.org", "198.51.100.100", "198.51.100.66", "ip4"},
		{"un serveur non public n'est pas joint", "www.priv", "erreur", "10.0.0.53", "ip4"},
		{"une réponse sans autorité", "www.sansautorite.org", "198.51.100.100", "", "ip4"},
		{"un autre identifiant, une autre question", "www.menteur.org", "198.51.100.100", "", "ip4"},
		{"une boucle de compression, un paquet trop grand", "www.illisible.org", "198.51.100.100", "", "ip4"},
		{"une délégation qui remonte", "www.remonte.org", "198.51.100.100", "", "ip4"},
		{"NXDOMAIN without authority", "www.nxdomain.org", "198.51.100.100", "", "ip4"},
		{"tronquée, reprise en TCP", "www.tronque.org", "198.51.100.100", "", "ip4"},
		{"alias en boucle", "boucle1.example.org", "erreur", "", "ip4"},
		{"neuf alias", "c0.example.org", "erreur", "", "ip4"},
		{"des alias d'une zone à l'autre, en boucle", "x0.example.org", "erreur", "", "ip4"},
		{"quatre serveurs par famille au plus", "www.cinq.org", "erreur", "198.51.100.144", "ip4"},
		{"IPv6 après quatre IPv4", "www.deux.org", "198.51.100.100", "", "ip4"},
		{"un serveur dans sa zone sans colle", "www.sanscolle.org", "erreur", "", "ip4"},
		{"deux zones aux serveurs l'un chez l'autre", "www.aboucle.org", "erreur", "", "ip4"},
		{"un TLD aux serveurs hors de lui, avec la colle de la racine", "www.exemple.com", "198.51.100.100", "198.51.100.20", "ip4"},
	}
	for _, c := range cases {
		t.Run(c.what, func(t *testing.T) {
			// A walk that does not end fails at this deadline, instead of holding the test.
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			f := world()
			addrs, err := newIterative(f).LookupNetIP(ctx, c.network, c.host)
			got := sorted(addrs)
			if err != nil {
				got = lookupError(t, c.what, c.host, err)
			}
			if got != c.want {
				t.Fatalf("%s : %q (%v), attendu %q ; appels %v", c.host, got, err, c.want, f.calls)
			}
			if c.never != "" && f.asked(c.never) {
				t.Fatalf("%s a été interrogé : %v", c.never, f.calls)
			}
		})
	}
}

// TestIterativeGluelessLoop: two zones whose eight servers each are in the other, without glue. The
// walk goes from one server to the next without asking anything; each of them counts against the
// name's budget, so that it ends at once, with an error, and not at the deadline of the view. The
// rule says which error.
func TestIterativeGluelessLoop(t *testing.T) {
	f := world()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	start := time.Now()
	addrs, err := newIterative(f).LookupNetIP(ctx, "ip4", "www.huit.org")
	if d := time.Since(start); err == nil || d > time.Second || !strings.Contains(err.Error(), errBudget.Error()) {
		t.Fatalf("%v (%v) en %v ; %d appels", addrs, err, d, len(f.calls))
	}
	if n := len(f.calls); n > nameQuestions {
		t.Errorf("%d questions pour un nom, au plus %d", n, nameQuestions)
	}

	res, err := (&Rule{Public: newIterative(world()), Internal: silent{}, IsPublic: docPublic, Timeout: 3 * time.Second}).
		Point(ctx, Candidates("mail.example.org", nil, []string{"www.huit.org"}))
	if err != nil {
		t.Fatal(err)
	}
	if n := verdicts(res.Names)["www.huit.org"]; n.Kept ||
		n.Reason != "the DNS did not answer (public view: "+errBudget.Error()+"; internal view: i/o timeout)" {
		t.Errorf("%+v", n)
	}
}

// holding routes to f, and makes the servers f does not hold keep each question to its deadline, as a
// port 53 that drops it does.
func holding(f *authNet) Exchange {
	return func(ctx context.Context, network string, server netip.AddrPort, query []byte) ([]byte, error) {
		f.mu.Lock()
		_, ok := f.servers[server]
		f.mu.Unlock()
		if ok {
			return f.exchange(ctx, network, server, query)
		}
		f.mu.Lock()
		f.calls = append(f.calls, network+" "+server.Addr().String())
		f.mu.Unlock()
		<-ctx.Done()
		return nil, ctx.Err()
	}
}

// TestRuleNameTimeout: the bound of a name in the public view, NameTimeout, set as in the agent: ten
// times the deadline of one question, 30 s for 3 s. Four IPv4 servers of a zone that hold each
// question to its deadline, then an IPv6 that answers, for A and for AAAA: eight questions' time, not
// cut. A zone whose eight servers are silent ends before the bound, A without AAAA, with the view's
// error. Seven silent servers before the one that answers, for each type: the bound cuts, and says so.
func TestRuleNameTimeout(t *testing.T) {
	const q = 80 * time.Millisecond
	f := world()
	public := &Iterative{Roots: []netip.AddrPort{ap("198.51.100.1")}, Exchange: holding(f), IsPublic: docPublic, Timeout: q}
	internal := failing{fakeResolver{"mail.example.org": {"198.51.100.100"}}, []string{"www.muette.org", "www.lente.org"}}
	res, err := (&Rule{Public: public, Internal: internal, IsPublic: docPublic, NameTimeout: 10 * q}).
		Point(context.Background(), Candidates("mail.example.org", nil, []string{"www.deux.org", "www.muette.org", "www.lente.org"}))
	if err != nil {
		t.Fatal(err)
	}
	v := verdicts(res.Names)
	if n := v["www.deux.org"]; !n.Kept || n.View != ViewPublic {
		t.Errorf("%+v", n)
	}
	if n := v["www.muette.org"]; n.Kept || !strings.HasPrefix(n.Reason, "the DNS did not answer (public view: ") ||
		strings.Contains(n.Reason, "no answer in") || !strings.HasSuffix(n.Reason, "; internal view: i/o timeout)") {
		t.Errorf("%+v", n)
	}
	muette := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c[strings.IndexByte(c, ' ')+1:], "198.51.100.16") || strings.Contains(c, " 2001:db8::16") {
			muette++
		}
	}
	if muette != 8 {
		t.Errorf("%d questions à la zone muette, attendu 8 (A seul) : %v", muette, f.calls)
	}
	if n := v["www.lente.org"]; n.Kept || n.Reason != "the DNS did not answer (public view: no answer in 800 ms; internal view: i/o timeout)" {
		t.Errorf("%+v", n)
	}
}

// TestIterativeGlueOfCut: the glue of a referral is the address of the zone it delegates, never that
// of the server's name. com refers evil.com to ns.victim.com, with an address of its choice; asked
// afterwards, ns.victim.com is still asked of victim.com's own server, the one com delegates it to.
func TestIterativeGlueOfCut(t *testing.T) {
	f := world()
	it := newIterative(f)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if a, err := it.LookupNetIP(ctx, "ip4", "www.evil.com"); err != nil || sorted(a) != "198.51.100.100" {
		t.Fatalf("%v %v ; appels %v", a, err, f.calls)
	}
	f.calls = nil
	if a, err := it.LookupNetIP(ctx, "ip4", "ns.victim.com"); err != nil || sorted(a) != "198.51.100.214" || f.asked("198.51.100.215") {
		t.Fatalf("%v %v ; appels %v", a, err, f.calls)
	}
}

// TestIterativeDeadline: a walk its deadline cuts says so, even where no server was left to ask. The
// zone of sanscolle.org, learnt by a first name, has none: its server is inside it, without glue.
func TestIterativeDeadline(t *testing.T) {
	it := newIterative(world())
	if _, err := it.LookupNetIP(context.Background(), "ip4", "www.sanscolle.org"); err == nil {
		t.Fatal("une zone sans serveur à joindre a répondu")
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if _, err := it.LookupNetIP(ctx, "ip4", "www.sanscolle.org"); !errors.Is(err, context.DeadlineExceeded) ||
		!strings.Contains(err.Error(), context.DeadlineExceeded.Error()) {
		t.Fatalf("%v, attendu l'erreur du délai", err)
	}
}

// TestIterativeAbsent: a name that does not exist is not asked again for AAAA.
func TestIterativeAbsent(t *testing.T) {
	f := world()
	if _, err := newIterative(f).LookupNetIP(context.Background(), "ip", "absent.example.org"); lookupError(t, "absent", "absent.example.org", err) != "absent" {
		t.Fatalf("%v", err)
	}
	n := 0
	for _, c := range f.calls {
		if strings.HasSuffix(c, " 198.51.100.31") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d questions au serveur de la zone, attendu 1 (A seul) : %v", n, f.calls)
	}
}

// TestIterativeAbsentServer: the name of a server without glue that does not exist is not asked
// again for AAAA either. sansserveur.org is delegated to a name example.org denies.
func TestIterativeAbsentServer(t *testing.T) {
	f := world()
	org := f.servers[ap("198.51.100.10")]
	org.cuts = append(org.cuts, authCut{zone: "sansserveur.org", ns: []string{"ns.absent.example.org"}})
	if _, err := newIterative(f).LookupNetIP(context.Background(), "ip4", "www.sansserveur.org"); err == nil {
		t.Fatal("une zone sans serveur a répondu")
	}
	n := 0
	for _, c := range f.calls {
		if strings.HasSuffix(c, " 198.51.100.31") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d questions au serveur d'example.org, attendu 1 (A seul) : %v", n, f.calls)
	}
}

// TestIterativeCache: a second name of the same zone starts from the zone, not from the root.
func TestIterativeCache(t *testing.T) {
	f := world()
	it := newIterative(f)
	if _, err := it.LookupNetIP(context.Background(), "ip4", "mail.example.org"); err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	if a, err := it.LookupNetIP(context.Background(), "ip4", "autodiscover.example.org"); err != nil || sorted(a) != "198.51.100.100" {
		t.Fatalf("%v %v", a, err)
	}
	if f.asked("198.51.100.1") || f.asked("198.51.100.10") {
		t.Fatalf("racine ou org interrogées de nouveau : %v", f.calls)
	}
}

// TestIterativeBudget: the questions of an order are bounded, all names together.
func TestIterativeBudget(t *testing.T) {
	f := world()
	it := newIterative(f)
	it.MaxQuestions = 5 // the two roots, org, then the two servers of example.org
	if _, err := it.LookupNetIP(context.Background(), "ip4", "mail.example.org"); err != nil {
		t.Fatal(err)
	}
	_, err := it.LookupNetIP(context.Background(), "ip4", "autodiscover.example.org")
	if err == nil || !strings.Contains(err.Error(), "too many questions") {
		t.Fatalf("%v, attendu le budget épuisé", err)
	}
	n := len(f.calls)
	if _, err := it.LookupNetIP(context.Background(), "ip4", "www.test"); err == nil || len(f.calls) != n {
		t.Fatalf("une question de plus après le budget : %v", f.calls[n:])
	}
}

// TestIterativeDelegations: sixteen delegations pass, the seventeenth does not.
func TestIterativeDelegations(t *testing.T) {
	deep := func(levels int) (*authNet, string) {
		f := &authNet{servers: map[netip.AddrPort]*authServer{}}
		zone, parent := "", ap("198.51.100.1")
		for i := range levels {
			child := fmt.Sprintf("z%d", i)
			if zone != "" {
				child += "." + zone
			}
			addr := ap(fmt.Sprintf("203.0.113.%d", i+1))
			f.servers[parent] = &authServer{zone: zone, cuts: []authCut{{
				zone: child, ns: []string{"ns." + child}, glue: []dnsmessage.Resource{rrA("ns."+child, addr.Addr().String())},
			}}}
			zone, parent = child, addr
		}
		f.servers[parent] = &authServer{zone: zone, records: []dnsmessage.Resource{rrA("www."+zone, "198.51.100.100")}}
		return f, "www." + zone
	}
	f, host := deep(16)
	if a, err := newIterative(f).LookupNetIP(context.Background(), "ip4", host); err != nil || sorted(a) != "198.51.100.100" {
		t.Fatalf("16 délégations : %v %v", a, err)
	}
	f, host = deep(17)
	if _, err := newIterative(f).LookupNetIP(context.Background(), "ip4", host); err == nil || !strings.Contains(err.Error(), "delegations") {
		t.Fatalf("17 délégations : %v", err)
	}
}

// TestIterativeRootsAnswer: pebble-challtestsrv answers every name without the authoritative bit;
// its answers count only when the roots are said to answer.
func TestIterativeRootsAnswer(t *testing.T) {
	f := &authNet{servers: map[netip.AddrPort]*authServer{
		ap("192.168.10.53"): {zone: "", notAuth: true, records: []dnsmessage.Resource{rrA("mail.example.org", "192.168.10.10")}},
	}}
	it := &Iterative{Roots: []netip.AddrPort{ap("192.168.10.53")}, Exchange: f.exchange}
	if _, err := it.LookupNetIP(context.Background(), "ip4", "mail.example.org"); err == nil {
		t.Fatal("une réponse sans autorité a compté")
	}
	it = &Iterative{Roots: []netip.AddrPort{ap("192.168.10.53")}, RootsAnswer: true, Exchange: f.exchange}
	if a, err := it.LookupNetIP(context.Background(), "ip4", "mail.example.org"); err != nil || sorted(a) != "192.168.10.10" {
		t.Fatalf("%v %v", a, err)
	}
}

// TestIterativeCancel: a cancelled order stops at once.
func TestIterativeCancel(t *testing.T) {
	f := world()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := newIterative(f).LookupNetIP(ctx, "ip4", "mail.example.org"); err == nil {
		t.Fatal("pas d'erreur après l'annulation")
	}
	if len(f.calls) > 1 {
		t.Fatalf("%d questions après l'annulation", len(f.calls))
	}
}
