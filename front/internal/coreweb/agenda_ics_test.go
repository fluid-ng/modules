// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// icsFile is an iCalendar file of n events with the uids u1, u2…, under a METHOD when it names one.
func icsFile(method string, n int) string {
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//essai//EN\r\n")
	if method != "" {
		b.WriteString("METHOD:" + method + "\r\n")
	}
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "BEGIN:VEVENT\r\nUID:u%d\r\nSUMMARY:Événement %d\r\nDTSTART:202701%02dT100000Z\r\nEND:VEVENT\r\n", i, i, i+1)
	}
	b.WriteString("END:VCALENDAR\r\n")
	return b.String()
}

func withICal(t *testing.T) (*Store, *fakeCore, context.Context) {
	t.Helper()
	s, f, ctx := withWrites(t)
	f.ICal = true
	return s, f, ctx
}

// The export of an own calendar: its events as a file, asked of the core by its calendar alone, under the capabilities of the files.
func TestExportCalendar(t *testing.T) {
	s, f, ctx := withICal(t)
	blob, err := s.ExportCalendar(ctx, mail.PrimaryCalendar)
	if err != nil {
		t.Fatal(err)
	}
	defer blob.Body.Close()
	body, _ := io.ReadAll(blob.Body)
	if !strings.Contains(string(body), "SUMMARY:Réunion") || !strings.Contains(string(body), "SUMMARY:Congé") || strings.Contains(string(body), "Point d'équipe") {
		t.Errorf("the file of the calendar: %q", body)
	}
	ask := f.Exports[len(f.Exports)-1]
	if ask["calendarId"] != "cal-a" || ask["accountId"] != "A1" || ask["ids"] != nil {
		t.Errorf("asked: %+v", ask)
	}
	var using []any
	for _, r := range f.Seen {
		if calls, _ := r.Body["methodCalls"].([]any); len(calls) > 0 {
			if c, _ := calls[0].([]any); len(c) > 0 && c[0] == "CalendarEvent/export" {
				using, _ = r.Body["using"].([]any)
			}
		}
	}
	for _, c := range []string{capCore, capCalendars, capICalendar} {
		if !slices.Contains(using, any(c)) {
			t.Errorf("using %v lacks %s", using, c)
		}
	}
}

// A calendar with no event gives no file: the core writes nothing, and the front says so without a download.
func TestExportOfAnEmptyCalendar(t *testing.T) {
	s, f, ctx := withICal(t)
	f.CalEvents = slices.DeleteFunc(f.CalEvents, func(e map[string]any) bool { return jobj(e["calendarIds"])["cal-b"] == true })
	downloads := 0
	for _, r := range f.Seen {
		if strings.HasPrefix(r.Path, "/jmap/download/") {
			downloads++
		}
	}
	_, err := s.ExportCalendar(ctx, "cal-b")
	if !errors.Is(err, errCalendarEmpty) {
		t.Fatalf("an empty calendar: %v", err)
	}
	after := 0
	for _, r := range f.Seen {
		if strings.HasPrefix(r.Path, "/jmap/download/") {
			after++
		}
	}
	if after != downloads {
		t.Error("a download for a file that does not exist")
	}
}

func TestCalendarExportRefusals(t *testing.T) {
	s, f, ctx := withICal(t)
	f.ExportFull = true
	if _, err := s.ExportCalendar(ctx, mail.PrimaryCalendar); !errors.Is(err, errExportTooBig) {
		t.Errorf("uploads over their quota: %v", err)
	}
	f.ExportFull, f.ExportTooLarge = false, true
	if _, err := s.ExportCalendar(ctx, mail.PrimaryCalendar); !errors.Is(err, errCalendarTooLong) {
		t.Errorf("a calendar too large: %v", err)
	}
	f.ExportTooLarge = false
	if _, err := s.ExportCalendar(ctx, "zz"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("an unknown calendar: %v", err)
	}
	s, _, ctx = withWrites(t) // the session is kept: another core, which has no files
	if _, err := s.ExportCalendar(ctx, mail.PrimaryCalendar); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("the core without the files: %v", err)
	}
}

func TestExportOfASharedCalendarIsNotOffered(t *testing.T) {
	s, f, ctx := withICal(t)
	f.Shared = map[string]*fakeShare{"S1": {Name: "bob@example.org", Calendars: []map[string]any{
		newCalendar("bc1", "Bob", true, map[string]any{"isSubscribed": true, "myRights": map[string]any{"mayReadItems": true, "mayWriteAll": true}}),
	}}}
	if _, err := s.ExportCalendar(ctx, joinID("S1", "bc1")); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a share: %v", err)
	}
}

// The import: a file of three events makes three, in the calendar, with no invitation and nothing of what the parse gave null or of the file.
func TestImportCalendar(t *testing.T) {
	s, f, ctx := withICal(t)
	before := len(f.CalEvents)
	res, err := s.ImportCalendar(ctx, mail.PrimaryCalendar, []byte(icsFile("", 3)))
	if err != nil || res != (mail.CalendarImport{Total: 3, Taken: 3}) {
		t.Fatalf("%+v %v", res, err)
	}
	if len(f.CalEvents) != before+3 {
		t.Fatalf("%d events", len(f.CalEvents))
	}
	set := f.Sets[len(f.Sets)-1]
	if set["sendSchedulingMessages"] != false || set["accountId"] != "A1" {
		t.Errorf("invites no one: %+v", set)
	}
	for _, o := range jobj(set["create"]) {
		c := jobj(o)
		if jobj(c["calendarIds"])["cal-a"] != true || len(jobj(c["calendarIds"])) != 1 {
			t.Errorf("the calendar: %+v", c)
		}
		for _, k := range []string{"id", "baseEventId", "isDraft", "isOrigin", "method"} {
			if _, ok := c[k]; ok {
				t.Errorf("%s is sent", k)
			}
		}
	}
	// The file went up as a text/calendar and was read by the core.
	var up fakeUpload
	for _, u := range f.Uploads {
		if strings.HasPrefix(u.Data, "BEGIN:VCALENDAR") {
			up = u
		}
	}
	if up.Type != "text/calendar; charset=utf-8" {
		t.Errorf("the upload: %+v", up)
	}
	// The same file again: each uid is the account's already.
	res, err = s.ImportCalendar(ctx, mail.PrimaryCalendar, []byte(icsFile("", 3)))
	if err != nil || res != (mail.CalendarImport{Total: 3, Existing: 3}) {
		t.Errorf("the same file again: %+v %v", res, err)
	}
	if len(f.CalEvents) != before+3 {
		t.Errorf("events doubled: %d", len(f.CalEvents))
	}
}

// A file that publishes, or invites, holds events; the METHOD that parse puts on each of them is the file's, and the core refuses an event that
// carries one: it goes before the creation. A cancellation, a reply and any method the front does not know are messages, not events.
func TestImportByMethod(t *testing.T) {
	for _, c := range []struct {
		method string
		want   mail.CalendarImport
	}{
		{"PUBLISH", mail.CalendarImport{Total: 3, Taken: 3}},
		{"REQUEST", mail.CalendarImport{Total: 3, Taken: 3}},
		{"CANCEL", mail.CalendarImport{Total: 3, Refused: 3}},
		{"REPLY", mail.CalendarImport{Total: 3, Refused: 3}},
		{"COUNTER", mail.CalendarImport{Total: 3, Refused: 3}},
		{"X-ESSAI", mail.CalendarImport{Total: 3, Refused: 3}},
		{"", mail.CalendarImport{Total: 3, Taken: 3}},
	} {
		t.Run(c.method, func(t *testing.T) {
			s, f, ctx := withICal(t)
			before := len(f.CalEvents)
			res, err := s.ImportCalendar(ctx, mail.PrimaryCalendar, []byte(icsFile(c.method, 3)))
			if err != nil || res != c.want {
				t.Fatalf("%+v %v", res, err)
			}
			if len(f.CalEvents) != before+c.want.Taken {
				t.Errorf("%d events made", len(f.CalEvents)-before)
			}
		})
	}
}

// A uid that the core holds out of sight (a task, what /get does not show) is forbidden: refused, never doubled; one the file gives twice
// is the account's the second time. The others of the file pass.
func TestImportRefusalsOfTheSet(t *testing.T) {
	s, f, ctx := withICal(t)
	f.HiddenUIDs = map[string]bool{"u2": true}
	// u1, u2 (hidden), u3, and u1 again, in one file.
	two := strings.Replace(icsFile("", 3), "END:VCALENDAR\r\n", "BEGIN:VEVENT\r\nUID:u1\r\nSUMMARY:Encore\r\nDTSTART:20270120T100000Z\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n", 1)
	res, err := s.ImportCalendar(ctx, mail.PrimaryCalendar, []byte(two))
	if err != nil || res != (mail.CalendarImport{Total: 4, Taken: 2, Existing: 1, Refused: 1}) {
		t.Errorf("%+v %v", res, err)
	}
}

// The core judges the file whole at the parse: a file that does not read, holds none, or holds more than 10 000, is one refusal.
func TestImportOfAFileTheCoreDoesNotRead(t *testing.T) {
	s, f, ctx := withICal(t)
	many := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\n" + strings.Repeat("BEGIN:VEVENT\r\nUID:x\r\nDTSTART:20270101T100000Z\r\nEND:VEVENT\r\n", fakeMaxParseEvents+1) + "END:VCALENDAR\r\n"
	noStart := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:a\r\nSUMMARY:Sans début\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	for name, file := range map[string]string{"none": "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nEND:VCALENDAR\r\n", "no start": noStart, "10 001": many} {
		before := len(f.CalEvents)
		if _, err := s.ImportCalendar(ctx, mail.PrimaryCalendar, []byte(file)); !errors.Is(err, errCalendarNotRead) {
			t.Errorf("%s: %v", name, err)
		}
		if len(f.CalEvents) != before {
			t.Errorf("%s: events made", name)
		}
	}
}

func TestCalendarImportRefusals(t *testing.T) {
	s, f, ctx := withICal(t)
	file := []byte(icsFile("", 1))
	if _, err := s.ImportCalendar(ctx, "zz", file); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("an unknown calendar: %v", err)
	}
	f.Calendars[0]["myRights"] = map[string]any{"mayReadItems": true}
	if _, err := s.ImportCalendar(ctx, "cal-b", file); !errors.Is(err, mail.ErrRefused) {
		t.Errorf("a calendar the account does not write: %v", err)
	}
	if _, err := s.ImportCalendar(ctx, mail.PrimaryCalendar, make([]byte, maxCalendarFile+1)); !errors.Is(err, errCalendarNotRead) {
		t.Errorf("more than 8 MiB: %v", err)
	}
	s, _, ctx = withWrites(t) // the session is kept: another core, which has no files
	if _, err := s.ImportCalendar(ctx, mail.PrimaryCalendar, file); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("the core without the files: %v", err)
	}
}

// A request holds so many events as the core's bounds say: a file of five events with a set of two makes three requests.
func TestImportInSeveralRequests(t *testing.T) {
	s, f, ctx := withICal(t)
	f.MaxSet = 2
	sets := len(f.Sets)
	res, err := s.ImportCalendar(ctx, mail.PrimaryCalendar, []byte(icsFile("", 5)))
	if err != nil || res != (mail.CalendarImport{Total: 5, Taken: 5}) {
		t.Fatalf("%+v %v", res, err)
	}
	if n := len(f.Sets) - sets; n != 3 {
		t.Errorf("%d requests", n)
	}
}

// A request holds what maxSizeRequest says: the events of a file go so many to a request as fit, one too large for a request alone is
// refused (it would make the core refuse the whole request), and the others pass.
func TestImportBySizeOfRequest(t *testing.T) {
	s, f, ctx := withICal(t)
	f.MaxRequest = 4096 + 1000 // what a request holds besides its events is 4096: 1000 octets of events a request
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\n")
	for i := 1; i <= 5; i++ {
		fmt.Fprintf(&b, "BEGIN:VEVENT\r\nUID:s%d\r\nSUMMARY:%s\r\nDTSTART:202701%02dT100000Z\r\nEND:VEVENT\r\n", i, strings.Repeat("x", 200), i+1)
	}
	fmt.Fprintf(&b, "BEGIN:VEVENT\r\nUID:big\r\nSUMMARY:%s\r\nDTSTART:20270120T100000Z\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n", strings.Repeat("y", 3000))
	sets := len(f.Sets)
	res, err := s.ImportCalendar(ctx, mail.PrimaryCalendar, []byte(b.String()))
	if err != nil || res != (mail.CalendarImport{Total: 6, Taken: 5, Refused: 1}) {
		t.Fatalf("%+v %v", res, err)
	}
	if n := len(f.Sets) - sets; n < 2 || n > 4 {
		t.Errorf("%d requests for five events at 1000 octets a request: they are neither one by one nor all at once", n)
	}
	for _, set := range f.Sets[sets:] {
		if b, _ := json.Marshal(set["create"]); len(b) > 1000 {
			t.Errorf("a request of %d octets of events", len(b))
		}
	}
}
