// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// Response of a real search: the due date is on the occurrence, the item id apart.
func taskSearch() map[string]any {
	return map[string]any{"task": []any{
		map[string]any{"id": "500", "invId": "500-499", "name": "Rapport", "status": "INPR", "priority": "1", "percentComplete": "40", "allDay": true,
			"inst": []any{map[string]any{"dueDate": 1793833200000, "tzoDue": 3600000}}}, // midnight in Paris on 2026-11-05
		map[string]any{"id": "510", "invId": "510-509", "name": "Sans date", "status": "NEED", "inst": []any{map[string]any{}}},
	}}
}

func TestListTasks(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "Search": fixed(taskSearch())})
	l, err := s.ListTasks(ctxSession, "15", mail.TasksToDo)
	if err != nil {
		t.Fatal(err)
	}
	r := f.last("Search").Body
	if r["types"] != "task" || r["query"] != "inid:15" || r["allowableTaskStatus"] != "NEED,INPR,WAITING,DEFERRED" {
		t.Errorf("%v", r)
	}
	if len(l) != 2 {
		t.Fatalf("%+v", l)
	}
	a := l[0]
	if a.ID != "500-499" || a.Status != mail.StatusInProgress || a.Progress != 40 || !a.Important() {
		t.Errorf("%+v", a)
	}
	paris, _ := time.LoadLocation("Europe/Paris")
	if d := a.Deadline.In(paris).Format("2006-01-02 15:04"); d != "2026-11-05 00:00" {
		t.Errorf("une échéance sur la journée reste sur son jour : %s", d)
	}
	if !l[1].Deadline.IsZero() || l[1].Priority != mail.PriorityNormal {
		t.Errorf("sans date ni priorité : %+v", l[1])
	}
	if _, err := s.ListTasks(ctxSession, "15", mail.TasksDone); err != nil {
		t.Fatal(err)
	}
	if v := f.last("Search").Body["allowableTaskStatus"]; v != "COMP" {
		t.Errorf("%v", v)
	}
	if _, err := s.ListTasks(ctxSession, "15", mail.TasksAll); err != nil {
		t.Fatal(err)
	}
	if _, x := f.last("Search").Body["allowableTaskStatus"]; x {
		t.Error("toutes : pas de filtre")
	}
}

func TestCreateTask(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "CreateTask": fixed(map[string]any{"calItemId": "500", "invId": "500-499"})})
	paris, _ := time.LoadLocation("Europe/Paris")
	id, err := s.CreateTask(ctxSession, mail.Task{ListID: "15", Title: "Rapport", Status: mail.StatusToDo, Priority: mail.PriorityHigh, Description: "Notes",
		Start: time.Date(2026, 11, 3, 0, 0, 0, 0, paris), Deadline: time.Date(2026, 11, 5, 0, 0, 0, 0, paris)})
	if err != nil || id != "500-499" {
		t.Fatal(id, err)
	}
	m := f.last("CreateTask").Body["m"].(map[string]any)
	c := m["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
	if m["l"] != "15" || c["name"] != "Rapport" || c["status"] != "NEED" || c["priority"] != "1" || c["percentComplete"] != "0" || c["allDay"] != float64(1) {
		t.Errorf("%v", c)
	}
	// A due date is written as is: it is an event that ends the next day.
	if c["s"].(map[string]any)["d"] != "20261103" || c["e"].(map[string]any)["d"] != "20261105" {
		t.Errorf("%v %v", c["s"], c["e"])
	}
}

func TestCreateTaskWithoutDate(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "CreateTask": fixed(map[string]any{"invId": "1-2"})})
	if _, err := s.CreateTask(ctxSession, mail.Task{Title: "Vague", Status: mail.StatusToDo, Priority: mail.PriorityNormal}); err != nil {
		t.Fatal(err)
	}
	c := f.last("CreateTask").Body["m"].(map[string]any)["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
	if _, ok := c["s"]; ok {
		t.Errorf("%v", c)
	}
	if _, ok := c["e"]; ok {
		t.Errorf("%v", c)
	}
}

func cardTask(comp map[string]any) map[string]func(map[string]any) any {
	return map[string]func(map[string]any) any{"GetPrefs": prefsParis(),
		"GetMsg":     fixed(map[string]any{"m": []any{map[string]any{"id": "500-499", "inv": []any{map[string]any{"comp": []any{comp}}}, "mp": []any{map[string]any{"ct": "text/plain", "content": "Notes"}}}}}),
		"ModifyTask": fixed(map[string]any{"calItemId": "500", "invId": "500-499"}), "CompleteTaskInstance": fixed(map[string]any{}), "ItemAction": fixed(map[string]any{})}
}

// ModifyTask replaces everything: what the screen does not show goes back unchanged.
func TestEditTaskKeepsRest(t *testing.T) {
	comp := map[string]any{"name": "Ancien", "status": "NEED", "priority": "3", "percentComplete": "10", "class": "PUB",
		"s": []any{map[string]any{"d": "20261103T090000", "tz": "Europe/Paris"}}, "e": []any{map[string]any{"d": "20261105T170000", "tz": "Europe/Paris"}},
		"alarm": []any{map[string]any{"action": "DISPLAY"}}, "or": []any{map[string]any{"a": "moi@exemple.test"}}, "category": []any{map[string]any{"_content": "Travail"}}}
	s, f := mount(t, cardTask(comp))
	x, err := s.Task(ctxSession, "500-499")
	if err != nil {
		t.Fatal(err)
	}
	if x.Description != "Notes" || x.Progress != 10 || i18n.Choose("fr").T(x.NamePriority()) != "Haute" {
		t.Errorf("%+v", x)
	}
	x.Title = "Nouveau"
	id, err := s.EditTask(ctxSession, *x)
	if err != nil || id != "500-499" {
		t.Fatal(id, err)
	}
	r := f.last("ModifyTask").Body
	m := r["m"].(map[string]any)
	c := m["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
	if r["id"] != "500-499" || r["comp"] != float64(0) {
		t.Errorf("%v", r)
	}
	if _, l := m["l"]; l {
		t.Error("modifier ne déplace pas")
	}
	if c["name"] != "Nouveau" || c["priority"] != "3" {
		t.Errorf("%v", c)
	}
	for _, k := range []string{"alarm", "or", "category"} {
		if _, ok := c[k]; !ok {
			t.Errorf("%s perdu : %v", k, c)
		}
	}
	if _, ok := c["allDay"]; ok {
		t.Errorf("une tâche à l'heure près le reste : %v", c)
	}
	if d := c["e"].([]any)[0].(map[string]any); d["d"] != "20261105T170000" {
		t.Errorf("date réécrite : %v", d)
	}
	// Another due date is rewritten to the day.
	x.Deadline = x.Deadline.AddDate(0, 0, 1)
	if _, err := s.EditTask(ctxSession, *x); err != nil {
		t.Fatal(err)
	}
	c = f.last("ModifyTask").Body["m"].(map[string]any)["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
	if e := c["e"].(map[string]any); e["d"] != "20261106" || c["allDay"] != float64(1) {
		t.Errorf("%v", c)
	}
}

func TestCompleteAndReopen(t *testing.T) {
	comp := map[string]any{"name": "Rapport", "status": "NEED", "percentComplete": "20", "allDay": true, "e": []any{map[string]any{"d": "20261105"}}}
	s, f := mount(t, cardTask(comp))
	if _, err := s.CompleteTask(ctxSession, "500-499", true); err != nil {
		t.Fatal(err)
	}
	c := f.last("ModifyTask").Body["m"].(map[string]any)["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
	if c["status"] != "COMP" || c["percentComplete"] != "100" {
		t.Errorf("%v", c)
	}
	comp["status"], comp["percentComplete"], comp["completed"] = "COMP", "100", "20261104T101010Z"
	s, f = mount(t, cardTask(comp))
	x, err := s.Task(ctxSession, "500-499")
	if err != nil || x.Finished.IsZero() {
		t.Fatal(x, err)
	}
	// Saved as completed, it keeps its date; reopened, it loses it.
	if _, err := s.EditTask(ctxSession, *x); err != nil {
		t.Fatal(err)
	}
	c = f.last("ModifyTask").Body["m"].(map[string]any)["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
	if c["completed"] != "20261104T101010Z" {
		t.Errorf("%v", c)
	}
	if _, err := s.CompleteTask(ctxSession, "500-499", false); err != nil {
		t.Fatal(err)
	}
	c = f.last("ModifyTask").Body["m"].(map[string]any)["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
	if _, ok := c["completed"]; ok || c["status"] != "NEED" || c["percentComplete"] != "0" {
		t.Errorf("%v", c)
	}
}

// Modifying a repeated task would end it for good: Zimbra has a request for that.
func TestCompleteRepeatedTask(t *testing.T) {
	comp := map[string]any{"name": "Relevé", "status": "NEED", "s": []any{map[string]any{"d": "20261102T090000", "tz": "Europe/Paris"}},
		"e":     []any{map[string]any{"d": "20261102T100000", "tz": "Europe/Paris"}},
		"recur": []any{map[string]any{"add": []any{map[string]any{"rule": []any{map[string]any{"freq": "WEE"}}}}}}}
	s, f := mount(t, cardTask(comp))
	if _, err := s.CompleteTask(ctxSession, "500-499", true); err != nil {
		t.Fatal(err)
	}
	r := f.last("CompleteTaskInstance").Body
	if d := r["exceptId"].(map[string]any); r["id"] != "500" || d["d"] != "20261102T090000" {
		t.Errorf("%v", r)
	}
}

func TestActionsOnTask(t *testing.T) {
	s, f := mount(t, cardTask(map[string]any{}))
	const shared = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee:500-499"
	if err := s.TrashTask(ctxSession, "500-499"); err != nil {
		t.Fatal(err)
	}
	if a := f.last("ItemAction").Body["action"].(map[string]any); a["id"] != "500" || a["op"] != "trash" {
		t.Errorf("%v", a)
	}
	if err := s.MoveTask(ctxSession, shared, "270"); err != nil {
		t.Fatal(err)
	}
	if a := f.last("ItemAction").Body["action"].(map[string]any); a["id"] != "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee:500" || a["op"] != "move" || a["l"] != "270" {
		t.Errorf("%v", a)
	}
	if err := s.DestroyTask(ctxSession, "500-499"); err != nil {
		t.Fatal(err)
	}
	if a := f.last("ItemAction").Body["action"].(map[string]any); a["op"] != "delete" {
		t.Errorf("%v", a)
	}
}

func TestListsTasks(t *testing.T) {
	rep := map[string]any{"folder": []any{map[string]any{"id": "1", "name": "USER_ROOT", "folder": []any{
		map[string]any{"id": "15", "name": "Tasks", "view": "task", "rgb": "#FF6A00"},
		map[string]any{"id": "270", "name": "Maison", "view": "task", "color": 3},
		map[string]any{"id": "3", "name": "Trash", "folder": []any{map[string]any{"id": "280", "name": "Vieille", "view": "task"}}},
	}, "link": []any{map[string]any{"id": "290", "name": "Équipe", "view": "task", "owner": "chef@exemple.test", "zid": "abc", "rid": 15, "perm": "rwidx"},
		map[string]any{"id": "291", "name": "Cassé", "view": "task", "broken": true}}}}}
	s, _ := mount(t, map[string]func(map[string]any) any{"GetFolder": fixed(rep)})
	l, err := s.ListsTasks(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, f := range l {
		ids = append(ids, f.ID)
	}
	if len(ids) != 5 || ids[0] != "15" || ids[1] != "270" || ids[2] != "290" || ids[3] != "3" || ids[4] != "280" {
		t.Fatalf("%v", ids)
	}
	if l[0].RGB != "#ff6a00" || l[0].Color != "orange" || l[1].Color != "vert" || l[2].Color != "" {
		t.Errorf("couleurs : %+v", l)
	}
	if !l[2].Share || !l[2].Link || l[4].View != "task" || !l[4].Trash {
		t.Errorf("%+v", l)
	}
}

// tzoDue is 0 for an owner in UTC: it is a value, not an absence.
func TestDeadlineWithZeroTzo(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")
	zero := whole(0)
	ms := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC).UnixMilli()
	if d := dayOfTask(ms, &zero, true, ny).Format("2006-01-02"); d != "2026-11-05" {
		t.Errorf("%s", d)
	}
	// Absent, we fall back on the reader's time zone.
	paris, _ := time.LoadLocation("Europe/Paris")
	if d := dayOfTask(time.Date(2026, 11, 5, 0, 0, 0, 0, paris).UnixMilli(), nil, true, paris).Format("2006-01-02"); d != "2026-11-05" {
		t.Errorf("%s", d)
	}
}

// Without a due date, the server erases the start, then the repetition: a series keeps its dates.
func TestSeriesWithoutDeadline(t *testing.T) {
	comp := map[string]any{"name": "Relevé", "status": "NEED", "allDay": true, "s": []any{map[string]any{"d": "20261102"}}, "e": []any{map[string]any{"d": "20261103"}},
		"recur": []any{map[string]any{"add": []any{map[string]any{"rule": []any{map[string]any{"freq": "WEE"}}}}}}}
	s, f := mount(t, cardTask(comp))
	x, err := s.Task(ctxSession, "500-499")
	if err != nil {
		t.Fatal(err)
	}
	x.Start, x.Deadline = time.Time{}, time.Time{}
	if _, err := s.EditTask(ctxSession, *x); err != nil {
		t.Fatal(err)
	}
	c := f.last("ModifyTask").Body["m"].(map[string]any)["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
	for _, k := range []string{"s", "e", "recur"} {
		if _, ok := c[k]; !ok {
			t.Errorf("%s perdu : %v", k, c)
		}
	}
}

// The form does not end a series for good.
func TestFormOnSeries(t *testing.T) {
	comp := map[string]any{"name": "Relevé", "status": "NEED", "allDay": true, "s": []any{map[string]any{"d": "20261102"}}, "e": []any{map[string]any{"d": "20261103"}},
		"recur": []any{map[string]any{"add": []any{map[string]any{"rule": []any{map[string]any{"freq": "WEE"}}}}}}}
	s, f := mount(t, cardTask(comp))
	x, _ := s.Task(ctxSession, "500-499")
	x.Title, x.Status, x.Progress = "Relevé mensuel", mail.StatusDone, 100
	if _, err := s.EditTask(ctxSession, *x); err != nil {
		t.Fatal(err)
	}
	c := f.last("ModifyTask").Body["m"].(map[string]any)["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
	if c["name"] != "Relevé mensuel" || c["status"] != "NEED" {
		t.Errorf("%v", c)
	}
	if f.last("CompleteTaskInstance").Body["id"] != "500" {
		t.Error("l'occurrence n'est pas close")
	}
}

// At the last date, Zimbra deletes the series: the identifier no longer exists.
func TestLastDateSeries(t *testing.T) {
	comp := map[string]any{"name": "Relevé", "status": "NEED", "s": []any{map[string]any{"d": "20261102"}}, "e": []any{map[string]any{"d": "20261103"}},
		"recur": []any{map[string]any{"add": []any{map[string]any{"rule": []any{map[string]any{"freq": "WEE"}}}}}}}
	responses := cardTask(comp)
	close := false
	read := responses["GetMsg"]
	responses["CompleteTaskInstance"] = func(map[string]any) any { close = true; return map[string]any{} }
	responses["GetMsg"] = func(r map[string]any) any {
		if close {
			return map[string]any{"m": []any{}}
		}
		return read(r)
	}
	s, _ := mount(t, responses)
	if id, err := s.CompleteTask(ctxSession, "500-499", true); err != nil || id != "" {
		t.Errorf("%q %v", id, err)
	}
}

// An input field returns CRLFs: it is not a modification, the HTML stays.
func TestDescriptionHTMLKept(t *testing.T) {
	comp := map[string]any{"name": "Notes", "status": "NEED", "desc": []any{map[string]any{"_content": "Ligne 1\nLigne 2\n"}}, "descHtml": []any{map[string]any{"_content": "<b>Ligne 1</b><br>Ligne 2"}}}
	s, f := mount(t, cardTask(comp))
	x, _ := s.Task(ctxSession, "500-499")
	x.Description = "Ligne 1\r\nLigne 2"
	if _, err := s.EditTask(ctxSession, *x); err != nil {
		t.Fatal(err)
	}
	mp := f.last("ModifyTask").Body["m"].(map[string]any)["mp"].([]any)[0].(map[string]any)
	if mp["ct"] != "multipart/alternative" {
		t.Errorf("%v", mp)
	}
}
