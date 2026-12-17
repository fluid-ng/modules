// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Réglages › Contacts: Classic's « Ajouter les nouveaux contacts », off by default, read from the
// server each time, and written.
func TestContactSettings(t *testing.T) {
	account, h := serverAccount(t)
	_, body := get(t, h, "/ng/reglages/contacts", nil)
	for _, want := range []string{`<form class="carte" id="carnet-reglages" method="post" action="/ng/reglages/contacts">`,
		`<input type="checkbox" name="ajout" value="1"> Ajouter les nouveaux contacts dans « Contacts émis »`} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	if c, a := strings.Index(body, `/ng/reglages/contacts"`), strings.Index(body, `/ng/reglages/agenda"`); c < 0 || a < 0 || c > a {
		t.Error("Contacts avant Agenda, comme Classic")
	}
	res, _ := sendForm(t, h, "/ng/reglages/contacts", url.Values{"ajout": {"1"}})
	if res.StatusCode != http.StatusSeeOther || !strings.HasSuffix(res.Header.Get("Location"), "/reglages/contacts?ok=contacts") {
		t.Fatalf("%d %v", res.StatusCode, res.Header)
	}
	if p, _ := account.ContactPrefs(t.Context()); !p.AutoAdd {
		t.Error("écrit chez le serveur")
	}
	if _, body = get(t, h, "/ng/reglages/contacts?ok=contacts", nil); !strings.Contains(body, `name="ajout" value="1" checked`) || !strings.Contains(body, "Contacts enregistrés.") {
		t.Errorf("%.300s", body)
	}
	// Changed elsewhere (Classic), the page reads it again.
	if err := account.WriteContactPrefs(t.Context(), mail.ContactPrefs{}); err != nil {
		t.Fatal(err)
	}
	if _, body = get(t, h, "/ng/reglages/contacts", nil); strings.Contains(body, `name="ajout" value="1" checked`) {
		t.Error("relu à chaque fois")
	}
	if res, _ = sendForm(t, h, "/ng/reglages/contacts", url.Values{"ajout": {"1"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.StatusCode)
	}
	if res, _ = sendForm(t, h, "/ng/reglages/contacts", url.Values{}); res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.StatusCode)
	}
	if p, _ := account.ContactPrefs(t.Context()); p.AutoAdd {
		t.Error("décochée, la préférence tombe")
	}
}

// Classic's « Saisie automatique »: the directory, then the shared address books, each offered only
// when the class of service gives it, read from the server each time; the server completes by them.
func TestContactCompletionSettings(t *testing.T) {
	account, h := serverAccount(t)
	_, body := get(t, h, "/ng/reglages/contacts", nil)
	add, legend := strings.Index(body, `name="ajout"`), strings.Index(body, `<legend>Saisie automatique</legend>`)
	gal := strings.Index(body, `<label class="case"><input type="checkbox" name="annuaire" value="1" checked> Inclure des adresses de l’annuaire</label>`)
	shared := strings.Index(body, `<label class="case"><input type="checkbox" name="partages" value="1"> Inclure l’adresse des contacts partagés</label>`)
	if add < 0 || legend < add || gal < legend || shared < gal || !strings.Contains(body, `<fieldset class="carnet-saisie">`) {
		t.Fatalf("ordre de Classic, l'annuaire coché comme le serveur par défaut : %d %d %d %d", add, legend, gal, shared)
	}
	suggests := func(q, email string) bool {
		_, b := get(t, h, "/ng/suggestions?q="+q, nil)
		return strings.Contains(b, email)
	}
	if !suggests("accueil", "accueil@exemple.fr") {
		t.Error("l'annuaire complète")
	}
	if res, _ := settingsPost(t, h, "contacts", url.Values{"partages": {"1"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.StatusCode)
	}
	if p, _ := account.ContactPrefs(t.Context()); p.AutoAdd || p.Gal || !p.Shared {
		t.Errorf("écrit chez le serveur : %+v", p)
	}
	if suggests("accueil", "accueil@exemple.fr") || !suggests("claire", "claire.martin@exemple.fr") {
		t.Error("sans l'annuaire, le carnet seul")
	}
	if _, body = get(t, h, "/ng/reglages/contacts", nil); !strings.Contains(body, `name="annuaire" value="1">`) || !strings.Contains(body, `name="partages" value="1" checked>`) {
		t.Error("relu")
	}
	// Not offered: not shown, and what the server holds stays.
	if res, _ := settingsPost(t, h, "contacts", url.Values{"annuaire": {"1"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.StatusCode)
	}
	account.OfferCompletion(false, true)
	if _, body = get(t, h, "/ng/reglages/contacts", nil); strings.Contains(body, `name="annuaire"`) || !strings.Contains(body, `name="partages"`) {
		t.Error("annuaire non offert : montré")
	}
	if suggests("accueil", "accueil@exemple.fr") {
		t.Error("annuaire non offert : le serveur ne le complète pas")
	}
	if res, _ := settingsPost(t, h, "contacts", url.Values{"ajout": {"1"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.StatusCode)
	}
	if p, _ := account.ContactPrefs(t.Context()); !p.AutoAdd || !p.Gal || p.Shared {
		t.Errorf("annuaire non offert : %+v", p)
	}
	account.OfferCompletion(true, false)
	if _, body = get(t, h, "/ng/reglages/contacts", nil); !strings.Contains(body, `name="annuaire" value="1" checked>`) || strings.Contains(body, `name="partages"`) {
		t.Error("partage non offert : montré")
	}
	if res, _ := settingsPost(t, h, "contacts", url.Values{"partages": {"1"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.StatusCode)
	}
	if p, _ := account.ContactPrefs(t.Context()); p.AutoAdd || p.Gal || p.Shared {
		t.Errorf("partage non offert : %+v", p)
	}
	account.OfferCompletion(false, false)
	if _, body = get(t, h, "/ng/reglages/contacts", nil); strings.Contains(body, "Saisie automatique") || !strings.Contains(body, `name="ajout"`) {
		t.Error("rien d'offert : pas de saisie automatique, l'ajout reste")
	}
	// Unreadable: nothing written.
	account.OfferCompletion(true, true)
	if res, _ := settingsPost(t, serverWith(t, unreadableContacts{account}), "contacts", url.Values{"ajout": {"1"}, "annuaire": {"1"}}); res.StatusCode == http.StatusSeeOther {
		t.Error("illisible : écriture acceptée")
	}
	if p, _ := account.ContactPrefs(t.Context()); p.AutoAdd || p.Gal {
		t.Errorf("illisible : %+v", p)
	}
}

// unreadableContacts cannot read the address book's preferences.
type unreadableContacts struct{ *demo.Store }

func (unreadableContacts) ContactPrefs(context.Context) (mail.ContactPrefs, error) {
	return mail.ContactPrefs{}, errors.New("GetInfo")
}
