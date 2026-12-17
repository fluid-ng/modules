// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The demo server's rooms and equipment. The council room is taken every day from 14:00 to 16:00;
// the others are busy only with the events that hold them.
var resourcesDemo = []mail.Resource{
	{Email: "salle-monet@exemple.fr", Name: "Salle Monet", Kind: mail.ResourceRoom, Capacity: 12, Site: "Siège", Building: "A", Floor: "2", Note: "Écran et visioconférence"},
	{Email: "salle-renoir@exemple.fr", Name: "Salle Renoir", Kind: mail.ResourceRoom, Capacity: 6, Site: "Siège", Building: "A", Floor: "3"},
	{Email: "salle-conseil@exemple.fr", Name: "Salle du conseil", Kind: mail.ResourceRoom, Capacity: 30, Site: "Siège", Building: "B", Floor: "1"},
	{Email: "videoprojecteur@exemple.fr", Name: "Vidéoprojecteur", Kind: mail.ResourceEquipment, Site: "Siège"},
	{Email: "ecran-mobile@exemple.fr", Name: "Écran mobile", Kind: mail.ResourceEquipment, Site: "Annexe"},
}

const councilRoom = "salle-conseil@exemple.fr"

// ResourceSettings: everything on; RefuseDoubleBooking sets a class of service that does not let
// an event keep a busy resource.
func (s *Store) ResourceSettings(context.Context) (mail.ResourceSettings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return mail.ResourceSettings{Rooms: true, Equipment: true, DoubleBooking: !s.noDoubleBooking}, nil
}

// RefuseDoubleBooking is for the tests.
func (s *Store) RefuseDoubleBooking() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noDoubleBooking = true
}

// SearchResources matches each given field, ignoring accents and case; the capacity is a minimum.
func (s *Store) SearchResources(_ context.Context, q mail.ResourceSearch) ([]mail.Resource, bool, error) {
	has := func(v, want string) bool {
		return want == "" || strings.Contains(mail.Fold(v), mail.Fold(strings.TrimSpace(want)))
	}
	var out []mail.Resource
	for _, r := range resourcesDemo {
		if r.Kind == q.Kind && has(r.Name, q.Name) && has(r.Site, q.Site) && has(r.Building, q.Building) &&
			(q.Floor == "" || r.Floor == strings.TrimSpace(q.Floor)) && r.Capacity >= q.Capacity {
			out = append(out, r)
		}
	}
	return out, false, nil
}

func isResourceDemo(address string) bool {
	return slices.ContainsFunc(resourcesDemo, func(r mail.Resource) bool { return strings.EqualFold(r.Email, address) })
}

// busySlots are a resource's busy times between two instants: the council's afternoons, and the
// events that it accepted, but the one being written.
func (s *Store) busySlots(address string, from, to time.Time, except string) []mail.Slot {
	var out []mail.Slot
	if strings.EqualFold(address, councilRoom) {
		for d := midnightIn(from, s.zone()); d.Before(to); d = d.AddDate(0, 0, 1) {
			if a, b := d.Add(14*time.Hour), d.Add(16*time.Hour); a.Before(to) && b.After(from) {
				out = append(out, mail.Slot{Start: a, End: b, State: "b"})
			}
		}
	}
	for _, e := range s.events {
		if e.ID == except || e.Cancelled || !slices.ContainsFunc(e.Participants, func(p mail.Participant) bool {
			return strings.EqualFold(p.Email, address) && p.Response == "AC"
		}) {
			continue
		}
		for _, d := range datesSeries(e, to) {
			if end := d.Add(e.End.Sub(e.Start)); d.Before(to) && end.After(from) {
				out = append(out, mail.Slot{Start: d, End: end, State: "b"})
			}
		}
	}
	return out
}

func midnightIn(t time.Time, loc *time.Location) time.Time {
	t = t.In(loc)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
}

// ResourceConflicts checks each occurrence up to the horizon.
func (s *Store) ResourceConflicts(_ context.Context, e mail.Event, addresses []string, until time.Time) ([]mail.Conflict, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conflicts(e, addresses, until), nil
}

func (s *Store) conflicts(e mail.Event, addresses []string, until time.Time) []mail.Conflict {
	length := e.End.Sub(e.Start)
	var out []mail.Conflict
	for _, d := range datesSeries(e, until) {
		if d.After(until) {
			break
		}
		c := mail.Conflict{Start: d}
		for _, a := range addresses {
			if len(s.busySlots(a, d, d.Add(length), e.ID)) > 0 {
				c.Busy = append(c.Busy, strings.ToLower(a))
			}
		}
		if len(c.Busy) > 0 {
			out = append(out, c)
		}
	}
	return out
}

// answerResources is what a resource's own mailbox does with an invitation
// (zimbraCalResAutoAcceptDecline, zimbraCalResAutoDeclineIfBusy): it accepts, or declines when it is
// busy at one of the occurrences.
func (s *Store) answerResources(e *mail.Event) {
	for i, p := range e.Participants {
		if p.Resource == "" || !isResourceDemo(p.Email) {
			continue
		}
		e.Participants[i].Response = "AC"
		if len(s.conflicts(*e, []string{p.Email}, mail.ConflictHorizon(*e))) > 0 {
			e.Participants[i].Response = "DE"
		}
	}
}

// resourceAvailabilities adds the resources' busy times to what Availabilities gives.
func (s *Store) resourceAvailabilities(out map[string][]mail.Slot, addresses []string, start, end time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range addresses {
		if isResourceDemo(a) {
			if l := s.busySlots(a, start, end, ""); len(l) > 0 {
				out[a] = l
			}
		}
	}
}
