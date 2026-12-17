package mail

import (
	"context"
	"slices"
	"strconv"
	"time"
)

// Special lists.
const (
	TaskList       = "15" // each account's list
	ListTrashTasks = "3"
)

// Statuses of a task, as Zimbra writes them.
const (
	StatusToDo       = "NEED"
	StatusInProgress = "INPR"
	StatusWaiting    = "WAITING"
	StatusPostponed  = "DEFERRED"
	StatusDone       = "COMP"
)

// StatusesTask gives the statuses in form order.
var StatusesTask = []struct{ Code, Name string }{{StatusToDo, "À faire"}, {StatusInProgress, "En cours"},
	{StatusWaiting, "En attente"}, {StatusPostponed, "Reportée"}, {StatusDone, "Terminée"}}

// Offered priorities. Zimbra knows 1 to 9: see GroupPriority.
const (
	PriorityHigh   = "1"
	PriorityNormal = "5"
	PriorityLow    = "9"
)

// PrioritiesTask gives the priorities in form order.
var PrioritiesTask = []struct{ Code, Name string }{{PriorityHigh, "Haute"}, {PriorityNormal, "Normale"}, {PriorityLow, "Basse"}}

// GroupPriority brings an iCalendar priority (1 to 9, 0 for none) back to one of the three choices.
func GroupPriority(p string) string {
	switch n, _ := strconv.Atoi(p); {
	case n >= 1 && n <= 4:
		return PriorityHigh
	case n >= 6 && n <= 9:
		return PriorityLow
	}
	return PriorityNormal
}

// FilterTasks chooses what a list shows.
type FilterTasks string

// Filters of a task list.
const (
	TasksToDo FilterTasks = ""
	TasksDone FilterTasks = "faites"
	TasksAll  FilterTasks = "toutes"
)

// ReadFilterTasks accepts only the known filters.
func ReadFilterTasks(s string) FilterTasks {
	if f := FilterTasks(s); f == TasksDone || f == TasksAll {
		return f
	}
	return TasksToDo
}

// Task is a task. ID designates its invitation, the item that is modified. Dates without time:
// Start and Deadline are zero when there are none. Zimbra does not keep a start without a due date.
type Task struct {
	ID          string
	ListID      string
	Title       string
	Location    string
	Description string
	Status      string
	Priority    string
	Progress    int // in percent
	Start       time.Time
	Deadline    time.Time
	Finished    time.Time
	Recurring   bool
	Private     bool
}

// Done says whether the task is completed.
func (t Task) Done() bool { return t.Status == StatusDone }

// Important says whether the task has a high priority.
func (t Task) Important() bool { return GroupPriority(t.Priority) == PriorityHigh }

// NameStatus states the status in full words.
func (t Task) NameStatus() string {
	if i := slices.IndexFunc(StatusesTask, func(s struct{ Code, Name string }) bool { return s.Code == t.Status }); i >= 0 {
		return StatusesTask[i].Name
	}
	return "À faire"
}

// NamePriority states the priority in full words.
func (t Task) NamePriority() string {
	g := GroupPriority(t.Priority)
	return PrioritiesTask[slices.IndexFunc(PrioritiesTask, func(s struct{ Code, Name string }) bool { return s.Code == g })].Name
}

// Tasks is what, in a Store, manages tasks. A list is a folder: renaming, sharing
// or deleting go through the operations common to folders.
type Tasks interface {
	// ListsTasks gives the account's lists, those shared with it and the trash.
	ListsTasks(ctx context.Context) ([]Folder, error)
	// CreateListTasks adds a list.
	CreateListTasks(ctx context.Context, name string) error
	// ListTasks gives a list's tasks.
	ListTasks(ctx context.Context, list string, filter FilterTasks) ([]Task, error)
	// Task reads a whole task.
	Task(ctx context.Context, id string) (*Task, error)
	// CreateTask adds a task and returns its identifier.
	CreateTask(ctx context.Context, t Task) (string, error)
	// EditTask saves a task and returns its identifier.
	EditTask(ctx context.Context, t Task) (string, error)
	// CompleteTask checks or unchecks a task and returns its identifier; empty if it no longer
	// exists, which happens to the last date of a series.
	CompleteTask(ctx context.Context, id string, done bool) (string, error)
	// MoveTask moves a task to another list, or takes it out of the trash.
	MoveTask(ctx context.Context, id, list string) error
	// TrashTask moves a task to the trash.
	TrashTask(ctx context.Context, id string) error
	// DestroyTask deletes a task for good.
	DestroyTask(ctx context.Context, id string) error
}
