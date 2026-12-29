// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The iCalendar files of the core: CalendarEvent/parse reads a file as events and writes nothing, CalendarEvent/export writes the events
// of a calendar as a file, a blob of the user's own upload. The front uploads, parses, then makes the events by CalendarEvent/set, which
// judges their rights, uid and size as for any creation. The core judges the file as a whole at the parse (its size, the number of its
// events, whether it reads), and each event at the set.

const (
	// capICalendar is the core's capability for the files of an export.
	capICalendar = "https://fluid-ng.com/ns/jmap/icalendar"
	// capParse is the capability of the parse (draft-ietf-jmap-calendars, 5.13).
	capParse = "urn:ietf:params:jmap:calendars:parse"
	// maxCalendarFile is the largest file the parse reads, in bytes.
	maxCalendarFile = 8 << 20
)

var (
	errCalendarEmpty   = mail.Say(i18n.New("This calendar holds no event to export."))
	errCalendarTooLong = mail.Say(i18n.New("This calendar is too large to be exported in one file."))
	errCalendarNotRead = mail.Say(i18n.New("This file could not be read: it holds more than 8 MiB or 10,000 events, or none, or one of its events cannot be read (an event with no start, for instance)."))
)

// icalendar says whether the core gives the iCalendar files of an export.
func (j *jmapSession) icalendar() bool {
	_, ok := j.Capabilities[capICalendar]
	return ok && j.calendarsOffered()
}

// parsing says whether the core reads an iCalendar file into events.
func (j *jmapSession) parsing() bool {
	_, ok := j.Capabilities[capParse]
	return ok && j.calendarsOffered()
}

// ownCalendar finds a calendar of the account itself by the identifier the front gives it: a calendar of a share is not one.
func (s *Store) ownCalendar(ctx context.Context, id string) (*jmapSession, coreCalendar, error) {
	j, byID, err := s.calMap(ctx)
	if err != nil {
		return nil, coreCalendar{}, err
	}
	c, ok := byID[id]
	if !ok || c.acct != j.calendarsAccount() {
		return nil, coreCalendar{}, mail.ErrNotFound
	}
	return j, c, nil
}

// ExportCalendar writes a calendar of the account as an iCalendar file. A calendar with no event gives none: the core writes nothing, and
// the front says so without asking for a download.
func (s *Store) ExportCalendar(ctx context.Context, id string) (*mail.AttachmentBlob, error) {
	j, cal, err := s.ownCalendar(ctx, id)
	if err != nil {
		return nil, err
	}
	if !j.icalendar() {
		return nil, mail.ErrNotOffered
	}
	_, rs, err := s.api(ctx, []string{capCore, capCalendars, capICalendar},
		call("CalendarEvent/export", map[string]any{"accountId": cal.acct, "calendarId": cal.ID}, "x"))
	if err != nil {
		return nil, setError(err)
	}
	var got struct {
		BlobID *string `json:"blobId"`
	}
	if err := decode(rs[0], "CalendarEvent/export", &got); err != nil {
		var me *MethodError
		if errors.As(err, &me) {
			switch me.Type {
			case "overQuota":
				return nil, errExportTooBig
			case "requestTooLarge":
				return nil, errCalendarTooLong
			case "invalidArguments":
				return nil, mail.ErrNotFound // a calendar the user does not read says the words of one that does not exist
			}
		}
		return nil, setError(err)
	}
	if got.BlobID == nil || *got.BlobID == "" {
		return nil, errCalendarEmpty
	}
	// The file is an upload of the user's own account, whatever the calendar's.
	return s.download(ctx, "", *got.BlobID, "agenda.ics", "text/calendar")
}

// ImportCalendar adds the events of an iCalendar file to a calendar of the account, inviting no one. The file is uploaded and read by the
// core, which judges it whole; the events it gives are created so many at a time as a request holds, and the core judges each: one it
// already has by its uid (anywhere in the account) is counted, not made again; one it refuses, or that is not an event, is counted
// refused. Not atomic: an error comes with what was done before it.
func (s *Store) ImportCalendar(ctx context.Context, id string, ics []byte) (mail.CalendarImport, error) {
	var res mail.CalendarImport
	j, cal, err := s.ownCalendar(ctx, id)
	if err != nil {
		return res, err
	}
	if !j.parsing() {
		return res, mail.ErrNotOffered
	}
	if !cal.MyRights["mayWriteAll"] {
		return res, mail.ErrRefused
	}
	if len(ics) > maxCalendarFile {
		return res, errCalendarNotRead
	}
	events, err := s.parseCalendar(ctx, j, cal, ics)
	if err != nil {
		return res, err
	}
	res.Total = len(events)
	return res, s.createParsedEvents(ctx, j, cal, events, &res)
}

// parseCalendar uploads an iCalendar file and has the core read it: its events, or an error that says the file was not read.
func (s *Store) parseCalendar(ctx context.Context, j *jmapSession, cal coreCalendar, ics []byte) ([]map[string]any, error) {
	_, t, err := s.jmapSession(ctx)
	if err != nil {
		return nil, err
	}
	blob, err := s.putBlob(ctx, j, t, "text/calendar; charset=utf-8", bytes.NewReader(ics))
	if err != nil {
		return nil, err
	}
	_, rs, err := s.api(ctx, []string{capCore, capCalendars, capParse},
		call("CalendarEvent/parse", map[string]any{"accountId": cal.acct, "blobIds": []string{blob}}, "p"))
	if err != nil {
		return nil, setError(err)
	}
	var got struct {
		Parsed      map[string][]map[string]any `json:"parsed"`
		NotParsable []string                    `json:"notParsable"`
		NotFound    []string                    `json:"notFound"`
	}
	if err := decode(rs[0], "CalendarEvent/parse", &got); err != nil {
		return nil, setError(err)
	}
	switch {
	case len(got.NotFound) > 0:
		return nil, errImportGone // the core dropped the file between the upload and the reading
	case len(got.NotParsable) > 0:
		return nil, errCalendarNotRead
	}
	return got.Parsed[blob], nil
}

// importable says whether an event the parse gave is one to create: the METHOD of the file is on each of its events, and only a file that
// publishes events, or invites to them, holds events; a cancellation, a reply or any other method is a message about an event, and a method
// the front does not know is not taken for an event either.
func importable(e map[string]any) bool {
	m, _ := e["method"].(string)
	switch strings.ToLower(m) {
	case "", "publish", "request":
		return true
	}
	return false
}

// createParsedEvents makes the events the core read, in the calendar, so many at a time as maxObjectsInSet and maxSizeRequest allow,
// and counts what became of each.
func (s *Store) createParsedEvents(ctx context.Context, j *jmapSession, cal coreCalendar, events []map[string]any, res *mail.CalendarImport) error {
	budget := j.maxSizeRequest() - 4096 // what a request holds besides its events
	for i := 0; i < len(events); {
		create, used := map[string]any{}, 0
		var ids []string
		for ; i < len(events) && len(create) < j.maxSet(); i++ {
			if !importable(events[i]) {
				res.Refused++
				continue
			}
			event := map[string]any{}
			for k, v := range events[i] {
				// The null ones (id, baseEventId, isDraft, isOrigin) are what the front gives; the method is the file's, and the core
				// refuses an event that carries one.
				if v != nil && k != "method" {
					event[k] = v
				}
			}
			event["calendarIds"] = map[string]any{cal.ID: true}
			b, err := json.Marshal(event)
			if err != nil || len(b) > budget {
				res.Refused++ // alone, it would make the core refuse the whole request
				continue
			}
			if used+len(b) > budget && len(create) > 0 {
				break
			}
			id := "e" + strconv.Itoa(len(create))
			create[id], used = event, used+len(b)
			ids = append(ids, id)
		}
		if len(create) == 0 {
			continue
		}
		made, refused, err := s.eventCreates(ctx, cal.acct, create)
		if err != nil {
			return err
		}
		for _, id := range ids {
			r, bad := refused[id]
			switch {
			case made[id]:
				res.Taken++ // an event is taken when the core says it made it, not when it does not say it refused it
			case bad && r.Type == "alreadyExists":
				res.Existing++
			default:
				res.Refused++ // forbidden (a uid held by what the user does not see, or by a task), tooLarge, invalidProperties
			}
		}
	}
	return nil
}

// eventCreates sends one CalendarEvent/set of creations, with no invitation sent, and gives by their keys the events the core made and
// what it refused of the others.
func (s *Store) eventCreates(ctx context.Context, acct string, create map[string]any) (map[string]bool, map[string]setRefusal, error) {
	_, rs, err := s.api(ctx, []string{capCore, capCalendars},
		call("CalendarEvent/set", map[string]any{"accountId": acct, "create": create, "sendSchedulingMessages": false}, "s"))
	if err != nil {
		return nil, nil, setError(err)
	}
	var got struct {
		Created    map[string]json.RawMessage `json:"created"`
		NotCreated map[string]setRefusal      `json:"notCreated"`
	}
	if err := decode(rs[0], "CalendarEvent/set", &got); err != nil {
		return nil, nil, setError(err)
	}
	made := map[string]bool{}
	for id := range got.Created {
		made[id] = true
	}
	return made, got.NotCreated, nil
}
