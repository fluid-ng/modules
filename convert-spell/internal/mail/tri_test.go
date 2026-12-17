// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"slices"
	"testing"
)

// The menu follows the list: conversations are sorted on what their messages share; the list by
// message adds sender (recipient in the sent and the drafts) and size.
func TestOrdersOffered(t *testing.T) {
	values := func(l []OrderChoice) []Order {
		var out []Order
		for _, c := range l {
			if c.Name == "" {
				t.Errorf("%s sans nom", c.Order)
			}
			out = append(out, c.Order)
		}
		return out
	}
	conv := values(Orders(false, false, OrderUsual))
	if !slices.Equal(conv, []Order{"dateDesc", "dateAsc", "subjAsc", "subjDesc", "attachDesc", "flagDesc", "priorityDesc", "readAsc"}) {
		t.Errorf("conversations : %v", conv)
	}
	msg := values(Orders(true, false, OrderUsual))
	if !slices.Contains(msg, "nameAsc") || !slices.Contains(msg, "sizeDesc") || slices.Contains(msg, "rcptAsc") {
		t.Errorf("messages : %v", msg)
	}
	sent := values(Orders(true, true, OrderUsual))
	if !slices.Contains(sent, "rcptAsc") || !slices.Contains(sent, "rcptDesc") || slices.Contains(sent, "nameAsc") {
		t.Errorf("envoyés : %v", sent)
	}
	// The other way round of a column, kept by Classic, joins the menu, once.
	if l := values(Orders(false, false, "flagAsc")); l[len(l)-1] != "flagAsc" || len(l) != len(conv)+1 {
		t.Errorf("ordre de Classic : %v", l)
	}
	if l := values(Orders(false, false, "subjDesc")); len(l) != len(conv) {
		t.Errorf("ordre déjà offert ajouté : %v", l)
	}
}

func TestOrderAllowedAndRead(t *testing.T) {
	for _, c := range []struct {
		o                   Order
		byMessage, outbound bool
		ok                  bool
	}{
		{"dateAsc", false, false, true},
		{"nameAsc", false, false, false}, // a conversation has no single sender
		{"sizeDesc", false, false, false},
		{"nameAsc", true, false, true},
		{"nameAsc", true, true, false},
		{"rcptDesc", true, true, true},
		{"rcptDesc", true, false, false},
		{"priorityAsc", false, false, true},
		{"bogus", true, false, false},
	} {
		if got := c.o.Allowed(c.byMessage, c.outbound); got != c.ok {
			t.Errorf("%s (%v, %v) : %v", c.o, c.byMessage, c.outbound, got)
		}
	}
	for in, want := range map[string]Order{"subjDesc": "subjDesc", "readDesc": "readAsc", "": OrderUsual, "dateDesc;x": OrderUsual} {
		if got := ReadOrder(in); got != want {
			t.Errorf("ReadOrder(%q) = %s", in, got)
		}
	}
	for id, keeps := range map[string]bool{"2": true, "257": true, "flag": false, "t-3": false, "abcd-ef:465": false, "0": false, "": false} {
		if KeepsOrder(id) != keeps {
			t.Errorf("KeepsOrder(%q)", id)
		}
	}
}

// A task list offers Classic's columns but attachments and follow-up; what it does not offer is
// the usual order, the nearest due date first.
func TestTaskOrders(t *testing.T) {
	for in, want := range map[Order]Order{"subjDesc": "subjDesc", "taskStatusDesc": "taskStatusDesc", "taskPercCompletedAsc": "taskPercCompletedAsc",
		"dateDesc": OrderTasksUsual, "attachDesc": OrderTasksUsual, "flagAsc": OrderTasksUsual, "": OrderTasksUsual} {
		if got := TaskOrder(in); got != want {
			t.Errorf("TaskOrder(%q) = %s", in, got)
		}
	}
	menu := OrdersTasks()
	if len(menu) != 10 || menu[0].Order != OrderTasksUsual {
		t.Errorf("menu : %v", menu)
	}
	for _, c := range menu {
		if c.Name == "" || ReadOrder(string(c.Order)) != c.Order {
			t.Errorf("%s : %q", c.Order, c.Name)
		}
	}
	// A mail folder takes none of them.
	if Order("taskDueAsc").Allowed(true, false) || Order("taskStatusAsc").Allowed(false, false) {
		t.Error("ordre des tâches offert au courrier")
	}
}
