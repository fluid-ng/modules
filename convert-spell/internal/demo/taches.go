// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"cmp"
	"context"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func listsDemo() []mail.Folder {
	return []mail.Folder{
		{ID: mail.TaskList, Name: "Tâches", Icon: "tache", View: "task"},
		// A free color, as Classic's « Plus de couleurs » leaves it.
		{ID: "259", Name: "Maison", Short: "Maison", Icon: "folder", View: "task", Color: "cyan", RGB: "#14b8a6"},
	}
}

// tasksDemo covers the cases of the list: overdue, due today, undated, important, in progress.
func tasksDemo(now time.Time) []mail.Task {
	j := func(n int) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day()+n, 0, 0, 0, 0, now.Location())
	}
	return []mail.Task{
		{ID: "t1", ListID: mail.TaskList, Title: "Envoyer le bilan du trimestre", Status: mail.StatusInProgress, Priority: mail.PriorityHigh, Progress: 60, Deadline: j(-2), Description: "Reprendre les chiffres de la comptabilité.",
			Tags: []mail.Tag{{Name: "Finance", Color: "orange"}}},
		{ID: "t2", ListID: mail.TaskList, Title: "Rappeler Claire pour le contrat", Status: mail.StatusToDo, Priority: mail.PriorityNormal, Deadline: j(0),
			Reminder: now.Add(20 * time.Minute).Truncate(time.Minute)},
		{ID: "t3", ListID: mail.TaskList, Title: "Préparer la réunion de rentrée", Status: mail.StatusToDo, Priority: mail.PriorityNormal, Start: j(0), Deadline: j(1), Location: "Grande salle"},
		{ID: "t4", ListID: mail.TaskList, Title: "Renouveler le certificat du site", Status: mail.StatusWaiting, Priority: mail.PriorityHigh, Deadline: j(12)},
		{ID: "t5", ListID: mail.TaskList, Title: "Trier les archives du service", Status: mail.StatusToDo, Priority: mail.PriorityLow},
		{ID: "t6", ListID: mail.TaskList, Title: "Commander les badges", Status: mail.StatusDone, Priority: mail.PriorityNormal, Progress: 100, Deadline: j(-5), Finished: j(-6)},
		{ID: "t7", ListID: "259", Title: "Prendre rendez-vous chez le dentiste", Status: mail.StatusToDo, Priority: mail.PriorityNormal, Deadline: j(4)},
	}
}

// ListsTasks gives the lists, then the trash.
func (s *Store) ListsTasks(context.Context) ([]mail.Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out, trashed []mail.Folder
	for _, d := range s.folders {
		switch {
		case d.View != "task":
		case d.Trash:
			trashed = append(trashed, d)
		default:
			out = append(out, d)
		}
	}
	out = append(out, mail.Folder{ID: mail.ListTrashTasks, Name: "Corbeille", Icon: "trash", View: "task"})
	return append(out, trashed...), nil
}

// CreateListTasks adds a list.
func (s *Store) CreateListTasks(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nameTaken(name, "", "") {
		return mail.ErrExistsAlready
	}
	f := mail.Folder{ID: s.newID(), Name: name, Short: name, Icon: "folder", View: "task"}
	s.parents[f.ID] = ""
	s.folders = append(s.folders, f)
	return nil
}

// ListTasks reads a list.
func (s *Store) ListTasks(_ context.Context, list string, filter mail.FilterTasks) ([]mail.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []mail.Task
	for _, t := range s.tasks {
		if t.ListID == list && (filter == mail.TasksAll || t.Done() == (filter == mail.TasksDone)) {
			out = append(out, t)
		}
	}
	return out, nil
}

func (s *Store) indexTask(id string) int {
	return slices.IndexFunc(s.tasks, func(t mail.Task) bool { return t.ID == id })
}

// Task reads a task.
func (s *Store) Task(_ context.Context, id string) (*mail.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexTask(id)
	if i < 0 {
		return nil, mail.ErrNotFound
	}
	t := s.tasks[i]
	return &t, nil
}

// CreateTask adds a task.
func (s *Store) CreateTask(ctx context.Context, t mail.Task) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t.ID = "t" + s.newID()
	t.ListID = cmp.Or(t.ListID, mail.TaskList)
	if err := s.attachTask(ctx, &t, nil); err != nil {
		return "", err
	}
	if t.Done() {
		t.Reminder = time.Time{}
	}
	t.ReminderSet = false
	s.tasks = append(s.tasks, t)
	return t.ID, nil
}

// EditTask saves a task.
func (s *Store) EditTask(ctx context.Context, t mail.Task) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexTask(t.ID)
	if i < 0 {
		return "", mail.ErrNotFound
	}
	t.ListID, t.Tags = s.tasks[i].ListID, s.tasks[i].Tags
	if err := s.attachTask(ctx, &t, s.tasks[i].Attachments); err != nil {
		return "", err
	}
	// As the server: an alarm changed starts over; a task completed has none left (Classic).
	if t.Done() {
		t.Reminder = time.Time{}
	}
	if !t.Reminder.Equal(s.tasks[i].Reminder) {
		delete(s.dismissed, t.ID)
		delete(s.snoozed, t.ID)
	}
	t.ReminderSet = false
	if t.Done() && s.tasks[i].Done() {
		t.Finished = s.tasks[i].Finished
	} else if t.Done() {
		t.Finished = time.Now().In(s.zone())
	} else {
		t.Finished = time.Time{}
	}
	s.tasks[i] = t
	return t.ID, nil
}

// attachTask gives a written task its files (attachFiles): old are the record's.
func (s *Store) attachTask(ctx context.Context, t *mail.Task, old []mail.Attachment) error {
	out, err := s.attachFiles(ctx, fileKey(t.ID, "", ""), t.Files, t.Reuse, t.ReuseSet, old)
	if err != nil {
		return err
	}
	t.Attachments, t.Files, t.Reuse, t.ReuseSet = out, nil, nil, false
	return nil
}

// TaskAttachment returns a task's file (fileOf).
// TaskOriginal makes up the task as a server would keep it: its headers and its iCalendar.
func (s *Store) TaskOriginal(ctx context.Context, id string) (*mail.AttachmentBlob, error) {
	t, err := s.Task(ctx, id)
	if err != nil {
		return nil, err
	}
	raw := "Subject: " + t.Title + "\r\nContent-Type: text/calendar; method=PUBLISH; charset=utf-8\r\n\r\n" +
		"BEGIN:VCALENDAR\r\nBEGIN:VTODO\r\nSUMMARY:" + t.Title + "\r\nSTATUS:" + t.Status + "\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"
	return &mail.AttachmentBlob{Name: "message-" + id + ".eml", Type: "message/rfc822", Body: io.NopCloser(strings.NewReader(raw))}, nil
}

func (s *Store) TaskAttachment(_ context.Context, id, part string) (*mail.AttachmentBlob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexTask(id)
	if i < 0 {
		return nil, mail.ErrNotFound
	}
	return s.fileOf(fileKey(id, "", ""), s.tasks[i].Attachments, part)
}

// CompleteTask checks or unchecks a task.
func (s *Store) CompleteTask(ctx context.Context, id string, done bool) (string, error) {
	t, err := s.Task(ctx, id)
	if err != nil {
		return "", err
	}
	t.Status, t.Progress = mail.StatusToDo, 0
	if done {
		t.Status, t.Progress = mail.StatusDone, 100
	}
	return s.EditTask(ctx, *t)
}

// TagTask sets or removes a label on a task.
func (s *Store) TagTask(_ context.Context, id, tag string, set bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexTask(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	tags := slices.DeleteFunc(slices.Clone(s.tasks[i].Tags), func(t mail.Tag) bool { return strings.EqualFold(t.Name, tag) })
	if set {
		tags = append(tags, s.tagOf(tag))
	}
	s.tasks[i].Tags = tags
	return nil
}

// MoveTask moves a task to another list.
func (s *Store) MoveTask(_ context.Context, id, list string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexTask(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	s.tasks[i].ListID = list
	return nil
}

// TrashTask moves a task to the trash.
func (s *Store) TrashTask(ctx context.Context, id string) error {
	return s.MoveTask(ctx, id, mail.ListTrashTasks)
}

// DestroyTask deletes a task.
func (s *Store) DestroyTask(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexTask(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	s.tasks = slices.Delete(s.tasks, i, i+1)
	return nil
}
