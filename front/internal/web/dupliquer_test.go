// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"strings"
	"testing"
)

// Classic's « Dupliquer »: a new event, in a form filled from the event; nothing is written before
// it is sent, and the original stays as it was. From an invitation, the organizer takes the
// account's place among the participants.
func TestDuplicateEvent(t *testing.T) {
	account, h := serverAccount(t)
	htmx := map[string]string{"HX-Request": "true"}
	form := formEventSoon("Point hebdo")
	form.Set("lieu", "Bureau 2")
	form.Set("participants", "anne@exemple.fr")
	form.Set("facultatifs", "bob@exemple.fr")
	form.Set("frequence", "WEE")
	form.Set("description", "Ordre du jour")
	if res, body := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", form); res.StatusCode != http.StatusNoContent {
		t.Fatalf("création : %d %.400s", res.StatusCode, body)
	}
	e := eventDemo(t, account, "Point hebdo")
	_, card := get(t, h, "/ng/agenda/e/"+e.ID, htmx)
	if !strings.Contains(card, `/ng/agenda/e/`+e.ID+`/dupliquer?`) {
		t.Fatal("la fiche n'offre pas de dupliquer")
	}
	_, copy := get(t, h, "/ng/agenda/e/"+e.ID+"/dupliquer", htmx)
	for _, want := range []string{`action="/ng/agenda/evenements"`, `value="Point hebdo"`, `value="Bureau 2"`, `<option value="WEE" selected>`, "Ordre du jour",
		`data-participants>anne@exemple.fr</textarea>`, `placeholder="Une adresse par ligne">bob@exemple.fr</textarea>`, `name="agendaorigine" value=""`} {
		if !strings.Contains(copy, want) {
			t.Errorf("copie : %q absent", want)
		}
	}
	if strings.Contains(copy, `/ng/agenda/e/`+e.ID+`"`) {
		t.Error("la copie récrirait l'original")
	}
	// Its dates are the original's: sent unchanged, it makes a second event; the first does not move.
	for _, want := range []string{`name="datedebut" type="date" value="` + form.Get("datedebut") + `"`, `value="` + form.Get("heuredebut") + `"`} {
		if !strings.Contains(copy, want) {
			t.Errorf("copie : %q absent", want)
		}
	}
	if res, body := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", form); res.StatusCode != http.StatusNoContent {
		t.Fatalf("copie enregistrée : %d %.400s", res.StatusCode, body)
	}
	calendars, _ := account.Calendars(t.Context())
	all, _ := account.Events(t.Context(), calendars, e.Start.AddDate(0, 0, -1), e.Start.AddDate(0, 0, 1))
	n := 0
	for _, x := range all {
		if x.Title == "Point hebdo" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d « Point hebdo » le jour même, 2 attendus", n)
	}

	// From an invitation: Claire Martin, who organizes it, becomes a participant; the account is not.
	_, invited := get(t, h, "/ng/agenda/e/8/dupliquer", htmx)
	if !strings.Contains(invited, "Claire Martin &lt;claire.martin@exemple.fr&gt;") || strings.Contains(invited, "camille.bernard@exemple.fr") {
		t.Errorf("copie d'une invitation :\n%.2500s", invited)
	}
	if _, err := account.Event(t.Context(), "8", ""); err != nil {
		t.Fatal(err)
	}
}

// Its files go along, as Classic sends them: parts of the event's invitation.
func TestDuplicateEventFiles(t *testing.T) {
	account, h := serverAccount(t)
	htmx := map[string]string{"HX-Request": "true"}
	aid := uploadFile(t, h, "ordre du jour.txt", "1. Budget")
	form := formEventSoon("Comité copié")
	form.Set("pj-choix", "1")
	form.Add("pj", aid+"|ordre du jour.txt")
	if res, _ := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", form); res.StatusCode != http.StatusNoContent {
		t.Fatalf("création : %d", res.StatusCode)
	}
	e := eventDemo(t, account, "Comité copié")
	_, copy := get(t, h, "/ng/agenda/e/"+e.ID+"/dupliquer", htmx)
	if !strings.Contains(copy, `name="pj-mail" value="`+e.ID+`|2|ordre du jour.txt"`) || strings.Contains(copy, `name="garder"`) {
		t.Errorf("pièces de la copie :\n%.3000s", copy)
	}
}
