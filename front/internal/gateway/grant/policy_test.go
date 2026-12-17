// SPDX-License-Identifier: AGPL-3.0-or-later

package grant

import (
	"errors"
	"slices"
	"testing"
	"time"
)

// policyOf changes the policy of example.org, the domain of testStore.
func policyOf(t *testing.T, s *Store, change func(*Policy)) Closure {
	t.Helper()
	_, _, c, err := s.ChangePolicy("example.org", func(p Policy) Policy { change(&p); return p })
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func termsNamed(t *testing.T, name string, shares bool) Terms {
	t.Helper()
	terms := testTerms()
	terms.Name, terms.Shares = name, shares
	return terms
}

// The bound is the later of the period's start plus the ceiling in days of 24 hours, and the end of
// the day that many days after the start's own, in the zone.
func TestPolicyBound(t *testing.T) {
	zone := func(name string) *time.Location {
		z, err := time.LoadLocation(name)
		if err != nil {
			t.Fatal(err)
		}
		return z
	}
	paris := zone("Europe/Paris")
	for name, c := range map[string]struct {
		days  int
		start time.Time
		zone  *time.Location
		want  time.Time
	}{
		"UTC: the end of the day":             {30, time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC), time.UTC, time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)},
		"Paris, across the change of October": {30, time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC), paris, time.Date(2026, 10, 31, 23, 0, 0, 0, time.UTC)},
		"Paris, late in the evening":          {1, time.Date(2026, 11, 14, 22, 30, 0, 0, time.UTC), paris, time.Date(2026, 11, 15, 23, 0, 0, 0, time.UTC)},
		// The day after the start was skipped whole: its end comes twelve hours after the start, and
		// the 24 hours are later.
		"Apia, the day skipped": {1, time.Date(2011, 12, 29, 22, 0, 0, 0, time.UTC), zone("Pacific/Apia"), time.Date(2011, 12, 30, 22, 0, 0, 0, time.UTC)},
	} {
		if got := (Policy{MaxDays: c.days}).Bound(c.start, c.zone); !got.Equal(c.want) || got.Location() != time.UTC {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// A grant made at the ceiling, by a span or by an end day, ends within the bound counted from its
// creation: a ceiling that stays never cuts it short. Every seven hours over three years, in zones
// whose days are not all of 24 hours.
func TestPolicyBoundHoldsWhatTheCeilingAllows(t *testing.T) {
	for _, name := range []string{"UTC", "Europe/Paris", "America/Santiago", "Australia/Lord_Howe", "Pacific/Apia", "Pacific/Chatham"} {
		zone, err := time.LoadLocation(name)
		if err != nil {
			t.Fatal(err)
		}
		for now := time.Date(2010, 6, 1, 0, 0, 0, 0, time.UTC); now.Year() < 2013; now = now.Add(7 * time.Hour) {
			for _, days := range []int{1, 7, 90, 365} {
				p := Policy{MaxDays: days}
				bound := p.Bound(now, zone)
				y, m, d := now.In(zone).Date()
				until := time.Date(y, m, d+days, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
				byDay, _, err := Lifetime{Until: until, Zone: zone}.end(now)
				if err != nil {
					t.Fatalf("%s %v %d: %v", name, now, days, err)
				}
				bySpan := now.Add(time.Duration(days) * 24 * time.Hour)
				if byDay.After(bound) || bySpan.After(bound) || (!bound.Equal(byDay) && !bound.Equal(bySpan)) {
					t.Fatalf("%s %v %d days: bound %v, by the day %v, by the span %v", name, now, days, bound, byDay, bySpan)
				}
			}
		}
	}
}

// A lower ceiling brings a grant's end nearer at each call, from the start of its period; a higher
// one gives the days back. A grant past that end is not renewed.
func TestCeilingAtEachCall(t *testing.T) {
	s, c := testStore(t)
	tok, g := create(t, s, testTerms()) // 90 days, from start, in UTC
	policyOf(t, s, func(p *Policy) { p.MaxDays = 7 })
	bound := time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC)
	if d, _ := s.Door(); !d.End(g).Equal(bound) {
		t.Fatalf("end %v", d.End(g))
	}
	c.t = bound.Add(-time.Second)
	checkAccepted(t, s, tok.Reveal(), anywhere)
	c.t = bound
	checkRefused(t, s, tok.Reveal(), anywhere, ReasonCeiling, g.ID)
	if _, err := s.Renew(g.ID, "acc-a", Span(24*time.Hour)); !errors.Is(err, ErrNotLive) {
		t.Fatalf("renewed past the ceiling: %v", err)
	}
	policyOf(t, s, func(p *Policy) { p.MaxDays = 365 })
	checkAccepted(t, s, tok.Reveal(), anywhere)
	if d, _ := s.Door(); !d.End(g).Equal(g.Expires) {
		t.Fatalf("end %v, not %v", d.End(g), g.Expires)
	}
}

// A grant made to the last day the ceiling allows, in the account's zone, keeps that whole day.
func TestCeilingKeepsTheLastDay(t *testing.T) {
	s, c := testStore(t)
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	policyOf(t, s, func(p *Policy) { p.MaxDays = 7 })
	tok, g, err := s.Create(testTerms(), []byte(asp), Lifetime{Until: "2026-11-21", Zone: paris})
	if err != nil {
		t.Fatal(err)
	}
	end := time.Date(2026, 11, 21, 23, 0, 0, 0, time.UTC)
	if d, _ := s.Door(); !g.Expires.Equal(end) || !d.End(g).Equal(end) {
		t.Fatalf("expires %v, end %v", g.Expires, d.End(g))
	}
	c.t = end.Add(-time.Second)
	checkAccepted(t, s, tok.Reveal(), anywhere)
	c.t = end
	checkRefused(t, s, tok.Reveal(), anywhere, ReasonExpired, g.ID)
}

// Create refuses a grant past the ceiling, or reaching shares its domain does not offer, and writes
// nothing of it.
func TestCreateWithinThePolicy(t *testing.T) {
	s, _ := testStore(t)
	policyOf(t, s, func(p *Policy) { p.MaxDays = 7 })
	for name, c := range map[string]struct {
		terms Terms
		life  Lifetime
		want  error
	}{
		"eight days":            {termsNamed(t, "a", false), Span(8 * 24 * time.Hour), ErrOverCeiling},
		"the eighth day":        {termsNamed(t, "b", false), Lifetime{Until: "2026-11-22"}, ErrOverCeiling},
		"shares not offered":    {termsNamed(t, "c", true), Span(24 * time.Hour), ErrSharesForbidden},
		"seven days":            {termsNamed(t, "d", false), Span(7 * 24 * time.Hour), nil},
		"the seventh day":       {termsNamed(t, "e", false), Lifetime{Until: "2026-11-21"}, nil},
		"to the end of the day": {termsNamed(t, "f", false), Span(7*24*time.Hour + 14*time.Hour - time.Second), nil},
	} {
		_, g, err := s.Create(c.terms, []byte(asp), c.life)
		if !errors.Is(err, c.want) || (err == nil) != (g != nil) {
			t.Errorf("%s: %v %+v", name, err, g)
		}
	}
	all, _, err := s.List()
	if err != nil || len(all) != 3 {
		t.Fatalf("%d grants: %v", len(all), err)
	}
	if got := listed(t, s, "acc-a"); len(got) != 3 {
		t.Fatalf("activation %v", got)
	}
	policyOf(t, s, func(p *Policy) { p.Shares = true })
	if _, _, err := s.Create(termsNamed(t, "c", true), []byte(asp), Span(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
}

// Renew counts the ceiling from now, and leaves a grant it refuses as it was.
func TestRenewWithinThePolicy(t *testing.T) {
	s, c := testStore(t)
	policyOf(t, s, func(p *Policy) { p.MaxDays = 7; p.Shares = true })
	_, g, err := s.Create(termsNamed(t, "avec", true), []byte(asp), Span(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	c.t = start.Add(12 * time.Hour)
	if _, err := s.Renew(g.ID, "acc-a", Span(8*24*time.Hour)); !errors.Is(err, ErrOverCeiling) {
		t.Fatalf("renewed past the ceiling: %v", err)
	}
	if now, _ := s.load(g.ID); !now.Expires.Equal(g.Expires) || !now.PeriodStart.Equal(g.PeriodStart) {
		t.Fatalf("changed: %+v", now)
	}
	renewed, err := s.Renew(g.ID, "acc-a", Span(7*24*time.Hour))
	if err != nil || !renewed.PeriodStart.Equal(c.t) {
		t.Fatalf("%v %+v", err, renewed)
	}
	// Shares withdrawn without the revocation of ChangePolicy, as between a call's reading of the
	// grant and of the door.
	withdrawShares(t, s)
	if _, err := s.Renew(g.ID, "acc-a", Span(24*time.Hour)); !errors.Is(err, ErrSharesForbidden) {
		t.Fatalf("renewed with shares withdrawn: %v", err)
	}
}

// withdrawShares writes the door of example.org without shares, and revokes nothing.
func withdrawShares(t *testing.T, s *Store) {
	t.Helper()
	err := s.changeDoor(s.doorOnly, func(d *Door) error {
		_, err := d.changePolicy("example.org", func(p Policy) Policy { p.Shares = false; return p })
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A policy that withdraws the shares revokes, in the same change, the grants of the domain that
// reach them: those of other domains, and those without shares, stay. A change of the ceiling
// alone revokes nothing.
func TestSharesWithdrawnRevoke(t *testing.T) {
	s, _ := testStore(t)
	policyOf(t, s, func(p *Policy) { p.Shares = true })
	if _, err := s.OpenDomain("example.net", Policy{Shares: true, MaxDays: 365}); err != nil {
		t.Fatal(err)
	}
	if err := s.Activate("acc-b", "b@example.net"); err != nil {
		t.Fatal(err)
	}
	withShares, gs := create(t, s, termsNamed(t, "avec", true))
	without, _ := create(t, s, termsNamed(t, "sans", false))
	other := Terms{Account: "acc-b", Address: "b@example.net", Name: "ailleurs", Scopes: testTerms().Scopes, Caps: DefaultCaps, Shares: true}
	elsewhere, _ := create(t, s, other)

	c := policyOf(t, s, func(p *Policy) { p.MaxDays = 30 })
	if len(c.Revoked) != 0 {
		t.Fatalf("the ceiling revoked %v", c.Revoked)
	}
	c = policyOf(t, s, func(p *Policy) { p.Shares = false })
	if c.Why != RevokedDomainPolicy || len(c.Revoked) != 1 || c.Revoked[0].ID != gs.ID {
		t.Fatalf("%+v", c)
	}
	checkRefused(t, s, withShares.Reveal(), anywhere, ReasonUnknown, gs.ID)
	checkAccepted(t, s, without.Reveal(), anywhere)
	checkAccepted(t, s, elsewhere.Reveal(), anywhere)
	if slices.Contains(listed(t, s, "acc-a"), gs.ID) {
		t.Fatal("the revoked grant stays in the activation")
	}
	// Offered again, the shares give nothing back.
	policyOf(t, s, func(p *Policy) { p.Shares = true })
	checkRefused(t, s, withShares.Reveal(), anywhere, ReasonUnknown, gs.ID)
}

// Shares withdrawn without their revocation, as between a call's reading of the grant and of the
// door: the call is refused all the same.
func TestSharesWithdrawnAtEachCall(t *testing.T) {
	s, _ := testStore(t)
	policyOf(t, s, func(p *Policy) { p.Shares = true })
	tok, g := create(t, s, termsNamed(t, "avec", true))
	without, _ := create(t, s, termsNamed(t, "sans", false))
	withdrawShares(t, s)
	checkRefused(t, s, tok.Reveal(), anywhere, ReasonDomainPolicy, g.ID)
	checkAccepted(t, s, without.Reveal(), anywhere)
}
