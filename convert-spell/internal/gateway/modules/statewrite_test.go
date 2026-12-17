// SPDX-License-Identifier: AGPL-3.0-or-later

package modules

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/perimeter"
)

// The rules of a domain: written on, read on; written off, the line goes, and the domain is as one
// without a line. The second factor is never asked by default.
func TestSetDomain(t *testing.T) {
	s, _ := newState(t)
	was, err := s.SetDomain("Example.org", DomainRules{RequireSecondFactor: true})
	if err != nil || was.RequireSecondFactor {
		t.Fatalf("on: %+v %v", was, err)
	}
	if r, err := s.Domain("example.org"); err != nil || !r.RequireSecondFactor {
		t.Fatalf("read on: %+v %v", r, err)
	}
	if r, err := s.Domain("example.net"); err != nil || r.RequireSecondFactor {
		t.Fatalf("another domain: %+v %v", r, err)
	}
	if was, err := s.SetDomain("example.org", DomainRules{}); err != nil || !was.RequireSecondFactor {
		t.Fatalf("off: %+v %v", was, err)
	}
	raw, err := s.files.Read(domainsFile)
	if err != nil || strings.Contains(string(raw), "example.org") {
		t.Fatalf("the line stays: %s %v", raw, err)
	}
	if r, err := s.Domain("example.org"); err != nil || r.RequireSecondFactor {
		t.Fatalf("read off: %+v %v", r, err)
	}
	for _, bad := range []string{"", "user@example.org", "example org", " example.org"} {
		if _, err := s.SetDomain(bad, DomainRules{RequireSecondFactor: true}); !errors.Is(err, ErrStateValue) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// A line for a domain and one for an account of it: the account's wins; removed, the domain's
// holds again; the last line of a domain removed, the domain goes.
func TestSetAvailable(t *testing.T) {
	s, _ := newState(t)
	if was, err := s.SetAvailable("mod-a", "example.org", OnOffer); err != nil || was != "" {
		t.Fatalf("%q %v", was, err)
	}
	if _, err := s.SetAvailable("mod-a", "User@Example.org", OffOffer); err != nil {
		t.Fatal(err)
	}
	if a, ok, err := s.Available("mod-a", "user@example.org"); err != nil || !ok || a != OffOffer {
		t.Fatalf("the account's line: %q %v %v", a, ok, err)
	}
	if was, err := s.SetAvailable("mod-a", "user@example.org", ""); err != nil || was != OffOffer {
		t.Fatalf("removed: %q %v", was, err)
	}
	if a, ok, err := s.Available("mod-a", "user@example.org"); err != nil || !ok || a != OnOffer {
		t.Fatalf("the domain's line: %q %v %v", a, ok, err)
	}
	if _, err := s.SetAvailable("mod-a", "example.org", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.Available("mod-a", "user@example.org"); err != nil || ok {
		t.Fatalf("no line: %v %v", ok, err)
	}
	if raw, _ := s.files.Read(availableFile); strings.Contains(string(raw), "example.org") {
		t.Fatalf("an empty line stays: %s", raw)
	}
	for _, c := range []struct {
		module, who string
		a           Availability
	}{{"Mod", "example.org", OnOffer}, {"mod-a", "", OnOffer}, {"mod-a", "example.org", "?"},
		{"mod-a", "a b@example.org", OnOffer}} {
		if _, err := s.SetAvailable(c.module, c.who, c.a); !errors.Is(err, ErrStateValue) {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

func TestSetOff(t *testing.T) {
	s, _ := newState(t)
	if was, err := s.SetOff(true); err != nil || was {
		t.Fatalf("%v %v", was, err)
	}
	if off, err := s.Off(); err != nil || !off {
		t.Fatalf("%v %v", off, err)
	}
	if was, err := s.SetOff(false); err != nil || !was {
		t.Fatalf("%v %v", was, err)
	}
	if off, err := s.Off(); err != nil || off {
		t.Fatalf("%v %v", off, err)
	}
	if was, err := s.SetOff(false); err != nil || was {
		t.Fatalf("again: %v %v", was, err)
	}
}

// A consent replaces the module's, and leaves the others; the last one dropped, the file goes.
func TestPutConsent(t *testing.T) {
	s, _ := newState(t)
	at := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	c := Consent{Scopes: []Scope{ScopeMailRead}, Perimeter: perimeter.Perimeter{Window: 24 * time.Hour}, At: at,
		ProvedAt: at, TOTP: false}
	if replaced, err := s.PutConsent("acc-1", "mod-a", c); err != nil || replaced {
		t.Fatalf("%v %v", replaced, err)
	}
	if _, err := s.PutConsent("acc-1", "mod-b", c); err != nil {
		t.Fatal(err)
	}
	c.Scopes = []Scope{ScopeMailSearch, ScopeMailRead}
	if replaced, err := s.PutConsent("acc-1", "mod-a", c); err != nil || !replaced {
		t.Fatalf("again: %v %v", replaced, err)
	}
	got, err := s.Consent("acc-1", "mod-a")
	if err != nil || got == nil || len(got.Scopes) != 2 || got.Perimeter.Window != 24*time.Hour || got.TOTP {
		t.Fatalf("%+v %v", got, err)
	}
	for _, module := range []string{"mod-a", "mod-b"} {
		if dropped, err := s.DropConsent("acc-1", module); err != nil || !dropped {
			t.Fatalf("%s: %v %v", module, dropped, err)
		}
	}
	if dropped, err := s.DropConsent("acc-1", "mod-a"); err != nil || dropped {
		t.Fatalf("again: %v %v", dropped, err)
	}
	if there, err := s.files.Exists(consentFile("acc-1")); err != nil || there {
		t.Fatalf("the file stays: %v %v", there, err)
	}
	for name, bad := range map[string]Consent{
		"no scope":        {At: at},
		"unknown scope":   {Scopes: []Scope{"mail.write"}, At: at},
		"scope twice":     {Scopes: []Scope{ScopeMailRead, ScopeMailRead}, At: at},
		"negative window": {Scopes: []Scope{ScopeMailRead}, Perimeter: perimeter.Perimeter{Window: -time.Hour}},
		"empty folder":    {Scopes: []Scope{ScopeMailRead}, Perimeter: perimeter.Perimeter{Folders: []string{""}}},
		"label with a comma": {Scopes: []Scope{ScopeMailRead},
			Perimeter: perimeter.Perimeter{TagID: "a,b"}},
	} {
		if _, err := s.PutConsent("acc-1", "mod-a", bad); !errors.Is(err, ErrStateValue) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := s.PutConsent("", "mod-a", c); !errors.Is(err, ErrStateValue) {
		t.Errorf("no account: %v", err)
	}
}

// An activation is written as the readers read it; one they would refuse is not written.
func TestPutRecord(t *testing.T) {
	s, _ := newState(t)
	r := Record{ID: "mod-a", ManifestSHA: strings.Repeat("ab", 32), UID: 4242, Approved: []Scope{ScopeMailRead},
		At: time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC), Gesture: "activate"}
	if err := s.PutRecord(r); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Record("mod-a"); err != nil || got == nil || !sameRecord(*got, r) {
		t.Fatalf("%+v %v", got, err)
	}
	bad := r
	bad.UID = 0
	if err := s.PutRecord(bad); !errors.Is(err, ErrStateValue) {
		t.Fatalf("uid 0: %v", err)
	}
	if got, _ := s.Record("mod-a"); got == nil || got.UID != 4242 {
		t.Fatalf("a refused activation was written: %+v", got)
	}
	if removed, err := s.RemoveRecord("mod-a"); err != nil || !removed {
		t.Fatalf("%v %v", removed, err)
	}
	if removed, err := s.RemoveRecord("mod-a"); err != nil || removed {
		t.Fatalf("again: %v %v", removed, err)
	}
}
