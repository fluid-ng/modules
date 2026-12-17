// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The automatic reply not offered by the class of service: nothing is written, but a reply still
// set, to the domain or to the outside alone, can be stopped, and the card says it still goes.
func TestAbsenceNotOffered(t *testing.T) {
	account, h := serverAccount(t)
	account.OfferAbsence(false)
	page := func() string { _, body := get(t, h, "/ng/reglages/absence", nil); return body }
	if body := page(); !strings.Contains(body, "n’est pas offerte à ce compte") || strings.Contains(body, `name="message"`) || strings.Contains(body, `name="arreter"`) {
		t.Fatal("rien de réglé : carte d'absence offerte, ou arrêt proposé")
	}
	form := url.Values{"active": {"on"}, "message": {"Absent"}, "du": {"2026-12-01"}}
	if res, _ := sendForm(t, h, "/ng/reglages/absence", form); res.StatusCode != http.StatusForbidden {
		t.Errorf("écriture : %d", res.StatusCode)
	}
	if a, _ := account.Absence(t.Context()); a.Active || a.Message != "" {
		t.Errorf("écrit : %+v", a)
	}
	for name, set := range map[string]mail.Absence{
		"au domaine":      {Active: true, Message: "Absent", Outside: mail.OutsideUnknown, OutsideMessage: "Away"},
		"dehors, seule":   {Message: "Absent", Outside: mail.OutsideAll, OutsideMessage: "Away"},
		"inconnus, seule": {Message: "Absent", Outside: mail.OutsideUnknown, OutsideMessage: "Away"},
	} {
		account.OfferAbsence(true)
		if err := account.WriteAbsence(t.Context(), set); err != nil {
			t.Fatal(err)
		}
		account.OfferAbsence(false)
		body := page()
		if !strings.Contains(body, "Cette réponse automatique part encore : arrêtez-la ici.") || !strings.Contains(body, `name="arreter" value="1"`) || strings.Contains(body, `name="message"`) {
			t.Errorf("%s : carte d'arrêt absente, ou qui offre plus", name)
		}
		if res, _ := sendForm(t, h, "/ng/reglages/absence", form); res.StatusCode != http.StatusForbidden {
			t.Errorf("%s : écriture %d", name, res.StatusCode)
		}
		if a, _ := account.Absence(t.Context()); !a.Set() {
			t.Errorf("%s : un refus a écrit", name)
		}
		if res, _ := sendForm(t, h, "/ng/reglages/absence", url.Values{"arreter": {"1"}}); res.StatusCode != http.StatusSeeOther {
			t.Fatalf("%s : arrêt %d", name, res.StatusCode)
		}
		if a, _ := account.Absence(t.Context()); a.Set() || a.Message != "Absent" {
			t.Errorf("%s : après l'arrêt %+v", name, a)
		}
	}
	// Offered, « arreter » is no shortcut: the form is read as it is.
	account.OfferAbsence(true)
	if res, _ := sendForm(t, h, "/ng/reglages/absence", url.Values{"arreter": {"1"}, "active": {"on"}, "message": {"Revenu"}, "du": {"2026-12-01"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("offerte : %d", res.StatusCode)
	}
	if a, _ := account.Absence(t.Context()); !a.Active || a.Message != "Revenu" || !a.From.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, a.From.Location())) {
		t.Errorf("offerte : %+v", a)
	}
}

// Forwarding not offered: the addresses still set are shown, and only their stop is accepted,
// which keeps the mail here again.
func TestForwardingStopOnly(t *testing.T) {
	account, h := serverAccount(t)
	if err := account.WriteForwarding(t.Context(), []string{"relais@exemple.org"}, true); err != nil {
		t.Fatal(err)
	}
	account.OfferForwarding(false)
	_, body := get(t, h, "/ng/reglages/transfert", nil)
	if !strings.Contains(body, "<li><strong>relais@exemple.org</strong></li>") || !strings.Contains(body, "Ce transfert part encore : arrêtez-le ici.") ||
		strings.Contains(body, `name="adresses"`) {
		t.Fatal("carte d'arrêt absente, ou qui offre plus")
	}
	if res, _ := sendForm(t, h, "/ng/reglages/transfert", forwardForm("autre@exemple.org", false, true)); res.StatusCode != http.StatusForbidden {
		t.Errorf("écriture : %d", res.StatusCode)
	}
	if f, _ := account.Forwarding(t.Context()); len(f.Addresses) != 1 || !f.NoLocalCopy {
		t.Errorf("un refus a écrit : %+v", f)
	}
	if res, _ := sendForm(t, h, "/ng/reglages/transfert", url.Values{"arreter": {"1"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("arrêt : %d", res.StatusCode)
	}
	if f, _ := account.Forwarding(t.Context()); len(f.Addresses) != 0 || f.NoLocalCopy {
		t.Errorf("après l'arrêt : %+v", f)
	}
	if _, body = get(t, h, "/ng/reglages/transfert", nil); !strings.Contains(body, "n’est pas offert à ce compte") || strings.Contains(body, `name="arreter"`) {
		t.Error("arrêté : la carte d'arrêt reste")
	}
}

// With forwarding off for the account, the server keeps the address an administrator set, but lets
// the copy be kept here again: the stop does that, and says the address is the administrator's.
func TestForwardingStopKeptAddress(t *testing.T) {
	account := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	if err := account.WriteForwarding(t.Context(), []string{"relais@exemple.org"}, true); err != nil {
		t.Fatal(err)
	}
	account.OfferForwarding(false)
	st := &addressKept{Store: account}
	s, err := New(st, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	res, _ := sendForm(t, h, "/ng/reglages/transfert", url.Values{"arreter": {"1"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/transfert?ok=transfert-admin" {
		t.Fatalf("arrêt : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if f, _ := account.Forwarding(t.Context()); len(f.Addresses) != 1 || f.NoLocalCopy {
		t.Errorf("la copie revient, l'adresse reste : %+v", f)
	}
	if _, body := get(t, h, "/ng/reglages/transfert?ok=transfert-admin", nil); !strings.Contains(body,
		"Le transfert a été désactivé par l’administrateur. L’adresse encore enregistrée sera retirée par lui. Vos messages sont de nouveau gardés ici.") {
		t.Errorf("message :\n%s", body)
	}
	// The copy refused as well: said, nothing written.
	st.copyRefused = true
	if err := account.WriteForwarding(t.Context(), []string{"relais@exemple.org"}, true); err != nil {
		t.Fatal(err)
	}
	res, body := sendForm(t, h, "/ng/reglages/transfert", url.Values{"arreter": {"1"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Le serveur refuse d’arrêter ce transfert : demandez-le à l’administrateur.") {
		t.Errorf("copie refusée : %d", res.StatusCode)
	}
	if f, _ := account.Forwarding(t.Context()); !f.NoLocalCopy {
		t.Errorf("rien d'écrit : %+v", f)
	}
}

// addressKept is the demo whose server refuses the forwarding address while forwarding is off, as
// Zimbra's ModifyPrefs does, and, when copyRefused, the local copy too.
type addressKept struct {
	*demo.Store
	copyRefused bool
}

func (a *addressKept) WriteForwarding(ctx context.Context, addresses []string, noLocalCopy bool) error {
	if f, _ := a.Forwarding(ctx); !f.Enabled {
		return mail.ErrRefused
	}
	return a.Store.WriteForwarding(ctx, addresses, noLocalCopy)
}

func (a *addressKept) KeepLocalCopy(ctx context.Context) error {
	if a.copyRefused {
		return mail.ErrRefused
	}
	return a.Store.KeepLocalCopy(ctx)
}
