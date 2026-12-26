// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeResolver answers from a map; a name it does not hold is not found, and one under "panne."
// fails.
type fakeResolver map[string][]string

func (f fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if strings.Contains(host, "panne.") {
		return nil, &net.DNSError{Err: "server misbehaving", Name: host, IsTemporary: true}
	}
	v, ok := f[host]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	var out []netip.Addr
	for _, s := range v {
		out = append(out, netip.MustParseAddr(s))
	}
	return out, nil
}

// docRanges are the documentation ranges, the only ones the tests use; docPublic takes them as
// public.
var docRanges = []netip.Prefix{
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("3fff::/20"),
}

func docPublic(a netip.Addr) bool {
	for _, p := range docRanges {
		if p.Contains(a.Unmap()) {
			return true
		}
	}
	return PublicAddr(a)
}

// internalRule is the rule with the internal view alone.
func internalRule(r Resolver) *Rule { return &Rule{Internal: r, IsPublic: docPublic} }

func TestPoint(t *testing.T) {
	r := fakeResolver{
		"mail.example.org":         {"192.0.2.10", "2001:db8::10"},
		"autodiscover.example.org": {"192.0.2.10"},
		"autodiscover.example.net": {"192.0.2.10", "2001:db8::10"},
		"autodiscover.example.com": {"192.0.2.99"},
		"autodiscover.example.edu": {"192.0.2.10", "2001:db8::99"},
		"autoconfig.example.org":   {"192.0.2.10"},
		"autoconfig.example.net":   {"192.0.2.99"},
		"webmail.example.org":      {"::ffff:192.0.2.10"},
	}
	cands := Candidates("mail.example.org",
		[]string{"example.org", "example.net", "example.com", "example.edu", "example.info", "panne.example"},
		[]string{"Webmail.Example.Org.", "*.example.org", "mail.example.org"})
	res, err := internalRule(r).Point(context.Background(), cands)
	if err != nil {
		t.Fatal(err)
	}
	got := res.Names
	want := map[string]string{ // name → "" when kept, else a piece of the reason
		"mail.example.org":           "",
		"autodiscover.example.org":   "",
		"autodiscover.example.net":   "",
		"autodiscover.example.com":   "192.0.2.99 is not an address",
		"autodiscover.example.edu":   "2001:db8::99 is not an address",
		"autodiscover.example.info":  "the name does not exist in the DNS",
		"autodiscover.panne.example": "the DNS did not answer",
		"autoconfig.example.org":     "",
		"autoconfig.example.net":     "192.0.2.99 is not an address",
		"autoconfig.example.com":     "the name does not exist in the DNS",
		"autoconfig.example.edu":     "the name does not exist in the DNS",
		"autoconfig.example.info":    "the name does not exist in the DNS",
		"autoconfig.panne.example":   "the DNS did not answer",
		"webmail.example.org":        "",
		"*.example.org":              "without a wildcard",
	}
	if len(got) != len(want) {
		t.Fatalf("%d candidats, attendu %d : %+v", len(got), len(want), got)
	}
	if got[0].Name != "mail.example.org" || !got[0].Kept {
		t.Fatalf("le nom du serveur n'est pas le premier : %+v", got[0])
	}
	for _, n := range got {
		w, ok := want[n.Name]
		switch {
		case !ok:
			t.Errorf("candidat inattendu %q", n.Name)
		case w == "" && !n.Kept:
			t.Errorf("%s écarté : %s", n.Name, n.Reason)
		case w != "" && (n.Kept || !strings.Contains(n.Reason, w)):
			t.Errorf("%s : gardé %v, raison %q, attendu %q", n.Name, n.Kept, n.Reason, w)
		}
	}
	if k := Kept(got); k[0] != "mail.example.org" || len(k) != 5 {
		t.Errorf("gardés %v", k)
	}
	if _, err := internalRule(r).Point(context.Background(), Candidates("absent.example.org", nil, nil)); !errors.Is(err, ErrServerName) {
		t.Errorf("%v, attendu ErrServerName", err)
	}
	if _, err := internalRule(r).Point(context.Background(), Candidates("mail.panne.example", nil, nil)); !errors.Is(err, ErrServerDNS) {
		t.Errorf("%v, attendu ErrServerDNS", err)
	}
}

func TestPointBound(t *testing.T) {
	r := fakeResolver{"mail.example.org": {"192.0.2.10"}}
	var domains []string
	for i := range 120 {
		d := fmt.Sprintf("d%d.example.org", i)
		domains = append(domains, d)
		r["autodiscover."+d] = []string{"192.0.2.10"}
		r["autoconfig."+d] = []string{"192.0.2.10"}
	}
	res, err := internalRule(r).Point(context.Background(), Candidates("mail.example.org", domains, nil))
	if err != nil {
		t.Fatal(err)
	}
	got := res.Names
	if k := Kept(got); len(k) != 100 {
		t.Fatalf("%d noms gardés, attendu 100", len(k))
	}
	if last := got[len(got)-1]; last.Kept || !strings.Contains(last.Reason, "beyond 100") {
		t.Fatalf("%+v", last)
	}
}

func TestChallenges(t *testing.T) {
	c := NewChallenges()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return now }
	tok := strings.Repeat("A", 43)
	if !c.Put(tok, tok+".empreinte", []string{"mail.example.org", "Autodiscover.Example.org"}, time.Minute) {
		t.Fatal("Put refusé")
	}
	if c.Put("a/b", "x", []string{"mail.example.org"}, time.Minute) || c.Put("court", "x", nil, time.Minute) {
		t.Fatal("un jeton mal formé est accepté")
	}
	get := func(method, target, host string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		req.Host = host
		w := httptest.NewRecorder()
		c.ServeHTTP(w, req)
		return w
	}
	path := ChallengePrefix + tok
	if w := get("GET", path, "mail.example.org"); w.Code != 200 || w.Body.String() != tok+".empreinte" {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
	if w := get("GET", path, "autodiscover.example.org:80"); w.Code != 200 {
		t.Fatalf("Host avec port, en majuscules : %d", w.Code)
	}
	if w := get("GET", path+"?zminitmode=http", "mail.example.org"); w.Code != 200 || w.Body.String() != tok+".empreinte" {
		t.Fatalf("après la redirection du mode mixed : %d", w.Code)
	}
	cases := []struct {
		method, target, host string
		code                 int
	}{
		{"GET", path, "autre.example.org", 404},
		{"GET", ChallengePrefix + strings.Repeat("B", 43), "mail.example.org", 404},
		{"GET", "/autre/" + tok, "mail.example.org", 404},
		{"POST", path, "mail.example.org", 405},
		{"HEAD", path, "mail.example.org", 405},
	}
	for _, k := range cases {
		if w := get(k.method, k.target, k.host); w.Code != k.code {
			t.Errorf("%s %s Host %s : %d, attendu %d", k.method, k.target, k.host, w.Code, k.code)
		}
	}
	now = now.Add(time.Minute)
	if w := get("GET", path, "mail.example.org"); w.Code != 404 {
		t.Fatalf("après son délai : %d", w.Code)
	}
	c.Put(tok, "v", []string{"mail.example.org"}, time.Minute)
	c.Remove(tok)
	if w := get("GET", path, "mail.example.org"); w.Code != 404 {
		t.Fatalf("après Remove : %d", w.Code)
	}
}

func TestChallengesRate(t *testing.T) {
	c := NewChallenges()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return now }
	tok := strings.Repeat("C", 43)
	c.Put(tok, "v", []string{"mail.example.org"}, time.Hour)
	codes := map[int]int{}
	for range maxChallengeRate + 6 {
		req := httptest.NewRequest("GET", ChallengePrefix+tok, nil)
		req.Host = "mail.example.org"
		w := httptest.NewRecorder()
		c.ServeHTTP(w, req)
		codes[w.Code]++
	}
	if codes[200] != maxChallengeRate || codes[429] != 6 {
		t.Fatalf("%v", codes)
	}
	now = now.Add(time.Second)
	req := httptest.NewRequest("GET", ChallengePrefix+tok, nil)
	req.Host = "mail.example.org"
	w := httptest.NewRecorder()
	c.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("la seconde suivante : %d", w.Code)
	}
}

func TestDestinations(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ailleurs" {
			http.Redirect(w, r, "http://192.0.2.1/", http.StatusFound)
			return
		}
		w.Write([]byte("ok"))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	allowed := Destinations{Hosts: map[string][]int{"127.0.0.1": {port}}, Loopback: true}

	resp, err := allowed.Client(5 * time.Second).Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	resp, err = allowed.Client(5 * time.Second).Get(srv.URL + "/ailleurs")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("redirection suivie : %d", resp.StatusCode)
	}
	refused := map[string]Destinations{
		"boucle locale non permise": {Hosts: map[string][]int{"127.0.0.1": {port}}},
		"autre port":                {Hosts: map[string][]int{"127.0.0.1": {port + 1}}, Loopback: true},
		"autre hôte":                {Hosts: map[string][]int{"localhost": {port}}, Loopback: true},
		"hors des adresses":         {Hosts: map[string][]int{"127.0.0.1": {port}}, Loopback: true, Addrs: []netip.Addr{netip.MustParseAddr("192.0.2.10")}},
	}
	for what, d := range refused {
		resp, err := d.Client(5 * time.Second).Get(srv.URL + "/")
		if err == nil {
			resp.Body.Close()
		}
		if !errors.Is(err, ErrDestination) {
			t.Errorf("%s : %v, attendu ErrDestination", what, err)
		}
	}
	for _, a := range []string{"169.254.169.254", "fe80::1", "0.0.0.0", "::", "224.0.0.1"} {
		if (Destinations{Loopback: true}).allowsAddr(netip.MustParseAddr(a)) {
			t.Errorf("%s permise", a)
		}
	}
	if !(Destinations{}).allowsAddr(netip.MustParseAddr("10.0.0.53")) {
		t.Error("une adresse privée est refusée : le DNS et un annuaire d'essai peuvent y être")
	}
}

func TestDirectoryDestinations(t *testing.T) {
	ok := map[string]struct {
		host     string
		port     int
		loopback bool
	}{
		"https://acme-staging-v02.api.letsencrypt.org/directory": {"acme-staging-v02.api.letsencrypt.org", 443, false},
		"https://ACME.example.org:14000/dir":                     {"acme.example.org", 14000, false},
		"https://127.0.0.1:14000/dir":                            {"127.0.0.1", 14000, true},
		"https://localhost:14000/dir":                            {"localhost", 14000, true},
		"https://[::1]:14000/dir":                                {"::1", 14000, true},
	}
	for dir, w := range ok {
		d, err := DirectoryDestinations(dir)
		if err != nil {
			t.Errorf("%s : %v", dir, err)
			continue
		}
		if !d.allowsHost(w.host, w.port) || len(d.Hosts) != 1 || d.Loopback != w.loopback {
			t.Errorf("%s : %+v", dir, d)
		}
	}
	for _, dir := range []string{"http://acme.example.org/dir", "https://u:p@acme.example.org/dir", "https:///dir", "https://acme.example.org:0/dir", "://"} {
		if _, err := DirectoryDestinations(dir); err == nil {
			t.Errorf("%s accepté", dir)
		}
	}
}

// The candidates of a domain are its autodiscover name and its autoconfig name (the address Thunderbird asks first, which must have a
// valid certificate for that name): each by the same rule, so a name that does not point to the server is left out with its reason, and one
// that does is kept.
func TestCandidatesAutoconfig(t *testing.T) {
	c := Candidates("mail.example.org", []string{"example.org", "example.net."}, []string{"Autoconfig.Example.Org"})
	var names []string
	for _, n := range c {
		names = append(names, n.Name)
	}
	want := []string{"mail.example.org", "autodiscover.example.org", "autodiscover.example.net", "autoconfig.example.org", "autoconfig.example.net"}
	if !slices.Equal(names, want) {
		t.Fatalf("candidats %v, attendu %v (un nom saisi garde sa place de nom saisi, avant les autoconfig, et n'est pas répété)", names, want)
	}
	r := fakeResolver{
		"mail.example.org":         {"192.0.2.10"},
		"autodiscover.example.org": {"192.0.2.10"},
		"autoconfig.example.org":   {"192.0.2.10"},
		"autoconfig.example.net":   {"192.0.2.99"},
	}
	res, err := internalRule(r).Point(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if k := Kept(res.Names); !slices.Equal(k, []string{"mail.example.org", "autodiscover.example.org", "autoconfig.example.org"}) {
		t.Errorf("gardés %v", k)
	}
	if v := verdicts(res.Names)["autoconfig.example.net"]; v.Kept || !strings.Contains(v.Reason, "192.0.2.99 is not an address") {
		t.Errorf("%+v", v)
	}
}

// The order of the candidates decides who passes the bounds the names share. 60 domains whose two names point, and a name typed that points: the
// certificate carried 62 names; the 100 are the server's, the 60 autodiscover names, the name typed, and the autoconfig names that fit (38); the
// 22 last go out with « beyond 100 », and no name that a phone depends on goes out for them.
func TestAutoconfigNamesTakeTheRoomThatIsLeft(t *testing.T) {
	r := fakeResolver{"mail.example.org": {"192.0.2.10"}, "typed.example.org": {"192.0.2.10"}}
	var domains []string
	for i := range 60 {
		d := fmt.Sprintf("d%d.example.org", i)
		domains = append(domains, d)
		r["autodiscover."+d] = []string{"192.0.2.10"}
		r["autoconfig."+d] = []string{"192.0.2.10"}
	}
	res, err := internalRule(r).Point(context.Background(), Candidates("mail.example.org", domains, []string{"typed.example.org"}))
	if err != nil {
		t.Fatal(err)
	}
	kept := Kept(res.Names)
	if len(kept) != 100 {
		t.Fatalf("%d noms gardés, attendu 100", len(kept))
	}
	count := func(prefix string) (n int) {
		for _, k := range kept {
			if strings.HasPrefix(k, prefix) {
				n++
			}
		}
		return n
	}
	if count("autodiscover.") != 60 || !slices.Contains(kept, "typed.example.org") || count("autoconfig.") != 38 {
		t.Errorf("autodiscover %d, saisi %v, autoconfig %d", count("autodiscover."), slices.Contains(kept, "typed.example.org"), count("autoconfig."))
	}
	out := 0
	for _, n := range res.Names {
		if !n.Kept && strings.HasPrefix(n.Name, "autoconfig.") && strings.Contains(n.Reason, "beyond 100") {
			out++
		}
	}
	if out != 22 {
		t.Errorf("%d autoconfig écartés par la borne, attendu 22", out)
	}
}
