// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"time"
	"unicode"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The names of the days and the months, in the language of the page. The keys carry a context after
// "|": English shows what comes before it.
var (
	dayKeys = [...]string{i18n.Mark("Sunday|day"), i18n.Mark("Monday|day"), i18n.Mark("Tuesday|day"), i18n.Mark("Wednesday|day"),
		i18n.Mark("Thursday|day"), i18n.Mark("Friday|day"), i18n.Mark("Saturday|day")}
	dayAbbrKeys = [...]string{i18n.Mark("Sun|day abbr"), i18n.Mark("Mon|day abbr"), i18n.Mark("Tue|day abbr"), i18n.Mark("Wed|day abbr"),
		i18n.Mark("Thu|day abbr"), i18n.Mark("Fri|day abbr"), i18n.Mark("Sat|day abbr")}
	dayAbbrLowKeys = [...]string{i18n.Mark("Sun|task day"), i18n.Mark("Mon|task day"), i18n.Mark("Tue|task day"), i18n.Mark("Wed|task day"),
		i18n.Mark("Thu|task day"), i18n.Mark("Fri|task day"), i18n.Mark("Sat|task day")}
	dayInitialKeys = [...]string{i18n.Mark("Sun|day initial"), i18n.Mark("Mon|day initial"), i18n.Mark("Tue|day initial"), i18n.Mark("Wed|day initial"),
		i18n.Mark("Thu|day initial"), i18n.Mark("Fri|day initial"), i18n.Mark("Sat|day initial")}
	monthKeys = [...]string{i18n.Mark("January|month"), i18n.Mark("February|month"), i18n.Mark("March|month"), i18n.Mark("April|month"),
		i18n.Mark("May|month"), i18n.Mark("June|month"), i18n.Mark("July|month"), i18n.Mark("August|month"), i18n.Mark("September|month"),
		i18n.Mark("October|month"), i18n.Mark("November|month"), i18n.Mark("December|month")}
	monthAbbrKeys = [...]string{i18n.Mark("Jan|month abbr"), i18n.Mark("Feb|month abbr"), i18n.Mark("Mar|month abbr"), i18n.Mark("Apr|month abbr"),
		i18n.Mark("May|month abbr"), i18n.Mark("Jun|month abbr"), i18n.Mark("Jul|month abbr"), i18n.Mark("Aug|month abbr"), i18n.Mark("Sep|month abbr"),
		i18n.Mark("Oct|month abbr"), i18n.Mark("Nov|month abbr"), i18n.Mark("Dec|month abbr")}
)

// dayName is the name of a day of the week: « Dimanche ».
func dayName(l *i18n.Lang, d time.Weekday) string { return l.T(dayKeys[d]) }

// dayAbbr is the short name of a day, as a column head or a list says it: « Dim. ».
func dayAbbr(l *i18n.Lang, d time.Weekday) string { return l.T(dayAbbrKeys[d]) }

// dayAbbrLow is the short name of a day in the tasks, in lower case in French: « dim. ».
func dayAbbrLow(l *i18n.Lang, d time.Weekday) string { return l.T(dayAbbrLowKeys[d]) }

// dayInitial is the first letter of a day, for the small calendar's heads.
func dayInitial(l *i18n.Lang, d time.Weekday) string { return l.T(dayInitialKeys[d]) }

// monthName is the name of a month: « janvier ».
func monthName(l *i18n.Lang, m time.Month) string { return l.T(monthKeys[m-1]) }

// monthAbbr is the short name of a month: « janv. ».
func monthAbbr(l *i18n.Lang, m time.Month) string { return l.T(monthAbbrKeys[m-1]) }

// lowerFirst writes the first letter of s in lower case in French, where « Lundi 9 novembre » reads
// « lundi 9 novembre » in the middle of a sentence; English keeps its capitals (« Monday 9 November »).
func lowerFirst(l *i18n.Lang, s string) string {
	if l.Code() != "fr" {
		return s
	}
	for i, r := range s {
		return string(unicode.ToLower(r)) + s[i+len(string(r)):]
	}
	return s
}
