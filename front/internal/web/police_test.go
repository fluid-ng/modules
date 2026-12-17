// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

const classicWrapper = `<div style="font-family: arial, helvetica, sans-serif; font-size: 12pt; color: #000000">`

// The wrapper's style comes from the account's preferences, checked: a value that would get out
// of the style attribute, or add a declaration, gives way to Classic's default.
func TestComposeFontOfPreferences(t *testing.T) {
	if f := fontOf(mail.Info{}); f != classicFont {
		t.Errorf("sans préférence : %+v", f)
	}
	f := fontOf(mail.Info{FontFamily: "georgia, serif", FontSize: "14pt", FontColor: "#1565c0", ComposeRTL: true})
	if f != (composeFont{"georgia, serif", "14pt", "#1565c0", true}) || !f.Sheet() {
		t.Errorf("préférences : %+v", f)
	}
	bad := fontOf(mail.Info{FontFamily: `arial"; background: url(https://pixel.exemple/x)`, FontSize: "12pt; color: red",
		FontColor: `red" onmouseover="alert(1)`})
	if bad != classicFont {
		t.Errorf("valeurs douteuses retenues : %+v", bad)
	}
	for color, sheet := range map[string]bool{"#000000": false, "#333": false, "black": false, "#cc0000": true} {
		if (composeFont{Color: color}).Sheet() != sheet {
			t.Errorf("feuille pour %s : %v", color, !sheet)
		}
	}
}

// policySend keeps the wrapper as it is, and nothing is added to it; an empty body is not wrapped.
func TestComposeFontWrapSurvivesSend(t *testing.T) {
	for _, f := range []composeFont{classicFont, {"georgia, serif", "14pt", "#1565c0", true}} {
		wrapped := f.wrap("<p>Bonjour</p>")
		if got := sanitize(policySend, wrapped); got != wrapped {
			t.Errorf("le nettoyage change l'enveloppe :\n%s\n%s", wrapped, got)
		}
	}
	if got := classicFont.wrap("<p>a</p>"); got != classicWrapper+"<p>a</p></div>" {
		t.Errorf("enveloppe : %s", got)
	}
	if got := (composeFont{"georgia, serif", "14pt", "#1565c0", true}).wrap("a"); !strings.HasSuffix(strings.SplitN(got, ">", 2)[0], `dir="rtl"`) {
		t.Errorf("écriture de droite à gauche : %s", got)
	}
	if classicFont.wrap("  ") != "  " {
		t.Error("un corps vide est enveloppé")
	}
	// Read, a message wrapped in the default black still follows the theme; a colour of the
	// account puts it on a sheet, as any coloured mail.
	if hasItsSheet(classicFont.wrap("<p>a</p>")) || !hasItsSheet((composeFont{"georgia", "14pt", "#1565c0", false}).wrap("<p>a</p>")) {
		t.Error("feuille de lecture mal choisie pour un message enveloppé")
	}
}

// A reopened draft loses the account's wrapper, Classic's spelling included; any other top
// keeps its markup.
func TestComposeFontUnwrap(t *testing.T) {
	for in, want := range map[string]string{
		classicWrapper + "<p>a</p><div>b</div></div>":                                                    "<p>a</p><div>b</div>",
		`<div style="font-family: arial,helvetica,sans-serif; font-size: 12pt; color: #000000;">a</div>`: "a",
		"\n" + classicWrapper + "a</div>\n":                                                              "a",
		// Another font, another direction, more than one block, another attribute: as it was.
		`<div style="font-family: georgia, serif; font-size: 12pt; color: #000000">a</div>`:                         "",
		classicWrapper + `a</div><div>b</div>`:                                                                      "",
		`<div style="font-family: arial, helvetica, sans-serif; font-size: 12pt; color: #000000" dir="rtl">a</div>`: "",
		`<div class="x" style="font-family: arial, helvetica, sans-serif; font-size: 12pt; color: #000000">a</div>`: "",
		`<p>a</p>`: "",
	} {
		if want == "" {
			want = in
		}
		if got := classicFont.unwrap(in); got != want {
			t.Errorf("%q : %q, attendu %q", in, got, want)
		}
	}
}

// A message leaves wrapped once: sent now, or at a given time. A draft is saved without it, and
// reopened without it; plain text has none.
func TestSentMessageWrappedOnce(t *testing.T) {
	account, h := serverAccount(t)
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Police"},
		"format": {"html"}, "corps": {"<p>Bonjour</p>"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("envoi : %d", res.StatusCode)
	}
	sent := lastOf(t, account, "5", "Police")
	if sent.HTML != classicWrapper+"<p>Bonjour</p></div>" {
		t.Errorf("envoyé : %s", sent.HTML)
	}
	res, _ = sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Texte"},
		"format": {"texte"}, "texte": {"Bonjour"}})
	if res.StatusCode != http.StatusNoContent || strings.Contains(lastOf(t, account, "5", "Texte").HTML, "font-family") {
		t.Errorf("texte pur : %d", res.StatusCode)
	}

	// A draft: saved without the wrapper; at a given time, with it.
	draft := func(form url.Values) string {
		res, body := sendForm(t, h, "/ng/redaction/brouillon", form)
		var out map[string]string
		if res.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &out) != nil {
			t.Fatalf("brouillon : %d %s", res.StatusCode, body)
		}
		return out["id"]
	}
	id := draft(url.Values{"objet": {"Brouillon"}, "format": {"html"}, "corps": {"<p>Plus tard</p>"}})
	if m, _ := account.Message(t.Context(), id); strings.Contains(m.HTML, "font-family") {
		t.Errorf("brouillon enveloppé : %s", m.HTML)
	}
	later := time.Now().Add(48 * time.Hour).Format("2006-01-02T15:04")
	id = draft(url.Values{"objet": {"Programmé"}, "format": {"html"}, "corps": {"<p>Demain</p>"}, "quand": {later}})
	m, _ := account.Message(t.Context(), id)
	if strings.Count(m.HTML, "font-family") != 1 {
		t.Errorf("envoi programmé : %s", m.HTML)
	}
	// Reopened, it shows without it, and leaves with one only.
	_, body := get(t, h, "/ng/nouveau?type=brouillon&m="+id, map[string]string{"HX-Request": "true"})
	initial := regexp.MustCompile(`(?s)<template id="r-initial">(.*?)</template>`).FindStringSubmatch(body)
	if initial == nil || strings.Contains(initial[1], "font-family") || !strings.Contains(initial[1], "Demain") {
		t.Fatalf("brouillon rouvert : %v", initial)
	}
	res, _ = sendForm(t, h, "/ng/redaction/envoyer", url.Values{"id": {id}, "a": {"julien.roux@exemple.fr|Julien Roux"},
		"objet": {"Programmé"}, "format": {"html"}, "corps": {initial[1]}})
	if res.StatusCode != http.StatusNoContent || strings.Count(lastOf(t, account, "5", "Programmé").HTML, "font-family") != 1 {
		t.Errorf("renvoyé : %d %s", res.StatusCode, lastOf(t, account, "5", "Programmé").HTML)
	}
}

// lastOf is the last message of a folder with that subject.
func lastOf(t *testing.T, account *demo.Store, folder, subject string) mail.Message {
	t.Helper()
	list, err := account.List(t.Context(), folder, "", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range list {
		if c.Subject == subject {
			f, err := account.Thread(t.Context(), c.ID, folder)
			if err != nil || len(f.Messages) == 0 {
				t.Fatalf("%s : %v", subject, err)
			}
			return f.Messages[len(f.Messages)-1]
		}
	}
	t.Fatalf("%s introuvable dans %s", subject, folder)
	return mail.Message{}
}
