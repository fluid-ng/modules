// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The importance of a message is offered to the composer: the core has no switch of the class of service for it.
func TestTheComposerOffersTheImportance(t *testing.T) {
	s, _, ctx := loggedIn(t)
	info, err := s.Info(ctx)
	if err != nil || !info.Priority {
		t.Errorf("Info.Priority = %v, %v", info.Priority, err)
	}
}

// An opened message says its importance from its headers: X-Priority when it can be read, else Importance; the two disagreeing,
// X-Priority wins; no field, or one that cannot be read, is normal.
func TestAnOpenedMessageSaysItsImportance(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	for i, c := range []struct {
		priority, importance string
		want                 mail.Importance
	}{
		{" 1 (Highest)", "", mail.ImportanceHigh},
		{"2", "", mail.ImportanceHigh},
		{"3 (Normal)", "high", mail.ImportanceNormal}, // X-Priority is read, and says normal
		{" 5 (Lowest)", "", mail.ImportanceLow},
		{"4", "", mail.ImportanceLow},
		{"", " High", mail.ImportanceHigh},
		{"", "LOW ", mail.ImportanceLow},
		{"", "normal", mail.ImportanceNormal},
		{"1", " low", mail.ImportanceHigh}, // they disagree: X-Priority wins
		{"5", "high", mail.ImportanceLow},
		{"urgent", "high", mail.ImportanceHigh}, // X-Priority cannot be read: Importance
		{"10", "", mail.ImportanceNormal},       // not a digit from 1 to 5
		{"", "", mail.ImportanceNormal},
	} {
		id := "mi" + string(rune('a'+i))
		e := email(id, "ti"+id, "u-inbox", "2026-12-07T10:00:00Z")
		var hs []map[string]any
		if c.priority != "" {
			hs = append(hs, map[string]any{"name": "X-Priority", "value": c.priority})
		}
		if c.importance != "" {
			hs = append(hs, map[string]any{"name": "importance", "value": c.importance}) // the name's case is not read either
		}
		e["headers"] = hs
		f.Emails = append(f.Emails, e)
		m, err := s.Message(ctx, id)
		if err != nil {
			t.Fatalf("%q %q: %v", c.priority, c.importance, err)
		}
		if m.Importance != c.want {
			t.Errorf("X-Priority %q, Importance %q: %q, want %q", c.priority, c.importance, m.Importance, c.want)
		}
	}
}

// A draft written with an importance, opened again, says it: what Save writes as headers, the core gives back in "headers".
func TestADraftKeepsItsImportanceWhenOpenedAgain(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	for _, want := range []mail.Importance{mail.ImportanceHigh, mail.ImportanceLow, mail.ImportanceNormal} {
		id, err := s.Save(ctx, &mail.Compose{To: []mail.Address{{Email: "bob@example.org"}}, Subject: "S", Text: "T", Plain: true, Importance: want})
		if err != nil {
			t.Fatal(err)
		}
		e := f.email(id)
		var hs []map[string]any
		for _, k := range []string{"header:X-Priority", "header:Importance"} {
			if v, ok := e[k].(string); ok {
				hs = append(hs, map[string]any{"name": k[len("header:"):], "value": v})
			}
		}
		if want == mail.ImportanceNormal && len(hs) != 0 {
			t.Errorf("a normal message writes %v, want no header", hs)
		}
		e["headers"] = hs // the core gives the fields back as it was given them
		m, err := s.Message(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if m.Importance != want {
			t.Errorf("a draft written %q opens as %q", want, m.Importance)
		}
	}
}
