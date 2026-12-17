// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A task's alarms as Classic writes them: the screen's, then an email one to an address, at the
// same time, in UTC.
func taskWithAlarms() map[string]any {
	trigger := []any{map[string]any{"abs": []any{map[string]any{"d": "20261110T083000Z"}}}}
	return map[string]any{"name": "Rapport", "status": "NEED", "percentComplete": "0", "allDay": true, "e": []any{map[string]any{"d": "20261112"}},
		"alarm": []any{map[string]any{"action": "DISPLAY", "trigger": trigger},
			map[string]any{"action": "EMAIL", "trigger": trigger, "at": []any{map[string]any{"a": "moi@exemple.test"}},
				"xprop": []any{map[string]any{"name": "X-TEST", "value": "1"}}}}}
}

func writtenComp(f *falseZimbra, request string) map[string]any {
	return f.last(request).Body["m"].(map[string]any)["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
}

func TestTaskReminderRead(t *testing.T) {
	s, _ := mount(t, cardTask(taskWithAlarms()))
	x, err := s.Task(ctxSession, "500-499")
	if err != nil {
		t.Fatal(err)
	}
	paris, _ := time.LoadLocation("Europe/Paris")
	if !x.Reminder.Equal(time.Date(2026, 11, 10, 9, 30, 0, 0, paris)) || x.Reminder.Location().String() != "Europe/Paris" {
		t.Errorf("%v", x.Reminder)
	}
	// A delay before the due date, set elsewhere, is no time the form can show.
	comp := taskWithAlarms()
	comp["alarm"] = []any{map[string]any{"action": "DISPLAY", "trigger": []any{map[string]any{"rel": []any{map[string]any{"m": 15, "neg": true}}}}}}
	s, _ = mount(t, cardTask(comp))
	if x, _ = s.Task(ctxSession, "500-499"); !x.Reminder.IsZero() {
		t.Errorf("relatif : %v", x.Reminder)
	}
}

func TestCreateTaskReminder(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "CreateTask": fixed(map[string]any{"invId": "500-499"})})
	paris, _ := time.LoadLocation("Europe/Paris")
	at := time.Date(2026, 11, 10, 9, 30, 0, 0, paris)
	for _, c := range []struct {
		task mail.Task
		want string
	}{
		{mail.Task{Title: "Rapport", Status: mail.StatusToDo, Reminder: at}, `[{"action":"DISPLAY","trigger":{"abs":{"d":"20261110T083000Z"}}}]`},
		{mail.Task{Title: "Rapport", Status: mail.StatusToDo}, ""},
		{mail.Task{Title: "Rapport", Status: mail.StatusDone, Progress: 100, Reminder: at}, ""},
	} {
		if _, err := s.CreateTask(ctxSession, c.task); err != nil {
			t.Fatal(err)
		}
		got, sent := writtenComp(f, "CreateTask")["alarm"]
		if sent != (c.want != "") || sent && mustJSON(t, got) != c.want {
			t.Errorf("%+v : %v", c.task, got)
		}
	}
}

// Written again, the task keeps its alarms unless the form changed the time: then the screen's and
// the email ones move together, as in Classic; emptied, there are none left. Completed, it has none.
func TestEditTaskReminder(t *testing.T) {
	paris, _ := time.LoadLocation("Europe/Paris")
	later := time.Date(2026, 11, 11, 14, 0, 0, 0, paris)
	moved := `{"abs":{"d":"20261111T130000Z"}}`
	for _, c := range []struct {
		name string
		edit func(*mail.Task)
		want string
	}{
		{"inchangé", func(*mail.Task) {}, mustJSON(t, taskWithAlarms()["alarm"])},
		{"déplacé", func(x *mail.Task) { x.Reminder, x.ReminderSet = later, true },
			`[{"action":"DISPLAY","trigger":` + moved + `},{"action":"EMAIL","at":[{"a":"moi@exemple.test"}],"trigger":` + moved + `,"xprop":[{"name":"X-TEST","value":"1"}]}]`},
		{"retiré", func(x *mail.Task) { x.Reminder, x.ReminderSet = time.Time{}, true }, ""},
		{"terminée", func(x *mail.Task) { x.Status, x.Progress = mail.StatusDone, 100 }, ""},
	} {
		s, f := mount(t, cardTask(taskWithAlarms()))
		x, err := s.Task(ctxSession, "500-499")
		if err != nil {
			t.Fatal(err)
		}
		c.edit(x)
		if _, err := s.EditTask(ctxSession, *x); err != nil {
			t.Fatal(err)
		}
		got, sent := writtenComp(f, "ModifyTask")["alarm"]
		if sent != (c.want != "") || sent && mustJSON(t, got) != c.want {
			t.Errorf("%s : %s", c.name, mustJSON(t, got))
		}
	}
	// Checked from the list, likewise.
	s, f := mount(t, cardTask(taskWithAlarms()))
	if _, err := s.CompleteTask(ctxSession, "500-499", true); err != nil {
		t.Fatal(err)
	}
	if _, sent := writtenComp(f, "ModifyTask")["alarm"]; sent {
		t.Error("cochée, elle garde son rappel")
	}
}

// The tasks' reminders, as Classic's ZmTaskMgr searches them: the lists, no range, those to do.
func TestTaskReminders(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "Search": fixed(map[string]any{"task": []any{
		map[string]any{"id": "500", "invId": "500-499", "l": "15", "name": "Rapport", "allDay": true,
			"inst":      []any{map[string]any{"dueDate": 1793833200000, "tzoDue": 3600000}},
			"alarmData": []any{map[string]any{"nextAlarm": 1793700000000, "name": "Rapport", "loc": "Bureau"}}},
		map[string]any{"id": "510", "invId": "510-509", "l": "259", "name": "Sans rappel", "inst": []any{map[string]any{}}},
		map[string]any{"id": "520", "invId": "520-519", "l": "259", "name": "Rappel passé", "alarmData": []any{map[string]any{}}},
	}})})
	if l, _ := s.TaskReminders(ctxSession, nil); l != nil || len(f.names()) != 0 {
		t.Fatal("sans liste, aucune recherche")
	}
	got, err := s.TaskReminders(ctxSession, []mail.Folder{{ID: "15"}, {ID: "259"}})
	if err != nil {
		t.Fatal(err)
	}
	q := f.last("Search").Body
	if q["types"] != "task" || q["query"] != "inid:15 OR inid:259" || q["allowableTaskStatus"] != statusesOpened || q["calExpandInstStart"] != nil {
		t.Errorf("recherche : %v", q)
	}
	paris, _ := time.LoadLocation("Europe/Paris")
	if len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	r := got[0]
	if r.ID != "500" || !r.Task || r.TaskID != "500-499" || r.List != "15" || r.Title != "Rapport" || r.Location != "Bureau" ||
		!r.Alarm.Equal(time.UnixMilli(1793700000000)) || !r.Deadline.Equal(time.Date(2026, 11, 5, 0, 0, 0, 0, paris)) {
		t.Errorf("%+v", r)
	}
}
