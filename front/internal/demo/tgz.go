// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"archive/tar"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"mime"
	netmail "net/mail"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The demo's archive is what the server writes without its metadata (meta=0): one entry per
// message (.eml), a card file per address book (.vcf), a calendar file per calendar (.ics), and the
// files as they are, each in its folder's path. The tasks stay out: the demo cannot write them. A
// search keeps messages only: the demo's search reads nothing else.
// Its import reads the same kinds of entries, by their extension, as the server does those that
// come without metadata (ArchiveFormatter.addData).

// ArchiveRights: everything allowed, no period required; demoExportDays sets one, for the tests.
func (s *Store) ArchiveRights(context.Context) (mail.ArchiveRights, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return mail.ArchiveRights{Export: !s.noExport, Import: !s.noImport, MaxDays: s.exportDays}, nil
}

// LimitExport sets a class of service that limits exports to so many days, or forbids them.
func (s *Store) LimitExport(days int, forbidden bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.exportDays, s.noExport = days, forbidden
}

// ForbidImport sets a class of service without the import.
func (s *Store) ForbidImport() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noImport = true
}

// archiveSystem: the system folders, under the names the server gives them in an archive.
var archiveSystem = []mail.Folder{
	{ID: mail.FolderInbox, Name: "Boîte de réception", Short: "Inbox"},
	{ID: "6", Name: "Brouillons", Short: "Drafts"},
	{ID: "5", Name: "Envoyés", Short: "Sent"},
	{ID: "4", Name: "Indésirables", Short: "Junk"},
	{ID: mail.AddressBookContacts, Name: "Contacts", Short: "Contacts", View: "contact"},
	{ID: mail.AddressBookEmailed, Name: "Contacts émis", Short: "Emailed Contacts", View: "contact"},
}

// ArchiveFolders: the system folders, then the account's own, each with its path.
func (s *Store) ArchiveFolders(context.Context) ([]mail.Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.archiveFolders(), nil
}

func (s *Store) archiveFolders() []mail.Folder {
	out := slices.Clone(archiveSystem)
	for i := range out {
		out[i].Path = "/" + out[i].Short
	}
	for _, f := range s.folders {
		if f.Share || f.Link || f.Trash || slices.ContainsFunc(out, func(o mail.Folder) bool { return o.ID == f.ID }) {
			continue
		}
		label, p := []string{cmpName(f)}, []string{cmpName(f)}
		for parent := s.parents[f.ID]; parent != ""; parent = s.parents[parent] {
			if i := s.position(parent); i >= 0 {
				label = append([]string{cmpName(s.folders[i])}, label...)
				p = append([]string{cmpName(s.folders[i])}, p...)
			}
		}
		out = append(out, mail.Folder{ID: f.ID, Name: strings.Join(label, " / "), Short: cmpName(f), Path: "/" + strings.Join(p, "/"), Depth: len(label) - 1, View: f.View})
	}
	return out
}

func cmpName(f mail.Folder) string { return cmp.Or(f.Short, f.Name) }

// within says whether a folder is the one asked for, or under it; everything when none is.
func (s *Store) within(folder, asked string) bool {
	return asked == "" || slices.Contains(s.family(asked), folder)
}

func wants(types []string, kind string) bool {
	return len(types) == 0 || slices.ContainsFunc(types, func(t string) bool { return slices.Contains(strings.Split(t, ","), kind) })
}

type archiveEntry struct {
	name string
	date time.Time
	body []byte
}

// ExportArchive writes the archive. The demo's account is small: it is made whole, then read.
func (s *Store) ExportArchive(ctx context.Context, e mail.ArchiveExport) (*mail.AttachmentBlob, error) {
	var found map[string]bool // the conversations a search keeps
	if e.Query != "" {
		convs, err := s.Search(ctx, e.Query, 1<<20)
		if err != nil {
			return nil, err
		}
		found = map[string]bool{}
		for _, c := range convs {
			found[c.ID] = true
		}
	}
	var entries []archiveEntry
	s.mu.Lock()
	folders := s.archiveFolders()
	pathOf := func(id string) string {
		if i := slices.IndexFunc(folders, func(f mail.Folder) bool { return f.ID == id }); i >= 0 {
			return strings.TrimPrefix(folders[i].Path, "/")
		}
		return ""
	}
	inPeriod := func(t time.Time) bool {
		return (e.From.IsZero() || !t.Before(e.From)) && (e.To.IsZero() || t.Before(e.To))
	}
	if wants(e.Types, "message") {
		for _, c := range s.convs {
			if found != nil && !found[c.ID] {
				continue
			}
			for _, m := range c.Messages {
				dir := pathOf(m.FolderID)
				if dir == "" || !s.within(m.FolderID, e.Folder) || !inPeriod(m.Date) {
					continue
				}
				entries = append(entries, archiveEntry{dir + "/" + m.ID + ".eml", m.Date, []byte(emlOf(m))})
			}
		}
	}
	var books, calendars []string
	for _, f := range folders {
		switch {
		case e.Query != "" || !s.within(f.ID, e.Folder):
		case f.View == "contact" && wants(e.Types, "contact"):
			books = append(books, f.ID)
		case f.View == "appointment" && wants(e.Types, "appointment"):
			calendars = append(calendars, f.ID)
		}
	}
	if wants(e.Types, "document") && e.Query == "" {
		for _, f := range s.files {
			if dir := pathOf(f.FolderID); dir != "" && s.within(f.FolderID, e.Folder) && len(f.versions) > 0 && inPeriod(f.Created) {
				entries = append(entries, archiveEntry{dir + "/" + f.Name, f.Created, f.versions[len(f.versions)-1].body})
			}
		}
	}
	s.mu.Unlock()
	for _, b := range books {
		if body := readBlob(s.ExportAddressBook(ctx, b)); bytes.Contains(body, []byte("BEGIN:VCARD")) {
			entries = append(entries, archiveEntry{pathOf(b) + "/contacts.vcf", time.Now(), body})
		}
	}
	for _, c := range calendars {
		if body := readBlob(s.ExportCalendar(ctx, c)); bytes.Contains(body, []byte("BEGIN:VEVENT")) {
			entries = append(entries, archiveEntry{pathOf(c) + "/agenda.ics", time.Now(), body})
		}
	}
	if len(entries) == 0 {
		return nil, mail.ErrNothingToExport
	}
	archive, err := writeArchive(entries)
	if err != nil {
		return nil, err
	}
	return &mail.AttachmentBlob{Name: "camille.bernard.tgz", Type: "application/x-compressed-tar", Body: io.NopCloser(bytes.NewReader(archive))}, nil
}

func writeArchive(entries []archiveEntry) ([]byte, error) {
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for _, a := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: a.name, Mode: 0o644, Size: int64(len(a.body)), ModTime: a.date, Typeflag: tar.TypeReg}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(a.body); err != nil {
			return nil, err
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func readBlob(a *mail.AttachmentBlob, err error) []byte {
	if err != nil {
		return nil
	}
	defer a.Body.Close()
	body, _ := io.ReadAll(a.Body)
	return body
}

// emlOf writes what the demo knows of a message, as a message source.
func emlOf(m mail.Message) string {
	from := (&netmail.Address{Name: m.From, Address: m.Email}).String()
	h := "From: " + from + "\r\nTo: " + m.To + "\r\nSubject: " + mime.QEncoding.Encode("utf-8", m.Subject) + "\r\nDate: " + m.Date.Format(time.RFC1123Z) + "\r\n"
	if m.MessageID != "" {
		h += "Message-ID: " + m.MessageID + "\r\n"
	}
	return h + "MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n" + strings.Join(m.Paragraphs, "\r\n\r\n") + "\r\n"
}

// maxDemoEntry: the demo keeps what it imports in memory; an entry beyond this is not taken.
const maxDemoEntry = 8 << 20

// ImportArchive reads the archive as it arrives, one entry at a time.
func (s *Store) ImportArchive(ctx context.Context, i mail.ArchiveImport, archive io.Reader) ([]mail.ImportWarning, error) {
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return nil, mail.ErrUnreadable
	}
	tr := tar.NewReader(gz)
	s.mu.Lock()
	folders := s.archiveFolders()
	if i.Duplicates == mail.DuplicatesReset {
		// The destination is emptied first, as the server does, the system folders kept.
		s.convs = slices.DeleteFunc(s.convs, func(c mail.Thread) bool { return c.FolderID != "3" && s.within(c.FolderID, i.Folder) })
		s.contacts = slices.DeleteFunc(s.contacts, func(c mail.Contact) bool { return s.within(c.AddressBookID, i.Folder) })
	}
	s.mu.Unlock()
	var warnings []mail.ImportWarning
	warn := func(code, name, message string) {
		warnings = append(warnings, mail.ImportWarning{Code: code, Path: name, Message: message})
	}
	// destination: the folder asked for, or the one the entry's path names, or the default of its
	// kind (the server would create the path: the demo does not).
	destination := func(dir, view, fallback string) (string, bool) {
		if i.Folder != "" {
			f := slices.IndexFunc(folders, func(f mail.Folder) bool { return f.ID == i.Folder })
			return i.Folder, f >= 0 && folders[f].View == view
		}
		if f := slices.IndexFunc(folders, func(f mail.Folder) bool { return f.View == view && strings.EqualFold(f.Path, "/"+dir) }); f >= 0 {
			return folders[f].ID, true
		}
		return fallback, true
	}
	read := 0
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if read == 0 {
				return nil, mail.ErrUnreadable
			}
			warn("formatter.UNKNOWN_ERROR", "", err.Error())
			break
		}
		read++
		name := h.Name
		if h.Typeflag != tar.TypeReg || strings.HasPrefix(name, "__MACOSX/") || strings.HasSuffix(name, ".meta") {
			continue
		}
		dir, file := path.Split(strings.TrimPrefix(name, "/"))
		dir = strings.TrimSuffix(dir, "/")
		kind, view, fallback := "document", "document", mail.FolderFiles
		switch strings.ToLower(path.Ext(file)) {
		case ".eml":
			kind, view, fallback = "message", "", mail.FolderInbox
		case ".vcf":
			kind, view, fallback = "contact", "contact", mail.AddressBookContacts
		case ".ics":
			kind, view, fallback = "appointment", "appointment", mail.PrimaryCalendar
		}
		if !wants(i.Types, kind) {
			continue
		}
		if h.Size > maxDemoEntry {
			warn("formatter.UNKNOWN_ERROR", name, "entry too large for the demo")
			continue
		}
		body, err := io.ReadAll(io.LimitReader(tr, maxDemoEntry))
		if err != nil {
			warn("formatter.UNKNOWN_ERROR", name, err.Error())
			break
		}
		folder, ok := destination(dir, view, fallback)
		if !ok {
			warn("formatter.INVALID_TYPE", name, "folder cannot contain item type "+kind)
			continue
		}
		switch kind {
		case "message":
			if err := s.importEML(folder, body, i.Duplicates); err != nil {
				warn("formatter.UNKNOWN_ERROR", name, err.Error())
			}
		case "contact":
			if !bytes.Contains(body, []byte("BEGIN:VCARD")) {
				warn("formatter.MISSING_VCARD_FIELDS", name, "no contact fields found in vcard")
				continue
			}
			for _, card := range strings.SplitAfter(string(body), "END:VCARD") {
				if strings.Contains(card, "BEGIN:VCARD") {
					_ = s.ImportVCard(ctx, folder, card)
				}
			}
		case "appointment":
			if _, _, err := s.ImportCalendar(ctx, folder, body); err != nil {
				warn("formatter.UNKNOWN_ERROR", name, err.Error())
			}
		default:
			s.mu.Lock()
			_, err := s.addFile(folder, file, "", body)
			s.mu.Unlock()
			if errors.Is(err, mail.ErrExistsAlready) && i.Duplicates == mail.DuplicatesIgnore {
				continue
			}
			if err != nil {
				warn("formatter.MISMATCHED_TYPE", name, "cannot overwrite non matching data")
			}
		}
	}
	return warnings, nil
}

// importEML files a message source in a folder, a conversation of its own. One the folder has
// already, by its Message-ID, is skipped, or replaced when the import asks for it.
func (s *Store) importEML(folder string, body []byte, d mail.Duplicates) error {
	m, err := netmail.ReadMessage(bytes.NewReader(body))
	if err != nil {
		return err
	}
	from, _ := netmail.ParseAddress(m.Header.Get("From"))
	if from == nil {
		from = &netmail.Address{Address: m.Header.Get("From")}
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
	if err != nil {
		subject = m.Header.Get("Subject")
	}
	date, err := m.Header.Date()
	if err != nil {
		date = time.Now()
	}
	text, _ := io.ReadAll(io.LimitReader(m.Body, maxDemoEntry))
	var paragraphs []string
	for _, p := range strings.Split(strings.ReplaceAll(string(text), "\r\n", "\n"), "\n\n") {
		if p = strings.TrimSpace(p); p != "" {
			paragraphs = append(paragraphs, p)
		}
	}
	id := m.Header.Get("Message-ID")
	s.mu.Lock()
	defer s.mu.Unlock()
	if id != "" {
		same := func(c mail.Thread) bool {
			return c.FolderID == folder && slices.ContainsFunc(c.Messages, func(x mail.Message) bool { return x.MessageID == id })
		}
		if slices.ContainsFunc(s.convs, same) {
			if d == mail.DuplicatesIgnore {
				return nil
			}
			s.convs = slices.DeleteFunc(s.convs, same)
		}
	}
	sender := mail.Address{Name: cmp.Or(from.Name, from.Address), Email: from.Address}
	snippet := ""
	if len(paragraphs) > 0 {
		snippet = paragraphs[0]
	}
	msg := mail.Message{ID: s.newID(), FolderID: folder, Subject: subject, MessageID: id, From: sender.Name, Email: sender.Email, Initials: sender.Initials(),
		Snippet: snippet, Date: date, To: m.Header.Get("To"), Paragraphs: paragraphs, Charge: true}
	s.convs = append([]mail.Thread{{Conversation: mail.Conversation{ID: msg.ID, FolderID: folder, From: msg.From, Email: msg.Email, Initials: msg.Initials,
		Subject: subject, Snippet: snippet, Date: date, Count: 1}, Messages: []mail.Message{msg}}}, s.convs...)
	return nil
}
