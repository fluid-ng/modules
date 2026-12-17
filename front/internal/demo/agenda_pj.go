// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// itemFile is the content of a file uploaded to an event or a task.
type itemFile struct {
	typeMIME string
	body     []byte
}

// attachFiles gives a written record, an event or a task, its files, as the server would: those
// kept, by the form (reuse, when reuseSet) or, without its choice, all of the record's (old); then
// the mail's parts it carries; then the uploads (files), used up. Parts are numbered after the
// description, from 2. prefix names the record's files (see fileKey).
func (s *Store) attachFiles(ctx context.Context, prefix string, files []string, reuse []mail.Reuse, reuseSet bool, old []mail.Attachment) ([]mail.Attachment, error) {
	var out []mail.Attachment
	keep := old
	if reuseSet {
		keep = nil
		for _, r := range reuse {
			if r.Msg != "" {
				a, ok := s.attachmentOf(r.Msg, r.Part)
				if !ok {
					return nil, fmt.Errorf("%w: part %s of message %s", mail.ErrNotFound, r.Part, r.Msg)
				}
				keep = append(keep, a)
			} else if i := slices.IndexFunc(old, func(a mail.Attachment) bool { return a.Part == r.Part }); i >= 0 {
				keep = append(keep, old[i])
			}
		}
	}
	if s.itemFiles == nil {
		s.itemFiles = map[string]itemFile{}
	}
	// Each file's content, by its place in out; nil for a mail's part, whose content is the demo's.
	var contents []*itemFile
	for _, a := range keep {
		var c *itemFile
		if f, ok := s.itemFiles[prefix+a.Part]; ok {
			c = &f
		}
		out, contents = append(out, a), append(contents, c)
	}
	for _, aid := range files {
		d, ok := s.depots[aid]
		if !ok {
			return nil, fmt.Errorf("%w: upload %s", mail.ErrNotFound, aid)
		}
		delete(s.depots, aid)
		out = append(out, mail.Attachment{Name: d.name, Size: mail.SizeIn(i18n.From(ctx), int64(len(d.body))), Ext: mail.File{Name: d.name}.Ext(), Type: d.typeMIME})
		contents = append(contents, &itemFile{d.typeMIME, d.body})
	}
	for i := range out {
		out[i].Part = strconv.Itoa(i + 2)
		if contents[i] != nil {
			s.itemFiles[prefix+out[i].Part] = *contents[i]
		} else {
			delete(s.itemFiles, prefix+out[i].Part) // a mail's part, now at the place of an upload
		}
	}
	return out, nil
}

// attachEvent gives a written event its files (attachFiles): old are the record's.
func (s *Store) attachEvent(ctx context.Context, e *mail.Event, old []mail.Attachment) error {
	out, err := s.attachFiles(ctx, fileKey(e.ID, e.Occurrence, ""), e.Files, e.Reuse, e.ReuseSet, old)
	if err != nil {
		return err
	}
	e.Attachments, e.Files, e.Reuse, e.ReuseSet = out, nil, nil, false
	return nil
}

// fileKey names a file of an event, or of a date of a series, which shares its identifier; a
// task's has no date.
func fileKey(id, occurrence, part string) string { return id + "|" + occurrence + "/" + part }

// fileOf returns a record's file, among its files l: what was uploaded, or, for a mail's, the
// demo's own content of that kind. prefix names the record's files (see fileKey).
func (s *Store) fileOf(prefix string, l []mail.Attachment, part string) (*mail.AttachmentBlob, error) {
	for _, a := range l {
		if a.Part != part {
			continue
		}
		if f, ok := s.itemFiles[prefix+part]; ok {
			return &mail.AttachmentBlob{Name: a.Name, Type: f.typeMIME, Body: io.NopCloser(strings.NewReader(string(f.body)))}, nil
		}
		if a.Image() {
			return &mail.AttachmentBlob{Name: a.Name, Type: a.Type, Body: imageDemo(640, 360)}, nil
		}
		return &mail.AttachmentBlob{Name: a.Name, Type: a.Type, Body: io.NopCloser(strings.NewReader("Pièce jointe de démonstration : " + a.Name))}, nil
	}
	return nil, mail.ErrNotFound
}

// EventAttachment returns an event's file (fileOf).
// EventOriginal makes up the invitation as a server would keep it: its headers and its iCalendar.
func (s *Store) EventOriginal(ctx context.Context, id, occurrence string) (*mail.AttachmentBlob, error) {
	e, err := s.Event(ctx, id, occurrence)
	if err != nil {
		return nil, err
	}
	raw := "Subject: " + e.Title + "\r\nContent-Type: text/calendar; method=REQUEST; charset=utf-8\r\n\r\n" +
		"BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:" + e.UID + "\r\nSUMMARY:" + e.Title + "\r\nLOCATION:" + e.Location +
		"\r\nDTSTART:" + e.Start.UTC().Format("20060102T150405Z") + "\r\nDTEND:" + e.End.UTC().Format("20060102T150405Z") +
		"\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	return &mail.AttachmentBlob{Name: "message-" + id + ".eml", Type: "message/rfc822", Body: io.NopCloser(strings.NewReader(raw))}, nil
}

func (s *Store) EventAttachment(_ context.Context, id, occurrence, part string) (*mail.AttachmentBlob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.exceptions[keyOccurrence(id, occurrence)]
	if !ok || occurrence == "" {
		i := s.indexEv(id)
		if i < 0 {
			return nil, mail.ErrNotFound
		}
		e = s.events[i]
	}
	return s.fileOf(fileKey(e.ID, e.Occurrence, ""), e.Attachments, part)
}
