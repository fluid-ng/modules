// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"context"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/eas/wbxml"
)

// TestInvitationToTheAccountsName: an invitation addressed to the account's own name asks the device
// for an answer, whatever name the device signed in with.
func TestInvitationToTheAccountsName(t *testing.T) {
	for name, login := range otherSignIns {
		t.Run(name, func(t *testing.T) {
			a, src, _ := bench(t)
			inv := sampleAppointment("Invitation", t)
			inv.Own, inv.OrganizerEmail, inv.Rsvp = false, "claire@example.org", true
			inv.Attendees = []Attendee{{Email: accountName, Status: "NE"}}
			src.AddAppointment(inv)
			a.login = login
			a.folderSync()
			a.sync("10")
			s := a.sync("10")
			if got := text(s, "ResponseRequested"); got != "1" {
				t.Fatalf("ResponseRequested %q, want 1", got)
			}
			if got := text(s, "ResponseType"); got != "5" {
				t.Fatalf("ResponseType %q, want 5 (not answered)", got)
			}
		})
	}
}

// invitedSync puts an invitation to these attendees in the calendar, and gives the device's Sync that
// brings it.
func invitedSync(t *testing.T, a *phone, src *Memory, attendees ...Attendee) *wbxml.Element {
	t.Helper()
	inv := sampleAppointment("Invitation", t)
	inv.Own, inv.OrganizerEmail, inv.Rsvp = false, "claire@example.org", true
	inv.Attendees = attendees
	src.AddAppointment(inv)
	a.folderSync()
	a.sync("10")
	return a.sync("10")
}

// TestInvitationToAnAlias: an invitation addressed to an alias of the account asks for an answer,
// from a device signed in by the account's own name, or in another case.
func TestInvitationToAnAlias(t *testing.T) {
	for _, login := range []string{"", "CAMILLE@example.org"} {
		a, src, _ := bench(t)
		src.Aliases = []string{"C.Martin@example.org"}
		a.login = login
		s := invitedSync(t, a, src, Attendee{Email: "c.martin@example.org", Status: "TE"})
		if got := text(s, "ResponseType"); got != "2" {
			t.Fatalf("%q: ResponseType %q, want 2 (tentative)", login, got)
		}
	}
}

// TestInvitedUnderTwoAddresses: the account invited under its name and an alias answers once, with
// the first one.
func TestInvitedUnderTwoAddresses(t *testing.T) {
	a, src, _ := bench(t)
	src.Aliases = []string{"c.martin@example.org"}
	s := invitedSync(t, a, src, Attendee{Email: "c.martin@example.org", Status: "AC"}, Attendee{Email: accountName, Status: "NE"})
	if n := len(s.FindAll("ResponseType")); n != 1 {
		t.Fatalf("%d ResponseType, want 1", n)
	}
	if got := text(s, "ResponseType"); got != "3" {
		t.Errorf("ResponseType %q, want 3 (accepted, the first address)", got)
	}
}

// TestSomeoneElseIsNotTheAccount: an attendee who is not one of the account's addresses asks nothing
// of the device.
func TestSomeoneElseIsNotTheAccount(t *testing.T) {
	a, src, _ := bench(t)
	src.Aliases = []string{"c.martin@example.org"}
	a.login = "c.martin@example.org"
	s := invitedSync(t, a, src, Attendee{Email: "julien@example.org", Status: "NE"})
	if s.Find("ResponseType") != nil || s.Find("ResponseRequested") != nil {
		t.Fatal("an invitation to someone else asks the device for an answer")
	}
}

// TestOrganiserIsTheNameTyped: a meeting the device creates is organised by the name the device
// signed in with, as before: the account's addresses do not change it.
func TestOrganiserIsTheNameTyped(t *testing.T) {
	a, src, _ := ready(t)
	a.login = `EXAMPLE\c.martin@example.org`
	src.Aliases = []string{"c.martin@example.org"}
	p, c := wbxml.PageAirSync, wbxml.PageCalendar
	s := a.sync("10", writes(wbxml.E(p, "Add", e(p, "ClientId", "c1"), eventData(
		wbxml.E(c, "Attendees", wbxml.E(c, "Attendee", e(c, "Email", "julien@example.org"), e(c, "Name", "Julien"), e(c, "AttendeeType", "1")))))))
	id := text(s.Find("Responses").Find("Add"), "ServerId")
	got, err := src.Appointment(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if got.OrganizerEmail != "c.martin@example.org" {
		t.Errorf("organiser %q, want the name typed", got.OrganizerEmail)
	}
}

// TestOrganiserOfAChangeIsTheNameTyped: a change that gives a meeting its first attendees names the
// organiser as an Add does, by the name the device signed in with, not the account's name.
func TestOrganiserOfAChangeIsTheNameTyped(t *testing.T) {
	a, src, id := ready(t)
	if base, err := src.Appointment(context.Background(), id); err != nil || base.OrganizerEmail != "" {
		t.Fatalf("the meeting must start without an organiser: %+v, %v", base, err)
	}
	a.login = `EXAMPLE\c.martin@example.org`
	src.Aliases = []string{"c.martin@example.org"}
	p, c := wbxml.PageAirSync, wbxml.PageCalendar
	s := a.sync("10", writes(wbxml.E(p, "Change", e(p, "ServerId", id), eventData(
		wbxml.E(c, "Attendees", wbxml.E(c, "Attendee", e(c, "Email", "julien@example.org"), e(c, "Name", "Julien"), e(c, "AttendeeType", "1")))))))
	equal(t, "status", text(s.Find("Responses").Find("Change"), "Status"), "1")
	got, err := src.Appointment(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if got.OrganizerEmail != "c.martin@example.org" {
		t.Errorf("organiser %q, want the name typed", got.OrganizerEmail)
	}
}

func TestNewIdentity(t *testing.T) {
	who := newIdentity(`C.Martin@Example.org`, "camille@example.org", " CB@example.org ", "", "c.martin@example.org")
	if got := strings.Join(who.mine, ","); got != "camille@example.org,cb@example.org,c.martin@example.org" {
		t.Errorf("addresses %q", got)
	}
	if who.login != "C.Martin@Example.org" {
		t.Errorf("login %q: the organiser keeps the name as typed", who.login)
	}
	for addr, want := range map[string]bool{"CAMILLE@example.org": true, "cb@example.org": true, " c.martin@example.org": true,
		"julien@example.org": false, "": false} {
		if who.is(addr) != want {
			t.Errorf("is(%q) = %v", addr, !want)
		}
	}
}
