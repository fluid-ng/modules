// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"maps"
	"slices"
	"sort"
	"strings"
	"time"
)

// The calendars of the fake core are those of the real one (draft-ietf-jmap-calendars-36): Calendar, CalendarEvent and
// ParticipantIdentity, refusing as the real one refuses what the front must not ask.
//   - CalendarEvent/query: a filter of one calendar (inCalendar, a string), no operator once the recurrences are expanded, a window
//     of 400 days at most (expandDurationTooLarge), after and before read in the timeZone of the request, at most 1000 ids;
//   - CalendarEvent/get: more than maxObjectsInGet ids is requestTooLarge; the properties are those of a CalendarEvent;
//   - an occurrence is an event of its own, of the id « <id>_<key> », with baseEventId and recurrenceId and no recurrence rule.

// calendarProps are the properties the fake knows of a Calendar and of a CalendarEvent.
var (
	calendarProps = []string{"id", "name", "description", "color", "sortOrder", "isSubscribed", "isVisible", "isDefault", "includeInAvailability",
		"defaultAlertsWithTime", "defaultAlertsWithoutTime", "timeZone", "shareWith", "myRights"}
	calEventProps = []string{"@type", "version", "uid", "relatedTo", "prodId", "created", "updated", "sequence", "title", "description",
		"descriptionContentType", "showWithoutTime", "locations", "mainLocationId", "virtualLocations", "links", "locale", "keywords", "categories",
		"color", "recurrenceId", "recurrenceIdTimeZone", "recurrenceRule", "recurrenceOverrides", "priority", "freeBusyStatus", "privacy",
		"organizerCalendarAddress", "sentBy", "participants", "alerts", "start", "timeZone", "duration", "endTimeZone", "status", "iCalendar",
		"mayInviteSelf", "mayInviteOthers", "hideAttendees", "id", "baseEventId", "calendarIds", "isOrigin", "isDraft", "useDefaultAlerts",
		"utcStart", "utcEnd"}
)

const calendarTimeLayout = "2006-01-02T15:04:05"

// calendarRefuses plays what the core refuses of the calendar methods.
func (f *fakeCore) calendarRefuses(name string, args map[string]any) (typ, text string) {
	switch name {
	case "Calendar/get", "CalendarEvent/get":
		known := calendarProps
		if name == "CalendarEvent/get" {
			known = calEventProps
		}
		if name == "Calendar/get" && f.Sharing {
			known = append(slices.Clone(known), "shareWithDomain")
		}
		for _, p := range strs(args["properties"]) {
			if !slices.Contains(known, p) {
				return "invalidArguments", "unknown property " + p
			}
		}
		if name == "CalendarEvent/get" {
			if z, ok := args["timeZone"].(string); ok {
				if _, err := time.LoadLocation(z); err != nil {
					return "invalidArguments", "timeZone is not a time zone"
				}
			}
			props := strs(args["properties"])
			if slices.Contains(props, "recurrenceOverrides") && (slices.Contains(props, "utcStart") || slices.Contains(props, "utcEnd")) {
				return "invalidArguments", "utcStart and utcEnd cannot be asked with recurrenceOverrides"
			}
		}
	case "CalendarEvent/query":
		filter, _ := args["filter"].(map[string]any)
		if filter != nil {
			for k, v := range filter {
				switch k {
				case "inCalendar", "uid":
					if _, ok := v.(string); !ok {
						return "unsupportedFilter", k + " is one identifier"
					}
				case "after", "before", "text", "title", "description", "location", "owner", "participant":
				default:
					return "unsupportedFilter", k + " is not a condition of the core"
				}
			}
		}
		if args["expandRecurrences"] == true {
			if filter == nil || filter["after"] == nil || filter["before"] == nil {
				return "invalidArguments", "expandRecurrences needs a filter with after and before"
			}
			z := f.queryZone(args)
			a, err1 := time.ParseInLocation(calendarTimeLayout, filter["after"].(string), z)
			b, err2 := time.ParseInLocation(calendarTimeLayout, filter["before"].(string), z)
			if err1 != nil || err2 != nil {
				return "invalidArguments", "after and before are LocalDateTime"
			}
			if b.Sub(a) > 400*24*time.Hour {
				return "expandDurationTooLarge", "the window is 400 days at most"
			}
		}
		if l, ok := args["limit"].(float64); ok && l < 0 {
			return "invalidArguments", "limit is not negative"
		}
	case "Preferences/get":
		if f.PrefsFail {
			return "serverFail", "the preferences cannot be read"
		}
	case "CalendarEvent/queryChanges":
		return "cannotCalculateChanges", ""
	case "CalendarEvent/set":
		if v, ok := args["ifInState"].(string); ok {
			if f.StaleTimes > 0 {
				f.StaleTimes--
				f.bumpEvents() // an event changed since the client read it
			}
			if v != f.stateOf("CalendarEvent") {
				return "stateMismatch", ""
			}
		}
	}
	return "", ""
}

// queryZone is the timeZone of a request: UTC without one.
func (f *fakeCore) queryZone(args map[string]any) *time.Location {
	if z, ok := args["timeZone"].(string); ok {
		if l, err := time.LoadLocation(z); err == nil {
			return l
		}
	}
	return time.UTC
}

func (f *fakeCore) calendarMethod(name string, args map[string]any) (any, bool) {
	if f.Calendars == nil {
		return nil, false
	}
	acct := args["accountId"]
	if r, ok := f.calendarSetMethod(name, args); ok {
		return r, true
	}
	switch name {
	case "Calendar/get":
		list := f.Calendars
		if args["ids"] != nil {
			list = byIDs(f.Calendars, strs(args["ids"]))
		}
		return map[string]any{"accountId": acct, "state": f.stateOf("Calendar"), "list": pickProps(list, strs(args["properties"])), "notFound": []string{}}, true
	case "Calendar/set":
		for _, p := range jobj(args["update"]) {
			for k := range jobj(p) {
				if strings.HasPrefix(k, "shareWith") {
					return f.shareSet("Calendar", f.Calendars, args), true
				}
			}
		}
		updated, notUpdated := map[string]any{}, map[string]any{}
		for id, p := range jobj(args["update"]) {
			cal := byIDs(f.Calendars, []string{id})
			if len(cal) == 0 {
				notUpdated[id] = map[string]any{"type": "notFound"}
				continue
			}
			patch := p.(map[string]any)
			if acct != "A1" && cal[0]["isSubscribed"] != true && patch["isSubscribed"] != true {
				// In a shared account the user's own values are written once it is subscribed to.
				notUpdated[id] = map[string]any{"type": "forbidden", "description": "not subscribed"}
				continue
			}
			for k, v := range patch {
				cal[0][k] = v
			}
			updated[id] = nil
		}
		f.Sets = append(f.Sets, jobj(args["update"]))
		return map[string]any{"accountId": acct, "oldState": "s", "newState": "s1", "updated": updated, "notUpdated": notUpdated}, true
	case "ParticipantIdentity/get":
		ids := f.CalIdentities
		if ids == nil {
			ids = []map[string]any{{"id": "i1", "name": "A", "calendarAddress": "mailto:a@example.org", "isDefault": true}}
		}
		return map[string]any{"accountId": acct, "state": "s", "list": pickProps(ids, strs(args["properties"])), "notFound": []string{}}, true
	case "CalendarEvent/query":
		return f.eventQuery(args), true
	case "CalendarEvent/get":
		return f.eventGet(args), true
	case "Preferences/set":
		if f.Prefs == nil {
			return nil, false
		}
		updated, notUpdated := map[string]any{}, map[string]any{}
		for id, p := range jobj(args["update"]) {
			patch := p.(map[string]any)
			if f.PrefsSetFails {
				notUpdated[id] = map[string]any{"type": "invalidProperties", "properties": []string{"autoAddEmailed"}}
				continue
			}
			if f.PrefsContract {
				f.PrefsSets = append(f.PrefsSets, maps.Clone(patch))
				if bad := prefsInvalid(patch); bad != "" {
					notUpdated[id] = map[string]any{"type": "invalidProperties", "properties": []string{bad}}
					continue
				}
				prefsNormal(patch)
			}
			if tz, ok := patch["timeZone"].(string); ok {
				if _, err := time.LoadLocation(tz); err != nil {
					notUpdated[id] = map[string]any{"type": "invalidProperties", "properties": []string{"timeZone"}}
					continue
				}
			}
			if cf, ok := patch["composeFormat"]; ok && cf != "html" && cf != "text" {
				notUpdated[id] = map[string]any{"type": "invalidProperties", "properties": []string{"composeFormat"}}
				continue
			}
			if l, ok := patch["trustedSenders"].([]any); ok && len(l) > 500 {
				notUpdated[id] = map[string]any{"type": "tooLarge", "properties": []string{"trustedSenders"}}
				continue
			}
			if ref, ok := patch["emailedAddressBookId"].(string); ok {
				// A creation id of the request, or one of the account's own address books.
				if made, isRef := f.cids[strings.TrimPrefix(ref, "#")]; isRef && strings.HasPrefix(ref, "#") {
					ref = made
				}
				if !slices.ContainsFunc(f.Books, func(b map[string]any) bool { return b["id"] == ref }) {
					notUpdated[id] = map[string]any{"type": "invalidProperties", "properties": []string{"emailedAddressBookId"}}
					continue
				}
				patch["emailedAddressBookId"] = ref
			}
			for k, v := range patch {
				if v == nil && f.PrefsContract {
					delete(f.Prefs, k) // null puts the default back
					continue
				}
				f.Prefs[k] = v
			}
			updated[id] = nil
		}
		return map[string]any{"accountId": acct, "oldState": "s", "newState": "s1", "updated": updated, "notUpdated": notUpdated}, true
	case "Preferences/get":
		if f.Prefs == nil {
			return nil, false
		}
		return map[string]any{"accountId": acct, "state": "s", "list": pickProps([]map[string]any{f.prefsView()}, strs(args["properties"])), "notFound": []string{}}, true
	}
	return nil, false
}

// eventQuery plays CalendarEvent/query: the ids of the events of one calendar that overlap a window, their occurrences when they are asked.
func (f *fakeCore) eventQuery(args map[string]any) any {
	filter, _ := args["filter"].(map[string]any)
	z := f.queryZone(args)
	var after, before time.Time
	if s, ok := filter["after"].(string); ok {
		after, _ = time.ParseInLocation(calendarTimeLayout, s, z)
	}
	if s, ok := filter["before"].(string); ok {
		before, _ = time.ParseInLocation(calendarTimeLayout, s, z)
	}
	var found []map[string]any
	for _, e := range f.CalEvents {
		if c, ok := filter["inCalendar"].(string); ok {
			if ids, _ := e["calendarIds"].(map[string]any); ids[c] != true {
				continue
			}
		}
		if u, ok := filter["uid"].(string); ok && e["uid"] != u {
			continue
		}
		if args["expandRecurrences"] == true {
			found = append(found, expandEvent(e, after, before, z)...)
		} else if overlaps(e, after, before, z) || (after.IsZero() && before.IsZero()) {
			found = append(found, e)
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return startOf(found[i], z).Before(startOf(found[j], z)) })
	position, limit := 0, 1000
	if p, ok := args["position"].(float64); ok {
		position = int(p)
	}
	clamped := false
	if l, ok := args["limit"].(float64); ok {
		limit = int(l)
	}
	if f.QueryClamp > 0 && limit > f.QueryClamp {
		limit, clamped = f.QueryClamp, true
	}
	if limit > 1000 {
		limit, clamped = 1000, true
	}
	ids := []string{}
	for i := position; i < len(found) && len(ids) < limit; i++ {
		ids = append(ids, found[i]["id"].(string))
	}
	f.OccurrenceCache = found
	f.Queries = append(f.Queries, args)
	res := map[string]any{"accountId": args["accountId"], "queryState": "q", "canCalculateChanges": false, "position": position, "ids": ids, "total": len(found)}
	if clamped {
		res["limit"] = limit // the core says its limit when it is not the one asked (RFC 8620, 5.5)
	}
	return res
}

// eventGet plays CalendarEvent/get: an id is an event's, or an occurrence's (« <id>_<key> »).
func (f *fakeCore) eventGet(args map[string]any) any {
	z := f.queryZone(args)
	var list []map[string]any
	notFound := []string{}
	for _, id := range strs(args["ids"]) {
		var got map[string]any
		for _, e := range f.OccurrenceCache {
			if e["id"] == id {
				got = e
			}
		}
		for _, e := range f.CalEvents {
			if e["id"] == id {
				got = e
			}
		}
		if got == nil {
			// An occurrence asked by its identifier, outside of the last query.
			if base, key, ok := strings.Cut(id, "_"); ok {
				for _, e := range f.CalEvents {
					if e["id"] == base {
						for _, o := range expandEvent(e, time.Time{}, time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), z) {
							if o["id"] == base+"_"+key {
								got = o
							}
						}
					}
				}
			}
		}
		if got == nil {
			notFound = append(notFound, id)
			continue
		}
		o := deepCopy(got)
		s, e, _ := spanOf(o, z)
		o["utcStart"], o["utcEnd"] = s.UTC().Format(time.RFC3339), e.UTC().Format(time.RFC3339)
		if o["showWithoutTime"] == true {
			delete(o, "utcStart")
			delete(o, "utcEnd")
		}
		list = append(list, o)
	}
	return map[string]any{"accountId": args["accountId"], "state": f.stateOf("CalendarEvent"), "list": pickProps(list, strs(args["properties"])), "notFound": notFound}
}

// bumpEvents moves the state of the events on: any write does.
func (f *fakeCore) bumpEvents() {
	if f.ShareStates == nil {
		f.ShareStates = map[string]int{}
	}
	f.ShareStates["CalendarEvent"]++
}

// spanOf is the start and the end of an event or an occurrence, as instants: a floating event is read in the zone of the request.
func spanOf(e map[string]any, z *time.Location) (start, end time.Time, ok bool) {
	at := z
	if tz, _ := e["timeZone"].(string); tz != "" {
		if l, err := time.LoadLocation(tz); err == nil {
			at = l
		}
	}
	if e["showWithoutTime"] == true {
		at = z
	}
	s, _ := e["start"].(string)
	start, err := time.ParseInLocation(calendarTimeLayout, s, at)
	if err != nil {
		return start, end, false
	}
	d, _ := e["duration"].(string)
	days, rest, ok2 := splitDuration(cmpDuration(d))
	if !ok2 {
		return start, end, false
	}
	return start, start.AddDate(0, 0, days).Add(rest), true
}

func startOf(e map[string]any, z *time.Location) time.Time {
	s, _, _ := spanOf(e, z)
	return s
}

// overlaps says whether an event or an occurrence overlaps a window (RFC 8984's: the window is open at its end).
func overlaps(e map[string]any, after, before time.Time, z *time.Location) bool {
	s, en, ok := spanOf(e, z)
	if !ok {
		return false
	}
	if !before.IsZero() && !s.Before(before) {
		return false
	}
	return after.IsZero() || en.After(after) || (s.Equal(en) && !s.Before(after))
}

// expandEvent gives the occurrences of an event that overlap a window: the event itself when it does not repeat. A rule is read as far
// as the fake needs it: daily, weekly (with its days), monthly and yearly, an interval, a count or an end.
func expandEvent(e map[string]any, after, before time.Time, z *time.Location) []map[string]any {
	rule, _ := e["recurrenceRule"].(map[string]any)
	if rule == nil {
		if overlaps(e, after, before, z) {
			return []map[string]any{e}
		}
		return nil
	}
	start, _, ok := spanOf(e, z)
	if !ok {
		return nil
	}
	loc := start.Location()
	interval := 1
	if v, ok := rule["interval"].(float64); ok && v >= 1 {
		interval = int(v)
	}
	count := -1
	if v, ok := rule["count"].(float64); ok {
		count = int(v)
	}
	var until time.Time
	if s, ok := rule["until"].(string); ok {
		until, _ = time.ParseInLocation(calendarTimeLayout, s, loc)
	}
	days := map[time.Weekday]bool{}
	for _, d := range jlist(rule["byDay"]) {
		m, _ := d.(map[string]any)
		day, _ := m["day"].(string)
		for w, n := range []string{"su", "mo", "tu", "we", "th", "fr", "sa"} {
			if n == day {
				days[time.Weekday(w)] = true
			}
		}
	}
	var out []map[string]any
	emitted := 0
	for n := 0; n < 20000; n++ {
		var t time.Time
		switch rule["frequency"] {
		case "daily":
			t = start.AddDate(0, 0, n*interval)
		case "weekly":
			t = start.AddDate(0, 0, n)
			if len(days) == 0 {
				if n%7 != 0 {
					continue
				}
				t = start.AddDate(0, 0, n/7*7*interval)
			} else {
				mondayOfStart := start.AddDate(0, 0, -((int(start.Weekday()) + 6) % 7))
				weeks := int(t.Sub(mondayOfStart).Hours()/24) / 7
				if weeks%interval != 0 || !days[t.Weekday()] {
					continue
				}
			}
		case "monthly":
			t = start.AddDate(0, n*interval, 0)
		case "yearly":
			t = start.AddDate(n*interval, 0, 0)
		default:
			return nil
		}
		t = time.Date(t.Year(), t.Month(), t.Day(), start.Hour(), start.Minute(), start.Second(), 0, loc)
		if t.Before(start) {
			continue
		}
		if (count >= 0 && emitted >= count) || (!until.IsZero() && t.After(until)) || (!before.IsZero() && !t.Before(before)) {
			break
		}
		emitted++
		occ := deepCopy(e)
		occ["id"] = e["id"].(string) + "_" + t.Format("20060102T150405")
		occ["baseEventId"] = e["id"]
		occ["recurrenceId"] = t.Format(calendarTimeLayout)
		occ["start"] = t.Format(calendarTimeLayout)
		delete(occ, "recurrenceRule")
		delete(occ, "recurrenceOverrides")
		if ov, ok := jobj(e["recurrenceOverrides"])[t.Format(calendarTimeLayout)].(map[string]any); ok {
			if ov["excluded"] == true {
				continue // the date was taken out of the series
			}
			for k, v := range ov {
				if v == nil {
					delete(occ, k)
				} else {
					occ[k] = v
				}
			}
		}
		if overlaps(occ, after, before, z) || (after.IsZero() && before.IsZero()) {
			out = append(out, occ)
		}
	}
	return out
}

func jlist(v any) []any {
	l, _ := v.([]any)
	return l
}
