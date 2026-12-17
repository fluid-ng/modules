// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// createdAt creates a file from the sidebar dialog and returns where the browser is sent.
func createdAt(t *testing.T, h http.Handler, kind, name string) string {
	t.Helper()
	res, body := sendForm(t, h, "/ng/fichiers/d/16/creer?genre="+kind, url.Values{"nom": {name}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("création %s : %d %s", kind, res.StatusCode, body)
	}
	return res.Header.Get("Location")
}

func TestTextFilesAreCreatedAndWritten(t *testing.T) {
	_, h := serverAccount(t)
	if _, body := get(t, h, "/ng/fichiers/d/16", nil); !strings.Contains(body, `data-genre="texte"`) || !strings.Contains(body, `data-genre="markdown"`) {
		t.Fatal("the sidebar offers plain text and Markdown")
	}

	editor := createdAt(t, h, "markdown", "Idées.md")
	if !strings.HasSuffix(editor, "/texte") {
		t.Fatalf("a new text file opens in the editor: %q", editor)
	}
	file := strings.TrimSuffix(editor, "/texte")
	_, body := get(t, h, editor, nil)
	for _, expected := range []string{"<h2 class=\"editeur-texte-nom\" title=\"Idées.md\">Idées.md</h2>", "\n# Idées\n</textarea>", `name="ver" value="1"`, `name="csrf"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent from the editor", expected)
		}
	}
	if strings.Contains(body, `name="fins"`) {
		t.Error("a new file ends its lines Unix-style")
	}

	res, body := sendForm(t, h, editor, url.Values{"texte": {"# Idées\r\n\r\nUne ligne\r\n"}, "ver": {"1"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(res.Header.Get("HX-Trigger"), "version 2") || !strings.Contains(body, `name="ver" value="2"`) {
		t.Fatalf("save: %d %v", res.StatusCode, res.Header)
	}
	if _, read := get(t, h, file+"/contenu?telecharger=1", nil); read != "# Idées\n\nUne ligne\n" {
		t.Errorf("stored: %q", read)
	}

	// Saved in between by someone else: nothing is written, the typed text stays.
	res, body = sendForm(t, h, editor, url.Values{"texte": {"tardif"}, "ver": {"1"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "version 2 entre-temps") || !strings.Contains(body, "\ntardif</textarea>") ||
		!strings.Contains(body, `name="ver" value="2"`) || !strings.Contains(body, `data-modifie="1"`) {
		t.Fatalf("conflict: %d", res.StatusCode)
	}
	if _, read := get(t, h, file+"/contenu?telecharger=1", nil); read != "# Idées\n\nUne ligne\n" {
		t.Errorf("a conflict writes nothing: %q", read)
	}

	editor = createdAt(t, h, "texte", "Liste.TXT")
	if _, body = get(t, h, "/ng/fichiers/d/16", nil); !strings.Contains(body, "Liste.txt") || strings.Contains(body, "TXT.txt") {
		t.Error("the extension is added once")
	}
	if _, read := get(t, h, strings.TrimSuffix(editor, "/texte")+"/contenu?telecharger=1", nil); read != "" {
		t.Errorf("a new text file is empty: %q", read)
	}
}

func TestTextEditorKeepsWindowsLineEnds(t *testing.T) {
	_, h := serverAccount(t)
	res, body := uploadTest(t, h, "/ng/fichiers/d/16/deposer", "a\r\nb\r\n", headerFileName, "dos.txt")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	id := between(body, `"id":"`, `"`)
	editor := "/ng/fichiers/d/16/f/" + id + "/texte"
	if _, body = get(t, h, editor, nil); !strings.Contains(body, `name="fins" value="crlf"`) || !strings.Contains(body, "\na\nb\n</textarea>") {
		t.Fatal("CRLF is shown as plain lines, and remembered")
	}
	sendForm(t, h, editor, url.Values{"texte": {"a\r\nb\r\nc\r\n"}, "ver": {"1"}, "fins": {"crlf"}})
	if _, read := get(t, h, "/ng/fichiers/d/16/f/"+id+"/contenu?telecharger=1", nil); read != "a\r\nb\r\nc\r\n" {
		t.Errorf("stored: %q", read)
	}
}

func TestTextEditorRefusals(t *testing.T) {
	_, h := serverAccount(t)
	if res, _ := get(t, h, "/ng/fichiers/d/16/f/f3/texte", nil); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("an Office document: %d", res.StatusCode)
	}
	_, body := uploadTest(t, h, "/ng/fichiers/d/16/deposer", "caf\xe9\n", headerFileName, "latin.txt")
	latin := "/ng/fichiers/d/16/f/" + between(body, `"id":"`, `"`) + "/texte"
	if res, body := get(t, h, latin, nil); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "UTF-8") {
		t.Errorf("not UTF-8: %d", res.StatusCode)
	}
	if res, _ := sendForm(t, h, latin, url.Values{"texte": {"x"}, "ver": {"1"}}); res.StatusCode != http.StatusOK {
		t.Errorf("writing UTF-8 over it is allowed: %d", res.StatusCode)
	}
	if res, _ := sendForm(t, h, "/ng/fichiers/d/16/f/f1/texte", url.Values{"texte": {strings.Repeat("x", maxTextEdit+1)}, "ver": {"3"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("too long: %d", res.StatusCode)
	}
	if res, _ := sendForm(t, h, "/ng/fichiers/d/280/f/f1/texte", url.Values{"texte": {"x"}, "ver": {"3"}}); res.StatusCode != http.StatusNotFound {
		t.Errorf("a folder the file is not in: %d", res.StatusCode)
	}
	sendForm(t, h, "/ng/fichiers/d/16/f/f1/action", url.Values{"op": {"trash"}})
	if res, _ := get(t, h, "/ng/fichiers/d/3/f/f1/texte", nil); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("in the trash: %d", res.StatusCode)
	}
}

func TestTextFileCardOffersTheTextEditor(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/fichiers/d/16/f/f1?tri=date", nil)
	if !strings.Contains(body, `href="/ng/fichiers/d/16/f/f1/texte?tri=date"`) || strings.Contains(body, "/f/f1/editer") {
		t.Error("plain text goes to the text editor, not the document editor")
	}
	if id := openFileID("/ng/fichiers/d/16/f/f1/texte"); id != "f1" {
		t.Errorf("open file in the editor: %q", id)
	}
	if id := openFileID("/ng/fichiers/d/16/f/f1"); id != "f1" {
		t.Errorf("open file: %q", id)
	}
}

func between(s, start, end string) string {
	_, after, _ := strings.Cut(s, start)
	v, _, _ := strings.Cut(after, end)
	return v
}

func TestRenderMarkdown(t *testing.T) {
	src := "# Titre\n\n<script>alert(1)</script>\n\n<img src=x onerror=alert(1)>\n\n<style>body{display:none}</style>\n\n" +
		"[piège](javascript:alert(1)) [relatif](autre.md) [site](https://exemple.fr/a?b=1)\n\n" +
		"![logo](https://traceur.example/p.png) ![](https://traceur.example/q.png)\n\n" +
		"| a | b |\n|:--|--:|\n| 1 | 2 |\n\n- [x] fait\n- [ ] à faire\n\n~~barré~~ www.exemple.fr\n\n```\ncode <b>\n```\n"
	got := string(renderMarkdown(french, []byte(src)))
	for _, expected := range []string{"<h1>Titre</h1>", `<a href="https://exemple.fr/a?b=1" rel="noreferrer noopener" target="_blank">site</a>`,
		`<a href="https://traceur.example/p.png" rel="noreferrer noopener" target="_blank">logo</a>`, `target="_blank">image</a>`,
		`<th align="left">a</th>`, `<td align="right">2</td>`, `<input checked="" disabled="" type="checkbox"`, "<del>barré</del>",
		`<a href="http://www.exemple.fr"`, "<pre><code>code &lt;b&gt;\n</code></pre>"} {
		if !strings.Contains(got, expected) {
			t.Errorf("%q absent:\n%s", expected, got)
		}
	}
	for _, forbidden := range []string{"<script", "alert(1)</", "onerror", "<img", "<style", "javascript:", "autre.md\"", "display:none"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("%q must not get through:\n%s", forbidden, got)
		}
	}
}

func TestTextFilePagesShowTheirContent(t *testing.T) {
	_, h := serverAccount(t)
	open := func(name, content string) string {
		t.Helper()
		_, body := uploadTest(t, h, "/ng/fichiers/d/16/deposer", content, headerFileName, url.PathEscape(name))
		_, page := get(t, h, "/ng/fichiers/d/16/f/"+between(body, `"id":"`, `"`), map[string]string{"HX-Request": "true", "HX-Target": "lecture"})
		return page
	}
	if page := open("lisez.md", "# Bonjour\n\n*Important*\n"); !strings.Contains(page, `<div class="apercu-md"><h1>Bonjour</h1>`) || !strings.Contains(page, "<em>Important</em>") {
		t.Errorf("Markdown is shown rendered:\n%s", page)
	}
	if page := open("note.txt", "a <b> c\n"); !strings.Contains(page, `<pre class="apercu-texte">a &lt;b&gt; c`) {
		t.Errorf("plain text is shown as it is:\n%s", page)
	}
	if page := open("vide.txt", ""); !strings.Contains(page, "Ce fichier est vide.") {
		t.Error("an empty file says so")
	}
	if page := open("latin.txt", "caf\xe9\n"); strings.Contains(page, "apercu-texte") {
		t.Error("nothing is shown of a file that is not UTF-8")
	}
	page := open("long.txt", strings.Repeat("é", maxTextPreview)) // twice the bound, in bytes
	if shown := between(page, `<pre class="apercu-texte">`, "</pre>"); !strings.Contains(page, "Seuls les 256 premiers Ko") || shown != strings.Repeat("é", maxTextPreview/2) {
		t.Errorf("a long file shows its beginning only, whole characters: %d bytes", len(shown))
	}
	if page := open("coupe.txt", "a"+strings.Repeat("é", maxTextPreview/2)); between(page, `<pre class="apercu-texte">`, "</pre>") != "a"+strings.Repeat("é", maxTextPreview/2-1) {
		t.Error("a cut inside a character drops that character")
	}
}

// A Markdown file shows its misleading links as a mail does; an honest one stays as rendered.
func TestMarkdownMarksMisleadingLinks(t *testing.T) {
	got := string(renderMarkdown(french, []byte("[www.banque.fr](https://verification-compte.net/x) et [www.exemple.fr](https://www.exemple.fr/)\n")))
	if !strings.Contains(got, `data-ailleurs="verification-compte.net"`) || !strings.Contains(got, `title="Ce lien mène à verification-compte.net, pas à banque.fr."`) ||
		strings.Count(got, "data-ailleurs") != 1 {
		t.Errorf("%s", got)
	}
	plain := "[www.exemple.fr](https://www.exemple.fr/)\n"
	var b bytes.Buffer
	if err := markdown.Convert([]byte(plain), &b); err != nil {
		t.Fatal(err)
	}
	if got := string(renderMarkdown(french, []byte(plain))); got != string(policyMarkdown.SanitizeBytes(b.Bytes())) {
		t.Errorf("rendered again: %s", got)
	}
}
