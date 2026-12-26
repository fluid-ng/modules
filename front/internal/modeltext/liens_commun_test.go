// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"context"
	"encoding/json"
	"html"
	"os"
	"testing"

	"github.com/fluid-ng/modules/front/internal/lecture"
)

// One mail, one judgement: for each link of the table the reading pane's rule reads (internal/web),
// the gateway's text counts it as the table says, and the pane marks it exactly when the text does.
func TestTheGatewayAndThePaneJudgeTheSharedTableAlike(t *testing.T) {
	raw, err := os.ReadFile("../web/testdata/liens.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct{ Name, Text, Href, Verdict string }
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 20 {
		t.Fatalf("%d cases: the table is not read", len(cases))
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			body := `<p><a href="` + html.EscapeString(c.Href) + `">` + html.EscapeString(c.Text) + `</a></p>`
			r := Extract(context.Background(), Mail{HTML: body}, MaxChars)
			wantMismatch := c.Verdict == "misleading" || c.Verdict == "mail_other"
			if (r.Misleading > 0) != wantMismatch || (r.Deceptive > 0) != (c.Verdict == "deceptive") {
				t.Errorf("gateway: Misleading %d, Deceptive %d, for %q: %q", r.Misleading, r.Deceptive, c.Verdict, r.Text)
			}
			if marked := lecture.MarkedLinks(body) > 0; marked != (r.Misleading+r.Deceptive > 0) {
				t.Errorf("the pane marks %v, the gateway says %d and %d: %q", marked, r.Misleading, r.Deceptive, r.Text)
			}
		})
	}
}
