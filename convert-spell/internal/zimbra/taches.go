// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// For Zimbra, a task is a calendar item: same requests (CreateTask, ModifyTask), same invitation
// behind. Two differences matter, noted in CalendarUtils and ToXML: the due date is read in « e »
// without the extra day of events, and a task may have no date at all.

const viewTasks = "task"

// statusesOpened: everything but completed. The filter is done on the server side, on
// allowableTaskStatus.
const statusesOpened = "NEED,INPR,WAITING,DEFERRED"

// taskZ is a task in a search. The due date arrives only on its occurrence.
type taskZ struct {
	ID       string `json:"id"`
	InvID    string `json:"invId"`
	Name     string `json:"name"`
	Loc      string `json:"loc"`
	Status   string `json:"status"`
	Class    string `json:"class"`
	Priority whole  `json:"priority"`
	Percent  whole  `json:"percentComplete"`
	AllDay   flag   `json:"allDay"`
	Recur    flag   `json:"recur"`
	TN       string `json:"tn"`
	Inst     []struct {
		Due     whole  `json:"dueDate"`
		TzoDue  *whole `json:"tzoDue"` // on the day; 0 is a real value
		Percent whole  `json:"percentComplete"`
	} `json:"inst"`
}

// dayOfTask reads a due date. On the day, it arrives in milliseconds: with tzoDue, we land back on
// midnight UTC of its date, whatever the server's time zone.
func dayOfTask(ms int64, tzo *whole, day bool, loc *time.Location) time.Time {
	t := time.UnixMilli(ms).In(loc)
	if day && tzo != nil {
		u := time.UnixMilli(ms + int64(*tzo)).UTC()
		return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, loc)
	}
	if day {
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
	}
	return t
}

func priorityOf(p whole) string {
	if p == 0 {
		return mail.PriorityNormal
	}
	return strconv.Itoa(int(p))
}

func (z *taskZ) toTask(list string, loc *time.Location) mail.Task {
	t := mail.Task{ID: z.InvID, ListID: list, Title: z.Name, Location: z.Loc, Status: cmp.Or(z.Status, mail.StatusToDo), Priority: priorityOf(z.Priority),
		Progress: int(z.Percent), Recurring: bool(z.Recur), Private: z.Class == "PRI"}
	if len(z.Inst) > 0 {
		i := z.Inst[0]
		if i.Due != 0 {
			t.Deadline = dayOfTask(int64(i.Due), i.TzoDue, bool(z.AllDay), loc)
		}
		if i.Percent != 0 {
			t.Progress = int(i.Percent)
		}
	}
	return t
}

func (c *compZ) toTask(id string, loc *time.Location) mail.Task {
	day := bool(c.AllDay)
	t := mail.Task{ID: id, ListID: c.Folder, Title: c.Name, Location: c.Loc, Description: c.Desc.V.Content, Status: cmp.Or(c.Status, mail.StatusToDo),
		Priority: priorityOf(c.Priority), Progress: int(c.Percent), Recurring: c.Recur.Ok, Private: c.Class == "PRI"}
	if c.S.Ok {
		t.Start = readDate(c.S.V, loc, day)
	}
	if c.E.Ok {
		t.Deadline = readDate(c.E.V, loc, day)
	}
	if c.Completed != "" {
		t.Finished = readDate(dtZ{D: c.Completed}, loc, false).In(loc)
	}
	if abs := c.Alarm.V.Trigger.V.Abs; abs.Ok {
		t.Reminder = readDate(abs.V, loc, false).In(loc)
	}
	return t
}

// taskAlarms writes a task's alarms as Classic does (ZmCalItem._setAlarmData, with
// _useAbsoluteReminder): one per action, all at the same time, in UTC. The screen's always, and the
// record's email ones kept, which Classic offers; without a time, none at all.
func taskAlarms(comp, rawSource map[string]any, at time.Time) {
	delete(comp, "alarm")
	if at.IsZero() {
		return
	}
	trigger := map[string]any{"abs": map[string]any{"d": at.UTC().Format("20060102T150405Z")}}
	alarms := []any{map[string]any{"action": "DISPLAY", "trigger": trigger}}
	for _, a := range elements(rawSource["alarm"]) {
		if a["action"] == "EMAIL" {
			kept := maps.Clone(a)
			kept["trigger"] = trigger
			alarms = append(alarms, kept)
		}
	}
	comp["alarm"] = alarms
}

// ListsTasks gives the lists, those shared with the account, then the trash.
func (s *Store) ListsTasks(ctx context.Context) ([]mail.Folder, error) {
	var rep struct {
		Folder []folderZ `json:"folder"`
	}
	if err := s.call(ctx, "GetFolder", map[string]any{"_jsns": nsMail, "view": viewTasks, "tr": 1}, &rep); err != nil {
		return nil, err
	}
	personal := []mail.Folder{{ID: mail.TaskList, Name: i18n.From(ctx).T("Tasks"), Icon: "tache", View: viewTasks}}
	var shares []mail.Folder
	var walk func(d *folderZ, prof int)
	walk = func(d *folderZ, prof int) {
		for i := range d.Folder {
			e := &d.Folder[i]
			if e.ID == idTrash {
				continue // a deleted list is no longer an active list: see trashed
			}
			if e.View == viewTasks && e.ID != mail.TaskList {
				personal = append(personal, mail.Folder{ID: e.ID, Name: e.Name, Short: e.Name, Icon: "folder", Depth: prof, View: viewTasks})
			}
			walk(e, prof+1)
		}
		for i := range d.Link {
			l := &d.Link[i]
			if l.View == viewTasks && !bool(l.Broken) {
				shares = append(shares, mail.Folder{ID: l.ID, Name: l.Name, Short: l.Name, Icon: "user", Share: true, Link: true, Owner: l.Owner,
					Rights: l.Perm, View: viewTasks, Remote: l.ZID + ":" + strconv.Itoa(int(l.RID))})
			}
		}
	}
	if len(rep.Folder) > 0 {
		walk(&rep.Folder[0], 0)
	}
	out := append(personal, shares...)
	out = append(out, mail.Folder{ID: mail.ListTrashTasks, Name: i18n.From(ctx).T("Trash"), Icon: "trash", View: viewTasks})
	out = append(out, trashed(&rep, viewTasks)...)
	if len(rep.Folder) > 0 {
		colorFolders(out, &rep.Folder[0])
	}
	return out, nil
}

// CreateListTasks adds a list at the root.
func (s *Store) CreateListTasks(ctx context.Context, name string) error {
	return errorFolder(s.call(ctx, "CreateFolder", map[string]any{"_jsns": nsMail, "folder": map[string]any{
		"name": name, "l": idRoot, "view": viewTasks}}, nil))
}

// ListTasks reads a list. list comes from the server, never from the request as is.
func (s *Store) ListTasks(ctx context.Context, list string, filter mail.FilterTasks) ([]mail.Task, error) {
	loc := s.Timezone(ctx)
	var out []mail.Task
	tags := tagReader{s: s}
	// Sorted, so that two pages do not overlap; the displayed order is decided above.
	for offset := 0; offset < 5000; offset += 500 {
		var rep struct {
			Task []taskZ `json:"task"`
			More flag    `json:"more"`
		}
		body := map[string]any{"_jsns": nsMail, "types": "task", "sortBy": "dateAsc", "limit": 500, "offset": offset, "query": "inid:" + list}
		switch filter {
		case mail.TasksToDo:
			body["allowableTaskStatus"] = statusesOpened
		case mail.TasksDone:
			body["allowableTaskStatus"] = mail.StatusDone
		}
		if err := s.call(ctx, "Search", body, &rep); err != nil {
			return nil, err
		}
		for i := range rep.Task {
			t := rep.Task[i].toTask(list, loc)
			var err error
			if t.Tags, err = tags.read(ctx, rep.Task[i].TN); err != nil {
				return nil, err
			}
			// CompleteTaskInstance advances the invitation's date, not the rule's: for a series,
			// only the record says the next due date.
			if bool(rep.Task[i].Recur) {
				if c, _, _, err := s.card(ctx, t.ID); err == nil {
					t.Deadline = c.toTask(t.ID, loc).Deadline
				}
			}
			out = append(out, t)
		}
		if !rep.More {
			break
		}
	}
	return out, nil
}

// Task reads a whole task.
func (s *Store) Task(ctx context.Context, id string) (*mail.Task, error) {
	c, _, mp, err := s.card(ctx, id)
	if err != nil {
		return nil, err
	}
	t := c.toTask(id, s.Timezone(ctx))
	if t.Description == "" {
		t.Description = textPlain(mp)
	}
	t.Attachments = eventAttachments(i18n.From(ctx), mp)
	if t.Tags, err = (&tagReader{s: s}).read(ctx, c.TN); err != nil {
		return nil, err
	}
	return &t, nil
}

// TaskAttachment returns a file of the task's invitation, as an event's.
func (s *Store) TaskAttachment(ctx context.Context, id, part string) (*mail.AttachmentBlob, error) {
	return s.AttachmentBlob(ctx, id, part)
}

// TaskOriginal reads the task raw, as the server keeps it (ContentServlet, id apptId-invId).
func (s *Store) TaskOriginal(ctx context.Context, id string) (*mail.AttachmentBlob, error) {
	return s.rawSource(ctx, id)
}

func componentTask(t *mail.Task, loc *time.Location) map[string]any {
	class := "PUB"
	if t.Private {
		class = "PRI"
	}
	c := map[string]any{"name": t.Title, "loc": t.Location, "status": t.Status, "priority": t.Priority, "percentComplete": strconv.Itoa(t.Progress),
		"class": class, "allDay": 1}
	if !t.Start.IsZero() {
		c["s"] = map[string]any{"d": t.Start.In(loc).Format("20060102")}
	}
	if !t.Deadline.IsZero() {
		c["e"] = map[string]any{"d": t.Deadline.In(loc).Format("20060102")}
	}
	return c
}

func messageTask(t *mail.Task, comp map[string]any) map[string]any {
	m := map[string]any{"su": content{t.Title}, "inv": map[string]any{"comp": []any{comp}},
		"mp": []any{map[string]any{"ct": "text/plain", "content": content{t.Description}}}}
	if t.ListID != "" {
		m["l"] = t.ListID
	}
	return m
}

// CreateTask adds a task, with its uploads and the parts of a mail it carries, as Classic does
// for a task made from a mail (ZmCalItem.setFromMailMessage).
func (s *Store) CreateTask(ctx context.Context, t mail.Task) (string, error) {
	var rep struct {
		InvID string `json:"invId"`
	}
	comp := componentTask(&t, s.Timezone(ctx))
	if !t.Done() {
		taskAlarms(comp, nil, t.Reminder)
	}
	m := messageTask(&t, comp)
	if a := attachNode(t.Files, t.Reuse, t.ReuseSet, nil, ""); a != nil {
		m["attach"] = a
	}
	err := s.call(ctx, "CreateTask", map[string]any{"_jsns": nsMail, "m": m}, &rep)
	return rep.InvID, err
}

func sameDay(a, b time.Time, loc *time.Location) bool {
	if a.IsZero() || b.IsZero() {
		return a.IsZero() == b.IsZero()
	}
	return a.In(loc).Format("20060102") == b.In(loc).Format("20060102")
}

// patchTask gives back to a rewritten task what the screen does not show or did not change:
// ModifyTask replaces everything, and a date to the hour, set by another client, must survive.
func patchTask(c, rawSource map[string]any, old, t *mail.Task, loc *time.Location) {
	if sameDay(old.Start, t.Start, loc) && sameDay(old.Deadline, t.Deadline, loc) {
		for _, k := range []string{"s", "e", "allDay"} {
			delete(c, k)
			if v, ok := rawSource[k]; ok {
				c[k] = v
			}
		}
	}
	for _, k := range []string{"or", "at", "alarm", "recur", "category", "comment", "contact", "geo", "url", "xprop"} {
		if v, ok := rawSource[k]; ok {
			c[k] = v
		}
	}
	if mail.GroupPriority(old.Priority) == mail.GroupPriority(t.Priority) {
		if v, ok := rawSource["priority"]; ok {
			c["priority"] = v
		}
	}
	if !t.Private && fieldText(rawSource, "class") == "CON" {
		c["class"] = "CON"
	}
	// Completed, it keeps its end date; reopened, the server erases it for lack of receiving it.
	if v, ok := rawSource["completed"]; ok && t.Done() && old.Done() {
		c["completed"] = v
	}
}

func (s *Store) writeTask(ctx context.Context, c *compZ, rawSource map[string]any, mp []partZ, t *mail.Task) (string, error) {
	loc := s.Timezone(ctx)
	old := c.toTask(t.ID, loc)
	if old.Description == "" {
		old.Description = textPlain(mp)
	}
	// Without a due date, the server erases the start, and with it the repetition of a series.
	if c.Recur.Ok && t.Deadline.IsZero() {
		t.Start, t.Deadline = old.Start, old.Deadline
	}
	comp := componentTask(t, loc)
	patchTask(comp, rawSource, &old, t, loc)
	// Completed, a task reminds of nothing: Classic drops its alarm then (bug 51913).
	if t.Done() {
		t.ReminderSet, t.Reminder = true, time.Time{}
	}
	if t.ReminderSet {
		taskAlarms(comp, rawSource, t.Reminder)
	}
	m := messageTask(t, comp)
	delete(m, "l") // changer de liste passe par MoveTask
	descriptionHTML(m, rawSource, &mail.Event{Description: old.Description}, &mail.Event{Description: t.Description})
	// The message is rebuilt from the request: an attachment not cited there disappears. Unless
	// the form chose, the record keeps its own: a task checked in the list keeps them.
	if a := attachNode(t.Files, t.Reuse, t.ReuseSet, attachmentsOf(mp, t.ID), t.ID); a != nil {
		m["attach"] = a
	}
	var rep struct {
		InvID string `json:"invId"`
	}
	if err := s.call(ctx, "ModifyTask", map[string]any{"_jsns": nsMail, "id": t.ID, "comp": 0, "m": m}, &rep); err != nil {
		return "", err
	}
	return cmp.Or(rep.InvID, t.ID), nil
}

// EditTask saves a task from its original record.
func (s *Store) EditTask(ctx context.Context, t mail.Task) (string, error) {
	c, rawSource, mp, err := s.card(ctx, t.ID)
	if err != nil {
		return "", err
	}
	// The form must not end a series for good: see CompleteTask.
	if c.Recur.Ok && t.Done() && c.Status != mail.StatusDone {
		t.Status, t.Progress = cmp.Or(c.Status, mail.StatusToDo), int(c.Percent)
		if _, err := s.writeTask(ctx, c, rawSource, mp, &t); err != nil {
			return "", err
		}
		return s.CompleteTask(ctx, t.ID, true)
	}
	return s.writeTask(ctx, c, rawSource, mp, &t)
}

// CompleteTask checks or unchecks a task. For a repeated task, Zimbra closes the current occurrence
// and advances the series: modifying it would end it for good. At the last date, the series
// disappears, replaced by its completed copy.
func (s *Store) CompleteTask(ctx context.Context, id string, done bool) (string, error) {
	c, rawSource, mp, err := s.card(ctx, id)
	if err != nil {
		return "", err
	}
	if start := elements(rawSource["s"]); done && c.Recur.Ok && len(start) > 0 {
		if err := s.call(ctx, "CompleteTaskInstance", map[string]any{"_jsns": nsMail, "id": itemOfInvite(id), "exceptId": start[0]}, nil); err != nil {
			return "", err
		}
		if _, _, _, err := s.card(ctx, id); errors.Is(err, mail.ErrNotFound) {
			return "", nil
		}
		return id, nil
	}
	t := c.toTask(id, s.Timezone(ctx))
	if t.Description == "" {
		t.Description = textPlain(mp)
	}
	t.Status, t.Progress = mail.StatusToDo, 0
	if done {
		t.Status, t.Progress = mail.StatusDone, 100
	}
	return s.writeTask(ctx, c, rawSource, mp, &t)
}

// itemOfInvite removes the invitation from an « élément-invitation » identifier, a task's or an
// event's. In a share, it
// starts with the account identifier, which also contains dashes.
func itemOfInvite(id string) string {
	if i := strings.LastIndexByte(id, '-'); i > strings.LastIndexByte(id, ':') {
		return id[:i]
	}
	return id
}

func (s *Store) actOnTask(ctx context.Context, id, op string, plus map[string]any) error {
	action := map[string]any{"id": itemOfInvite(id), "op": op}
	for k, v := range plus {
		action[k] = v
	}
	return s.call(ctx, "ItemAction", map[string]any{"_jsns": nsMail, "action": action}, nil)
}

// TagEvent sets or removes a label on the event: on its item, so on the whole series.
func (s *Store) TagEvent(ctx context.Context, id, tag string, set bool) error {
	return s.actOnTask(ctx, id, map[bool]string{true: "tag", false: "!tag"}[set], map[string]any{"tn": tag})
}

// TagTask sets or removes a label on the task, the whole series for a repeated one.
func (s *Store) TagTask(ctx context.Context, id, tag string, set bool) error {
	return s.actOnTask(ctx, id, map[bool]string{true: "tag", false: "!tag"}[set], map[string]any{"tn": tag})
}

// MoveTask moves a task to another list.
func (s *Store) MoveTask(ctx context.Context, id, list string) error {
	return s.actOnTask(ctx, id, "move", map[string]any{"l": list})
}

// TrashTask puts a task in the trash: it can be retrieved from there.
func (s *Store) TrashTask(ctx context.Context, id string) error {
	return s.actOnTask(ctx, id, "trash", nil)
}

// DestroyTask deletes a task for good.
func (s *Store) DestroyTask(ctx context.Context, id string) error {
	return s.actOnTask(ctx, id, "delete", nil)
}
