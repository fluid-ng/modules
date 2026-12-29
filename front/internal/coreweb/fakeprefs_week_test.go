// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import "regexp"

// The working hours of the contract (calendarWorkingHours): the seven days mo to su, each an object of working, start and end, a time
// "HH:MM" by quarters of an hour from 00:00 to 23:45, the start before the end. Monday to Friday from 08:00 to 17:00, the weekend not, at
// the same hours, by default.

var quarterOfADay = regexp.MustCompile(`^(?:[01][0-9]|2[0-3]):(?:00|15|30|45)$`)

// prefsWeek is the default week.
func prefsWeek() map[string]any {
	w := map[string]any{}
	for i, d := range []string{"mo", "tu", "we", "th", "fr", "sa", "su"} {
		w[d] = map[string]any{"working": i < 5, "start": "08:00", "end": "17:00"}
	}
	return w
}

// prefsWeekOK says whether a value is a week the core takes.
func prefsWeekOK(v any) bool {
	o, ok := v.(map[string]any)
	if !ok || len(o) != 7 {
		return false
	}
	for _, d := range []string{"mo", "tu", "we", "th", "fr", "sa", "su"} {
		day, ok := o[d].(map[string]any)
		if !ok || len(day) != 3 {
			return false
		}
		_, working := day["working"].(bool)
		start, okStart := day["start"].(string)
		end, okEnd := day["end"].(string)
		if !working || !okStart || !okEnd || !quarterOfADay.MatchString(start) || !quarterOfADay.MatchString(end) || start >= end {
			return false
		}
	}
	return true
}
