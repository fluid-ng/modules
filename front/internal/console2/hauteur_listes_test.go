// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"regexp"
	"strings"
	"testing"
)

// A list (a select with several rows) is as high as its rows: where a template of the console has one, the sheet must not give it the height of a
// select of one line.
func TestListsShowTheirRows(t *testing.T) {
	css, err := staticFS.ReadFile("static/console.css")
	if err != nil {
		t.Fatal(err)
	}
	src := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(css), "")
	ruled := false
	for _, m := range regexp.MustCompile(`([^{}]*)\{([^{}]*)\}`).FindAllStringSubmatch(src, -1) {
		if strings.Contains(m[1], "select[size]") && strings.Contains(m[2], "height: auto") {
			ruled = true
		}
	}
	if !ruled {
		t.Error("console.css : la hauteur d'un select d'une ligne passe sur celle d'une liste (select size)")
	}
}
