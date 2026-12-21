// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	_ "embed"
	"strings"
	"time"
)

// The first day of the week follows the person's language and country, as the Unicode CLDR says it, and not a setting: a week that
// starts on Sunday for a person in France would be a fault, and Monday for one in the United States. The table is
// semaine_cldr.txt, with its version and its licence.
//
//go:embed semaine_cldr.txt
var cldrWeek string

var (
	firstDays = map[string]time.Weekday{} // region to first day, for the regions that do not start on Monday
	likely    = map[string]string{}       // language to its likely region
)

func init() {
	days := map[string]time.Weekday{"sun": time.Sunday, "sat": time.Saturday, "fri": time.Friday}
	for _, line := range strings.Split(cldrWeek, "\n") {
		f := strings.Fields(line)
		switch {
		case len(f) == 0 || strings.HasPrefix(f[0], "#"):
		case f[0] == "likely" && len(f) == 3:
			likely[f[1]] = f[2]
		default:
			if d, ok := days[f[0]]; ok {
				for _, r := range f[1:] {
					firstDays[r] = d
				}
			}
		}
	}
}

// FirstDayOf is the first day of the week for a language code of the front, « fr », « en », « en-gb », « pt-br »: the region the code
// names, else the language's likely one; Monday for what CLDR does not know.
func FirstDayOf(code string) time.Weekday {
	lang, region, _ := strings.Cut(strings.ToLower(strings.TrimSpace(code)), "-")
	region = strings.ToUpper(region)
	if len(region) != 2 {
		region = strings.ToUpper(likely[lang])
	}
	if d, ok := firstDays[region]; ok {
		return d
	}
	return time.Monday
}
