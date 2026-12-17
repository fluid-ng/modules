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
			listed = append(listed, r.Keys...)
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
