// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A task's labels come from tn: on the search's task, and on GetMsg's message, not its component.
// The item acted on is the task, not its invitation.
func TestTaskTags(t *testing.T) {
	search := taskSearch()
	search["task"].([]any)[0].(map[string]any)["tn"] = "Finance"
	search["task"].([]any)[1].(map[string]any)["tn"] = "Planning"
	s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "GetTag": fixed(tags), "Search": fixed(search),
		"GetMsg": fixed(map[string]any{"m": []any{map[string]any{"id": "500-499", "tn": "Finance,Planning",
			"inv": []any{map[string]any{"comp": []any{map[string]any{"name": "Rapport", "status": "INPR", "tn": "Leurre"}}}}}}}),
		"ItemAction": fixed(map[string]any{})})
	l, err := s.ListTasks(ctxSession, "15", mail.TasksToDo)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 2 || !slices.Equal(l[0].Tags, []mail.Tag{{Name: "Finance", Color: "orange"}}) || l[1].Tags[0].Name != "Planning" {
		t.Errorf("liste : %+v", l)
	}
	if n := len(slices.DeleteFunc(f.names(), func(n string) bool { return n != "GetTag" })); n != 1 {
		t.Errorf("GetTag : %d demandes pour la liste, attendu 1", n)
	}
	x, err := s.Task(ctxSession, "500-499")
	if err != nil {
		t.Fatal(err)
	}
	if want := []mail.Tag{{Name: "Finance", Color: "orange"}, {Name: "Planning", Color: "bleu", RGB: "#3366ff"}}; !slices.Equal(x.Tags, want) {
		t.Errorf("fiche : %+v", x.Tags)
	}
	if err := s.TagTask(ctxSession, "500-499", "Finance", true); err != nil {
		t.Fatal(err)
	}
	if a := f.last("ItemAction").Body["action"].(map[string]any); a["id"] != "500" || a["op"] != "tag" || a["tn"] != "Finance" {
		t.Errorf("poser : %v", a)
	}
	if err := s.TagTask(ctxSession, "500-499", "Finance", false); err != nil {
		t.Fatal(err)
	}
	if a := f.last("ItemAction").Body["action"].(map[string]any); a["op"] != "!tag" || a["tn"] != "Finance" {
		t.Errorf("retirer : %v", a)
	}
}

// Without a label, reading a task asks nothing more.
func TestTaskWithoutTags(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "Search": fixed(taskSearch()),
		"GetMsg": fixed(map[string]any{"m": []any{map[string]any{"id": "500-499", "inv": []any{map[string]any{"comp": []any{map[string]any{"name": "Rapport"}}}}}}})})
	if _, err := s.ListTasks(ctxSession, "15", mail.TasksToDo); err != nil {
		t.Fatal(err)
	}
	x, err := s.Task(ctxSession, "500-499")
	if err != nil {
		t.Fatal(err)
	}
	if x.Tags != nil || slices.Contains(f.names(), "GetTag") {
		t.Errorf("%+v %v", x.Tags, f.names())
	}
}
