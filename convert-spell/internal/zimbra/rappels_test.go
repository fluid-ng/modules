// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The search gives each event once per occurrence, the alarm alike on each (alarmData, one per
// event); a declined event or one without alarm reminds of nothing.
func TestRemindersFromTheSearch(t *testing.T) {
	alarm := func(next, inst int64) []any {
		return []any{map[string]any{"nextAlarm": next, "alarmInstStart": inst, "name": "Comité", "loc": "Salle du conseil", "invId": 290, "compNum": 0,
			"alarm": []any{map[string]any{"action": "DISPLAY", "trigger": []any{map[string]any{"rel": []any{map[string]any{"m": 15, "neg": true, "related": "START"}}}}}}}}
	}
	s, f := mount(t, map[string]func(map[string]any) any{"Search": fixed(map[string]any{"appt": []any{
		map[string]any{"id": "290", "l": "10", "name": "Comité", "recur": true, "alarmData": alarm(1762246800000, 1762247700000),
			"inst": []any{map[string]any{"s": 1762247700000}, map[string]any{"s": 1762852500000}}},
		map[string]any{"id": "290", "l": "10", "name": "Comité", "alarmData": alarm(1762246800000, 1762247700000)},
		map[string]any{"id": "300", "l": "10", "name": "Sans alarme"},
		map[string]any{"id": "310", "l": "10", "name": "Refusé", "ptst": "DE", "alarmData": alarm(1762246800000, 1762247700000)},
		map[string]any{"id": "320", "l": "10", "name": "Journée", "allDay": true, "alarmData": alarm(1762246000000, 0)},
	}})})
	from, to := time.UnixMilli(1762000000000), time.UnixMilli(1762300000000)
	got, err := s.Reminders(ctxSession, []mail.Folder{{ID: "10"}, {ID: "258"}}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	want := []mail.Reminder{
		{ID: "290", Title: "Comité", Location: "Salle du conseil", Alarm: time.UnixMilli(1762246800000), Start: time.UnixMilli(1762247700000)},
		{ID: "320", Title: "Comité", Location: "Salle du conseil", WholeDay: true, Alarm: time.UnixMilli(1762246000000)},
	}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got[i].ID != want[i].ID || got[i].Title != want[i].Title || got[i].Location != want[i].Location || got[i].WholeDay != want[i].WholeDay ||
			!got[i].Alarm.Equal(want[i].Alarm) || !got[i].Start.Equal(want[i].Start) {
			t.Errorf("%d : %+v", i, got[i])
		}
	}
	q := f.last("Search").Body
	if q["types"] != "appointment" || q["query"] != "inid:10 OR inid:258" || q["calExpandInstStart"] != float64(from.UnixMilli()) || q["calExpandInstEnd"] != float64(to.UnixMilli()) {
		t.Errorf("recherche : %v", q)
	}
	if l, _ := s.Reminders(ctxSession, nil, from, to); l != nil {
		t.Error("sans agenda, une recherche sur tout")
	}
}

// An event's alarm goes as appt, a task's as task: the server looks for one or the other.
func TestSnoozeAndDismiss(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"SnoozeCalendarItemAlarm": fixed(map[string]any{}), "DismissCalendarItemAlarm": fixed(map[string]any{})})
	until := time.UnixMilli(1762247700000)
	for item, r := range map[string]mail.Reminder{"appt": {ID: "290"}, "task": {ID: "290", Task: true}} {
		if err := s.SnoozeReminder(ctxSession, r, until); err != nil {
			t.Fatal(err)
		}
		body := f.last("SnoozeCalendarItemAlarm").Body
		if x, _ := body[item].(map[string]any); len(body) != 2 || x["id"] != "290" || x["until"] != float64(until.UnixMilli()) {
			t.Errorf("%s : %v", item, body)
		}
		if err := s.DismissReminder(ctxSession, r, until); err != nil {
			t.Fatal(err)
		}
		body = f.last("DismissCalendarItemAlarm").Body
		if x, _ := body[item].(map[string]any); len(body) != 2 || x["id"] != "290" || x["dismissedAt"] != float64(until.UnixMilli()) {
			t.Errorf("%s : %v", item, body)
		}
	}
}
