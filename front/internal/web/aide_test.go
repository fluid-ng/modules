// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Every key the interface answers to is in the help: a help that lags is worse than none.
func TestHelpListsEveryKey(t *testing.T) {
	var listed []string
	for _, g := range helpGroups {
		for _, r := range g.Rows {
			for _, k := range r.Keys {
				listed = append(listed, k.Text)
			}
		}
	}
	files, err := filepath.Glob("templates/*.html")
	if err != nil || len(files) == 0 {
		t.Fatalf("gabarits : %v", err)
	}
	found := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`data-touche="([^"]+)"`).FindAllStringSubmatch(string(b), -1) {
			found++
			if !slices.Contains(listed, strings.ToUpper(m[1])) {
				t.Errorf("%s : la touche %q manque dans l'aide", filepath.Base(f), m[1])
			}
		}
	}
	if found == 0 {
		t.Fatal("aucune touche trouvée : le test ne prouverait rien")
	}
}

func TestPaletteFindsHelp(t *testing.T) {
	h := server(t)
	for _, q := range []string{"aide", "raccourcis"} {
		if _, body := get(t, h, "/ng/palette?q="+q, nil); !strings.Contains(body, `href="/ng/reglages/aide"`) {
			t.Errorf("%s : l'aide n'est pas proposée", q)
		}
	}
}

// The help speaks the language of the page, its keys and its criteria with it.
func TestHelpInEnglish(t *testing.T) {
	noOtherwise(t)
	h := server(t)
	_, body := get(t, h, "/ng/reglages/aide", map[string]string{"Accept-Language": "en"})
	for _, want := range []string{"Open this help", "<kbd>Esc</kbd>", `<span class="discret">then</span>`, "<code>from:</code>", "is:unread", "after:2026-11-12"} {
		if !strings.Contains(body, want) {
			t.Errorf("en anglais, %q manque", want)
		}
	}
	for _, not := range []string{"Ouvrir cette aide", "<kbd>Échap</kbd>", "<code>de:</code>", "est:nonlu"} {
		if strings.Contains(body, not) {
			t.Errorf("en anglais, %q reste", not)
		}
	}
}

func TestHelpInFrench(t *testing.T) {
	h := server(t)
	_, body := get(t, h, "/ng/reglages/aide", map[string]string{"Accept-Language": "fr"})
	for _, want := range []string{"Ouvrir cette aide", "<kbd>Échap</kbd>", `<span class="discret">puis</span>`, "<code>de:</code>", "est:nonlu"} {
		if !strings.Contains(body, want) {
			t.Errorf("en français, %q manque", want)
		}
	}
}
