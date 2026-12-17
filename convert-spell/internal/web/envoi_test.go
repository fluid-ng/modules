// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Réglages › Général › Envoi: the copy in Envoyés and the copies sent to oneself, written for
// Classic too; an unknown choice is refused.
func TestSendingSetting(t *testing.T) {
	account, h := serverAccount(t)
	_, page := get(t, h, "/ng/reglages/general", nil)
	if !strings.Contains(page, `name="envoyes" value="1" checked`) || !strings.Contains(page, `name="doublons" value="dedupeNone" checked`) {
		t.Fatal("carte absente, ou sans les défauts du serveur")
	}
	const without = "sans cette copie, il arrive, quel que soit ce choix"
	if strings.Contains(page, without) {
		t.Error("avec la copie, rien à dire")
	}
	res, _ := settingsPost(t, h, "envoi", url.Values{"doublons": {"dedupeAll"}})
	info, _ := account.Info(t.Context())
	if res.StatusCode != http.StatusSeeOther || !strings.HasSuffix(res.Header.Get("Location"), "/reglages/general?ok=envoi") || info.SaveToSent || info.DedupeSentToSelf != mail.DedupeAll {
		t.Fatalf("enregistrement : %d %+v", res.StatusCode, info)
	}
	if _, page = get(t, h, "/ng/reglages/general", nil); strings.Contains(page, `name="envoyes" value="1" checked`) || !strings.Contains(page, `name="doublons" value="dedupeAll" checked`) {
		t.Error("relu sans l'état enregistré")
	}
	// Without the copy, the choice is said to be without effect, as the server dedupes against it.
	if !strings.Contains(page, without) {
		t.Error("sans la copie, le choix ne vaut rien, et ce n'est pas dit")
	}
	if res, _ = settingsPost(t, h, "envoi", url.Values{"envoyes": {"1"}, "doublons": {"secondCopyifOnToOrCC"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("second enregistrement : %d", res.StatusCode)
	}
	if info, _ = account.Info(t.Context()); !info.SaveToSent || info.DedupeSentToSelf != mail.DedupeOnToOrCc {
		t.Errorf("second enregistrement : %+v", info)
	}
	if res, _ = settingsPost(t, h, "envoi", url.Values{"doublons": {"jamais"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("choix inconnu : %d", res.StatusCode)
	}
	if info, _ = account.Info(t.Context()); !info.SaveToSent || info.DedupeSentToSelf != mail.DedupeOnToOrCc {
		t.Errorf("un refus a écrit : %+v", info)
	}
}
