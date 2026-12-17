// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// absenceEvents gives the appointments « Absent du bureau » of the demo calendar.
func absenceEvents(t *testing.T, account *demo.Store) []mail.Event {
	t.Helper()
	cals, err := account.Calendars(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	events, err := account.Events(t.Context(), cals, time.Now().AddDate(-1, 0, 0), time.Now().AddDate(2, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	var out []mail.Event
	for _, e := range events {
		if e.Title == french.T(mail.AbsenceTitle) {
			out = append(out, e)
		}
	}
	return out
}

// The card offers Classic's four choices for the outside and the calendar; saved, they come back,
// and the calendar gets one appointment over the days, replaced at each save, gone when unticked.
func TestAbsenceOutsideAndCalendar(t *testing.T) {
	account, h := serverAccount(t)
	_, body := get(t, h, "/ng/reglages/absence", nil)
	for _, want := range []string{`name="exterieur" value="" checked`, `name="exterieur" value="inconnus"`, `name="exterieur" value="aucun"`,
		`name="message-exterieur"`, `name="agenda">`, `<option value="occupe">Occupé</option>`} {
		if !strings.Contains(body, want) {
			t.Errorf("carte : manque %s", want)
		}
	}
	from := time.Now().AddDate(0, 0, 5).Format("2006-01-02")
	to := time.Now().AddDate(0, 0, 9).Format("2006-01-02")
	form := url.Values{"active": {"on"}, "du": {from}, "au": {to}, "message": {"En congés"}, "exterieur": {"inconnus"},
		"message-exterieur": {"Je suis absent"}, "agenda": {"on"}, "statut": {"occupe"}}
	for range 2 {
		if res, _ := sendForm(t, h, "/ng/reglages/absence", form); res.StatusCode != http.StatusSeeOther {
			t.Fatalf("enregistrement : %d", res.StatusCode)
		}
	}
	a, _ := account.Absence(t.Context())
	if a.Outside != mail.OutsideUnknown || a.OutsideMessage != "Je suis absent" || !a.Calendar || !a.Busy {
		t.Errorf("absence : %+v", a)
	}
	events := absenceEvents(t, account)
	if len(events) != 1 || !events[0].WholeDay || events[0].Availability != "B" || events[0].Start.Format("2006-01-02") != from ||
		events[0].End.AddDate(0, 0, -1).Format("2006-01-02") != to {
		t.Fatalf("rendez-vous : %+v", events)
	}
	_, body = get(t, h, "/ng/reglages/absence", nil)
	for _, want := range []string{`name="exterieur" value="inconnus" checked`, ">Je suis absent</textarea>", `name="agenda" checked`, `value="occupe" selected`} {
		if !strings.Contains(body, want) {
			t.Errorf("relu : manque %s", want)
		}
	}
	form.Del("agenda")
	if res, _ := sendForm(t, h, "/ng/reglages/absence", form); res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.StatusCode)
	}
	if n := len(absenceEvents(t, account)); n != 0 {
		t.Errorf("décoché : %d rendez-vous", n)
	}
}

// What the card refuses: another message without its text, an unknown choice, the calendar
// without dates.
func TestAbsenceRefusals(t *testing.T) {
	_, h := serverAccount(t)
	for want, form := range map[string]url.Values{
		"Écrivez le message pour l’extérieur": {"active": {"on"}, "message": {"Absent"}, "exterieur": {"tous"}, "message-exterieur": {" "}},
		"Choisissez ce que reçoivent":         {"active": {"on"}, "message": {"Absent"}, "exterieur": {"personne"}},
		"donnez les deux dates":               {"active": {"on"}, "message": {"Absent"}, "agenda": {"on"}, "du": {"2026-12-22"}},
	} {
		res, body := sendForm(t, h, "/ng/reglages/absence", form)
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, want) {
			t.Errorf("%s : %d", want, res.StatusCode)
		}
	}
}

// Hours: without « Toute la journée », the reply starts and stops at the hours given, in the
// account's zone, and the appointment that blocks the calendar is timed; both dates and both
// hours are needed, the end after the start.
func TestAbsenceHoursForm(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Skip(err)
	}
	account := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, paris))
	h := serverWith(t, account)
	// Read in UTC, as from the server: shown in the account's zone.
	if err := account.WriteAbsence(t.Context(), mail.Absence{Message: "x", Hours: true, From: time.Date(2026, 12, 1, 7, 15, 0, 0, time.UTC),
		To: time.Date(2026, 12, 1, 16, 45, 0, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}
	if _, page := get(t, h, "/ng/reglages/absence", nil); !strings.Contains(page, `name="du-heure" value="08:15"`) || !strings.Contains(page, `name="au-heure" value="17:45"`) {
		t.Error("heures hors du fuseau du compte")
	}
	form := url.Values{"heures-offertes": {"1"}, "active": {"on"}, "message": {"En réunion"}, "agenda": {"on"},
		"du": {"2026-12-22"}, "du-heure": {"14:30"}, "au": {"2026-12-23"}, "au-heure": {"09:00"}}
	if res, _ := sendForm(t, h, "/ng/reglages/absence", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("enregistrement : %d", res.StatusCode)
	}
	loc := account.Timezone(t.Context())
	a, _ := account.Absence(t.Context())
	if !a.Hours || !a.From.Equal(time.Date(2026, 12, 22, 14, 30, 0, 0, loc)) || !a.To.Equal(time.Date(2026, 12, 23, 9, 0, 0, 0, loc)) {
		t.Fatalf("heures : %+v", a)
	}
	if ev := absenceEvents(t, account); len(ev) != 1 || ev[0].WholeDay || !ev[0].Start.Equal(a.From) || !ev[0].End.Equal(a.To) {
		t.Errorf("rendez-vous : %+v", ev)
	}
	_, page := get(t, h, "/ng/reglages/absence", nil)
	for _, want := range []string{`name="heures-offertes" value="1"`, `name="journee" value="1">`, `name="du-heure" value="14:30"`, `name="au-heure" value="09:00"`, `name="du" value="2026-12-22"`} {
		if !strings.Contains(page, want) {
			t.Errorf("relu : absent %q", want)
		}
	}
	both := "les deux dates et les deux heures"
	for name, c := range map[string]struct {
		change  url.Values
		pattern string
	}{
		"heure absente":   {url.Values{"au-heure": {""}}, both},
		"date absente":    {url.Values{"au": {""}}, both},
		"heure illisible": {url.Values{"du-heure": {"14h30"}}, both},
		"fin avant":       {url.Values{"au": {"2026-12-22"}, "au-heure": {"14:00"}}, `name="au-heure" value="14:00"`},
		"fin au début":    {url.Values{"au": {"2026-12-22"}, "au-heure": {"14:30"}}, "La fin doit venir après le début."},
	} {
		bad := url.Values{}
		for k, v := range form {
			bad[k] = v
		}
		for k, v := range c.change {
			bad[k] = v
		}
		if res, body := sendForm(t, h, "/ng/reglages/absence", bad); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, c.pattern) {
			t.Errorf("%s : %d", name, res.StatusCode)
		}
	}
	if after, _ := account.Absence(t.Context()); !after.From.Equal(a.From) || !after.To.Equal(a.To) {
		t.Error("un refus a écrit")
	}
	// « Toute la journée » checked: whole days, the hours left aside.
	form.Set("journee", "1")
	if res, _ := sendForm(t, h, "/ng/reglages/absence", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("journée : %d", res.StatusCode)
	}
	if a, _ = account.Absence(t.Context()); a.Hours || !a.From.Equal(time.Date(2026, 12, 22, 0, 0, 0, 0, loc)) {
		t.Errorf("journée : %+v", a)
	}
	if ev := absenceEvents(t, account); len(ev) != 1 || !ev[0].WholeDay {
		t.Errorf("rendez-vous de la journée : %+v", ev)
	}
}
