// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"context"
	"time"
)

// Reminder is an alarm of an event or a task that the server keeps (alarmData): the occurrence it
// reminds of, and when. One per item, for the next occurrence still to remind of.
type Reminder struct {
	ID              string // the item, as SnoozeCalendarItemAlarm and DismissCalendarItemAlarm name it
	Title, Location string
	Start           time.Time // the occurrence
	WholeDay        bool
	Alarm           time.Time // when it is due (nextAlarm), or until when it is put off
	// A task's: its record (invitation and list) and its due date, zero without one.
	Task         bool
	TaskID, List string
	Deadline     time.Time
}

// Reminders are the alarms of the account's calendars and task lists.
type Reminders interface {
	// Reminders gives the alarms the server keeps for the occurrences of these calendars between
	// from and to, due or not, and those due within the range even for a later occurrence.
	Reminders(ctx context.Context, calendars []Folder, from, to time.Time) ([]Reminder, error)
	// TaskReminders gives the alarms of the tasks of these lists still to do.
	TaskReminders(ctx context.Context, lists []Folder) ([]Reminder, error)
	// SnoozeReminder puts an alarm off until a time; DismissReminder closes it, and the server
	// moves on to the next occurrence.
	SnoozeReminder(ctx context.Context, r Reminder, until time.Time) error
	DismissReminder(ctx context.Context, r Reminder, at time.Time) error
}
