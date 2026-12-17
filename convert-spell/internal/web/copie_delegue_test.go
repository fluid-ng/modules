// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Réglages › Délégués › Quand j'écris pour un autre: where the copy goes, written for Classic too;
// an unknown choice is refused; the confirmation of a delegate shows nothing else.
func TestDelegatedSaveSetting(t *testing.T) {
	account, h := serverAccount(t)
	if _, page := get(t, h, "/ng/reglages/delegues", nil); !strings.Contains(page, `id="copie-delegue"`) || !strings.Contains(page, `name="copie" value="owner" checked`) {
		t.Fatal("carte absente, ou sans le défaut du serveur")
	}
	res, _ := settingsPost(t, h, "delegues", url.Values{"op": {"copie"}, "copie": {"both"}})
	info, _ := account.Info(t.Context())
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/delegues?ok=copie-delegue" || info.DelegatedSave != mail.DelegatedSaveBoth {
		t.Fatalf("enregistrement : %d %q %q", res.StatusCode, res.Header.Get("Location"), info.DelegatedSave)
	}
	if _, page := get(t, h, "/ng/reglages/delegues?ok=copie-delegue", nil); !strings.Contains(page, `name="copie" value="both" checked`) ||
		!strings.Contains(page, "Copie des envois pour un autre enregistrée.") {
		t.Error("relu sans le choix enregistré, ou sans le dire")
	}
	if res, _ = settingsPost(t, h, "delegues", url.Values{"op": {"copie"}, "copie": {"partout"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("choix inconnu : %d", res.StatusCode)
	}
	if info, _ = account.Info(t.Context()); info.DelegatedSave != mail.DelegatedSaveBoth {
		t.Errorf("un refus a écrit : %q", info.DelegatedSave)
	}
	if _, page := settingsPost(t, h, "delegues", url.Values{"op": {"ajouter"}, "adresse": {"julien.roux@exemple.fr"}, "de-part": {"1"}}); !strings.Contains(page, "Confirmer la délégation") ||
		strings.Contains(page, `id="copie-delegue"`) {
		t.Error("la confirmation montre aussi la carte")
	}
}
