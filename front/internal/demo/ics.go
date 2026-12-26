// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"cmp"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// ExportCalendar writes the calendar's events in iCalendar, what the demo knows of them.
func (s *Store) ExportCalendar(_ context.Context, id string) (*mail.AttachmentBlob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//zcs-ng//demo//FR\r\n")
	for _, e := range s.events {
		if e.CalendarID != id {
			continue
		}
		b.WriteString("BEGIN:VEVENT\r\nUID:" + e.ID + "@demo\r\nSUMMARY:" + icsText(e.Title) + "\r\n")
		if e.WholeDay {
			b.WriteString("DTSTART;VALUE=DATE:" + e.Start.In(s.zone()).Format("20060102") + "\r\nDTEND;VALUE=DATE:" + e.End.In(s.zone()).Format("20060102") + "\r\n")
		} else {
			b.WriteString("DTSTART:" + e.Start.UTC().Format("20060102T150405Z") + "\r\nDTEND:" + e.End.UTC().Format("20060102T150405Z") + "\r\n")
		}
		if e.Location != "" {
			b.WriteString("LOCATION:" + icsText(e.Location) + "\r\n")
		}
		if e.Description != "" {
			b.WriteString("DESCRIPTION:" + icsText(e.Description) + "\r\n")
		}
		b.WriteString("END:VEVENT\r\n")
	}
	b.WriteString("END:VCALENDAR\r\n")
	return &mail.AttachmentBlob{Name: "agenda.ics", Type: "text/calendar", Body: io.NopCloser(strings.NewReader(b.String()))}, nil
}

var (
	icsEvent = regexp.MustCompile(`(?s)BEGIN:VEVENT\r?\n(.*?)END:VEVENT`)
	icsLine  = regexp.MustCompile(`(?m)^([A-Z-]+)((?:;[^:\r\n]*)?):(.*?)\r?$`)
	icsFold  = regexp.MustCompile(`\r?\n[ \t]`)
	icsTZID  = regexp.MustCompile(`TZID=([^;]+)`)
)

// ImportCalendar reads what the demo can read of each event: an event of the same UID is
// replaced, as the server keeps it by UID; one without a title or a start is skipped.
func (s *Store) ImportCalendar(_ context.Context, id string, ics []byte) (mail.CalendarImport, error) {
	unfolded := icsFold.ReplaceAllString(string(ics), "")
	blocks := icsEvent.FindAllStringSubmatch(unfolded, -1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rightRefused(id) {
		return mail.CalendarImport{}, mail.ErrRefused
	}
	taken := 0
	for _, block := range blocks {
		e := mail.Event{CalendarID: id, Organizer: true, Availability: "B"}
		uid := ""
		for _, l := range icsLine.FindAllStringSubmatch(block[1], -1) {
			switch l[1] {
			case "UID":
				uid = l[3]
			case "SUMMARY":
				e.Title = icsUntext(l[3])
			case "LOCATION":
				e.Location = icsUntext(l[3])
			case "DESCRIPTION":
				e.Description = icsUntext(l[3])
			case "DTSTART":
				e.Start, e.WholeDay = icsTime(l[2], l[3], s.zone())
			case "DTEND":
				e.End, _ = icsTime(l[2], l[3], s.zone())
			}
		}
		if e.Title == "" || e.Start.IsZero() {
			continue
		}
		if !e.End.After(e.Start) {
			e.End = e.Start.Add(time.Hour)
			if e.WholeDay {
				e.End = e.Start.AddDate(0, 0, 1)
			}
		}
		sum := sha1.Sum([]byte(cmp.Or(uid, block[1])))
		e.ID = "ics" + hex.EncodeToString(sum[:6])
		if i := s.indexEv(e.ID); i >= 0 {
			s.events[i] = e
		} else {
			s.events = append(s.events, e)
		}
		taken++
	}
	return mail.CalendarImport{Total: len(blocks), Taken: taken, Refused: len(blocks) - taken}, nil
}

// icsTime reads a date of the file: in UTC (« Z »), in its TZID, a whole day (VALUE=DATE), or
// floating, then in the account's zone.
func icsTime(params, v string, loc *time.Location) (time.Time, bool) {
	if m := icsTZID.FindStringSubmatch(params); m != nil {
		if l, err := time.LoadLocation(strings.Trim(m[1], `"`)); err == nil {
			loc = l
		}
	}
	if t, err := time.ParseInLocation("20060102", v, loc); err == nil {
		return t, true
	}
	if t, err := time.Parse("20060102T150405Z", v); err == nil {
		return t, false
	}
	t, _ := time.ParseInLocation("20060102T150405", v, loc)
	return t, false
}

func icsText(s string) string {
	return strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\n", `\n`).Replace(s)
}

func icsUntext(s string) string {
	return strings.NewReplacer(`\\`, `\`, `\;`, ";", `\,`, ",", `\n`, "\n", `\N`, "\n").Replace(s)
}
