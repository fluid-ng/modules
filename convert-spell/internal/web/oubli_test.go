// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// The reminder of a forgotten attachment is on by default, as Classic's zimlet: the composer
// carries its dialog. The Rédaction card turns it off and on again, with the format.
func TestAttachmentReminderSetting(t *testing.T) {
	account, h := serverAccount(t)
	composer := func() string {
		_, body := get(t, h, "/ng/nouveau", map[string]string{"HX-Request": "true"})
		return body
	}
	body := composer()
	for _, want := range []string{`<dialog id="r-oubli" class="petit-dialogue"`, `<span id="r-oubli-mot"></span>`,
		`data-oubli="annuler">Annuler</button>`, `data-oubli="envoyer">Envoyer quand même</button>`, `data-oubli="joindre">Joindre un fichier</button>`} {
		if !strings.Contains(body, want) {
			t.Errorf("rédaction : manque %s", want)
		}
	}
	// The dialog sits outside the part a reduced panel hides.
	if strings.Index(body, `id="r-oubli"`) < strings.LastIndex(body, `class="r-pied"`) {
		t.Error("le rappel est dans le pied replié")
	}
	if _, page := get(t, h, "/ng/reglages/general", nil); !strings.Contains(page, `name="rappel" value="1" checked`) {
		t.Error("réglage : la case n'est pas cochée par défaut")
	}

	res, _ := sendForm(t, h, "/ng/reglages/redaction", url.Values{"format": {"html"}})
	if res.StatusCode != http.StatusSeeOther || !strings.HasSuffix(res.Header.Get("Location"), "/reglages/general?ok=redaction") {
		t.Fatalf("%d %v", res.StatusCode, res.Header)
	}
	if info, _ := account.Info(t.Context()); info.AttachmentReminder || info.ComposeText {
		t.Errorf("après décochage : %+v", info)
	}
	if strings.Contains(composer(), `id="r-oubli"`) {
		t.Error("le rappel reste dans la rédaction")
	}
	_, page := get(t, h, "/ng/reglages/general?ok=redaction", nil)
	if !strings.Contains(page, `name="rappel" value="1">`) || !strings.Contains(page, "Rédaction enregistrée.") {
		t.Error("réglage décoché mal affiché")
	}

	if res, _ = sendForm(t, h, "/ng/reglages/redaction", url.Values{"format": {"texte"}, "rappel": {"1"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.StatusCode)
	}
	if info, _ := account.Info(t.Context()); !info.AttachmentReminder || !info.ComposeText {
		t.Errorf("après cochage : %+v", info)
	}
	if !strings.Contains(composer(), `id="r-oubli"`) {
		t.Error("le rappel ne revient pas")
	}
}
