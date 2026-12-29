// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// withCalendarShares is a core that has calendars, JMAP sharing, and two principals.
func withCalendarShares(t *testing.T) (*Store, *fakeCore, context.Context) {
	t.Helper()
	s, f, ctx := loggedIn(t)
	withCalendars(f)
	f.Sharing = true
	f.Prefs = map[string]any{"id": "singleton", "timeZone": "Europe/Paris"}
	f.Principals = []map[string]any{
		{"id": "P-bob", "name": "Bob", "email": "bob@example.org", "type": "individual"},
		{"id": "P-team", "name": "Team", "email": "team@example.org", "type": "group"},
	}
	forgetSession(s, ctx)
	return s, f, ctx
}

// A calendar is shared as the core takes it (draft-ietf-jmap-calendars-36, 4; the row of writing holds what mayWriteAll closes over): reading is
// free/busy and the items, writing adds mayWriteAll, mayWriteOwn, mayUpdatePrivate and mayRSVP; mayShare is never given. The first row is the
// whole shareWith, the next the entry, a change the rights alone.
func TestShareACalendar(t *testing.T) {
	s, f, ctx := withCalendarShares(t)
	cal := func() map[string]any { return f.Calendars[1] } // « Agenda », the default: « 10 »
	if err := s.Share(ctx, mail.PrimaryCalendar, "bob@example.org", "r"); err != nil {
		t.Fatal(err)
	}
	if got := holds(rowOf(t, cal(), "P-bob")); !slices.Equal(got, []string{"mayReadFreeBusy", "mayReadItems"}) {
		t.Errorf("reading: %v", got)
	}
	if err := s.Share(ctx, mail.PrimaryCalendar, "team@example.org", "rwidx"); err != nil {
		t.Fatal(err)
	}
	if got := holds(rowOf(t, cal(), "P-team")); !slices.Equal(got, []string{"mayRSVP", "mayReadFreeBusy", "mayReadItems", "mayUpdatePrivate", "mayWriteAll", "mayWriteOwn"}) {
		t.Errorf("writing: %v", got)
	}
	acc, err := s.Access(ctx, mail.PrimaryCalendar)
	if err != nil || len(acc) != 2 {
		t.Fatalf("%+v %v", acc, err)
	}
	for _, a := range acc {
		if a.Name == "bob@example.org" && a.Rights != "r" || a.Name == "team@example.org" && a.Rights != "rwid" {
			t.Errorf("what the page shows: %+v", a)
		}
	}
	// Bob may write now; the team reads again, and the domain is given too.
	bob := acc[0]
	if bob.Name != "bob@example.org" {
		bob = acc[1]
	}
	if err := s.ChangeRights(ctx, mail.PrimaryCalendar, bob, "rwid"); err != nil {
		t.Fatal(err)
	}
	if got := holds(rowOf(t, cal(), "P-bob")); len(got) != 6 {
		t.Errorf("bob writes: %v", got)
	}
	if err := s.RemoveAccess(ctx, mail.PrimaryCalendar, "P-team"); err != nil {
		t.Fatal(err)
	}
	if jobj(jobj(cal()["shareWith"])["P-team"]) != nil {
		t.Errorf("a row taken back: %v", cal()["shareWith"])
	}
	// The right to manage is not given: said before anything is written.
	if err := s.Share(ctx, mail.PrimaryCalendar, "team@example.org", "rwidxa"); err == nil {
		t.Error("manage")
	}
	given, err := s.SharesGiven(ctx)
	if err != nil || len(given[mail.PrimaryCalendar]) != 1 {
		t.Errorf("%+v %v", given, err)
	}
	if err := s.Share(ctx, "nope", "bob@example.org", "r"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a calendar that is not there: %v", err)
	}
}

// A calendar of a share is not the account's to share.
func TestACalendarOfAShareIsNotShared(t *testing.T) {
	s, f, ctx := withCalendarShares(t)
	f.Shared = map[string]*fakeShare{"S1": {Name: "bob@example.org", Calendars: []map[string]any{newCalendar("bc1", "Bob", true, nil)}}}
	forgetSession(s, ctx)
	if err := s.Share(ctx, "S1:bc1", "team@example.org", "r"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("%v", err)
	}
}

// The account answers an invitation of an event of its calendar: its own participant's answer, for the event or one date; the core sends it to
// the organizer, unless the person asks not to notify.
func TestRespondToAnEventOfTheCalendar(t *testing.T) {
	s, f, ctx := withWrites(t)
	f.CalEvents = append(f.CalEvents, newEvent("iv", "Cours", "2026-12-21T18:00:00", "Europe/Paris", "PT1H", []string{"cal-a"}, map[string]any{
		"organizerCalendarAddress": "mailto:prof@example.org", "isOrigin": false,
		"recurrenceRule": map[string]any{"frequency": "weekly", "count": float64(3)},
		"participants": map[string]any{
			"k1": map[string]any{"calendarAddress": "mailto:prof@example.org", "isOwner": true, "role": "chair", "participationStatus": "accepted"},
			"k2": map[string]any{"name": "Moi", "calendarAddress": "mailto:a@example.org", "role": "required", "participationStatus": "needs-action", "expectReply": true}}}))
	if err := s.RespondInvitation(ctx, "iv", "20261228T180000", "TENTATIVE", mail.InviteReply{Note: "peut-être", Silent: true}); err != nil {
		t.Fatal(err)
	}
	p := lastUpdate(f, "iv_20261228T180000")
	if len(p) != 1 || p["participants/k2/participationStatus"] != "tentative" {
		t.Errorf("one date: %+v", p)
	}
	if set := f.Sets[len(f.Sets)-1]; set["sendSchedulingMessages"] != false {
		t.Errorf("the person asked not to notify: nothing is sent: %+v", set)
	}
	if err := s.RespondInvitation(ctx, "iv", "", "ACCEPT", mail.InviteReply{}); err != nil {
		t.Fatal(err)
	}
	if set := f.Sets[len(f.Sets)-1]; set["sendSchedulingMessages"] != true {
		t.Errorf("the REPLY goes to the organizer: %+v", set)
	}
	if p := lastUpdate(f, "iv"); p["participants/k2/participationStatus"] != "accepted" {
		t.Errorf("the whole series: %+v", p)
	}
	// What is already said is not written again.
	n := len(f.Sets)
	if err := s.RespondInvitation(ctx, "iv", "", "ACCEPT", mail.InviteReply{}); err != nil || len(f.Sets) != n {
		t.Errorf("%v", err)
	}
	if e, err := s.Event(ctx, "iv", ""); err != nil || e.Response != mail.ResponseAccepted {
		t.Errorf("%+v %v", e, err)
	}
	if err := s.RespondInvitation(ctx, "iv", "", "MAYBE", mail.InviteReply{}); !errors.Is(err, mail.ErrRefused) {
		t.Errorf("a verb that is not one: %v", err)
	}
	if err := s.RespondInvitation(ctx, "e1", "", "ACCEPT", mail.InviteReply{}); !errors.Is(err, mail.ErrRefused) {
		t.Errorf("an event the account is not invited to: %v", err)
	}
	if err := s.RespondInvitation(ctx, "nope", "", "ACCEPT", mail.InviteReply{}); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("an identifier that is not an event's (a message's): %v", err)
	}
}

// The organizer is the owner of the event, once: if the screen lists its address among the guests (the case of any case), no second participant is made.
func TestTheOrganizerIsNotAGuestToo(t *testing.T) {
	s, f, ctx := withWrites(t)
	z := paris(t)
	e := mail.Event{Title: "Repas", Start: atTime(2027, 1, 8, 20, 0, z), End: atTime(2027, 1, 8, 21, 0, z), Availability: "B", OrganizerEmail: "a@example.org", OrganizerName: "A",
		Participants: []mail.Participant{{Email: "A@Example.org"}, {Email: "zoe@example.org"}}}
	if err := s.CreateEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	parts := jobj(jobj(jobj(f.Sets[len(f.Sets)-1]["create"])["c"])["participants"])
	if len(parts) != 2 || jobj(parts[participantKey("a@example.org")])["isOwner"] != true {
		t.Errorf("%+v", parts)
	}
}

// A calendar another account shares is found without being subscribed to: the principal of the directory names the account, which says its calendars;
// mounting it subscribes to it and shows it, and from then on the session lists the account.
func TestFindAndMountASharedCalendar(t *testing.T) {
	s, f, ctx := withCalendarShares(t)
	f.Shared = map[string]*fakeShare{"S1": {Name: "bob@example.org", Calendars: []map[string]any{
		newCalendar("bc1", "Bob", true, map[string]any{"isSubscribed": false, "isVisible": false, "myRights": map[string]any{"mayReadItems": true, "mayWriteAll": true}}),
		newCalendar("bc2", "Caché", false, map[string]any{"isSubscribed": false, "isVisible": false, "myRights": map[string]any{"mayReadFreeBusy": true}})}}}
	forgetSession(s, ctx)
	cals, _ := s.Calendars(ctx)
	if len(cals) != 2 {
		t.Fatalf("the session does not list an account that nothing is subscribed to: %+v", cals)
	}
	got, err := s.SharesReceived(ctx)
	if err != nil || len(got) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	r := got[0]
	if r.View != "appointment" || r.IDOwner != "S1" || r.IDFolder != "bc1" || r.Path != "/Bob" || r.NameOwner != "bob@example.org" || r.Mounted || r.Rights != "rwid" {
		t.Errorf("a share of a calendar (the one that shows free time only is no share to show): %+v", r)
	}
	if one, err := s.SharesOf(ctx, "S1"); err != nil || len(one) != 1 || one[0].IDFolder != "bc1" {
		t.Errorf("%+v %v", one, err)
	}
	if err := s.Mount(ctx, r); err != nil {
		t.Fatal(err)
	}
	if c := f.Shared["S1"].Calendars[0]; c["isSubscribed"] != true || c["isVisible"] != true {
		t.Errorf("mounted: %+v", c)
	}
	cals, _ = s.Calendars(ctx)
	var bob mail.Folder
	for _, c := range cals {
		if c.ID == "S1:bc1" {
			bob = c
		}
	}
	if bob.ID == "" || !bob.Ticked || !bob.Link || !bob.Writable() {
		t.Errorf("the calendar comes with the others: %+v", cals)
	}
	got, _ = s.SharesReceived(ctx)
	if len(got) != 1 || !got[0].Mounted {
		t.Errorf("%+v", got)
	}
	if err := s.Mount(ctx, got[0]); !errors.Is(err, mail.ErrExistsAlready) {
		t.Errorf("mounted twice: %v", err)
	}
	if _, err := s.SharesOf(ctx, "S9"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("an account that shares nothing: %v", err)
	}
}

// « Remove from my list » on a mounted calendar unsubscribes from it, intact at its owner; on one's own calendar it is refused.
func TestRemoveAMountedCalendarFromTheList(t *testing.T) {
	s, f, ctx := withCalendarShares(t)
	f.Shared = map[string]*fakeShare{"S1": {Name: "bob@example.org", Calendars: []map[string]any{
		newCalendar("bc1", "Bob", true, map[string]any{"isSubscribed": true, "isVisible": true, "myRights": map[string]any{"mayReadItems": true}})}}}
	forgetSession(s, ctx)
	if err := s.ActFolder(ctx, "S1:bc1", mail.FolderRemove); err != nil {
		t.Fatal(err)
	}
	if c := f.Shared["S1"].Calendars[0]; c["isSubscribed"] != false {
		t.Errorf("unsubscribed: %+v", c)
	}
	cals, _ := s.Calendars(ctx)
	for _, c := range cals {
		if c.ID == "S1:bc1" {
			t.Errorf("still in the list: %+v", c)
		}
	}
	if cals, _ := s.Calendars(ctx); len(cals) > 0 {
		if err := s.ActFolder(ctx, cals[0].ID, mail.FolderRemove); !errors.Is(err, mail.ErrRefused) {
			t.Errorf("an own calendar: %v", err)
		}
	}
}

// A row that does not read the items is not « Read »: free and busy time (or the right to answer alone) is the level the page names so.
func TestARowWithoutItemsIsFreeBusy(t *testing.T) {
	o := shareObject{cal: true}
	for _, row := range []map[string]bool{{"mayReadFreeBusy": true}, {"mayRSVP": true}} {
		if got := frontRights(o, row); got != mail.FreeBusyRight {
			t.Errorf("%v: %q", row, got)
		}
		if got := calendarRights(row); got != mail.FreeBusyRight {
			t.Errorf("%v: %q", row, got)
		}
	}
	if got := frontRights(o, map[string]bool{"mayReadFreeBusy": true, "mayReadItems": true}); got != "r" {
		t.Errorf("reading: %q", got)
	}
}

// The account is the participant the core says (its calendar address), whatever its e-mail address: every one of its participants answers.
func TestRespondWhereTheCalendarAddressSaysSo(t *testing.T) {
	s, f, ctx := withWrites(t)
	f.CalEvents = append(f.CalEvents, newEvent("iv2", "Revue", "2026-12-21T18:00:00", "Europe/Paris", "PT1H", []string{"cal-a"}, map[string]any{
		"organizerCalendarAddress": "mailto:prof@example.org", "isOrigin": false,
		"participants": map[string]any{
			"k1": map[string]any{"calendarAddress": "mailto:prof@example.org", "isOwner": true, "role": "chair", "participationStatus": "accepted"},
			"k2": map[string]any{"email": "autre@example.org", "calendarAddress": "mailto:a@example.org", "role": "required", "participationStatus": "needs-action"}}}))
	if err := s.RespondInvitation(ctx, "iv2", "", "ACCEPT", mail.InviteReply{}); err != nil {
		t.Fatal(err)
	}
	if p := lastUpdate(f, "iv2"); len(p) != 1 || p["participants/k2/participationStatus"] != "accepted" {
		t.Errorf("%+v", p)
	}
}

// Two identities of the account, two participants of one event: both answer, in the order of their keys; a mutant that writes the first alone is
// caught. What one of them already said is not written again, and the one that is not the account's is left as it is.
func TestRespondForEveryParticipantOfTheAccount(t *testing.T) {
	s, f, ctx := withWrites(t)
	f.CalIdentities = []map[string]any{
		{"id": "i1", "name": "A", "calendarAddress": "mailto:a@example.org", "isDefault": true},
		{"id": "i2", "name": "A bis", "calendarAddress": "mailto:alias@example.org"}}
	f.CalEvents = append(f.CalEvents, newEvent("iv3", "Atelier", "2026-12-21T18:00:00", "Europe/Paris", "PT1H", []string{"cal-a"}, map[string]any{
		"organizerCalendarAddress": "mailto:prof@example.org", "isOrigin": false,
		"participants": map[string]any{
			"k1": map[string]any{"calendarAddress": "mailto:prof@example.org", "isOwner": true, "role": "chair", "participationStatus": "accepted"},
			"k2": map[string]any{"calendarAddress": "mailto:alias@example.org", "role": "required", "participationStatus": "needs-action"},
			"k3": map[string]any{"calendarAddress": "mailto:a@example.org", "role": "optional", "participationStatus": "accepted"},
			"k4": map[string]any{"calendarAddress": "mailto:autre@example.org", "role": "required", "participationStatus": "needs-action"}}}))
	if err := s.RespondInvitation(ctx, "iv3", "", "DECLINE", mail.InviteReply{}); err != nil {
		t.Fatal(err)
	}
	p := lastUpdate(f, "iv3")
	if len(p) != 2 || p["participants/k2/participationStatus"] != "declined" || p["participants/k3/participationStatus"] != "declined" {
		t.Errorf("both of the account's, no other: %+v", p)
	}
	// One of them is already what is asked: only the other is written.
	f.CalEvents[len(f.CalEvents)-1]["participants"].(map[string]any)["k2"].(map[string]any)["participationStatus"] = "accepted"
	if err := s.RespondInvitation(ctx, "iv3", "", "ACCEPT", mail.InviteReply{}); err != nil {
		t.Fatal(err)
	}
	if p := lastUpdate(f, "iv3"); len(p) != 1 || p["participants/k3/participationStatus"] != "accepted" {
		t.Errorf("only what changes: %+v", p)
	}
}

// The right to write one's own values (mayUpdatePrivate) is a letter of its own: it labels events without writing them.
func TestCalendarRightsOwnValues(t *testing.T) {
	for _, c := range []struct {
		row  map[string]bool
		want string
	}{
		{map[string]bool{"mayReadItems": true, "mayUpdatePrivate": true}, "r" + mail.TagRight},
		{map[string]bool{"mayReadItems": true, "mayWriteAll": true, "mayUpdatePrivate": true}, "rwid" + mail.TagRight},
		{map[string]bool{"mayReadItems": true}, "r"},
	} {
		if got := calendarRights(c.row); got != c.want {
			t.Errorf("%v : %q, attendu %q", c.row, got, c.want)
		}
	}
	if (mail.Folder{Share: true, Rights: "r" + mail.TagRight}).Writable() {
		t.Error("ce droit n'écrit pas l'événement")
	}
}
