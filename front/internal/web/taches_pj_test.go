// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// taskDemo finds a task of the account's list by its title.
func taskDemo(t *testing.T, s *demo.Store, title string) mail.Task {
	t.Helper()
	l, err := s.ListTasks(t.Context(), mail.TaskList, mail.TasksAll)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range l {
		if x.Title == title {
			return x
		}
	}
	t.Fatalf("tâche %q absente", title)
	return mail.Task{}
}

// formTaskFiles is a task's form that says it chose its files.
func formTaskFiles(title string) url.Values {
	return url.Values{"titre": {title}, "statut": {"NEED"}, "priorite": {"5"}, "liste": {"15"}, "pj-choix": {"1"}}
}

// A task's files, as in Classic: uploaded in its form, listed and opened from its record, kept when
// it is checked in the list, kept or dropped when it is edited.
func TestTaskFiles(t *testing.T) {
	account, h := serverAccount(t)
	htmx := map[string]string{"HX-Request": "true", "HX-Target": "lecture"}
	_, body := get(t, h, "/ng/taches/l/15/nouvelle", htmx)
	for _, x := range []string{`<input type="hidden" name="pj-choix" value="1">`, `id="t-fichiers"`, `data-joindre="t-pjs"`, `<ul class="ev-pjs" id="t-pjs"`} {
		if !strings.Contains(body, x) {
			t.Errorf("le formulaire n'offre pas de joindre : %q absent", x)
		}
	}
	form := formTaskFiles("Préparer le comité")
	form.Add("pj", uploadFile(t, h, "ordre du jour.txt", "1. Budget")+"|ordre du jour.txt")
	if res, _ := sendScript(t, h, "/ng/taches/l/15", "/ng/taches/l/15", form); res.StatusCode != http.StatusOK {
		t.Fatalf("création : %d", res.StatusCode)
	}
	x := taskDemo(t, account, "Préparer le comité")
	if len(x.Attachments) != 1 || x.Attachments[0].Name != "ordre du jour.txt" || x.Attachments[0].Part != "2" {
		t.Fatalf("pièces : %+v", x.Attachments)
	}
	base := "/ng/taches/l/15/t/" + url.PathEscape(x.ID)
	_, card := get(t, h, base, htmx)
	if !strings.Contains(card, `href="`+base+`/pj/2"`) || !strings.Contains(card, "ordre du jour.txt</a>") {
		t.Errorf("fiche :\n%s", card)
	}
	res, body := get(t, h, base+"/pj/2", nil)
	if res.StatusCode != http.StatusOK || body != "1. Budget" || res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("ouverture : %d %q %v", res.StatusCode, body, res.Header)
	}
	if res, _ = get(t, h, base+"/pj/9", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("pièce inconnue : %d", res.StatusCode)
	}
	if res, _ = get(t, h, "/ng/taches/l/15/t/inconnue/pj/2", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("tâche inconnue : %d", res.StatusCode)
	}
	if _, body = get(t, h, base+"/modifier", htmx); !strings.Contains(body, `name="garder" value="2|ordre du jour.txt" checked`) || strings.Contains(body+card, "ZgotmplZ") {
		t.Error("la modification ne liste pas la pièce")
	}

	// Checked in the list, then reopened, it keeps it.
	for _, done := range []string{"1", "0"} {
		if res, _ = sendScript(t, h, base+"/action", "/ng/taches/l/15", url.Values{"op": {"terminer"}, "fait": {done}}); res.StatusCode != http.StatusOK {
			t.Fatalf("terminer %s : %d", done, res.StatusCode)
		}
	}
	if x = taskDemo(t, account, "Préparer le comité"); len(x.Attachments) != 1 {
		t.Errorf("cochée, elle perd sa pièce : %+v", x.Attachments)
	}

	// Edited with a second file, the first kept; then without ticking it, it goes; then none.
	edit := formTaskFiles("Préparer le comité")
	edit.Set("garder", "2|ordre du jour.txt")
	edit.Add("pj", uploadFile(t, h, "annexe.txt", "Annexe")+"|annexe.txt")
	if res, _ = sendScript(t, h, base, base, edit); res.StatusCode != http.StatusOK {
		t.Fatalf("modification : %d", res.StatusCode)
	}
	if x = taskDemo(t, account, "Préparer le comité"); len(x.Attachments) != 2 || x.Attachments[1].Name != "annexe.txt" {
		t.Errorf("deux pièces : %+v", x.Attachments)
	}
	if _, body = get(t, h, base+"/pj/2", nil); body != "1. Budget" {
		t.Errorf("la pièce gardée perd son contenu : %q", body)
	}
	drop := formTaskFiles("Préparer le comité")
	drop.Set("garder", "3|annexe.txt")
	if res, _ = sendScript(t, h, base, base, drop); res.StatusCode != http.StatusOK {
		t.Fatalf("retrait : %d", res.StatusCode)
	}
	if x = taskDemo(t, account, "Préparer le comité"); len(x.Attachments) != 1 || x.Attachments[0].Name != "annexe.txt" {
		t.Errorf("une pièce retirée : %+v", x.Attachments)
	}
	if _, body = get(t, h, base+"/pj/2", nil); body != "Annexe" {
		t.Errorf("la pièce restante : %q", body)
	}
	if res, _ = sendScript(t, h, base, base, formTaskFiles("Préparer le comité")); res.StatusCode != http.StatusOK {
		t.Fatalf("tout retirer : %d", res.StatusCode)
	}
	if x = taskDemo(t, account, "Préparer le comité"); len(x.Attachments) != 0 {
		t.Errorf("rien de coché : %+v", x.Attachments)
	}
	if _, card = get(t, h, base, htmx); strings.Contains(card, `aria-label="Pièces jointes"`) {
		t.Error("une fiche sans pièce les liste")
	}
}

// Made from a mail, the task carries its files, as in Classic, those left ticked.
func TestTaskFilesFromMail(t *testing.T) {
	account, h := serverAccount(t)
	_, body := get(t, h, "/ng/taches/l/15/nouvelle?fil=2&conv=2", map[string]string{"HX-Request": "true", "HX-Target": "lecture"})
	var ticked []string
	for _, part := range strings.Split(body, `name="pj-mail" value="`)[1:] {
		v, rest, _ := strings.Cut(part, `"`)
		if !strings.HasPrefix(rest, " checked") {
			t.Errorf("pièce du mail non cochée : %s", v)
		}
		ticked = append(ticked, v)
	}
	if len(ticked) != 3 || !strings.Contains(body, "facture-2026-1031.pdf") {
		t.Fatalf("pièces du mail : %v", ticked)
	}
	form := formTaskFiles("Valider la facture")
	form["pj-mail"] = ticked[:2]
	form.Add("garder", "2|ignorée") // a new task has no file of its own
	if res, _ := sendScript(t, h, "/ng/taches/l/15", "/ng/taches/l/15", form); res.StatusCode != http.StatusOK {
		t.Fatalf("création : %d", res.StatusCode)
	}
	x := taskDemo(t, account, "Valider la facture")
	if len(x.Attachments) != 2 || x.Attachments[0].Name != "facture-2026-1031.pdf" {
		t.Fatalf("pièces : %+v", x.Attachments)
	}
	res, body := get(t, h, "/ng/taches/l/15/t/"+url.PathEscape(x.ID)+"/pj/2", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "facture-2026-1031.pdf") {
		t.Errorf("pièce du mail : %d %q", res.StatusCode, body)
	}
}

// A form refused keeps the files it had, ticked: an upload is not lost for a missing title.
func TestTaskFilesRefusedForm(t *testing.T) {
	account, h := serverAccount(t)
	aid := uploadFile(t, h, "devis.txt", "Devis")
	form := formTaskFiles(" ")
	form.Add("pj", aid+"|devis.txt")
	form.Add("pj-mail", "2|3|facture.pdf")
	_, body := sendScript(t, h, "/ng/taches/l/15", "/ng/taches/l/15", form)
	for _, x := range []string{"Donnez un titre", `name="pj" value="` + aid + `|devis.txt" checked`, `name="pj-mail" value="2|3|facture.pdf" checked`} {
		if !strings.Contains(body, x) {
			t.Errorf("%q absent :\n%s", x, body)
		}
	}
	form.Set("titre", "Signer le devis")
	form.Del("pj-mail")
	if res, _ := sendScript(t, h, "/ng/taches/l/15", "/ng/taches/l/15", form); res.StatusCode != http.StatusOK {
		t.Fatalf("création : %d", res.StatusCode)
	}
	if x := taskDemo(t, account, "Signer le devis"); len(x.Attachments) != 1 || x.Attachments[0].Name != "devis.txt" {
		t.Errorf("pièces : %+v", x.Attachments)
	}
}

// Added from the list, a task has no form, and no file.
func TestTaskQuickWithoutFiles(t *testing.T) {
	account, h := serverAccount(t)
	if res, _ := sendScript(t, h, "/ng/taches/l/15", "/ng/taches/l/15", url.Values{"titre": {"Appeler la banque"}, "rapide": {"1"}}); res.StatusCode != http.StatusOK {
		t.Fatalf("ajout : %d", res.StatusCode)
	}
	if x := taskDemo(t, account, "Appeler la banque"); len(x.Attachments) != 0 || x.ReuseSet {
		t.Errorf("%+v", x)
	}
}
