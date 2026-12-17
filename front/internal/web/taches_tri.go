// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The order of a task list, as Classic's columns (ZmTaskListView._sortColumn): a menu at the head of
// the list, whose choice is kept for the list in zimbraPrefSortOrder, where Classic keeps it too.

// statusRank is a status's place when sorting, as Zimbra's server sorts tasks (TaskHit.Status): the
// order of the form, from À faire to Terminée. One it does not know is À faire, as the front shows it.
func statusRank(t mail.Task) int {
	return max(0, slices.IndexFunc(mail.StatusesTask, func(s struct{ Code, Name string }) bool { return s.Code == t.Status }))
}

// sortedTasks puts a list in the order chosen; ties keep the usual order. A task without a due date
// comes last, the latest due date first: its date, zero, is the earliest. Sorted by priority or by
// status, the list comes in groups, one for each; otherwise in one.
func sortedTasks(lg *i18n.Lang, l []mail.Task, o mail.Order) []GroupTasks {
	field, asc := strings.CutSuffix(string(o), "Asc")
	if !asc {
		field = strings.TrimSuffix(field, "Desc")
	}
	slices.SortStableFunc(l, func(a, b mail.Task) int {
		c := 0
		switch field {
		case "taskDue":
			c = a.Deadline.Compare(b.Deadline)
		case "priority":
			// The codes go from 1, high, to 9, low: high first is the ascending order of the codes.
			c = -cmp.Compare(mail.GroupPriority(a.Priority), mail.GroupPriority(b.Priority))
		case "taskStatus":
			c = cmp.Compare(statusRank(a), statusRank(b))
		case "taskPercCompleted":
			c = cmp.Compare(a.Progress, b.Progress)
		case "subj":
			c = cmp.Compare(mail.Fold(a.Title), mail.Fold(b.Title))
		}
		if !asc {
			c = -c
		}
		return cmp.Or(c, byDeadline(a, b))
	})
	title := func(mail.Task) string { return "" }
	switch field {
	case "priority":
		title = func(t mail.Task) string { return lg.Tf("Priority %s", lowerFirst(lg, lg.T(t.NamePriority()))) }
	case "taskStatus":
		title = func(t mail.Task) string { return lg.T(t.NameStatus()) }
	}
	var out []GroupTasks
	for _, t := range l {
		if g := title(t); len(out) == 0 || out[len(out)-1].Title != g {
			out = append(out, GroupTasks{Title: g})
		}
		out[len(out)-1].Tasks = append(out[len(out)-1].Tasks, t)
	}
	return out
}

// sortTasks keeps the order chosen in the menu, then shows the list again in that order.
func (s *Server) sortTasks(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	id := r.PathValue("liste")
	o := mail.Order(r.PostFormValue("tri"))
	if !mail.KeepsOrder(id) || mail.TaskOrder(o) != o {
		http.Error(w, lang(r).T("Unknown order."), http.StatusBadRequest)
		return
	}
	if err := s.store.WriteFolderOrder(r.Context(), id, o); err != nil {
		s.failure(w, r, err)
		return
	}
	http.Redirect(w, r, s.tasksSortedBack(id, r.PostFormValue("retour")), http.StatusSeeOther)
}

// tasksSortedBack is where the list comes back: the page it was on, open task and filter included,
// when it is that list's; the list otherwise.
func (s *Server) tasksSortedBack(id, back string) string {
	list := s.prefix + "/taches/l/" + url.PathEscape(id)
	u, err := url.Parse(back)
	if err != nil {
		return list
	}
	path := u.EscapedPath() // the path and the filter only: never a host
	if path != list && !strings.HasPrefix(path, list+"/t/") || strings.Contains(u.Path, "..") {
		return list
	}
	if f := mail.ReadFilterTasks(u.Query().Get("f")); f != mail.TasksToDo {
		path += "?f=" + string(f)
	}
	return path
}
