// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// hourRow is a grid's row, from its hour to its end.
func hourRow(page, hour string) string {
	_, row, _ := strings.Cut(page, `<th class="imp-heure" scope="row">`+hour+`</th>`)
	row, _, _ = strings.Cut(row, "</tr>")
	return row
}

// The work week prints as Classic's dialog takes it: the week, worked days only, its hours the
// working hours of the day; each event in the row of its start, with its hours.
func TestPrintWorkWeek(t *testing.T) {
	_, h := serverAccount(t)
	_, screen := get(t, h, "/ng/agenda?vue=travail&d=2026-11-04", nil)
	if !strings.Contains(screen, `href="/ng/agenda/imprimer?vue=travail&amp;d=2026-11-04" target="_blank"`) {
		t.Error("pas de bouton Imprimer dans la barre")
	}
	res, page := get(t, h, "/ng/agenda/imprimer?vue=travail&d=2026-11-04", nil)
	if res.StatusCode != 200 || !strings.Contains(page, "<h1>2 – 6 novembre 2026</h1>") {
		t.Fatalf("%d %.600s", res.StatusCode, page)
	}
	for _, want := range []string{`<option value="semaine" selected>`, `name="travail" value="1" checked`, `name="du" value="2026-11-02"`, `name="au" value="2026-11-08"`,
		`name="de" value="08:00"`, `name="a" value="17:00"`, `<th scope="col">Lun. 2</th>`, `<th scope="col">Ven. 6</th>`, `name="agenda" value="10" checked`} {
		if !strings.Contains(page, want) {
			t.Errorf("manque %s", want)
		}
	}
	if strings.Contains(page, "Sam. 7") || strings.Contains(page, "Dim. 8") || strings.Contains(page, "<h2>") {
		t.Error("le week-end ou un titre de page en trop")
	}
	if row := hourRow(page, "09:00"); !strings.Contains(row, `<span class="imp-quand">09:00–10:00</span> <strong>Point d’équipe</strong><span class="imp-lieu"> · Salle Monet</span><span class="imp-agenda-nom"> · Agenda</span>`) {
		t.Errorf("09:00 : %s", row)
	}
	if row := hourRow(page, "14:00"); !strings.Contains(row, "Revue du contrat") || !strings.Contains(row, `14:30–16:00</span> <strong>Formation sécurité`) {
		t.Errorf("14:00 : %s", row)
	}
	if row := hourRow(page, "Journée"); !strings.Contains(row, "Déplacement à Lyon") || !strings.Contains(row, "Jour férié") || strings.Contains(row, "imp-quand") {
		t.Errorf("journée : %s", row)
	}
	if n := strings.Count(page, `<th class="imp-heure" scope="row">`); n != 10 { // Journée, then 08:00 to 16:00
		t.Errorf("%d lignes", n)
	}
	if strings.Contains(page, "<script>") || strings.Contains(page, ` style="`) {
		t.Error("ni script ni style en ligne : la CSP les refuse")
	}
}

// The hours asked bound the grid: what starts before goes in the first row, what starts after in
// the last. One calendar printed: the events do not name it.
func TestPrintHoursAndCalendars(t *testing.T) {
	_, h := serverAccount(t)
	_, page := get(t, h, "/ng/agenda/imprimer?choix=1&vue=semaine&du=2026-11-02&au=2026-11-02&de=10:00&a=12:00&agenda=10", nil)
	if n := strings.Count(page, `<th class="imp-heure" scope="row">`); n != 3 { // Journée, 10:00, 11:00
		t.Errorf("%d lignes", n)
	}
	if row := hourRow(page, "10:00"); !strings.Contains(row, "Point d’équipe") || !strings.Contains(row, "Réunion de rentrée") {
		t.Errorf("première ligne : %s", row)
	}
	if row := hourRow(page, "11:00"); !strings.Contains(row, "Revue du contrat") || !strings.Contains(row, "Dentiste") {
		t.Errorf("dernière ligne : %s", row)
	}
	if strings.Contains(page, "Formation sécurité") || strings.Contains(page, "Déplacement à Lyon") || strings.Contains(page, "imp-agenda-nom") {
		t.Error("l'agenda Équipe n'est pas demandé, et un seul agenda ne se nomme pas")
	}
	if !strings.Contains(page, `name="agenda" value="258">`) || !strings.Contains(page, `name="agenda" value="10" checked`) {
		t.Error("les agendas cochés se perdent")
	}
	// Hours given backwards are put back in order; a day off has the usual 08:00–18:00.
	_, page = get(t, h, "/ng/agenda/imprimer?vue=jour&d=2026-11-08&de=12:00&a=10:00", nil)
	if !strings.Contains(page, `name="de" value="10:00"`) || !strings.Contains(page, `name="a" value="12:00"`) {
		t.Error("heures à l'envers")
	}
	if _, page = get(t, h, "/ng/agenda/imprimer?vue=jour&d=2026-11-08", nil); !strings.Contains(page, `name="de" value="08:00"`) || !strings.Contains(page, `name="a" value="18:00"`) {
		t.Error("heures d'un jour chômé")
	}
}

// The month: whole months, every event of a day, worked days only if asked; the small calendar.
func TestPrintMonth(t *testing.T) {
	account, h := serverAccount(t)
	for _, title := range []string{"Un", "Deux", "Trois", "Quatre"} {
		start := time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)
		if err := account.CreateEvent(t.Context(), mail.Event{CalendarID: "10", Title: title, Start: start, End: start.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	_, page := get(t, h, "/ng/agenda/imprimer?vue=mois&d=2026-11-04&mini=1", nil)
	for _, want := range []string{"<h1>Novembre 2026</h1>", `name="du" value="2026-11-01"`, `name="au" value="2026-11-30"`, "<th scope=\"col\">Samedi</th>",
		`<caption>Novembre 2026</caption>`, `<td class="imp-hors"><span class="imp-num">26</span></td>`} {
		if !strings.Contains(page, want) {
			t.Errorf("manque %s", want)
		}
	}
	_, day, _ := strings.Cut(page, `<span class="imp-num">18</span>`)
	day, _, _ = strings.Cut(day, "</td>")
	if strings.Count(day, `class="imp-ev`) != 4 {
		t.Errorf("le 18 : %s", day)
	}
	if _, page = get(t, h, "/ng/agenda/imprimer?vue=mois&d=2026-11-04&travail=1", nil); strings.Contains(page, "Samedi") || strings.Contains(page, "Dimanche") || strings.Contains(page, "imp-mini") {
		t.Error("jours travaillés seulement, sans petit calendrier")
	}
	// Two months: two sheets.
	_, page = get(t, h, "/ng/agenda/imprimer?vue=mois&du=2026-11-20&au=2026-12-03", nil)
	if !strings.Contains(page, "<h2>Novembre 2026</h2>") || !strings.Contains(page, `<section class="imp-page imp-saut">`+"\n  "+`<div class="imp-page-tete"><h2>Décembre 2026</h2>`) {
		t.Errorf("deux mois : %.400s", page[strings.Index(page, "<h1>"):])
	}
}

// A day per page, a week per page; the list; a period beyond a year; dates given backwards.
func TestPrintPagesAndList(t *testing.T) {
	account, h := serverAccount(t)
	_, page := get(t, h, "/ng/agenda/imprimer?vue=jour&du=2026-11-02&au=2026-11-04&parjour=1", nil)
	if strings.Count(page, `<section class="imp-page imp-saut">`) != 2 || strings.Count(page, `<section class="imp-page">`) != 1 || !strings.Contains(page, "<h2>Mercredi 4 novembre 2026</h2>") {
		t.Errorf("un jour par page : %d sauts", strings.Count(page, "imp-saut"))
	}
	if _, page = get(t, h, "/ng/agenda/imprimer?vue=jour&du=2026-11-02&au=2026-11-04", nil); strings.Contains(page, "imp-saut\"") {
		t.Error("sans « un jour par page », pas de saut")
	}
	_, page = get(t, h, "/ng/agenda/imprimer?vue=semaine&du=2026-11-02&au=2026-11-10&parsemaine=1", nil)
	if strings.Count(page, `<section class="imp-page imp-saut">`) != 1 || !strings.Contains(page, `name="au" value="2026-11-15"`) {
		t.Error("une semaine par page, semaines entières")
	}
	if _, page = get(t, h, "/ng/agenda/imprimer?vue=semaine&du=2026-11-02&au=2026-11-03&parjour=1", nil); strings.Count(page, "<h2>") != 7 {
		t.Errorf("une semaine, un jour par page : %d", strings.Count(page, "<h2>"))
	}
	_, page = get(t, h, "/ng/agenda/imprimer?vue=liste&d=2026-11-02", nil)
	if !strings.Contains(page, `<div class="imp-jour"><h3>Lundi 2 novembre 2026</h3>`) || strings.Contains(page, "<h3>Samedi 7 novembre 2026</h3>") || strings.Contains(page, "imp-grille") {
		t.Errorf("liste : %.300s", page)
	}
	if _, page = get(t, h, "/ng/agenda/imprimer?vue=liste&du=2026-01-01&au=2028-01-01", nil); !strings.Contains(page, "La période est ramenée à un an, jusqu’au 02/01/2027.") || !strings.Contains(page, `name="au" value="2027-01-02"`) {
		t.Error("période trop longue")
	}
	if _, page = get(t, h, "/ng/agenda/imprimer?vue=liste&du=2026-11-08&au=2026-11-02", nil); !strings.Contains(page, `name="du" value="2026-11-02"`) || !strings.Contains(page, `name="au" value="2026-11-08"`) {
		t.Error("dates à l'envers")
	}
	if _, page = get(t, h, "/ng/agenda/imprimer?vue=liste&du=2027-03-06&au=2027-03-07", nil); !strings.Contains(page, "Aucun événement sur cette période.") {
		t.Error("période vide")
	}
	// What the account hides on screen, the paper hides too.
	_ = account.RespondInvitation(t.Context(), "8", "", "DECLINE", mail.InviteReply{})
	p := mail.DefaultCalendarPrefs()
	p.ShowDeclined = false
	_ = account.WriteCalendarPrefs(t.Context(), p)
	if _, page = get(t, h, "/ng/agenda/imprimer?vue=semaine&d=2026-11-04", nil); strings.Contains(page, "Réunion de rentrée") {
		t.Error("une invitation refusée cachée à l'écran s'imprime")
	}
}

// The edges: an unknown view, equal hours, a day without whole-day events, a night across
// midnight, an untitled event, days off in the day view.
func TestPrintEdges(t *testing.T) {
	account, h := serverAccount(t)
	if _, page := get(t, h, "/ng/agenda/imprimer?vue=autre&d=2026-11-04", nil); !strings.Contains(page, `<option value="semaine" selected>`) {
		t.Error("vue inconnue")
	}
	if _, page := get(t, h, "/ng/agenda/imprimer?vue=jour&d=2026-11-02&de=10:00&a=10:00", nil); !strings.Contains(page, `name="a" value="11:00"`) || strings.Contains(page, ">Journée<") {
		t.Error("heures égales, ou une ligne Journée vide")
	}
	night := time.Date(2026, 11, 19, 22, 0, 0, 0, time.UTC)
	if err := account.CreateEvent(t.Context(), mail.Event{CalendarID: "10", Start: night, End: night.Add(3 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	_, page := get(t, h, "/ng/agenda/imprimer?vue=liste&du=2026-11-19&au=2026-11-20", nil)
	if !strings.Contains(page, `22:00–24:00</span> <strong>(sans titre)</strong>`) || !strings.Contains(page, `00:00–01:00</span> <strong>(sans titre)</strong>`) {
		t.Errorf("nuit : %.1500s", page[strings.Index(page, "<h1>"):])
	}
	_, page = get(t, h, "/ng/agenda/imprimer?vue=jour&du=2026-11-06&au=2026-11-08&travail=1", nil)
	if !strings.Contains(page, "<h1>Vendredi 6 novembre 2026</h1>") || strings.Contains(page, "Sam. 7") || strings.Contains(page, "Dim. 8") || strings.Contains(page, "<h2>") {
		t.Errorf("jours chômés en vue jour : %.300s", page[strings.Index(page, "<h1>"):])
	}
	_, page = get(t, h, "/ng/agenda/imprimer?vue=mois&du=2026-11-20&au=2026-12-03", nil)
	if !strings.Contains(page, "<h1>Novembre 2026 – Décembre 2026</h1>") || !strings.Contains(page, `name="du" value="2026-11-01"`) || !strings.Contains(page, `name="au" value="2026-12-31"`) ||
		strings.Count(page, `imp-saut"`) != 1 {
		t.Error("deux mois : titre, mois entiers, un seul saut")
	}
	// A period that starts on a day off is titled from the first worked one.
	if _, page = get(t, h, "/ng/agenda/imprimer?vue=jour&du=2026-11-07&au=2026-11-09&travail=1", nil); !strings.Contains(page, "<h1>Lundi 9 novembre 2026</h1>") {
		t.Errorf("début un jour chômé : %.200s", page[strings.Index(page, "<h1>"):])
	}
	// The month of worked days has no weekend cell; the list, no weekend day.
	saturday := time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)
	_ = account.CreateEvent(t.Context(), mail.Event{CalendarID: "10", Title: "Marché", Start: saturday, End: saturday.Add(time.Hour)})
	if _, page = get(t, h, "/ng/agenda/imprimer?vue=mois&d=2026-11-04&travail=1", nil); strings.Contains(page, `<span class="imp-num">7</span>`) || strings.Contains(page, "Marché") {
		t.Error("une case de week-end dans le mois des jours travaillés")
	}
	if _, page = get(t, h, "/ng/agenda/imprimer?vue=liste&du=2026-11-02&au=2026-11-08&travail=1", nil); strings.Contains(page, "Samedi 7") || !strings.Contains(page, "Vendredi 6") {
		t.Error("un jour de week-end dans la liste des jours travaillés")
	}
	// Timed, but a day or more: with the whole day's events, without hours.
	long := time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC)
	_ = account.CreateEvent(t.Context(), mail.Event{CalendarID: "10", Title: "Séminaire", Start: long, End: long.Add(26 * time.Hour)})
	if _, page = get(t, h, "/ng/agenda/imprimer?vue=semaine&d=2026-11-24", nil); !strings.Contains(hourRow(page, "Journée"), "<p class=\"imp-ev\"><strong>Séminaire</strong>") {
		t.Errorf("séminaire : %s", hourRow(page, "Journée"))
	}
}
