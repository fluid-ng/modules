// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

var (
	errTrustedFull    = mail.Say(i18n.New("The list is full: it keeps 500 addresses at most."))
	errTrustedInvalid = mail.Say(i18n.New("This address is not valid."))
	errNotSaved       = mail.Say(i18n.New("This setting could not be saved."))
)

// The settings the core keeps for the webmail are those of its Preferences: the format of a new message, the format of a reply, the time
// zone, the trusted senders and the address book of the emailed contacts. The pages offer these and no other (SettingOffered).

// trustedFor is how long the trusted list read from the core is kept by the session: the front's own writes forget it at once, a
// change by another client shows after this time. It is read to show the images of a list of messages, and a list is read at each
// message: the core is not asked each time.
const trustedFor = 30 * time.Second

// prefsRow is the Preferences object as the front reads it: every property the core gives (the read has no `properties`, which would be
// refused whole for one name an older core does not know). A property the core does not give is nil, and the front keeps its own default
// and says « not offered » for it (has).
type prefsRow struct {
	ComposeFormat         string   `json:"composeFormat"`
	ReplyInOriginalFormat *bool    `json:"replyInOriginalFormat"`
	TrustedSenders        []string `json:"trustedSenders"`

	RemoteImages         *string     `json:"remoteImages"`
	GroupBy              *string     `json:"groupBy"`
	AfterRemoval         *string     `json:"afterRemoval"`
	NewestFirst          *bool       `json:"newestFirst"`
	MarkReadAfterSeconds *int        `json:"markReadAfterSeconds"`
	SaveSent             *bool       `json:"saveSent"`
	SignatureBelow       *bool       `json:"signatureBelow"`
	ReplyQuoting         *quotingRow `json:"replyQuoting"`
	ForwardQuoting       *quotingRow `json:"forwardQuoting"`
	QuotePrefix          *string     `json:"quotePrefix"`
	AttachmentReminder   *bool       `json:"attachmentReminder"`
	QuickReply           *string     `json:"quickReply"`
	SingleKeyShortcuts   *bool       `json:"singleKeyShortcuts"`
	AccentColor          *string     `json:"accentColor"`
	ReceiptReply         *string     `json:"receiptReply"`
	RequestReceipts      *bool       `json:"requestReceipts"`
	VacationReminder     *bool       `json:"vacationReminder"`
	MiniCalendar         *bool       `json:"miniCalendar"`
	SendAndArchive       *bool       `json:"sendAndArchive"`
	SearchJunk           *bool       `json:"searchJunk"`
	SearchTrash          *bool       `json:"searchTrash"`

	CalendarInitialView            *string                  `json:"calendarInitialView"`
	CalendarFirstDayOfWeek         *string                  `json:"calendarFirstDayOfWeek"`
	CalendarWorkingHours           map[string]workingDayRow `json:"calendarWorkingHours"`
	CalendarDefaultDurationMinutes *int                     `json:"calendarDefaultDurationMinutes"`
	CalendarShowDeclined           *bool                    `json:"calendarShowDeclined"`
	CalendarWeekNumbers            *bool                    `json:"calendarWeekNumbers"`

	given map[string]bool // the names of the properties the core gave
}

// has says whether the core gave a property: otherwise it does not offer the setting.
func (p prefsRow) has(names ...string) bool {
	for _, n := range names {
		if !p.given[n] {
			return false
		}
	}
	return true
}

// quotingRow is how the core says what a reply or a forward includes of the message it answers (contract: replyQuoting, forwardQuoting).
type quotingRow struct {
	Include string `json:"include"`
	Prefix  bool   `json:"prefix"`
	Headers bool   `json:"headers"`
}

// quotingOf is the front's quoting for the core's: « attachment » is the message attached.
func (q quotingRow) quoting() mail.Quoting {
	what := q.Include
	if what == "attachment" {
		what = mail.QuoteAttach
	}
	return mail.Quoting{What: what, Prefix: q.Prefix, Headers: q.Headers}
}

// quotingRowOf is the core's quoting for the front's.
func quotingRowOf(q mail.Quoting) quotingRow {
	inc := q.What
	if inc == mail.QuoteAttach {
		inc = "attachment"
	}
	return quotingRow{Include: inc, Prefix: q.Prefix, Headers: q.Headers}
}

// prefsGet is the call that reads them.
func (j *jmapSession) prefsGet() invocation {
	return call("Preferences/get", map[string]any{"accountId": j.mailAccount(), "ids": []string{"singleton"}}, "pr")
}

// readPrefs reads the answer to prefsGet. An account that has set none has the core's defaults, which the core gives.
func readPrefs(r response) (prefsRow, error) {
	var got struct {
		List []json.RawMessage `json:"list"`
	}
	if err := decode(r, "Preferences/get", &got); err != nil {
		return prefsRow{}, err
	}
	if len(got.List) == 0 {
		return prefsRow{}, nil
	}
	var p prefsRow
	if err := json.Unmarshal(got.List[0], &p); err != nil {
		return prefsRow{}, ErrBadAnswer
	}
	var names map[string]json.RawMessage
	if err := json.Unmarshal(got.List[0], &names); err == nil {
		p.given = map[string]bool{}
		for n, v := range names {
			p.given[n] = string(v) != "null"
		}
	}
	return p, nil
}

// prefsInfo puts what the Preferences say in the account's information. What the core does not give keeps the front's default (never the
// zero of Go: a copy in Sent, the newest message first, the signature above, the text quoted under its headers, « > » before a row).
func prefsInfo(info *mail.Info, p prefsRow) {
	info.SaveToSent, info.NewestFirst, info.AttachmentReminder = true, true, true
	info.AfterDelete = mail.SelectNext
	info.ReplyQuoting = mail.Quoting{What: mail.QuoteBody, Headers: true}
	info.ForwardQuoting = info.ReplyQuoting
	info.QuotePrefix = ">"
	info.ComposeText = p.ComposeFormat == "text"
	info.ReplyInOriginalFormat = p.ReplyInOriginalFormat == nil || *p.ReplyInOriginalFormat
	if p.ByMessage() {
		info.ByMessage = true
	}
	if p.AfterRemoval != nil {
		info.AfterDelete = *p.AfterRemoval
	}
	if p.NewestFirst != nil {
		info.NewestFirst = *p.NewestFirst
	}
	if p.SaveSent != nil {
		info.SaveToSent = *p.SaveSent
	}
	if p.SignatureBelow != nil {
		info.SignatureBelow = *p.SignatureBelow
	}
	if p.ReplyQuoting != nil {
		info.ReplyQuoting = p.ReplyQuoting.quoting()
	}
	if p.ForwardQuoting != nil {
		info.ForwardQuoting = p.ForwardQuoting.quoting()
	}
	if p.QuotePrefix != nil {
		info.QuotePrefix = *p.QuotePrefix
	}
	if p.AttachmentReminder != nil {
		info.AttachmentReminder = *p.AttachmentReminder
	}
	if p.VacationReminder != nil {
		info.AbsenceRemind = *p.VacationReminder
	}
}

// ByMessage says whether the core is told to list messages one by one, not by conversation.
func (p prefsRow) ByMessage() bool { return p.GroupBy != nil && *p.GroupBy == "message" }

// prefsFor is the Preferences of the account, kept for a short time (as the trusted list is): it is read for each page that asks what is offered.
// offered is false for a core that has no Preferences.
func (s *Store) prefsFor(ctx context.Context) (p prefsRow, offered bool, err error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return prefsRow{}, false, err
	}
	if !j.offers(capPreferences) {
		return prefsRow{}, false, nil
	}
	j.mu.Lock()
	if j.prefs != nil && time.Since(j.prefsAt) < trustedFor {
		p = *j.prefs
		j.mu.Unlock()
		return p, true, nil
	}
	j.mu.Unlock()
	_, rs, err := s.api(ctx, []string{capCore, capPreferences}, j.prefsGet())
	if err != nil {
		return prefsRow{}, true, err
	}
	if p, err = readPrefs(rs[0]); err != nil {
		return prefsRow{}, true, err
	}
	j.mu.Lock()
	j.prefs, j.prefsAt = &p, time.Now()
	j.mu.Unlock()
	return p, true, nil
}

// SettingOffered says which cards of the settings the core keeps and acts on: a card is offered when the core gives the properties it
// writes. The format of new messages needs only Preferences; the card of the archiving, the copies to oneself and the remote images of
// each sender are others (not offered).
func (s *Store) SettingOffered(ctx context.Context, card string) bool {
	if _, _, err := s.jmapSession(ctx); err != nil {
		return true // the call to the store says what is wrong with the session
	}
	p, offered, err := s.prefsFor(ctx)
	if err != nil {
		return card == mail.CardCompose && offered // the core did not answer: what is known is the format of a new message
	}
	if !offered {
		return false
	}
	switch card {
	case mail.CardCompose:
		return true
	case mail.CardReminder:
		return p.has("attachmentReminder")
	case mail.CardList:
		return p.has("groupBy")
	case mail.CardReading:
		return p.has("markReadAfterSeconds")
	case mail.CardQuoting:
		return p.has("replyQuoting", "forwardQuoting", "quotePrefix")
	case mail.CardAfterDel:
		return p.has("afterRemoval")
	case mail.CardOrder:
		return p.has("newestFirst")
	case mail.CardSending:
		return p.has("saveSent")
	case mail.CardImages:
		return p.has("remoteImages")
	case mail.CardArchiving:
		return p.has("sendAndArchive") // the button only: the folder is not kept
	case mail.CardReceipts:
		return p.has("receiptReply", "requestReceipts")
	case mail.CardCalendar:
		return p.has(calendarSettingNames...)
	}
	return false
}

// prefsSet writes some properties of the Preferences: a refusal of the core is ErrRefused.
func (s *Store) prefsSet(ctx context.Context, patch map[string]any) error {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return err
	}
	if !j.offers(capPreferences) {
		return mail.ErrNotOffered
	}
	_, rs, err := s.api(ctx, []string{capCore, capPreferences}, call("Preferences/set", map[string]any{"accountId": j.mailAccount(),
		"update": map[string]any{"singleton": patch}}, "p"))
	if err != nil {
		return err
	}
	var got struct {
		NotUpdated map[string]setRefusal `json:"notUpdated"`
	}
	if err := decode(rs[0], "Preferences/set", &got); err != nil {
		return setError(err)
	}
	if r, bad := got.NotUpdated["singleton"]; bad || len(got.NotUpdated) > 0 {
		return prefsRefusal(r)
	}
	j.mu.Lock()
	j.trusted, j.trustedAt = nil, time.Time{}
	j.prefs, j.prefsAt = nil, time.Time{}
	j.mu.Unlock()
	return nil
}

// prefsRefusal says what the core refused of the Preferences: a list too long, an entry that is not one, or any other refusal.
func prefsRefusal(r setRefusal) error {
	trusted := slices.Contains(r.Properties, "trustedSenders")
	switch {
	case r.Type == "tooLarge" && trusted:
		return errTrustedFull
	case r.Type == "invalidProperties" && trusted:
		return errTrustedInvalid
	case r.Type == "forbidden":
		return mail.ErrRefused
	}
	return errNotSaved
}

// WriteComposeFormat sets the format of the new messages.
func (s *Store) WriteComposeFormat(ctx context.Context, text bool) error {
	// Nothing is sent when nothing changes.
	if j, _, err := s.jmapSession(ctx); err == nil && j.offers(capPreferences) {
		if _, rs, err := s.api(ctx, []string{capCore, capPreferences}, j.prefsGet()); err == nil {
			if p, err := readPrefs(rs[0]); err == nil && (p.ComposeFormat == "text") == text && p.ComposeFormat != "" {
				return nil
			}
		}
	}
	return s.prefsSet(ctx, map[string]any{"composeFormat": map[bool]string{true: "text", false: "html"}[text]})
}

// trustedList is the trusted list of the core: the session's, when it is recent.
func (s *Store) trustedList(ctx context.Context) ([]string, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, err
	}
	if !j.offers(capPreferences) {
		return nil, mail.ErrNotOffered
	}
	j.mu.Lock()
	if !j.trustedAt.IsZero() && time.Since(j.trustedAt) < trustedFor {
		l := slices.Clone(j.trusted)
		j.mu.Unlock()
		return l, nil
	}
	j.mu.Unlock()
	_, rs, err := s.api(ctx, []string{capCore, capPreferences}, j.prefsGet())
	if err != nil {
		return nil, err
	}
	p, err := readPrefs(rs[0])
	if err != nil {
		return nil, err
	}
	j.mu.Lock()
	j.trusted, j.trustedAt = slices.Clone(p.TrustedSenders), time.Now()
	j.mu.Unlock()
	return p.TrustedSenders, nil
}

// TrustedSenders lists the addresses and the domains whose images are shown, as the core keeps them.
func (s *Store) TrustedSenders(ctx context.Context) ([]string, error) {
	return s.trustedList(ctx)
}

// ImagePolicy is the trusted list, and whether the remote images always show (remoteImages).
func (s *Store) ImagePolicy(ctx context.Context) (mail.ImagePolicy, error) {
	l, err := s.trustedList(ctx)
	if err != nil {
		return mail.ImagePolicy{Trusted: l}, err
	}
	p, _, perr := s.prefsFor(ctx)
	return mail.ImagePolicy{Trusted: l, Always: perr == nil && p.RemoteImages != nil && *p.RemoteImages == "always"}, nil
}

// writeTrusted writes the whole list: the core has no change of one entry. It takes the entries as given, and gives them back normal.
// Read and written again, two changes at the same moment can lose one.
func (s *Store) writeTrusted(ctx context.Context, change func([]string) []string) error {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return err
	}
	if !j.offers(capPreferences) {
		return mail.ErrNotOffered
	}
	_, rs, err := s.api(ctx, []string{capCore, capPreferences}, j.prefsGet())
	if err != nil {
		return err
	}
	p, err := readPrefs(rs[0])
	if err != nil {
		return err
	}
	next := change(slices.Clone(p.TrustedSenders))
	if next == nil {
		next = []string{}
	}
	return s.prefsSet(ctx, map[string]any{"trustedSenders": next})
}

// AddTrustedSender adds an address, or a domain, to the list. The core writes it in its form and keeps it once.
func (s *Store) AddTrustedSender(ctx context.Context, address string) error {
	return s.writeTrusted(ctx, func(l []string) []string { return append(l, address) })
}

// RemoveTrustedSender removes an entry of the list, as TrustedSenders gave it.
func (s *Store) RemoveTrustedSender(ctx context.Context, address string) error {
	return s.writeTrusted(ctx, func(l []string) []string {
		return slices.DeleteFunc(l, func(e string) bool { return e == address })
	})
}
