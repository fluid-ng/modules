// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/html/charset"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// An attachment added to the agenda or to the contacts from the reading pane, as Classic's links on
// an attachment (ZmMailMsgView: « Ajouter dans le calendrier » for an .ics, « Contacts » for a
// .vcf). The front reads the part at Zimbra, by the message and its part number: the browser sends
// nothing else, never the content. What the file holds is shown first; nothing is imported until
// « Importer », which reads the part again.
const (
	maxPartImport    = 2 << 20 // what is read of the part
	maxImportEntries = 200     // cards or events imported at once; past them, the file goes through Agenda or Contacts
	maxImportShown   = 50      // entries listed before the import
)

// importKind says what an attachment can be added to: "agenda" for an iCalendar file, "contacts"
// for a vCard, "" for anything else.
func importKind(a mail.Attachment) string {
	kind := strings.ToLower(strings.TrimSpace(strings.Split(a.Type, ";")[0]))
	ext := strings.ToLower(path.Ext(a.Name))
	switch {
	case kind == "text/calendar" || kind == "application/ics" || ext == ".ics":
		return "agenda"
	case kind == "text/vcard" || kind == "text/x-vcard" || kind == "text/directory" || ext == ".vcf" || ext == ".vcard":
		return "contacts"
	}
	return ""
}

// ImportPartView is the dialog of an attachment's import: what it holds, where it goes, or what
// was done.
type ImportPartView struct {
	CSRF    string
	Name    string
	Kind    string // agenda, contacts
	Entries []ImportEntry
	Count   int // entries of the file; Entries shows maxImportShown of them, More the others
	More    int
	Max     int
	Targets []mail.Folder
	Action  string
	Done    string
}

// ImportEntry is an event or a card, as the dialog lists it.
type ImportEntry struct{ Title, Detail string }

var (
	errPartTooLarge = errors.New("part too large")
	blockEvent      = regexp.MustCompile(`(?is)BEGIN:VEVENT.*?END:VEVENT`)
	unfold          = strings.NewReplacer("\r\n ", "", "\r\n\t", "", "\n ", "", "\n\t", "")
	unescapeValue   = strings.NewReplacer(`\n`, " ", `\N`, " ", `\,`, ",", `\;`, ";", `\\`, `\`)
)

// readPartImport reads an importable attachment of a message, decoded into UTF-8.
func (s *Server) readPartImport(ctx context.Context, msg, part string) (mail.Attachment, string, string, error) {
	a, err := s.attachmentOf(ctx, msg, part)
	if err != nil {
		return a, "", "", err
	}
	kind := importKind(a)
	if a.Part == "" || kind == "" {
		return a, "", "", mail.ErrNotFound
	}
	p, err := s.store.AttachmentBlob(ctx, msg, part)
	if err != nil {
		return a, "", "", err
	}
	defer p.Body.Close()
	var body io.Reader = p.Body
	if decoded, err := charset.NewReader(p.Body, p.Type); err == nil {
		body = decoded
	}
	text, err := io.ReadAll(io.LimitReader(body, maxPartImport+1))
	if err != nil {
		return a, "", "", err
	}
	if len(text) > maxPartImport {
		return a, "", "", errPartTooLarge
	}
	return a, kind, string(text), nil
}

// attachmentOf reads message msg and finds its attachment numbered part, among its own or those of
// the messages attached to it (findAttachment). The zero Attachment: there is none.
func (s *Server) attachmentOf(ctx context.Context, msg, part string) (mail.Attachment, error) {
	m, err := s.store.Message(ctx, msg)
	if err != nil {
		return mail.Attachment{}, err
	}
	return s.findAttachment(ctx, msg, m.Attachments, part, 1)
}

// findAttachment finds the attachment numbered part among l, the attachments of msg or of a message
// attached to it: the parts of an attached message keep their numbers in msg, so the one wanted is
// looked for in the messages attached on the way to it, as deep as the reading goes (attached in
// joint.go). The zero Attachment: there is none. A message attached that cannot be read is passed
// by, as the reading does; the session ending, or the request, is the caller's.
func (s *Server) findAttachment(ctx context.Context, msg string, l []mail.Attachment, part string, depth int) (mail.Attachment, error) {
	for _, x := range l {
		if x.Part == part {
			return x, nil
		}
	}
	if depth > maxAttachedDepth {
		return mail.Attachment{}, nil
	}
	for _, x := range l {
		if x.Type != "message/rfc822" || !strings.HasPrefix(part, x.Part+".") {
			continue
		}
		inner, err := s.store.AttachedMessage(ctx, msg, x.Part)
		if ctx.Err() != nil {
			return mail.Attachment{}, ctx.Err()
		}
		if errors.Is(err, mail.ErrSession) {
			return mail.Attachment{}, err
		}
		if err != nil {
			continue
		}
		a, err := s.findAttachment(ctx, msg, inner.Attachments, part, depth+1)
		if err != nil || a.Part != "" {
			return a, err
		}
	}
	return mail.Attachment{}, nil
}

// field is the first value of a property of a card or an event, unfolded and unescaped.
func field(block, name string) string {
	for _, line := range strings.Split(unfold.Replace(block), "\n") {
		line = strings.TrimRight(line, "\r")
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if k, _, _ := strings.Cut(key, ";"); strings.EqualFold(k, name) {
			return strings.TrimSpace(unescapeValue.Replace(value))
		}
	}
	return ""
}

// entriesOf lists the cards or the events of a file.
func (s *Server) entriesOf(ctx context.Context, kind, text string) []ImportEntry {
	var out []ImportEntry
	if kind == "contacts" {
		for _, card := range mail.SplitVCard(text) {
			name := field(card, "FN")
			if name == "" {
				name = strings.TrimSpace(strings.ReplaceAll(field(card, "N"), ";", " "))
			}
			out = append(out, ImportEntry{Title: name, Detail: field(card, "EMAIL")})
		}
		return out
	}
	loc := s.store.Timezone(ctx)
	for _, event := range blockEvent.FindAllString(text, -1) {
		out = append(out, ImportEntry{Title: field(event, "SUMMARY"), Detail: icsWhen(field(event, "DTSTART"), loc)})
	}
	return out
}

// icsWhen writes an event's start as the dialog shows it: a day, or a day and an hour, in the
// account's time zone when the file gives it in UTC.
func icsWhen(v string, loc *time.Location) string {
	if t, err := time.Parse("20060102T150405Z", v); err == nil {
		return t.In(loc).Format("02/01/2006 15:04")
	}
	if t, err := time.Parse("20060102T150405", v); err == nil {
		return t.Format("02/01/2006 15:04")
	}
	if t, err := time.Parse("20060102", v); err == nil {
		return t.Format("02/01/2006")
	}
	return v
}

// importTargets are where a file may go: the account's own calendars, or its own address books.
func (s *Server) importTargets(ctx context.Context, kind string) ([]mail.Folder, error) {
	var out []mail.Folder
	if kind == "agenda" {
		l, err := s.store.Calendars(ctx)
		for _, f := range l {
			if calendarOwn(f) {
				out = append(out, f)
			}
		}
		return out, err
	}
	l, err := s.store.AddressBooks(ctx)
	for _, f := range l {
		if ownBook(f) {
			out = append(out, f)
		}
	}
	return out, err
}

// importPart shows what an attachment holds (GET), or adds it to the target chosen (POST).
func (s *Server) importPart(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if r.Method == http.MethodPost && !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	a, kind, text, err := s.readPartImport(ctx, r.PathValue("msg"), r.PathValue("part"))
	if errors.Is(err, errPartTooLarge) {
		s.refuse(w, r, lang(r).T("This attachment is too big to be added from here: save it, then import it."))
		return
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	entries := s.entriesOf(ctx, kind, text)
	v := ImportPartView{CSRF: tokenCSRF(w, r), Name: a.Name, Kind: kind, Count: len(entries), Max: maxImportEntries,
		Action: s.prefix + "/d/" + r.PathValue("dossier") + "/m/" + r.PathValue("id") + "/msg/" + r.PathValue("msg") + "/pj/" + r.PathValue("part") + "/importer"}
	switch {
	case len(entries) == 0 && kind == "agenda":
		s.refuse(w, r, lang(r).T("This attachment holds no event."))
		return
	case len(entries) == 0:
		s.refuse(w, r, lang(r).T("This attachment holds no vCard."))
		return
	case len(entries) > maxImportEntries:
		s.refuse(w, r, lang(r).Tf("This attachment holds %d entries: beyond %d, save it, then import it from %s.",
			len(entries), maxImportEntries, lang(r).T(map[string]string{"agenda": i18n.Mark("the calendar"), "contacts": i18n.Mark("the contacts")}[kind])))
		return
	}
	if v.Targets, err = s.importTargets(ctx, kind); err != nil {
		s.failure(w, r, err)
		return
	}
	if r.Method != http.MethodPost {
		v.Entries = entries[:min(len(entries), maxImportShown)]
		v.More = len(entries) - len(v.Entries)
		s.render(w, r, "import-pj", v)
		return
	}
	target := r.PostFormValue("cible")
	i := -1
	for j, f := range v.Targets {
		if f.ID == target {
			i = j
		}
	}
	if i < 0 {
		s.refuse(w, r, lang(r).T("Choose where to add it."))
		return
	}
	if kind == "agenda" {
		taken, total, err := s.store.ImportCalendar(ctx, target, []byte(text))
		if err != nil {
			s.failure(w, r, err)
			return
		}
		v.Done = lang(r).Tf("In “%s”: %s", v.Targets[i].Name, importDone(lang(r), taken, total))
	} else {
		cards := mail.SplitVCard(text)
		for _, c := range cards {
			if err := s.store.ImportVCard(ctx, target, c); err != nil {
				s.failure(w, r, err)
				return
			}
		}
		v.Done = lang(r).Tf("In “%s”: %s", v.Targets[i].Name, lang(r).Nf(len(cards), "%d card added.", "%d cards added."))
	}
	s.render(w, r, "import-pj", v)
}
