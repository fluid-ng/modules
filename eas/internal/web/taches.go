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
	Lists  []mail.Folder
	List   mail.Folder
	Filter mail.FilterTasks
	Groups []GroupTasks
	Card   *mail.Task
	Form   *TaskFormView
	Done   string
	Loc    *time.Location
	Now    time.Time
}

// TaskFormView is a task's form.
type TaskFormView struct {
	Task         mail.Task
	New          bool
	Action       string
	Back         string
	BackPage     bool // Retour leaves the module: a full page load, not a swap
	Start        string
	Deadline     string
	Lists        []mail.Folder
	Statuses     []struct{ Code, Name string }
	Priorities   []struct{ Code, Name string }
	PriorityView string
	Error        string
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
		return "Aucune tâche à la corbeille."
	case v.Filter == mail.TasksDone:
		return "Aucune tâche terminée."
	case v.Filter == mail.TasksAll:
		return "Aucune tâche dans cette liste."
	}
	return "Rien à faire pour l’instant."
}

// InLate tells whether a task should have been finished.
func (v TasksView) InLate(t mail.Task) bool {
	return !t.Done() && !t.Deadline.IsZero() && midnight(t.Deadline.In(v.Loc)).Before(midnight(v.Now))
}

var daysShort = [...]string{"dim.", "lun.", "mar.", "mer.", "jeu.", "ven.", "sam."}

// WhenTask says a date the way one would say it: today, tomorrow, Tuesday the 12th.
func (v TasksView) WhenTask(d time.Time) string {
	d = d.In(v.Loc)
	switch n := int(midnight(d).Sub(midnight(v.Now)).Round(24*time.Hour) / (24 * time.Hour)); {
	case n == 0:
		return "Aujourd’hui"
	case n == 1:
		return "Demain"
	case n == -1:
		return "Hier"
	case n > 1 && n < 7:
		return fmt.Sprintf("%s %d", daysShort[d.Weekday()], d.Day())
	}
	if d.Year() != v.Now.Year() {
		return fmt.Sprintf("%d %s %d", d.Day(), namesMonth[d.Month()-1], d.Year())
	}
	return fmt.Sprintf("%d %s", d.Day(), namesMonth[d.Month()-1])
}

// InProgress tells whether a progress value is worth displaying.
func (v TasksView) InProgress(t mail.Task) bool { return t.Progress > 0 && t.Progress < 100 }

// groupTasks sorts tasks by urgency. Once finished, they are no longer pressing.
func groupTasks(l []mail.Task, filter mail.FilterTasks, now time.Time, loc *time.Location) []GroupTasks {
	day := midnight(now)
	tomorrow := day.AddDate(0, 0, 1)
	week := day.AddDate(0, 0, 8-((int(day.Weekday())+6)%7+1)) // dimanche soir
	slices.SortStableFunc(l, func(a, b mail.Task) int {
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
	})
	if filter == mail.TasksDone {
		slices.Reverse(l)
		if len(l) == 0 {
			return nil
		}
		return []GroupTasks{{Tasks: l}}
	}
	order := []string{"En retard", "Aujourd’hui", "Demain", "Cette semaine", "Plus tard", "Sans échéance", "Terminées"}
	by := map[string][]mail.Task{}
	for _, t := range l {
		d := midnight(t.Deadline.In(loc))
		g := "Plus tard"
		switch {
		case t.Done():
			g = "Terminées"
		case t.Deadline.IsZero():
			g = "Sans échéance"
		case d.Before(day):
			g = "En retard"
		case d.Equal(day):
			g = "Aujourd’hui"
		case d.Equal(tomorrow):
			g = "Demain"
		case d.Before(week):
			g = "Cette semaine"
		}
		by[g] = append(by[g], t)
	}
	var out []GroupTasks
	for _, g := range order {
		if len(by[g]) > 0 {
			out = append(out, GroupTasks{Title: g, Late: g == "En retard", Tasks: by[g]})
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
	v := &TasksView{View: s.view(w, r), Filter: filter, Loc: s.store.Timezone(ctx)}
	v.Now = s.now().In(v.Loc)
	v.Module, v.Folder = "taches", mail.Folder{ID: "taches", Name: "Tâches"}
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
	v.Groups = groupTasks(l, filter, v.Now, v.Loc)
	return v, true
}

func (s *Server) renderTasks(w http.ResponseWriter, r *http.Request, v *TasksView) {
	if r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-Target") == "lecture" {
		s.render(w, "tache-zone", v)
		return
	}
	s.render(w, "taches", v)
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
		Statuses: mail.StatusesTask, Priorities: mail.PrioritiesTask, PriorityView: mail.GroupPriority(t.Priority)}
	if !t.Start.IsZero() {
		f.Start = t.Start.In(v.Loc).Format("2006-01-02")
	}
	if !t.Deadline.IsZero() {
		f.Deadline = t.Deadline.In(v.Loc).Format("2006-01-02")
	}
	for _, l := range v.Lists {
		if l.ID != mail.ListTrashTasks && !l.Trash && l.Writable() {
			f.Lists = append(f.Lists, l)
		}
	}
	return f
}

// newTask displays the empty form.
func (s *Server) newTask(w http.ResponseWriter, r *http.Request) {
	v, ok := s.loadTasks(w, r, r.PathValue("liste"), mail.ReadFilterTasks(r.URL.Query().Get("f")))
	if !ok {
		return
	}
	if !v.Editable() {
		s.refuse(w, r, "Vous ne pouvez pas ajouter de tâche ici.")
		return
	}
	t := mail.Task{ListID: v.List.ID, Status: mail.StatusToDo, Priority: mail.PriorityNormal}
	folder, conv := r.URL.Query().Get("fil"), r.URL.Query().Get("conv")
	if conv != "" {
		if err := s.fillFromMail(r.Context(), &t, folder, conv); err != nil {
			s.failure(w, r, err)
			return
		}
	}
	v.Form = s.formTask(v, t, true, s.prefix+"/taches/l/"+url.PathEscape(v.List.ID))
	if conv != "" {
		v.Form.Back, v.Form.BackPage = s.prefix+"/d/"+url.PathEscape(folder)+"/m/"+url.PathEscape(conv), true
	}
	s.renderTasks(w, r, v)
}

// taskFromMailLink opens the task form filled from a conversation.
func (s *Server) taskFromMailLink(folder, conv string) string {
	return s.prefix + "/taches/l/" + mail.TaskList + "/nouvelle?fil=" + url.QueryEscape(folder) + "&conv=" + url.QueryEscape(conv)
}

// fillFromMail fills a new task from the latest message of a conversation, the one a reply would
// answer. Nothing is written, and the mail keeps its unread state, until the form is sent.
func (s *Server) fillFromMail(ctx context.Context, t *mail.Task, folder, conv string) error {
	m, err := s.mailInFolder(ctx, folder, conv)
	if err != nil {
		return err
	}
	t.Title, t.Description = bareSubject(m.Subject), mailNotes(m)
	return nil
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
	return s.store.Message(ctx, last.ID)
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
func mailNotes(m *mail.Message) string {
	body := strings.Join(m.Paragraphs, "\n\n")
	if m.HTML != "" {
		var kept []string
		for _, line := range strings.Split(inText(sanitize(policyCompose, m.HTML)), "\n") {
			if !strings.HasPrefix(line, ">") {
				kept = append(kept, line)
			}
		}
		body = strings.TrimSpace(strings.Join(kept, "\n"))
	}
	return "De : " + m.From + " <" + m.Email + ">\nDate : " + dateAbsolute(m.Date) + "\nObjet : " + m.Subject + "\n\n" + body
}

// editTask displays a task's form.
func (s *Server) editTask(w http.ResponseWriter, r *http.Request) {
	v, ok := s.loadTasks(w, r, r.PathValue("liste"), mail.ReadFilterTasks(r.URL.Query().Get("f")))
	if !ok {
		return
	}
	if !v.Editable() {
		s.refuse(w, r, "Vous ne pouvez pas modifier cette tâche.")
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
	field := func(n string) string { return strings.TrimSpace(r.PostFormValue(n)) }
	t := mail.Task{Title: field("titre"), Location: field("lieu"), Description: strings.TrimRight(strings.ReplaceAll(r.PostFormValue("description"), "\r\n", "\n"), " \n"),
		Status: cmp.Or(field("statut"), mail.StatusToDo), Priority: cmp.Or(field("priorite"), mail.PriorityNormal), ListID: field("liste"), Private: r.PostFormValue("prive") != ""}
	var err error
	if a := field("avancement"); a != "" {
		if t.Progress, err = strconv.Atoi(a); err != nil || t.Progress < 0 || t.Progress > 100 {
			return t, "L’avancement va de 0 à 100."
		}
	}
	if t.Title == "" {
		return t, "Donnez un titre à la tâche."
	}
	if utf8.RuneCountInString(t.Title) > 255 || utf8.RuneCountInString(t.Location) > 255 {
		return t, "Ce texte est trop long : 255 caractères au plus."
	}
	if !slices.ContainsFunc(mail.StatusesTask, func(s struct{ Code, Name string }) bool { return s.Code == t.Status }) ||
		!slices.ContainsFunc(mail.PrioritiesTask, func(s struct{ Code, Name string }) bool { return s.Code == t.Priority }) {
		return t, "Ce choix n’est pas reconnu."
	}
	for n, d := range map[string]*time.Time{"debut": &t.Start, "echeance": &t.Deadline} {
		if v := field(n); v != "" {
			if *d, err = time.ParseInLocation("2006-01-02", v, loc); err != nil {
				return t, "Ces dates ne sont pas valides."
			}
		}
	}
	// The server silently erases the start of a task without a due date.
	if !t.Start.IsZero() && t.Deadline.IsZero() {
		return t, "Indiquez une échéance : une tâche ne garde pas de date de début sans elle."
	}
	if !t.Start.IsZero() && !t.Deadline.IsZero() && t.Deadline.Before(t.Start) {
		return t, "L’échéance ne peut pas précéder le début."
	}
	switch {
	case t.Status == mail.StatusDone:
		t.Progress = 100
	case t.Progress == 100:
		t.Status = mail.StatusDone
	}
	return t, ""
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
	s.render(w, "taches-apres", v)
}

// saveTask creates a task: by the form, or from a title typed in the list.
func (s *Server) saveTask(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	opened, filter := scopeTasks(r)
	v, ok := s.loadTasks(w, r, r.PathValue("liste"), filter)
	if !ok {
		return
	}
	if !v.Editable() {
		s.refuse(w, r, "Vous ne pouvez pas ajouter de tâche ici.")
		return
	}
	t, pattern := taskOfForm(r, v.Loc)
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
		v.Form.Start, v.Form.Deadline, v.Form.Error = r.PostFormValue("debut"), r.PostFormValue("echeance"), pattern
		s.render(w, "tache-zone", v)
		return
	}
	id, err := s.store.CreateTask(ctx, t)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if quick {
		announce(w, "Tâche ajoutée.")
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
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	_, filter := scopeTasks(r)
	v, ok := s.loadTasks(w, r, r.PathValue("liste"), filter)
	if !ok {
		return
	}
	if !v.Editable() {
		s.refuse(w, r, "Vous ne pouvez pas modifier cette tâche.")
		return
	}
	t, pattern := taskOfForm(r, v.Loc)
	t.ID = r.PathValue("id")
	to := t.ListID
	if pattern != "" {
		v.Form = s.formTask(v, t, false, s.prefix+v.Link(t.ID))
		v.Form.Start, v.Form.Deadline, v.Form.Error = r.PostFormValue("debut"), r.PostFormValue("echeance"), pattern
		s.render(w, "tache-zone", v)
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

// announce asks the browser for an announcement. A header stays in ASCII.
func announce(w http.ResponseWriter, text string) {
	w.Header().Set("HX-Trigger", `{"annoncer":`+strconv.QuoteToASCII(text)+`}`)
}

// actTask checks, moves, trashes or restores a task.
func (s *Server) actTask(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	id, list, op := r.PathValue("id"), r.PathValue("liste"), r.PostFormValue("op")
	opened, filter := scopeTasks(r)
	v, ok := s.loadTasks(w, r, list, filter)
	if !ok {
		return
	}
	if v.InTrash() {
		if op != "restaurer" && op != "delete" {
			s.refuse(w, r, "Restaurez d’abord cette tâche.")
			return
		}
	} else if !v.Editable() || ((op == "trash" || op == "move") && !v.CanRemove()) {
		s.refuse(w, r, "Vous ne pouvez pas modifier cette tâche.")
		return
	}
	address := ""
	after := func(newItem string) {
		if opened == id {
			opened = newItem
			address = v.Link(newItem)
			if newItem == "" {
				address = "/taches/l/" + url.PathEscape(list)
			}
		}
	}
	var err error
	switch op {
	case "terminer":
		var newItem string
		newItem, err = s.store.CompleteTask(ctx, id, r.PostFormValue("fait") == "1")
		after(newItem)
	case "trash":
		err = s.store.TrashTask(ctx, id)
		after("")
	case "move":
		target := r.PostFormValue("cible")
		if !slices.ContainsFunc(v.Lists, func(l mail.Folder) bool {
			return l.ID == target && l.Writable() && !l.Trash && l.ID != mail.ListTrashTasks
		}) {
			http.Error(w, "liste inconnue", http.StatusBadRequest)
			return
		}
		err = s.store.MoveTask(ctx, id, target)
		after("")
	case "restaurer":
		err = s.store.MoveTask(ctx, id, mail.TaskList)
		after("")
	case "delete":
		if err = s.store.DestroyTask(ctx, id); err == nil {
			s.goTo(w, r, s.prefix+"/taches/l/"+url.PathEscape(list))
			return
		}
	default:
		http.Error(w, "action inconnue", http.StatusBadRequest)
		return
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	announcement := map[string]string{"terminer": "Tâche mise à jour.", "trash": "Tâche mise à la corbeille.", "move": "Tâche déplacée.", "restaurer": "Tâche restaurée dans Tâches."}[op]
	if op == "trash" && v.List.Share {
		announcement = "Tâche mise à la corbeille de son propriétaire."
	}
	announce(w, announcement)
	s.afterTask(w, r, list, opened, address, filter)
}

// newList creates a task list.
func (s *Server) newList(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	name := strings.TrimSpace(r.PostFormValue("nom"))
	if pattern := nameInvalid(name, "Donnez un nom à la liste.", "/:\"", "Un nom de liste ne peut contenir ni /, ni :, ni guillemets."); pattern != "" {
		s.refuse(w, r, pattern)
		return
	}
	if err := s.store.CreateListTasks(r.Context(), name); err != nil {
		s.errorName(w, r, err, "Ce nom est déjà pris par une liste, un dossier, un carnet ou un agenda.")
		return
	}
	s.goTo(w, r, s.prefix+"/taches")
}
