// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The labels of an event. An event keeps its keywords (JSCalendar, a property of the user's own: draft-ietf-jmap-calendars -36 5.4, so in a
// shared calendar the user reads and writes their own, never the owner's), and a label of the account is the Tag of the core that has that
// keyword. There is no Tag in a shared account: the keywords of the user are named by the labels of their own account, as the messages' are.

// eventTags gives the labels an event wears: the keywords it carries that the account's labels name, in their order. None if the core has no
// labels or does not answer: an event is shown without them rather than not shown.
func (s *Store) eventTags(ctx context.Context, keywords map[string]bool) []mail.Tag {
	if len(keywords) == 0 {
		return nil
	}
	if _, m, err := s.mailboxes(ctx); err == nil {
		return tagsOf(m, "", keywords)
	}
	return nil
}

// TagEvent puts the label of that name on an event, its whole series, or takes it off (as Classic does). It is a patch of one key of keywords,
// which the core accepts only on keywords that exist (RFC 8620 5.3): an event that has none gets all of them at once, under the state that was
// read. If the event changed between the reading and the writing, the core refuses (ifInState) and the front reads it again, once.
func (s *Store) TagEvent(ctx context.Context, id, name string, set bool) error {
	err := s.tagEventOnce(ctx, id, name, set)
	if isStale(err) {
		err = s.tagEventOnce(ctx, id, name, set)
	}
	if isStale(err) {
		return errEventChanged
	}
	return err
}

// errEventChanged is what a gesture that found the events changed twice says: the core's word is no text for a page.
var errEventChanged = mail.Say(i18n.New("The event has changed meanwhile: try again."))

func (s *Store) tagEventOnce(ctx context.Context, id, name string, set bool) error {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return err
	}
	if !j.calendarsOffered() || !j.offers(capTags) {
		return mail.ErrNotOffered
	}
	acct, raw, err := j.calendarAccountOf(id)
	if err != nil {
		return err
	}
	_, m, err := s.mailboxes(ctx)
	if err != nil {
		return err
	}
	tag, ok := m.tagByName(name)
	if !ok {
		return mail.ErrNotFound
	}
	cur, state, err := s.readWithState(ctx, acct, raw)
	if err != nil {
		return err
	}
	var patch map[string]any
	switch {
	case cur.Keywords[tag.Keyword] == set:
		return nil // already so
	case cur.Keywords != nil:
		var v any
		if set {
			v = true
		}
		patch = map[string]any{"keywords/" + pointerEscape(tag.Keyword): v}
	case set:
		patch = map[string]any{"keywords": map[string]bool{tag.Keyword: true}} // no keywords yet: a patch of one key would be invalidPatch
	default:
		return nil
	}
	args := map[string]any{"update": map[string]any{raw: patch}}
	// Only the whole of the keywords depends on what was read (a key patch commutes with the other writes, and the state is of all the account's
	// events: another event changed meanwhile would refuse it for nothing).
	if state != "" && cur.Keywords == nil {
		args["ifInState"] = state
	}
	return s.eventSet(ctx, acct, args, raw, false)
}

// pointerEscape writes a key as a segment of a JSON pointer (RFC 6901, 3): a PatchObject names a key that way.
func pointerEscape(k string) string {
	return strings.NewReplacer("~", "~0", "/", "~1").Replace(k)
}

// readWithState reads an event as the core has it, and the state the answer is of.
func (s *Store) readWithState(ctx context.Context, acct, id string) (*coreEvent, string, error) {
	_, rs, err := s.api(ctx, []string{capCore, capCalendars}, call("CalendarEvent/get", map[string]any{"accountId": acct, "ids": []string{id},
		"properties": eventProperties}, "g"))
	if err != nil {
		return nil, "", setError(err)
	}
	var g struct {
		State string      `json:"state"`
		List  []coreEvent `json:"list"`
	}
	if err := decode(rs[0], "CalendarEvent/get", &g); err != nil {
		return nil, "", setError(err)
	}
	if len(g.List) != 1 {
		return nil, "", mail.ErrNotFound
	}
	g.List[0].acct = acct
	return &g.List[0], g.State, nil
}
