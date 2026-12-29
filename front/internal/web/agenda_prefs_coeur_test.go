// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// calendarCore is a source whose calendar settings are its own, as the core's: the view, the first day, the working hours, the length of a
// new event and what the views show; not the reminder, nor the calendar a new event goes in. keeps says whether it gives them at all.
type calendarCore struct {
	*demo.Store
	keeps bool
}

func (calendarCore) NoClassic() bool { return true }
func (calendarCore) Unoffered(key string) bool {
	return key == mail.UnofferedCalendarNewEvent
}
func (c calendarCore) SettingOffered(_ context.Context, card string) bool {
	return c.keeps || card != mail.CardCalendar
}

// The card of a source that keeps neither the reminder nor the calendar of a new event does not ask them, and saving it leaves them as they
// were; the length, the view, the first day, the working hours and the display are written.
func TestTheCalendarCardOfASourceThatKeepsNoReminderAsksNone(t *testing.T) {
	account, h, _ := tasksAtTime(t, func(d *demo.Store) mail.Store { return calendarCore{d, true} })
	_, page := get(t, h, "/ng/reglages/agenda", nil)
	for _, want := range []string{`id="agenda-carte"`, `name="duree"`, `name="vue"`, `name="premier"`, `name="refuses"`, `name="semaines"`, `name="debut-1"`} {
		if !strings.Contains(page, want) {
			t.Errorf("manque %s", want)
		}
	}
	for _, not := range []string{`name="rappel"`, `name="defaut"`, `Rappel par défaut`} {
		if strings.Contains(page, not) {
			t.Errorf("la carte demande ce que la source ne garde pas : %s", not)
		}
	}
	before, _ := account.CalendarPrefs(t.Context())
	form := calendarForm("mois", "0", map[int][2]string{1: {"09:00", "18:00"}})
	form.Set("nouveaux", "1")
	form.Set("duree", "90")
	form.Set("semaines", "1")
	if res, body := sendForm(t, h, "/ng/reglages/agenda", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("%d : %s", res.StatusCode, body)
	}
	p, _ := account.CalendarPrefs(t.Context())
	if p.InitialView != mail.ViewMonth || p.FirstDay != time.Sunday || p.Duration != 90*time.Minute || p.ShowDeclined || !p.WeekNumbers ||
		p.Work[time.Monday] != (mail.WorkDay{On: true, Start: 9 * 60, End: 18 * 60}) {
		t.Errorf("écrit : %+v", p)
	}
	if p.Reminder != before.Reminder || p.DefaultCalendar != before.DefaultCalendar {
		t.Errorf("le rappel et l'agenda des nouveaux événements ont changé : %+v → %+v", before, p)
	}
	// A length that is none is said, and nothing is written.
	bad := calendarForm("semaine", "1", nil)
	bad.Set("nouveaux", "1")
	bad.Set("duree", "abc")
	if res, body := sendForm(t, h, "/ng/reglages/agenda", bad); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Choisissez la durée des nouveaux événements.") {
		t.Errorf("%d : %s", res.StatusCode, body)
	}
	if q, _ := account.CalendarPrefs(t.Context()); q != p {
		t.Errorf("une saisie refusée a écrit : %+v", q)
	}
}

// A source that does not give the calendar's settings shows no card, says nothing of them, and refuses their form.
func TestTheCalendarCardIsLeftOutWhenTheSourceDoesNotKeepTheSettings(t *testing.T) {
	_, h, _ := tasksAtTime(t, func(d *demo.Store) mail.Store { return calendarCore{d, false} })
	_, page := get(t, h, "/ng/reglages/agenda", nil)
	if strings.Contains(page, `id="agenda-carte"`) || strings.Contains(page, "ne peuvent pas être lus") {
		t.Error("la carte, ou sa phrase d'excuse, est là pour une source qui ne garde rien")
	}
	if res, _ := sendForm(t, h, "/ng/reglages/agenda", calendarForm("mois", "1", nil)); res.StatusCode != http.StatusForbidden {
		t.Errorf("le formulaire est reçu : %d", res.StatusCode)
	}
}
