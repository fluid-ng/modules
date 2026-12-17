// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"strconv"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The busy days, as GetMiniCal gives them: the range in milliseconds, the calendars by their ids,
// each day as <date>20261114</date>, read as an object or as bare text; a calendar the server could
// not read is said apart (error) and leaves the others. No calendar, no call.
func TestBusyDays(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetMiniCal": fixed(map[string]any{
		"date":  []any{map[string]any{"_content": "20261114"}, "20261120", map[string]any{"_content": "n'importe"}},
		"error": []any{map[string]any{"id": "abc:10", "code": "service.PERM_DENIED"}}})})
	start := time.Date(2026, 10, 26, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	got, err := s.BusyDays(ctxSession, []mail.Folder{{ID: "10"}, {ID: "300"}}, start, end)
	if err != nil || len(got) != 2 || !got["2026-11-14"] || !got["2026-11-20"] {
		t.Fatalf("%v %v", got, err)
	}
	q := f.last("GetMiniCal").Body
	if mustJSON(t, q["s"]) != strconv.FormatInt(start.UnixMilli(), 10) || mustJSON(t, q["e"]) != strconv.FormatInt(end.UnixMilli(), 10) || mustJSON(t, q["folder"]) != `[{"id":"10"},{"id":"300"}]` {
		t.Errorf("demandé : %v", q)
	}
	before := len(f.names())
	if got, err := s.BusyDays(ctxSession, nil, start, end); err != nil || len(got) != 0 || len(f.names()) != before {
		t.Errorf("sans agenda : %v %v", got, err)
	}
}
