// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// tasksAtTime is the demo at 12:00, its clock moved by the test: « Rappeler Claire pour le
// contrat », due today, reminds at 12:20.
func tasksAtTime(t *testing.T, store func(*demo.Store) mail.Store) (*demo.Store, http.Handler, *time.Time) {
	t.Helper()
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	account := demo.New(now)
	var st mail.Store = account
	if store != nil {
		st = store(account)
	}
	s, err := New(st, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	clock := now
	s.now = func() time.Time { return clock }
	return account, s.Handler(), &clock
}

const taskClaire = "Rappeler Claire pour le contrat"

func taskOf(t *testing.T, s *demo.Store, id string) mail.Task {
	t.Helper()
	x, err := s.Task(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return *x
}

// The form shows the reminder, a day and an hour, and keeps it, moves it or drops it.
func TestTaskReminderForm(t *testing.T) {
	s, h, _ := tasksAtTime(t, nil)
	htmx := map[string]string{"HX-Request": "true", "HX-Target": "lecture"}
	_, card := get(t, h, "/ng/taches/l/15/t/t2", htmx)
	if !strings.Contains(card, "<dt>Rappel</dt><dd>Aujourd’hui à 12:20</dd>") {
		t.Errorf("fiche : %.2000s", card)
	}
	_, form := get(t, h, "/ng/taches/l/15/t/t2/modifier", htmx)
	for _, want := range []string{`name="rappel-jour" type="date" value="2026-11-04"`, `name="rappel-heure" type="time" value="12:20"`, `name="rappel-avant" value="2026-11-04T12:20Z"`} {
		if !strings.Contains(form, want) {
			t.Errorf("formulaire sans %s", want)
		}
	}
	fields := func(day, hour string) url.Values {
		return url.Values{"titre": {taskClaire}, "statut": {"NEED"}, "priorite": {"5"}, "echeance": {"2026-11-04"}, "liste": {"15"},
			"rappel-jour": {day}, "rappel-heure": {hour}, "rappel-avant": {"2026-11-04T12:20Z"}}
	}
	base := "/ng/taches/l/15/t/t2"
	for _, c := range []struct {
		day, hour string
		want      time.Time
	}{
		{"2026-11-04", "12:20", time.Date(2026, 11, 4, 12, 20, 0, 0, time.UTC)},
		{"2026-11-05", "08:45", time.Date(2026, 11, 5, 8, 45, 0, 0, time.UTC)},
		{"", "", time.Time{}},
	} {
		if res, body := sendScript(t, h, base, base, fields(c.day, c.hour)); res.StatusCode != http.StatusOK {
			t.Fatalf("%s %s : %d %.300s", c.day, c.hour, res.StatusCode, body)
		}
		if got := taskOf(t, s, "t2").Reminder; !got.Equal(c.want) {
			t.Errorf("%s %s : %v", c.day, c.hour, got)
		}
	}
	for typed, want := range map[[2]string]string{{"2026-11-05", ""}: "Indiquez le jour et l’heure du rappel.", {"", "09:00"}: "Indiquez le jour et l’heure du rappel.",
		{"5 novembre", "09:00"}: "Ce rappel n’est pas valide."} {
		_, body := sendScript(t, h, base, base, fields(typed[0], typed[1]))
		if !strings.Contains(body, want) || !strings.Contains(body, `name="rappel-jour" type="date" value="`+typed[0]+`"`) || !strings.Contains(body, `name="rappel-heure" type="time" value="`+typed[1]+`"`) || !strings.Contains(body, `name="rappel-avant" value="2026-11-04T12:20Z"`) {
			t.Errorf("%v : %.300s", typed, body)
		}
	}
}

// Untouched, the form writes nothing of the reminder: the record keeps its alarms, even those the
// screen cannot show. A new task gets one when given.
func TestTaskReminderUntouched(t *testing.T) {
	r := func(day, hour, was string) mail.Task {
		req, _ := http.NewRequest(http.MethodPost, "/", strings.NewReader(url.Values{"titre": {"x"}, "rappel-jour": {day}, "rappel-heure": {hour}, "rappel-avant": {was}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		task, problem := taskOfForm(req, time.UTC)
		if problem != "" {
			t.Fatal(problem)
		}
		return task
	}
	for _, c := range []struct {
		day, hour, was string
		set            bool
	}{
		{"2026-11-04", "12:20", "2026-11-04T12:20Z", false},
		{"", "", "", false},
		{"2026-11-04", "12:21", "2026-11-04T12:20Z", true},
		{"", "", "2026-11-04T12:20Z", true},
		{"2026-11-04", "12:20", "", true},
	} {
		if got := r(c.day, c.hour, c.was); got.ReminderSet != c.set {
			t.Errorf("%+v : %v", c, got.ReminderSet)
		}
	}
	paris, _ := time.LoadLocation("Europe/Paris")
	if f := (&Server{}).formTask(&TasksView{Loc: paris}, mail.Task{Reminder: time.Date(2026, 11, 4, 11, 20, 45, 0, time.UTC)}, false, ""); f.ReminderDay != "2026-11-04" ||
		f.ReminderHour != "12:20" || f.ReminderWas != "2026-11-04T11:20Z" {
		t.Errorf("%+v", f)
	}
}

// Due, a task's reminder comes on screen with the calendar's, and goes the same way. Completed, a
// task reminds of nothing.
func TestTaskReminderOnScreen(t *testing.T) {
	s, h, clock := tasksAtTime(t, nil)
	if _, body := get(t, h, "/ng/rappels", nil); strings.Contains(body, taskClaire) || !strings.Contains(body, reminderSupplier) {
		t.Fatalf("à 12:00 : %s", body)
	}
	*clock = clock.Add(20 * time.Minute)
	_, body := get(t, h, "/ng/rappels", nil)
	for _, want := range []string{taskClaire, "Tâche, échéance aujourd’hui", `href="/ng/taches/l/15/t/t2"`, `hx-post="/ng/rappels/t2/plus-tard"`, string(icon("tache")), `aria-label="Rappels"`} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	if _, body = reminderPost(t, h, "/ng/rappels/t2/plus-tard", url.Values{"minutes": {"5"}}); strings.Contains(body, taskClaire) {
		t.Error("remis à plus tard, il reste")
	}
	*clock = clock.Add(5 * time.Minute)
	if _, body = get(t, h, "/ng/rappels", nil); !strings.Contains(body, taskClaire) {
		t.Error("il ne revient pas")
	}
	if _, body = reminderPost(t, h, "/ng/rappels/ignorer", url.Values{"id": {"t2", "ev-rappel"}}); strings.Contains(body, taskClaire) || strings.Contains(body, reminderSupplier) {
		t.Error("« Tout ignorer » laisse un rappel")
	}
	// Given another time, it reminds again; checked as done, it does not.
	x := taskOf(t, s, "t2")
	x.Reminder, x.ReminderSet = clock.Add(-time.Minute), true
	if _, err := s.EditTask(t.Context(), x); err != nil {
		t.Fatal(err)
	}
	if _, body = get(t, h, "/ng/rappels", nil); !strings.Contains(body, taskClaire) {
		t.Error("une nouvelle heure ne rappelle pas")
	}
	if res, _ := sendScript(t, h, "/ng/taches/l/15/t/t2/action", "/ng/taches/l/15", url.Values{"op": {"terminer"}, "fait": {"1"}}); res.StatusCode != http.StatusOK {
		t.Fatal(res.StatusCode)
	}
	if _, body = get(t, h, "/ng/rappels", nil); strings.Contains(body, taskClaire) || !taskOf(t, s, "t2").Reminder.IsZero() {
		t.Error("terminée, elle rappelle encore")
	}
}

// recordingTasks notes what the screen asks of the tasks' alarms.
type recordingTasks struct {
	*demo.Store
	lists     *[]string
	dismissed *[]mail.Reminder
}

func (r recordingTasks) TaskReminders(ctx context.Context, lists []mail.Folder) ([]mail.Reminder, error) {
	*r.lists = nil
	for _, l := range lists {
		*r.lists = append(*r.lists, l.ID)
	}
	return r.Store.TaskReminders(ctx, lists)
}

func (r recordingTasks) ListsTasks(ctx context.Context) ([]mail.Folder, error) {
	l, err := r.Store.ListsTasks(ctx)
	return append(l, mail.Folder{ID: "900", Name: "Tâches de Marc", Share: true, Link: true, Remote: "zid:12", View: "task"}), err
}

func (r recordingTasks) DismissReminder(ctx context.Context, rem mail.Reminder, at time.Time) error {
	*r.dismissed = append(*r.dismissed, rem)
	return r.Store.DismissReminder(ctx, rem, at)
}

// The account's own lists remind, not a share nor the trash; the server is told it is a task.
func TestTaskRemindersOwnLists(t *testing.T) {
	var lists []string
	var dismissed []mail.Reminder
	_, h, clock := tasksAtTime(t, func(s *demo.Store) mail.Store { return recordingTasks{s, &lists, &dismissed} })
	*clock = clock.Add(20 * time.Minute)
	if _, body := get(t, h, "/ng/rappels", nil); !strings.Contains(body, taskClaire) || strings.Join(lists, " ") != "15 259" {
		t.Errorf("listes : %v", lists)
	}
	reminderPost(t, h, "/ng/rappels/t2/ignorer", url.Values{})
	if len(dismissed) != 1 || !dismissed[0].Task || dismissed[0].ID != "t2" {
		t.Errorf("ignoré : %+v", dismissed)
	}
	// In the trash, it reminds of nothing.
	_, h, clock = tasksAtTime(t, nil)
	*clock = clock.Add(20 * time.Minute)
	sendScript(t, h, "/ng/taches/l/15/t/t2/action", "/ng/taches/l/15", url.Values{"op": {"trash"}})
	if _, body := get(t, h, "/ng/rappels", nil); strings.Contains(body, taskClaire) {
		t.Error("à la corbeille, elle rappelle")
	}
}

// failingTasks is a server whose task alarms cannot be read.
type failingTasks struct {
	*demo.Store
	err error
}

func (f failingTasks) TaskReminders(context.Context, []mail.Folder) ([]mail.Reminder, error) {
	return nil, f.err
}

// The tasks failing cost only their reminders; a session gone, everything.
func TestTaskRemindersFailing(t *testing.T) {
	_, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return failingTasks{s, errors.New("panne")} })
	if res, body := get(t, h, "/ng/rappels", nil); res.StatusCode != http.StatusOK || !strings.Contains(body, reminderSupplier) {
		t.Errorf("%d %s", res.StatusCode, body)
	}
	_, h, _ = tasksAtTime(t, func(s *demo.Store) mail.Store { return failingTasks{s, mail.ErrSession} })
	if res, _ := get(t, h, "/ng/rappels", nil); res.StatusCode < 300 {
		t.Errorf("session perdue : %d", res.StatusCode)
	}
}

func TestTaskReminderWhen(t *testing.T) {
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	for deadline, want := range map[time.Time]string{
		{}:                       "Tâche",
		now.Add(-12 * time.Hour): "Tâche, échéance aujourd’hui",
		now.AddDate(0, 0, 1):     "Tâche, échéance demain",
		now.AddDate(0, 0, -1):    "Tâche arrivée à échéance hier",
		now.AddDate(0, 0, 5):     "Tâche, échéance lundi 9 novembre",
		now.AddDate(0, 0, -3):    "Tâche arrivée à échéance dimanche 1 novembre",
	} {
		if got := taskReminderWhen(french, deadline, now, time.UTC); got != want {
			t.Errorf("%v : %q", deadline, got)
		}
	}
	// The night the clocks go forward has 23 hours: the next day is still tomorrow.
	paris, _ := time.LoadLocation("Europe/Paris")
	if got := dayFrom(french, time.Date(2026, 3, 30, 0, 0, 0, 0, paris), time.Date(2026, 3, 29, 12, 0, 0, 0, paris), paris); got != "Demain" {
		t.Errorf("changement d'heure : %q", got)
	}
}
