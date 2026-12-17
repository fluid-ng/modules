// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"regexp"
	"strings"
	"testing"
)

// A page that loads the interface's script gives it first the words it says, and the module that reads them: the block
// of the language, then i18n.js, then front.js.
func TestPagesLoadTheirWordsBeforeTheScripts(t *testing.T) {
	entries, err := templatesFS.ReadDir("templates")
	if err != nil {
		t.Fatal(err)
	}
	front := regexp.MustCompile(`(?s)(.{0,400})<script src="\{\{p "/static/front.js"\}\}" defer></script>`)
	seen := 0
	for _, e := range entries {
		raw, err := templatesFS.ReadFile("templates/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range front.FindAllStringSubmatch(string(raw), -1) {
			seen++
			block := strings.Index(m[1], `<script type="application/json" id="i18n">{{i18nJS}}</script>`)
			module := strings.Index(m[1], `<script src="{{p "/static/i18n.js"}}" defer></script>`)
			if block < 0 || module < 0 || block > module {
				t.Errorf("%s : front.js sans les mots de la page et i18n.js avant lui : %.300s", e.Name(), m[1])
			}
		}
	}
	if seen < 4 {
		t.Errorf("%d pages chargent front.js, quatre attendues", seen)
	}
}

// The block is in the page that is sent whole, in the language of the page. A fragment htmx brings has none: it uses the
// page's, which is why a change of language must reload the whole page.
func TestPageGivesItsWordsToTheScripts(t *testing.T) {
	noOtherwise(t)
	h := server(t)
	for accept, want := range map[string]string{"en": `{"lang":"en","t":{}}`, "fr": `"Message archived.":"Message archivé."`} {
		_, body := getWhole(t, h, "/ng/reglages/general", map[string]string{"Accept-Language": accept})
		i := strings.Index(body, `<script type="application/json" id="i18n">`)
		if i < 0 || !strings.Contains(body[i:i+strings.Index(body[i:], "</script>")], want) {
			t.Errorf("%s : le bloc des mots est absent, d'une autre langue ou sans %q : %.200s", accept, want, body[max(i, 0):])
		}
		if accept == "en" && strings.Contains(body[i:], `"lang":"fr"`) {
			t.Errorf("en : un bloc français")
		}
	}
}
