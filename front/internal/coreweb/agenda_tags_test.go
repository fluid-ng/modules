// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func tagNames(tags []mail.Tag) []string {
	var out []string
	for _, t := range tags {
		out = append(out, t.Name)
	}
	return out
}

func withEventTags(t *testing.T) (*Store, *fakeCore, context.Context) {
	t.Helper()
	s, f, ctx := withWrites(t)
	f.Tags = []map[string]any{aTag("planning", "Planning", "#2060ff", true), aTag("finance", "finance", "", true), aTag("old", "Old", "", false)}
	return s, f, ctx
}

// lastEventSet is the last CalendarEvent/set the front sent.
func lastEventSet(f *fakeCore) map[string]any { return jobj(f.Sets[len(f.Sets)-1]) }

// The first label of an event that has no keywords goes as the whole of them (a patch of one key into what is not there is invalidPatch,
// RFC 8620 5.3), under the state that was read; the next ones go as a patch of one key, and taking one off too.
func TestTagAnEventFirstThenNext(t *testing.T) {
	s, f, ctx := withEventTags(t)
	if err := s.TagEvent(ctx, "e1", "planning", true); err != nil { // the name is compared as the core does: without the case
		t.Fatal(err)
	}
	set := lastEventSet(f)
	p := jobj(jobj(set["update"])["e1"])
	if kw := jobj(p["keywords"]); len(p) != 1 || len(kw) != 1 || kw["planning"] != true || set["ifInState"] != "s" || set["sendSchedulingMessages"] != false {
		t.Errorf("the first label: %+v", set)
	}
	if err := s.TagEvent(ctx, "e1", "finance", true); err != nil {
		t.Fatal(err)
	}
	p = jobj(jobj(lastEventSet(f)["update"])["e1"])
	if len(p) != 1 || p["keywords/finance"] != true {
		t.Errorf("the next label is a patch of one key: %+v", p)
	}
	ev, err := s.Event(ctx, "e1", "")
	if err != nil || !slices.Equal(tagNames(ev.Tags), []string{"finance", "Planning"}) {
		t.Fatalf("%+v %v", ev, err)
	}
	if err := s.TagEvent(ctx, "e1", "Planning", false); err != nil {
		t.Fatal(err)
	}
	p = jobj(jobj(lastEventSet(f)["update"])["e1"])
	if v, there := p["keywords/planning"]; len(p) != 1 || !there || v != nil {
		t.Errorf("taking one off is null: %+v", p)
	}
	if ev, _ = s.Event(ctx, "e1", ""); !slices.Equal(tagNames(ev.Tags), []string{"finance"}) {
		t.Errorf("%+v", ev.Tags)
	}
	// What is so already is not written again, and taking a label off an event that has none is nothing.
	n := len(f.Sets)
	if err := s.TagEvent(ctx, "e1", "finance", true); err != nil {
		t.Fatal(err)
	}
	if err := s.TagEvent(ctx, "e3", "finance", false); err != nil || len(f.Sets) != n {
		t.Errorf("sent for nothing: %v, %d sets", err, len(f.Sets)-n)
	}
}

// An event that changed between the reading and the writing is refused under its state (ifInState): the front reads it again, once.
func TestTagAnEventThatChangedMeanwhile(t *testing.T) {
	s, f, ctx := withEventTags(t)
	f.StaleTimes = 1
	n := f.Called["CalendarEvent/set"]
	if err := s.TagEvent(ctx, "e3", "planning", true); err != nil {
		t.Fatal(err)
	}
	if got := f.Called["CalendarEvent/set"] - n; got != 2 {
		t.Errorf("the write is refused once, then made again: %d calls", got)
	}
	if kw := jobj(f.CalEvents[2]["keywords"]); kw["planning"] != true {
		t.Errorf("%+v", f.CalEvents[2])
	}
	// Still changed the second time: the person is told so, in words, and nothing is written.
	f.StaleTimes = 2
	n = f.Called["CalendarEvent/set"]
	err := s.TagEvent(ctx, "e2", "planning", true)
	var say *mail.Said
	if !errors.As(err, &say) || errors.Is(err, mail.ErrRefused) || f.Called["CalendarEvent/set"]-n != 2 || f.CalEvents[1]["keywords"] != nil {
		t.Errorf("twice changed: %v, %d calls", err, f.Called["CalendarEvent/set"]-n)
	}
}

// A patch of one key commutes with the other writes: it goes with no state to hold, so that another event changed meanwhile does not refuse it.
func TestAKeyPatchGoesWithoutAState(t *testing.T) {
	s, f, ctx := withEventTags(t)
	if err := s.TagEvent(ctx, "e1", "planning", true); err != nil { // the first label: the whole of the keywords, under a state
		t.Fatal(err)
	}
	if lastEventSet(f)["ifInState"] == nil {
		t.Errorf("the whole of the keywords holds the state: %+v", lastEventSet(f))
	}
	f.StaleTimes = 5 // other events change: only a write under a state is refused
	if err := s.TagEvent(ctx, "e1", "finance", true); err != nil {
		t.Fatal(err)
	}
	if set := lastEventSet(f); set["ifInState"] != nil || jobj(jobj(set["update"])["e1"])["keywords/finance"] != true {
		t.Errorf("a key patch: %+v", set)
	}
}

func TestTagAnEventRefusals(t *testing.T) {
	s, f, ctx := withEventTags(t)
	for name, want := range map[string]error{"nope": mail.ErrNotFound, "Old": mail.ErrNotFound /* not listed */} {
		if err := s.TagEvent(ctx, "e1", name, true); !errors.Is(err, want) {
			t.Errorf("%q: %v", name, err)
		}
	}
	if err := s.TagEvent(ctx, "zz", "planning", true); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("an event that is not there: %v", err)
	}
	f.Tags = nil // a core with no labels
	forgetSession(s, ctx)
	if err := s.TagEvent(ctx, "e1", "planning", true); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("no labels at the core: %v", err)
	}
}

// Changing an event by the form never touches its labels: only what changed is sent.
func TestEditingAnEventKeepsItsLabels(t *testing.T) {
	s, f, ctx := withEventTags(t)
	if err := s.TagEvent(ctx, "e1", "Planning", true); err != nil {
		t.Fatal(err)
	}
	ev, err := s.Event(ctx, "e1", "")
	if err != nil {
		t.Fatal(err)
	}
	ev.Title = "Réunion déplacée"
	if err := s.EditEvent(ctx, *ev); err != nil {
		t.Fatal(err)
	}
	p := jobj(jobj(lastEventSet(f)["update"])["e1"])
	if _, bad := p["keywords"]; bad || len(p) == 0 {
		t.Errorf("the patch: %+v", p)
	}
	for k := range p {
		if len(k) >= 8 && k[:8] == "keywords" {
			t.Errorf("keywords touched: %s", k)
		}
	}
	if kw := jobj(f.CalEvents[0]["keywords"]); kw["planning"] != true || f.CalEvents[0]["title"] != "Réunion déplacée" {
		t.Errorf("%+v", f.CalEvents[0])
	}
}

// In a calendar of a share the keywords are the user's own, named by the labels of their own account.
func TestTagAnEventOfASharedCalendar(t *testing.T) {
	s, f, ctx := withEventTags(t)
	f.Shared = map[string]*fakeShare{"S1": {Name: "bob@example.org",
		Calendars: []map[string]any{newCalendar("bc1", "Bob", true, map[string]any{"myRights": map[string]any{"mayReadItems": true, "mayWriteAll": true}})},
		CalEvents: []map[string]any{newEvent("be", "Chez Bob", "2026-12-18T20:00:00", "Europe/Paris", "PT2H", []string{"bc1"}, map[string]any{"isOrigin": true})}}}
	forgetSession(s, ctx)
	if err := s.TagEvent(ctx, "S1:be", "finance", true); err != nil {
		t.Fatal(err)
	}
	set := lastEventSet(f)
	if set["accountId"] != "S1" || jobj(jobj(jobj(set["update"])["be"])["keywords"])["finance"] != true {
		t.Errorf("the first label in a share: %+v", set)
	}
	if err := s.TagEvent(ctx, "S1:be", "planning", true); err != nil {
		t.Fatal(err)
	}
	if p := jobj(jobj(lastEventSet(f)["update"])["be"]); p["keywords/planning"] != true || len(p) != 1 {
		t.Errorf("the next one: %+v", p)
	}
	ev, err := s.Event(ctx, "S1:be", "")
	if err != nil || !slices.Equal(tagNames(ev.Tags), []string{"finance", "Planning"}) {
		t.Errorf("%+v %v", ev, err)
	}
}
