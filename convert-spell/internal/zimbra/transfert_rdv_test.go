// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// As Classic's ZmAppt.forward: the item, the date of the series when only it goes, and a message
// to the new recipients, titled as the event, carrying the note.
func TestForwardEvent(t *testing.T) {
	s, f := mountCalendar(t, map[string]map[string]any{"500-499": seriesClassic()})
	var asked []map[string]any
	f.responses["ForwardAppointment"] = func(body map[string]any) any { asked = append(asked, body); return map[string]any{} }
	to := []mail.Address{{Name: "Sarah Benali", Email: "sarah@exemple.test"}, {Email: "marc@exemple.test"}}
	if err := s.ForwardEvent(ctxSession, "500-499", "", to, "Pour info."); err != nil {
		t.Fatal(err)
	}
	if err := s.ForwardEvent(ctxSession, "500-499", "20261109T090000Z"+separatorOccurrence+"500-499", to[1:], ""); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 2 {
		t.Fatalf("%d demandes", len(asked))
	}
	m := asked[0]["m"].(map[string]any)
	e := m["e"].([]any)
	if asked[0]["id"] != "500-499" || asked[0]["exceptId"] != nil || len(e) != 2 || e[0].(map[string]any)["a"] != "sarah@exemple.test" || e[0].(map[string]any)["p"] != "Sarah Benali" ||
		e[0].(map[string]any)["t"] != "t" || e[1].(map[string]any)["p"] != nil || m["su"].(map[string]any)["_content"] != "Comité" {
		t.Errorf("série : %v", asked[0])
	}
	// The note, above the description, in a multipart: a single text/plain part, the server does
	// not see, and the invitation goes without its description.
	want := `[{"ct":"multipart/alternative","mp":[{"content":{"_content":"Pour info.\n\nOrdre du jour"},"ct":"text/plain"},` +
		`{"content":{"_content":"\u003chtml\u003e\u003cbody\u003ePour info.\u003cbr\u003e\u003cbr\u003eOrdre du jour\u003c/body\u003e\u003c/html\u003e"},"ct":"text/html"}]}]`
	if got := mustJSON(t, m["mp"]); got != want {
		t.Errorf("note :\n%s", got)
	}
	// Without a note, the description alone; a note to escape in HTML.
	if got := mustJSON(t, asked[1]["m"].(map[string]any)["mp"]); !strings.Contains(got, `"_content":"Ordre du jour"},"ct":"text/plain"`) {
		t.Errorf("sans note : %s", got)
	}
	if err := s.ForwardEvent(ctxSession, "500-499", "", to, "  R&D <urgent>\nmerci  "); err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(t, asked[2]["m"].(map[string]any)["mp"]); !strings.Contains(got, `R\u0026amp;D \u0026lt;urgent\u0026gt;\u003cbr\u003emerci\u003cbr\u003e\u003cbr\u003eOrdre du jour`) ||
		!strings.Contains(got, `"R\u0026D \u003curgent\u003e\nmerci\n\nOrdre du jour"`) {
		t.Errorf("échappement : %s", got)
	}
	if d := asked[1]["exceptId"]; d == nil || d.(map[string]any)["d"] != "20261109T090000Z" {
		t.Errorf("une date : %v", asked[1])
	}
}
