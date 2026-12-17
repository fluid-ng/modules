// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func newEventsForm(reminder, duration, calendar string, declined, weeks bool) url.Values {
	f := calendarForm("semaine", "1", map[int][2]string{1: {"08:00", "17:00"}})
	f.Set("nouveaux", "1")
	f.Set("rappel", reminder)
	f.Set("duree", duration)
	f.Set("defaut", calendar)
	if declined {
		f.Set("refuses", "1")
	}
	if weeks {
		f.Set("semaines", "1")
	}
	return f
}

// Préférences › Agenda, as Classic's: what new events start with, and what the views show.
func TestCalendarSettingsNewEvents(t *testing.T) {
	account, h := serverAccount(t)
	_, page := get(t, h, "/ng/reglages/agenda", nil)
	for _, want := range []string{`<input type="hidden" name="nouveaux" value="1">`, `<option value="15" selected>15 min avant</option>`, `<option value="-1">Au moment de l’événement</option>`,
		`<option value="60" selected>1 h</option>`, `<option value="10" selected>Agenda</option>`, `<option value="258">Équipe</option>`,
		`name="refuses" value="1" checked`, `name="semaines" value="1">`} {
		if !strings.Contains(page, want) {
			t.Errorf("manque %s", want)
		}
	}
	if res, _ := sendForm(t, h, "/ng/reglages/agenda", newEventsForm("-1", "30", "258", false, true)); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("%d", res.StatusCode)
	}
	p, _ := account.CalendarPrefs(t.Context())
	if p.Reminder != mail.ReminderAtStart || p.Duration != 30*time.Minute || p.DefaultCalendar != "258" || p.ShowDeclined || !p.WeekNumbers {
		t.Errorf("%+v", p)
	}
	// A form without them (opened before, an older test) keeps them.
	if res, _ := sendForm(t, h, "/ng/reglages/agenda", calendarForm("mois", "1", map[int][2]string{1: {"08:00", "17:00"}})); res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.StatusCode)
	}
	if q, _ := account.CalendarPrefs(t.Context()); q.Reminder != p.Reminder || q.Duration != p.Duration || q.DefaultCalendar != p.DefaultCalendar || q.ShowDeclined || !q.WeekNumbers || q.InitialView != mail.ViewMonth {
		t.Errorf("gardés : %+v", q)
	}
	// Only what is offered, or what the account has.
	for _, c := range []struct {
		want string
		form url.Values
	}{
		{"Ce choix n’est pas proposé.", newEventsForm("7", "30", "258", true, false)},
		{"Ce choix n’est pas proposé.", newEventsForm("15", "25", "258", true, false)},
		{"Ce choix n’est pas proposé.", newEventsForm("15", "30", "999", true, false)},
		{"Choisissez le rappel, la durée", newEventsForm("bientôt", "30", "258", true, false)},
	} {
		if res, body := sendForm(t, h, "/ng/reglages/agenda", c.form); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, c.want) {
			t.Errorf("%s %v : %d", c.want, c.form, res.StatusCode)
		}
	}
	// Set elsewhere, a reminder Classic does not offer shows, and is kept as it is.
	p.Reminder, p.Duration = 25, 50*time.Minute
	_ = account.WriteCalendarPrefs(t.Context(), p)
	if _, page = get(t, h, "/ng/reglages/agenda", nil); !strings.Contains(page, `<option value="25" selected>25 min avant</option>`) || !strings.Contains(page, `<option value="50" selected>50 min</option>`) {
		t.Error("le rappel posé ailleurs n'est pas montré")
	}
	if res, _ := sendForm(t, h, "/ng/reglages/agenda", newEventsForm("25", "50", "258", false, true)); res.StatusCode != http.StatusSeeOther {
		t.Errorf("gardé tel quel : %d", res.StatusCode)
	}
}

// A new event starts as set: its reminder, its length, its calendar; a slot chosen keeps its end.
func TestNewEventDefaults(t *testing.T) {
	account, h := serverAccount(t)
	p := mail.DefaultCalendarPrefs()
	p.Reminder, p.Duration, p.DefaultCalendar = mail.ReminderAtStart, 30*time.Minute, "258"
	_ = account.WriteCalendarPrefs(t.Context(), p)
	htmx := map[string]string{"HX-Request": "true"}
	_, form := get(t, h, "/ng/agenda/nouveau?debut=2030-03-05T14:00", htmx)
	for _, want := range []string{`name="heurefin" type="time" value="14:30"`, `<option value="-1" selected>Au moment de l’événement</option>`, `<option value="258" selected>`} {
		if !strings.Contains(form, want) {
			t.Errorf("manque %s", want)
		}
	}
	if _, form = get(t, h, "/ng/agenda/nouveau?debut=2030-03-05T14:00&fin=2030-03-05T16:00", htmx); !strings.Contains(form, `value="16:00"`) {
		t.Error("le créneau choisi perd sa fin")
	}
	// A calendar no longer writable: the main one.
	p.DefaultCalendar = "999"
	_ = account.WriteCalendarPrefs(t.Context(), p)
	if _, form = get(t, h, "/ng/agenda/nouveau", htmx); !strings.Contains(form, `<option value="10" selected>`) {
		t.Error("agenda disparu : pas de repli sur l'agenda principal")
	}
	// Saved at the start, the record says so.
	f := formEvent("Point au début")
	f.Set("rappel", "-1")
	f.Set("datedebut", time.Now().AddDate(0, 0, 2).Format(time.DateOnly))
	f.Set("datefin", f.Get("datedebut"))
	if res, _ := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", f); res.StatusCode != http.StatusNoContent {
		t.Fatal(res.StatusCode)
	}
	e := eventDemo(t, account, "Point au début")
	if e.Reminder != mail.ReminderAtStart {
		t.Errorf("rappel : %d", e.Reminder)
	}
	if _, card := get(t, h, "/ng/agenda/e/"+e.ID, htmx); !strings.Contains(card, "<dt>Rappel</dt><dd>Au moment de l’événement</dd>") {
		t.Error("fiche")
	}
}

// Week numbers in the small calendar and the month, when asked; declined events hidden, when asked.
func TestCalendarWeeksAndDeclined(t *testing.T) {
	account, h := serverAccount(t)
	_, month := get(t, h, "/ng/agenda?vue=mois&d=2026-11-04", nil)
	if strings.Contains(month, `class="ag-sem"`) || strings.Contains(month, `class="mini-sem"`) {
		t.Error("numéros sans les demander")
	}
	p := mail.DefaultCalendarPrefs()
	p.WeekNumbers = true
	_ = account.WriteCalendarPrefs(t.Context(), p)
	_, month = get(t, h, "/ng/agenda?vue=mois&d=2026-11-04", nil)
	for _, want := range []string{`<span class="ag-sem" title="Semaine 45">S45</span>`, `<span class="mini-sem" title="Semaine 44">44</span>`, `class="mini semaines"`} {
		if !strings.Contains(month, want) {
			t.Errorf("manque %s", want)
		}
	}
	if n := strings.Count(month, `class="ag-sem"`); n != 6 {
		t.Errorf("%d numéros dans le mois", n)
	}
	// Sunday first: the row from Sunday 1 November is still week 45.
	p.FirstDay = time.Sunday
	_ = account.WriteCalendarPrefs(t.Context(), p)
	if _, month = get(t, h, "/ng/agenda?vue=mois&d=2026-11-04", nil); !strings.Contains(month, `data-date="2026-11-01"><span class="ag-sem" title="Semaine 45">`) {
		t.Error("semaine commençant le dimanche")
	}
	// « Réunion de rentrée » declined: shown, then hidden.
	if err := account.RespondInvitation(t.Context(), "8", "", "DECLINE", mail.InviteReply{}); err != nil {
		t.Fatal(err)
	}
	if _, week := get(t, h, "/ng/agenda?vue=semaine&d=2026-11-04", nil); !strings.Contains(week, "Réunion de rentrée") {
		t.Error("refusé, il doit rester visible par défaut")
	}
	p.ShowDeclined = false
	_ = account.WriteCalendarPrefs(t.Context(), p)
	if _, week := get(t, h, "/ng/agenda?vue=semaine&d=2026-11-04", nil); strings.Contains(week, "Réunion de rentrée") {
		t.Error("refusé, il reste malgré la préférence")
	}
}

// At the time it starts: the reminder comes then, not before, and not never.
func TestReminderAtStartOnScreen(t *testing.T) {
	account, h, clock := tasksAtTime(t, nil)
	start := time.Date(2026, 11, 4, 12, 30, 0, 0, time.UTC)
	if err := account.CreateEvent(t.Context(), mail.Event{Title: "Visio au début", CalendarID: mail.PrimaryCalendar, Start: start, End: start.Add(time.Hour), Reminder: mail.ReminderAtStart}); err != nil {
		t.Fatal(err)
	}
	*clock = start.Add(-time.Minute)
	if _, body := get(t, h, "/ng/rappels", nil); strings.Contains(body, "Visio au début") {
		t.Error("dû avant le début")
	}
	*clock = start
	if _, body := get(t, h, "/ng/rappels", nil); !strings.Contains(body, "Visio au début") {
		t.Error("pas dû au début")
	}
}
