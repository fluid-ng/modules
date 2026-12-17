// SPDX-License-Identifier: AGPL-3.0-or-later

// Package grant keeps what a token lets a client do: on which account, with which tools, on which
// mail, until when, and from where. A grant lives in one file under the gateway's state directory.
// The file holds the SHA-256 of the token's secret and the application password sealed with a key
// derived from that secret, never the secret itself: a stolen store opens nothing, since only the
// client that holds the token can unseal the password.
//
// The grant's terms (account, address, name, scopes, perimeter, caps, allowed network, shares, the
// account's password change date, creation) are the seal's additional data. A file edited by hand to widen them no longer unseals, and every
// check of its token is refused from then on.
//
// What the state directory does not protect: whoever can write it (root, or the gateway's user)
// can open a closed door, push back an expiry, and put back from a copy a grant that was revoked,
// but never widen what a token opens. Revoking a grant removes its file, not the application
// password in the account: that one is no longer usable without the file, and it goes when the
// account removes it.
//
// Check reads the grant and the door at every call: nothing is kept in memory from one call to
// the next, so a door closed or a grant revoked refuses the very next call.
//
// Every refusal is a *Refusal that wraps ErrRefused, whatever its cause: the door answers them all
// in the same way, and the cause goes to its log.
package grant

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/gateway/perimeter"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

const (
	// DefaultLifetime is the lifetime proposed at creation.
	DefaultLifetime = 90 * 24 * time.Hour
	// MaxLifetime bounds a lifetime from an instant: 365 days, never a calendar year, which may last
	// 366.
	MaxLifetime = MaxDays * 24 * time.Hour
	// MaxDays bounds a lifetime to the end of a day: today plus MaxDays at the latest, in the
	// account's time zone.
	MaxDays = 365
)

// AppPasswordPrefix starts the name of every application password the gateway creates: the user
// sees it in the list of the account's application passwords.
const AppPasswordPrefix = "MCP — "

// maxName bounds a grant's name, in characters.
const maxName = 64

// Caps bound what one token can take out, and the load it puts on the mailbox server.
type Caps struct {
	PerMinute   int   `json:"per_minute"`    // calls per minute
	BytesPerDay int64 `json:"bytes_per_day"` // bytes answered per day
}

// DefaultCaps are the starting values of the framing (to be measured).
var DefaultCaps = Caps{PerMinute: 60, BytesPerDay: 50_000_000}

// maxCaps bounds what a grant may ask: ten times the starting values.
var maxCaps = Caps{PerMinute: 600, BytesPerDay: 500_000_000}

// Terms are what the user consented to. They never change once the grant is written: renewing
// moves the end date only, and widening means a new grant.
type Terms struct {
	Account     string              `json:"account"`      // the core's account identifier
	Address     string              `json:"address"`      // the account's address at creation, lowercase
	Name        string              `json:"name"`         // the application's name, as the user gave it
	Scopes      []tools.Scope       `json:"scopes"`       // sorted, without repeats
	Perimeter   perimeter.Perimeter `json:"perimeter"`    // what mail it reaches
	Caps        Caps                `json:"caps"`         // what it may take out
	AllowedFrom string              `json:"allowed_from"` // the network the token is accepted from; "": anywhere
	// Shares lets the grant reach the folders shared with the account and mounted in it too
	// (version 2).
	Shares bool `json:"shares,omitempty"`
	// Credential is what the grant holds to open the account: in Zimbra, "" for an application
	// password, the one the first grants had, CredentialSecret for an MCP secret (McpAuthRequest),
	// which needs neither a second factor nor a class of service with application passwords; in the
	// Go core, CredentialCore, a secret of the gateway. A grant is made with one and keeps it
	// (version 2).
	Credential string `json:"credential,omitempty"`
	// PasswordChanged is the account's zimbraPasswordModifiedTime at creation, as the core wrote it,
	// in PasswordChangedLayout or PasswordChangedSeconds; "": the core gave none (version 2).
	PasswordChanged string    `json:"password_changed,omitempty"`
	Created         time.Time `json:"created"` // UTC, to the second
}

// The forms of the account's zimbraPasswordModifiedTime: PasswordChangedLayout, milliseconds
// included, as mailboxd writes it; PasswordChangedSeconds, to the second, as an account from an
// older version, or a value set by hand, may hold it (a hypothesis). The value is never read as a
// date: it is sealed as the core gives it and compared byte for byte, so that the same instant in
// the other form is another value. A value of another form is refused.
const (
	PasswordChangedLayout  = "20060102150405.000Z"
	PasswordChangedSeconds = "20060102150405Z"
)

// PasswordChangedKnown says whether a password change date, as the core gave it, is in one of the
// two forms: a grant can seal it.
func PasswordChangedKnown(v string) bool { return v != "" && checkPasswordChanged(v) == nil }

// checkPasswordChanged: empty, or a date in one of the two forms, exactly.
func checkPasswordChanged(v string) error {
	if v == "" {
		return nil
	}
	for _, layout := range []string{PasswordChangedLayout, PasswordChangedSeconds} {
		if len(v) == len(layout) {
			if d, err := time.Parse(layout, v); err == nil && d.Format(layout) == v {
				return nil
			}
		}
	}
	if len(v) > 32 {
		return invalid("password change date of %d bytes: in the form %s or %s", len(v), PasswordChangedLayout, PasswordChangedSeconds)
	}
	return invalid("password change date %q: in the form %s or %s", v, PasswordChangedLayout, PasswordChangedSeconds)
}

// A Lifetime says when a grant ends, counted from the instant it is written or renewed: Span from
// that instant, or the end of the day Until. Zone is the account's time zone: Until ends in it, and
// the grant keeps its name with the period, for the ceiling to count days in it.
type Lifetime struct {
	Span  time.Duration  // from the instant, up to MaxLifetime; 0 with Until
	Until string         // 2006-01-02: from tomorrow to today plus MaxDays, in Zone; "" with Span
	Zone  *time.Location // the account's, one that loads by its name; nil: UTC
}

// Span is a lifetime from the instant, in UTC.
func Span(d time.Duration) Lifetime { return Lifetime{Span: d} }

// end gives the instant a grant written at now is refused from, and the name of its zone. A day
// ends where the next one starts in the zone (dayEnd): its last second, 23:59:59, still serves.
func (l Lifetime) end(now time.Time) (time.Time, string, error) {
	name := "UTC"
	if l.Zone != nil {
		name = l.Zone.String()
	}
	// The machine's zone is refused by what it is, whatever its name: TZ names it after a zone of
	// the database.
	zone, err := loadZone(name)
	if err != nil || l.Zone == time.Local {
		return time.Time{}, "", invalid("time zone %q: one that loads by its name", name)
	}
	switch {
	case l.Until == "" && l.Span > 0 && l.Span <= MaxLifetime:
		return now.Add(l.Span), name, nil
	case l.Until != "" && l.Span == 0:
		day, err := time.Parse(time.DateOnly, l.Until)
		if err != nil || day.Format(time.DateOnly) != l.Until {
			return time.Time{}, "", invalid("end day %q: 2006-01-02", l.Until)
		}
		y, m, d := now.In(zone).Date()
		today := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
		if !day.After(today) || day.After(today.AddDate(0, 0, MaxDays)) {
			return time.Time{}, "", invalid("end day %s: from tomorrow to %d days from today, in %s", l.Until, MaxDays, name)
		}
		return dayEnd(day, zone), name, nil
	}
	return time.Time{}, "", invalid("lifetime: a span up to %v, or an end day", MaxLifetime)
}

// dayEnd is the instant a day ends in a zone, in UTC: the first instant whose wall clock in the
// zone is on a later day, which no longer serves. It is the next midnight, most days. Where a change
// of offset skips that midnight, it is the change, and the day keeps all its hours; where a change
// repeats it, the first of the two; where a change skips the next day whole, the change too.
// time.Date settles none of those: it leaves the offset of such an hour unsaid.
//
// The zone's periods are read in order from two days before: within one, the wall clock is the
// instant plus the period's offset, and no offset reaches a day and two hours.
func dayEnd(day time.Time, zone *time.Location) time.Time {
	y, m, d := day.Date()
	midnight := time.Date(y, m, d+1, 0, 0, 0, 0, time.UTC) // the next day's start, as a wall clock
	from := midnight.Add(-48 * time.Hour)
	for t := from; ; {
		at := t.In(zone)
		_, offset := at.Zone()
		start, end := at.ZoneBounds()
		if start.Before(from) {
			start = from
		}
		shift := time.Duration(offset) * time.Second
		if !start.Add(shift).Before(midnight) { // the period starts on a later day
			return start.UTC()
		}
		// A zone read from its rule rather than its list of transitions (the extension a slim database ends on) can
		// give an end that is not after the instant asked: Go's ZoneBounds near the end of a year. Such an end says no
		// change is known; waiting for it would never end.
		if reached := midnight.Add(-shift); end.IsZero() || !end.After(t) || reached.Before(end) {
			return reached.UTC()
		}
		t = end
	}
}

// maxZone bounds a time zone's name, in bytes.
const maxZone = 64

// zones are the time zones loaded so far, by name: a grant's is read at every check.
var zones sync.Map

// loadZone gives the time zone of this name: UTC, or one of the zone database. Never Local, which
// would depend on the machine.
func loadZone(name string) (*time.Location, error) {
	if z, ok := zones.Load(name); ok {
		return z.(*time.Location), nil
	}
	if name == "" || name == "Local" || len(name) > maxZone || !printable(name) {
		return nil, errors.New("grant: not the name of a time zone")
	}
	z, err := time.LoadLocation(name)
	if err != nil {
		return nil, err
	}
	zones.Store(name, z)
	return z, nil
}

// CredentialSecret is the Credential of a grant that opens the account with an MCP secret.
const CredentialSecret = "mcp"

// CredentialCore is the Credential of a grant that opens the account in the Go core, with a secret
// of the gateway (/gateway/secrets). Only a gateway on that core opens it, and only such a gateway
// writes it: a gateway on Zimbra never reads it as one of its own.
const CredentialCore = "zcsng"

// AppPasswordName is the name of the grant's application password, or of its MCP secret, in the
// account: both are made under the same name, and Credential says which it is.
func (t Terms) AppPasswordName() string { return AppPasswordPrefix + t.Name }

// UsesSecret says the grant opens the account with an MCP secret, not an application password.
func (t Terms) UsesSecret() bool { return t.Credential == CredentialSecret }

// OnCore says the grant opens the account in the Go core, with a secret of the gateway.
func (t Terms) OnCore() bool { return t.Credential == CredentialCore }

// Validate says whether Create would accept these terms, and writes nothing: the gateway's command
// asks it before it creates an application password in the account.
func (t Terms) Validate() error { return t.normalize() }

// Allows says whether the token may be presented from this address.
func (t Terms) Allows(from netip.Addr) bool {
	if t.AllowedFrom == "" {
		return true
	}
	// An invalid prefix contains no address, and an invalid address is in no prefix.
	p, _ := netip.ParsePrefix(t.AllowedFrom)
	return p.Contains(from.Unmap())
}

// Grant is one grant, as its file holds it.
type Grant struct {
	ID string
	Terms
	Expires  time.Time // refused from this second on
	LastUsed time.Time // zero: never used
	LastFrom string    // the address of the last use that had one
	Dead     string    // why the mailbox server refused the application password; "": alive
	// Calls are the tool calls of each day, as a later gateway counts them: this one does not count,
	// reads them strictly and writes them back as they are, so that a package put back does not
	// lose its grants.
	Calls []DayCalls
	// A grant of version 2 keeps its period too: its start, the creation or the last renewal, and
	// the name of the account's time zone then, which the ceiling counts days in; and when the
	// period's notice and its reminder went out (zero: not yet). A grant of version 1 has none of
	// them.
	PeriodStart  time.Time
	Zone         string
	NoticeSent   time.Time
	ReminderSent time.Time

	version int    // its file's: fileVersion from Create on, 1 for a grant written before
	terms   []byte // the terms as sealed, compact JSON: the seal's additional data
	sum     []byte // SHA-256 of the secret
	sealed  []byte // nonce, then the sealed application password
}

// DayCalls is how many tool calls a grant served, or refused, on one day, in UTC.
type DayCalls struct {
	Day string `json:"day"` // 2006-01-02
	N   int    `json:"n"`
}

// callDays is how many days of calls a grant keeps; maxDayCalls bounds one day's count.
const (
	callDays    = 30
	maxDayCalls = 1 << 24
)

// callsValid: dates, in order, each once, callDays at most, each count between 1 and maxDayCalls.
func callsValid(calls []DayCalls) bool {
	if len(calls) > callDays {
		return false
	}
	for i, c := range calls {
		if _, err := time.Parse(time.DateOnly, c.Day); err != nil || c.N < 1 || c.N > maxDayCalls || i > 0 && calls[i-1].Day >= c.Day {
			return false
		}
	}
	return true
}

// Live says whether the grant can still serve at now.
func (g *Grant) Live(now time.Time) bool { return g.Dead == "" && now.Before(g.Expires) }

// period is the start of the grant's period and its time zone, which the ceiling counts from. A
// grant of version 1 holds neither: its period starts at its creation, in UTC. A zone of version 2
// loads, as its file's reading checked (versionValid); UTC otherwise.
func (g *Grant) period() (time.Time, *time.Location) {
	start, zone := g.PeriodStart, time.UTC
	if start.IsZero() {
		start = g.Created
	}
	if z, err := loadZone(g.Zone); g.Zone != "" && err == nil {
		zone = z
	}
	return start, zone
}

// ErrInvalid says terms cannot make a grant. The message says which part.
var ErrInvalid = errors.New("grant: invalid")

// validAccountID checks an account's identifier in the core: printable, without space, 128 bytes at
// most.
func validAccountID(id string) error {
	if id == "" || len(id) > 128 || !printable(id) || strings.ContainsRune(id, ' ') {
		return invalid("account identifier %q", id)
	}
	return nil
}

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// normalize checks the terms and puts them in their one written form.
func (t *Terms) normalize() error {
	if err := validAccountID(t.Account); err != nil {
		return err
	}
	address, err := NormalizeAddress(t.Address)
	if err != nil {
		return err
	}
	t.Address = address
	if err := checkName(t.Name); err != nil {
		return err
	}
	if t.Credential != "" && t.Credential != CredentialSecret && t.Credential != CredentialCore {
		return invalid("credential %q", t.Credential)
	}
	if len(t.Scopes) == 0 {
		return invalid("no scope")
	}
	scopes := slices.Clone(t.Scopes)
	for _, s := range scopes {
		if s != tools.ScopeSearch && s != tools.ScopeRead {
			return invalid("unknown scope %q", s)
		}
	}
	slices.Sort(scopes)
	t.Scopes = slices.Compact(scopes)
	if err := checkPerimeter(t.Perimeter); err != nil {
		return err
	}
	if err := checkPasswordChanged(t.PasswordChanged); err != nil {
		return err
	}
	if t.Caps.PerMinute < 1 || t.Caps.PerMinute > maxCaps.PerMinute ||
		t.Caps.BytesPerDay < 1 || t.Caps.BytesPerDay > maxCaps.BytesPerDay {
		return invalid("caps %+v: from 1 to %+v", t.Caps, maxCaps)
	}
	if t.AllowedFrom != "" {
		p, err := ParseAllowed(t.AllowedFrom)
		if err != nil {
			return err
		}
		t.AllowedFrom = p.String()
	}
	return nil
}

// checkName: 1 to 64 printable characters, without spaces at either end. The name becomes part of
// an application password's name, and is shown in lists.
func checkName(name string) error {
	n := utf8.RuneCountInString(name)
	if n == 0 || n > maxName || !printable(name) || strings.TrimSpace(name) != name {
		return invalid("name %q: 1 to %d printable characters, no space at either end", name, maxName)
	}
	return nil
}

// printable: valid UTF-8, letters, marks, numbers, punctuation, symbols and the plain space only.
// Invalid UTF-8 reads as U+FFFD, which is refused with it.
func printable(s string) bool {
	for _, r := range s {
		if r == utf8.RuneError || !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// checkPerimeter refuses what would not narrow the default, or would not mean anything.
func checkPerimeter(p perimeter.Perimeter) error {
	for _, ids := range [][]string{p.Folders, p.Exclude} {
		for _, id := range ids {
			if id == "" || len(id) > 128 || !printable(id) {
				return invalid("folder identifier %q", id)
			}
		}
	}
	if p.Window < 0 {
		return invalid("negative window")
	}
	if p.TagID != "" && (len(p.TagID) > 32 || !printable(p.TagID) || strings.ContainsAny(p.TagID, " ,")) {
		return invalid("label identifier %q", p.TagID)
	}
	return nil
}

// ParseAllowed reads the network a token may come from: an address alone, or a network. The
// network is written masked: 192.0.2.7/24 becomes 192.0.2.0/24.
func ParseAllowed(s string) (netip.Prefix, error) {
	if a, err := netip.ParseAddr(s); err == nil && a.Zone() == "" {
		a = a.Unmap()
		return netip.PrefixFrom(a, a.BitLen()), nil
	}
	p, err := netip.ParsePrefix(s) // a network never has a zone
	if err != nil {
		return netip.Prefix{}, invalid("allowed address %q: an address or a network", s)
	}
	if p.Addr().Is4In6() {
		if p.Bits() < 96 {
			return netip.Prefix{}, invalid("allowed address %q: an address or a network", s)
		}
		p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
	}
	return p.Masked(), nil
}

// The file of a grant.
type file struct {
	Version      int             `json:"version"`
	ID           string          `json:"id"`
	Terms        json.RawMessage `json:"terms"`
	Expires      time.Time       `json:"expires"`
	PeriodStart  time.Time       `json:"period_start,omitzero"`
	Zone         string          `json:"zone,omitempty"`
	NoticeSent   time.Time       `json:"notice_sent,omitzero"`
	ReminderSent time.Time       `json:"reminder_sent,omitzero"`
	LastUsed     time.Time       `json:"last_used,omitzero"`
	LastFrom     string          `json:"last_from,omitempty"`
	Dead         string          `json:"dead,omitempty"`
	Calls        []DayCalls      `json:"calls,omitempty"`
	Sum          []byte          `json:"secret_sha256"`
	Sealed       []byte          `json:"sealed_app_password"`
}

// fileVersion is the version Create writes. A file of version 1, from the gateway before, is still
// read, and written back as version 1, without anything of version 2.
const fileVersion = 2

// versionValid: a file of version 1 has nothing of version 2, in its terms or beside them; one of
// version 2 has a time zone that loads, and a period as the store writes it: started at the
// creation or later, before the end; its notice sent within it, and its reminder after the notice.
// The notice and the reminder go out from these dates: a state the store never writes is not read.
func versionValid(f *file, t Terms) bool {
	if f.Version == 1 {
		return !t.Shares && t.PasswordChanged == "" && f.PeriodStart.IsZero() && f.Zone == "" &&
			f.NoticeSent.IsZero() && f.ReminderSent.IsZero()
	}
	if _, err := loadZone(f.Zone); err != nil {
		return false
	}
	switch {
	case f.PeriodStart.IsZero() || f.PeriodStart.Before(t.Created) || !f.PeriodStart.Before(f.Expires):
		return false
	case !f.NoticeSent.IsZero() && f.NoticeSent.Before(f.PeriodStart):
		return false
	case !f.ReminderSent.IsZero() && (f.NoticeSent.IsZero() || f.ReminderSent.Before(f.NoticeSent)):
		return false
	}
	return true
}

// ErrCorrupt says a grant's file cannot be read as one. It is not a refusal: the store is damaged,
// and the door says so in its log.
var ErrCorrupt = errors.New("grant: corrupt file")

// decode reads a grant's file, strictly. id is the name the file was found under.
func decode(id string, raw []byte) (*Grant, error) {
	var f file
	if err := strictJSON(raw, &f); err != nil {
		return nil, fmt.Errorf("%w %s: %v", ErrCorrupt, id, err)
	}
	var t Terms
	if err := strictJSON(f.Terms, &t); err != nil {
		return nil, fmt.Errorf("%w %s: terms: %v", ErrCorrupt, id, err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, f.Terms); err != nil {
		return nil, fmt.Errorf("%w %s: terms: %v", ErrCorrupt, id, err)
	}
	norm := t
	switch err := norm.normalize(); {
	case f.Version != 1 && f.Version != fileVersion:
		return nil, fmt.Errorf("%w %s: version %d", ErrCorrupt, id, f.Version)
	case f.ID != id || !validID(id):
		return nil, fmt.Errorf("%w %s: identifier %q", ErrCorrupt, id, f.ID)
	case err != nil:
		return nil, fmt.Errorf("%w %s: %v", ErrCorrupt, id, err)
	case !termsEqual(norm, t):
		return nil, fmt.Errorf("%w %s: terms not in their written form", ErrCorrupt, id)
	case len(f.Sum) != 32:
		return nil, fmt.Errorf("%w %s: secret digest", ErrCorrupt, id)
	case len(f.Sealed) < nonceSize+tagSize+1:
		return nil, fmt.Errorf("%w %s: sealed password", ErrCorrupt, id)
	case f.Expires.IsZero() || t.Created.IsZero():
		return nil, fmt.Errorf("%w %s: dates", ErrCorrupt, id)
	case !lastFromValid(f.LastFrom) || !deadValid(f.Dead):
		return nil, fmt.Errorf("%w %s: last address or cause of death", ErrCorrupt, id)
	case !callsValid(f.Calls):
		return nil, fmt.Errorf("%w %s: calls", ErrCorrupt, id)
	case !versionValid(&f, t):
		return nil, fmt.Errorf("%w %s: fields of version %d", ErrCorrupt, id, f.Version)
	}
	return &Grant{ID: id, Terms: t, Expires: f.Expires, LastUsed: f.LastUsed, LastFrom: f.LastFrom,
		Dead: f.Dead, Calls: f.Calls, PeriodStart: f.PeriodStart, Zone: f.Zone, NoticeSent: f.NoticeSent,
		ReminderSent: f.ReminderSent, version: f.Version, terms: compact.Bytes(), sum: f.Sum, sealed: f.Sealed}, nil
}

// lastFromValid: empty, or an address as Touch writes it. A list prints it as it is.
func lastFromValid(s string) bool {
	if s == "" {
		return true
	}
	a, err := netip.ParseAddr(s)
	return err == nil && a.String() == s && a == a.Unmap()
}

// deadValid: empty, or a cause as MarkDead writes it.
func deadValid(s string) bool {
	if len(s) > maxDead {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

// termsEqual compares two terms field by field, the perimeter through its JSON form.
func termsEqual(a, b Terms) bool {
	ja, ea := json.Marshal(a)
	jb, eb := json.Marshal(b)
	return ea == nil && eb == nil && bytes.Equal(ja, jb)
}

// encode writes a grant's file, in its version. The terms are written as they were sealed.
func (g *Grant) encode() ([]byte, error) {
	return json.MarshalIndent(file{Version: g.version, ID: g.ID, Terms: g.terms, Expires: g.Expires,
		PeriodStart: g.PeriodStart, Zone: g.Zone, NoticeSent: g.NoticeSent, ReminderSent: g.ReminderSent,
		LastUsed: g.LastUsed, LastFrom: g.LastFrom, Dead: g.Dead, Calls: g.Calls, Sum: g.sum, Sealed: g.sealed}, "", "\t")
}

// strictJSON decodes one JSON value and refuses unknown fields and anything after it. The input
// must end there: More would let a stray "]" or "}" through.
func strictJSON(raw []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("data after the value")
	}
	return nil
}

const (
	nonceSize = 12
	tagSize   = 16
)

func aeadOf(t Token) cipher.AEAD {
	key := t.sealKey()
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil { // only a key of the wrong size, and sealKey gives 32 bytes
		panic(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	return aead
}

// seal encrypts the application password with AES-256-GCM, under the token's key and with the
// terms as additional data. The key is the grant's alone: it already binds the identifier and the
// version of the sealing. The nonce is drawn: each key seals once.
func seal(t Token, terms, password []byte) []byte {
	nonce := make([]byte, nonceSize, nonceSize+len(password)+tagSize)
	rand.Read(nonce)
	return aeadOf(t).Seal(nonce, nonce, password, terms)
}

// unseal gives the application password back, or fails when the token or the terms are not the
// ones it was sealed with. The caller clears the password once used.
func (g *Grant) unseal(t Token) ([]byte, error) {
	return aeadOf(t).Open(nil, g.sealed[:nonceSize], g.sealed[nonceSize:], g.terms)
}
