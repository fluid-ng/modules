// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func delegateForm(op, address, right string, confirmed bool) url.Values {
	f := url.Values{"op": {op}, "adresse": {address}}
	switch {
	case op == "retirer":
		f.Set("droit", right)
	case right == "en-nom" || right == "les-deux":
		f.Set("en-nom", "1")
	}
	if right == "de-part" || right == "les-deux" {
		f.Set("de-part", "1")
	}
	if confirmed {
		f.Set("confirme", "1")
	}
	return f
}

// sent says whether a message of this subject left; the demo searches by word.
func sent(t *testing.T, account mail.Store, word, subject string) bool {
	t.Helper()
	l, _ := account.Search(t.Context(), word, 20)
	return slices.ContainsFunc(l, func(c mail.Conversation) bool { return c.Subject == subject })
}

// Classic's Délégués: a right given waits for a confirmation that names it, then the delegate is
// told; a right taken back needs none, and is told too.
func TestDelegates(t *testing.T) {
	account, h := serverAccount(t)
	if _, body := get(t, h, "/ng/reglages/delegues", nil); !strings.Contains(body, "Personne pour l’instant.") || !strings.Contains(body, `name="en-nom" value="1">`) {
		t.Fatal("section")
	}
	res, body := sendForm(t, h, "/ng/reglages/delegues", delegateForm("ajouter", "Marc Lefèvre <marc.lefevre@exemple.fr>", "en-nom", false))
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "<strong>marc.lefevre@exemple.fr</strong> pourra envoyer des messages en votre nom.") ||
		!strings.Contains(body, "ses messages sembleront venir de vous") || strings.Contains(body, "suivi de « de la part de »") ||
		!strings.Contains(body, `<input type="hidden" name="en-nom" value="1">`) || strings.Contains(body, `<input type="hidden" name="de-part"`) {
		t.Fatalf("confirmation : %d\n%s", res.StatusCode, body)
	}
	if l, _ := account.Delegates(t.Context()); len(l) != 0 {
		t.Fatalf("donné avant la confirmation : %+v", l)
	}
	if res, _ = sendForm(t, h, "/ng/reglages/delegues", delegateForm("ajouter", "Marc Lefèvre <marc.lefevre@exemple.fr>", "en-nom", true)); res.StatusCode != http.StatusSeeOther ||
		res.Header.Get("Location") != "/ng/reglages/delegues?ok=delegue" {
		t.Fatalf("confirmé : %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if l, _ := account.Delegates(t.Context()); len(l) != 1 || l[0] != (mail.Delegate{Address: "marc.lefevre@exemple.fr", As: true}) {
		t.Errorf("donné : %+v", l)
	}
	if !sent(t, account, "permet", "Camille Bernard vous permet d’envoyer des messages en son nom") {
		t.Error("le délégué n'est pas prévenu")
	}
	_, body = get(t, h, "/ng/reglages/delegues?ok=delegue", nil)
	if !strings.Contains(body, "Délégation enregistrée. Un message prévient la personne.") || !strings.Contains(body, "Retirer à marc.lefevre@exemple.fr le droit d’envoyer en votre nom") ||
		strings.Contains(body, "le droit d’envoyer de votre part") {
		t.Error("liste")
	}
	if res, body = sendForm(t, h, "/ng/reglages/delegues", delegateForm("ajouter", "marc.lefevre@exemple.fr", "de-part", false)); !strings.Contains(body, "suivi de « de la part de »") ||
		strings.Contains(body, "sembleront venir de vous") {
		t.Errorf("confirmation de part : %d", res.StatusCode)
	}
	if res, _ = sendForm(t, h, "/ng/reglages/delegues", delegateForm("ajouter", "marc.lefevre@exemple.fr", "de-part", true)); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("de sa part : %d", res.StatusCode)
	}
	if l, _ := account.Delegates(t.Context()); len(l) != 1 || !l[0].As || !l[0].OnBehalf {
		t.Errorf("les deux : %+v", l)
	}
	if res, _ = sendForm(t, h, "/ng/reglages/delegues", delegateForm("retirer", "marc.lefevre@exemple.fr", "en-nom", false)); res.StatusCode != http.StatusSeeOther ||
		res.Header.Get("Location") != "/ng/reglages/delegues?ok=delegue-retire" {
		t.Fatalf("retrait : %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if l, _ := account.Delegates(t.Context()); len(l) != 1 || l[0].As || !l[0].OnBehalf {
		t.Errorf("retiré en son nom : %+v", l)
	}
	if !sent(t, account, "retire", "Camille Bernard vous retire le droit d’envoyer des messages en son nom") {
		t.Error("le retrait n'est pas dit")
	}
	if res, _ = sendForm(t, h, "/ng/reglages/delegues", delegateForm("retirer", "marc.lefevre@exemple.fr", "de-part", false)); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("retrait du dernier droit : %d", res.StatusCode)
	}
	if l, _ := account.Delegates(t.Context()); len(l) != 0 {
		t.Errorf("sans droit, il quitte la liste : %+v", l)
	}
}

// What the form refuses, and what the server does.
func TestDelegatesRefused(t *testing.T) {
	_, h := serverAccount(t)
	for _, c := range []struct {
		form url.Values
		want string
	}{
		{delegateForm("ajouter", "", "en-nom", true), "Donnez l’adresse de la personne."},
		{delegateForm("ajouter", "marc,lefevre@", "en-nom", true), "Cette adresse n’est pas valide"},
		{delegateForm("ajouter", "Camille.Bernard@exemple.fr", "en-nom", true), "C’est votre propre compte"},
		{delegateForm("ajouter", "marc.lefevre@exemple.fr", "", true), "Choisissez au moins un droit"},
		{delegateForm("ajouter", "quelquun@ailleurs.invalid", "de-part", true), "Aucun compte de ce serveur n’a l’adresse quelquun@ailleurs.invalid"},
	} {
		res, body := sendForm(t, h, "/ng/reglages/delegues", c.form)
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, c.want) {
			t.Errorf("%v : %d", c.form, res.StatusCode)
		}
		if c.form.Get("adresse") != "" && !strings.Contains(body, `value="`+c.form.Get("adresse")+`"`) {
			t.Errorf("%v : la saisie se perd", c.form)
		}
	}
	for _, f := range []url.Values{delegateForm("retirer", "marc.lefevre@exemple.fr", "autre", false), delegateForm("retirer", "", "en-nom", false), {"op": {"inconnu"}}} {
		if res, _ := sendForm(t, h, "/ng/reglages/delegues", f); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%v : %d", f, res.StatusCode)
		}
	}
}

// unsent is the demo whose mail does not leave.
type unsent struct{ *demo.Store }

func (u unsent) Send(context.Context, *mail.Compose) error { return errors.New("relais en panne") }

// The right stands even when the notice does not leave: the page says it.
func TestDelegatesNotTold(t *testing.T) {
	account := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	s, err := New(unsent{account}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	res, _ := sendForm(t, h, "/ng/reglages/delegues", delegateForm("ajouter", "marc.lefevre@exemple.fr", "les-deux", true))
	if res.Header.Get("Location") != "/ng/reglages/delegues?ok=delegue-sans-avis" {
		t.Errorf("ajout : %q", res.Header.Get("Location"))
	}
	if l, _ := account.Delegates(t.Context()); len(l) != 1 || !l[0].As || !l[0].OnBehalf {
		t.Errorf("donné : %+v", l)
	}
	if _, body := get(t, h, "/ng/reglages/delegues?ok=delegue-sans-avis", nil); !strings.Contains(body, "le message qui devait prévenir la personne n’a pas pu partir") {
		t.Error("l'échec de l'avis doit être dit")
	}
	if res, _ = sendForm(t, h, "/ng/reglages/delegues", delegateForm("retirer", "marc.lefevre@exemple.fr", "en-nom", false)); res.Header.Get("Location") != "/ng/reglages/delegues?ok=delegue-retire-sans-avis" {
		t.Errorf("retrait : %q", res.Header.Get("Location"))
	}
}
