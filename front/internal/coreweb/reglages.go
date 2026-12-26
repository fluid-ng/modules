// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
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

// prefProps are the properties the front reads from the Preferences, at the login and for the trusted senders.
var prefProps = []string{"composeFormat", "replyInOriginalFormat", "trustedSenders"}

// trustedFor is how long the trusted list read from the core is kept by the session: the front's own writes forget it at once, a
// change by another client shows after this time. It is read to show the images of a list of messages, and a list is read at each
// message: the core is not asked each time.
const trustedFor = 30 * time.Second

// prefsRow is the Preferences object as the front reads it.
type prefsRow struct {
	ComposeFormat         string   `json:"composeFormat"`
	ReplyInOriginalFormat *bool    `json:"replyInOriginalFormat"`
	TrustedSenders        []string `json:"trustedSenders"`
}

// prefsGet is the call that reads them.
func (j *jmapSession) prefsGet() invocation {
	return call("Preferences/get", map[string]any{"accountId": j.mailAccount(), "ids": []string{"singleton"}, "properties": prefProps}, "pr")
}

// readPrefs reads the answer to prefsGet. An account that has set none has the core's defaults, which the core gives.
func readPrefs(r response) (prefsRow, error) {
	var got struct {
		List []prefsRow `json:"list"`
	}
	if err := decode(r, "Preferences/get", &got); err != nil {
		return prefsRow{}, err
	}
	if len(got.List) == 0 {
		return prefsRow{}, nil
	}
	return got.List[0], nil
}

// prefsInfo puts what the Preferences say in the account's information.
func prefsInfo(info *mail.Info, p prefsRow) {
	info.ComposeText = p.ComposeFormat == "text"
	info.ReplyInOriginalFormat = p.ReplyInOriginalFormat == nil || *p.ReplyInOriginalFormat
}

// SettingOffered says which cards of the settings the core keeps: the format of new messages when it has Preferences, and none of the
// others, which Zimbra kept and the core does not (yet).
func (s *Store) SettingOffered(ctx context.Context, card string) bool {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return true // the call to the store says what is wrong with the session
	}
	return card == mail.CardCompose && j.offers(capPreferences)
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

// ImagePolicy is the trusted list: the core has no setting to show every image.
func (s *Store) ImagePolicy(ctx context.Context) (mail.ImagePolicy, error) {
	l, err := s.trustedList(ctx)
	return mail.ImagePolicy{Trusted: l}, err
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
