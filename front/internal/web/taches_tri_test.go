// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

var (
	groupOfTasks = regexp.MustCompile(`<li class="groupe-tache[^"]*" role="presentation">([^<]*)</li>`)
	titleOfTask  = regexp.MustCompile(`<span class="de">([^<]*)</span>`)
)

// Each order of Classic's columns, ties in the usual order, a task without a due date last; by
// priority and by status in groups.
func TestSortedTasks(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 11, 5, 15, 0, 0, 0, loc)
	j := func(n int) time.Time { return time.Date(2026, 11, 5+n, 0, 0, 0, 0, loc) }
	tasks := []mail.Task{
		{Title: "Alpha", Deadline: j(2), Priority: "9", Status: mail.StatusToDo},
		{Title: "bravo", Deadline: j(1), Priority: "1", Status: mail.StatusInProgress, Progress: 50},
		{Title: "Charlie", Priority: "5", Status: mail.StatusWaiting, Progress: 10},
		{Title: "delta", Deadline: j(3), Priority: "2", Status: mail.StatusDone, Progress: 100},
		{Title: "Écho", Deadline: j(1), Priority: "5"},
	}
	for o, want := range map[mail.Order]string{
		"taskDueDesc":           "delta Alpha bravo Écho Charlie",
		"priorityDesc":          "Priorité haute: bravo delta Priorité normale: Écho Charlie Priorité basse: Alpha",
		"priorityAsc":           "Priorité basse: Alpha Priorité normale: Écho Charlie Priorité haute: bravo delta",
		"taskStatusAsc":         "À faire: Écho Alpha En cours: bravo En attente: Charlie Terminée: delta",
		"taskStatusDesc":        "Terminée: delta En attente: Charlie En cours: bravo À faire: Écho Alpha",
		"taskPercCompletedDesc": "delta bravo Charlie Écho Alpha",
		"taskPercCompletedAsc":  "Écho Alpha Charlie bravo delta",
		"subjAsc":               "Alpha bravo Charlie delta Écho",
		"subjDesc":              "Écho delta Charlie bravo Alpha",
	} {
		g := groupTasks(french, slices.Clone(tasks), mail.TasksAll, o, now, loc)
		var says []string
		for _, x := range g {
			if x.Title != "" {
				says = append(says, x.Title+":")
			}
			for _, t := range x.Tasks {
				says = append(says, t.Title)
			}
		}
		if s := strings.Join(says, " "); s != want {
			t.Errorf("%s :\n%s\n%s", o, s, want)
		}
		if strings.HasPrefix(string(o), "priority") || strings.HasPrefix(string(o), "taskStatus") {
			continue
		}
		if len(g) != 1 || g[0].Late {
			t.Errorf("%s : %d groupes", o, len(g))
		}
	}
	if g := groupTasks(french, nil, mail.TasksToDo, "subjAsc", now, loc); g != nil {
		t.Errorf("liste vide : %v", g)
	}
	// The usual order keeps the groups by urgency.
	if g := groupTasks(french, slices.Clone(tasks), mail.TasksToDo, mail.OrderTasksUsual, now, loc); len(g) == 0 || g[0].Title != "Demain" {
		t.Errorf("ordre habituel : %v", g)
	}
}

// A task list offers Classic's orders; the choice is kept for the list and the page comes back
// where it was, in that order, the menu showing it.
func TestSortTaskList(t *testing.T) {
	account, h := serverAccount(t)
	cookies := map[string]string{cookieCSRF: tokenTest}
	_, body := submit(t, h, http.MethodGet, "/ng/taches/l/15", cookies, nil, nil)
	if !strings.Contains(body, `<form class="tri" method="post" action="/ng/taches/l/15/tri" data-tri>`) {
		t.Fatal("pas de menu de tri")
	}
	offered, selected := menuOf(body)
	if selected != "taskDueAsc" || len(offered) != 10 || slices.Contains(offered, "attachDesc") || strings.Contains(body, `class="tri-bouton on"`) {
		t.Errorf("menu : %v, %s", offered, selected)
	}
	sort := func(list, order, back string, form url.Values) *http.Response {
		if form == nil {
			form = url.Values{"csrf": {tokenTest}}
		}
		form.Set("tri", order)
		form.Set("retour", back)
		res, _ := submit(t, h, http.MethodPost, "/ng/taches/l/"+list+"/tri", cookies, form, nil)
		return res
	}
	res := sort("15", "priorityDesc", "/ng/taches/l/15/t/t3?f=toutes&x=1", nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/taches/l/15/t/t3?f=toutes" {
		t.Fatalf("%d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if o, _ := account.FolderOrder(t.Context(), "15"); o != "priorityDesc" {
		t.Errorf("ordre gardé : %s", o)
	}
	_, body = submit(t, h, http.MethodGet, "/ng/taches/l/15?f=toutes", cookies, nil, nil)
	if _, selected = menuOf(body); selected != "priorityDesc" || !strings.Contains(body, `class="tri-bouton on" title="Trier : Priorité haute d’abord"`) {
		t.Errorf("menu après le tri : %s", selected)
	}
	var groups, titles []string
	for _, m := range groupOfTasks.FindAllStringSubmatch(body, -1) {
		groups = append(groups, m[1])
	}
	for _, m := range titleOfTask.FindAllStringSubmatch(body, -1) {
		titles = append(titles, html.UnescapeString(m[1]))
	}
	if !slices.Equal(groups, []string{"Priorité haute", "Priorité normale", "Priorité basse"}) || len(titles) != 6 ||
		titles[0] != "Envoyer le bilan du trimestre" || titles[5] != "Trier les archives du service" {
		t.Errorf("liste par priorité : %v\n%v", groups, titles)
	}
	// Another list keeps its own order.
	_, body = submit(t, h, http.MethodGet, "/ng/taches/l/259", cookies, nil, nil)
	if _, selected = menuOf(body); selected != "taskDueAsc" {
		t.Errorf("Maison : %s", selected)
	}

	// Refused: an order the menu does not offer, a list whose order cannot be kept, no token.
	for _, c := range [][2]string{{"15", "dateDesc"}, {"15", "attachDesc"}, {"15", "readAsc"}, {"15", ""}, {"abcd-ef01:259", "subjAsc"}} {
		if res := sort(c[0], c[1], "", nil); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%v : %d", c, res.StatusCode)
		}
	}
	if res := sort("259", "subjAsc", "", url.Values{}); res.StatusCode != http.StatusForbidden {
		t.Errorf("sans jeton : %d", res.StatusCode)
	}
	if o, _ := account.FolderOrder(t.Context(), "259"); !o.Usual() {
		t.Errorf("écrit sans jeton : %s", o)
	}
	// The way back stays in the list.
	for _, back := range []string{"https://ailleurs.exemple/ng/taches/l/15", "//ailleurs.exemple/ng/taches/l/15", "/ng/taches/l/259",
		"/ng/taches/l/15/t/../../259", "/ng/taches/l/15/t/%2e%2e/%2e%2e/259", "/ng/taches/l/150", "/ng/d/2"} {
		if res := sort("15", "subjAsc", back, nil); res.Header.Get("Location") != "/ng/taches/l/15" {
			t.Errorf("%s : %s", back, res.Header.Get("Location"))
		}
	}
}

// subfolderTasks adds a list whose identifier, another account's, zimbraPrefSortOrder cannot carry.
type subfolderTasks struct{ *demo.Store }

func (s subfolderTasks) ListsTasks(ctx context.Context) ([]mail.Folder, error) {
	l, err := s.Store.ListsTasks(ctx)
	return append(l, mail.Folder{ID: "abcd-ef01:12", Name: "Projet", Share: true, Rights: "r", View: "task"}), err
}

// A list whose order cannot be kept has no menu, and stays in the usual order.
func TestSortTaskListNotKept(t *testing.T) {
	account, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return subfolderTasks{s} })
	account.WriteFolderOrder(t.Context(), "12", "subjAsc")
	res, body := get(t, h, "/ng/taches/l/abcd-ef01:12", nil)
	if res.StatusCode != http.StatusOK || strings.Contains(body, `<form class="tri"`) || !strings.Contains(body, "Projet") {
		t.Errorf("%d, menu : %v", res.StatusCode, strings.Contains(body, `<form class="tri"`))
	}
}
