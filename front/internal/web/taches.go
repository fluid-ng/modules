// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/lecture"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// GroupTasks is a group of the list: what is pressing comes first.
type GroupTasks struct {
	Title string
	Late  bool
	Tasks []mail.Task
}

// TasksView is the Tâches module.
type TasksView struct {
	View
	L      *i18n.Lang // the language of the page, for the dates and the empty lists
	Lists  []mail.Folder
	List   mail.Folder
	Filter mail.FilterTasks
	Groups []GroupTasks
	// The order of the list, and the menu that changes it: none for a list whose order cannot be
	// kept (a shared one), as a folder's.
	Order  mail.Order
	Orders []mail.OrderChoice
	Card   *mail.Task
	Form   *TaskFormView
	Done   string
	Loc    *time.Location
	Now    time.Time
}

// TaskFormView is a task's form.
type TaskFormView struct {
	Task     mail.Task
	New      bool
	Action   string
	Back     string
	BackPage bool // Retour leaves the module: a full page load, not a swap
	Start    string
	Deadline string
	// The reminder, as typed, and as the form showed it: unchanged, the record keeps its alarms.
	ReminderDay, ReminderHour, ReminderWas string
	Lists                                  []mail.Folder
	Statuses                               []struct{ Code, Name string }
	Priorities                             []struct{ Code, Name string }
	PriorityView                           string
	Error                                  string
	Files                                  []FormFile // ticked: kept, carried or uploaded (agenda_pj.go)
}

// Editable tells whether the open list accepts changes.
func (v TasksView) Editable() bool {
	return v.List.ID != mail.ListTrashTasks && !v.List.Trash && v.List.Writable()
}

// CanRemove tells whether a task can leave the open list: for the owner of a share, deleting or
// moving takes the right to delete, not only the right to add.
func (v TasksView) CanRemove() bool {
	return v.Editable() && (!v.List.Share || strings.Contains(v.List.Rights, "d"))
}

// InTrash tells whether the open list is the trash.
func (v TasksView) InTrash() bool { return v.List.ID == mail.ListTrashTasks }

// Selectable tells whether the list offers its selection: neither the trash nor a list in it, where
// a task is restored or deleted one at a time.
func (v TasksView) Selectable() bool { return !v.InTrash() && !v.List.Trash }

// maxSelectedTasks bounds the tasks acted on at once: checking one reads it and writes it back,
// as printing reads each; as far as printing goes.
const maxSelectedTasks = maxPrintTasks

// Continued keeps the filter in an address.
func (v TasksView) Continued() string {
	if v.Filter == mail.TasksToDo {
		return ""
	}
	return "?f=" + string(v.Filter)
}

// Link leads to a task of the open list.
func (v TasksView) Link(id string) string {
	return "/taches/l/" + url.PathEscape(v.List.ID) + "/t/" + url.PathEscape(id)
}

// NameFilter tells which filter is active; the template uses it for its tabs.
func (v TasksView) NameFilter() string { return string(v.Filter) }

// Empty is what a list without rows says.
func (v TasksView) Empty() string {
	switch {
	case v.InTrash():
		return v.L.T("No task in the trash.")
	case v.Filter == mail.TasksDone:
		return v.L.T("No completed task.")
	case v.Filter == mail.TasksAll:
		return v.L.T("No task in this list.")
	}
	return v.L.T("Nothing to do for now.")
}

// InLate tells whether a task should have been finished.
func (v TasksView) InLate(t mail.Task) bool {
	return !t.Done() && !t.Deadline.IsZero() && midnight(t.Deadline.In(v.Loc)).Before(midnight(v.Now))
}

// WhenTask says a date the way one would say it: today, tomorrow, Tuesday the 12th.
func (v TasksView) WhenTask(d time.Time) string {
	d = d.In(v.Loc)
	switch n := int(midnight(d).Sub(midnight(v.Now)).Round(24*time.Hour) / (24 * time.Hour)); {
	case n == 0:
		return v.L.T("Today")
	case n == 1:
		return v.L.T("Tomorrow")
	case n == -1:
		return v.L.T("Yesterday")
	case n > 1 && n < 7:
		return fmt.Sprintf("%s %d", dayAbbrLow(v.L, d.Weekday()), d.Day())
	}
	if d.Year() != v.Now.Year() {
		return fmt.Sprintf("%d %s %d", d.Day(), monthName(v.L, d.Month()), d.Year())
	}
	return fmt.Sprintf("%d %s", d.Day(), monthName(v.L, d.Month()))
}

// WhenReminder says when a task reminds: « Demain à 09:30 ».
func (v TasksView) WhenReminder(t time.Time) string {
	return v.L.Tf("%s at %s", v.WhenTask(t), t.In(v.Loc).Format("15:04"))
}

// InProgress tells whether a progress value is worth displaying.
func (v TasksView) InProgress(t mail.Task) bool { return t.Progress > 0 && t.Progress < 100 }

// Sorted says whether the list is in another order than the usual one.
func (v TasksView) Sorted() bool { return v.Order != mail.OrderTasksUsual }

// byDeadline is the usual order of tasks: the nearest due date first, those without one last, then
// the high priority ones, then by title.
func byDeadline(a, b mail.Task) int {
	switch {
	case a.Deadline.IsZero() != b.Deadline.IsZero():
		if a.Deadline.IsZero() {
			return 1
		}
		return -1
	case !a.Deadline.Equal(b.Deadline):
		return a.Deadline.Compare(b.Deadline)
	}
	return cmp.Or(cmp.Compare(mail.GroupPriority(a.Priority), mail.GroupPriority(b.Priority)), cmp.Compare(mail.Fold(a.Title), mail.Fold(b.Title)))
}

// groupTitles are the titles of the groups of the usual order, by group.
var groupTitles = map[string]string{"overdue": i18n.Mark("Overdue|tasks group"), "today": i18n.Mark("Today"), "tomorrow": i18n.Mark("Tomorrow"),
	"this week": i18n.Mark("This week"), "later": i18n.Mark("Later"), "no due date": i18n.Mark("No due date"), "completed": i18n.Mark("Completed|tasks group")}

// groupTasks sorts tasks by urgency, or in the order chosen. Once finished, they are no longer
// pressing.
func groupTasks(lg *i18n.Lang, l []mail.Task, filter mail.FilterTasks, o mail.Order, now time.Time, loc *time.Location) []GroupTasks {
	if o != mail.OrderTasksUsual {
		return sortedTasks(lg, l, o)
	}
	day := midnight(now)
	tomorrow := day.AddDate(0, 0, 1)
	week := day.AddDate(0, 0, 8-((int(day.Weekday())+6)%7+1)) // dimanche soir
	slices.SortStableFunc(l, byDeadline)
	if filter == mail.TasksDone {
		slices.Reverse(l)
		if len(l) == 0 {
			return nil
		}
		return []GroupTasks{{Tasks: l}}
	}
	order := []string{"overdue", "today", "tomorrow", "this week", "later", "no due date", "completed"}
	by := map[string][]mail.Task{}
	for _, t := range l {
		d := midnight(t.Deadline.In(loc))
		g := "later"
		switch {
		case t.Done():
			g = "completed"
		case t.Deadline.IsZero():
			g = "no due date"
		case d.Before(day):
			g = "overdue"
		case d.Equal(day):
			g = "today"
		case d.Equal(tomorrow):
			g = "tomorrow"
		case d.Before(week):
			g = "this week"
		}
		by[g] = append(by[g], t)
	}
	var out []GroupTasks
	for _, g := range order {
		if len(by[g]) > 0 {
			out = append(out, GroupTasks{Title: lg.T(groupTitles[g]), Late: g == "overdue", Tasks: by[g]})
		}
	}
	return out
}

// ListNavView is a row of the lists column.
type ListNavView struct {
	mail.Folder
	Current  bool
	AActions bool
}

func viewNavList(f mail.Folder, current string) ListNavView {
	return ListNavView{Folder: f, Current: f.ID == current, AActions: f.ID != mail.ListTrashTasks && len(actionsFolder(f)) > 0}
}

// loadTasks prepares the module for a list.
func (s *Server) loadTasks(w http.ResponseWriter, r *http.Request, id string, filter mail.FilterTasks) (*TasksView, bool) {
	ctx := r.Context()
	v := &TasksView{View: s.view(w, r), Filter: filter, Loc: s.store.Timezone(ctx), L: lang(r)}
	v.Now = s.now().In(v.Loc)
	v.Module, v.Folder = "taches", mail.Folder{ID: "taches", Name: v.L.T("Tasks")}
	var err error
	if v.Lists, err = s.store.ListsTasks(ctx); err != nil {
		s.failure(w, r, err)
		return nil, false
	}
	for _, l := range v.Lists {
		if l.ID == id {
			v.List = l
		}
	}
	if v.List.ID == "" {
		s.failure(w, r, mail.ErrNotFound)
		return nil, false
	}
	v.Folder.Name = v.List.Name
	if v.InTrash() {
		filter, v.Filter = mail.TasksAll, mail.TasksAll
	}
	l, err := s.store.ListTasks(ctx, id, filter)
	if err != nil {
		s.failure(w, r, err)
		return nil, false
	}
	v.Order = mail.OrderTasksUsual
	if mail.KeepsOrder(id) {
		o, err := s.store.FolderOrder(ctx, id)
		if err != nil {
			s.log.Warn("order of the task list", "err", err)
		}
		v.Order, v.Orders = mail.TaskOrder(o), mail.OrdersTasks()
	}
	v.Groups = groupTasks(v.L, l, filter, v.Order, v.Now, v.Loc)
	return v, true
}

func (s *Server) renderTasks(w http.ResponseWriter, r *http.Request, v *TasksView) {
	if r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-Target") == "lecture" {
		s.render(w, r, "tache-zone", v)
		return
	}
	s.render(w, r, "taches", v)
}

func (s *Server) tasksHome(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, s.prefix+"/taches/l/"+mail.TaskList, http.StatusSeeOther)
}

// list displays a task list.
func (s *Server) listTasks(w http.ResponseWriter, r *http.Request) {
	if v, ok := s.loadTasks(w, r, r.PathValue("liste"), mail.ReadFilterTasks(r.URL.Query().Get("f"))); ok {
		s.renderTasks(w, r, v)
	}
}

// task displays a task.
func (s *Server) task(w http.ResponseWriter, r *http.Request) {
	v, ok := s.loadTasks(w, r, r.PathValue("liste"), mail.ReadFilterTasks(r.URL.Query().Get("f")))
	if !ok {
		return
	}
	t, err := s.store.Task(r.Context(), r.PathValue("id"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	v.Card = t
	s.renderTasks(w, r, v)
}

func (s *Server) formTask(v *TasksView, t mail.Task, newItem bool, action string) *TaskFormView {
	back := s.prefix + "/taches/l/" + url.PathEscape(v.List.ID) + v.Continued()
	if !newItem {
		back = s.prefix + v.Link(t.ID) + v.Continued() // cancel goes back to the task, not to the list
	}
	f := &TaskFormView{Task: t, New: newItem, Action: action, Back: back,
		Statuses: mail.StatusesTask, Priorities: mail.PrioritiesTask, PriorityView: mail.GroupPriority(t.Priority), Files: filesOfRecord(t.Attachments)}
	if !t.Start.IsZero() {
		f.Start = t.Start.In(v.Loc).Format("2006-01-02")
	}
	if !t.Deadline.IsZero() {
		f.Deadline = t.Deadline.In(v.Loc).Format("2006-01-02")
	}
	if !t.Reminder.IsZero() {
		at := t.Reminder.In(v.Loc)
		f.ReminderDay, f.ReminderHour, f.ReminderWas = at.Format("2006-01-02"), at.Format("15:04"), reminderField(at)
	}
	for _, l := range v.Lists {
		if l.ID != mail.ListTrashTasks && !l.Trash && l.Writable() {
			f.Lists = append(f.Lists, l)
		}
	}
	return f
}

// newTask displays the empty form. In a list that is read-only it is a 403 (RFC 9110, 15.5.4), not a 422: a GET has no content
// to process (15.5.21).
func (s *Server) newTask(w http.ResponseWriter, r *http.Request) {
	v, ok := s.loadTasks(w, r, r.PathValue("liste"), mail.ReadFilterTasks(r.URL.Query().Get("f")))
	if !ok {
		return
	}
	if !v.Editable() {
		s.refuseWith(w, r, http.StatusForbidden, lang(r).T("You cannot add a task here."))
		return
	}
	t := mail.Task{ListID: v.List.ID, Status: mail.StatusToDo, Priority: mail.PriorityNormal}
	folder, conv := r.URL.Query().Get("fil"), r.URL.Query().Get("conv")
	var files []FormFile
	if conv != "" {
		var err error
		if files, err = s.fillFromMail(r.Context(), &t, folder, conv); err != nil {
			s.failure(w, r, err)
			return
		}
	}
	// A mail dropped with Shift on a day of Courrier's small calendar: the task is due that day.
	if d, err := time.ParseInLocation("2006-01-02", r.URL.Query().Get("echeance"), v.Loc); err == nil {
		t.Deadline = d
	}
	v.Form = s.formTask(v, t, true, s.prefix+"/taches/l/"+url.PathEscape(v.List.ID))
	if conv != "" {
		v.Form.Back, v.Form.BackPage = s.prefix+"/d/"+url.PathEscape(folder)+"/m/"+url.PathEscape(conv), true
		v.Form.Files = files
	}
	s.renderTasks(w, r, v)
}

// taskFromMailLink opens the task form filled from a conversation.
func (s *Server) taskFromMailLink(folder, conv string) string {
	return s.prefix + "/taches/l/" + mail.TaskList + "/nouvelle?fil=" + url.QueryEscape(folder) + "&conv=" + url.QueryEscape(conv)
}

// fillFromMail fills a new task from the latest message of a conversation, the one a reply would
// answer, and gives the mail's files: as in Classic (ZmCalItem.setFromMailMessage), they go along
// unless unticked. Nothing is written, and the mail keeps its unread state, until the form is sent.
func (s *Server) fillFromMail(ctx context.Context, t *mail.Task, folder, conv string) ([]FormFile, error) {
	m, err := s.mailInFolder(ctx, folder, conv)
	if err != nil {
		return nil, err
	}
	t.Title, t.Description = bareSubject(m.Subject), mailNotes(i18n.From(ctx), m)
	return filesOfMail(m), nil
}

// mailInFolder loads the latest message of a conversation in the folder it is read from: a reply
// of ours, filed in Sent, is not what a task or a filter is about.
func (s *Server) mailInFolder(ctx context.Context, folder, conv string) (*mail.Message, error) {
	f, err := s.store.Thread(ctx, conv, folder)
	if err != nil {
		return nil, err
	}
	last := f.Last()
	for i := len(f.Messages) - 1; i >= 0; i-- {
		if m := &f.Messages[i]; m.FolderID == folder && !m.Draft {
			last = m
			break
		}
	}
	if last == nil {
		return nil, mail.ErrNotFound
	}
	return s.store.Message(mail.WithBody(ctx), last.ID)
}

// bareSubject makes a task title of a subject: no reply or forward marks, within the field's limit.
func bareSubject(subject string) string {
	s := strings.TrimSpace(subject)
	for marked := true; marked; {
		marked = false
		for _, p := range []string{"re:", "fwd:", "fw:", "tr:"} {
			if len(s) >= len(p) && strings.EqualFold(s[:len(p)], p) {
				s, marked = strings.TrimSpace(s[len(p):]), true
			}
		}
	}
	if r := []rune(s); len(r) > 255 {
		s = string(r[:255])
	}
	return s
}

// mailNotes writes a task's notes: where the mail comes from, then what it says, without the
// messages it quotes.
func mailNotes(l *i18n.Lang, m *mail.Message) string {
	body := strings.Join(m.Paragraphs, "\n\n")
	if m.HTML != "" {
		var kept []string
		for _, line := range strings.Split(inText(sanitize(lecture.PolicyCompose, m.HTML)), "\n") {
			if !strings.HasPrefix(line, ">") {
				kept = append(kept, line)
			}
		}
		body = strings.TrimSpace(strings.Join(kept, "\n"))
	}
	return l.Tf("From: %s <%s>\nDate: %s\nSubject: %s", m.From, m.Email, dateAbsolute(l, m.Date), m.Subject) + "\n\n" + body
}

// editTask displays a task's form. In a read-only list: 403 (RFC 9110, 15.5.4), as newTask.
func (s *Server) editTask(w http.ResponseWriter, r *http.Request) {
	v, ok := s.loadTasks(w, r, r.PathValue("liste"), mail.ReadFilterTasks(r.URL.Query().Get("f")))
	if !ok {
		return
	}
	if !v.Editable() {
		s.refuseWith(w, r, http.StatusForbidden, lang(r).T("You cannot edit this task."))
		return
	}
	t, err := s.store.Task(r.Context(), r.PathValue("id"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	t.ListID = v.List.ID
	v.Form = s.formTask(v, *t, false, s.prefix+v.Link(t.ID))
	s.renderTasks(w, r, v)
}

// taskOfForm reads a task and says what is wrong. Status and progress go together: at 100 %, a task
// is finished, and the reverse.
func taskOfForm(r *http.Request, loc *time.Location) (mail.Task, string) {
	l := lang(r)
	field := func(n string) string { return strings.TrimSpace(r.PostFormValue(n)) }
	t := mail.Task{Title: field("titre"), Location: field("lieu"), Description: strings.TrimRight(strings.ReplaceAll(r.PostFormValue("description"), "\r\n", "\n"), " \n"),
		Status: cmp.Or(field("statut"), mail.StatusToDo), Priority: cmp.Or(field("priorite"), mail.PriorityNormal), ListID: field("liste"), Private: r.PostFormValue("prive") != ""}
	t.Files, t.Reuse, t.ReuseSet, _ = filesOfForm(r)
	var err error
	if a := field("avancement"); a != "" {
		if t.Progress, err = strconv.Atoi(a); err != nil || t.Progress < 0 || t.Progress > 100 {
			return t, l.T("Progress goes from 0 to 100.")
		}
	}
	if t.Title == "" {
		return t, l.T("Give the task a title.")
	}
	if utf8.RuneCountInString(t.Title) > 255 || utf8.RuneCountInString(t.Location) > 255 {
		return t, l.T("This text is too long: 255 characters at most.")
	}
	if !slices.ContainsFunc(mail.StatusesTask, func(s struct{ Code, Name string }) bool { return s.Code == t.Status }) ||
		!slices.ContainsFunc(mail.PrioritiesTask, func(s struct{ Code, Name string }) bool { return s.Code == t.Priority }) {
		return t, l.T("This choice is not recognised.")
	}
	for n, d := range map[string]*time.Time{"debut": &t.Start, "echeance": &t.Deadline} {
		if v := field(n); v != "" {
			if *d, err = time.ParseInLocation("2006-01-02", v, loc); err != nil {
				return t, l.T("These dates are not valid.")
			}
		}
	}
	switch day, hour := field("rappel-jour"), field("rappel-heure"); {
	case day == "" && hour == "":
	case day == "" || hour == "":
		return t, l.T("Give the day and time of the reminder.")
	default:
		if t.Reminder, err = time.ParseInLocation("2006-01-02 15:04", day+" "+hour, loc); err != nil {
			return t, l.T("This reminder is not valid.")
		}
	}
	t.ReminderSet = reminderField(t.Reminder) != field("rappel-avant")
	// The server silently erases the start of a task without a due date.
	if !t.Start.IsZero() && t.Deadline.IsZero() {
		return t, l.T("Give a due date: a task keeps no start date without one.")
	}
	if !t.Start.IsZero() && !t.Deadline.IsZero() && t.Deadline.Before(t.Start) {
		return t, l.T("The due date cannot come before the start.")
	}
	switch {
	case t.Status == mail.StatusDone:
		t.Progress = 100
	case t.Progress == 100:
		t.Status = mail.StatusDone
	}
	return t, ""
}

// reminderField is a reminder as the form carries it, to the minute; empty without one.
func reminderField(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02T15:04Z")
}

// keepTyped puts back in a refused form what was typed in its date fields, and the files it had.
func keepTyped(f *TaskFormView, r *http.Request, problem string) {
	f.Start, f.Deadline, f.Error = r.PostFormValue("debut"), r.PostFormValue("echeance"), problem
	f.ReminderDay, f.ReminderHour, f.ReminderWas = r.PostFormValue("rappel-jour"), r.PostFormValue("rappel-heure"), r.PostFormValue("rappel-avant")
	_, _, _, f.Files = filesOfForm(r)
}

// scopeTasks finds what the screen shows: an action coming from a row must neither close the open
// task, nor change the filter.
func scopeTasks(r *http.Request) (opened string, filter mail.FilterTasks) {
	u, err := url.Parse(r.Header.Get("HX-Current-URL"))
	if err != nil {
		return "", mail.TasksToDo
	}
	filter = mail.ReadFilterTasks(u.Query().Get("f"))
	if i := strings.LastIndex(u.Path, "/t/"); i >= 0 {
		id, _, _ := strings.Cut(u.Path[i+3:], "/")
		opened, _ = url.PathUnescape(id)
	}
	return opened, filter
}

// afterTask returns the open task and, out of band, the updated list.
func (s *Server) afterTask(w http.ResponseWriter, r *http.Request, list, opened, address string, filter mail.FilterTasks) {
	v, ok := s.loadTasks(w, r, list, filter)
	if !ok {
		return
	}
	if opened != "" {
		t, err := s.store.Task(r.Context(), opened)
		if err != nil && !errors.Is(err, mail.ErrNotFound) {
			s.failure(w, r, err)
			return
		}
		v.Card = t
	}
	if address != "" {
		w.Header().Set("HX-Push-Url", s.prefix+address+v.Continued())
	}
	s.render(w, r, "taches-apres", v)
}

// saveTask creates a task: by the form, or from a title typed in the list.
func (s *Server) saveTask(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	opened, filter := scopeTasks(r)
	v, ok := s.loadTasks(w, r, r.PathValue("liste"), filter)
	if !ok {
		return
	}
	if !v.Editable() {
		s.refuse(w, r, lang(r).T("You cannot add a task here."))
		return
	}
	t, pattern := taskOfForm(r, v.Loc)
	if pattern == "" && !s.reusesShown(r, reusedIDs(t.Reuse)) {
		pattern = lang(r).T(reusePrivate)
	}
	quick := r.PostFormValue("rapide") != ""
	if t.ListID == "" || !slices.ContainsFunc(v.Lists, func(l mail.Folder) bool {
		return l.ID == t.ListID && l.Writable() && !l.Trash && l.ID != mail.ListTrashTasks
	}) {
		t.ListID = v.List.ID
	}
	if pattern != "" && quick {
		s.refuse(w, r, pattern)
		return
	}
	if pattern != "" {
		v.Form = s.formTask(v, t, true, s.prefix+"/taches/l/"+url.PathEscape(v.List.ID))
		keepTyped(v.Form, r, pattern)
		s.render(w, r, "tache-zone", v)
		return
	}
	id, err := s.store.CreateTask(ctx, t)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if quick {
		announce(w, lang(r).T("Task added."))
		s.afterTask(w, r, v.List.ID, opened, "", filter)
		return
	}
	if t.ListID != v.List.ID {
		s.goTo(w, r, s.prefix+"/taches/l/"+url.PathEscape(t.ListID)+"/t/"+url.PathEscape(id)) // the whole screen follows
		return
	}
	s.afterTask(w, r, t.ListID, id, "/taches/l/"+url.PathEscape(t.ListID)+"/t/"+url.PathEscape(id), filter)
}

// persistTask saves the form of an existing task.
func (s *Server) persistTask(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	_, filter := scopeTasks(r)
	v, ok := s.loadTasks(w, r, r.PathValue("liste"), filter)
	if !ok {
		return
	}
	if !v.Editable() {
		s.refuse(w, r, lang(r).T("You cannot edit this task."))
		return
	}
	t, pattern := taskOfForm(r, v.Loc)
	if pattern == "" && !s.reusesShown(r, reusedIDs(t.Reuse)) {
		pattern = lang(r).T(reusePrivate)
	}
	t.ID = r.PathValue("id")
	to := t.ListID
	if pattern != "" {
		v.Form = s.formTask(v, t, false, s.prefix+v.Link(t.ID))
		keepTyped(v.Form, r, pattern)
		s.render(w, r, "tache-zone", v)
		return
	}
	id, err := s.store.EditTask(ctx, t)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	list := v.List.ID
	if to != "" && to != list && slices.ContainsFunc(v.Lists, func(l mail.Folder) bool {
		return l.ID == to && l.Writable() && !l.Trash && l.ID != mail.ListTrashTasks
	}) {
		if err := s.store.MoveTask(ctx, id, to); err != nil {
			s.failure(w, r, err)
			return
		}
		// To or from a share, Zimbra recreates the task under another identifier, which it does not
		// give.
		address := "/taches/l/" + url.PathEscape(to)
		if !v.List.Link && !slices.ContainsFunc(v.Lists, func(l mail.Folder) bool { return l.ID == to && l.Link }) {
			address += "/t/" + url.PathEscape(id)
		}
		s.goTo(w, r, s.prefix+address) // the whole screen follows
		return
	}
	s.afterTask(w, r, list, id, "/taches/l/"+url.PathEscape(list)+"/t/"+url.PathEscape(id), filter)
}

// taskAttachment serves one of a task's files, as a message's; a private one's as its original.
func (s *Server) taskAttachment(w http.ResponseWriter, r *http.Request) {
	t, err := s.store.Task(r.Context(), r.PathValue("id"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if !s.taskShown(r, t) {
		s.refuseWith(w, r, http.StatusForbidden, lang(r).T("This task is private: its files stay with its owner."))
		return
	}
	p, err := s.store.TaskAttachment(r.Context(), r.PathValue("id"), r.PathValue("part"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.serveAttachment(w, r, p)
}

// announce asks the browser for an announcement. A header stays in ASCII.
func announce(w http.ResponseWriter, text string) {
	w.Header().Set("HX-Trigger", `{"annoncer":`+strconv.QuoteToASCII(text)+`}`)
}

// actTask checks, moves, trashes, restores or labels a task.
func (s *Server) actTask(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	id, list, op := r.PathValue("id"), r.PathValue("liste"), r.PostFormValue("op")
	// Several tasks, from the list's selection: separated by commas, as many as printing reads.
	ids := strings.Split(id, ",")
	if len(ids) > maxSelectedTasks || slices.Contains(ids, "") || len(ids) > 1 && (op == "restaurer" || op == "delete") {
		http.Error(w, lang(r).T("unreadable selection"), http.StatusBadRequest)
		return
	}
	opened, filter := scopeTasks(r)
	v, ok := s.loadTasks(w, r, list, filter)
	if !ok {
		return
	}
	if v.InTrash() {
		if op != "restaurer" && op != "delete" {
			s.refuse(w, r, lang(r).T("Restore this task first."))
			return
		}
	} else if !v.Editable() || ((op == "trash" || op == "move") && !v.CanRemove()) {
		s.refuse(w, r, lang(r).T("You cannot edit this task."))
		return
	}
	address := ""
	after := func(id, newItem string) {
		if opened == id {
			opened = newItem
			address = v.Link(newItem)
			if newItem == "" {
				address = "/taches/l/" + url.PathEscape(list)
			}
		}
	}
	// each runs an action on the tasks one after the other, as far as the first refusal.
	each := func(do func(id string) (string, error)) error {
		for _, id := range ids {
			newItem, err := do(id)
			if err != nil {
				return err
			}
			after(id, newItem)
		}
		return nil
	}
	var err error
	switch op {
	case "terminer":
		done := r.PostFormValue("fait") == "1"
		err = each(func(id string) (string, error) { return s.store.CompleteTask(ctx, id, done) })
	case "trash":
		err = each(func(id string) (string, error) { return "", s.store.TrashTask(ctx, id) })
	case "move":
		target := r.PostFormValue("cible")
		if !slices.ContainsFunc(v.Lists, func(l mail.Folder) bool {
			return l.ID == target && l.Writable() && !l.Trash && l.ID != mail.ListTrashTasks
		}) {
			http.Error(w, lang(r).T("Unknown list."), http.StatusBadRequest)
			return
		}
		err = each(func(id string) (string, error) { return "", s.store.MoveTask(ctx, id, target) })
	case "restaurer":
		err = s.store.MoveTask(ctx, id, mail.TaskList)
		after(id, "")
	case "tag", "!tag":
		target := r.PostFormValue("cible")
		if target == "" {
			http.Error(w, lang(r).T("Missing target."), http.StatusBadRequest)
			return
		}
		if op == "tag" {
			if target, ok = s.tagTyped(w, r, target); !ok {
				return
			}
		}
		for _, id := range ids { // the open task stays open
			if err = s.store.TagTask(ctx, id, target, op == "tag"); err != nil {
				break
			}
		}
	case "delete":
		if err = s.store.DestroyTask(ctx, id); err == nil {
			s.goTo(w, r, s.prefix+"/taches/l/"+url.PathEscape(list))
			return
		}
	default:
		http.Error(w, lang(r).T("Unknown action."), http.StatusBadRequest)
		return
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	l := lang(r)
	announcement := map[string]string{"terminer": i18n.Mark("Task updated."), "trash": i18n.Mark("Task moved to the trash."), "move": i18n.Mark("Task moved."), "restaurer": i18n.Mark("Task restored in Tasks."),
		"tag": i18n.Mark("Label applied."), "!tag": i18n.Mark("Label removed.")}[op]
	if len(ids) > 1 {
		announcement = map[string]string{"terminer": i18n.Mark("%d tasks updated."), "trash": i18n.Mark("%d tasks moved to the trash."), "move": i18n.Mark("%d tasks moved."),
			"tag": i18n.Mark("Label applied to %d tasks."), "!tag": i18n.Mark("Label removed from %d tasks.")}[op]
		announcement = l.Tf(announcement, len(ids))
	} else {
		announcement = l.T(announcement)
	}
	if op == "trash" && v.List.Share {
		announcement = l.T("Task moved to its owner's trash.")
		if len(ids) > 1 {
			announcement = l.Tf("%d tasks moved to the trash of their owner.", len(ids))
		}
	}
	announce(w, announcement)
	s.afterTask(w, r, list, opened, address, filter)
}

// newList creates a task list.
func (s *Server) newList(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	name := strings.TrimSpace(r.PostFormValue("nom"))
	if pattern := nameInvalid(lang(r), name, lang(r).T("Give the list a name."), "/:\"", lang(r).T("A list name cannot contain slashes, colons or quotation marks.")); pattern != "" {
		s.refuse(w, r, pattern)
		return
	}
	if err := s.store.CreateListTasks(r.Context(), name); err != nil {
		s.errorName(w, r, err, lang(r).T("This name is already taken by a list, a folder, an address book or a calendar."))
		return
	}
	s.goTo(w, r, s.prefix+"/taches")
}
