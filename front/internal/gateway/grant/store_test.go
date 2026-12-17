// SPDX-License-Identifier: AGPL-3.0-or-later

package grant

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/perimeter"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

var start = time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

// testStore opens a store in a new directory, on a clock of its own, with the door open for
// a@example.org.
func testStore(t *testing.T) (*Store, *clock) {
	t.Helper()
	s, err := Open(privateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	c := &clock{t: start}
	s.now = c.now
	if err := s.openFor("acc-a", "a@example.org"); err != nil {
		t.Fatal(err)
	}
	return s, c
}

// privateDir is a new directory closed to the group and to others, as the store wants it.
func privateDir(t testing.TB) string {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func testTerms() Terms {
	return Terms{Account: "acc-a", Address: "A@Example.ORG", Name: "Outil de flux",
		Scopes: []tools.Scope{tools.ScopeSearch}, Caps: DefaultCaps}
}

const asp = "abcdefghijklmnop" // a Zimbra application password: 16 letters

func create(t *testing.T, s *Store, terms Terms) (Token, *Grant) {
	t.Helper()
	tok, g, err := s.Create(terms, []byte(asp), Span(DefaultLifetime))
	if err != nil {
		t.Fatal(err)
	}
	return tok, g
}

var anywhere = netip.MustParseAddr("198.51.100.20")

// assertNoSecret reads every file of the store and looks for the token, its secret and the
// application password, plain and in base64.
func assertNoSecret(t *testing.T, s *Store, tok Token, password string) {
	t.Helper()
	needles := []string{tok.Reveal(), secretEncoding.EncodeToString(tok.secret),
		base64.StdEncoding.EncodeToString(tok.secret), string(tok.secret), password,
		base64.StdEncoding.EncodeToString([]byte(password))}
	files := 0
	filepath.WalkDir(s.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		files++
		raw, _ := os.ReadFile(path)
		for _, n := range needles {
			if bytes.Contains(raw, []byte(n)) {
				t.Errorf("%s holds a secret (%d bytes)", path, len(n))
			}
		}
		return nil
	})
	if files == 0 {
		t.Fatal("no file read")
	}
}

func TestCreateThenCheck(t *testing.T) {
	s, _ := testStore(t)
	terms := testTerms()
	terms.Scopes = []tools.Scope{tools.ScopeRead, tools.ScopeSearch, tools.ScopeRead}
	password := []byte(asp)
	tok, g, err := s.Create(terms, password, Span(DefaultLifetime))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(password, make([]byte, len(asp))) {
		t.Fatal("the application password is not cleared")
	}
	if g.ID != tok.ID || g.Address != "a@example.org" || !slices.Equal(g.Scopes, []tools.Scope{tools.ScopeRead, tools.ScopeSearch}) ||
		!g.Created.Equal(start) || !g.Expires.Equal(start.Add(DefaultLifetime)) || g.Dead != "" || !g.LastUsed.IsZero() {
		t.Fatalf("grant %+v", g)
	}
	if g.AppPasswordName() != "MCP — Outil de flux" {
		t.Fatalf("application password name %q", g.AppPasswordName())
	}
	info, err := os.Stat(s.path(g.ID))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("grant file %v %v", info, err)
	}
	got, back, err := s.Check(tok.Reveal(), anywhere)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != g.ID || got.Address != g.Address || !slices.Equal(got.Scopes, g.Scopes) || back.ID != tok.ID {
		t.Fatalf("checked %+v", got)
	}
	p, err := s.Password(got, back)
	if err != nil || string(p) != asp {
		t.Fatalf("password %q, %v", p, err)
	}
	assertNoSecret(t, s, tok, asp)
	// A stolen store: the identifier and the digest, without the secret, unseal nothing.
	if _, err := got.unseal(Token{ID: g.ID, secret: bytes.Repeat([]byte{1}, 32)}); err == nil {
		t.Fatal("unsealed without the secret")
	}
}

// Dates are written in UTC, to the second, whatever the clock gives.
func TestDatesAreUTCSeconds(t *testing.T) {
	s, c := testStore(t)
	paris := time.FixedZone("Paris", 3600)
	c.t = start.Add(1500 * time.Millisecond).In(paris)
	tok, g := create(t, s, testTerms())
	want := start.Add(time.Second)
	if g.Created.Location() != time.UTC || !g.Created.Equal(want) || !g.Expires.Equal(want.Add(DefaultLifetime)) {
		t.Fatalf("created %v, ends %v", g.Created, g.Expires)
	}
	c.t = start.Add(2*time.Minute + 700*time.Millisecond).In(paris)
	if err := s.Touch(g.ID, anywhere); err != nil {
		t.Fatal(err)
	}
	r, _ := s.load(g.ID)
	if r.LastUsed.Location() != time.UTC || !r.LastUsed.Equal(start.Add(2*time.Minute)) {
		t.Fatalf("last used %v", r.LastUsed)
	}
	raw, _ := os.ReadFile(s.path(g.ID))
	if !strings.Contains(string(raw), `"2026-11-14T10:00:01Z"`) || strings.Contains(string(raw), "+01:00") {
		t.Fatalf("file %s", raw)
	}
	checkAccepted(t, s, tok.Reveal(), anywhere)
}

func TestEachGrantSealsApart(t *testing.T) {
	s, _ := testStore(t)
	_, g1 := create(t, s, testTerms())
	other := testTerms()
	other.Name = "Autre"
	_, g2 := create(t, s, other)
	if bytes.Equal(g1.sealed, g2.sealed) || bytes.Equal(g1.sealed[:nonceSize], g2.sealed[:nonceSize]) || bytes.Equal(g1.sum, g2.sum) {
		t.Fatal("two grants share a seal, a nonce or a digest")
	}
}

func refusedFor(t *testing.T, err error, want Reason, id string) {
	t.Helper()
	var r *Refusal
	if !errors.As(err, &r) || !errors.Is(err, ErrRefused) || r.Reason != want || r.ID != id {
		t.Fatalf("expected the refusal %q of %q, got %v (%+v)", want, id, err, r)
	}
	if !strings.Contains(err.Error(), string(want)) {
		t.Fatalf("message %q", err)
	}
}

func checkRefused(t *testing.T, s *Store, presented string, from netip.Addr, want Reason, id string) {
	t.Helper()
	g, tok, err := s.Check(presented, from)
	if g != nil || tok.ID != "" || tok.secret != nil {
		t.Fatalf("a refusal gave a grant or a token: %+v %v", g, tok)
	}
	refusedFor(t, err, want, id)
}

// checkUnreadable is a call refused for the store's state, not for a reason of the grant's: an error
// that is no refusal, which forgets nothing.
func checkUnreadable(t *testing.T, s *Store, presented string, from netip.Addr) {
	t.Helper()
	g, tok, err := s.Check(presented, from)
	if g != nil || tok.ID != "" || tok.secret != nil {
		t.Fatalf("an error gave a grant or a token: %+v %v", g, tok)
	}
	var r *Refusal
	if !errors.Is(err, ErrCorrupt) || errors.As(err, &r) {
		t.Fatalf("%v, want an error of a corrupt file, and no refusal", err)
	}
}

func checkAccepted(t *testing.T, s *Store, presented string, from netip.Addr) *Grant {
	t.Helper()
	g, _, err := s.Check(presented, from)
	if err != nil {
		t.Fatalf("witness refused: %v", err)
	}
	return g
}

func TestCheckRefusesEachCause(t *testing.T) {
	s, c := testStore(t)
	tok, g := create(t, s, testTerms())
	good := tok.Reveal()

	checkRefused(t, s, "", anywhere, ReasonMalformed, "")
	checkRefused(t, s, good[:len(good)-1], anywhere, ReasonMalformed, "")
	unknown := NewToken()
	checkRefused(t, s, unknown.Reveal(), anywhere, ReasonUnknown, unknown.ID)

	other := NewToken()
	wrong := Token{ID: tok.ID, secret: other.secret}
	checkRefused(t, s, wrong.Reveal(), anywhere, ReasonSecret, g.ID)
	p, err := s.Password(g, wrong)
	if p != nil {
		t.Fatal("password with a wrong secret")
	}
	refusedFor(t, err, ReasonTampered, g.ID)
	p, err = s.Password(g, other)
	if p != nil {
		t.Fatal("password with another token")
	}
	refusedFor(t, err, ReasonSecret, g.ID)

	// The end date, to the second.
	c.t = g.Expires.Add(-time.Second)
	checkAccepted(t, s, good, anywhere)
	c.t = g.Expires
	checkRefused(t, s, good, anywhere, ReasonExpired, g.ID)
	c.t = start

	// The door, read at each call. A closure revokes the grants it closes as well
	// (TestClosureRevokes): here, the door alone refuses what it does not open, whoever wrote it.
	checkAccepted(t, s, good, anywhere)
	open, err := os.ReadFile(s.doorPath())
	if err != nil {
		t.Fatal(err)
	}
	const domain = `"domains":[{"name":"example.org","max_days":365}]`
	active := Activation{Account: Account{ID: "acc-a", Address: "a@example.org"}, Grants: []string{g.ID}}
	type door struct {
		file   string
		active []Activation
	}
	for why, d := range map[string]door{
		"its domain closed": {`{"version":2}`, []Activation{active}},
		"not active":        {`{"version":2,` + domain + `}`, nil},
		"active under another identifier": {`{"version":2,` + domain + `}`,
			[]Activation{{Account: Account{ID: "acc-b", Address: "a@example.org"}, Grants: []string{g.ID}}}},
		"closed by its identifier": {`{"version":2,` + domain + `,"closed_by_id":[{"id":"acc-a","address":"a@example.org"}]}`,
			[]Activation{active}},
		"closed by its address": {`{"version":2,` + domain + `,"closed":["a@example.org"]}`, []Activation{active}},
		// A door of the first format has no activation: a file left under activations/ is not read.
		"opened alone by the first format": {`{"accounts_by_id":[{"id":"acc-a","address":"a@example.org"}]}`, []Activation{active}},
		"a door that cannot be read":       {`{`, []Activation{active}},
	} {
		t.Run(why, func(t *testing.T) {
			putDoor(t, s, d.file, d.active...)
			if why == "a door that cannot be read" {
				checkUnreadable(t, s, good, anywhere)
				return
			}
			checkRefused(t, s, good, anywhere, ReasonDoor, g.ID)
		})
	}
	t.Run("its activation cannot be read", func(t *testing.T) {
		putDoor(t, s, string(open))
		if err := os.WriteFile(filepath.Join(s.dir, activationFile("acc-a")), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		checkUnreadable(t, s, good, anywhere)
	})
	putDoor(t, s, string(open), active)
	os.Remove(s.doorPath())
	checkRefused(t, s, good, anywhere, ReasonDoor, g.ID) // nothing is open without a door
	putDoor(t, s, string(open), active)
	checkAccepted(t, s, good, anywhere)

	// Dead, once the mailbox server refused it.
	checkAccepted(t, s, good, anywhere)
	if err := s.MarkDead(g.ID, "account.AUTH_FAILED"); err != nil {
		t.Fatal(err)
	}
	checkRefused(t, s, good, anywhere, ReasonDead, g.ID)
}

func TestCheckAllowedNetwork(t *testing.T) {
	s, _ := testStore(t)
	terms := testTerms()
	terms.AllowedFrom = "192.0.2.77/24"
	tok, g := create(t, s, terms)
	if g.AllowedFrom != "192.0.2.0/24" {
		t.Fatalf("allowed %q", g.AllowedFrom)
	}
	for _, ok := range []string{"192.0.2.7", "192.0.2.255", "::ffff:192.0.2.9"} {
		checkAccepted(t, s, tok.Reveal(), netip.MustParseAddr(ok))
	}
	for _, no := range []string{"192.0.3.1", "198.51.100.20", "2001:db8::1", "::ffff:192.0.3.1"} {
		checkRefused(t, s, tok.Reveal(), netip.MustParseAddr(no), ReasonAddress, g.ID)
	}
	checkRefused(t, s, tok.Reveal(), netip.Addr{}, ReasonAddress, g.ID)

	terms.Name, terms.AllowedFrom = "Une adresse", "2001:db8::5"
	tok6, g6 := create(t, s, terms)
	if g6.AllowedFrom != "2001:db8::5/128" {
		t.Fatalf("allowed %q", g6.AllowedFrom)
	}
	checkAccepted(t, s, tok6.Reveal(), netip.MustParseAddr("2001:db8::5"))
	checkRefused(t, s, tok6.Reveal(), netip.MustParseAddr("2001:db8::6"), ReasonAddress, g6.ID)
	// Without an allowed network, any address, even none.
	terms.Name, terms.AllowedFrom = "Partout", ""
	tokAny, _ := create(t, s, terms)
	checkAccepted(t, s, tokAny.Reveal(), netip.Addr{})
}

func TestParseAllowed(t *testing.T) {
	cases := map[string]string{
		"192.0.2.7":            "192.0.2.7/32",
		"192.0.2.7/24":         "192.0.2.0/24",
		"::ffff:192.0.2.7":     "192.0.2.7/32",
		"::ffff:192.0.2.7/120": "192.0.2.0/24",
		"2001:db8::1/48":       "2001:db8::/48",
		"0.0.0.0/0":            "0.0.0.0/0",
	}
	for in, want := range cases {
		p, err := ParseAllowed(in)
		if err != nil || p.String() != want {
			t.Errorf("%s: %v %v, expected %s", in, p, err, want)
		}
	}
	for _, bad := range []string{"", "x", "192.0.2.7/33", "fe80::1%eth0", "fe80::1%eth0/64", "::ffff:192.0.2.7/90", "192.0.2.7 "} {
		if _, err := ParseAllowed(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q accepted: %v", bad, err)
		}
	}
}

// editFile rewrites a grant's file through change, keeping the order of every field.
func editFile(t *testing.T, s *Store, id string, change func(f *file, terms *Terms)) {
	t.Helper()
	raw, err := os.ReadFile(s.path(id))
	if err != nil {
		t.Fatal(err)
	}
	var f file
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	var terms Terms
	if err := json.Unmarshal(f.Terms, &terms); err != nil {
		t.Fatal(err)
	}
	change(&f, &terms)
	if f.Terms, err = json.Marshal(terms); err != nil {
		t.Fatal(err)
	}
	out, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.path(id), out, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A file edited by hand to widen the grant no longer unseals: every term is bound to the seal.
func TestEditedTermsAreRefused(t *testing.T) {
	s, _ := testStore(t)
	if err := s.openFor("acc-b", "b@example.org"); err != nil {
		t.Fatal(err)
	}
	base := testTerms()
	base.Perimeter = perimeter.Perimeter{Folders: []string{"2"}, Exclude: []string{"257"}, Window: time.Hour, TagID: "64",
		Since: start.Add(-time.Hour)}
	base.AllowedFrom = "198.51.100.0/24"
	edits := map[string]func(*Terms){
		"scope added":       func(t *Terms) { t.Scopes = []tools.Scope{tools.ScopeRead, tools.ScopeSearch} },
		"folders widened":   func(t *Terms) { t.Perimeter.Folders = nil },
		"exclusion dropped": func(t *Terms) { t.Perimeter.Exclude = nil },
		"window dropped":    func(t *Terms) { t.Perimeter.Window = 0 },
		"since dropped":     func(t *Terms) { t.Perimeter.Since = time.Time{} },
		"label dropped":     func(t *Terms) { t.Perimeter.TagID = "" },
		"network dropped":   func(t *Terms) { t.AllowedFrom = "" },
		"caps raised":       func(t *Terms) { t.Caps.PerMinute = 600 },
		"bytes raised":      func(t *Terms) { t.Caps.BytesPerDay = 500_000_000 },
		"other account":     func(t *Terms) { t.Account = "acc-b" },
		"other address":     func(t *Terms) { t.Address = "b@example.org" },
		"other name":        func(t *Terms) { t.Name = "Autre nom" },
		"other creation":    func(t *Terms) { t.Created = t.Created.Add(-time.Hour) },
	}
	n := 0
	for what, edit := range edits {
		base.Name = "Grant " + strconv.Itoa(n)
		n++
		tok, g := create(t, s, base)
		// Witness: rewritten without a change, indented otherwise, the grant still serves.
		editFile(t, s, g.ID, func(*file, *Terms) {})
		checkAccepted(t, s, tok.Reveal(), anywhere)
		editFile(t, s, g.ID, func(_ *file, terms *Terms) { edit(terms) })
		g2, _, err := s.Check(tok.Reveal(), anywhere)
		if g2 != nil {
			t.Fatalf("%s: accepted", what)
		}
		refusedFor(t, err, ReasonTampered, g.ID)
		if _, err := s.Password(g, tok); err != nil {
			t.Fatalf("%s: the grant read before the edit should still unseal: %v", what, err)
		}
		if g3, err := s.load(g.ID); err != nil {
			t.Fatalf("%s: %v", what, err)
		} else if _, err := s.Password(g3, tok); !errors.Is(err, ErrRefused) {
			t.Fatalf("%s: the edited grant unsealed: %v", what, err)
		}
	}
}

// Replacing the digest with that of a secret of one's own passes the digest, not the seal.
func TestReplacedDigestIsRefused(t *testing.T) {
	s, _ := testStore(t)
	tok, g := create(t, s, testTerms())
	mine := Token{ID: tok.ID, secret: NewToken().secret}
	sum := mine.sum()
	editFile(t, s, g.ID, func(f *file, _ *Terms) { f.Sum = sum[:] })
	checkRefused(t, s, mine.Reveal(), anywhere, ReasonTampered, g.ID)
	checkRefused(t, s, tok.Reveal(), anywhere, ReasonSecret, g.ID)
}

// The end date, the last use and the death are not bound: they change without the secret
// (renewal, use, a refusal of the mailbox server). An edited end date is accepted: write access
// to the store can lengthen a grant, never widen it.
func TestUnboundFields(t *testing.T) {
	s, c := testStore(t)
	tok, g := create(t, s, testTerms())
	editFile(t, s, g.ID, func(f *file, _ *Terms) { f.Expires = f.Expires.Add(MaxLifetime) })
	c.t = g.Expires.Add(time.Hour)
	checkAccepted(t, s, tok.Reveal(), anywhere)
}

func TestCheckStoreErrorsAreNotRefusals(t *testing.T) {
	s, _ := testStore(t)
	tok, g := create(t, s, testTerms())
	os.WriteFile(s.path(g.ID), []byte(`{"version":1}`), 0o600)
	_, _, err := s.Check(tok.Reveal(), anywhere)
	if err == nil || errors.Is(err, ErrRefused) || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("a corrupt file: %v", err)
	}
	os.WriteFile(s.path(g.ID), bytes.Repeat([]byte(" "), maxFile+1), 0o600)
	if _, _, err := s.Check(tok.Reveal(), anywhere); !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrRefused) ||
		!strings.Contains(err.Error(), "larger than") {
		t.Fatalf("an oversized file: %v", err)
	}
	if _, err := s.readSmall(grantFile(g.ID)); err == nil {
		t.Fatal("an oversized file read")
	}
	os.WriteFile(s.path(g.ID), append(bytes.Repeat([]byte(" "), maxFile-2), '{', '}'), 0o600)
	if raw, err := s.readSmall(grantFile(g.ID)); err != nil || len(raw) != maxFile {
		t.Fatalf("a file at the limit: %v", err)
	}
	os.Remove(s.path(g.ID))
	os.Mkdir(s.path(g.ID), 0o700)
	if _, _, err := s.Check(tok.Reveal(), anywhere); err == nil || errors.Is(err, ErrRefused) {
		t.Fatalf("a directory: %v", err)
	}
}

func TestDecodeIsStrict(t *testing.T) {
	s, _ := testStore(t)
	tok, g := create(t, s, testTerms())
	good, _ := os.ReadFile(s.path(g.ID))
	if _, err := decode(g.ID, good); err != nil {
		t.Fatalf("witness: %v", err)
	}
	var f file
	json.Unmarshal(good, &f)
	enc := func(change func(*file)) []byte {
		c := f
		change(&c)
		out, _ := json.Marshal(c)
		return out
	}
	other := NewToken().ID
	cases := map[string][]byte{
		"unknown field":   []byte(strings.Replace(string(good), `"version"`, `"secret": "x", "version"`, 1)),
		"unknown term":    []byte(strings.Replace(string(good), `"account"`, `"admin": true, "account"`, 1)),
		"trailing data":   append(slices.Clone(good), []byte(` {}`)...),
		"version 3":       enc(func(f *file) { f.Version = 3 }),
		"version 0":       enc(func(f *file) { f.Version = 0 }),
		"other id":        enc(func(f *file) { f.ID = other }),
		"short digest":    enc(func(f *file) { f.Sum = f.Sum[:31] }),
		"long digest":     enc(func(f *file) { f.Sum = append(slices.Clone(f.Sum), 0) }),
		"short seal":      enc(func(f *file) { f.Sealed = f.Sealed[:nonceSize+tagSize] }),
		"no end":          enc(func(f *file) { f.Expires = time.Time{} }),
		"last from text":  enc(func(f *file) { f.LastFrom = "\x1b[2Jhello" }),
		"last from 4in6":  enc(func(f *file) { f.LastFrom = "::ffff:192.0.2.1" }),
		"last from long":  enc(func(f *file) { f.LastFrom = "2001:0db8::1" }),
		"dead control":    enc(func(f *file) { f.Dead = "a\nb" }),
		"dead accent":     enc(func(f *file) { f.Dead = "é" }),
		"dead too long":   enc(func(f *file) { f.Dead = strings.Repeat("x", 121) }),
		"terms not array": enc(func(f *file) { f.Terms = json.RawMessage(`[]`) }),
		"no terms":        enc(func(f *file) { f.Terms = nil }),
		"not json":        []byte("version: 1"),
	}
	termCases := map[string]func(*Terms){
		"scopes unsorted":   func(t *Terms) { t.Scopes = []tools.Scope{tools.ScopeSearch, tools.ScopeRead} },
		"scopes repeated":   func(t *Terms) { t.Scopes = []tools.Scope{tools.ScopeSearch, tools.ScopeSearch} },
		"address uppercase": func(t *Terms) { t.Address = "A@example.org" },
		"network unmasked":  func(t *Terms) { t.AllowedFrom = "192.0.2.7/24" },
		"unknown scope":     func(t *Terms) { t.Scopes = []tools.Scope{"mail.send"} },
		"no scope":          func(t *Terms) { t.Scopes = nil },
		"no creation":       func(t *Terms) { t.Created = time.Time{} },
		"empty name":        func(t *Terms) { t.Name = "" },
	}
	for what, change := range termCases {
		var terms Terms
		json.Unmarshal(f.Terms, &terms)
		change(&terms)
		raw, _ := json.Marshal(terms)
		cases[what] = enc(func(f *file) { f.Terms = raw })
	}
	for what, raw := range cases {
		if bytes.Equal(raw, good) {
			t.Fatalf("%s: the case is the witness", what)
		}
		if _, err := decode(g.ID, raw); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", what, err)
		}
	}
	for what, change := range map[string]func(*file){
		"last from":   func(f *file) { f.LastFrom = "192.0.2.1" },
		"last from 6": func(f *file) { f.LastFrom = "2001:db8::1" },
		"dead":        func(f *file) { f.Dead = strings.Repeat("~", 120) },
		"dead space":  func(f *file) { f.Dead = " " },
	} {
		if _, err := decode(g.ID, enc(change)); err != nil {
			t.Errorf("witness %s: %v", what, err)
		}
	}
	if _, err := decode(other, good); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("a file under another name: %v", err)
	}
	if _, err := decode("../x", good); !errors.Is(err, ErrCorrupt) {
		t.Fatal("an identifier that is not one")
	}
	if _, err := decode("x", enc(func(f *file) { f.ID = "x" })); !errors.Is(err, ErrCorrupt) {
		t.Fatal("a file named by an identifier that is not one")
	}
	_ = tok
}

func FuzzDecode(f *testing.F) {
	s, err := Open(privateDir(f))
	if err != nil {
		f.Fatal(err)
	}
	s.openFor("acc-a", "a@example.org")
	_, g, err := s.Create(testTerms(), []byte(asp), Span(DefaultLifetime))
	if err != nil {
		f.Fatal(err)
	}
	good, _ := os.ReadFile(s.path(g.ID))
	f.Add(good)
	f.Add([]byte(`{}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		g2, err := decode(g.ID, raw)
		if err != nil {
			if !errors.Is(err, ErrCorrupt) {
				t.Fatalf("error %v", err)
			}
			return
		}
		// What decodes encodes back into a file that decodes alike.
		out, err := g2.encode()
		if err != nil {
			t.Fatal(err)
		}
		g3, err := decode(g.ID, out)
		if err != nil || !bytes.Equal(g3.terms, g2.terms) || !bytes.Equal(g3.sealed, g2.sealed) || !bytes.Equal(g3.sum, g2.sum) ||
			!g3.Expires.Equal(g2.Expires) || g3.Dead != g2.Dead || g3.LastFrom != g2.LastFrom {
			t.Fatalf("round trip: %v", err)
		}
	})
}

func TestCreateRefuses(t *testing.T) {
	s, _ := testStore(t)
	bad := map[string]func(*Terms){
		"no account":           func(t *Terms) { t.Account = "" },
		"account with a space": func(t *Terms) { t.Account = "a b" },
		"account control":      func(t *Terms) { t.Account = "a\x01" },
		"long account":         func(t *Terms) { t.Account = strings.Repeat("a", 129) },
		"no address":           func(t *Terms) { t.Address = "" },
		"no domain":            func(t *Terms) { t.Address = "a@" },
		"two @":                func(t *Terms) { t.Address = "a@b@example.org" },
		"no name":              func(t *Terms) { t.Name = "" },
		"long name":            func(t *Terms) { t.Name = strings.Repeat("é", 65) },
		"name with a newline":  func(t *Terms) { t.Name = "a\nb" },
		"name with a tab":      func(t *Terms) { t.Name = "a\tb" },
		"name with a space":    func(t *Terms) { t.Name = " a" },
		"name ends in a space": func(t *Terms) { t.Name = "a " },
		"name not UTF-8":       func(t *Terms) { t.Name = "a\xff" },
		"name with U+2028":     func(t *Terms) { t.Name = "a b" },
		"name with U+200B":     func(t *Terms) { t.Name = "a​b" },
		"name with RLO":        func(t *Terms) { t.Name = "a‮b" },
		"no scope":             func(t *Terms) { t.Scopes = nil },
		"unknown scope":        func(t *Terms) { t.Scopes = []tools.Scope{tools.ScopeRead, "mail.send"} },
		"empty folder":         func(t *Terms) { t.Perimeter.Folders = []string{""} },
		"empty exclusion":      func(t *Terms) { t.Perimeter.Exclude = []string{"2", ""} },
		"long folder":          func(t *Terms) { t.Perimeter.Folders = []string{strings.Repeat("1", 129)} },
		"folder control":       func(t *Terms) { t.Perimeter.Folders = []string{"2\x00"} },
		"negative window":      func(t *Terms) { t.Perimeter.Window = -time.Second },
		"label with a comma":   func(t *Terms) { t.Perimeter.TagID = "64,65" },
		"label with a space":   func(t *Terms) { t.Perimeter.TagID = "64 " },
		"long label":           func(t *Terms) { t.Perimeter.TagID = strings.Repeat("6", 33) },
		"label control":        func(t *Terms) { t.Perimeter.TagID = "6\x7f" },
		"no calls":             func(t *Terms) { t.Caps.PerMinute = 0 },
		"too many calls":       func(t *Terms) { t.Caps.PerMinute = 601 },
		"no bytes":             func(t *Terms) { t.Caps.BytesPerDay = 0 },
		"too many bytes":       func(t *Terms) { t.Caps.BytesPerDay = 500_000_001 },
		"bad network":          func(t *Terms) { t.AllowedFrom = "192.0.2.0/33" },
	}
	for what, change := range bad {
		terms := testTerms()
		change(&terms)
		if err := terms.Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: validated (%v)", what, err)
		}
		password := []byte(asp)
		if _, _, err := s.Create(terms, password, Span(DefaultLifetime)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", what, err)
		}
		if !bytes.Equal(password, make([]byte, len(asp))) {
			t.Errorf("%s: password not cleared", what)
		}
	}
	for _, life := range []time.Duration{0, -time.Hour, MaxLifetime + time.Second} {
		if _, _, err := s.Create(testTerms(), []byte(asp), Span(life)); !errors.Is(err, ErrInvalid) {
			t.Errorf("lifetime %v: %v", life, err)
		}
	}
	for _, p := range [][]byte{nil, {}, bytes.Repeat([]byte("a"), 257)} {
		if _, _, err := s.Create(testTerms(), p, Span(DefaultLifetime)); !errors.Is(err, ErrInvalid) {
			t.Errorf("password of %d bytes: %v", len(p), err)
		}
	}
	// The limits themselves are accepted.
	edge := testTerms()
	edge.Name = strings.Repeat("é", 64)
	edge.Caps = maxCaps
	edge.Perimeter.TagID = strings.Repeat("6", 32)
	edge.Account = strings.Repeat("a", 128)
	edge.Scopes = []tools.Scope{tools.ScopeSearch, tools.ScopeRead, tools.ScopeSearch}
	scopes := slices.Clone(edge.Scopes)
	if err := edge.Validate(); err != nil || !slices.Equal(edge.Scopes, scopes) {
		t.Fatalf("limits: %v, scopes %v", err, edge.Scopes)
	}
	if err := s.openFor(edge.Account, "a@example.org"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Create(edge, bytes.Repeat([]byte("a"), 256), Span(MaxLifetime)); err != nil {
		t.Fatalf("limits: %v", err)
	}
	edge = testTerms()
	edge.Name = "Un"
	edge.Caps = Caps{PerMinute: 1, BytesPerDay: 1}
	if _, g, err := s.Create(edge, []byte("a"), Span(time.Second)); err != nil || !g.Expires.Equal(start.Add(time.Second)) {
		t.Fatalf("lower limits: %v", err)
	}
	all, _, _ := s.List()
	if len(all) != 2 {
		t.Fatalf("%d grants written, 2 expected", len(all))
	}
}

func TestCreateDoorAndName(t *testing.T) {
	s, c := testStore(t)
	good, _ := os.ReadFile(s.doorPath())
	os.WriteFile(s.doorPath(), []byte("{"), 0o600)
	if _, _, err := s.Create(testTerms(), []byte(asp), Span(DefaultLifetime)); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("a door that cannot be read: %v", err)
	}
	os.WriteFile(s.doorPath(), good, 0o600)
	closed := testTerms()
	closed.Account, closed.Address = "acc-b", "b@example.org"
	password := []byte(asp)
	if _, _, err := s.Create(closed, password, Span(DefaultLifetime)); !errors.Is(err, ErrDoorClosed) {
		t.Fatalf("door closed: %v", err)
	}
	if !bytes.Equal(password, make([]byte, len(asp))) {
		t.Fatal("password not cleared on a refusal")
	}
	if all, _, _ := s.List(); len(all) != 0 {
		t.Fatal("a grant written behind a closed door")
	}
	_, g := create(t, s, testTerms())
	// The same name on the same account, even once the first is past its end: refused.
	c.t = g.Expires.Add(time.Hour)
	if _, _, err := s.Create(testTerms(), []byte(asp), Span(DefaultLifetime)); !errors.Is(err, ErrNameTaken) || !strings.Contains(err.Error(), g.ID) {
		t.Fatalf("name taken: %v", err)
	}
	// The same name on another account is another application password.
	if err := s.openFor("acc-b", "b@example.org"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Create(closed, []byte(asp), Span(DefaultLifetime)); err != nil {
		t.Fatalf("another account: %v", err)
	}
	// Once revoked, the name is free again.
	if _, err := s.Revoke(g.ID); err != nil {
		t.Fatal(err)
	}
	create(t, s, testTerms())
}

func TestTouch(t *testing.T) {
	s, c := testStore(t)
	tok, g := create(t, s, testTerms())
	from := netip.MustParseAddr("::ffff:192.0.2.1")
	if err := s.Touch(g.ID, from); err != nil {
		t.Fatal(err)
	}
	read := func() *Grant {
		t.Helper()
		g, err := s.load(g.ID)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	if r := read(); !r.LastUsed.Equal(start) || r.LastFrom != "192.0.2.1" {
		t.Fatalf("last use %v from %q", r.LastUsed, r.LastFrom)
	}
	c.t = start.Add(59 * time.Second)
	s.Touch(g.ID, from)
	if r := read(); !r.LastUsed.Equal(start) {
		t.Fatal("written twice in a minute from the same address")
	}
	// A new address waits its minute too: two addresses in turn do not rewrite the file at every use.
	for _, a := range []string{"192.0.2.2", "192.0.2.1", "192.0.2.2"} {
		s.Touch(g.ID, netip.MustParseAddr(a))
	}
	if r := read(); !r.LastUsed.Equal(start) || r.LastFrom != "192.0.2.1" {
		t.Fatalf("written within the minute: %v from %q", r.LastUsed, r.LastFrom)
	}
	c.t = start.Add(time.Minute)
	s.Touch(g.ID, netip.MustParseAddr("192.0.2.2"))
	if r := read(); !r.LastUsed.Equal(c.t) || r.LastFrom != "192.0.2.2" {
		t.Fatal("not written after a minute")
	}
	// A use without an address is dated, and keeps the last address known.
	c.t = c.t.Add(time.Minute)
	s.Touch(g.ID, netip.Addr{})
	if r := read(); r.LastFrom != "192.0.2.2" || !r.LastUsed.Equal(c.t) {
		t.Fatalf("no address: %v from %q", r.LastUsed, r.LastFrom)
	}
	// Touching keeps the grant whole: it still serves.
	checkAccepted(t, s, tok.Reveal(), anywhere)
	// A revoked grant is not written back.
	s.Revoke(g.ID)
	if err := s.Touch(g.ID, from); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.path(g.ID)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("a revoked grant came back")
	}
}

func TestMarkDead(t *testing.T) {
	s, _ := testStore(t)
	_, g := create(t, s, testTerms())
	if err := s.MarkDead(g.ID, "account.AUTH_FAILED\n\x1b[31mé"+strings.Repeat("x", 200)); err != nil {
		t.Fatal(err)
	}
	r, _ := s.load(g.ID)
	if !strings.HasPrefix(r.Dead, "account.AUTH_FAILED?") || len(r.Dead) != 120 || strings.ContainsAny(r.Dead, "\n\x1bé") || r.Live(start) {
		t.Fatalf("dead %q", r.Dead)
	}
	s.MarkDead(g.ID, "second")
	if r2, _ := s.load(g.ID); r2.Dead != r.Dead {
		t.Fatal("the first cause is overwritten")
	}
	terms := testTerms()
	terms.Name = "Exact"
	_, g1 := create(t, s, terms)
	s.MarkDead(g1.ID, strings.Repeat("y", 121))
	if r, _ := s.load(g1.ID); r.Dead != strings.Repeat("y", 120) {
		t.Fatalf("121 characters: %d kept", len(r.Dead))
	}
	terms.Name = "Autre"
	_, g2 := create(t, s, terms)
	s.MarkDead(g2.ID, "")
	if r, _ := s.load(g2.ID); r.Dead != "refused" {
		t.Fatalf("empty cause: %q", r.Dead)
	}
	s.Revoke(g2.ID)
	if err := s.MarkDead(g2.ID, "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.path(g2.ID)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("a revoked grant came back")
	}
}

func TestLive(t *testing.T) {
	g := &Grant{Expires: start}
	if !g.Live(start.Add(-time.Second)) || g.Live(start) {
		t.Fatal("end date")
	}
	g.Dead = "x"
	if g.Live(start.Add(-time.Hour)) {
		t.Fatal("dead")
	}
}

// A use and a revocation that cross never bring a revoked grant back.
func TestRevokeWinsOverUse(t *testing.T) {
	for round := range 20 {
		s, c := testStore(t)
		_, g := create(t, s, testTerms())
		var wg sync.WaitGroup
		var mu sync.Mutex
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 50 {
				mu.Lock()
				c.t = c.t.Add(time.Minute)
				mu.Unlock()
				s.Touch(g.ID, netip.AddrFrom4([4]byte{192, 0, 2, byte(i)}))
				s.MarkDead(g.ID, "x")
			}
		}()
		if _, err := s.Revoke(g.ID); err != nil {
			t.Fatal(err)
		}
		wg.Wait()
		if _, err := os.Stat(s.path(g.ID)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("round %d: a revoked grant came back", round)
		}
	}
}

// A renewal and a revocation that cross never bring a revoked grant back: Renew reads and writes
// under the store's lock.
func TestRevokeWinsOverRenew(t *testing.T) {
	for round := range 20 {
		s, _ := testStore(t)
		_, g := create(t, s, testTerms())
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				s.Renew(g.ID, g.Account, Span(time.Hour))
			}
		}()
		if _, err := s.Revoke(g.ID); err != nil {
			t.Fatal(err)
		}
		wg.Wait()
		if _, err := os.Stat(s.path(g.ID)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("round %d: a revoked grant came back", round)
		}
	}
}

func TestRevoke(t *testing.T) {
	s, _ := testStore(t)
	if err := s.openFor("acc-b", "b@example.org"); err != nil {
		t.Fatal(err)
	}
	tok, g := create(t, s, testTerms())
	got, err := s.Revoke(g.ID)
	if err != nil || got.ID != g.ID || got.Name != g.Name {
		t.Fatalf("revoke: %+v %v", got, err)
	}
	checkRefused(t, s, tok.Reveal(), anywhere, ReasonUnknown, g.ID)
	for _, id := range []string{g.ID, "../door", strings.Repeat("A", 32), ""} {
		if _, err := s.Revoke(id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("revoke %q: %v", id, err)
		}
	}
	if _, err := os.Stat(s.doorPath()); err != nil {
		t.Fatal("the door went with a bad identifier")
	}

	// By account: both of a's, not b's; a file that cannot be read is named, and left.
	t1 := testTerms()
	t1.Name = "Un"
	_, a1 := create(t, s, t1)
	t1.Name = "Deux"
	_, a2 := create(t, s, t1)
	// The account renamed: a grant written for its new address is of the same account.
	t1.Name, t1.Address = "Trois", "renamed@example.org"
	_, a3 := create(t, s, t1)
	t1.Account, t1.Address = "acc-b", "b@example.org"
	tokB, b1 := create(t, s, t1)
	// Another account that took the old address: its grant is not of acc-a.
	if err := s.openFor("acc-c", "a@example.org"); err != nil {
		t.Fatal(err)
	}
	t1.Account, t1.Address = "acc-c", "a@example.org"
	tokC, c1 := create(t, s, t1)
	broken := NewToken().ID
	os.WriteFile(s.path(broken), []byte("{"), 0o600)
	revoked, problems, err := s.RevokeAccount("acc-a")
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, r := range revoked {
		ids = append(ids, r.ID)
	}
	if slices.Sort(ids); len(ids) != 3 || !slices.Contains(ids, a1.ID) || !slices.Contains(ids, a2.ID) || !slices.Contains(ids, a3.ID) {
		t.Fatalf("revoked %v", ids)
	}
	if len(problems) != 1 || !strings.Contains(problems[0].Error(), broken) || !errors.Is(problems[0], ErrCorrupt) {
		t.Fatalf("problems %v", problems)
	}
	checkAccepted(t, s, tokB.Reveal(), anywhere)
	checkAccepted(t, s, tokC.Reveal(), anywhere)
	for _, bad := range []string{"", "not an identifier", "a@example.org\n"} {
		if _, _, err := s.RevokeAccount(bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("bad identifier %q: %v", bad, err)
		}
	}
	if _, err := s.Revoke(c1.ID); err != nil {
		t.Fatal(err)
	}

	// All of them: the unreadable file and a temporary file left by a crash go too.
	os.WriteFile(filepath.Join(s.dir, "grants", ".tmp-123"), []byte("x"), 0o600)
	all, err := s.RevokeAll()
	if err != nil || len(all) != 1 || all[0].ID != b1.ID {
		t.Fatalf("revoke all: %v %v", all, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(s.dir, "grants")); len(entries) != 0 {
		t.Fatalf("left: %v", entries)
	}
	checkRefused(t, s, tokB.Reveal(), anywhere, ReasonUnknown, b1.ID)
	if d, err := s.Door(); err != nil || !d.OpensFor("acc-b", "b@example.org") {
		t.Fatal("revoking every grant touched the door")
	}
}

// RevokeOf removes a grant of the account named, by its identifier, and leaves any other: one of
// another account, even of the same address, is ErrOtherAccount and stays served.
func TestRevokeOf(t *testing.T) {
	s, _ := testStore(t)
	_, a := create(t, s, testTerms())
	other := testTerms()
	other.Account, other.Name = "acc-a2", "Autre compte, même adresse"
	if err := s.openFor("acc-a2", "a@example.org"); err != nil {
		t.Fatal(err)
	}
	tokO, o := create(t, s, other)
	for _, account := range []string{"acc-a2x", "acc-a", ""} {
		if g, err := s.RevokeOf(o.ID, account); !errors.Is(err, ErrOtherAccount) || g != nil {
			t.Fatalf("%q: %+v %v", account, g, err)
		}
	}
	checkAccepted(t, s, tokO.Reveal(), anywhere)
	got, err := s.RevokeOf(a.ID, "acc-a")
	if err != nil || got.ID != a.ID || got.Name != a.Name || got.Account != "acc-a" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := os.Stat(s.path(a.ID)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("not removed")
	}
	for _, id := range []string{a.ID, NewToken().ID, "../door", strings.Repeat("A", 32), ""} {
		if g, err := s.RevokeOf(id, "acc-a"); !errors.Is(err, ErrNotFound) || g != nil {
			t.Fatalf("%q: %+v %v", id, g, err)
		}
	}
	broken := NewToken().ID
	os.WriteFile(s.path(broken), []byte("{"), 0o600)
	if _, err := s.RevokeOf(broken, "acc-a"); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("unreadable: %v", err)
	}
	if _, err := os.Stat(s.path(broken)); err != nil {
		t.Fatal("an unreadable grant was removed")
	}
	for id, want := range map[string]bool{a.ID: true, NewToken().ID: true, strings.Repeat("A", 32): false,
		a.ID[:31]: false, a.ID + "0": false, "../" + a.ID[3:]: false, "": false} {
		if ValidID(id) != want {
			t.Errorf("ValidID(%q) = %v", id, !want)
		}
	}
}

// TestRenew: a renewal moves the end of a live grant of the account, to the lifetime from the
// renewal's second, and nothing else; every refusal leaves the file as it was.
func TestRenew(t *testing.T) {
	s, c := testStore(t)
	tok, a := create(t, s, testTerms())
	other := testTerms()
	other.Account, other.Name = "acc-a2", "Autre compte, même adresse"
	if err := s.openFor("acc-a2", "a@example.org"); err != nil {
		t.Fatal(err)
	}
	_, o := create(t, s, other)
	c.t = start.Add(10 * 24 * time.Hour)
	if err := s.Touch(a.ID, anywhere); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(s.path(a.ID))
	if err != nil {
		t.Fatal(err)
	}
	same := func(why string) {
		t.Helper()
		if now, _ := os.ReadFile(s.path(a.ID)); !bytes.Equal(now, before) {
			t.Fatalf("%s: the file changed", why)
		}
	}
	for _, account := range []string{"acc-a2", "acc-ax", ""} {
		if g, err := s.Renew(a.ID, account, Span(20*24*time.Hour)); !errors.Is(err, ErrOtherAccount) || g != nil {
			t.Fatalf("%q: %+v %v", account, g, err)
		}
		same("another account")
	}
	for _, life := range []time.Duration{0, -time.Second, MaxLifetime + time.Second} {
		if g, err := s.Renew(a.ID, "acc-a", Span(life)); !errors.Is(err, ErrInvalid) || g != nil {
			t.Fatalf("%v: %+v %v", life, g, err)
		}
		same("a lifetime out of bounds")
	}
	for _, id := range []string{NewToken().ID, "../door", strings.Repeat("A", 32), ""} {
		if g, err := s.Renew(id, "acc-a", Span(time.Hour)); !errors.Is(err, ErrNotFound) || g != nil {
			t.Fatalf("%q: %+v %v", id, g, err)
		}
	}
	c.t = c.t.Add(1500 * time.Millisecond) // the renewal's second is the one it starts in
	g, err := s.Renew(a.ID, "acc-a", Span(20*24*time.Hour))
	want := start.Add(30*24*time.Hour + time.Second)
	if err != nil || g.ID != a.ID || !g.Expires.Equal(want) {
		t.Fatalf("%+v %v", g, err)
	}
	read, problems, err := s.List()
	if err != nil || len(problems) != 0 {
		t.Fatal(problems, err)
	}
	termsOf := func(g *Grant) string {
		raw, err := json.Marshal(g.Terms)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	for _, r := range read {
		switch r.ID {
		case a.ID:
			if !r.Expires.Equal(want) || termsOf(r) != termsOf(a) || !r.LastUsed.Equal(start.Add(10*24*time.Hour)) ||
				r.LastFrom != anywhere.String() || r.Dead != "" {
				t.Fatalf("renewed: %+v", r)
			}
		case o.ID:
			if !r.Expires.Equal(o.Expires) {
				t.Fatalf("the other grant moved: %+v", r)
			}
		}
	}
	checkAccepted(t, s, tok.Reveal(), anywhere) // the same secret
	// To the most, and shorter than before: both are an end from now.
	if g, err := s.Renew(a.ID, "acc-a", Span(MaxLifetime)); err != nil || !g.Expires.Equal(c.t.Truncate(time.Second).Add(MaxLifetime)) {
		t.Fatalf("most: %+v %v", g, err)
	}
	if g, err := s.Renew(a.ID, "acc-a", Span(time.Hour)); err != nil || !g.Expires.Equal(c.t.Truncate(time.Second).Add(time.Hour)) {
		t.Fatalf("shorter: %+v %v", g, err)
	}
	if before, err = os.ReadFile(s.path(a.ID)); err != nil {
		t.Fatal(err)
	}
	// Its door closed since, written by hand: a closure by a command revokes the grant as well.
	good, err := os.ReadFile(s.doorPath())
	if err != nil {
		t.Fatal(err)
	}
	active, err := s.activation("acc-a")
	if err != nil || active == nil {
		t.Fatalf("%+v %v", active, err)
	}
	const domain = `"domains":[{"name":"example.org","max_days":365}]`
	for why, door := range map[string]string{
		"door closed": `{"version":2,` + domain + `,"closed_by_id":[{"id":"acc-a","address":"a@example.org"}]}`,
		"not active":  `{"version":2,` + domain + `}`,
	} {
		if why == "not active" {
			putDoor(t, s, door)
		} else {
			putDoor(t, s, door, *active)
		}
		if g, err := s.Renew(a.ID, "acc-a", Span(time.Hour)); !errors.Is(err, ErrDoorClosed) || g != nil {
			t.Fatalf("%s: %+v %v", why, g, err)
		}
		same(why)
	}
	// A door, or an activation, that cannot be read is said as such, not taken for a closed one.
	for why, put := range map[string]func(){
		"door unreadable": func() { putDoor(t, s, "{", *active) },
		"activation unreadable": func() {
			putDoor(t, s, string(good))
			os.WriteFile(filepath.Join(s.dir, activationFile("acc-a")), []byte("{"), 0o600)
		},
	} {
		put()
		if g, err := s.Renew(a.ID, "acc-a", Span(time.Hour)); !errors.Is(err, ErrCorrupt) || errors.Is(err, ErrDoorClosed) || g != nil {
			t.Fatalf("%s: %+v %v", why, g, err)
		}
		same(why)
	}
	putDoor(t, s, string(good), *active)
	// At the second of its end, and after: ended.
	end := c.t.Truncate(time.Second).Add(time.Hour)
	for _, at := range []time.Time{end, end.Add(time.Hour)} {
		c.t = at
		if g, err := s.Renew(a.ID, "acc-a", Span(time.Hour)); !errors.Is(err, ErrNotLive) || g != nil {
			t.Fatalf("ended at %v: %+v %v", at, g, err)
		}
		same("ended")
	}
	c.t = end.Add(-time.Second)
	if _, err := s.Renew(a.ID, "acc-a", Span(time.Hour)); err != nil {
		t.Fatalf("a second before its end: %v", err)
	}
	// Dead: never again.
	if err := s.MarkDead(a.ID, DeadRefused); err != nil {
		t.Fatal(err)
	}
	if before, err = os.ReadFile(s.path(a.ID)); err != nil {
		t.Fatal(err)
	}
	if g, err := s.Renew(a.ID, "acc-a", Span(time.Hour)); !errors.Is(err, ErrNotLive) || g != nil {
		t.Fatalf("dead: %+v %v", g, err)
	}
	same("dead")
	// Unreadable: not rewritten.
	broken := NewToken().ID
	os.WriteFile(s.path(broken), []byte("{"), 0o600)
	if _, err := s.Renew(broken, "acc-a", Span(time.Hour)); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("unreadable: %v", err)
	}
	if raw, _ := os.ReadFile(s.path(broken)); string(raw) != "{" {
		t.Fatal("an unreadable grant was rewritten")
	}
}

// RevokeAll returns what it removed, and nothing else: the administrator's audit line says
// « fichier retiré » of each grant it returns.
func TestRevokeAllStops(t *testing.T) {
	// A grant not removed: none is returned, and it is left.
	t.Run("grant not removed", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root removes from a directory it cannot write, and on Linux nothing else fails the removal of a " +
				"grant it has just read (an immutable file needs CAP_LINUX_IMMUTABLE); on darwin, " +
				"TestRevokeAllStopsOnAFile makes one immutable; the file left after the grants is the case root runs")
		}
		s, _ := testStore(t)
		s.OpenDomain("example.org", DefaultPolicy())
		_, g := create(t, s, testTerms())
		dir := filepath.Join(s.dir, "grants")
		os.Chmod(dir, 0o500)
		t.Cleanup(func() { os.Chmod(dir, 0o700) })
		all, err := s.RevokeAll()
		if err == nil || len(all) != 0 {
			t.Fatalf("revoke all: %v %v", all, err)
		}
		os.Chmod(dir, 0o700)
		if left, _, _ := s.List(); len(left) != 1 || left[0].ID != g.ID {
			t.Fatalf("left: %v", left)
		}
	})
	// A file left after the grants that is not removed, a directory not empty: no one removes it,
	// root included. The grant removed before it is returned, and nothing else.
	t.Run("file left not removed", func(t *testing.T) {
		s, _ := testStore(t)
		s.OpenDomain("example.org", DefaultPolicy())
		_, g := create(t, s, testTerms())
		full := filepath.Join(s.dir, "grants", NewToken().ID+".json")
		os.Mkdir(full, 0o700)
		os.WriteFile(filepath.Join(full, "x"), nil, 0o600)
		all, err := s.RevokeAll()
		if err == nil || len(all) != 1 || all[0].ID != g.ID {
			t.Fatalf("revoke all: %v %v", all, err)
		}
		left, problems, _ := s.List()
		if _, err := os.Lstat(full); err != nil || len(left) != 0 || len(problems) != 1 {
			t.Fatalf("left: %v %v %v", left, problems, err)
		}
	})
}

func TestList(t *testing.T) {
	s, c := testStore(t)
	s.Activate("acc-b", "b@example.org")
	var want []string
	for _, x := range []struct{ addr, name string }{{"b@example.org", "Un"}, {"a@example.org", "Deux"}, {"a@example.org", "Trois"},
		{"a@example.org", "Quatre"}, {"a@example.org", "Cinq"}, {"a@example.org", "Six"}, {"a@example.org", "Sept"}} {
		terms := testTerms()
		terms.Account, terms.Address, terms.Name = "acc-"+x.addr[:1], x.addr, x.name
		_, g := create(t, s, terms)
		want = append(want, g.ID)
		c.t = c.t.Add(time.Second)
	}
	os.WriteFile(filepath.Join(s.dir, "grants", ".tmp-1.json"), []byte("{"), 0o600)
	os.WriteFile(filepath.Join(s.dir, "grants", "README"), []byte("x"), 0o600)
	os.Mkdir(filepath.Join(s.dir, "grants", NewToken().ID+".json"), 0o700)
	os.WriteFile(filepath.Join(s.dir, "grants", "x.json"), []byte("{}"), 0o600)
	all, problems, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, g := range all {
		got = append(got, g.ID)
	}
	if expected := append(slices.Clone(want[1:]), want[0]); !slices.Equal(got, expected) {
		t.Fatalf("order %v, expected %v", got, expected)
	}
	if len(problems) != 2 || !strings.Contains(problems[0].Error()+problems[1].Error(), "not a regular file") {
		t.Fatalf("problems %v", problems)
	}
	for _, p := range problems {
		if !errors.Is(p, ErrCorrupt) && !errors.Is(p, ErrNotFound) {
			t.Fatalf("problem %v", p)
		}
	}
	// Same address, same second: by identifier. Forty grants of two accounts mixed, since a sort
	// that does not keep the order of equal elements still keeps it below a dozen, or when the
	// list is already in order.
	s2, _ := testStore(t)
	s2.Activate("acc-b", "b@example.org")
	ids := map[string][]string{}
	for n := range 40 {
		terms := testTerms()
		terms.Name = "N" + strconv.Itoa(n)
		if n%3 == 0 {
			terms.Account, terms.Address = "acc-b", "b@example.org"
		}
		_, g := create(t, s2, terms)
		ids[g.Address] = append(ids[g.Address], g.ID)
	}
	all, _, _ = s2.List()
	var order []string
	for _, g := range all {
		order = append(order, g.Address+" "+g.ID)
	}
	var expected []string
	for _, a := range []string{"a@example.org", "b@example.org"} {
		slices.Sort(ids[a])
		for _, id := range ids[a] {
			expected = append(expected, a+" "+id)
		}
	}
	if !slices.Equal(order, expected) {
		t.Fatalf("not ordered by address then identifier:\n%v\n%v", order, expected)
	}
}

func TestOpenChecksTheDirectory(t *testing.T) {
	base := t.TempDir()
	if _, err := Open(filepath.Join(base, "missing")); err == nil {
		t.Fatal("a missing directory")
	}
	f := filepath.Join(base, "file")
	os.WriteFile(f, nil, 0o600)
	if _, err := Open(f); err == nil {
		t.Fatal("a file")
	}
	open := filepath.Join(base, "open")
	os.Mkdir(open, 0o700)
	os.Chmod(open, 0o750)
	if _, err := Open(open); err == nil || !strings.Contains(err.Error(), "chmod 700") {
		t.Fatalf("a directory open to the group: %v", err)
	}
	real := filepath.Join(base, "real")
	os.Mkdir(real, 0o700)
	link := filepath.Join(base, "link")
	os.Symlink(real, link)
	if _, err := Open(link); err == nil {
		t.Fatal("a link")
	}
	if _, err := Open(real); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(filepath.Join(real, "grants")); err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("grants/: %v %v", info, err)
	}
	if _, err := Open(real); err != nil {
		t.Fatalf("opened twice: %v", err)
	}
	os.Chmod(filepath.Join(real, "grants"), 0o705)
	if _, err := Open(real); err == nil {
		t.Fatal("grants/ open to others")
	}
	other := filepath.Join(base, "other")
	os.Mkdir(other, 0o700)
	os.WriteFile(filepath.Join(other, "grants"), nil, 0o600)
	if _, err := Open(other); err == nil {
		t.Fatal("grants is a file")
	}
}

// Every file root writes goes to the directory's owner before it takes its name.
func TestFilesAreGiven(t *testing.T) {
	dir := t.TempDir()
	os.Chmod(dir, 0o700) // closed, as Open wants it
	var given []string
	var mu sync.Mutex
	s := &Store{dir: dir, now: func() time.Time { return start }, give: func(_ *os.File, path string) error {
		mu.Lock()
		defer mu.Unlock()
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("%s given before it exists", path)
		}
		given = append(given, strings.TrimPrefix(path, dir))
		return nil
	}}
	if err := s.init(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(given, []string{"/grants", "/activations"}) {
		t.Fatalf("given %v", given)
	}
	given = nil
	if err := s.init(); err != nil || len(given) != 0 {
		t.Fatalf("grants/ given again: %v %v", given, err)
	}
	if _, err := s.OpenDomain("example.org", DefaultPolicy()); err != nil {
		t.Fatal(err)
	}
	if len(given) != 2 || given[0] != "/lock" || !strings.HasPrefix(given[1], "/.tmp-") {
		t.Fatalf("door: given %v", given)
	}
	s.Activate("acc-a", "a@example.org")
	given = nil
	_, g := create(t, s, testTerms())
	// The account's activation, which lists the grant, then the grant; the door's file is not
	// written again.
	if len(given) != 3 || given[0] != "/lock" || !strings.HasPrefix(given[1], "/activations/.tmp-") || !strings.HasPrefix(given[2], "/grants/.tmp-") {
		t.Fatalf("grant: given %v", given)
	}
	given = nil
	s.Touch(g.ID, anywhere)
	if len(given) != 2 || !strings.HasPrefix(given[1], "/grants/.tmp-") {
		t.Fatalf("touch: given %v", given)
	}
	given = nil
	s.Touch(g.ID, anywhere)
	if len(given) != 1 {
		t.Fatalf("touch within a minute wrote: given %v", given)
	}
	// A failure to give stops the write, and leaves nothing behind.
	s.give = func(_ *os.File, path string) error {
		if strings.Contains(path, ".tmp-") {
			return errors.New("chown refused")
		}
		return nil
	}
	terms := testTerms()
	terms.Name = "Autre"
	if _, _, err := s.Create(terms, []byte(asp), Span(DefaultLifetime)); err == nil {
		t.Fatal("written without its owner")
	}
	s.give = func(_ *os.File, path string) error {
		if strings.HasSuffix(path, "lock") {
			return errors.New("chown refused")
		}
		return nil
	}
	if _, err := s.OpenDomain("example.net", DefaultPolicy()); err == nil {
		t.Fatal("changed without the lock's owner")
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "grants"))
	if len(entries) != 1 {
		t.Fatalf("left: %v", entries)
	}
	s.give = func(*os.File, string) error { return errors.New("chown refused") }
	os.Remove(filepath.Join(dir, "grants", g.ID+".json"))
	os.Remove(filepath.Join(dir, "grants"))
	if err := s.init(); err == nil {
		t.Fatal("grants/ made without its owner")
	}
}

func TestFailedWriteLeavesNoTemporary(t *testing.T) {
	s, _ := testStore(t)
	_, g := create(t, s, testTerms())
	os.Remove(s.path(g.ID))
	os.Mkdir(s.path(g.ID), 0o700)
	os.WriteFile(filepath.Join(s.path(g.ID), "x"), nil, 0o600)
	if err := s.save(g); err == nil {
		t.Fatal("renamed over a directory")
	}
	entries, _ := os.ReadDir(filepath.Join(s.dir, "grants"))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Fatalf("left %s", e.Name())
		}
	}
}

// doorPath is the door's file, in full.
func (s *Store) doorPath() string { return filepath.Join(s.dir, doorFile) }
