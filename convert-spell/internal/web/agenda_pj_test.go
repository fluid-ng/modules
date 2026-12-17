// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// uploadFile sends a file as the form's script does, and gives its upload id.
func uploadFile(t *testing.T, h http.Handler, name, content string) string {
	t.Helper()
	res, body := uploadTest(t, h, "/ng/redaction/joindre", content, headerFileName, url.PathEscape(name))
	var rep struct{ AID string }
	if err := json.Unmarshal([]byte(body), &rep); err != nil || rep.AID == "" {
		t.Fatalf("dépôt : %d %s", res.StatusCode, body)
	}
	return rep.AID
}

// formEventSoon is formEvent in three days, where eventDemo looks.
func formEventSoon(title string) url.Values {
	f := formEvent(title)
	day := time.Now().AddDate(0, 0, 3).Format(time.DateOnly)
	f.Set("datedebut", day)
	f.Set("datefin", day)
	return f
}

// An event's files: uploaded in its form, listed and opened from its record, kept or dropped when
// it is edited, kept when it is dragged.
func TestEventFiles(t *testing.T) {
	account, h := serverAccount(t)
	htmx := map[string]string{"HX-Request": "true"}
	if _, body := get(t, h, "/ng/agenda/nouveau", htmx); !strings.Contains(body, `<input type="hidden" name="pj-choix" value="1">`) || !strings.Contains(body, `id="e-fichiers"`) ||
		!strings.Contains(body, `data-joindre="e-pjs"`) || !strings.Contains(body, `<ul class="ev-pjs" id="e-pjs"`) {
		t.Fatal("le formulaire n'offre pas de joindre")
	}
	aid := uploadFile(t, h, "ordre du jour.txt", "1. Budget")
	form := formEventSoon("Comité des fichiers")
	form.Set("pj-choix", "1")
	form.Add("pj", aid+"|ordre du jour.txt")
	if res, _ := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", form); res.StatusCode != http.StatusNoContent {
		t.Fatalf("création : %d", res.StatusCode)
	}
	e := eventDemo(t, account, "Comité des fichiers")
	if len(e.Attachments) != 1 || e.Attachments[0].Name != "ordre du jour.txt" || e.Attachments[0].Part != "2" {
		t.Fatalf("pièces : %+v", e.Attachments)
	}
	_, card := get(t, h, "/ng/agenda/e/"+e.ID, htmx)
	link := `href="/ng/agenda/e/` + e.ID + `/pj/2"`
	if !strings.Contains(card, link) || !strings.Contains(card, "ordre du jour.txt</a>") {
		t.Errorf("fiche :\n%s", card)
	}
	res, body := get(t, h, "/ng/agenda/e/"+e.ID+"/pj/2", nil)
	if res.StatusCode != http.StatusOK || body != "1. Budget" || res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("ouverture : %d %q %v", res.StatusCode, body, res.Header)
	}
	if res, _ = get(t, h, "/ng/agenda/e/"+e.ID+"/pj/9", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("pièce inconnue : %d", res.StatusCode)
	}
	if _, body = get(t, h, "/ng/agenda/e/"+e.ID+"/modifier", htmx); !strings.Contains(body, `name="garder" value="2|ordre du jour.txt" checked`) {
		t.Error("la modification ne liste pas la pièce")
	}

	// Dragged in the grid, it keeps it.
	start := e.Start.Add(time.Hour)
	if res, _ = sendScript(t, h, "/ng/agenda/e/"+e.ID+"/horaire", "/ng/agenda", url.Values{"debut": {strconv.FormatInt(start.UnixMilli(), 10)},
		"fin": {strconv.FormatInt(start.Add(time.Hour).UnixMilli(), 10)}}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("déplacement : %d", res.StatusCode)
	}
	if e = eventDemo(t, account, "Comité des fichiers"); len(e.Attachments) != 1 {
		t.Errorf("déplacé, il perd sa pièce : %+v", e.Attachments)
	}

	// Edited with a second file, the first kept; then without ticking it, it goes.
	edit := formEventSoon("Comité des fichiers")
	edit.Set("pj-choix", "1")
	edit.Set("garder", "2|ordre du jour.txt")
	edit.Add("pj", uploadFile(t, h, "annexe.txt", "Annexe")+"|annexe.txt")
	if res, _ = sendScript(t, h, "/ng/agenda/e/"+e.ID, "/ng/agenda", edit); res.StatusCode != http.StatusNoContent {
		t.Fatalf("modification : %d", res.StatusCode)
	}
	if e = eventDemo(t, account, "Comité des fichiers"); len(e.Attachments) != 2 || e.Attachments[1].Name != "annexe.txt" {
		t.Errorf("deux pièces : %+v", e.Attachments)
	}
	if _, body = get(t, h, "/ng/agenda/e/"+e.ID+"/pj/2", nil); body != "1. Budget" {
		t.Errorf("la pièce gardée perd son contenu : %q", body)
	}
	drop := formEventSoon("Comité des fichiers")
	drop.Set("pj-choix", "1")
	drop.Set("garder", "3|annexe.txt")
	if res, _ = sendScript(t, h, "/ng/agenda/e/"+e.ID, "/ng/agenda", drop); res.StatusCode != http.StatusNoContent {
		t.Fatalf("retrait : %d", res.StatusCode)
	}
	if e = eventDemo(t, account, "Comité des fichiers"); len(e.Attachments) != 1 || e.Attachments[0].Name != "annexe.txt" {
		t.Errorf("une pièce retirée : %+v", e.Attachments)
	}
}

// Made from a mail, the event carries its files, as in Classic, those left ticked.
func TestEventFilesFromMail(t *testing.T) {
	account, h := serverAccount(t)
	_, body := get(t, h, "/ng/agenda/nouveau?fil=2&conv=2", map[string]string{"HX-Request": "true"})
	var ticked []string
	for _, part := range strings.Split(body, `name="pj-mail" value="`)[1:] {
		ticked = append(ticked, part[:strings.IndexByte(part, '"')])
	}
	if len(ticked) != 3 || !strings.Contains(body, "facture-2026-1031.pdf") {
		t.Fatalf("pièces du mail : %v", ticked)
	}
	form := formEventSoon("Valider la facture")
	form.Set("pj-choix", "1")
	form["pj-mail"] = ticked[:2]
	form.Add("garder", "2|ignorée") // a new event has no file of its own
	if res, _ := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", form); res.StatusCode != http.StatusNoContent {
		t.Fatalf("création : %d", res.StatusCode)
	}
	e := eventDemo(t, account, "Valider la facture")
	if len(e.Attachments) != 2 || e.Attachments[0].Name != "facture-2026-1031.pdf" {
		t.Errorf("pièces : %+v", e.Attachments)
	}
}

// A date of a series, modified with a file, has it to itself: the series has none.
func TestOccurrenceFiles(t *testing.T) {
	_, h := serverAccount(t)
	form := formEvent("Point d’équipe")
	form.Set("datedebut", "2026-11-09")
	form.Set("datefin", "2026-11-09")
	form.Set("heuredebut", "09:00")
	form.Set("heurefin", "09:30")
	form.Set("occurrence", "20261109T080000Z")
	form.Set("pj-choix", "1")
	form.Add("pj", uploadFile(t, h, "compte-rendu.txt", "Décisions")+"|compte-rendu.txt")
	if res, body := sendScript(t, h, "/ng/agenda/e/ev1", "/ng/agenda", form); res.StatusCode != http.StatusNoContent {
		t.Fatalf("date modifiée : %d %s", res.StatusCode, body)
	}
	_, card := get(t, h, "/ng/agenda/e/ev1?a=10&o=20261109T080000Z", map[string]string{"HX-Request": "true"})
	_, link, ok := strings.Cut(card, `href="/ng/agenda/e/ev1/pj/2`)
	if !ok {
		t.Fatalf("fiche de la date :\n%s", card)
	}
	link = "/ng/agenda/e/ev1/pj/2" + html.UnescapeString(link[:strings.IndexByte(link, '"')])
	if res, body := get(t, h, link, nil); res.StatusCode != http.StatusOK || body != "Décisions" {
		t.Errorf("%s : %d %q", link, res.StatusCode, body)
	}
	if res, _ := get(t, h, "/ng/agenda/e/ev1/pj/2", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("la série a la pièce de la date : %d", res.StatusCode)
	}
	// An upload goes with one write: sent again, it is no longer there.
	again := formEventSoon("Autre")
	again.Set("pj-choix", "1")
	again.Set("pj", form.Get("pj"))
	if res, _ := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", again); res.StatusCode == http.StatusNoContent {
		t.Error("un dépôt sert deux fois")
	}
}

// Without the form's word (pj-choix), what it lists is not a choice: the record keeps its files.
// The reading is the same for an event's form and a task's.
func TestEventFilesWithoutChoice(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(url.Values{"garder": {"2|a.txt"}, "pj-mail": {"9|2|b.pdf"}, "pj": {"x|c.txt", "|vide"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	_ = r.ParseForm()
	var e mail.Event
	var f EventFormView
	e.Files, e.Reuse, e.ReuseSet, f.Files = filesOfForm(r)
	if e.ReuseSet || len(e.Reuse) != 0 || len(e.Files) != 1 || e.Files[0] != "x" || len(f.Files) != 1 {
		t.Errorf("%+v %+v", e, f.Files)
	}
	// With it, a mail's part names its mail: without one, it would pass for the record's own.
	r.PostForm.Set("pj-choix", "1")
	r.PostForm["pj-mail"] = []string{"|3|sans.pdf", "9|2|b.pdf", "9|incomplet"}
	e, f = mail.Event{}, EventFormView{}
	e.Files, e.Reuse, e.ReuseSet, f.Files = filesOfForm(r)
	if want := []mail.Reuse{{Part: "2"}, {Msg: "9", Part: "2"}}; !e.ReuseSet || !slices.Equal(e.Reuse, want) {
		t.Errorf("%+v", e.Reuse)
	}
	var shown []string
	for _, x := range f.Files {
		shown = append(shown, x.Field+" "+x.Name)
	}
	if want := []string{"garder a.txt", "pj-mail b.pdf", "pj c.txt"}; !slices.Equal(shown, want) {
		t.Errorf("montrées de nouveau : %q", shown)
	}
	// A task's form gives the same.
	task, _ := taskOfForm(r, time.UTC)
	if !task.ReuseSet || !slices.Equal(task.Reuse, e.Reuse) || !slices.Equal(task.Files, e.Files) {
		t.Errorf("tâche : %+v", task)
	}
}
