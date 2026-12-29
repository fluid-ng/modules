// SPDX-License-Identifier: AGPL-3.0-or-later

package maildns

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/fluid-ng/modules/front/internal/mailcheck"
)

// zone is a DNS in memory: "TXT name" -> values, "" being a name that exists without a record. A name of
// silent does not answer; a silent zone answers nothing.
type zone struct {
	records map[string][]string
	silent  []string
	mute    bool
	block   bool
	mu      sync.Mutex
	asked   []string
}

var errMute = errors.New("muet")

func (z *zone) Records(ctx context.Context, name string, qt dnsmessage.Type) ([]dnsmessage.ResourceBody, error) {
	kind := strings.TrimPrefix(qt.String(), "Type")
	z.mu.Lock()
	z.asked = append(z.asked, kind+" "+name)
	z.mu.Unlock()
	if z.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if z.mute || slices.Contains(z.silent, name) {
		return nil, errMute
	}
	exists := false
	for k := range z.records {
		_, n, _ := strings.Cut(k, " ")
		exists = exists || n == name
	}
	if !exists {
		return nil, &net.DNSError{Name: name, IsNotFound: true}
	}
	var out []dnsmessage.ResourceBody
	for _, v := range z.records[kind+" "+name] {
		switch qt {
		case dnsmessage.TypeTXT:
			out = append(out, &dnsmessage.TXTResource{TXT: strings.Split(v, "|")})
		case dnsmessage.TypeA:
			out = append(out, &dnsmessage.AResource{A: netip.MustParseAddr(v).As4()})
		case dnsmessage.TypeAAAA:
			out = append(out, &dnsmessage.AAAAResource{AAAA: netip.MustParseAddr(v).As16()})
		case dnsmessage.TypeMX:
			out = append(out, &dnsmessage.MXResource{MX: dnsmessage.MustNewName(strings.TrimSuffix(v, ".") + ".")})
		case dnsmessage.TypePTR:
			out = append(out, &dnsmessage.PTRResource{PTR: dnsmessage.MustNewName(v + ".")})
		}
	}
	return out, nil
}

var (
	keyA = base64.StdEncoding.EncodeToString([]byte(strings.Repeat("cle publique A ", 12)))
	keyB = base64.StdEncoding.EncodeToString([]byte(strings.Repeat("cle publique B ", 12)))
	own  = mailcheck.Record{Name: "s1._domainkey.example.org", Value: "v=DKIM1; k=rsa; p=" + keyA}
)

func anyPublic(a netip.Addr) bool { return !a.IsPrivate() }

func checker(public, internal Lookup) *Checker {
	return &Checker{Server: "mail.example.org", Public: public, Internal: internal, IsPublic: anyPublic, Timeout: 5 * time.Second}
}

func good() map[string][]string {
	return map[string][]string{
		"A mail.example.org":             {"198.51.100.10"},
		"PTR 10.100.51.198.in-addr.arpa": {"Mail.Example.org"},
		"TXT example.org":                {"autre chose", "v=spf1 mx ~all"},
		"MX example.org":                 {"mail.example.org"},
		"TXT _dmarc.example.org":         {"v=DMARC1; p=none"},
		"TXT s1._domainkey.example.org":  {"v=DKIM1; k=rsa; |p=" + keyA[:40] + "|" + keyA[40:]},
	}
}

func TestRunGood(t *testing.T) {
	r := checker(&zone{records: good()}, nil).Run(context.Background(), "example.org", own)
	for what, c := range map[string]mailcheck.Check{"DKIM": r.DKIM, "SPF": r.SPF[0], "DMARC": r.DMARC, "inverse": r.Reverse[0]} {
		if c.State != mailcheck.StateOK || c.Code != mailcheck.CodeOK || c.Internal {
			t.Errorf("%s : %+v", what, c)
		}
	}
	if len(r.SPF) != 1 || r.SPF[0].Address != "198.51.100.10" || r.Reverse[0].Address != "198.51.100.10" {
		t.Errorf("adresses : %+v %+v", r.SPF, r.Reverse)
	}
}

// Each line of the page, one change at a time against the good zone.
func TestRunVerdicts(t *testing.T) {
	dkim := func(r mailcheck.Report) mailcheck.Check { return r.DKIM }
	spf := func(r mailcheck.Report) mailcheck.Check { return r.SPF[0] }
	dmarc := func(r mailcheck.Report) mailcheck.Check { return r.DMARC }
	reverse := func(r mailcheck.Report) mailcheck.Check { return r.Reverse[0] }
	const sel, dom, dm, ptr = "TXT s1._domainkey.example.org", "TXT example.org", "TXT _dmarc.example.org", "PTR 10.100.51.198.in-addr.arpa"
	for _, c := range []struct {
		what   string
		name   string
		values []string
		of     func(mailcheck.Report) mailcheck.Check
		state  string
		code   string
	}{
		{"clé absente du DNS", sel, nil, dkim, mailcheck.StateTodo, mailcheck.CodeAbsent},
		{"une autre clé", sel, []string{"v=DKIM1; k=rsa; p=" + keyB}, dkim, mailcheck.StateTodo, mailcheck.CodeOther},
		{"la même clé, écrite autrement", sel, []string{" v = DKIM1 ;p= " + keyA[:9] + " " + keyA[9:] + ";"}, dkim, mailcheck.StateOK, mailcheck.CodeOK},
		{"clé révoquée", sel, []string{"v=DKIM1; p="}, dkim, mailcheck.StateTodo, mailcheck.CodeRevoked},
		{"clé illisible", sel, []string{"v=DKIM1; p=***"}, dkim, mailcheck.StateTodo, mailcheck.CodeUnreadable},
		{"v= qui n'est pas en tête", sel, []string{"k=rsa; v=DKIM1; p=" + keyA}, dkim, mailcheck.StateTodo, mailcheck.CodeUnreadable},
		{"pas pour le courrier", sel, []string{"v=DKIM1; s=tlsrpt; p=" + keyA}, dkim, mailcheck.StateTodo, mailcheck.CodeUnreadable},
		{"deux enregistrements", sel, []string{"v=DKIM1; p=" + keyA, "v=DKIM1; p=" + keyB}, dkim, mailcheck.StateTodo, mailcheck.CodeSeveral},

		{"aucun SPF", dom, []string{"autre chose"}, spf, mailcheck.StateTodo, mailcheck.CodeAbsent},
		{"v=spf10 n'est pas un SPF", dom, []string{"v=spf10 mx ~all"}, spf, mailcheck.StateTodo, mailcheck.CodeAbsent},
		{"deux SPF", dom, []string{"v=spf1 mx ~all", "v=spf1 -all"}, spf, mailcheck.StateTodo, mailcheck.CodeSeveral},
		{"adresse non couverte", dom, []string{"v=spf1 ip4:203.0.113.0/24 -all"}, spf, mailcheck.StateTodo, mailcheck.CodeNotCovered},
		{"tout le monde peut envoyer", dom, []string{"v=spf1 +all"}, spf, mailcheck.StateTodo, mailcheck.CodeOpen},
		{"faute de frappe", dom, []string{"v=spf1 mx ipv4:198.51.100.10 ~all"}, spf, mailcheck.StateTodo, mailcheck.CodeUnreadable},
		{"une macro", dom, []string{"v=spf1 exists:%{i}._spf.example.org ~all"}, spf, mailcheck.StateUnknown, mailcheck.CodeMacro},

		{"aucun DMARC", dm, nil, dmarc, mailcheck.StateTodo, mailcheck.CodeAbsent},
		{"deux DMARC", dm, []string{"v=DMARC1; p=none", "v=DMARC1; p=reject"}, dmarc, mailcheck.StateTodo, mailcheck.CodeSeveral},
		{"DMARC sans p=", dm, []string{"v=DMARC1; rua=mailto:a@example.org"}, dmarc, mailcheck.StateTodo, mailcheck.CodeUnreadable},
		{"p= inconnu", dm, []string{"v=DMARC1; p=rien"}, dmarc, mailcheck.StateTodo, mailcheck.CodeUnreadable},
		{"un autre texte n'est pas une règle", dm, []string{"bonjour", "v=DMARC1;p=reject"}, dmarc, mailcheck.StateOK, mailcheck.CodeOK},
		{"version d'une autre casse", dm, []string{"v=dmarc1; p=none"}, dmarc, mailcheck.StateTodo, mailcheck.CodeAbsent},

		{"aucun nom inverse", ptr, nil, reverse, mailcheck.StateTodo, mailcheck.CodeAbsent},
		{"un autre nom", ptr, []string{"vm12.hebergeur.example"}, reverse, mailcheck.StateTodo, mailcheck.CodeOther},
		{"plusieurs noms, dont le bon", ptr, []string{"vm12.hebergeur.example", "mail.example.org"}, reverse, mailcheck.StateOK, mailcheck.CodeOK},
	} {
		records := good()
		delete(records, c.name)
		if c.values != nil {
			records[c.name] = c.values
		}
		got := c.of(checker(&zone{records: records}, nil).Run(context.Background(), "example.org", own))
		if got.State != c.state || got.Code != c.code {
			t.Errorf("%s : %+v, voulu %s %s", c.what, got, c.state, c.code)
		}
	}
	if r := checker(&zone{records: good()}, nil).Run(context.Background(), "example.org", mailcheck.Record{}); r.DKIM.Code != mailcheck.CodeNoKey || r.DKIM.State != mailcheck.StateTodo {
		t.Errorf("sans clé : %+v", r.DKIM)
	}
}

func spfOf(t *testing.T, records map[string][]string, ip string) (spfVerdict, *zone) {
	t.Helper()
	z := &zone{records: records}
	v := checker(z, nil).view(&dead{})
	return checkSPF(context.Background(), v, netip.MustParseAddr(ip), "example.org"), z
}

func TestSPF(t *testing.T) {
	const ip = "198.51.100.10"
	chain := func(n int) map[string][]string {
		m := map[string][]string{"TXT example.org": {"v=spf1 include:i1.example.org -all"}}
		for i := 1; i < n; i++ {
			m[fmt.Sprintf("TXT i%d.example.org", i)] = []string{fmt.Sprintf("v=spf1 include:i%d.example.org -all", i+1)}
		}
		m[fmt.Sprintf("TXT i%d.example.org", n)] = []string{"v=spf1 ip4:" + ip + " -all"}
		return m
	}
	mxs := map[string][]string{"TXT example.org": {"v=spf1 mx -all"}}
	for i := range 11 {
		mxs["MX example.org"] = append(mxs["MX example.org"], fmt.Sprintf("m%d.example.org", i))
		mxs[fmt.Sprintf("A m%d.example.org", i)] = []string{ip}
	}
	one := func(record string, more ...string) map[string][]string {
		m := map[string][]string{"TXT example.org": {record}}
		for i := 0; i+1 < len(more); i += 2 {
			m[more[i]] = append(m[more[i]], more[i+1])
		}
		return m
	}
	for _, c := range []struct {
		what    string
		records map[string][]string
		ip      string
		want    spfResult
	}{
		{"ip4 exacte", one("v=spf1 ip4:198.51.100.10 -all"), ip, spfPass},
		{"casse et espaces", one("V=SPF1  IP4:198.51.100.0/24   -ALL"), ip, spfPass},
		{"le premier terme gagne", one("v=spf1 -ip4:198.51.100.10 +all"), ip, spfFail},
		{"softfail", one("v=spf1 ~all"), ip, spfSoftfail},
		{"rien ne correspond", one("v=spf1 ip4:203.0.113.1"), ip, spfNeutral},
		{"ip6", one("v=spf1 ip6:2001:db8::/32 -all"), "2001:db8::25", spfPass},
		{"une IPv6 contre une ip4", one("v=spf1 ip4:198.51.100.10 -all"), "2001:db8::25", spfFail},
		{"a avec longueurs", one("v=spf1 a:x.example.org/24//64 -all", "A x.example.org", "198.51.100.77"), ip, spfPass},
		{"a, longueur IPv6 seule", one("v=spf1 a:x.example.org//64 -all", "AAAA x.example.org", "2001:db8::1"), "2001:db8::25", spfPass},
		{"a, la longueur IPv6 ne vaut pas en IPv4", one("v=spf1 a:x.example.org//0 -all", "A x.example.org", "198.51.100.77"), ip, spfFail},
		{"a du domaine", one("v=spf1 a -all", "A example.org", ip), ip, spfPass},
		{"MX nul", one("v=spf1 mx -all", "MX example.org", "."), ip, spfFail},
		{"include refusé, puis all", one("v=spf1 include:autre.example ~all", "TXT autre.example", "v=spf1 -all"), ip, spfSoftfail},
		{"include sans SPF", one("v=spf1 include:autre.example ~all", "TXT autre.example", "rien"), ip, spfSyntax},
		{"include illisible", one("v=spf1 include:autre.example ~all", "TXT autre.example", "v=spf1 zz"), ip, spfSyntax},
		{"redirect", one("v=spf1 redirect=autre.example", "TXT autre.example", "v=spf1 ip4:198.51.100.10 -all"), ip, spfPass},
		{"redirect après all, ignoré", one("v=spf1 -all redirect=autre.example", "TXT autre.example", "v=spf1 +all"), ip, spfFail},
		{"redirect sans SPF", one("v=spf1 redirect=autre.example"), ip, spfSyntax},
		{"deux redirect", one("v=spf1 redirect=a.example redirect=b.example"), ip, spfSyntax},
		{"modificateur inconnu", one("v=spf1 truc=1 ip4:198.51.100.10 -all"), ip, spfPass},
		{"une faute après le terme qui correspond", one("v=spf1 ip4:198.51.100.10 zz -all"), ip, spfSyntax},
		{"ip4 qui porte une IPv6", one("v=spf1 ip4:2001:db8::1 -all"), ip, spfSyntax},
		{"longueur trop grande", one("v=spf1 ip4:198.51.100.0/33 -all"), ip, spfSyntax},
		{"longueur au zéro en tête", one("v=spf1 ip4:198.51.100.0/024 -all"), ip, spfSyntax},
		{"all avec un domaine", one("v=spf1 all:example.org"), ip, spfSyntax},
		{"include vide", one("v=spf1 include: -all"), ip, spfSyntax},
		{"dix recherches", chain(10), ip, spfPass},
		{"onze recherches", chain(11), ip, spfTooMany},
		{"onze noms de MX", mxs, ip, spfTooMany},
		{"une boucle d'include", one("v=spf1 include:example.org -all"), ip, spfTooMany},
		{"deux réponses vides", one("v=spf1 a:v1.example a:v2.example ip4:198.51.100.10 -all"), ip, spfPass},
		{"trois réponses vides", one("v=spf1 a:v1.example a:v2.example a:v3.example ip4:198.51.100.10 -all"), ip, spfVoid},
		{"exists", one("v=spf1 exists:oui.example -all", "A oui.example", "127.0.0.2"), ip, spfPass},
		{"ptr n'est pas jugé", one("v=spf1 ptr -all"), ip, spfMacro},
		{"une macro après le terme qui correspond", one("v=spf1 ip4:198.51.100.10 exists:%{i}.example -all"), ip, spfPass},
	} {
		if got, z := spfOf(t, c.records, c.ip); got.result != c.want {
			t.Errorf("%s : %s, voulu %s ; %v", c.what, got.result, c.want, z.asked)
		}
	}
	if v, _ := spfOf(t, one("v=spf1 include:x.example -all", "TXT x.example", "v=spf1 +all"), ip); v.result != spfPass || !v.open {
		t.Errorf("un +all inclus : %+v", v)
	}
	if v, _ := spfOf(t, one("v=spf1 ?all"), ip); v.open {
		t.Errorf("?all n'ouvre à personne : %+v", v)
	}
	z := &zone{records: one("v=spf1 a:x.example ip4:198.51.100.10 -all"), silent: []string{"x.example"}}
	if v := checkSPF(context.Background(), checker(z, nil).view(&dead{}), netip.MustParseAddr(ip), "example.org"); v.result != spfTempError {
		t.Errorf("un nom muet : %+v", v)
	}
}

// The tree walk of RFC 9989, § 4.10.
func TestDMARCParents(t *testing.T) {
	run := func(domain string, records map[string][]string) (mailcheck.Check, *zone) {
		z := &zone{records: records}
		return checker(z, nil).dmarc(context.Background(), &dead{}, domain), z
	}
	c, _ := run("a.b.example.org", map[string][]string{"TXT _dmarc.example.org": {"v=DMARC1; p=reject"}})
	if c.State != mailcheck.StateOK || c.Code != mailcheck.CodeParent || c.At != "example.org" {
		t.Errorf("règle du domaine parent : %+v", c)
	}
	c, _ = run("a.example.org", map[string][]string{"TXT _dmarc.example.org": {"v=DMARC1; p=reject; psd=y"}})
	if c.Code != mailcheck.CodeAbsent || c.State != mailcheck.StateTodo {
		t.Errorf("règle d'un registre : %+v", c)
	}
	c, z := run("a.b.example.org", map[string][]string{"TXT _dmarc.b.example.org": {"v=DMARC1; p=none; psd=n"}, "TXT _dmarc.example.org": {"v=DMARC1; p=reject"}})
	if c.At != "b.example.org" || slices.Contains(z.asked, "TXT _dmarc.example.org") {
		t.Errorf("psd=n arrête la remontée : %+v, %v", c, z.asked)
	}
	// The domain's own mistake is said even when a parent has a rule.
	c, _ = run("a.example.org", map[string][]string{"TXT _dmarc.a.example.org": {"v=DMARC1; p=rien"}, "TXT _dmarc.example.org": {"v=DMARC1; p=reject"}})
	if c.Code != mailcheck.CodeUnreadable {
		t.Errorf("règle illisible du domaine : %+v", c)
	}
	_, z = run("a.b.c.d.e.f.g.h.i.j.mail.example.com", nil)
	want := []string{"TXT _dmarc.a.b.c.d.e.f.g.h.i.j.mail.example.com", "TXT _dmarc.g.h.i.j.mail.example.com", "TXT _dmarc.h.i.j.mail.example.com",
		"TXT _dmarc.i.j.mail.example.com", "TXT _dmarc.j.mail.example.com", "TXT _dmarc.mail.example.com", "TXT _dmarc.example.com"}
	if !slices.Equal(z.asked, want) {
		t.Errorf("remontée de douze étiquettes : %v", z.asked)
	}
}

func TestViews(t *testing.T) {
	// The public view is silent: the internal one decides, and each line says so.
	r := checker(&zone{mute: true}, &zone{records: good()}).Run(context.Background(), "example.org", own)
	for what, c := range map[string]mailcheck.Check{"DKIM": r.DKIM, "SPF": r.SPF[0], "DMARC": r.DMARC, "inverse": r.Reverse[0]} {
		if c.State != mailcheck.StateOK || !c.Internal {
			t.Errorf("vue interne, %s : %+v", what, c)
		}
	}
	// Silent once, and never heard: it is not waited for again.
	out := &zone{mute: true}
	if c := checker(out, &zone{}).dmarc(context.Background(), &dead{}, "a.b.example.org"); c.Code != mailcheck.CodeAbsent || !c.Internal || len(out.asked) != 1 {
		t.Errorf("la vue publique muette : %+v, %v", c, out.asked)
	}
	// It answers: what the internal one says is not asked, even when the name does not exist.
	in := &zone{records: good()}
	records := good()
	delete(records, "TXT _dmarc.example.org")
	r = checker(&zone{records: records}, in).Run(context.Background(), "example.org", own)
	if r.DMARC.Code != mailcheck.CodeAbsent || r.DMARC.Internal || len(in.asked) != 0 {
		t.Errorf("la vue publique décide : %+v, %v", r.DMARC, in.asked)
	}
	// Both are silent: nothing is said to be wrong.
	r = checker(&zone{mute: true}, &zone{mute: true}).Run(context.Background(), "example.org", own)
	for what, c := range map[string]mailcheck.Check{"DKIM": r.DKIM, "SPF": r.SPF[0], "DMARC": r.DMARC, "inverse": r.Reverse[0]} {
		if c.State != mailcheck.StateUnknown || c.Code != mailcheck.CodeSilent {
			t.Errorf("tout muet, %s : %+v", what, c)
		}
	}
}

// A DNS that never answers holds the checks for their bound, not longer.
func TestRunBound(t *testing.T) {
	c := checker(&zone{block: true}, &zone{block: true})
	c.Timeout = 50 * time.Millisecond
	start := time.Now()
	r := c.Run(context.Background(), "example.org", own)
	if d := time.Since(start); d > 2*time.Second || r.DMARC.Code != mailcheck.CodeSilent {
		t.Errorf("%s, %+v", d, r)
	}
}

func TestAddresses(t *testing.T) {
	records := good()
	records["A mail.example.org"] = []string{"10.1.2.3"}
	r := checker(&zone{records: records}, nil).Run(context.Background(), "example.org", own)
	if r.SPF[0].Code != mailcheck.CodeNoAddress || r.Reverse[0].Code != mailcheck.CodeNoAddress || r.SPF[0].State != mailcheck.StateUnknown {
		t.Errorf("adresse privée : %+v %+v", r.SPF, r.Reverse)
	}
	records = good()
	records["AAAA mail.example.org"] = []string{"2001:db8::25"}
	r = checker(&zone{records: records}, nil).Run(context.Background(), "example.org", own)
	if len(r.SPF) != 2 || r.SPF[0].Code != mailcheck.CodeOK || r.SPF[1].Code != mailcheck.CodeOK || r.Reverse[1].Code != mailcheck.CodeAbsent {
		t.Errorf("deux familles : %+v %+v", r.SPF, r.Reverse)
	}
	if got, want := reverseName(netip.MustParseAddr("2001:db8::25")), "5.2.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa"; got != want {
		t.Errorf("nom inverse : %s", got)
	}
}

func TestParseZone(t *testing.T) {
	text := "s1._domainkey\tIN\tTXT\t( \"v=DKIM1; k=rsa; \"\n\t  \"p=" + keyA[:30] + "\"\n\t  \"" + keyA[30:] + "\" )  ; ----- DKIM key \"s1\" for example.org\n"
	r, err := mailcheck.ParseZone(text, "s1", "example.org")
	if err != nil || r != own {
		t.Errorf("%+v, %v", r, err)
	}
	for _, bad := range []string{"", "p=" + keyA, `( "v=DKIM1; p=` + keyA, `( "v=DKIM1; p=" )`} {
		if _, err := mailcheck.ParseZone(bad, "s1", "example.org"); err == nil {
			t.Errorf("accepté : %.40q", bad)
		}
	}
	if _, err := mailcheck.ParseZone(text, "s1.x", "example.org"); err == nil {
		t.Error("un sélecteur de deux étiquettes")
	}
}

func TestNames(t *testing.T) {
	for _, s := range []string{"", "org", "Example.org", "a b.org", "-a.org", "a;b.org", "a)(x=*.org", "a..org", "10.0.0.1", "_x.org", strings.Repeat("a.", 120) + "org"} {
		if mailcheck.Domain(s) {
			t.Errorf("domaine accepté : %q", s)
		}
	}
	if !mailcheck.Domain("example.org") || !mailcheck.Domain("xn--bcher-kva.example") || !mailcheck.Name("_dmarc.example.org") || mailcheck.Name("a/b.org") {
		t.Error("noms")
	}
	for _, s := range []string{"", "a.b", "a b", "-a", "a$", "a\n"} {
		if mailcheck.Selector(s) {
			t.Errorf("sélecteur accepté : %q", s)
		}
	}
}

// What anyone may write in DNS goes to a page: printable, and bounded.
func TestShown(t *testing.T) {
	records := good()
	records["TXT _dmarc.example.org"] = []string{"v=DMARC1; p=rien; x=\x1b[31m\x00" + strings.Repeat("é", 2000)}
	r := checker(&zone{records: records}, nil).Run(context.Background(), "example.org", own)
	if got := r.DMARC.Found[0]; len(got) > maxText+4 || strings.ContainsAny(got, "\x1b\x00é") {
		t.Errorf("montré : %q", got)
	}
}
