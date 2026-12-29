// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"maps"
	"slices"
)

// What the fake plays of the core's Preferences, as the contract of the settings says
// (part A): with PrefsContract, Preferences/get gives every property, the default for what the account has not set, and Preferences/set
// refuses (invalidProperties, the name of the property) what is out of its list, with null putting the default back.

var prefsEnums = map[string][]string{
	"remoteImages":           {"blocked", "always"},
	"groupBy":                {"conversation", "message"},
	"afterRemoval":           {"next", "previous", "adaptive"},
	"quotePrefix":            {">", "|"},
	"quickReply":             {"order", "above", "below", "off"},
	"accentColor":            {"blue", "violet", "pink", "red", "orange", "yellow", "green", "graphite"},
	"receiptReply":           {"ask", "always", "never"},
	"calendarInitialView":    {"week", "day", "workWeek", "month", "list"},
	"calendarFirstDayOfWeek": {"mo", "tu", "we", "th", "fr", "sa", "su"},
}

var prefsBools = []string{"newestFirst", "saveSent", "signatureBelow", "attachmentReminder", "sendAndArchive", "singleKeyShortcuts", "miniCalendar",
	"searchJunk", "searchTrash", "searchShared", "noticeDesktop", "noticeTitle", "noticeSound", "noticeAllFolders", "requestReceipts", "vacationReminder",
	"calendarShowDeclined", "calendarWeekNumbers"}

// prefsDefaults are the values of an account that has set nothing.
func prefsDefaults() map[string]any {
	d := map[string]any{"remoteImages": "blocked", "groupBy": "conversation", "afterRemoval": "next", "markReadAfterSeconds": float64(0),
		"quotePrefix": ">", "quickReply": "order", "accentColor": "blue", "receiptReply": "ask",
		"replyQuoting":   map[string]any{"include": "body", "prefix": false, "headers": true},
		"forwardQuoting": map[string]any{"include": "body", "prefix": false, "headers": true}}
	for _, b := range prefsBools {
		d[b] = false
	}
	d["calendarInitialView"], d["calendarFirstDayOfWeek"], d["calendarDefaultDurationMinutes"] = "week", nil, float64(60)
	d["calendarWorkingHours"] = prefsWeek()
	for _, b := range []string{"newestFirst", "saveSent", "attachmentReminder", "singleKeyShortcuts", "vacationReminder", "calendarShowDeclined"} {
		d[b] = true
	}
	return d
}

// prefsInvalid says the first property of a patch that the contract refuses, or "".
func prefsInvalid(patch map[string]any) string {
	for k, v := range patch {
		if v == nil {
			continue // the default again
		}
		switch {
		case k == "markReadAfterSeconds":
			n, ok := v.(float64)
			if !ok || n != float64(int(n)) || (n != -1 && (n < 0 || n > 3600)) {
				return k
			}
		case k == "replyQuoting" || k == "forwardQuoting":
			o, ok := v.(map[string]any)
			if !ok {
				return k
			}
			inc, _ := o["include"].(string)
			allowed := []string{"none", "body", "smart", "attachment"}
			if k == "forwardQuoting" {
				allowed = []string{"body", "attachment"}
			}
			_, pOK := o["prefix"].(bool)
			_, hOK := o["headers"].(bool)
			if !slices.Contains(allowed, inc) || !pOK || !hOK || len(o) != 3 {
				return k
			}
		case k == "calendarDefaultDurationMinutes":
			n, ok := v.(float64)
			if !ok || n != float64(int(n)) || n < 15 || n > 1440 || int(n)%15 != 0 {
				return k
			}
		case k == "calendarWorkingHours":
			if !prefsWeekOK(v) {
				return k
			}
		case prefsEnums[k] != nil:
			s, ok := v.(string)
			if !ok || !slices.Contains(prefsEnums[k], s) {
				return k
			}
		case slices.Contains(prefsBools, k):
			if _, ok := v.(bool); !ok {
				return k
			}
		}
	}
	return ""
}

// prefsNormal is a quoting that includes none or the message attached: the core keeps prefix and headers false.
func prefsNormal(patch map[string]any) {
	for _, k := range []string{"replyQuoting", "forwardQuoting"} {
		if o, ok := patch[k].(map[string]any); ok && (o["include"] == "none" || o["include"] == "attachment") {
			patch[k] = map[string]any{"include": o["include"], "prefix": false, "headers": false}
		}
	}
}

// prefsView is what Preferences/get gives: the account's own, over the defaults when the core has the contract.
func (f *fakeCore) prefsView() map[string]any {
	if !f.PrefsContract {
		return f.Prefs
	}
	out := prefsDefaults()
	maps.Copy(out, f.Prefs)
	return out
}
