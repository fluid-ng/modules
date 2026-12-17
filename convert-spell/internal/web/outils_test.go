// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
)

// The bar offers Classic's fonts and sizes, a closed palette that front.css draws in full, and only
// commands the browsers know.
func TestComposerBar(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/nouveau", map[string]string{"HX-Request": "true"})
	bar := regexp.MustCompile(`(?s)<div class="r-outils" id="r-outils" role="toolbar" aria-label="Mise en forme">.*?</div>\s*</div>`).FindString(body)
	if bar == "" {
		t.Fatal("pas de barre de mise en forme")
	}
	for _, want := range []string{
		`<option value="arial, helvetica, sans-serif">Sans Serif</option>`,
		`<option value="verdana, helvetica, sans-serif">Wide</option>`,
		`<option value="8">8 pt</option>`, `<option value="48">48 pt</option>`,
		`<option value="pre">Préformaté</option>`,
		`data-commande="formatBlock" data-valeur="blockquote"`,
		`<button class="teinte-defaut" type="button" data-teinte="">Par défaut</button>`,
	} {
		if !strings.Contains(bar, want) {
			t.Errorf("manque %s", want)
		}
	}
	if n := strings.Count(bar, "<option value=") - 1 - 1 - 5; n != 12+12 {
		t.Errorf("%d polices et tailles", n)
	}
	known := map[string]bool{"bold": true, "italic": true, "underline": true, "strikeThrough": true, "removeFormat": true,
		"outdent": true, "indent": true, "insertUnorderedList": true, "insertOrderedList": true, "formatBlock": true,
		"justifyLeft": true, "justifyCenter": true, "justifyRight": true, "justifyFull": true,
		"insertHorizontalRule": true, "undo": true, "redo": true}
	for _, m := range regexp.MustCompile(`data-commande="([^"]+)"`).FindAllStringSubmatch(bar, -1) {
		if !known[m[1]] {
			t.Errorf("commande inconnue %s", m[1])
		}
	}
	for _, m := range regexp.MustCompile(`<svg[^>]*>(.*?)</svg>`).FindAllStringSubmatch(bar, -1) {
		if m[1] == "" {
			t.Error("icône sans tracé dans la barre")
		}
	}
	css, err := os.ReadFile("static/front.css")
	if err != nil {
		t.Fatal(err)
	}
	swatches := regexp.MustCompile(`class="teinte" type="button" data-teinte="(#[0-9a-f]{6})"`).FindAllStringSubmatch(bar, -1)
	if len(swatches) != 16 {
		t.Errorf("%d teintes", len(swatches))
	}
	for _, m := range swatches {
		if !strings.Contains(string(css), `.teinte[data-teinte="`+m[1]+`"] { background: `+m[1]+`; }`) {
			t.Errorf("teinte %s sans couleur dans front.css", m[1])
		}
	}
}

// What each command of the bar writes, as Chrome, Safari and Firefox write it, goes out: the
// cleaning before sending keeps it, and drops what is not formatting.
func TestEditorMarkupSurvivesSend(t *testing.T) {
	for _, c := range []struct {
		name, in string
		keep     []string
	}{
		{"gras", `<b>a</b><strong>b</strong><span style="font-weight: bold;">c</span>`, []string{"<b>a</b>", "<strong>b</strong>", "font-weight: bold"}},
		{"italique", `<i>a</i><span style="font-style: italic;">b</span>`, []string{"<i>a</i>", "font-style: italic"}},
		{"souligné", `<u>a</u><span style="text-decoration-line: underline;">b</span>`, []string{"<u>a</u>", "text-decoration-line: underline"}},
		{"barré", `<strike>a</strike><s>b</s><span style="text-decoration: line-through;">c</span>`, []string{"<strike>a</strike>", "<s>b</s>", "text-decoration: line-through"}},
		{"police", `<font face="arial black, avant garde">a</font><span style="font-family: &quot;times new roman&quot;, &quot;new york&quot;, times, serif;">b</span>`,
			[]string{`<font face="arial black, avant garde">a</font>`, "font-family:", "times new roman"}},
		{"taille", `<font size="3" style="font-size: 12pt;">a</font><span style="font-size: 48pt;">b</span>`, []string{`size="3"`, "font-size: 12pt", "font-size: 48pt"}},
		{"styles de paragraphe", `<h1>a</h1><h2>b</h2><h3>c</h3><pre>d</pre><div>e</div>`, []string{"<h1>a</h1>", "<h2>b</h2>", "<h3>c</h3>", "<pre>d</pre>", "<div>e</div>"}},
		{"couleurs", `<font color="#cc0000">a</font><span style="color: rgb(204, 0, 0);">b</span><span style="background-color: rgb(255, 255, 0);">c</span>`,
			[]string{`<font color="#cc0000">a</font>`, "color: rgb(204, 0, 0)", "background-color: rgb(255, 255, 0)"}},
		{"listes", `<ul><li>a</li></ul><ol><li>b<ol><li>c</li></ol></li></ol>`, []string{"<ul><li>a</li></ul>", "<ol><li>b<ol><li>c</li></ol></li></ol>"}},
		{"retraits", `<blockquote style="margin: 0 0 0 40px; border: none; padding: 0px;">a</blockquote>` +
			`<blockquote class="webkit-indent-blockquote" style="margin: 0 0 0 40px; border: none; padding: 0px;">b</blockquote><div style="margin-left: 40px;">c</div>`,
			[]string{"margin: 0 0 0 40px", "border: none", "webkit-indent-blockquote", "margin-left: 40px"}},
		{"citation", `<blockquote>a</blockquote>`, []string{"<blockquote>a</blockquote>"}},
		{"alignements", `<div style="text-align: center;">a</div><div align="right">b</div><p style="text-align: justify;">c</p>`,
			[]string{"text-align: center", `align="right"`, "text-align: justify"}},
		{"filet", `a<hr>b`, []string{"<hr"}},
		{"lien", `<a href="https://exemple.fr/x">a</a>`, []string{`href="https://exemple.fr/x"`}},
		{"tableau", `<table border="1" cellpadding="3" style="width: 90%; table-layout: fixed; border-collapse: collapse;"><tbody><tr><td>a</td><th>b</th></tr></tbody></table>`,
			[]string{`border="1"`, `cellpadding="3"`, "width: 90%", "table-layout: fixed", "border-collapse: collapse", "<td>a</td>", "<th>b</th>"}},
		{"sens", `<div dir="rtl">a</div>`, []string{`<div dir="rtl">a</div>`}},
	} {
		out := sanitize(policySend, c.in)
		for _, k := range c.keep {
			if !strings.Contains(out, k) {
				t.Errorf("%s : %q perdu dans %s", c.name, k, out)
			}
		}
	}
	// What is not formatting goes, wherever the editor's markup lets it in. (A remote image stays:
	// what is sent is the author's choice, and reading is what keeps it out.)
	out := sanitize(policySend, `<font face="x" onmouseover="alert(1)" style="font-family: x">a</font>`+
		`<a href="javascript:alert(1)">b</a><div style="text-align: center; behavior: url(x.htc)">c</div>`)
	for _, gone := range []string{"onmouseover", "javascript:", "behavior", "x.htc"} {
		if strings.Contains(out, gone) {
			t.Errorf("reste %s : %s", gone, out)
		}
	}
}

// The writing direction is offered as Classic offers it, when the account asks for it
// (zimbraPrefShowComposeDirection); the demo does. The other tools of the third phase are always
// there: the link box, with its two fields outside the form's data, and « Coller en texte ».
func TestComposerBarDirection(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/nouveau", map[string]string{"HX-Request": "true"})
	for _, want := range []string{`data-sens="ltr"`, `data-sens="rtl"`, `data-action="coller-texte" aria-pressed="false"`,
		`<input id="r-lien-adresse" type="text"`, `<input id="r-lien-texte" type="text"`, `aria-controls="r-lien"`} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	if regexp.MustCompile(`<input id="r-lien-[a-z]+"[^>]* name=`).MatchString(body) {
		t.Error("les champs de la boîte de lien partiraient avec le message")
	}
	s, err := New(demo.New(time.Now()), "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := s.tpl.For(french).ExecuteTemplate(&out, "redaction-outils", ComposeView{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "data-sens") {
		t.Error("sens d'écriture offert sans la préférence du compte")
	}
}

// The HTML source comes back to the editor cleaned as a reopened draft: styles and the composer's
// signature mark stay, scripts, handlers, other classes and remote images go. The images of the
// draft travel as cid: placeholders, which stay.
func TestSourceComesBackCleaned(t *testing.T) {
	_, h := serverAccount(t)
	res, body := sendForm(t, h, "/ng/redaction/format", url.Values{"vers": {"source"}, "corps": {
		`<p onclick="x()" style="color: #c00">rouge</p><script>alert(1)</script><img src="cid:zcs-ng-src-1" alt="">` +
			`<img src="https://pixel.exemple/x.gif"><p style="background:url(/ng/d/2/m/3)">fond</p>` +
			`<table border="1"><tr><td>a</td></tr></table><div class="signature">Alice</div><div class="autre">b</div>`}})
	var out map[string]string
	if res.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &out) != nil {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	got := out["html"]
	for _, keep := range []string{"color: #c00", `src="cid:zcs-ng-src-1"`, `<div class="signature">Alice</div>`, `<table border="1">`, "<td>a</td>"} {
		if !strings.Contains(got, keep) {
			t.Errorf("perdu %s : %s", keep, got)
		}
	}
	for _, gone := range []string{"onclick", "<script", "alert", "pixel.exemple", "url(", `class="autre"`} {
		if strings.Contains(got, gone) {
			t.Errorf("reste %s : %s", gone, got)
		}
	}
}
