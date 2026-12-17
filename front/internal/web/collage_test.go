// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

const pastedCID = "3f9a0c11d2e4b5a6c7d8e9f0@zcs-ng"

// An image pasted in the body leaves as a part of the message, called by its Content-ID; its
// upload is used up, as an attachment's.
func TestPastedImageGoesWithTheMessage(t *testing.T) {
	account, h := serverAccount(t)
	aid, err := account.Upload(t.Context(), "image.png", "image/png", strings.NewReader("\x89PNG..."))
	if err != nil {
		t.Fatal(err)
	}
	unused, _ := account.Upload(t.Context(), "autre.png", "image/png", strings.NewReader("\x89PNG..."))
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Re: Formation"},
		"corps":   {`<p>Voici la salle :</p><p><img src="cid:` + pastedCID + `" alt=""></p>`},
		"origine": {"33"}, "rt": {"r"},
		// The second was removed from the text: its field stays, it is not carried. The third is
		// not an upload identifier.
		imageField: {"a=" + url.QueryEscape(aid) + "&c=" + url.QueryEscape(pastedCID), "a=" + url.QueryEscape(unused) + "&c=parti%40zcs-ng",
			"a=..%2Fx&c=" + url.QueryEscape(pastedCID)}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("envoi : %d", res.StatusCode)
	}
	f, _ := account.Thread(t.Context(), "3", "2")
	sent := f.Messages[len(f.Messages)-1]
	if len(sent.Inline) != 1 || sent.Inline[pastedCID] == "" || !mail.CalledCIDs(sent.HTML)[pastedCID] {
		t.Errorf("l'image ne part pas avec le message : %v %s", sent.Inline, sent.HTML)
	}
	if len(sent.Attachments) != 0 {
		t.Errorf("l'image devient une pièce jointe : %v", sent.Attachments)
	}
}

// Saved with the draft, it comes back when the draft is reopened, shown from the draft's own part,
// as a forwarded image is.
func TestPastedImageInTheDraft(t *testing.T) {
	account, h := serverAccount(t)
	aid, _ := account.Upload(t.Context(), "capture.png", "image/png", strings.NewReader("\x89PNG..."))
	res, body := sendForm(t, h, "/ng/redaction/brouillon", url.Values{"objet": {"Capture"},
		"corps":    {`<p>Regarde :</p><img src="cid:` + pastedCID + `" alt="">`},
		imageField: {"a=" + url.QueryEscape(aid) + "&c=" + url.QueryEscape(pastedCID)}})
	var out map[string]string
	if res.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &out) != nil {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	_, body = get(t, h, "/ng/nouveau?type=brouillon&m="+out["id"], map[string]string{"HX-Request": "true"})
	if !regexp.MustCompile(`<img[^>]* src="/ng/enligne/`+out["id"]+`/pj/[^/"]+"`).MatchString(body) ||
		!strings.Contains(body, `name="enligne" value="c=`+url.QueryEscape(pastedCID)) {
		t.Errorf("rouvert, le brouillon ne montre pas l'image : %s", body)
	}
}

// The composer offers to insert one, among the formatting buttons, for the formats every client
// shows.
func TestComposerInsertsImages(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/nouveau", map[string]string{"HX-Request": "true"})
	for _, want := range []string{`data-action="image" aria-label="Insérer une image"`,
		`id="r-fichier-image" class="masque" type="file" accept="image/png,image/jpeg,image/gif,image/webp" multiple`, `<div id="r-images" hidden></div>`} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
}
