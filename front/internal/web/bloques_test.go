// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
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

func senderForm(list, op, value string) url.Values {
	f := url.Values{"liste": {list}, "op": {op}}
	if op == "ajouter" {
		f.Set("adresses", value)
	} else {
		f.Set("adresse", value)
	}
	return f
}

// Both lists offered, filled several at a time, emptied one by one; an entry in the other list,
// an unreadable one, or nothing at all is refused, and what was typed stays.
func TestSenderLists(t *testing.T) {
	account, h := serverAccount(t)
	_, body := get(t, h, "/ng/reglages/bloques", nil)
	for _, want := range []string{"Bloquer les mails en provenance de", "Autoriser les mails en provenance de", "Aucune pour l’instant.", "0 sur 100 permises par le serveur."} {
		if !strings.Contains(body, want) {
			t.Errorf("section : manque %s", want)
		}
	}
	if res, _ := sendForm(t, h, "/ng/reglages/bloques", senderForm("bloques", "ajouter", "spam@exemple.com, @pub.exemple.com spam@EXEMPLE.com")); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("ajout : %d", res.StatusCode)
	}
	// Again: what is there already is not added twice.
	if res, _ := sendForm(t, h, "/ng/reglages/bloques", senderForm("bloques", "ajouter", "@PUB.exemple.com")); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("ajout répété : %d", res.StatusCode)
	}
	if l, _ := account.SenderLists(t.Context()); !slices.Equal(l.Blocked, []string{"spam@exemple.com", "@pub.exemple.com"}) || len(l.Allowed) != 0 {
		t.Errorf("listes : %+v", l)
	}
	if _, body = get(t, h, "/ng/reglages/bloques", nil); !strings.Contains(body, `<span class="regle-texte">@pub.exemple.com</span>`) || !strings.Contains(body, "2 sur 100") {
		t.Error("relu : les deux entrées")
	}
	for want, form := range map[string]url.Values{
		"SPAM@exemple.com est déjà parmi les expéditeurs bloqués": senderForm("autorises", "ajouter", "ami@exemple.fr SPAM@exemple.com"),
		"Ni une adresse ni un domaine : nom@.":                    senderForm("autorises", "ajouter", "nom@, ami@exemple.fr"),
		"Écrivez une adresse ou un domaine.":                      senderForm("autorises", "ajouter", " , "),
	} {
		res, body := sendForm(t, h, "/ng/reglages/bloques", form)
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, want) || !strings.Contains(body, `value="`+form.Get("adresses")+`"`) {
			t.Errorf("%s : %d", want, res.StatusCode)
		}
	}
	if l, _ := account.SenderLists(t.Context()); len(l.Allowed) != 0 {
		t.Errorf("refusé, rien d'ajouté : %+v", l)
	}
	if res, _ := sendForm(t, h, "/ng/reglages/bloques", senderForm("bloques", "retirer", "SPAM@exemple.com")); res.StatusCode != http.StatusSeeOther {
		t.Fatal("retrait")
	}
	if l, _ := account.SenderLists(t.Context()); !slices.Equal(l.Blocked, []string{"@pub.exemple.com"}) {
		t.Errorf("après retrait : %+v", l)
	}
	for _, form := range []url.Values{senderForm("tous", "ajouter", "a@b.fr"), senderForm("bloques", "vider", "")} {
		if res, _ := sendForm(t, h, "/ng/reglages/bloques", form); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%v : %d", form, res.StatusCode)
		}
	}
}

// limitedLists is the demo with the limits a class of service may set.
type limitedLists struct {
	*demo.Store
	blocked, allowed int
}

func (l limitedLists) SenderLists(ctx context.Context) (mail.SenderLists, error) {
	s, err := l.Store.SenderLists(ctx)
	s.MaxBlocked, s.MaxAllowed = l.blocked, l.allowed
	return s, err
}

// The server's limits: a list at 0 is not offered nor written, the other stops at its number.
func TestSenderListsLimits(t *testing.T) {
	account := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	s, err := New(limitedLists{account, 2, 0}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	if _, body := get(t, h, "/ng/reglages/bloques", nil); strings.Contains(body, "Autoriser les mails") || !strings.Contains(body, "0 sur 2 permises") {
		t.Error("la liste à 0 est offerte")
	}
	if res, body := sendForm(t, h, "/ng/reglages/bloques", senderForm("bloques", "ajouter", "a@x.fr b@x.fr c@x.fr")); res.StatusCode != http.StatusUnprocessableEntity ||
		!strings.Contains(body, "Le serveur limite cette liste à 2 entrées.") {
		t.Errorf("limite : %d", res.StatusCode)
	}
	if res, body := sendForm(t, h, "/ng/reglages/bloques", senderForm("autorises", "ajouter", "a@x.fr")); res.StatusCode != http.StatusUnprocessableEntity ||
		!strings.Contains(body, "Le serveur n’offre pas cette liste") {
		t.Errorf("liste éteinte : %d", res.StatusCode)
	}
	if l, _ := account.SenderLists(t.Context()); len(l.Blocked)+len(l.Allowed) != 0 {
		t.Errorf("rien d'écrit : %+v", l)
	}
	if res, _ := sendForm(t, h, "/ng/reglages/bloques", senderForm("bloques", "ajouter", "a@x.fr b@x.fr")); res.StatusCode != http.StatusSeeOther {
		t.Error("deux entrées passent")
	}
	// Both lists off: nothing offered.
	s, err = New(limitedLists{demo.New(time.Now()), 0, 0}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if _, body := get(t, s.Handler(), "/ng/reglages/bloques", nil); strings.Contains(body, "Bloquer les mails") || !strings.Contains(body, "Le serveur n’offre pas ces listes pour ce compte.") {
		t.Error("listes éteintes : elles sont offertes")
	}
}
