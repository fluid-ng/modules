// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"slices"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// An event's labels are its item's: each date of the search carries them, the record reads them on
// GetMsg's message, and they are set on the item, so on the whole series.
func TestEventTags(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "GetTag": fixed(tags),
		"Search": fixed(map[string]any{"appt": []any{
			map[string]any{"id": "500", "invId": "500-499", "l": "10", "name": "Point", "dur": 3600000, "recur": true, "tn": "Finance",
				"inst": []any{map[string]any{"s": 1793865600000, "ridZ": "20261105T090000Z"}, map[string]any{"s": 1794470400000, "ridZ": "20261112T090000Z"}}},
			map[string]any{"id": "501", "invId": "501-500", "l": "10", "name": "Sans", "dur": 3600000, "inst": []any{map[string]any{"s": 1793865600000}}},
		}}),
		"GetMsg": fixed(map[string]any{"m": []any{map[string]any{"id": "500-499", "tn": "Planning",
			"inv": []any{map[string]any{"comp": []any{map[string]any{"name": "Point", "s": map[string]any{"d": "20261105T100000", "tz": "Europe/Paris"},
				"e": map[string]any{"d": "20261105T110000", "tz": "Europe/Paris"}}}}}}}}),
		"ItemAction": fixed(map[string]any{})})
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	l, err := s.Events(ctxSession, []mail.Folder{{ID: "10", Color: "cyan", RGB: "#14b8a6"}}, start, start.AddDate(0, 0, 30))
	if err != nil {
		t.Fatal(err)
	}
	// Each date carries its calendar's color, the free one too.
	for _, e := range l {
		if e.Color != "cyan" || e.RGB != "#14b8a6" {
			t.Errorf("couleur de l'agenda : %+v", e)
		}
	}
	finance := []mail.Tag{{Name: "Finance", Color: "orange"}}
	if len(l) != 3 || !slices.Equal(l[0].Tags, finance) || !slices.Equal(l[1].Tags, finance) || l[2].Tags != nil {
		t.Errorf("dates : %+v", l)
	}
	if n := len(slices.DeleteFunc(f.names(), func(n string) bool { return n != "GetTag" })); n != 1 {
		t.Errorf("GetTag : %d", n)
	}
	e, err := s.Event(ctxSession, "500-499", "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(e.Tags, []mail.Tag{{Name: "Planning", Color: "bleu", RGB: "#3366ff"}}) {
		t.Errorf("fiche : %+v", e.Tags)
	}
	if err := s.TagEvent(ctxSession, "abc-1:500-499", "Finance", true); err != nil {
		t.Fatal(err)
	}
	if a := f.last("ItemAction").Body["action"].(map[string]any); a["id"] != "abc-1:500" || a["op"] != "tag" || a["tn"] != "Finance" {
		t.Errorf("poser : %v", a)
	}
	if err := s.TagEvent(ctxSession, "500-499", "Finance", false); err != nil {
		t.Fatal(err)
	}
	if a := f.last("ItemAction").Body["action"].(map[string]any); a["id"] != "500" || a["op"] != "!tag" {
		t.Errorf("retirer : %v", a)
	}
}
