// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

var dayHeads = regexp.MustCompile(`<a class="ag-tete[^"]*" href="[^"]*"><span>([^<]+)</span><strong>(\d+)</strong>`)

// heads gives the grid's columns: « Lun. 2 Mar. 3 ».
func heads(body string) string {
	var out []string
	for _, m := range dayHeads.FindAllStringSubmatch(body, -1) {
		out = append(out, m[1]+" "+m[2])
	}
	return strings.Join(out, " ")
}

func calendarForm(view, first string, days map[int][2]string) url.Values {
	f := url.Values{"vue": {view}, "premier": {first}}
	for d := range 7 {
		f.Set("debut-"+string(rune('0'+d)), "08:00")
		f.Set("fin-"+string(rune('0'+d)), "17:00")
	}
	for d, h := range days {
		n := string(rune('0' + d))
		f.Set("travail-"+n, "on")
		f.Set("debut-"+n, h[0])
		f.Set("fin-"+n, h[1])
	}
	return f
}

// Without a view in the address, the agenda opens on the account's; the work week shows the worked
// days only, the week starts on the chosen day everywhere, and the hours worked reach the grid.
func TestWorkWeek(t *testing.T) {
	account, h := serverAccount(t)
	if _, body := get(t, h, "/ng/agenda?d=2026-11-04", nil); !strings.Contains(body, `data-vue="semaine"`) || heads(body) != "Lun. 2 Mar. 3 Mer. 4 Jeu. 5 Ven. 6 Sam. 7 Dim. 8" {
		t.Errorf("par défaut : %s", heads(body))
	}
	_, body := get(t, h, "/ng/reglages/agenda", nil)
	for _, want := range []string{`<option value="travail">Semaine de travail</option>`, `<option value="semaine" selected>Semaine</option>`,
		`<option value="1" selected>Lundi</option>`, `name="travail-1" checked`, `name="debut-1" value="08:00"`, `name="fin-5" value="17:00"`} {
		if !strings.Contains(body, want) {
			t.Errorf("carte : manque %s", want)
		}
	}
	if strings.Contains(body, `name="travail-0" checked`) || strings.Index(body, `name="travail-1"`) > strings.Index(body, `name="travail-0"`) {
		t.Error("carte : le dimanche ne travaille pas et vient en dernier")
	}

	// Sunday first; Monday to Thursday from 9:00, Saturday morning, Friday off.
	form := calendarForm("travail", "0", map[int][2]string{1: {"09:00", "18:00"}, 2: {"09:00", "18:00"}, 3: {"09:00", "18:00"}, 4: {"09:00", "18:00"}, 6: {"10:00", "12:30"}})
	if res, _ := sendForm(t, h, "/ng/reglages/agenda", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("enregistrement : %d", res.StatusCode)
	}
	p, _ := account.CalendarPrefs(t.Context())
	if mail.WorkingHoursValue(p.Work) != "1:N:0800:1700,2:Y:0900:1800,3:Y:0900:1800,4:Y:0900:1800,5:Y:0900:1800,6:N:0800:1700,7:Y:1000:1230" ||
		p.FirstDay != time.Sunday || p.InitialView != mail.ViewWorkWeek {
		t.Errorf("préférences : %+v", p)
	}
	_, body = get(t, h, "/ng/agenda?d=2026-11-04", nil)
	if !strings.Contains(body, `data-vue="travail"`) || heads(body) != "Lun. 2 Mar. 3 Mer. 4 Jeu. 5 Sam. 7" || !strings.Contains(body, "ag-n5") ||
		!strings.Contains(body, "2 – 7 novembre 2026") || !strings.Contains(body, `data-debut="540"`) ||
		!strings.Contains(body, `data-date="2026-11-07" data-minuit="`) || !strings.Contains(body, `data-travail="600-750"`) {
		t.Errorf("semaine de travail : %s", heads(body))
	}
	_, body = get(t, h, "/ng/agenda?vue=semaine&d=2026-11-04", nil)
	if heads(body) != "Dim. 1 Lun. 2 Mar. 3 Mer. 4 Jeu. 5 Ven. 6 Sam. 7" || !strings.Contains(body, "1er – 7 novembre 2026") ||
		strings.Count(body, `data-travail="0-0"`) != 2 || !strings.Contains(body, `<span>D</span><span>L</span>`) {
		t.Errorf("semaine : %s", heads(body))
	}
	// The small calendar starts on Sunday the 1st too: no day of October before it.
	if strings.Contains(body, "d=2026-10-26") || strings.Contains(body, "d=2026-10-31") {
		t.Error("mini-calendrier : il part encore d'un lundi")
	}
	// November 2026 from Sunday the 1st to Saturday, December 5th: its last week, Monday the 30th, is in.
	if _, body = get(t, h, "/ng/agenda?vue=mois&d=2026-11-04", nil); !strings.Contains(body, `<span>Dim.</span><span>Lun.</span>`) ||
		!strings.Contains(body, `data-date="2026-11-01"`) || strings.Contains(body, `data-date="2026-10-31"`) ||
		!strings.Contains(body, `data-date="2026-12-05"`) || strings.Contains(body, `data-date="2026-12-06"`) {
		t.Error("mois : du dimanche 1er au samedi 5 décembre")
	}

	// No day worked: the work week shows the seven, as in Classic.
	if res, _ := sendForm(t, h, "/ng/reglages/agenda", calendarForm("travail", "1", nil)); res.StatusCode != http.StatusSeeOther {
		t.Fatal("aucun jour travaillé")
	}
	if _, body = get(t, h, "/ng/agenda?d=2026-11-04", nil); heads(body) != "Lun. 2 Mar. 3 Mer. 4 Jeu. 5 Ven. 6 Sam. 7 Dim. 8" || !strings.Contains(body, `data-debut="480"`) {
		t.Errorf("aucun jour travaillé : %s", heads(body))
	}
}

// What the card refuses, and says; a day off keeps Classic's hours when its own do not read.
func TestCalendarSettingsRefusals(t *testing.T) {
	account, h := serverAccount(t)
	for want, form := range map[string]url.Values{
		"Choisissez la vue":                       calendarForm("nimporte", "1", nil),
		"premier jour de la semaine":              calendarForm("jour", "7", nil),
		"Le mercredi, la journée de travail doit": calendarForm("jour", "1", map[int][2]string{3: {"18:00", "09:00"}}),
		"Donnez les heures de travail du jeudi.":  calendarForm("jour", "1", map[int][2]string{4: {"", "17:00"}}),
	} {
		res, body := sendForm(t, h, "/ng/reglages/agenda", form)
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, want) {
			t.Errorf("%s : %d", want, res.StatusCode)
		}
	}
	if p, _ := account.CalendarPrefs(t.Context()); p != mail.DefaultCalendarPrefs() {
		t.Errorf("refusé, rien d'écrit : %+v", p)
	}
	// Kept on a refusal: what was chosen.
	_, body := sendForm(t, h, "/ng/reglages/agenda", calendarForm("mois", "6", map[int][2]string{3: {"18:00", "09:00"}}))
	if !strings.Contains(body, `<option value="mois" selected>`) || !strings.Contains(body, `<option value="6" selected>Samedi</option>`) {
		t.Error("refus : le choix est perdu")
	}
	form := calendarForm("jour", "1", map[int][2]string{1: {"08:00", "17:00"}})
	form.Set("debut-2", "n'importe")
	if res, _ := sendForm(t, h, "/ng/reglages/agenda", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("jour chômé illisible : %d", res.StatusCode)
	}
	if p, _ := account.CalendarPrefs(t.Context()); p.Work[time.Tuesday] != (mail.WorkDay{Start: 480, End: 1020}) || p.InitialView != mail.ViewDay {
		t.Errorf("jour chômé : %+v", p)
	}
}
