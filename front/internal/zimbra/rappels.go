// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"cmp"
	"context"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Reminders, as Classic's ZmReminderController reads them: a search of the calendars over a range,
// whose events carry the alarm the server keeps (alarmData, one per event, for its next
// occurrence). It is due when its time has come; Snooze and Dismiss move it on.

type alarmDataZ struct {
	NextAlarm whole  `json:"nextAlarm"`
	InstStart whole  `json:"alarmInstStart"` // the occurrence it reminds of
	Name      string `json:"name"`
	Loc       string `json:"loc"`
}

// Reminders gives the alarms of these calendars: see mail.Reminders.
func (s *Store) Reminders(ctx context.Context, calendars []mail.Folder, from, to time.Time) ([]mail.Reminder, error) {
	if len(calendars) == 0 {
		return nil, nil
	}
	ids := make([]string, len(calendars))
	for i, c := range calendars {
		ids[i] = "inid:" + c.ID
	}
	seen := map[string]bool{}
	var out []mail.Reminder
	for offset := 0; offset < 2000; offset += 500 {
		var rep struct {
			Appt []struct {
				apptZ
				Alarm []alarmDataZ `json:"alarmData"`
			} `json:"appt"`
			More flag `json:"more"`
		}
		err := s.call(ctx, "Search", map[string]any{"_jsns": nsMail, "types": "appointment", "sortBy": "none", "limit": 500, "offset": offset,
			"calExpandInstStart": from.UnixMilli(), "calExpandInstEnd": to.UnixMilli(), "query": strings.Join(ids, " OR ")}, &rep)
		if err != nil {
			return nil, err
		}
		for _, a := range rep.Appt {
			// Declined, it reminds of nothing (Classic drops it too).
			if len(a.Alarm) == 0 || a.Alarm[0].NextAlarm == 0 || seen[a.ID] || a.Ptst == "DE" {
				continue
			}
			seen[a.ID] = true
			al := a.Alarm[0]
			r := mail.Reminder{ID: a.ID, Title: cmp.Or(al.Name, a.Name), Location: cmp.Or(al.Loc, a.Loc), WholeDay: bool(a.AllDay),
				Alarm: time.UnixMilli(int64(al.NextAlarm))}
			if al.InstStart != 0 {
				r.Start = time.UnixMilli(int64(al.InstStart))
			}
			out = append(out, r)
		}
		if !rep.More {
			break
		}
	}
	return out, nil
}

// TaskReminders gives the alarms of these lists' tasks still to do, as Classic's task reminders
// (ZmTaskMgr): a search of the lists, with no range, whose tasks carry the alarm the server keeps.
func (s *Store) TaskReminders(ctx context.Context, lists []mail.Folder) ([]mail.Reminder, error) {
	if len(lists) == 0 {
		return nil, nil
	}
	ids := make([]string, len(lists))
	for i, l := range lists {
		ids[i] = "inid:" + l.ID
	}
	loc := s.Timezone(ctx)
	var out []mail.Reminder
	for offset := 0; offset < 2000; offset += 500 {
		var rep struct {
			Task []struct {
				taskZ
				Folder string       `json:"l"`
				Alarm  []alarmDataZ `json:"alarmData"`
			} `json:"task"`
			More flag `json:"more"`
		}
		err := s.call(ctx, "Search", map[string]any{"_jsns": nsMail, "types": "task", "sortBy": "none", "limit": 500, "offset": offset,
			"allowableTaskStatus": statusesOpened, "query": strings.Join(ids, " OR ")}, &rep)
		if err != nil {
			return nil, err
		}
		for _, x := range rep.Task {
			if len(x.Alarm) == 0 || x.Alarm[0].NextAlarm == 0 {
				continue
			}
			al, t := x.Alarm[0], x.toTask(x.Folder, loc)
			out = append(out, mail.Reminder{ID: x.ID, Title: cmp.Or(al.Name, x.Name), Location: cmp.Or(al.Loc, x.Loc), WholeDay: true,
				Alarm: time.UnixMilli(int64(al.NextAlarm)), Task: true, TaskID: x.InvID, List: x.Folder, Deadline: t.Deadline})
		}
		if !rep.More {
			break
		}
	}
	return out, nil
}

// alarmItem names what the alarm belongs to, as the two requests take it: appt or task.
func alarmItem(r mail.Reminder) string {
	if r.Task {
		return "task"
	}
	return "appt"
}

// SnoozeReminder puts the alarm off (SnoozeCalendarItemAlarm, until in milliseconds).
func (s *Store) SnoozeReminder(ctx context.Context, r mail.Reminder, until time.Time) error {
	return s.call(ctx, "SnoozeCalendarItemAlarm", map[string]any{"_jsns": nsMail, alarmItem(r): map[string]any{"id": r.ID, "until": until.UnixMilli()}}, nil)
}

// DismissReminder closes it (DismissCalendarItemAlarm); the server computes the next one.
func (s *Store) DismissReminder(ctx context.Context, r mail.Reminder, at time.Time) error {
	return s.call(ctx, "DismissCalendarItemAlarm", map[string]any{"_jsns": nsMail, alarmItem(r): map[string]any{"id": r.ID, "dismissedAt": at.UnixMilli()}}, nil)
}
