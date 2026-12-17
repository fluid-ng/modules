// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Whether an event has guests comes with the search's summary (otherAtt), as Classic reads it, from
// the date when it says its own, else from the series: no event is read for it. Who organizes, too
// (isOrg).
func TestEventGuests(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "GetTag": fixed(map[string]any{}),
		"Search": fixed(map[string]any{"appt": []any{
			map[string]any{"id": "500", "invId": "500-499", "l": "10", "name": "Réunion", "dur": 3600000, "isOrg": true, "otherAtt": true,
				"inst": []any{map[string]any{"s": 1793865600000}}},
			map[string]any{"id": "501", "invId": "501-500", "l": "10", "name": "Invité", "dur": 3600000, "otherAtt": true, "ptst": "NE",
				"inst": []any{map[string]any{"s": 1793869200000}}},
			map[string]any{"id": "502", "invId": "502-501", "l": "10", "name": "Seul", "dur": 3600000, "isOrg": true,
				"inst": []any{map[string]any{"s": 1793872800000}}},
			map[string]any{"id": "503", "invId": "503-502", "l": "10", "name": "Série", "dur": 3600000, "isOrg": true, "otherAtt": true, "recur": true,
				"inst": []any{map[string]any{"s": 1793876400000, "ridZ": "20261105T120000Z"}, map[string]any{"s": 1794481200000, "ridZ": "20261112T120000Z", "otherAtt": false}}},
		}})})
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	l, err := s.Events(ctxSession, []mail.Folder{{ID: "10"}}, start, start.AddDate(0, 0, 30))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][2]bool{}
	for _, e := range l {
		got[e.Title+" "+e.Occurrence] = [2]bool{e.Guests, e.Organizer}
	}
	want := map[string][2]bool{"Réunion ": {true, true}, "Invité ": {true, false}, "Seul ": {false, true},
		"Série 20261105T120000Z": {true, true}, "Série 20261112T120000Z": {false, true}}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s : %v, attendu %v", k, got[k], w)
		}
	}
	for _, n := range f.names() {
		if n == "GetMsg" || n == "GetAppointment" {
			t.Errorf("%s demandé pour la grille", n)
		}
	}
}
