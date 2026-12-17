package grant

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // Europe/Paris, wherever the tests run
)

func TestLifetimes(t *testing.T) {
	if DefaultLifetime != 90*24*time.Hour || MaxLifetime != 365*24*time.Hour || MaxDays != 365 {
		t.Fatalf("default %v, max %v, %d days", DefaultLifetime, MaxLifetime, MaxDays)
	}
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 14, 23, 30, 0, 0, time.UTC) // already the 15th in Paris
	for what, c := range map[string]struct {
		life  Lifetime
		end   time.Time
		zone  string
		valid bool
	}{
		"span":                 {Span(time.Hour), now.Add(time.Hour), "UTC", true},
		"span at the max":      {Span(MaxLifetime), now.Add(MaxLifetime), "UTC", true},
		"span in a zone":       {Lifetime{Span: time.Hour, Zone: paris}, now.Add(time.Hour), "Europe/Paris", true},
		"span zero":            {Span(0), time.Time{}, "", false},
		"span negative":        {Span(-time.Second), time.Time{}, "", false},
		"span past the max":    {Span(MaxLifetime + time.Second), time.Time{}, "", false},
		"neither":              {Lifetime{Zone: paris}, time.Time{}, "", false},
		"both":                 {Lifetime{Span: time.Hour, Until: "2026-11-20", Zone: paris}, time.Time{}, "", false},
		"tomorrow in UTC":      {Lifetime{Until: "2026-11-15"}, time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC), "UTC", true},
		"today in Paris":       {Lifetime{Until: "2026-11-15", Zone: paris}, time.Time{}, "", false},
		"tomorrow in Paris":    {Lifetime{Until: "2026-11-16", Zone: paris}, time.Date(2026, 11, 16, 23, 0, 0, 0, time.UTC), "Europe/Paris", true},
		"summer in Paris":      {Lifetime{Until: "2027-07-01", Zone: paris}, time.Date(2027, 7, 1, 22, 0, 0, 0, time.UTC), "Europe/Paris", true},
		"the last day":         {Lifetime{Until: "2027-11-15", Zone: paris}, time.Date(2027, 11, 15, 23, 0, 0, 0, time.UTC), "Europe/Paris", true},
		"past the last day":    {Lifetime{Until: "2027-11-16", Zone: paris}, time.Time{}, "", false},
		"yesterday":            {Lifetime{Until: "2026-11-13"}, time.Time{}, "", false},
		"day not padded":       {Lifetime{Until: "2026-11-9", Zone: paris}, time.Time{}, "", false},
		"day that is not":      {Lifetime{Until: "2027-02-30", Zone: paris}, time.Time{}, "", false},
		"day and hour":         {Lifetime{Until: "2026-11-20T10:00:00Z"}, time.Time{}, "", false},
		"the machine's zone":   {Lifetime{Until: "2026-11-20", Zone: time.Local}, time.Time{}, "", false},
		"a zone without name":  {Lifetime{Until: "2026-11-20", Zone: time.FixedZone("UTC+1", 3600)}, time.Time{}, "", false},
		"a zone not in the db": {Lifetime{Span: time.Hour, Zone: time.FixedZone("Mars/Olympus", 0)}, time.Time{}, "", false},
	} {
		end, zone, err := c.life.end(now)
		switch {
		case c.valid && (err != nil || !end.Equal(c.end) || end.Location() != time.UTC || zone != c.zone):
			t.Errorf("%s: %v %q %v, want %v %q", what, end, zone, err, c.end, c.zone)
		case !c.valid && (!errors.Is(err, ErrInvalid) || !end.IsZero() || zone != ""):
			t.Errorf("%s: %v %q %v, want refused", what, end, zone, err)
		}
	}
}

func TestPasswordChanged(t *testing.T) {
	for v, valid := range map[string]bool{
		"":                         true,
		"20261120134354.123Z":      true,
		"20261120134354.000Z":      true,
		"20261120134354Z":          true,
		"20201120143611Z":          true,
		"20261320134354Z":          false,
		"20261120134360Z":          false,
		"20261120134354":           false,
		"20261120134354.Z":         false,
		"2026112013435Z":           false,
		"20261120134354.123456Z":   false,
		"20261120134354.12Z":       false,
		"20261320134354.123Z":      false,
		"20261120134354.123+0100":  false,
		"2026-11-20T13:43:54.123Z": false,
		" 20261120134354.123Z":     false,
	} {
		terms := testTerms()
		terms.PasswordChanged = v
		if err := terms.Validate(); (err == nil) != valid || (err != nil && !errors.Is(err, ErrInvalid)) {
			t.Errorf("%q: %v", v, err)
		}
		// What a grant can seal: a date in one of the two forms, never an empty one.
		if PasswordChangedKnown(v) != (valid && v != "") {
			t.Errorf("%q known: %v", v, PasswordChangedKnown(v))
		}
	}
	long := strings.Repeat("9", 40)
	terms := testTerms()
	terms.PasswordChanged = long
	if err := terms.Validate(); !errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), long) {
		t.Errorf("a long value: %v", err)
	}
}

// A day ends at the first instant of a later day, in the zone, whatever a change of offset does to
// the midnight in between. The days are past ones: the zone database no longer changes them.
func TestDayEnd(t *testing.T) {
	for _, c := range []struct {
		zone, day string
		end       time.Time
	}{
		{"UTC", "2026-11-15", time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)},
		{"Europe/Paris", "2026-11-15", time.Date(2026, 11, 15, 23, 0, 0, 0, time.UTC)},
		{"Europe/Paris", "2026-03-28", time.Date(2026, 3, 28, 23, 0, 0, 0, time.UTC)}, // the change at 2:00 leaves midnight
		{"Europe/Paris", "2026-03-29", time.Date(2026, 3, 29, 22, 0, 0, 0, time.UTC)}, // a day of 23 hours
		// A change at midnight skips it: the next day starts at the change, an hour after the
		// midnight of the old offset.
		{"America/Santiago", "2020-09-05", time.Date(2020, 9, 6, 4, 0, 0, 0, time.UTC)},
		{"America/Havana", "2020-03-07", time.Date(2020, 3, 8, 5, 0, 0, 0, time.UTC)},
		{"America/Asuncion", "2020-10-03", time.Date(2020, 10, 4, 4, 0, 0, 0, time.UTC)},
		{"Asia/Beirut", "2020-03-28", time.Date(2020, 3, 28, 22, 0, 0, 0, time.UTC)},
		// A change at 1:00 back to midnight repeats it: the first one ends the day.
		{"Africa/Tunis", "1977-09-23", time.Date(1977, 9, 23, 22, 0, 0, 0, time.UTC)},
		// The 30th of December 2011 never was in Apia: the 29th ends with the 31st's start, and so
		// does the 30th, a day without an instant.
		{"Pacific/Apia", "2011-12-29", time.Date(2011, 12, 30, 10, 0, 0, 0, time.UTC)},
		{"Pacific/Apia", "2011-12-30", time.Date(2011, 12, 30, 10, 0, 0, 0, time.UTC)},
	} {
		zone, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Fatal(err)
		}
		day, _ := time.Parse(time.DateOnly, c.day)
		if got := dayEnd(day, zone); !got.Equal(c.end) || got.Location() != time.UTC {
			t.Errorf("%s %s: %v, want %v", c.zone, c.day, got, c.end)
		}
	}
	// Until ends there too.
	santiago, _ := time.LoadLocation("America/Santiago")
	end, zone, err := Lifetime{Until: "2020-09-05", Zone: santiago}.end(time.Date(2020, 9, 1, 12, 0, 0, 0, time.UTC))
	if err != nil || !end.Equal(time.Date(2020, 9, 6, 4, 0, 0, 0, time.UTC)) || zone != "America/Santiago" {
		t.Errorf("until in Santiago: %v %q %v", end, zone, err)
	}
}

// For every day of zones that change their offset at midnight, back or forth, or by half an hour,
// or skipped a day: the instant before the end is on that day or before, the end on a later one.
func TestDayEndEveryDay(t *testing.T) {
	for _, name := range []string{"UTC", "Europe/Paris", "America/Santiago", "America/Havana", "America/Asuncion", "Asia/Beirut",
		"Africa/Tunis", "Antarctica/Casey", "Pacific/Apia", "Australia/Lord_Howe", "Pacific/Chatham", "Africa/Monrovia"} {
		zone, err := time.LoadLocation(name)
		if err != nil {
			t.Fatal(err)
		}
		dateOf := func(t time.Time) time.Time {
			y, m, d := t.In(zone).Date()
			return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
		}
		for day := time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC); day.Year() < 2038; day = day.AddDate(0, 0, 1) {
			end := dayEnd(day, zone)
			if dateOf(end.Add(-time.Nanosecond)).After(day) || !dateOf(end).After(day) {
				t.Fatalf("%s %s: ends %v (%v)", name, day.Format(time.DateOnly), end, end.In(zone))
			}
		}
	}
}

// readFile gives a grant's file as the store wrote it.
func readFile(t *testing.T, s *Store, id string) file {
	t.Helper()
	raw, err := os.ReadFile(s.path(id))
	if err != nil {
		t.Fatal(err)
	}
	var f file
	if err := strictJSON(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func writeFile(t *testing.T, s *Store, f file) {
	t.Helper()
	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.path(f.ID), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A grant made with an MCP secret says so in its sealed terms; one made with an application password writes
// no such member, so that its file is byte for byte what it was before.
func TestCredentialIsSealed(t *testing.T) {
	s, _ := testStore(t)
	terms := testTerms()
	tok, g := create(t, s, terms)
	if g.UsesSecret() || strings.Contains(string(readFile(t, s, g.ID).Terms), "credential") {
		t.Fatalf("an application-password grant says %q: %s", g.Credential, readFile(t, s, g.ID).Terms)
	}
	if _, _, err := s.Check(tok.Reveal(), anywhere); err != nil {
		t.Fatal(err)
	}
	terms = testTerms()
	terms.Name, terms.Credential = "Secret", CredentialSecret
	tok, g = create(t, s, terms)
	f := readFile(t, s, g.ID)
	if !g.UsesSecret() || !strings.Contains(string(f.Terms), `"credential": "mcp"`) {
		t.Fatalf("%q: %s", g.Credential, f.Terms)
	}
	if got, _, err := s.Check(tok.Reveal(), anywhere); err != nil || !got.UsesSecret() {
		t.Fatalf("%+v %v", got, err)
	}
	// The seal binds it: a file that says application password no longer opens.
	var sealed Terms
	json.Unmarshal(f.Terms, &sealed)
	sealed.Credential = ""
	f.Terms, _ = json.Marshal(sealed)
	writeFile(t, s, f)
	if _, _, err := s.Check(tok.Reveal(), anywhere); err == nil {
		t.Fatal("the credential changed beside the seal, and the token still opens")
	}
	terms = testTerms()
	terms.Name, terms.Credential = "Autre", "password"
	if _, _, err := s.Create(terms, []byte("x"), Span(time.Hour)); err == nil {
		t.Fatal("an unknown credential was taken")
	}
	// A grant of the Go core says so too, and is neither of the others.
	terms = testTerms()
	terms.Name, terms.Credential = "Coeur", CredentialCore
	tok, g = create(t, s, terms)
	f = readFile(t, s, g.ID)
	if !g.OnCore() || g.UsesSecret() || !strings.Contains(string(f.Terms), `"credential": "zcsng"`) {
		t.Fatalf("%q: %s", g.Credential, f.Terms)
	}
	if got, _, err := s.Check(tok.Reveal(), anywhere); err != nil || !got.OnCore() {
		t.Fatalf("%+v %v", got, err)
	}
	sealed = Terms{}
	json.Unmarshal(f.Terms, &sealed)
	sealed.Credential = CredentialSecret
	f.Terms, _ = json.Marshal(sealed)
	writeFile(t, s, f)
	if _, _, err := s.Check(tok.Reveal(), anywhere); err == nil {
		t.Fatal("a grant of the core turned into one of Zimbra beside the seal, and the token still opens")
	}
}

func TestCreateWritesVersion2(t *testing.T) {
	s, _ := testStore(t)
	policyOf(t, s, func(p *Policy) { p.Shares = true })
	terms := testTerms()
	terms.Shares, terms.PasswordChanged = true, "20261114095501.042Z"
	tok, g := create(t, s, terms)
	if g.version != 2 || !g.PeriodStart.Equal(start) || !g.PeriodStart.Equal(g.Created) || g.Zone != "UTC" ||
		!g.NoticeSent.IsZero() || !g.ReminderSent.IsZero() {
		t.Fatalf("%+v", g)
	}
	f := readFile(t, s, g.ID)
	if f.Version != 2 || !f.PeriodStart.Equal(start) || f.Zone != "UTC" {
		t.Fatalf("%+v", f)
	}
	got, _, err := s.Check(tok.Reveal(), anywhere)
	if err != nil || !got.Shares || got.PasswordChanged != "20261114095501.042Z" || got.Zone != "UTC" {
		t.Fatalf("%+v %v", got, err)
	}
	// The terms are the seal's additional data: a file that says shares no longer opens.
	var sealed Terms
	json.Unmarshal(f.Terms, &sealed)
	sealed.Shares = false
	f.Terms, _ = json.Marshal(sealed)
	writeFile(t, s, f)
	if _, _, err := s.Check(tok.Reveal(), anywhere); err == nil {
		t.Fatal("terms changed beside the seal, and the token still opens")
	}
}

func TestVersion2IsReadStrictly(t *testing.T) {
	s, _ := testStore(t)
	_, g := create(t, s, testTerms())
	good := readFile(t, s, g.ID)
	enc := func(change func(*file)) []byte {
		c := good
		change(&c)
		out, _ := json.Marshal(c)
		return out
	}
	for what, change := range map[string]func(*file){
		"in Paris":         func(f *file) { f.Zone = "Europe/Paris" },
		"notice sent":      func(f *file) { f.NoticeSent = start.Add(time.Hour) },
		"reminder sent":    func(f *file) { f.NoticeSent, f.ReminderSent = start.Add(time.Hour), start.Add(2*time.Hour) },
		"a later period":   func(f *file) { f.PeriodStart = start.Add(24 * time.Hour) },
		"notice at once":   func(f *file) { f.NoticeSent = start },
		"reminder at once": func(f *file) { f.NoticeSent, f.ReminderSent = start, start },
		"as it was saved":  func(*file) {},
	} {
		if _, err := decode(g.ID, enc(change)); err != nil {
			t.Errorf("witness %s: %v", what, err)
		}
	}
	for what, change := range map[string]func(*file){
		"version 3":                  func(f *file) { f.Version = 3 },
		"period before the creation": func(f *file) { f.PeriodStart = start.Add(-time.Second) },
		"period from the end":        func(f *file) { f.PeriodStart = f.Expires },
		"period past the end":        func(f *file) { f.PeriodStart = f.Expires.Add(time.Hour) },
		"notice before the period":   func(f *file) { f.NoticeSent = start.Add(-time.Second) },
		"reminder before the period": func(f *file) {
			f.PeriodStart, f.NoticeSent, f.ReminderSent = start.Add(time.Hour), start.Add(2*time.Hour), start
		},
		"reminder without notice": func(f *file) { f.ReminderSent = start.Add(time.Hour) },
		"reminder before notice":  func(f *file) { f.NoticeSent, f.ReminderSent = start.Add(2*time.Hour), start.Add(time.Hour) },
		"no period":               func(f *file) { f.PeriodStart = time.Time{} },
		"no zone":                 func(f *file) { f.Zone = "" },
		"the machine's":           func(f *file) { f.Zone = "Local" },
		"no such zone":            func(f *file) { f.Zone = "Mars/Olympus" },
		"a zone path":             func(f *file) { f.Zone = "../../etc/passwd" },
		"a long zone":             func(f *file) { f.Zone = "Europe/" + strings.Repeat("x", 60) },
		"a zone in control":       func(f *file) { f.Zone = "Europe/Paris\n" },
	} {
		if _, err := decode(g.ID, enc(change)); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", what, err)
		}
	}
	var raw map[string]json.RawMessage
	json.Unmarshal(enc(func(*file) {}), &raw)
	raw["period_end"] = json.RawMessage(`"2027-01-01T00:00:00Z"`)
	unknown, _ := json.Marshal(raw)
	if _, err := decode(g.ID, unknown); !errors.Is(err, ErrCorrupt) {
		t.Errorf("an unknown field: %v", err)
	}
}

// toVersion1 rewrites a grant's file as the gateway before wrote it: the same terms, sealed the
// same, without anything of version 2.
func toVersion1(t *testing.T, s *Store, id string) {
	t.Helper()
	f := readFile(t, s, id)
	f.Version, f.PeriodStart, f.Zone, f.NoticeSent, f.ReminderSent = 1, time.Time{}, "", time.Time{}, time.Time{}
	writeFile(t, s, f)
}

func assertVersion1(t *testing.T, s *Store, id, after string) {
	t.Helper()
	raw, err := os.ReadFile(s.path(id))
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"period_start", "zone", "notice_sent", "reminder_sent", "shares", "password_changed"} {
		if bytes.Contains(raw, []byte(`"`+field+`"`)) {
			t.Fatalf("after %s: %s in a file of version 1", after, field)
		}
	}
	if f := readFile(t, s, id); f.Version != 1 {
		t.Fatalf("after %s: version %d", after, f.Version)
	}
}

func TestVersion1IsKept(t *testing.T) {
	s, c := testStore(t)
	tok, g := create(t, s, testTerms())
	toVersion1(t, s, g.ID)
	got, _, err := s.Check(tok.Reveal(), anywhere)
	if err != nil || got.version != 1 || !got.PeriodStart.IsZero() || got.Zone != "" {
		t.Fatalf("%+v %v", got, err)
	}
	c.t = start.Add(time.Hour)
	if err := s.Touch(g.ID, anywhere); err != nil {
		t.Fatal(err)
	}
	assertVersion1(t, s, g.ID, "Touch")
	paris, _ := time.LoadLocation("Europe/Paris")
	renewed, err := s.Renew(g.ID, "acc-a", Lifetime{Until: "2026-12-31", Zone: paris})
	if err != nil || renewed.version != 1 || !renewed.PeriodStart.IsZero() || renewed.Zone != "" ||
		!renewed.Expires.Equal(time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC)) {
		t.Fatalf("%+v %v", renewed, err)
	}
	assertVersion1(t, s, g.ID, "Renew")
	if err := s.MarkDead(g.ID, "account.AUTH_FAILED"); err != nil {
		t.Fatal(err)
	}
	assertVersion1(t, s, g.ID, "MarkDead")

	// A file of version 1 with anything of version 2 is not one the gateway before wrote.
	other := testTerms()
	other.Name = "Autre outil"
	_, h := create(t, s, other)
	toVersion1(t, s, h.ID)
	v1 := readFile(t, s, h.ID)
	enc := func(change func(*file)) []byte {
		c := v1
		change(&c)
		out, _ := json.Marshal(c)
		return out
	}
	terms := func(change func(*Terms)) func(*file) {
		return func(f *file) {
			var t Terms
			json.Unmarshal(f.Terms, &t)
			change(&t)
			f.Terms, _ = json.Marshal(t)
		}
	}
	for what, change := range map[string]func(*file){
		"a period":         func(f *file) { f.PeriodStart = start },
		"a zone":           func(f *file) { f.Zone = "UTC" },
		"a notice":         func(f *file) { f.NoticeSent = start },
		"a reminder":       func(f *file) { f.ReminderSent = start },
		"shares":           terms(func(t *Terms) { t.Shares = true }),
		"a password check": terms(func(t *Terms) { t.PasswordChanged = "20261114095501.042Z" }),
	} {
		if _, err := decode(h.ID, enc(change)); !errors.Is(err, ErrCorrupt) {
			t.Errorf("version 1 with %s: %v", what, err)
		}
	}
}

func TestRenewStartsAPeriod(t *testing.T) {
	s, c := testStore(t)
	_, g := create(t, s, testTerms())
	f := readFile(t, s, g.ID)
	f.NoticeSent, f.ReminderSent = start.Add(80*24*time.Hour), start.Add(85*24*time.Hour)
	writeFile(t, s, f)
	c.t = start.Add(86*24*time.Hour + 30*time.Minute + 500*time.Millisecond)
	now := c.t.Truncate(time.Second)
	paris, _ := time.LoadLocation("Europe/Paris")
	renewed, err := s.Renew(g.ID, "acc-a", Lifetime{Until: "2027-06-30", Zone: paris})
	if err != nil {
		t.Fatal(err)
	}
	f = readFile(t, s, g.ID)
	if renewed.version != 2 || !renewed.PeriodStart.Equal(now) || renewed.Zone != "Europe/Paris" ||
		!renewed.NoticeSent.IsZero() || !renewed.ReminderSent.IsZero() || !renewed.Created.Equal(start) ||
		!renewed.Expires.Equal(time.Date(2027, 6, 30, 22, 0, 0, 0, time.UTC)) {
		t.Fatalf("%+v", renewed)
	}
	if f.Version != 2 || !f.PeriodStart.Equal(now) || f.Zone != "Europe/Paris" || !f.NoticeSent.IsZero() ||
		!f.ReminderSent.IsZero() || !f.Expires.Equal(renewed.Expires) {
		t.Fatalf("file: %+v", f)
	}
	// A refused renewal starts nothing.
	before, _ := os.ReadFile(s.path(g.ID))
	if _, err := s.Renew(g.ID, "acc-a", Lifetime{Until: "2026-01-01", Zone: paris}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(s.path(g.ID)); !bytes.Equal(after, before) {
		t.Fatal("a refused renewal changed the file")
	}
	// MarkDead keeps the period.
	if err := s.MarkDead(g.ID, "account.AUTH_FAILED"); err != nil {
		t.Fatal(err)
	}
	if f := readFile(t, s, g.ID); f.Version != 2 || !f.PeriodStart.Equal(now) || f.Zone != "Europe/Paris" {
		t.Fatalf("after MarkDead: %+v", f)
	}
}

// madeHere lists a grant in its account's current activation, as Create does: a grant written by
// the gateway before, put in a store of today.
func madeHere(t *testing.T, s *Store, account, id string) {
	t.Helper()
	err := s.locked(func() error {
		door, err := s.doorFor(account)
		if err != nil {
			return err
		}
		before := door.clone()
		door.made(account, id, func(string) bool { return true })
		w, err := s.prepareDoor(before, door, false)
		if err != nil {
			return err
		}
		return s.applyDoor(w)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// testdata/v1 is a grant written by the store before version 2 (that of c5dcc9cc^), with its token:
// created at start, used an hour later. The store of today reads it, opens it, and writes it back in
// version 1, its terms to the byte: they are its seal's additional data.
func TestVersion1FromBefore(t *testing.T) {
	frozen, err := os.ReadFile("testdata/v1/grant.json")
	if err != nil {
		t.Fatal(err)
	}
	rawToken, err := os.ReadFile("testdata/v1/token")
	if err != nil {
		t.Fatal(err)
	}
	presented := strings.TrimSpace(string(rawToken))
	var old file
	if err := strictJSON(frozen, &old); err != nil || old.Version != 1 {
		t.Fatalf("%d %v", old.Version, err)
	}
	// Read and written again as it is, to the byte.
	g, err := decode(old.ID, frozen)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := g.encode(); err != nil || !bytes.Equal(again, frozen) {
		t.Fatalf("written back otherwise: %v\n%s\n%s", err, again, frozen)
	}

	s, c := testStore(t)
	if err := os.WriteFile(s.path(old.ID), frozen, 0o600); err != nil {
		t.Fatal(err)
	}
	madeHere(t, s, "acc-a", old.ID)
	c.t = start.Add(2 * time.Hour)
	from := netip.MustParseAddr("198.51.100.20")
	same := func(after string) {
		t.Helper()
		assertVersion1(t, s, old.ID, after)
		f := readFile(t, s, old.ID)
		if !bytes.Equal(f.Terms, old.Terms) || !bytes.Equal(f.Sum, old.Sum) || !bytes.Equal(f.Sealed, old.Sealed) {
			t.Fatalf("after %s: the terms, the digest or the seal changed", after)
		}
	}
	open := func(after string) {
		t.Helper()
		got, tok, err := s.Check(presented, from)
		if err != nil {
			t.Fatalf("after %s: %v", after, err)
		}
		defer tok.Clear()
		password, err := s.Password(got, tok)
		if err != nil || string(password) != asp || got.version != 1 || got.Name != "Outil d'avant" ||
			!got.Created.Equal(start) || got.Perimeter.Window != 30*24*time.Hour || got.AllowedFrom != "198.51.100.0/24" {
			t.Fatalf("after %s: %+v %v", after, got, err)
		}
	}
	open("nothing")
	if err := s.Touch(old.ID, from); err != nil {
		t.Fatal(err)
	}
	same("Touch")
	if f := readFile(t, s, old.ID); !f.LastUsed.Equal(c.t) {
		t.Fatalf("Touch: %v", f.LastUsed)
	}
	open("Touch")
	if _, err := s.Renew(old.ID, "acc-a", Span(DefaultLifetime)); err != nil {
		t.Fatal(err)
	}
	same("Renew")
	open("Renew")
	if err := s.MarkDead(old.ID, "account.AUTH_FAILED"); err != nil {
		t.Fatal(err)
	}
	same("MarkDead")
	if _, _, err := s.Check(presented, from); err == nil {
		t.Fatal("dead, and still served")
	}
}

// The store writes only what it reads back: the clock gone back before a grant's creation, a
// renewal would start its period before it; it is refused, the file left as it was, and the grant
// still serves.
func TestSaveWritesWhatItReads(t *testing.T) {
	s, c := testStore(t)
	tok, g := create(t, s, testTerms())
	before, err := os.ReadFile(s.path(g.ID))
	if err != nil {
		t.Fatal(err)
	}
	c.t = start.Add(-time.Hour)
	if renewed, err := s.Renew(g.ID, "acc-a", Span(DefaultLifetime)); err == nil || errors.Is(err, ErrCorrupt) || renewed != nil {
		t.Fatalf("%+v %v", renewed, err)
	}
	if after, _ := os.ReadFile(s.path(g.ID)); !bytes.Equal(after, before) {
		t.Fatal("the file changed")
	}
	if _, back, err := s.Check(tok.Reveal(), anywhere); err != nil {
		t.Fatal(err)
	} else {
		back.Clear()
	}
}
