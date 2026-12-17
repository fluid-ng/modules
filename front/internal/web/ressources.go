// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	netmail "net/mail"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The rooms and equipment of an event, as Classic's editor offers them (ZmApptEditView: the
// location's and equipment's fields, ZmAttendeePicker's search, ZmResourceConflictDialog).

// resourceFields: the form's field for each kind.
var resourceFields = map[string]string{mail.ResourceRoom: "salle", mail.ResourceEquipment: "equipement"}

// ResourceChip is a resource chosen in the form: its name, and what goes back with the form.
type ResourceChip struct {
	Label, Value, Response string
}

func chipsOf(l []mail.Participant) []ResourceChip {
	var out []ResourceChip
	for _, p := range l {
		out = append(out, ResourceChip{Label: p.Label(), Value: mail.WriteAddress(p.Name, p.Email), Response: p.Response})
	}
	return out
}

// resourcesOfForm reads the chosen resources, each once.
func resourcesOfForm(l *i18n.Lang, form map[string][]string) ([]mail.Participant, string) {
	var out []mail.Participant
	seen := map[string]bool{}
	for _, kind := range []string{mail.ResourceRoom, mail.ResourceEquipment} {
		for _, v := range form[resourceFields[kind]] {
			a, err := netmail.ParseAddress(strings.TrimSpace(v))
			if err != nil {
				return nil, l.Tf("This resource is not valid: %s", v)
			}
			if k := strings.ToLower(a.Address); !seen[k] {
				seen[k] = true
				out = append(out, mail.Participant{Name: a.Name, Email: a.Address, Resource: kind})
			}
		}
	}
	return out, ""
}

// resourceSettings is what the form offers; unreadable, nothing more than the location's text.
func (s *Server) resourceSettings(ctx context.Context) mail.ResourceSettings {
	r, err := s.store.ResourceSettings(ctx)
	if err != nil {
		s.log.Warn("calendar resources", "err", err)
		return mail.ResourceSettings{}
	}
	return r
}

// ResourceRow is a resource found, with its availability for the event's slot.
type ResourceRow struct {
	mail.Resource
	Value, Detail, Availability string
	Busy, Unknown               bool
}

// ResourceSearchView is the panel of the search: the fields as typed, then what was found.
type ResourceSearchView struct {
	Kind, Title, Field          string
	Name, Site, Building, Floor string
	Capacity                    string
	Rows                        []ResourceRow
	More, Searched              bool
	Error                       string
}

func (v ResourceSearchView) Rooms() bool { return v.Kind == mail.ResourceRoom }

// searchResources looks for rooms or equipment, and says which are free during the form's slot.
func (s *Server) searchResources(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	field := func(n string) string { return strings.TrimSpace(r.PostFormValue(n)) }
	v := ResourceSearchView{Kind: field("type")}
	settings, err := s.store.ResourceSettings(ctx)
	if errors.Is(err, mail.ErrSession) {
		s.failure(w, r, err)
		return
	}
	if err != nil {
		s.log.Warn("calendar resources", "err", err)
	}
	switch {
	case v.Kind == mail.ResourceRoom && settings.Rooms:
		v.Title, v.Field = lang(r).T("Search for a room"), "salle"
	case v.Kind == mail.ResourceEquipment && settings.Equipment:
		v.Title, v.Field = lang(r).T("Search for equipment"), "equipement"
	default:
		http.NotFound(w, r)
		return
	}
	// Each kind has its own fields: both searches can be open in the form.
	v.Name, v.Site, v.Building, v.Floor = field(v.Field+"-nom"), field(v.Field+"-site"), field(v.Field+"-batiment"), field(v.Field+"-etage")
	if v.Rooms() {
		v.Capacity = field(v.Field + "-capacite")
	}
	q := mail.ResourceSearch{Kind: v.Kind, Name: v.Name, Site: v.Site, Building: v.Building, Floor: v.Floor}
	if v.Capacity != "" {
		n, err := strconv.Atoi(v.Capacity)
		if err != nil || n < 0 {
			v.Error = lang(r).T("Give a capacity as a number of people.")
			s.render(w, r, "ressources", v)
			return
		}
		q.Capacity = n
	}
	found, more, err := s.store.SearchResources(ctx, q)
	if err != nil {
		if errors.Is(err, mail.ErrSession) {
			s.failure(w, r, err)
			return
		}
		s.log.Warn("resource search", "err", err)
		v.Error = lang(r).T("The directory of resources cannot be read for now.")
		s.render(w, r, "ressources", v)
		return
	}
	v.Searched, v.More = true, more
	// Their availability for the slot of the form, when it is valid.
	e, _, problem, err := s.eventOfFormWithoutTitle(r)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	var busy map[string][]mail.Slot
	if problem == "" && len(found) > 0 {
		var addresses []string
		for _, f := range found {
			addresses = append(addresses, f.Email)
		}
		if busy, err = s.store.Availabilities(ctx, addresses, e.Start, e.End, ""); err != nil {
			s.log.Warn("resource availability", "err", err)
			busy = nil
		}
	}
	loc := s.store.Timezone(ctx)
	for _, f := range found {
		row := ResourceRow{Resource: f, Value: mail.WriteAddress(f.Name, f.Email), Detail: resourceDetail(lang(r), f)}
		switch {
		case busy != nil:
			row.Busy, row.Unknown, row.Availability = slotState(lang(r), busy[f.Email], e.Start, e.End, loc)
			row.Availability = cmp.Or(row.Availability, lang(r).T("Free"))
		case problem == "":
			row.Unknown, row.Availability = true, lang(r).T(unknownAvailability) // the server did not say
		}
		v.Rows = append(v.Rows, row)
	}
	s.render(w, r, "ressources", v)
}

// resourceDetail says where a resource is, and how many a room holds.
func resourceDetail(l *i18n.Lang, r mail.Resource) string {
	var parts []string
	if r.Capacity > 0 {
		parts = append(parts, l.Tf("%d seats", r.Capacity))
	}
	for _, p := range []struct{ label, v string }{{"%s", r.Site}, {i18n.Mark("building %s"), r.Building}, {i18n.Mark("floor %s"), r.Floor}} {
		if p.v != "" {
			parts = append(parts, l.Tf(p.label, p.v))
		}
	}
	if r.Note != "" {
		parts = append(parts, r.Note)
	}
	return strings.Join(parts, " · ")
}

var unknownAvailability = i18n.Mark("Unknown availability")

// slotState says what the server knows of an address over a slot: busy, and when; unknown, when it
// has no data for part of it (n: a calendar the account may not read); free otherwise, said by the
// caller. Busy goes first.
func slotState(l *i18n.Lang, slots []mail.Slot, start, end time.Time, loc *time.Location) (busy, unknown bool, text string) {
	for _, c := range slots {
		if !c.Start.Before(end) || !c.End.After(start) {
			continue
		}
		if c.State == "n" {
			unknown = true
			continue
		}
		return true, false, busyText(l, c, loc)
	}
	if unknown {
		return false, true, l.T(unknownAvailability)
	}
	return false, false, ""
}

// busyText says a busy span; whole days, as a whole-day event gives them, by their dates.
func busyText(l *i18n.Lang, c mail.Slot, loc *time.Location) string {
	state := l.T(map[string]string{"b": i18n.Mark("Busy|state"), "t": i18n.Mark("Maybe busy"), "u": i18n.Mark("Away")}[c.State])
	a, b := c.Start.In(loc), c.End.In(loc)
	if a.Equal(midnight(a)) && b.Equal(midnight(b)) && b.After(a) {
		last := b.AddDate(0, 0, -1)
		if !last.After(a) {
			return l.Tf("%s all day", state)
		}
		return l.Tf("%s from %d %s to %d %s", state, a.Day(), monthName(l, a.Month()), last.Day(), monthName(l, last.Month()))
	}
	return l.Tf("%s from %s to %s", state, a.Format("15:04"), b.Format("15:04"))
}

// conflictLines say, occurrence by occurrence, which resources are not free.
func conflictLines(lg *i18n.Lang, l []mail.Conflict, e mail.Event, loc *time.Location) []string {
	names := map[string]string{}
	for _, p := range e.Participants {
		names[strings.ToLower(p.Email)] = p.Label()
	}
	var out []string
	for _, c := range l {
		var who []string
		for _, a := range c.Busy {
			who = append(who, cmp.Or(names[a], a))
		}
		slices.Sort(who)
		day := dateLongue(lg, c.Start.In(loc))
		if !e.WholeDay {
			day += ", " + c.Start.In(loc).Format("15:04")
		}
		out = append(out, lg.Tf("%s: %s", day, strings.Join(who, ", ")))
	}
	return out
}

// checkResources asks, before an event is written with rooms or equipment, whether they are free
// at each of its dates, as Classic does (ZmApptComposeController.checkConflicts). The answer is a
// refusal for the form, with the dates; one confirms it only where the class of service lets an
// event keep a busy resource. When the check fails (a slow server, a resource's mailbox made at
// first use), the form says so once, and saves only on « Enregistrer quand même »: Classic saves
// without a word, and one would learn it from the resource's refusal. That button asks again, and
// saves without the check only when it fails again: it never passes over a conflict.
func (s *Server) checkResources(r *http.Request, e *mail.Event, form *EventFormView) string {
	addresses := e.ResourceAddresses()
	if len(addresses) == 0 {
		return ""
	}
	ctx := r.Context()
	settings := s.resourceSettings(ctx)
	if r.PostFormValue("conflits") == "1" && settings.DoubleBooking {
		return ""
	}
	check := *e
	if id := r.PathValue("id"); id != "" {
		if old, err := s.store.Event(ctx, id, ""); err == nil {
			check.UID = old.UID // the server excludes the event by it
		}
	}
	conflicts, err := s.store.ResourceConflicts(ctx, check, addresses, mail.ConflictHorizon(check))
	switch {
	case errors.Is(err, mail.ErrSession):
		return "" // the save says it
	case err != nil && r.PostFormValue("nonverifie") == "1":
		s.log.Warn("resource conflicts, saved without a check at the user's request", "err", err)
		return ""
	case err != nil:
		s.log.Warn("resource conflicts", "err", err)
		form.ConfirmUnchecked = true
		if len(e.Rooms()) == 0 {
			return lang(r).T("The check of the equipment did not complete: the server did not answer in time. “Save anyway” books without checking: a taken resource may refuse the invitation.")
		}
		return lang(r).T("The check of the rooms did not complete: the server did not answer in time. “Save anyway” books without checking: a taken resource may refuse the invitation.")
	}
	if len(conflicts) == 0 {
		return ""
	}
	form.Conflicts, form.ConfirmConflicts = conflictLines(lang(r), conflicts, *e, s.store.Timezone(ctx)), settings.DoubleBooking
	if settings.DoubleBooking {
		return lang(r).T("These resources are not free on all the dates: they will refuse the invitation for these.")
	}
	return lang(r).T("These resources are not free on all the dates: choose others, or another time.")
}
