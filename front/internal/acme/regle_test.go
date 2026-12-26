// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// failing is a resolver that does not answer for some names, and asks r for the others.
type failing struct {
	r     Resolver
	names []string
}

func (f failing) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	if slices.Contains(f.names, host) {
		return nil, &net.DNSError{Err: "i/o timeout", Name: host, IsTimeout: true}
	}
	return f.r.LookupNetIP(ctx, network, host)
}

// silent never answers.
type silent struct{}

func (silent) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	return nil, &net.DNSError{Err: "i/o timeout", Name: host, IsTimeout: true}
}

// hangs holds every name until the deadline.
type hangs struct{}

func (hangs) LookupNetIP(ctx context.Context, _, _ string) ([]netip.Addr, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// counted keeps the names asked of r.
type counted struct {
	r     Resolver
	mu    sync.Mutex
	names []string
}

func (c *counted) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	c.mu.Lock()
	c.names = append(c.names, host)
	c.mu.Unlock()
	return c.r.LookupNetIP(ctx, network, host)
}

func (c *counted) asked(host string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Contains(c.names, host)
}

// slow holds the names under "lent." until the deadline.
type slow struct{ r Resolver }

func (s slow) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	if strings.Contains(host, "lent.") {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return s.r.LookupNetIP(ctx, network, host)
}

func verdicts(names []Name) map[string]Name {
	out := map[string]Name{}
	for _, n := range names {
		out[n.Name] = n
	}
	return out
}

// TestRuleTwoViews: the public view decides when it answers; the comparison stays inside one view.
func TestRuleTwoViews(t *testing.T) {
	public := fakeResolver{
		"mail.example.org":         {"198.51.100.10", "2001:db8::10"},
		"autodiscover.example.org": {"198.51.100.10", "2001:db8::10"},
		"autodiscover.example.net": {"198.51.100.10"},
		"autodiscover.example.com": {"10.1.2.3"},
		"autodiscover.example.edu": {"198.51.100.10"},
	}
	internal := fakeResolver{
		"mail.example.org":          {"192.168.1.10"},
		"autodiscover.example.org":  {"192.168.1.10"},
		"autodiscover.example.net":  {"198.51.100.10"},
		"autodiscover.example.com":  {"10.1.2.3"},
		"autodiscover.example.edu":  {"192.168.1.10"},
		"autodiscover.example.info": {"192.168.1.10"},
	}
	rule := &Rule{
		Public:   failing{public, []string{"autodiscover.example.info"}},
		Internal: internal,
		IsPublic: docPublic,
	}
	res, err := rule.Point(context.Background(), Candidates("mail.example.org",
		[]string{"example.org", "example.net", "example.com", "example.edu", "example.info"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Notes) != 0 {
		t.Errorf("notes %q", res.Notes)
	}
	v := verdicts(res.Names)
	want := []struct {
		name   string
		kept   bool
		view   View
		reason string
		differ bool
	}{
		{"mail.example.org", true, ViewPublic, "", true},
		{"autodiscover.example.org", true, ViewPublic, "", true},
		{"autodiscover.example.net", true, ViewPublic, "", false},
		{"autodiscover.example.com", false, ViewPublic, "10.1.2.3 is not a public address", false},
		{"autodiscover.example.edu", true, ViewPublic, "", true},
		// The public view is silent for this one: the internal view decides, against the server's
		// internal address, and an automatic renewal leaves it out.
		{"autodiscover.example.info", false, ViewInternal, "192.168.1.10 is not a public address", false},
	}
	for _, w := range want {
		n := v[w.name]
		if n.Kept != w.kept || n.View != w.view || !strings.Contains(n.Reason, w.reason) || n.Differ() != w.differ {
			t.Errorf("%s : %+v, attendu %+v", w.name, n, w)
		}
	}
	if k := res.Kept(); !slices.Equal(k, []string{"mail.example.org", "autodiscover.example.org", "autodiscover.example.net", "autodiscover.example.edu"}) {
		t.Errorf("gardés %v", k)
	}
	if a := res.Auto(); !slices.Equal(a, res.Kept()) {
		t.Errorf("automatique %v", a)
	}
}

// TestRulePublicSilent: a closed port 53 silences the public view; the internal view decides, the
// console says so, and an automatic renewal keeps the server's name alone.
func TestRulePublicSilent(t *testing.T) {
	internal := fakeResolver{
		"mail.example.org":         {"198.51.100.10"},
		"autodiscover.example.org": {"198.51.100.10"},
	}
	res, err := (&Rule{Public: silent{}, Internal: internal, IsPublic: docPublic, Local: true}).
		Point(context.Background(), Candidates("mail.example.org", []string{"example.org"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Notes, []string{NotePublicSilent, NoteLocal}) {
		t.Errorf("notes %q", res.Notes)
	}
	for _, n := range res.Names {
		if n.View != ViewInternal || n.Public.Asked && n.Name != "mail.example.org" {
			t.Errorf("%+v", n)
		}
	}
	if k := res.Kept(); len(k) != 2 {
		t.Errorf("gardés %v", k)
	}
	if a := res.Auto(); !slices.Equal(a, []string{"mail.example.org"}) {
		t.Errorf("automatique %v", a)
	}
}

// TestRuleServer: the server's name passes the same control, before any order.
func TestRuleServer(t *testing.T) {
	cands := Candidates("mail.example.org", []string{"example.org"}, nil)
	private := fakeResolver{"mail.example.org": {"192.168.1.10"}, "autodiscover.example.org": {"192.168.1.10"}}
	public := fakeResolver{"mail.example.org": {"198.51.100.10"}, "autodiscover.example.org": {"198.51.100.10"}}

	// In the public view, an address that is not public stops everything.
	_, err := (&Rule{Public: private, Internal: public, IsPublic: docPublic}).Point(context.Background(), cands)
	if !errors.Is(err, ErrServerNotPublic) || !strings.Contains(err.Error(), "192.168.1.10") {
		t.Errorf("%v, attendu ErrServerNotPublic", err)
	}
	// No address in the public view stops everything too, whatever the internal view holds.
	_, err = (&Rule{Public: fakeResolver{}, Internal: public, IsPublic: docPublic}).Point(context.Background(), cands)
	if !errors.Is(err, ErrServerName) {
		t.Errorf("%v, attendu ErrServerName", err)
	}
	// In the internal view alone, the console says it without concluding.
	res, err := (&Rule{Public: silent{}, Internal: private, IsPublic: docPublic}).Point(context.Background(), cands)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Notes) != 2 || !strings.Contains(res.Notes[1], "192.168.1.10 is not a public address of mail.example.org") {
		t.Errorf("notes %q", res.Notes)
	}
	if v := verdicts(res.Names)["autodiscover.example.org"]; v.Kept || !strings.Contains(v.Reason, "is not a public address") {
		t.Errorf("%+v", v)
	}
	if a := res.Auto(); !slices.Equal(a, []string{"mail.example.org"}) {
		t.Errorf("automatique %v", a)
	}
	// The public view answers for the server, the internal one does not; a candidate the public
	// view does not see has nothing to be compared with.
	res, err = (&Rule{
		Public:   failing{public, []string{"autodiscover.example.org"}},
		Internal: failing{public, []string{"mail.example.org"}},
		IsPublic: docPublic,
	}).Point(context.Background(), cands)
	if err != nil {
		t.Fatal(err)
	}
	if v := verdicts(res.Names)["autodiscover.example.org"]; v.Kept || v.View != ViewInternal || !strings.Contains(v.Reason, "for the server's name") {
		t.Errorf("%+v", v)
	}
	// The default table: documentation addresses are not public.
	_, err = (&Rule{Public: public, Internal: public}).Point(context.Background(), cands)
	if !errors.Is(err, ErrServerNotPublic) {
		t.Errorf("%v, attendu ErrServerNotPublic", err)
	}
}

// TestRuleDeadline: a slow view is bounded for the whole order; its names are left out, and the
// others are decided.
func TestRuleDeadline(t *testing.T) {
	r := fakeResolver{"mail.example.org": {"198.51.100.10"}}
	var domains []string
	for _, d := range []string{"a", "b", "c", "lent.d", "lent.e", "f"} {
		domains = append(domains, d+".example.org")
		r["autodiscover."+d+".example.org"] = []string{"198.51.100.10"}
		r["autoconfig."+d+".example.org"] = []string{"198.51.100.10"}
	}
	start := time.Now()
	res, err := (&Rule{Public: slow{r}, Internal: slow{r}, IsPublic: docPublic, Timeout: 200 * time.Millisecond}).
		Point(context.Background(), Candidates("mail.example.org", domains, nil))
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("%v pour la règle", d)
	}
	for _, n := range res.Names {
		late := strings.Contains(n.Name, "lent.")
		if n.Kept == late || late && n.Reason != "the DNS did not answer (public view: no answer in 200 ms; internal view: no answer in 200 ms)" {
			t.Errorf("%+v", n)
		}
	}
}

// TestRuleViewsApart: each view asks its names under its own deadline, the server's then the
// candidates, and never waits for the other. The production case first: the public view holds the
// server's name up to its deadline, while the internal one answers at once; the candidates do not
// exist. The rule lasts as long as the slower view, not as their sum.
func TestRuleViewsApart(t *testing.T) {
	names := Candidates("mail.example.org", []string{"example.org", "example.net"}, nil)
	t.Run("vue publique muette", func(t *testing.T) {
		internal := &counted{r: fakeResolver{"mail.example.org": {"198.51.100.10"}}}
		start := time.Now()
		res, err := (&Rule{Public: hangs{}, Internal: internal, IsPublic: docPublic, Timeout: 300 * time.Millisecond}).
			Point(context.Background(), names)
		if err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("%v pour la règle", d)
		}
		if !slices.Contains(res.Notes, NotePublicSilent) {
			t.Errorf("notes %q", res.Notes)
		}
		for _, n := range res.Names[1:] {
			if !internal.asked(n.Name) {
				t.Errorf("%s : jamais demandé à la vue interne", n.Name)
			}
			if n.Kept || n.View != ViewInternal || n.Reason != "the name does not exist in the DNS" || !n.Internal.Answered() {
				t.Errorf("%+v", n)
			}
		}
	})
	t.Run("vue interne muette", func(t *testing.T) {
		public := &counted{r: fakeResolver{"mail.example.org": {"198.51.100.10"}, "autodiscover.example.org": {"198.51.100.10"}}}
		start := time.Now()
		res, err := (&Rule{Public: public, Internal: hangs{}, IsPublic: docPublic, Timeout: 300 * time.Millisecond}).
			Point(context.Background(), names)
		if err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("%v pour la règle", d)
		}
		v := verdicts(res.Names)
		if n := v["mail.example.org"]; !n.Kept || n.View != ViewPublic {
			t.Errorf("%+v", n)
		}
		if n := v["autodiscover.example.org"]; !n.Kept || n.View != ViewPublic || !public.asked(n.Name) {
			t.Errorf("%+v", n)
		}
		if n := v["autodiscover.example.net"]; n.Kept || n.View != ViewPublic || n.Reason != "the name does not exist in the DNS" {
			t.Errorf("%+v", n)
		}
	})
}

// meeting: a view that, asked for name, says so, then waits until the other view says so too, under
// its context. The two views meet only when they are asked at the same time.
type meeting struct {
	r     fakeResolver
	name  string
	say   func()
	other <-chan struct{}
}

func (m meeting) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	if host == m.name {
		m.say()
		select {
		case <-m.other:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return m.r.LookupNetIP(ctx, network, host)
}

// TestRuleViewsTogether: the two views ask the server's name at the same time, without a clock: each
// waits for the other. One after the other, the first would hold the name up to its deadline, and the
// rule would last the sum of the views.
func TestRuleViewsTogether(t *testing.T) {
	public, internal := make(chan struct{}), make(chan struct{})
	var po, io sync.Once
	r := fakeResolver{"mail.example.org": {"198.51.100.10"}}
	res, err := (&Rule{
		Public:   meeting{r, "mail.example.org", func() { po.Do(func() { close(public) }) }, internal},
		Internal: meeting{r, "mail.example.org", func() { io.Do(func() { close(internal) }) }, public},
		IsPublic: docPublic, Timeout: 2 * time.Second,
	}).Point(context.Background(), Candidates("mail.example.org", nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if s := res.Names[0]; s.View != ViewPublic || s.Public.Err != nil || len(s.Public.Addrs) != 1 ||
		s.Internal.Err != nil || len(s.Internal.Addrs) != 1 {
		t.Errorf("%+v", s)
	}
	if len(res.Notes) != 0 {
		t.Errorf("notes %q", res.Notes)
	}
}

// TestRuleMissing: a name that does not exist is an answer of its view, never its silence.
func TestRuleMissing(t *testing.T) {
	internal := fakeResolver{"mail.example.org": {"198.51.100.10"}, "autodiscover.example.org": {"198.51.100.10"}}
	// The server's name absent from the public view: nothing can be ordered, even if the internal view
	// has it.
	_, err := (&Rule{Public: fakeResolver{}, Internal: internal, IsPublic: docPublic}).
		Point(context.Background(), Candidates("mail.example.org", nil, nil))
	if !errors.Is(err, ErrServerName) {
		t.Errorf("%v, attendu ErrServerName", err)
	}
	// A candidate absent from the public view, present in the internal one: the public view decides,
	// as Let's Encrypt.
	res, err := (&Rule{Public: fakeResolver{"mail.example.org": {"198.51.100.10"}}, Internal: internal, IsPublic: docPublic}).
		Point(context.Background(), Candidates("mail.example.org", []string{"example.org"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	n := verdicts(res.Names)["autodiscover.example.org"]
	if n.Kept || n.View != ViewPublic || n.Reason != "the name does not exist in the DNS" || n.Public.Err != nil || !n.Public.Answered() {
		t.Errorf("%+v", n)
	}
}

// TestRuleIterative: the rule over the public view in memory and an internal DNS that gives the
// server's private address, as behind a NAT.
func TestRuleIterative(t *testing.T) {
	f := world()
	internal := fakeResolver{
		"mail.example.org":         {"192.168.1.10"},
		"autodiscover.example.org": {"192.168.1.10"},
		"poison.example.org":       {"192.168.1.10"},
	}
	res, err := (&Rule{Public: newIterative(f), Internal: internal, IsPublic: docPublic}).
		Point(context.Background(), Candidates("mail.example.org", []string{"example.org"}, []string{"poison.example.org", "absent.example.org"}))
	if err != nil {
		t.Fatal(err)
	}
	v := verdicts(res.Names)
	if n := v["autodiscover.example.org"]; !n.Kept || n.View != ViewPublic || !n.Differ() {
		t.Errorf("%+v", n)
	}
	if n := v["poison.example.org"]; n.Kept || n.View != ViewPublic || n.Reason != "198.51.100.101 is not an address of mail.example.org" {
		t.Errorf("%+v", n)
	}
	if n := v["absent.example.org"]; n.Kept || n.View != ViewPublic || n.Reason != "the name does not exist in the DNS" || n.Public.Err != nil {
		t.Errorf("%+v", n)
	}
	if a := res.Auto(); !slices.Equal(a, []string{"mail.example.org", "autodiscover.example.org"}) {
		t.Errorf("automatique %v", a)
	}
}

// TestRuleInternalLastServer: the internal view has no bound per name, NameTimeout being the public
// view's. Its third server answers in the first round, behind two that never do, for A and for AAAA:
// the server's name and a candidate are kept, by that view.
func TestRuleInternalLastServer(t *testing.T) {
	ns3 := netip.MustParseAddrPort("198.51.100.253:53")
	f := &fakeNet{servers: map[netip.AddrPort]*fakeServer{ns3: {records: zoneRecords()}}}
	held := func(ctx context.Context, network string, server netip.AddrPort, query []byte) ([]byte, error) {
		if server != ns3 {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return f.exchange(ctx, network, server, query)
	}
	internal := &DNS{Servers: []netip.AddrPort{ns1, ns2, ns3}, Exchange: held, Timeout: 40 * time.Millisecond}
	start := time.Now()
	res, err := (&Rule{Internal: internal, IsPublic: docPublic, Timeout: 5 * time.Second, NameTimeout: 50 * time.Millisecond}).
		Point(context.Background(), Candidates("mail.example.org", []string{"example.org"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 160*time.Millisecond {
		t.Errorf("%v : les serveurs muets n'ont pas tenu leur délai", d)
	}
	for _, n := range res.Names {
		if !n.Kept || n.View != ViewInternal || len(n.Internal.Addrs) != 3 {
			t.Errorf("%+v", n)
		}
	}
}
