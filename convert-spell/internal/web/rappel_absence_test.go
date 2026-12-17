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

// At login, a reply in progress the account wants recalled marks the banner for once: « rappel »,
// or « arret » when the class of service no longer offers it, recalled then whatever the account
// wants; nothing due, the mark is erased.
func TestAbsenceReminderAtLogin(t *testing.T) {
	h, st := serverSession(t)
	login := func() *http.Cookie {
		t.Helper()
		form := url.Values{"csrf": {tokenCSRFTest}, "compte": {"camille.bernard@exemple.fr"}, "motdepasse": {"bon mot de passe"}}
		res, _ := submit(t, h, http.MethodPost, "/ng/connexion", map[string]string{cookieCSRF: tokenCSRFTest}, form, nil)
		if res.StatusCode != http.StatusSeeOther {
			t.Fatalf("connexion : %d", res.StatusCode)
		}
		return cookie(res, cookieAbsence)
	}
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	if err := st.WriteAbsence(t.Context(), mail.Absence{Active: true, Message: "Absent", From: now.Add(-time.Hour), To: now.AddDate(0, 0, 2)}); err != nil {
		t.Fatal(err)
	}
	if c := login(); c == nil || c.Value != "rappel" || c.MaxAge != 0 || !c.HttpOnly {
		t.Errorf("en cours : %+v", c)
	}
	if err := st.WriteAbsenceReminder(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if c := login(); c == nil || c.MaxAge >= 0 {
		t.Errorf("sans rappel : %+v", c)
	}
	st.OfferAbsence(false)
	if c := login(); c == nil || c.Value != "arret" {
		t.Errorf("plus offerte : %+v", c)
	}
	if err := st.StopAbsence(t.Context()); err != nil {
		t.Fatal(err)
	}
	if c := login(); c == nil || c.MaxAge >= 0 {
		t.Errorf("arrêtée : %+v", c)
	}
}

// The first page of the mail shows the banner once, and erases the mark; « arret » offers only
// the stop; an unknown mark shows nothing.
func TestAbsenceReminderBanner(t *testing.T) {
	_, h := serverAccount(t)
	for mark, want := range map[string]struct{ in, out []string }{
		"rappel": {in: []string{"Votre réponse automatique est en cours.", `value="couper"`, `value="plus"`, `value="fermer"`}},
		"arret":  {in: []string{"Cette réponse automatique part encore : arrêtez-la ici.", `value="couper"`}, out: []string{`value="plus"`}},
		"autre":  {out: []string{"bandeau-absence"}},
	} {
		res, body := submit(t, h, http.MethodGet, "/ng/d/2", map[string]string{cookieAbsence: mark}, nil, nil)
		for _, s := range want.in {
			if !strings.Contains(body, s) {
				t.Errorf("%s : absent %q", mark, s)
			}
		}
		for _, s := range want.out {
			if strings.Contains(body, s) {
				t.Errorf("%s : de trop %q", mark, s)
			}
		}
		if c := cookie(res, cookieAbsence); c == nil || c.MaxAge >= 0 {
			t.Errorf("%s : la marque reste", mark)
		}
	}
	if _, body := get(t, h, "/ng/d/2", nil); strings.Contains(body, "bandeau-absence") {
		t.Error("bandeau sans marque")
	}
}

// The banner's choices: the reply stopped, inside and outside; the reminder off; closed, nothing.
func TestAbsenceReminderChoices(t *testing.T) {
	account, h := serverAccount(t)
	set := mail.Absence{Active: true, Message: "Absent", Outside: mail.OutsideAll, OutsideMessage: "Away"}
	if err := account.WriteAbsence(t.Context(), set); err != nil {
		t.Fatal(err)
	}
	htmx := map[string]string{"HX-Request": "true", "X-CSRF-Token": tokenTest}
	csrf := map[string]string{cookieCSRF: tokenTest}
	post := func(op string, headers map[string]string) (*http.Response, string) {
		return submit(t, h, http.MethodPost, "/ng/absence/rappel", csrf, url.Values{"op": {op}, "csrf": {tokenTest}}, headers)
	}
	if res, body := post("fermer", htmx); res.StatusCode != http.StatusOK || body != "" {
		t.Errorf("fermer : %d %q", res.StatusCode, body)
	}
	if res, _ := post("brûler", htmx); res.StatusCode != http.StatusBadRequest {
		t.Errorf("choix inconnu : %d", res.StatusCode)
	}
	if res, _ := submit(t, h, http.MethodPost, "/ng/absence/rappel", nil, url.Values{"op": {"couper"}}, nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("sans CSRF : %d", res.StatusCode)
	}
	if a, _ := account.Absence(t.Context()); !a.Set() || !a.Remind {
		t.Fatalf("rien ne devait changer : %+v", a)
	}
	if res, body := post("plus", htmx); res.StatusCode != http.StatusOK || !strings.Contains(body, "Ce rappel ne viendra plus.") {
		t.Errorf("plus : %d %q", res.StatusCode, body)
	}
	if a, _ := account.Absence(t.Context()); a.Remind || !a.Active {
		t.Errorf("plus : %+v", a)
	}
	if res, _ := post("couper", nil); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/d/2" {
		t.Errorf("sans htmx : %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if a, _ := account.Absence(t.Context()); a.Set() {
		t.Errorf("couper : %+v", a)
	}
	if err := account.WriteAbsence(t.Context(), set); err != nil {
		t.Fatal(err)
	}
	if res, body := post("couper", htmx); res.StatusCode != http.StatusOK || !strings.Contains(body, "Réponse automatique désactivée.") {
		t.Errorf("couper : %d %q", res.StatusCode, body)
	}
}

// The card's box: on by default, written with the card when it carries it; a form without it
// leaves the reminder as it is.
func TestAbsenceReminderSetting(t *testing.T) {
	account, h := serverAccount(t)
	if _, page := get(t, h, "/ng/reglages/absence", nil); !strings.Contains(page, `name="rappel" value="1" checked`) || !strings.Contains(page, `name="rappel-offert" value="1"`) {
		t.Fatal("case absente, ou décochée par défaut")
	}
	form := url.Values{"rappel-offert": {"1"}, "message": {"Absent"}}
	if res, _ := sendForm(t, h, "/ng/reglages/absence", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("décochée : %d", res.StatusCode)
	}
	if a, _ := account.Absence(t.Context()); a.Remind {
		t.Error("décochée, non écrite")
	}
	if _, page := get(t, h, "/ng/reglages/absence", nil); !strings.Contains(page, `name="rappel" value="1">`) {
		t.Error("relue cochée")
	}
	if res, _ := sendForm(t, h, "/ng/reglages/absence", url.Values{"message": {"Absent"}, "rappel": {"1"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("sans le champ : %d", res.StatusCode)
	}
	if a, _ := account.Absence(t.Context()); a.Remind {
		t.Error("un formulaire sans le champ a écrit")
	}
	form.Set("rappel", "1")
	if res, _ := sendForm(t, h, "/ng/reglages/absence", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("cochée : %d", res.StatusCode)
	}
	if a, _ := account.Absence(t.Context()); !a.Remind {
		t.Error("cochée, non écrite")
	}
}
