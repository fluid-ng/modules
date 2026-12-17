// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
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

// Réglages › Général › Avis par message: offered by the class of service, one plain address that is
// not the account's own; off, the address typed is kept.
func TestMailNoticeSetting(t *testing.T) {
	account, h := serverAccount(t)
	_, page := get(t, h, "/ng/reglages/general", nil)
	if !strings.Contains(page, `<form class="carte" id="avis-courriel" method="post" action="/ng/reglages/avis-courriel">`) ||
		!strings.Contains(page, `name="adresse" value="" maxlength="256"`) {
		t.Fatal("carte absente")
	}
	res, _ := settingsPost(t, h, "avis-courriel", url.Values{"actif": {"1"}, "adresse": {"  moi@ailleurs.invalid "}})
	n, _ := account.MailNotice(t.Context())
	if res.StatusCode != http.StatusSeeOther || !strings.HasSuffix(res.Header.Get("Location"), "/reglages/general?ok=avis-courriel") || !n.Enabled || n.Address != "moi@ailleurs.invalid" {
		t.Fatalf("enregistrement : %d %q %+v", res.StatusCode, res.Header.Get("Location"), n)
	}
	if _, page = get(t, h, "/ng/reglages/general", nil); !strings.Contains(page, `name="actif" value="1" checked`) || !strings.Contains(page, `value="moi@ailleurs.invalid"`) {
		t.Error("relu sans l'état enregistré")
	}
	for typed, want := range map[string]string{
		"":                                  "Indiquez l’adresse qui recevra l’avis.",
		"pas une adresse":                   "Ce n’est pas une adresse : pas une adresse.",
		"Moi <moi@ailleurs.invalid>":        "Ce n’est pas une adresse : Moi &lt;moi@ailleurs.invalid&gt;.",
		"CAMILLE.Bernard@exemple.fr":        "L’avis ne peut pas partir vers ce compte lui-même : CAMILLE.Bernard@exemple.fr.",
		strings.Repeat("a", 251) + "@ex.fr": "Ce n’est pas une adresse : " + strings.Repeat("a", 251) + "@ex.fr.",
	} {
		res, body := settingsPost(t, h, "avis-courriel", url.Values{"actif": {"1"}, "adresse": {typed}})
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, want) {
			t.Errorf("%q : %d", typed, res.StatusCode)
		}
	}
	if n, _ = account.MailNotice(t.Context()); n.Address != "moi@ailleurs.invalid" || !n.Enabled {
		t.Errorf("un refus a écrit : %+v", n)
	}
	// The page refused keeps what was typed, unticked as it was.
	_, body := settingsPost(t, h, "avis-courriel", url.Values{"adresse": {"pas une adresse"}})
	if !strings.Contains(body, `name="adresse" value="pas une adresse"`) || strings.Contains(body, `name="actif" value="1" checked`) {
		t.Error("le refus n'a pas gardé la saisie")
	}
	long := strings.Repeat("a", 250) + "@ex.fr" // 256, the most the attribute takes
	if res, _ := settingsPost(t, h, "avis-courriel", url.Values{"actif": {"1"}, "adresse": {long}}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("256 caractères : %d", res.StatusCode)
	}
	// Off: nothing is sent, the address stays for later; without one, off is fine.
	if res, _ = settingsPost(t, h, "avis-courriel", url.Values{"adresse": {"autre@ailleurs.invalid"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("arrêt : %d", res.StatusCode)
	}
	if n, _ = account.MailNotice(t.Context()); n.Enabled || n.Address != "autre@ailleurs.invalid" {
		t.Errorf("arrêt : %+v", n)
	}
	if res, _ = settingsPost(t, h, "avis-courriel", url.Values{"adresse": {""}}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("arrêt sans adresse : %d", res.StatusCode)
	}

	// Not offered by the class of service: no card, and a request is refused.
	account.OfferMailNotice(false)
	if _, page = get(t, h, "/ng/reglages/general", nil); strings.Contains(page, `id="avis-courriel"`) {
		t.Error("carte offerte sans la classe de service")
	}
	res, _ = settingsPost(t, h, "avis-courriel", url.Values{"actif": {"1"}, "adresse": {"moi@ailleurs.invalid"}})
	if n, _ = account.MailNotice(t.Context()); res.StatusCode != http.StatusForbidden || n.Enabled {
		t.Errorf("sans la classe de service : %d %+v", res.StatusCode, n)
	}
}

// unreadableNotice cannot read the class of service's feature.
type unreadableNotice struct {
	*demo.Store
	writes int
}

func (*unreadableNotice) MailNotice(context.Context) (mail.MailNotice, error) {
	return mail.MailNotice{Offered: true}, errors.New("GetInfo")
}

func (s *unreadableNotice) WriteMailNotice(context.Context, bool, string) error {
	s.writes++
	return nil
}

// Unreadable, the feature is refused: nothing written, no card, the rest of the page opens.
func TestMailNoticeUnreadable(t *testing.T) {
	account := &unreadableNotice{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}
	s, err := New(account, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	if res, page := get(t, h, "/ng/reglages/general", nil); res.StatusCode != http.StatusOK || strings.Contains(page, `id="avis-courriel"`) || !strings.Contains(page, `id="avis"`) {
		t.Errorf("page : %d", res.StatusCode)
	}
	if res, _ := settingsPost(t, h, "avis-courriel", url.Values{"actif": {"1"}, "adresse": {"moi@ailleurs.invalid"}}); res.StatusCode == http.StatusSeeOther || account.writes != 0 {
		t.Errorf("illisible : %d, %d écritures", res.StatusCode, account.writes)
	}
}

// On, but no longer offered by the class of service: the card only stops it, keeping the address;
// switching it on, or sending it elsewhere, stays refused.
func TestMailNoticeStopOnly(t *testing.T) {
	account, h := serverAccount(t)
	if err := account.WriteMailNotice(t.Context(), true, "moi@ailleurs.invalid"); err != nil {
		t.Fatal(err)
	}
	account.OfferMailNotice(false)
	_, page := get(t, h, "/ng/reglages/general", nil)
	if !strings.Contains(page, "<strong>moi@ailleurs.invalid</strong>") || !strings.Contains(page, ">Arrêter l’avis</button>") || !strings.Contains(page, "Cet avis part encore : arrêtez-le ici.") ||
		strings.Contains(page, `name="adresse"`) || strings.Contains(page, `name="actif"`) {
		t.Fatal("carte d'arrêt absente, ou qui offre plus")
	}
	for _, form := range []url.Values{{"actif": {"1"}, "adresse": {"autre@ailleurs.invalid"}}, {"actif": {"1"}}} {
		if res, _ := settingsPost(t, h, "avis-courriel", form); res.StatusCode != http.StatusForbidden {
			t.Errorf("%v : %d", form, res.StatusCode)
		}
	}
	res, _ := settingsPost(t, h, "avis-courriel", url.Values{"adresse": {"autre@ailleurs.invalid"}})
	n, _ := account.MailNotice(t.Context())
	if res.StatusCode != http.StatusSeeOther || n.Enabled || n.Address != "moi@ailleurs.invalid" {
		t.Errorf("arrêt : %d %+v", res.StatusCode, n)
	}
	if _, page = get(t, h, "/ng/reglages/general", nil); strings.Contains(page, `id="avis-courriel"`) {
		t.Error("carte encore là, arrêtée et sans la classe de service")
	}
	if res, _ = settingsPost(t, h, "avis-courriel", url.Values{}); res.StatusCode != http.StatusForbidden {
		t.Errorf("arrêt d'un avis déjà arrêté : %d", res.StatusCode)
	}
}
