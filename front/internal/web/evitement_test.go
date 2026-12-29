// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The keyboard reaches a link to the content before anything else, and the content is the main region.
func TestEveryModulePageHasASkipLinkAndAMainRegion(t *testing.T) {
	_, h := serverAccount(t)
	for _, path := range []string{"/ng/", "/ng/agenda", "/ng/contacts/c/7", "/ng/taches/l/15"} {
		res, body := get(t, h, path, nil)
		if res.StatusCode != http.StatusOK {
			t.Errorf("%s: code %d", path, res.StatusCode)
			continue
		}
		bodyAt := strings.Index(body, "<body")
		skip := strings.Index(body, `<a class="evitement" href="#principal">`)
		anchor := strings.Index(body, `id="principal" role="main"`)
		if skip < 0 || anchor < 0 {
			t.Errorf("%s: skip link %d, main region %d", path, skip, anchor)
			continue
		}
		if first := strings.Index(body[bodyAt:], "<a "); bodyAt+first != skip {
			t.Errorf("%s: the skip link is not the first link of the page", path)
		}
	}
}

// Every page built on the shared header has somewhere for the skip link to land.
func TestEveryTemplateBuiltOnTheSharedHeaderHasAMainRegion(t *testing.T) {
	files, err := filepath.Glob("templates/*.html")
	if err != nil || len(files) == 0 {
		t.Fatalf("templates: %v, %d files", err, len(files))
	}
	seen := 0
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, block := range strings.Split(string(raw), "{{define ")[1:] {
			if !strings.Contains(strings.SplitN(block, "\n", 2)[0], `{{template "debut" .}}`) {
				continue
			}
			seen++
			if !strings.Contains(block, `id="principal"`) {
				t.Errorf("%s: %.40q has no id=\"principal\" for the skip link", f, block)
			}
		}
	}
	if seen < 6 {
		t.Errorf("only %d templates start from the shared header: the test no longer looks at them", seen)
	}
}
