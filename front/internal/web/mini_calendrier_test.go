// SPDX-License-Identifier: AGPL-3.0-or-later
package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The small calendar is a choice of the account, off by default, in Réglages › Agenda: written to the
// account, the session's copy dropped. On, Courrier's column has its place, loaded apart; the other
// modules do not.
func TestMiniCalendarSetting(t *testing.T) {
	account, h := serverAccount(t)
	_, page := get(t, h, "/ng/reglages/agenda", nil)
	if !strings.Contains(page, `id="mini-calendrier"`) || !strings.Contains(page, `<input type="checkbox" name="mini" value="1"> Afficher un mini-calendrier`) {
		t.Fatalf("carte : %.400s", page[max(0, strings.Index(page, "mini-calendrier")-100):])
	}
	if _, mail := get(t, h, "/ng/d/2", nil); strings.Contains(mail, `hx-get="/ng/mini"`) {
		t.Error("affiché sans avoir été choisi")
	}
	write := func(form url.Values) *http.Response {
		form.Set("csrf", tokenTest)
		res, _ := submit(t, h, http.MethodPost, "/ng/reglages/mini-calendrier", map[string]string{cookieCSRF: tokenTest, cookieFront: "1--e--0"}, form, nil)
		return res
	}
	res := write(url.Values{"mini": {"1"}})
	dropped := false
	for _, c := range res.Cookies() {
		dropped = dropped || (c.Name == cookieFront && c.MaxAge < 0)
	}
	if p, _ := account.FrontPrefs(t.Context()); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/agenda?ok=mini-calendrier" || !p.MiniCalendar || !dropped {
		t.Fatalf("enregistré : %d %s %+v, copie retirée %v", res.StatusCode, res.Header.Get("Location"), p, dropped)
	}
	if _, page = get(t, h, "/ng/reglages/agenda?ok=mini-calendrier", nil); !strings.Contains(page, `name="mini" value="1" checked`) || !strings.Contains(page, "Mini-calendrier enregistré.") {
		t.Error("carte cochée")
	}
	if _, mail := get(t, h, "/ng/d/2", nil); !strings.Contains(mail, `<div class="mini mini-courrier" hx-get="/ng/mini" hx-trigger="load" hx-swap="outerHTML"></div>`) {
		t.Error("courrier sans sa place")
	}
	for _, other := range []string{"/ng/contacts/c/7", "/ng/fichiers/d/16", "/ng/taches/l/15"} {
		if _, body := get(t, h, other, nil); strings.Contains(body, `hx-get="/ng/mini"`) {
			t.Errorf("%s : le mini-calendrier est au courrier", other)
		}
	}
	// Read from the account, the session keeps a copy that says it.
	res, _ = get(t, h, "/ng/d/2", nil)
	kept := ""
	for _, c := range res.Cookies() {
		if c.Name == cookieFront {
			kept = c.Value
		}
	}
	if kept != "1--e--1--1-" {
		t.Errorf("copie gardée : %q", kept)
	}
	// The session's copy says it too.
	if _, mail := get(t, h, "/ng/d/2", map[string]string{"Cookie": cookieFront + "=1--e--1--"}); !strings.Contains(mail, `hx-get="/ng/mini"`) {
		t.Error("copie de la session")
	}
	if write(url.Values{}); func() bool { p, _ := account.FrontPrefs(t.Context()); return p.MiniCalendar }() {
		t.Error("décoché, il reste")
	}
}

// A month: its days, the agenda's address of each, the months around, those of the displayed
// calendars that have an event in bold; a calendar not displayed counts for nothing.
func TestMiniCalendarMonth(t *testing.T) {
	account, h := serverAccount(t)
	res, body := get(t, h, "/ng/mini?mois=2026-11", nil)
	for _, want := range []string{`aria-label="Mini-calendrier : Novembre 2026"`, `hx-get="/ng/mini?mois=2026-10"`, `hx-get="/ng/mini?mois=2026-12"`,
		`<a class="mini-jour occupe" href="/ng/agenda?d=2026-11-04" data-jour="2026-11-04"`, `<a class="mini-jour" href="/ng/agenda?d=2026-11-07" data-jour="2026-11-07"`,
		`<a class="mini-jour hors" href="/ng/agenda?d=2026-10-26" data-jour="2026-10-26"`, `data-tache="/ng/taches/l/15/nouvelle"`, "Déposez un mail sur un jour"} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	if res.Header.Get("Cache-Control") != "private, no-store" || strings.Contains(body, "mini-sem") {
		t.Errorf("en-têtes ou semaines : %v", res.Header)
	}
	// February 2027 starts on a Monday and fills four weeks: no fifth.
	if _, body = get(t, h, "/ng/mini?mois=2027-02", nil); strings.Count(body, `<div class="mini-grille">`) != 4 || strings.Contains(body, `data-jour="2027-03-01"`) ||
		!strings.Contains(body, `data-jour="2027-02-28"`) {
		t.Errorf("février 2027 : %d semaines", strings.Count(body, `<div class="mini-grille">`))
	}
	if res, body = get(t, h, "/ng/mini?mois=n%27importe", nil); res.StatusCode != http.StatusOK || !strings.Contains(body, `class="mini mini-courrier`) {
		t.Errorf("mois illisible : %d", res.StatusCode)
	}
	prefs, _ := account.CalendarPrefs(t.Context())
	prefs.WeekNumbers = true
	if err := account.WriteCalendarPrefs(t.Context(), prefs); err != nil {
		t.Fatal(err)
	}
	if _, body = get(t, h, "/ng/mini?mois=2026-11", nil); !strings.Contains(body, `class="mini mini-courrier semaines"`) || !strings.Contains(body, `title="Semaine 45">45<`) {
		t.Error("numéros des semaines")
	}
	calendars, _ := account.Calendars(t.Context())
	for _, c := range calendars {
		if err := account.TickCalendar(t.Context(), c.ID, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, body = get(t, h, "/ng/mini?mois=2026-11", nil); strings.Contains(body, "occupe") {
		t.Error("un agenda non affiché compte")
	}
}

// A mail dropped with Shift: the new task, filled from it, is due that day.
func TestTaskDueFromSmallCalendar(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/taches/l/"+mail.TaskList+"/nouvelle?fil=2&conv=3&echeance=2026-11-20", nil)
	if !strings.Contains(body, `name="echeance" type="date" value="2026-11-20"`) || !strings.Contains(body, "Formation") {
		t.Errorf("échéance : %.300s", body[max(0, strings.Index(body, "t-echeance")-50):])
	}
	if _, body = get(t, h, "/ng/taches/l/"+mail.TaskList+"/nouvelle?fil=2&conv=3&echeance=20-11-2026", nil); !strings.Contains(body, `name="echeance" type="date" value=""`) {
		t.Error("une échéance illisible n'en est pas une")
	}
}
