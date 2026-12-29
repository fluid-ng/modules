// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// guests is an event of the account with its guests: bob and ana are told by the server, carol sends her own messages (her client), dan none; ivan, a client,
// has no calendar address, which does not matter to the core: nobody tells him. Eve, who has none and is told, is in the test of her own;
// o is the account, the owner.
func guests(extra map[string]any) map[string]any {
	e := map[string]any{
		"participants": map[string]any{
			"o": map[string]any{"email": "a@example.org", "calendarAddress": "mailto:a@example.org", "isOwner": true, "role": "chair", "participationStatus": "accepted"},
			"b": map[string]any{"email": "bob@example.org", "calendarAddress": "mailto:bob@example.org", "role": "required", "participationStatus": "needs-action"},
			"n": map[string]any{"email": "ana@example.org", "calendarAddress": "mailto:ana@example.org", "role": "required", "scheduleAgent": "server"},
			"c": map[string]any{"email": "carol@example.org", "calendarAddress": "mailto:carol@example.org", "role": "required", "scheduleAgent": "client"},
			"d": map[string]any{"email": "dan@example.org", "calendarAddress": "mailto:dan@example.org", "role": "required", "scheduleAgent": "none"},
			"x": map[string]any{"email": "ivan@example.org", "role": "required", "scheduleAgent": "client"}},
		"organizerCalendarAddress": "mailto:a@example.org"}
	for k, v := range extra {
		e[k] = v
	}
	return e
}

func resendWorld(t *testing.T, extra map[string]any) (*Store, *fakeCore, context.Context) {
	t.Helper()
	s, f, ctx := withWrites(t)
	f.Sched = map[string]bool{"forceSend": true, "counter": false, "answerOffered": true}
	f.CalEvents = append(f.CalEvents, newEvent("g", "Repas", "2026-12-20T12:00:00", "Europe/Paris", "PT1H", []string{"cal-a"}, guests(extra)))
	return s, f, ctx
}

// The invitation goes again to those the server tells, by the flag of each (never kept by the core), and the page says whom it told and whom it
// could not reach: not the organizer, not who sends their own messages (forced, their client would tell them twice), and not who has no address.
func TestResendFlagsTheGuestsTheServerTells(t *testing.T) {
	s, f, ctx := resendWorld(t, nil)
	if !s.ResendOffered(ctx) {
		t.Fatal("the core follows scheduleForceSend and the page does not offer to send again")
	}
	told, err := s.ResendInvitationCounted(ctx, "g", "")
	if err != nil || told != 2 {
		t.Fatalf("told %d, %v", told, err)
	}
	p := lastUpdate(f, "g")
	if len(p) != 2 || p["participants/b/scheduleForceSend"] != true || p["participants/n/scheduleForceSend"] != true {
		t.Errorf("the flags: %+v", p)
	}
	if !sends(t, f) {
		t.Error("the call does not ask the core to send")
	}
	if len(f.Forced) != 1 || !f.Forced[0].Sent || !slices.Equal(f.Forced[0].Participants, []string{"b", "n"}) {
		t.Errorf("the core was asked to force: %+v", f.Forced)
	}
	// The flag is not kept: the event is as it was.
	for _, e := range f.CalEvents {
		if e["id"] == "g" {
			for k, p := range jobj(e["participants"]) {
				if hasKey(jobj(p), "scheduleForceSend") {
					t.Errorf("%s keeps the flag", k)
				}
			}
		}
	}
}

// Nobody to tell is said, and nothing is asked of the core: the core says it took the participants even when nothing goes out.
func TestResendWithNobodyToTellAsksNothing(t *testing.T) {
	s, f, ctx := resendWorld(t, map[string]any{"participants": map[string]any{
		"o": map[string]any{"email": "a@example.org", "calendarAddress": "mailto:a@example.org", "isOwner": true},
		"c": map[string]any{"email": "carol@example.org", "calendarAddress": "mailto:carol@example.org", "scheduleAgent": "client"},
		"d": map[string]any{"email": "dan@example.org", "calendarAddress": "mailto:dan@example.org", "scheduleAgent": "none"}}})
	n := len(f.Sets)
	if _, err := s.ResendInvitationCounted(ctx, "g", ""); !errors.Is(err, errNobodyToTell) {
		t.Errorf("err = %v", err)
	}
	if len(f.Sets) != n {
		t.Error("a CalendarEvent/set was made for nobody")
	}
}

// Without the capability, or with the flag at false, nothing is offered and nothing is asked.
func TestResendIsOfferedOnlyWhenTheServerFollowsTheFlag(t *testing.T) {
	for name, sched := range map[string]map[string]bool{"no capability": nil, "flag off": {"forceSend": false}, "other flags only": {"counter": false}} {
		s, f, ctx := resendWorld(t, nil)
		f.Sched = sched
		if s.ResendOffered(ctx) {
			t.Errorf("%s: offered", name)
		}
		n := len(f.Sets)
		if err := s.ResendInvitation(ctx, "g", ""); !errors.Is(err, mail.ErrNotOffered) || len(f.Sets) != n {
			t.Errorf("%s: err = %v, sets %d", name, err, len(f.Sets)-n)
		}
	}
}

// A date of a series: a date that was changed is sent alone, by its synthetic identifier; any other date is the series (the flag on an unchanged
// date would make an override the core then empties).
func TestResendOfADateOfASeries(t *testing.T) {
	s, f, ctx := resendWorld(t, map[string]any{
		"recurrenceRule":      map[string]any{"frequency": "weekly", "count": float64(4)},
		"recurrenceOverrides": map[string]any{"2026-12-27T12:00:00": map[string]any{"title": "Repas de fête"}}})
	if _, err := s.ResendInvitationCounted(ctx, "g", "20261227T120000"); err != nil {
		t.Fatal(err)
	}
	if lastUpdate(f, "g_20261227T120000") == nil {
		t.Errorf("a changed date is not sent by its own identifier: %+v", f.Sets[len(f.Sets)-1])
	}
	if _, err := s.ResendInvitationCounted(ctx, "g", "20261228T120000"); err != nil {
		t.Fatal(err)
	}
	if lastUpdate(f, "g") == nil || lastUpdate(f, "g_20261228T120000") != nil {
		t.Errorf("an unchanged date is not the series: %+v", f.Sets[len(f.Sets)-1])
	}
	if _, err := s.ResendInvitationCounted(ctx, "g", "not-a-date"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a date that is none: %v", err)
	}
}

// A guest the server tells who has no calendar address of mailto: makes the core refuse the whole update, even when it is not forced: nothing is
// asked, and the page says that someone invited cannot be reached. (« 2 told, 1 not reached » is no state the core has.)
func TestResendWithAGuestWithoutAnAddressAsksNothing(t *testing.T) {
	s, f, ctx := resendWorld(t, nil)
	for _, e := range f.CalEvents {
		if e["id"] == "g" {
			jobj(e["participants"])["e"] = map[string]any{"email": "eve@example.org", "role": "required"}
		}
	}
	n := len(f.Sets)
	if _, err := s.ResendInvitationCounted(ctx, "g", ""); !errors.Is(err, errUnreachable) {
		t.Errorf("err = %v", err)
	}
	if len(f.Sets) != n {
		t.Error("a CalendarEvent/set was made: the core refuses the whole update for her")
	}
	// The fake refuses as the core does, so that the test above is not passed by a fake that takes what it should refuse.
	if err := s.eventSet(ctx, "A1", map[string]any{"update": map[string]any{"g": map[string]any{"participants/b/scheduleForceSend": true}}}, "g", true); !errors.Is(err, errUnreachable) {
		t.Errorf("the fake takes a flag with a guest without an address: %v", err)
	}
}

// The core looks at the guests of the dates too: one date of a series with a guest the server tells and no address makes it refuse the whole update,
// though the event's own guests are all reachable; the page says it as it says the other (the refusal is the core's, said in its words).
func TestResendRefusedByAGuestOfADateWithoutAnAddress(t *testing.T) {
	s, f, ctx := resendWorld(t, map[string]any{
		"recurrenceRule": map[string]any{"frequency": "weekly", "count": float64(4)},
		"recurrenceOverrides": map[string]any{"2026-12-27T12:00:00": map[string]any{"participants": map[string]any{
			"e": map[string]any{"email": "eve@example.org", "role": "required"}}}}})
	_ = f
	if _, err := s.ResendInvitationCounted(ctx, "g", ""); !errors.Is(err, errUnreachable) {
		t.Errorf("err = %v", err)
	}
}
