// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// A list, a select that shows several rows (size="8", or multiple), is as high as its rows: the height fixed for the select of one line (36 px,
// for the fields of the forms) must not reach it, or the list of the rights of the server shows a line and a half of its 437 rights.
var listSelect = regexp.MustCompile(`<select[^>]*?(\bmultiple\b|\bsize="([2-9]|[1-9][0-9]+)")`)

// listRule says whether the sheet gives the lists a height of their own: a rule on select[size] or select[multiple] with a height that is not a
// fixed one.
func listRule(css string) bool {
	src := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(css, "")
	for _, m := range regexp.MustCompile(`([^{}]*)\{([^{}]*)\}`).FindAllStringSubmatch(src, -1) {
		if !strings.Contains(m[1], "select[size]") && !strings.Contains(m[1], "select[multiple]") {
			continue
		}
		for _, decl := range strings.Split(m[2], ";") {
			if prop, v, ok := strings.Cut(decl, ":"); ok && strings.TrimSpace(prop) == "height" && strings.TrimSpace(v) == "auto" {
				return true
			}
		}
	}
	return false
}

func TestListsShowTheirRows(t *testing.T) {
	css, err := staticFS.ReadFile("static/console.css")
	if err != nil {
		t.Fatal(err)
	}
	if !listRule(string(css)) {
		t.Error("console.css : la hauteur d'un select d'une ligne passe sur celle d'une liste (select size ou multiple)")
	}
	lists := 0
	err = fs.WalkDir(templatesFS, "templates", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := templatesFS.ReadFile(name)
		if err != nil {
			return err
		}
		lists += len(listSelect.FindAllString(string(b), -1))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The scan reads the templates: the list of the rights is one.
	if lists == 0 {
		t.Error("aucune liste (select size) lue dans les gabarits : le gabarit des droits en a une")
	}
	if !listRule(`select[size]:not([size="1"]), select[multiple] { height: auto }`) || listRule(`select { height: 36px }`) || listRule(`select[size] { height: 36px }`) {
		t.Error("listRule ne reconnaît pas ce qu'elle doit")
	}
}
