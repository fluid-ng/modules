// SPDX-License-Identifier: AGPL-3.0-or-later

package modules

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/grant"
)

// newState is an empty state, under a store of its own.
func newState(t *testing.T) (*State, func(name, content string)) {
	t.Helper()
	store, err := grant.Open(privateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	files, err := store.Files(StateDirs...)
	if err != nil {
		t.Fatal(err)
	}
	put := func(name, content string) {
		t.Helper()
		if err := files.Locked(func() error { return files.Write(name, []byte(content)) }); err != nil {
			t.Fatal(err)
		}
	}
	return NewState(files), put
}

// privateDir is a new directory closed to the group and to others, as the store wants it:
// t.TempDir's mode follows the umask.
func privateDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// A domain without the key, or without a line, requires no second factor: the rule is off by
// default, and only a line that says true turns it on.
func TestDomainRules(t *testing.T) {
	s, put := newState(t)
	if r, err := s.Domain("example.org"); err != nil || r.RequireSecondFactor {
		t.Fatalf("no file: %+v %v", r, err)
	}
	put(domainsFile, `{"example.org":{},"example.net":{"require_second_factor":true},`+
		`"example.com":{"require_second_factor":false}}`)
	for domain, want := range map[string]bool{
		"example.org": false, // a line without the key
		"example.com": false, // the key, false
		"example.edu": false, // no line
		"example.net": true,
		"EXAMPLE.NET": true,
	} {
		if r, err := s.Domain(domain); err != nil || r.RequireSecondFactor != want {
			t.Errorf("%s: %+v %v", domain, r, err)
		}
	}
	for _, broken := range []string{`{"example.org":{"second_factor":true}}`, `{"example.org":true}`, `[]`, `{} {}`} {
		put(domainsFile, broken)
		if _, err := s.Domain("example.org"); !errors.Is(err, ErrState) {
			t.Errorf("%s: %v", broken, err)
		}
	}
}

func TestOff(t *testing.T) {
	s, put := newState(t)
	if off, err := s.Off(); off || err != nil {
		t.Fatalf("witness: %v %v", off, err)
	}
	put(offFile, "")
	if off, err := s.Off(); !off || err != nil {
		t.Fatalf("off: %v %v", off, err)
	}
}

// An activation is read strictly: the file's module, a digest, a uid, known scopes.
func TestRecords(t *testing.T) {
	s, put := newState(t)
	sum := strings.Repeat("ab", 32)
	good := `{"id":"mod-a","manifest_sha256":"` + sum + `","uid":1001,"approved":["mail.read"],` +
		`"at":"2026-12-15T12:00:00Z","gesture":"activate"}`
	put(recordFile("mod-a"), good)
	if r, err := s.Record("mod-a"); err != nil || r == nil || r.UID != 1001 || r.Approved[0] != ScopeMailRead {
		t.Fatalf("witness: %+v %v", r, err)
	}
	if r, err := s.Record("mod-b"); r != nil || err != nil {
		t.Fatalf("not active: %+v %v", r, err)
	}
	if r, err := s.Record("../mod-a"); r != nil || err != nil {
		t.Fatalf("not a name: %+v %v", r, err)
	}
	for name, broken := range map[string]string{
		"another module's":   strings.Replace(good, `"mod-a"`, `"mod-b"`, 1),
		"digest too short":   strings.Replace(good, sum, sum[:62], 1),
		"digest in capitals": strings.Replace(good, sum, strings.ToUpper(sum), 1),
		"digest not hex":     strings.Replace(good, sum, strings.Repeat("zz", 32), 1),
		"uid 0":              strings.Replace(good, `"uid":1001`, `"uid":0`, 1),
		"a scope unknown":    strings.Replace(good, `"mail.read"`, `"mail.write"`, 1),
		"a scope twice":      strings.Replace(good, `["mail.read"]`, `["mail.read","mail.read"]`, 1),
		"no gesture":         strings.Replace(good, `"activate"`, `""`, 1),
		"a key unknown":      strings.Replace(good, `"uid"`, `"uid2":1,"uid"`, 1),
		"not JSON":           `{`,
	} {
		put(recordFile("mod-a"), broken)
		if _, err := s.Record("mod-a"); !errors.Is(err, ErrState) {
			t.Errorf("%s: %v", name, err)
		}
	}
	put(recordFile("mod-c"), strings.Replace(good, `"mod-a"`, `"mod-c"`, 1))
	records, problems, err := s.Records()
	if err != nil || len(records) != 1 || records[0].ID != "mod-c" || len(problems) != 1 {
		t.Fatalf("%+v %v %v", records, problems, err)
	}
}

// The account's line wins over its domain's; a value other than !, + and - refuses the file.
func TestAvailable(t *testing.T) {
	s, put := newState(t)
	if _, ok, err := s.Available("mod-a", "user@example.org"); ok || err != nil {
		t.Fatalf("no file: every module is cut: %v %v", ok, err)
	}
	put(availableFile, `{"domains":{"example.org":{"mod-a":"+","mod-b":"!"}},`+
		`"accounts":{"user@example.org":{"mod-a":"-","mod-c":"+"}}}`)
	for _, c := range []struct {
		module, address string
		want            Availability
		ok              bool
	}{
		{"mod-a", "user@example.org", OffOffer, true},
		{"mod-a", "USER@example.org", OffOffer, true},
		{"mod-a", "other@example.org", OnOffer, true},
		{"mod-b", "user@example.org", Mandatory, true},
		{"mod-c", "user@example.org", OnOffer, true},
		{"mod-c", "other@example.org", "", false},
		{"mod-a", "user@example.net", "", false},
	} {
		a, ok, err := s.Available(c.module, c.address)
		if err != nil || a != c.want || ok != c.ok {
			t.Errorf("%s for %s: %q %v %v", c.module, c.address, a, ok, err)
		}
	}
	offered, err := s.Offered("user@example.org")
	if err != nil || len(offered) != 3 || offered["mod-a"] != OffOffer || offered["mod-b"] != Mandatory {
		t.Fatalf("offered: %v %v", offered, err)
	}
	for _, broken := range []string{
		`{"domains":{"example.org":{"mod-a":"*"}},"accounts":{}}`,
		`{"domains":{"Example.org":{"mod-a":"+"}},"accounts":{}}`,
		`{"domains":{"example.org":{"Mod-A":"+"}},"accounts":{}}`,
		`{"domains":{},"accounts":{"":{"mod-a":"+"}}}`,
		`{"domains":{},"accounts":{},"other":{}}`,
	} {
		put(availableFile, broken)
		if _, _, err := s.Available("mod-a", "user@example.org"); !errors.Is(err, ErrState) {
			t.Errorf("%s: %v", broken, err)
		}
	}
}

// An account's consents are its own: the file of another account's, or with a scope unknown,
// refuses them all.
func TestConsents(t *testing.T) {
	s, put := newState(t)
	if c, err := s.Consent("acc-1", "mod-a"); c != nil || err != nil {
		t.Fatalf("none: %+v %v", c, err)
	}
	good := `{"account":"acc-1","modules":{"mod-a":{"scopes":["mail.read"],"perimeter":{},` +
		`"at":"2026-12-15T12:00:00Z","proved_at":"2026-12-15T11:59:00Z","totp":false}}}`
	put(consentFile("acc-1"), good)
	c, err := s.Consent("acc-1", "mod-a")
	if err != nil || c == nil || len(c.Scopes) != 1 || c.TOTP {
		t.Fatalf("witness: %+v %v", c, err)
	}
	if c, err := s.Consent("acc-1", "mod-b"); c != nil || err != nil {
		t.Fatalf("another module: %+v %v", c, err)
	}
	if consentFile("acc-1") == consentFile("acc-2") || !strings.HasPrefix(consentFile("a/../b"), consentsDir+"/") {
		t.Fatal("the files of two accounts")
	}
	for name, broken := range map[string]string{
		"another account's": strings.Replace(good, `"acc-1"`, `"acc-2"`, 1),
		"a scope unknown":   strings.Replace(good, `"mail.read"`, `"mail.send"`, 1),
		"a module's name":   strings.Replace(good, `"mod-a"`, `"Mod A"`, 1),
		"a key unknown":     strings.Replace(good, `"totp"`, `"code":"1","totp"`, 1),
	} {
		put(consentFile("acc-1"), broken)
		if _, err := s.Consent("acc-1", "mod-a"); !errors.Is(err, ErrState) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestIntersect(t *testing.T) {
	got := intersect([]Scope{ScopeMailRead, ScopeMailSearch, ScopeMailRead, ScopeContactsRead},
		[]Scope{ScopeMailSearch, ScopeMailRead}, []Scope{ScopeMailRead, ScopeMailSearch, ScopeLLMUse})
	if len(got) != 2 || got[0] != ScopeMailRead || got[1] != ScopeMailSearch {
		t.Fatalf("%v", got)
	}
	if got := intersect([]Scope{ScopeMailRead}); len(got) != 1 {
		t.Fatalf("alone: %v", got)
	}
}
