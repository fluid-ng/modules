// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Printing a record or an address book, as Classic's /h/printcontacts: every field of each, its
// photo, the members of a group; the page prints itself.
func TestPrintContacts(t *testing.T) {
	_, h := serverAccount(t)
	if _, body := get(t, h, "/ng/contacts/c/7/f/c1", nil); !strings.Contains(body, `href="/ng/contacts/c/7/f/c1/imprimer" target="_blank" rel="noopener" aria-label="Imprimer la fiche (⌘ P)"`) {
		t.Error("la fiche offre son impression")
	}
	if _, body := get(t, h, "/ng/contacts/c/7", nil); !strings.Contains(body, `href="/ng/contacts/c/7/imprimer" target="_blank"`) {
		t.Error("le carnet offre son impression")
	}
	res, body := get(t, h, "/ng/contacts/c/7/f/c1/imprimer", nil)
	for _, want := range []string{`data-auto="1"`, "<h1>Claire Martin</h1>", `<img class="imp-photo" src="/ng/contacts/c/7/f/c1/photo" alt="">`,
		"Coordinatrice", "claire.martin@exemple.fr", "06 12 34 56 78", "12 rue des Lilas\n75011 Paris\nFrance", `/static/imprimer.js`} {
		if !strings.Contains(body, want) {
			t.Errorf("fiche : manque %q", want)
		}
	}
	if res.StatusCode != http.StatusOK || strings.Count(body, `class="imp-fiche"`) != 1 {
		t.Errorf("une fiche : %d", res.StatusCode)
	}
	if _, body = get(t, h, "/ng/contacts/c/7/f/c1/imprimer?auto=0", nil); strings.Contains(body, "data-auto") {
		t.Error("auto=0 : pas d'impression d'office")
	}
	_, body = get(t, h, "/ng/contacts/c/7/imprimer", nil)
	for _, want := range []string{"<h1>Contacts</h1>", "Claire Martin", "Julien Roux", "Équipe planning", "Groupe de 3 membre(s)", "externe@exemple.fr"} {
		if !strings.Contains(body, want) {
			t.Errorf("carnet : manque %q", want)
		}
	}
	if n := strings.Count(body, `class="imp-fiche"`); n != 7 || strings.Contains(body, "imp-note") {
		t.Errorf("carnet : %d fiches", n)
	}
	for _, book := range []string{"gal", "3", "999"} {
		if res, _ := get(t, h, "/ng/contacts/c/"+book+"/imprimer", nil); res.StatusCode != http.StatusNotFound {
			t.Errorf("carnet %s : %d", book, res.StatusCode)
		}
	}
	if res, body := get(t, h, "/ng/contacts/c/gal/f/accueil@exemple.fr/imprimer", nil); res.StatusCode != http.StatusOK || !strings.Contains(body, "<h1>Accueil</h1>") {
		t.Errorf("fiche de l'annuaire : %d", res.StatusCode)
	}
}

// manyRecords holds more records than a page prints, and many tasks.
type manyRecords struct {
	*demo.Store
	read *int
}

func (manyRecords) ListContacts(_ context.Context, _, _ string, offset, limit int) ([]mail.Contact, error) {
	var out []mail.Contact
	for i := offset; i < min(offset+limit, maxPrintContacts+100); i++ {
		out = append(out, mail.Contact{ID: fmt.Sprint("n", i), AddressBookID: "7", NameFull: fmt.Sprint("Fiche ", i)})
	}
	return out, nil
}

func (manyRecords) ListTasks(context.Context, string, mail.FilterTasks) ([]mail.Task, error) {
	var out []mail.Task
	for i := range maxPrintTasks + 50 {
		out = append(out, mail.Task{ID: fmt.Sprint("n", i), ListID: mail.TaskList})
	}
	return out, nil
}

func (m manyRecords) Task(_ context.Context, id string) (*mail.Task, error) {
	*m.read++
	return &mail.Task{ID: id, ListID: mail.TaskList, Title: "Tâche " + id}, nil
}

func TestPrintBounds(t *testing.T) {
	read := 0
	h := serverWith(t, manyRecords{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), &read})
	_, body := get(t, h, "/ng/contacts/c/7/imprimer", nil)
	if n := strings.Count(body, `class="imp-fiche"`); n != maxPrintContacts || !strings.Contains(body, "Les 1000 premiers contacts du carnet.") {
		t.Errorf("carnet borné : %d fiches", n)
	}
	_, body = get(t, h, "/ng/taches/l/"+mail.TaskList+"/imprimer", nil)
	// The list gives summaries: each task printed is read whole.
	if n := strings.Count(body, `class="imp-msg imp-tache"`); n != maxPrintTasks || read != maxPrintTasks || !strings.Contains(body, "Les 200 premières tâches de la liste.") ||
		!strings.Contains(body, "<h2>Tâche n0</h2>") {
		t.Errorf("liste bornée : %d tâches, %d lues", n, read)
	}
}

// Printing a task or a list, as Classic's /h/printtasks: its list and progress, its fields with
// their dates in full, then its notes.
func TestPrintTasks(t *testing.T) {
	_, h := serverAccount(t)
	base := "/ng/taches/l/" + mail.TaskList
	if _, body := get(t, h, base+"/t/t1", nil); !strings.Contains(body, `href="`+base+`/t/t1/imprimer" target="_blank" rel="noopener" aria-label="Imprimer la tâche (⌘ P)"`) {
		t.Error("la tâche offre son impression")
	}
	if _, body := get(t, h, base+"?f=toutes", nil); !strings.Contains(body, `href="`+base+`/imprimer?f=toutes" target="_blank"`) {
		t.Error("la liste offre son impression, avec son filtre")
	}
	res, body := get(t, h, base+"/t/t1/imprimer", nil)
	for _, want := range []string{`data-auto="1"`, "<h1>Envoyer le bilan du trimestre</h1>", "Tâches · 60 %", "<th scope=\"row\">Priorité</th><td>Haute</td>",
		"Échéance</th><td>Lundi 2 novembre 2026</td>", "Reprendre les chiffres de la comptabilité."} {
		if !strings.Contains(body, want) {
			t.Errorf("tâche : manque %q", want)
		}
	}
	if res.StatusCode != http.StatusOK {
		t.Errorf("tâche : %d", res.StatusCode)
	}
	_, body = get(t, h, base+"/imprimer", nil)
	if strings.Contains(body, "Commander les badges") || !strings.Contains(body, "Trier les archives du service") || strings.Contains(body, "dentiste") {
		t.Error("à faire : ce que la liste montre")
	}
	if _, body = get(t, h, base+"/imprimer?f=toutes", nil); !strings.Contains(body, "Commander les badges") || !strings.Contains(body, "Terminée</th>") {
		t.Error("toutes : les terminées aussi")
	}
	if res, _ := get(t, h, "/ng/taches/l/999/imprimer", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("liste inconnue : %d", res.StatusCode)
	}
}
