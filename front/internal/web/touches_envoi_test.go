// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"os"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The keys that send, ⌘↵ and ⌘⇧↵, are named on the buttons only when the message is written as text: in HTML, Safari gives the page
// no key typed in the frame. The page of a message in each mode says so, and the change of format moves it.
func TestSendKeysShownInPlainTextOnly(t *testing.T) {
	account, _ := serverAccount(t)
	for _, c := range []struct {
		name  string
		plain bool
	}{{"text", true}, {"HTML", false}} {
		mailing := &mail.Compose{To: []mail.Address{{Email: "julien.roux@exemple.fr"}}, Subject: "Re: Lettre", Text: "À relire", Plain: c.plain}
		if !c.plain {
			mailing.HTML = "<p>À relire</p>"
		}
		draft, err := account.Save(t.Context(), mailing)
		if err != nil {
			t.Fatal(err)
		}
		h := serverWith(t, withOrigin{account, "7", "r", "abc@exemple.fr"})
		_, body := get(t, h, "/ng/nouveau?type=brouillon&m="+draft, map[string]string{"HX-Request": "true"})
		n := strings.Count(body, `<kbd class="r-touche"`)
		hidden := strings.Count(body, `<kbd class="r-touche" hidden>`)
		switch {
		case n != 2:
			t.Errorf("%s: %d keys on the buttons, want 2 (send, send and archive)", c.name, n)
		case c.plain && hidden != 0:
			t.Errorf("text: %d keys hidden", hidden)
		case !c.plain && hidden != n:
			t.Errorf("HTML: %d keys hidden of %d", hidden, n)
		}
	}
	js, err := os.ReadFile("static/redaction.js")
	if err != nil || !strings.Contains(string(js), "k.hidden = !toPlain") {
		t.Errorf("the change of format does not move the keys: %v", err)
	}
}

// The help names the key as one of a message written as text.
func TestHelpNamesSendKeyForText(t *testing.T) {
	noOtherwise(t)
	h := server(t)
	_, body := get(t, h, "/ng/reglages/aide", map[string]string{"Accept-Language": "fr"})
	if !strings.Contains(body, "Dans un message en texte brut, envoyer, annulable pendant 10 secondes") {
		t.Error("the help does not say the key is for a message as text")
	}
}
