// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// guestsMark is what an event with guests carries, after its time: the mark of who invites, or of
// an invitation received, its words for a screen reader.
func guestsMark(organizer bool) string {
	if organizer {
		return `<span class="ev-invites" title="Avec des invités">` + string(icon("invites"))
	}
	return `<span class="ev-invites ev-invitation" title="Invitation reçue">` + string(icon("invitation"))
}

// In every view of the calendar, an event with guests says so after its time, the title untouched:
// « Point d’équipe », which the account organizes with Claire and Julien, « Réunion de rentrée »,
// to which Claire invites it; « Dentiste », with no one, says nothing.
func TestAgendaGuestsMark(t *testing.T) {
	_, h := serverAccount(t)
	for _, view := range []string{mail.ViewDay, mail.ViewWorkWeek, mail.ViewWeek, mail.ViewMonth, mail.ViewList} {
		// Wednesday 4: the Réunion de rentrée; Point d’équipe is on Mondays, outside the day view.
		_, page := get(t, h, "/ng/agenda?vue="+view+"&d=2026-11-04", nil)
		block := func(title string) string {
			i := strings.Index(page, title)
			if i < 0 {
				return ""
			}
			start := strings.LastIndex(page[:i], "<button")
			end := strings.Index(page[i:], "</button>")
			return page[start : i+end]
		}
		reunion := block("Réunion de rentrée")
		if !strings.Contains(reunion, guestsMark(false)) || !strings.Contains(reunion, `<span class="masque">, Invitation reçue</span>`) {
			t.Errorf("%s : « Réunion de rentrée » sans sa marque :\n%s", view, reunion)
		}
		if view != mail.ViewDay {
			if b := block("Point d’équipe"); !strings.Contains(b, guestsMark(true)) || !strings.Contains(b, `<span class="masque">, Avec des invités</span>`) {
				t.Errorf("%s : « Point d’équipe » sans sa marque :\n%s", view, b)
			}
			if b := block("Dentiste"); b == "" || strings.Contains(b, "ev-invites") {
				t.Errorf("%s : « Dentiste » marqué, ou absent :\n%s", view, b)
			}
		}
		// After the time, never before the title in the grid.
		if view == mail.ViewWeek {
			if !regexp.MustCompile(`<strong>Réunion de rentrée</strong><span>10:00<span class="ev-invites`).MatchString(reunion) {
				t.Errorf("semaine : la marque n'est pas après l'heure :\n%s", reunion)
			}
		}
	}
}

// « Invitation reçue » only where the account is invited: not organizing it, a reply of its own
// asked, in a calendar of its own. A share only looked at, or an event someone else organizes
// without asking the account, only says there are guests.
func TestGuestsLabel(t *testing.T) {
	for _, c := range []struct {
		v       EventView
		label   string
		invited bool
	}{
		{EventView{Event: mail.Event{Guests: true, Organizer: true}}, "Avec des invités", false},
		{EventView{Event: mail.Event{Guests: true, Response: mail.ResponseWaiting}}, "Invitation reçue", true},
		{EventView{Event: mail.Event{Guests: true, Response: mail.ResponseAccepted}, Shared: true}, "Avec des invités", false},
		{EventView{Event: mail.Event{Guests: true, Organizer: true, Response: mail.ResponseAccepted}}, "Avec des invités", false},
		{EventView{Event: mail.Event{Guests: true}}, "Avec des invités", false},
		{EventView{Event: mail.Event{Response: mail.ResponseWaiting}}, "", false},
	} {
		if got, inv := french.T(c.v.GuestsLabel()), c.v.GuestsInvited(); got != c.label || inv != c.invited {
			t.Errorf("%+v : %q %v", c.v, got, inv)
		}
	}
	// The grid knows a share by its calendar: the same invitation, in Claire's calendar mounted
	// here, is hers.
	start := time.Date(2026, 11, 4, 10, 0, 0, 0, time.UTC)
	e := mail.Event{ID: "9", Title: "Comité", Start: start, End: start.Add(time.Hour), Guests: true, Response: mail.ResponseWaiting}
	for _, c := range []struct {
		calendar mail.Folder
		label    string
	}{{mail.Folder{ID: "10"}, "Invitation reçue"}, {mail.Folder{ID: "261", Share: true, Link: true}, "Avec des invités"}, {mail.Folder{ID: "262", Share: true}, "Avec des invités"}} {
		e.CalendarID = c.calendar.ID
		day := &DayView{Date: time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)}
		distribute([]mail.Event{e}, []*DayView{day}, map[string]mail.Folder{c.calendar.ID: c.calendar}, time.UTC)
		var got []string
		for _, l := range [][]EventView{day.Timed, day.AllDay, day.All} {
			for _, v := range l {
				got = append(got, french.T(v.GuestsLabel()))
			}
		}
		if len(got) == 0 || got[0] != c.label {
			t.Errorf("agenda %s : %q, attendu %q", c.calendar.ID, got, c.label)
		}
	}
}

// An all-day event with guests is marked before its title, there being no time; one without, not.
func TestAgendaGuestsMarkAllDay(t *testing.T) {
	s, err := New(demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	day := DayView{Date: time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC), Key: "2026-11-04",
		AllDay: []EventView{{Event: mail.Event{ID: "1", Title: "Séminaire", WholeDay: true, Guests: true, Organizer: true}},
			{Event: mail.Event{ID: "2", Title: "Congé", WholeDay: true}}}}
	w := httptest.NewRecorder()
	s.render(w, httptest.NewRequest(http.MethodGet, "/", nil), "ag-grille", CalendarView{Days: []DayView{day}})
	out := w.Body.String()
	conge := out[strings.LastIndex(out[:strings.Index(out, ">Congé<")], "<button"):]
	if !strings.Contains(out, `title="Séminaire">`+guestsMark(true)) || strings.Contains(conge[:strings.Index(conge, "</button>")], "ev-invites") {
		t.Errorf("journée entière :\n%s", out)
	}
}
