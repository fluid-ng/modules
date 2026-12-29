// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// What the fake plays of the core's iCalendar files (zcs-ng-core, jmapcalendars/icalfile.go): CalendarEvent/parse reads blobs of the user's own
// uploads as iCalendar files, a list of events for each, none written; a blob is notParsable as a whole when it holds more than 8 MiB, none
// event, more than 10 000, or an event that does not read (one with no start, in a file that has no METHOD); the METHOD of the file is on each
// of its events, in lower case. Each event comes with id, baseEventId, calendarIds, isDraft and isOrigin null, for the front to remove.
// CalendarEvent/export writes the events of a calendar the user reads as one blob of its own, and nothing when it has none (blobId and type
// null, size 0, no blob).

const fakeMaxParseEvents = 10000

// icsLines unfolds a file into its lines.
func icsLines(data string) []string {
	data = strings.ReplaceAll(data, "\r\n", "\n")
	data = strings.ReplaceAll(data, "\n ", "")
	return strings.Split(data, "\n")
}

// fakeEventsOfICS reads the events of an iCalendar file: the METHOD of the file, the events, and whether it reads.
func fakeEventsOfICS(data string) (method string, events []map[string]any, ok bool) {
	var cur map[string]any
	var hasStart bool
	for _, l := range icsLines(data) {
		name, value, _ := strings.Cut(l, ":")
		name, params, _ := strings.Cut(name, ";")
		switch strings.ToUpper(name) {
		case "METHOD":
			method = strings.ToLower(strings.TrimSpace(value))
		case "BEGIN":
			if strings.EqualFold(strings.TrimSpace(value), "VEVENT") {
				cur, hasStart = map[string]any{"@type": "Event", "version": "2.0"}, false
			}
		case "END":
			if strings.EqualFold(strings.TrimSpace(value), "VEVENT") && cur != nil {
				// An event with no start does not read, and the file with it, unless the file says a METHOD (a cancellation has none).
				if !hasStart && method == "" {
					return "", nil, false
				}
				events = append(events, cur)
				cur = nil
			}
		case "UID":
			if cur != nil {
				cur["uid"] = strings.TrimSpace(value)
			}
		case "SEQUENCE":
			if n, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && cur != nil {
				cur["sequence"] = n
			}
		case "RECURRENCE-ID":
			if v := strings.TrimSpace(value); cur != nil && len(v) >= 15 {
				cur["recurrenceId"] = v[:4] + "-" + v[4:6] + "-" + v[6:8] + "T" + v[9:11] + ":" + v[11:13] + ":" + v[13:15]
				if _, zone, ok := strings.Cut(params, "TZID="); ok {
					cur["recurrenceIdTimeZone"] = strings.Trim(zone, `"`)
				}
				if strings.HasSuffix(v, "Z") {
					cur["recurrenceIdTimeZone"] = "Etc/UTC"
				}
			}
		case "ORGANIZER":
			if cur != nil {
				cur["organizerCalendarAddress"] = strings.TrimSpace(value)
			}
		case "ATTENDEE":
			if cur != nil {
				ps, _ := cur["participants"].(map[string]any)
				if ps == nil {
					ps = map[string]any{}
					cur["participants"] = ps
				}
				p := map[string]any{"@type": "Participant", "calendarAddress": strings.TrimSpace(value), "email": strings.TrimPrefix(strings.TrimSpace(value), "mailto:"),
					"participationStatus": "needs-action", "roles": map[string]any{"attendee": true}}
				for _, param := range strings.Split(params, ";") {
					k, v, _ := strings.Cut(param, "=")
					switch strings.ToUpper(k) {
					case "PARTSTAT":
						p["participationStatus"] = strings.ToLower(strings.TrimSpace(v))
					case "CN":
						p["name"] = strings.Trim(v, `"`)
					}
				}
				ps["p"+strconv.Itoa(len(ps)+1)] = p
			}
		case "STATUS":
			if cur != nil {
				cur["status"] = strings.ToLower(strings.TrimSpace(value))
			}
		case "SUMMARY":
			if cur != nil {
				cur["title"] = strings.TrimSpace(value)
			}
		case "DTSTART":
			if cur != nil {
				v := strings.TrimSpace(value)
				switch {
				case strings.Contains(params, "VALUE=DATE") || len(v) == 8:
					cur["start"], cur["showWithoutTime"], cur["duration"] = v[:4]+"-"+v[4:6]+"-"+v[6:8]+"T00:00:00", true, "P1D"
				case len(v) >= 15:
					cur["start"], cur["duration"] = v[:4]+"-"+v[4:6]+"-"+v[6:8]+"T"+v[9:11]+":"+v[11:13]+":"+v[13:15], "PT1H"
					if strings.HasSuffix(v, "Z") {
						cur["timeZone"] = "Etc/UTC"
					}
				}
				hasStart = cur["start"] != nil
			}
		}
	}
	if len(events) == 0 {
		return "", nil, false
	}
	return method, events, true
}

// eventParse plays CalendarEvent/parse.
func (f *fakeCore) eventParse(args map[string]any) map[string]any {
	if f.DropAtParse {
		f.Uploads = map[string]fakeUpload{}
	}
	parsed, notParsable, notFound := map[string]any{}, []string{}, []string{}
	for _, id := range strs(args["blobIds"]) {
		u, ok := f.Uploads[id]
		if !ok {
			// A part of a message of the account is a blob the parse reads too (zcs-ng-core: Mail.Blob gives an upload, or a message or a part).
			data, held := f.Blobs[id]
			if !held {
				notFound = append(notFound, id)
				continue
			}
			u.Data = data
		}
		method, events, ok := fakeEventsOfICS(u.Data)
		if !ok || len(u.Data) > fakeMaxParseOctets || len(events) > fakeMaxParseEvents {
			notParsable = append(notParsable, id)
			continue
		}
		list := make([]map[string]any, 0, len(events))
		for _, e := range events {
			e["id"], e["baseEventId"], e["calendarIds"], e["isDraft"], e["isOrigin"] = nil, nil, nil, nil, nil
			if method != "" {
				e["method"] = method // ToGroup puts the METHOD of the VCALENDAR on each entry
			}
			list = append(list, e)
		}
		parsed[id] = list
	}
	out := map[string]any{"accountId": args["accountId"], "parsed": nil, "notParsable": nil, "notFound": nil}
	if len(parsed) > 0 {
		out["parsed"] = parsed
	}
	if len(notParsable) > 0 {
		out["notParsable"] = notParsable
	}
	if len(notFound) > 0 {
		out["notFound"] = notFound
	}
	return out
}

// eventsOfCalendar are the events that belong to a calendar.
func (f *fakeCore) eventsOfCalendar(calendar string) []map[string]any {
	var out []map[string]any
	for _, e := range f.CalEvents {
		if jobj(e["calendarIds"])[calendar] == true {
			out = append(out, e)
		}
	}
	return out
}

// eventExport plays CalendarEvent/export: the events of a calendar, as one blob of the user's own, or none when there is no event.
func (f *fakeCore) eventExport(args map[string]any) map[string]any {
	f.Exports = append(f.Exports, args)
	calendar, _ := args["calendarId"].(string)
	events := f.eventsOfCalendar(calendar)
	if len(events) == 0 {
		return map[string]any{"accountId": args["accountId"], "blobId": nil, "type": nil, "size": 0, "notFound": nil}
	}
	var out strings.Builder
	out.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//fake core//EN\r\n")
	var written []string
	for _, e := range events {
		out.WriteString("BEGIN:VEVENT\r\nUID:" + jstr(e["uid"]) + "\r\nSUMMARY:" + jstr(e["title"]) + "\r\n")
		if s := jstr(e["start"]); len(s) >= 19 {
			out.WriteString("DTSTART:" + strings.NewReplacer("-", "", ":", "").Replace(s) + "\r\n")
		}
		out.WriteString("END:VEVENT\r\n")
		written = append(written, jstr(e["id"]))
	}
	out.WriteString("END:VCALENDAR\r\n")
	if f.Uploads == nil {
		f.Uploads = map[string]fakeUpload{}
	}
	id := fmt.Sprintf("ex-%d", len(f.Exports))
	f.Uploads[id] = fakeUpload{Type: "text/calendar; charset=utf-8", Data: out.String()}
	return map[string]any{"accountId": args["accountId"], "blobId": id, "type": "text/calendar; charset=utf-8", "size": out.Len(),
		"ids": slices.Clone(written), "notFound": nil}
}
