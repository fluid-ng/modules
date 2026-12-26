// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/json"
	"html"
	"os"
	"testing"

	"github.com/fluid-ng/modules/front/internal/lecture"
)

// LinkCase is a link and the verdict both the reading pane and the gateway's text must give of it
// (internal/modeltext reads the same table).
type LinkCase struct {
	Name, Text, Href, Verdict string // Verdict: "misleading", "mail_other", "deceptive", or "" for none
}

func linkCases(t *testing.T, path string) []LinkCase {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cases []LinkCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 20 {
		t.Fatalf("%d cases: the table is not read", len(cases))
	}
	return cases
}

// The pane marks a link exactly when the table says it leads elsewhere than it shows.
func TestPaneMarksTheLinksOfTheSharedTable(t *testing.T) {
	for _, c := range linkCases(t, "testdata/liens.json") {
		t.Run(c.Name, func(t *testing.T) {
			got := lecture.MarkedLinks(`<p><a href="` + html.EscapeString(c.Href) + `">` + html.EscapeString(c.Text) + `</a></p>`)
			if want := map[bool]int{true: 1, false: 0}[c.Verdict != ""]; got != want {
				t.Fatalf("%d marks, want %d (%s)", got, want, c.Verdict)
			}
		})
	}
}
