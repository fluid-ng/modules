// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The planner of an event's form, as Classic's (ZmFreeBusySchedulerView): a day, half-hour by
// half-hour, for the account and for each participant, room and equipment, and a row « Tous » whose
// half-hours move the event there. Under it, the next free slots for all, as Classic suggests them
// (ZmScheduleAssistantView): within the account's working hours, from now on, a half-hour being
// taken when anyone counted is busy, tentative or away there. An optional participant is shown but
// not counted; nor is one whose calendar cannot be read, which the planner says. The event being
// changed does not hold its own place (excludeUid).

const (
	plannerStep     = 30 * time.Minute
	suggestionsDays = 14
	suggestionsMax  = 5
	plannerLayout   = "2006-01-02T15:04"
)

// PlannerCell is a half-hour of a row. In the row « Tous », Start and End are where the event goes
// when it is chosen.
type PlannerCell struct {
	State      string // libre, occupe, provisoire, absent, inconnu
	Title      string
	Chosen     bool // within the event's slot
	Start, End string
}

// AvailabilityView is a row: someone, their state over the event's slot, and their day.
type AvailabilityView struct {
	Address       string
	Role          string // Vous, facultatif, salle, équipement
	Busy, Unknown bool
	Detail        string
	Cells         []PlannerCell
}

// Suggestion is a free slot for all, and where it puts the event.
type Suggestion struct {
	Label, Start, End string
}

// AvailabilitiesView is the planner.
type AvailabilitiesView struct {
	Rows                      []AvailabilityView
	All                       *AvailabilityView
	Error                     string
	Day, DayLabel, Prev, Next string
	Hours                     []string
	Suggestions               []Suggestion
	NotCounted                []string
	WholeDay                  bool
}

var stateNames = map[string]string{"libre": i18n.Mark("Free"), "occupe": i18n.Mark("Busy|state"), "provisoire": i18n.Mark("Maybe busy"), "absent": i18n.Mark("Away"), "inconnu": i18n.Mark("Unknown")}

// stateOver is someone's state over a span: away, then busy, then tentative, then unknown, then free.
func stateOver(slots []mail.Slot, start, end time.Time) string {
	rank := map[string]int{"u": 4, "b": 3, "t": 2, "n": 1}
	best := ""
	for _, c := range slots {
		if c.Start.Before(end) && c.End.After(start) && rank[c.State] > rank[best] {
			best = c.State
		}
	}
	return map[string]string{"u": "absent", "b": "occupe", "t": "provisoire", "n": "inconnu", "": "libre"}[best]
}

// taken says whether a state keeps a slot from being suggested: an unknown one does not.
func taken(state string) bool { return state == "occupe" || state == "provisoire" || state == "absent" }

type plannedPerson struct {
	address, label, role string
	counted              bool
}

// availabilities shows the planner of the form's event, for the day asked (jour) or the event's.
func (s *Server) availabilities(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	e, _, pattern, err := s.eventOfFormWithoutTitle(r)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if pattern != "" {
		s.render(w, r, "dispos", AvailabilitiesView{Error: pattern})
		return
	}
	if len(e.Participants) == 0 {
		s.render(w, r, "dispos", AvailabilitiesView{Error: lang(r).T("Add participants, a room or equipment first.")})
		return
	}
	ctx := r.Context()
	loc := s.store.Timezone(ctx)
	prefs, err := s.store.CalendarPrefs(ctx)
	if err != nil {
		s.log.Warn("calendar preferences", "err", err)
		prefs = mail.DefaultCalendarPrefs()
	}
	var people []plannedPerson
	if me := s.account(r); me != "" && !slices.ContainsFunc(e.Participants, func(p mail.Participant) bool { return strings.EqualFold(p.Email, me) }) {
		people = append(people, plannedPerson{me, lang(r).T("You"), "", true})
	}
	for _, p := range e.Participants {
		role := lang(r).T(map[string]string{mail.ResourceRoom: i18n.Mark("room"), mail.ResourceEquipment: i18n.Mark("equipment")}[p.Resource])
		if p.Optional {
			role = lang(r).T("optional")
		}
		people = append(people, plannedPerson{p.Email, p.Label(), role, !p.Optional})
	}
	day := midnight(e.Start.In(loc))
	if d, err := time.ParseInLocation("2006-01-02", r.PostFormValue("jour"), loc); err == nil {
		day = d
	}
	end := day.AddDate(0, 0, suggestionsDays)
	uid := ""
	if id := r.PostFormValue("evenement"); id != "" {
		if old, err := s.store.Event(ctx, id, ""); err == nil {
			uid = old.UID
		}
	}
	addresses := make([]string, len(people))
	for i, p := range people {
		addresses[i] = p.address
	}
	busy, err := s.store.Availabilities(ctx, addresses, minTime(day, e.Start), maxTime(end, e.End), uid)
	if err != nil {
		if errors.Is(err, mail.ErrSession) {
			s.failure(w, r, err)
			return
		}
		s.render(w, r, "dispos", AvailabilitiesView{Error: lang(r).T("The availabilities cannot be read for now.")})
		return
	}
	v := AvailabilitiesView{Day: day.Format("2006-01-02"), DayLabel: dateLongue(lang(r), day), WholeDay: e.WholeDay,
		Prev: day.AddDate(0, 0, -1).Format("2006-01-02"), Next: day.AddDate(0, 0, 1).Format("2006-01-02")}
	from, to := gridHours(prefs.Work[day.Weekday()], e, day, loc)
	for m := from; m < to; m += 60 {
		v.Hours = append(v.Hours, fmt.Sprintf("%d h", m/60))
	}
	half := func(m int) (time.Time, time.Time) {
		t := time.Date(day.Year(), day.Month(), day.Day(), 0, m, 0, 0, loc)
		return t, t.Add(plannerStep)
	}
	duration := e.End.Sub(e.Start)
	all := AvailabilityView{Address: lang(r).T("All|availability")}
	for m := from; m < to; m += 30 {
		a, b := half(m)
		state := "libre"
		for _, p := range people {
			if st := stateOver(busy[p.address], a, b); p.counted && taken(st) && (state == "libre" || st != "provisoire") {
				state = st
			}
		}
		if state == "absent" {
			state = "occupe"
		}
		all.Cells = append(all.Cells, PlannerCell{State: state, Title: lang(r).Tf("%s · %s: place the event there", a.Format("15:04"), lang(r).T(stateNames[state])),
			Chosen: chosen(e, a, b), Start: a.Format(plannerLayout), End: a.Add(duration).Format(plannerLayout)})
	}
	v.All = &all
	for _, p := range people {
		row := AvailabilityView{Address: p.label, Role: p.role}
		row.Busy, row.Unknown, row.Detail = slotState(lang(r), busy[p.address], e.Start, e.End, loc)
		row.Detail = cmp.Or(row.Detail, lang(r).T("Available"))
		for m := from; m < to; m += 30 {
			a, b := half(m)
			st := stateOver(busy[p.address], a, b)
			row.Cells = append(row.Cells, PlannerCell{State: st, Title: a.Format("15:04") + " · " + lang(r).T(stateNames[st]), Chosen: chosen(e, a, b)})
		}
		v.Rows = append(v.Rows, row)
		if p.counted && slices.ContainsFunc(busy[p.address], func(c mail.Slot) bool { return c.State == "n" }) {
			v.NotCounted = append(v.NotCounted, p.label)
		}
	}
	if !e.WholeDay {
		v.Suggestions = suggest(lang(r), people, busy, prefs, day, s.now().In(loc), duration, loc)
	}
	s.render(w, r, "dispos", v)
}

// gridHours are the day's hours shown, in minutes: the working day, or 8 to 18 on a day off,
// widened to the event's slot on its day, whole hours.
func gridHours(work mail.WorkDay, e mail.Event, day time.Time, loc *time.Location) (int, int) {
	from, to := 8*60, 18*60
	if work.On && work.End > work.Start {
		from, to = work.Start, work.End
	}
	if !e.WholeDay {
		minutes := func(t time.Time) int {
			t = t.In(loc)
			return int(t.Sub(day) / time.Minute)
		}
		if s := minutes(e.Start); s >= 0 && s < 24*60 {
			from = min(from, s)
		}
		if s, f := minutes(e.Start), minutes(e.End); f > 0 && s < 24*60 {
			to = max(to, f)
		}
	}
	return from / 60 * 60, min((to+59)/60*60, 24*60)
}

// chosen says whether a half-hour lies within the event.
func chosen(e mail.Event, a, b time.Time) bool {
	if e.WholeDay {
		return !a.Before(midnight(e.Start)) && a.Before(midnight(e.End).AddDate(0, 0, 1))
	}
	return a.Before(e.End) && b.After(e.Start)
}

// suggest finds the next free slots for all those counted, in the account's working hours, from
// the planner's day and never before now, one not overlapping the one before.
func suggest(l *i18n.Lang, people []plannedPerson, busy map[string][]mail.Slot, prefs mail.CalendarPrefs, day, now time.Time, duration time.Duration, loc *time.Location) []Suggestion {
	if duration <= 0 {
		return nil // a slot longer than the working day finds none either
	}
	var out []Suggestion
	var after time.Time
	for i := range suggestionsDays {
		d := day.AddDate(0, 0, i)
		work := prefs.Work[d.Weekday()]
		if !work.On {
			continue
		}
		for m := work.Start; ; m += 30 {
			a := time.Date(d.Year(), d.Month(), d.Day(), 0, m, 0, 0, loc)
			b := a.Add(duration)
			if b.After(time.Date(d.Year(), d.Month(), d.Day(), 0, work.End, 0, 0, loc)) {
				break
			}
			if a.Before(now) || a.Before(after) {
				continue
			}
			if slices.ContainsFunc(people, func(p plannedPerson) bool { return p.counted && taken(stateOver(busy[p.address], a, b)) }) {
				continue
			}
			out = append(out, Suggestion{Label: l.Tf("%s %d %s, %s – %s", dayName(l, a.Weekday()), a.Day(), monthName(l, a.Month()), a.Format("15:04"), b.Format("15:04")),
				Start: a.Format(plannerLayout), End: b.Format(plannerLayout)})
			after = b
			if len(out) == suggestionsMax {
				return out
			}
		}
	}
	return out
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
