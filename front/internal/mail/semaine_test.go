// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"slices"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

func TestWorkingHours(t *testing.T) {
	w := ReadWorkingHours(DefaultWorkingHours)
	for d, want := range []WorkDay{{false, 480, 1020}, {true, 480, 1020}, {true, 480, 1020}, {true, 480, 1020}, {true, 480, 1020}, {true, 480, 1020}, {false, 480, 1020}} {
		if w[d] != want {
			t.Errorf("Classic, %v : %+v", time.Weekday(d), w[d])
		}
	}
	custom := "1:N:0800:1700,2:Y:0900:1230,3:Y:0800:1700,4:N:0800:1700,5:Y:0800:1700,6:Y:0730:1600,7:Y:1000:2400"
	if w := ReadWorkingHours(custom); w[time.Monday] != (WorkDay{true, 540, 750}) || w[time.Wednesday].On || w[time.Saturday] != (WorkDay{true, 600, 1440}) ||
		WorkingHoursValue(w) != custom {
		t.Errorf("relu : %+v → %s", w, WorkingHoursValue(w))
	}
	// What does not read keeps Classic's day: an end before the start, a day 9, an X, hours in
	// letters, a field too many.
	if w := ReadWorkingHours("2:Y:1700:0800,9:Y:0800:1700,3:X:0900:1000,4:Y:08h0:1700,5:Y:0900:1000:x,7:Y:0900:1000"); w[time.Monday] != (WorkDay{true, 480, 1020}) ||
		w[time.Tuesday] != (WorkDay{true, 480, 1020}) || w[time.Wednesday] != (WorkDay{true, 480, 1020}) || w[time.Thursday] != (WorkDay{true, 480, 1020}) ||
		w[time.Saturday] != (WorkDay{true, 540, 600}) {
		t.Errorf("illisible : %+v", w)
	}
	if ReadWorkingHours("") != ReadWorkingHours(DefaultWorkingHours) {
		t.Error("vide : les heures de Classic")
	}
}

func TestReadClock(t *testing.T) {
	for v, want := range map[string]int{"0800": 480, "08:30": 510, "2400": 1440, "0000": 0, "2401": -1, "0860": -1, "800": -1, "08000": -1, "ab:cd": -1, "-1:00": -1} {
		got, ok := ReadClock(v)
		if (want < 0) == ok || (ok && got != want) {
			t.Errorf("%q : %d %v", v, got, ok)
		}
	}
	if Clock(510) != "08:30" || Clock(1440) != "24:00" {
		t.Error("écriture")
	}
}

func TestWeekStart(t *testing.T) {
	wednesday := time.Date(2026, 11, 4, 15, 30, 0, 0, time.UTC)
	for first, want := range map[time.Weekday]string{time.Sunday: "2026-11-01", time.Monday: "2026-11-02", time.Wednesday: "2026-11-04",
		time.Thursday: "2026-10-29", time.Saturday: "2026-10-31"} {
		if got := (CalendarPrefs{FirstDay: first}).WeekStart(wednesday); got.Format("2006-01-02 15:04") != want+" 00:00" {
			t.Errorf("%v : %v", first, got)
		}
	}
	if got := (CalendarPrefs{FirstDay: time.Saturday}).WeekDays(); !slices.Equal(got, []time.Weekday{6, 0, 1, 2, 3, 4, 5}) {
		t.Errorf("jours : %v", got)
	}
}

// The work week shows the worked days; none worked, all seven, as Classic does.
func TestWorked(t *testing.T) {
	p := DefaultCalendarPrefs()
	if p.Worked(time.Sunday) || !p.Worked(time.Monday) || p.Worked(time.Saturday) {
		t.Error("Classic : du lundi au vendredi")
	}
	for d := range p.Work {
		p.Work[d].On = false
	}
	for d := range 7 {
		if !p.Worked(time.Weekday(d)) {
			t.Errorf("aucun jour : %v caché", time.Weekday(d))
		}
	}
}

func TestViewPrefs(t *testing.T) {
	for pref, view := range map[string]string{"day": ViewDay, "workWeek": ViewWorkWeek, "week": ViewWeek, "month": ViewMonth, "list": ViewList, "schedule": ViewWeek, "": ViewWeek} {
		if ViewOfPref(pref) != view {
			t.Errorf("%q : %q", pref, ViewOfPref(pref))
		}
	}
	if PrefOfView(ViewWorkWeek) != "workWeek" || PrefOfView("nimporte") != "" {
		t.Error("écriture")
	}
}

func TestReminderAndDurationLabels(t *testing.T) {
	for m, want := range map[int]string{ReminderAtStart: "Au moment de l’événement", 0: "Aucun", 1: "1 min avant", 45: "45 min avant", 60: "1 h avant",
		1080: "18 h avant", 1440: "1 jour avant", 2880: "2 jours avant", 10080: "1 semaine avant", 20160: "2 semaines avant", 90: "90 min avant"} {
		if got := ReminderLabel(i18n.Choose("fr"), m); got != want {
			t.Errorf("%d : %q", m, got)
		}
	}
	for d, want := range map[time.Duration]string{30 * time.Minute: "30 min", time.Hour: "1 h", 90 * time.Minute: "1 h 30", 125 * time.Minute: "2 h 05"} {
		if got := DurationLabel(d); got != want {
			t.Errorf("%v : %q", d, got)
		}
	}
	for v, want := range map[string]time.Duration{"60m": time.Hour, "1h": time.Hour, "3600": time.Hour, "3600s": time.Hour, "1d": 24 * time.Hour, " 90M ": 90 * time.Minute} {
		if got, ok := ReadDuration(v); !ok || got != want {
			t.Errorf("%q : %v %v", v, got, ok)
		}
	}
	for _, v := range []string{"", "0", "-5m", "bientôt", "m"} {
		if _, ok := ReadDuration(v); ok {
			t.Errorf("%q lu", v)
		}
	}
}

// The first day of the week is the language's and the country's, from CLDR's weekData: fr and en-GB start on Monday, en (the United States), pt-br
// and ja on Sunday, ar (Egypt) on Saturday; a language CLDR does not give is the world's Monday.
func TestFirstDayOfTheWeek(t *testing.T) {
	for _, c := range []struct {
		code string
		want time.Weekday
	}{{"fr", time.Monday}, {"en", time.Sunday}, {"en-GB", time.Monday}, {"en-gb", time.Monday}, {"en-us", time.Sunday}, {"fr-CA", time.Sunday}, {"pt-br", time.Sunday},
		{"pt-pt", time.Sunday}, {"de", time.Monday}, {"ja", time.Sunday}, {"ar", time.Saturday}, {"dv-mv", time.Friday}, {"xx", time.Monday}, {"", time.Monday}, {"zz-ZZ", time.Monday}} {
		if got := FirstDayOf(c.code); got != c.want {
			t.Errorf("%q: %v, want %v", c.code, got, c.want)
		}
	}
}
