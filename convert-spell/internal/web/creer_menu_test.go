// SPDX-License-Identifier: AGPL-3.0-or-later
package web

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
)

var createLine = regexp.MustCompile(`<button type="button" role="menuitem" tabindex="-1" data-action="fichiers-document"(?: data-dialogue="[^"]+")? data-genre="([a-z]+)" data-id="16"><span class="ext ext-[A-Z]+" aria-hidden="true">[A-Z]+</span><span class="creer-nom">([^<]+)</span><span class="creer-ext">([^<]+)</span></button>`)

// « Nouveau » in Files: one button that opens a menu, a line by kind of file with its badge, its name
// and its extension; the office ones only where Document Server is set up for the front.
func TestCreateMenu(t *testing.T) {
	h := serverEditing(t, demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), true)
	_, page := get(t, h, "/ng/fichiers/d/16", nil)
	if !strings.Contains(page, `<button class="btn btn-leger creer-bouton" type="button" data-action="fichiers-creer" aria-haspopup="menu" aria-expanded="false" aria-controls="menu-creer">`) ||
		!strings.Contains(page, `<div class="creer-liste" id="menu-creer" role="menu" aria-label="Créer un fichier" hidden>`) || strings.Contains(page, "Diapos") || strings.Contains(page, "+ Document") {
		t.Fatalf("bouton et menu : %.600s", page[max(0, strings.Index(page, "creer-menu")):])
	}
	var got []string
	for _, m := range createLine.FindAllStringSubmatch(page, -1) {
		got = append(got, m[1]+" "+m[2]+" "+m[3])
	}
	if want := "document Document .docx|spreadsheet Tableur .xlsx|presentation Présentation .pptx|texte Texte .txt|markdown Markdown .md"; strings.Join(got, "|") != want {
		t.Errorf("lignes : %q", got)
	}
	_, page = get(t, serverEditing(t, demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), false), "/ng/fichiers/d/16", nil)
	got = got[:0]
	for _, m := range createLine.FindAllStringSubmatch(page, -1) {
		got = append(got, m[1])
	}
	if strings.Join(got, " ") != "texte markdown" {
		t.Errorf("sans Document Server : %q", got)
	}
}
