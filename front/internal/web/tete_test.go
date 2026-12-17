// SPDX-License-Identifier: AGPL-3.0-or-later
package web

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A new page is drawn in the theme chosen in this browser from the start. front.js, deferred, set
// it once the page was drawn: going from Courrier to Agenda showed the new page in the system's
// theme for as long as the scripts took to come. Now the server writes the theme it was told (the
// front_theme cookie) on the root and in the color-scheme meta, by which the browser paints the
// background before the style sheet comes; and tete.js, in the head, without defer, before the
// style sheet, puts on the root what this browser keeps: the theme, the density, the folded
// sections.

const (
	headScript = `<script src="/ng/static/tete.js"></script>`
	styleSheet = `<link rel="stylesheet" href="/ng/static/front.css">`
)

func headOf(page string) string {
	start, end := strings.Index(page, "<head>"), strings.Index(page, "</head>")
	if start < 0 || end < start {
		return ""
	}
	return page[start:end]
}

type pageCase struct {
	name string
	h    http.Handler
	url  string
	code int
}

func interfacePages(t *testing.T) (modules, others []pageCase) {
	h := server(t)
	hs, _ := serverSession(t)
	modules = []pageCase{
		{"courrier", h, "/ng/d/2", http.StatusOK},
		{"agenda", h, "/ng/agenda", http.StatusOK},
		{"contacts", h, "/ng/contacts/c/" + mail.AddressBookContacts, http.StatusOK},
		{"fichiers", h, "/ng/fichiers/d/" + mail.FolderFiles, http.StatusOK},
		{"tâches", h, "/ng/taches/l/" + mail.TaskList, http.StatusOK},
		{"réglages", h, "/ng/reglages/general", http.StatusOK},
	}
	others = []pageCase{
		{"erreur", h, "/ng/d/2/m/999", http.StatusNotFound},
		{"connexion", hs, "/ng/connexion", http.StatusOK},
	}
	return modules, others
}

func TestHeadSetsTheLookBeforeTheFirstPaint(t *testing.T) {
	modules, others := interfacePages(t)
	for _, c := range append(modules, others...) {
		res, page := get(t, c.h, c.url, nil)
		if res.StatusCode != c.code {
			t.Errorf("%s (%s) : code %d", c.name, c.url, res.StatusCode)
			continue
		}
		head := headOf(page)
		meta, script, sheet := strings.Index(head, `<meta name="color-scheme" content="light dark">`), strings.Index(head, headScript), strings.Index(head, styleSheet)
		deferred := strings.Index(head, " defer></script>")
		switch {
		case meta < 0 || script < 0 || sheet < 0:
			t.Errorf("%s : il manque à l'en-tête la meta color-scheme (%d), tete.js (%d) ou la feuille de style (%d)", c.name, meta, script, sheet)
		case strings.Count(head, "/static/tete.js") != 1:
			t.Errorf("%s : tete.js doit être chargé une fois, sans defer ni async", c.name)
		case meta > script:
			t.Errorf("%s : la meta color-scheme doit précéder tete.js, qui la règle sur le thème choisi", c.name)
		case script > sheet:
			t.Errorf("%s : tete.js doit précéder la feuille de style", c.name)
		case deferred >= 0 && deferred < script:
			t.Errorf("%s : tete.js doit passer avant les scripts différés", c.name)
		case strings.Contains(page, "<html lang=\"fr\" data-theme"):
			t.Errorf("%s : sans thème choisi, la page suit le système", c.name)
		}
	}
	h := server(t)
	res, body := get(t, h, "/ng/static/tete.js", nil)
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/javascript") || !strings.Contains(body, "dataset.theme") {
		t.Errorf("/ng/static/tete.js : code %d, type %q", res.StatusCode, res.Header.Get("Content-Type"))
	}
}

// The theme chosen in this browser, told by the cookie, is in the page as served: on the root, and
// in the color-scheme meta. Anything else than dark or light is not a theme.
func TestPageServedInTheChosenTheme(t *testing.T) {
	modules, _ := interfacePages(t)
	for _, c := range modules {
		for value, theme := range map[string]string{"dark": "dark", "light": "light", `dark" onload="x`: "", "sombre": "", "": ""} {
			res, page := get(t, c.h, c.url, map[string]string{"Cookie": "front_theme=" + value})
			if res.StatusCode != c.code {
				t.Errorf("%s, cookie %q : code %d", c.name, value, res.StatusCode)
				continue
			}
			root, scheme := `<html lang="fr">`, `<meta name="color-scheme" content="light dark">`
			if theme != "" {
				root, scheme = `<html lang="fr" data-theme="`+theme+`">`, `<meta name="color-scheme" content="`+theme+`">`
			}
			if !strings.HasPrefix(page, "<!doctype html>\n"+root+"\n<head>") || !strings.Contains(headOf(page), scheme) {
				t.Errorf("%s, cookie %q : attendus %s et %s :\n%.400s", c.name, value, root, scheme, page)
			}
		}
	}
}

// Every page that loads front.js loads tete.js before it, after the color-scheme meta that
// tete.js sets: a new page is drawn in the chosen theme from the start, whatever the template.
func TestEveryInterfacePageLoadsTete(t *testing.T) {
	files, err := filepath.Glob("templates/*.html")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	define := regexp.MustCompile(`\{\{define "([^"]+)"\}\}<!doctype html>`)
	pages := 0
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range define.FindAllStringSubmatchIndex(string(src), -1) {
			name, head := string(src[m[2]:m[3]]), headOf(string(src[m[1]:]))
			if !strings.Contains(head, `/static/front.js`) {
				continue
			}
			pages++
			meta, script := strings.Index(head, `<meta name="color-scheme" content="`), strings.Index(head, `<script src="{{p "/static/tete.js"}}"></script>`)
			if meta < 0 || script < meta || script > strings.Index(head, `rel="stylesheet"`) {
				t.Errorf("%s (%s) : l'en-tête doit avoir la meta color-scheme, puis tete.js, puis la feuille de style", name, f)
			}
		}
	}
	if pages < 4 {
		t.Errorf("%d gabarits de page avec front.js, 4 attendus au moins (debut, erreur, reglages-haut, connexion)", pages)
	}
}

// tete.js reads what the interface writes: the same keys, the same values. And front.js keeps the
// server told: the cookie follows the choice, wherever it is made.
func TestTeteReadsWhatTheInterfaceWrites(t *testing.T) {
	read := func(f string) string {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	tete, front, page := read("static/tete.js"), read("static/front.js"), read("templates/page.html")
	for _, c := range []struct{ reads, writer, writes string }{
		{`localStorage.getItem('front.theme')`, front, `localStorage.setItem('front.theme', root.dataset.theme)`},
		{`t === 'dark' || t === 'light'`, page, `value="light" data-reglage="theme"`},
		{`t === 'dark' || t === 'light'`, page, `value="dark" data-reglage="theme"`},
		{`localStorage.getItem('front.densite') === 'compacte'`, page, `value="compacte" data-reglage="densite"`},
		{`localStorage.getItem('front.replie')`, front, `localStorage.setItem('front.replie', root.dataset.replie)`},
	} {
		if !strings.Contains(tete, c.reads) || !strings.Contains(c.writer, c.writes) {
			t.Errorf("tete.js lit %s, l'interface doit écrire %s", c.reads, c.writes)
		}
	}
	// front.js no longer sets them: once the page is drawn, it would be late.
	for _, late := range []string{"root.dataset.theme = t", "root.dataset.densite = 'compacte'", "root.dataset.replie = folded"} {
		if strings.Contains(front, late) {
			t.Errorf("front.js pose encore %q au chargement : tete.js le fait avant le premier dessin", late)
		}
	}
	for _, told := range []string{
		"rememberTheme(t === 'dark' || t === 'light' ? t : '');", // at each page, the cookie in step with this browser
		"rememberTheme(root.dataset.theme);",                     // the toggle
		"if (attr === 'theme') rememberTheme(c.value);",          // Réglages, « Comme le système » included
		"'front_theme=; path=/; max-age=0; SameSite=Lax'",        // following the system: no cookie
	} {
		if !strings.Contains(front, told) {
			t.Errorf("front.js doit tenir le serveur au courant du thème : %s", told)
		}
	}
}
