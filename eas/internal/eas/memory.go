// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Memory is an account held in memory, for tests and for -demo: it accepts any non-empty password.
type Memory struct {
	MobileSyncOff bool     // the account may not use a device
	Aliases       []string // the account's other addresses
	Locale        string   // the account's language (zimbraPrefLocale), "" for none

	mu             sync.Mutex
	seq            int
	nextID         int
	msgs           map[string]*memMessage
	departures     []departure
	Sent           [][]byte // messages received by SendMIME
	calendars      []mail.Folder
	appts          map[string]*Appointment
	RefuseCalendar bool     // the server turns down calendar writes
	Responses      []string // answers to invitations
	SentCopies     []bool   // SaveCopy of each message, in the same order
	unique         map[string]bool
	wake           chan struct{}
	attachmentData map[string][]byte
	folders        []mail.Folder
	outOfOffice    mail.Absence
	AccountAddress string

	// Directory answers Contacts.
	Directory []mail.Address
	// Last is the last message received by SendMIME, without its body.
	Last Outgoing
}

type memMessage struct {
	m   mail.Message
	seq int
}

// departure is a message that left a folder.
type departure struct {
	id, folder string
	seq        int
}

// NewMemory returns an empty account.
func NewMemory() *Memory {
	return &Memory{msgs: map[string]*memMessage{}, unique: map[string]bool{}, wake: make(chan struct{}),
		attachmentData: map[string][]byte{}, nextID: 100, AccountAddress: "camille@example.org",
		Directory: []mail.Address{{Name: "Claire Martin", Email: "claire@example.org"}, {Name: "Claire Durand", Email: "c.durand@example.org"},
			{Name: "Julien Roux", Email: "julien@example.org"}},
		folders: []mail.Folder{
			{ID: "2", Name: "Inbox", Icon: "inbox"},
			{ID: "flag", Name: "Flagged", Icon: "flag"},
			{ID: "6", Name: "Drafts", Icon: "draft"},
			{ID: "5", Name: "Sent", Icon: "sent"},
			{ID: "3", Name: "Trash", Icon: "trash"},
			{ID: "257", Name: "Projects", Short: "Projects", Icon: "folder"},
			{ID: "258", Name: "Quotes", Short: "Quotes", Icon: "folder", Depth: 1},
			{ID: "t-1", Name: "Urgent", Icon: "tag", IsTag: true},
		}}
}

// Add drops a received message in a folder, and returns its identifier.
func (s *Memory) Add(folder, from, email, subject, text string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	id := strconv.Itoa(s.nextID)
	s.msgs[id] = &memMessage{m: mail.Message{ID: id, FolderID: folder, Subject: subject, From: from, Email: email, Date: time.Now(), Unread: true,
		ListTo: []mail.Address{{Name: "Camille Bernard", Email: s.AccountAddress}}, ReplyTo: mail.Address{Name: from, Email: email},
		Paragraphs: []string{text}}}
	s.touch(id)
	return id
}

// AddAttachment attaches a file to a message.
func (s *Memory) AddAttachment(id, name string, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.msgs[id]
	part := strconv.Itoa(len(m.m.Attachments) + 2)
	m.m.Attachments = append(m.m.Attachments, mail.Attachment{Name: name, Part: part, Type: "application/octet-stream", Bytes: int64(len(body))})
	s.attachmentData[id+"/"+part] = body
}

// SetHTML gives a message an HTML body.
func (s *Memory) SetHTML(id, html string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// As with mail.Store: an HTML message has no text beside it.
	s.msgs[id].m.HTML, s.msgs[id].m.Paragraphs = html, nil
}

// MarkOnServer changes the state of a message as another client would.
func (s *Memory) MarkOnServer(id string, read bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.msgs[id].m.Unread = !read
	s.touch(id)
}

// DeleteOnServer removes a message as another client would.
func (s *Memory) DeleteOnServer(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.remove(id)
}

// State returns a copy of a message, or nil.
func (s *Memory) State(id string) *mail.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.msgs[id]
	if !ok {
		return nil
	}
	c := m.m
	return &c
}

func (s *Memory) touch(id string) {
	s.seq++
	s.msgs[id].seq = s.seq
	s.signal()
}

func (s *Memory) remove(id string) {
	m := s.msgs[id]
	s.seq++
	s.departures = append(s.departures, departure{id: id, folder: m.m.FolderID, seq: s.seq})
	delete(s.msgs, id)
	s.signal()
}

func (s *Memory) signal() {
	close(s.wake)
	s.wake = make(chan struct{})
}

func (s *Memory) Login(_ context.Context, account, password string) (string, error) {
	if account == "" || password == "" {
		return "", mail.ErrCredentials
	}
	return "token-" + account, nil
}

func (s *Memory) Logout(context.Context, string) error { return nil }

// Access gives the mailbox's address, whatever name opened it, with Aliases, and says the account
// may use a device, unless MobileSyncOff says otherwise.
func (s *Memory) Access(context.Context) (Account, error) {
	return Account{Name: s.AccountAddress, Aliases: s.Aliases, MobileSync: !s.MobileSyncOff, Locale: s.Locale}, nil
}

func (s *Memory) Folders(context.Context) ([]Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append(foldersEAS(s.folders), calendarsEAS(s.calendars)...), nil
}

// AddAppointment puts an item in the main calendar, which appears with its first item.
func (s *Memory) AddAppointment(a *Appointment) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.calendars == nil {
		s.calendars = []mail.Folder{{ID: mail.PrimaryCalendar, Name: "Agenda", View: "appointment"}}
		s.appts = map[string]*Appointment{}
	}
	s.nextID++
	id := strconv.Itoa(s.nextID)
	s.msgs[id] = &memMessage{m: mail.Message{ID: id, FolderID: mail.PrimaryCalendar, Date: time.Now()}}
	s.appts[id] = a
	s.touch(id)
	return id
}

// ReplaceAppointment replaces an item, as another client would.
func (s *Memory) ReplaceAppointment(id string, a *Appointment) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.appts[id] = a
	s.touch(id)
}

func (s *Memory) AccountZone(context.Context) *time.Location {
	if loc, err := time.LoadLocation("Europe/Paris"); err == nil {
		return loc
	}
	return time.UTC
}

func (s *Memory) CreateAppointment(_ context.Context, calendar string, a *Appointment) (string, error) {
	if s.RefuseCalendar {
		return "", fmt.Errorf("%w (refused)", ErrMessage)
	}
	return s.AddAppointment(a), nil
}

func (s *Memory) ChangeAppointment(_ context.Context, id string, a *Appointment) error {
	if s.RefuseCalendar {
		return fmt.Errorf("%w (refused)", ErrMessage)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.appts[id] == nil {
		return mail.ErrNotFound
	}
	s.appts[id] = a
	s.touch(id)
	return nil
}

func (s *Memory) DeleteAppointment(_ context.Context, id string) error {
	if s.RefuseCalendar {
		return fmt.Errorf("%w (refused)", ErrMessage)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.appts[id] == nil {
		return mail.ErrNotFound
	}
	delete(s.appts, id)
	s.remove(id)
	return nil
}

func (s *Memory) MoveAppointment(_ context.Context, id, calendar string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.msgs[id]
	if m == nil {
		return mail.ErrNotFound
	}
	m.m.FolderID = calendar
	s.touch(id)
	return nil
}

func (s *Memory) RespondToMeeting(_ context.Context, id string, _ bool, verb string, instance time.Time) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.appts[id]
	if a == nil {
		return "", mail.ErrNotFound
	}
	s.Responses = append(s.Responses, verb)
	c := *a
	c.Attendees = slices.Clone(a.Attendees)
	for i := range c.Attendees {
		if c.Attendees[i].Email == s.AccountAddress {
			c.Attendees[i].Status = map[string]string{"ACCEPT": "AC", "TENTATIVE": "TE", "DECLINE": "DE"}[verb]
		}
	}
	s.appts[id] = &c
	s.touch(id)
	return id, nil
}

func (s *Memory) CreateCalendar(_ context.Context, name string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	id := strconv.Itoa(s.nextID + firstUserFolder)
	s.calendars = append(s.calendars, mail.Folder{ID: id, Name: name, View: "appointment"})
	return id, nil
}

func (s *Memory) Appointment(_ context.Context, id string) (*Appointment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := s.appts[id]; a != nil {
		return a, nil
	}
	return nil, mail.ErrNotFound
}

func (s *Memory) folderIndex(id string) int {
	return slices.IndexFunc(s.folders, func(f mail.Folder) bool { return f.ID == id })
}

func (s *Memory) CreateFolder(_ context.Context, name, parent string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.folders {
		if f.Short == name || f.Name == name {
			return "", mail.ErrExistsAlready
		}
	}
	s.nextID++
	id := strconv.Itoa(s.nextID + firstUserFolder) // as at Zimbra: beyond the system folders
	f := mail.Folder{ID: id, Name: name, Short: name, Icon: "folder"}
	i := len(s.folders)
	if p := s.folderIndex(parent); p >= 0 {
		f.Depth = s.folders[p].Depth + 1
		i = p + 1
	}
	s.folders = slices.Insert(s.folders, i, f)
	s.signal()
	return id, nil
}

func (s *Memory) UpdateFolder(_ context.Context, id, name, parent string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.folderIndex(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	s.folders[i].Name, s.folders[i].Short = name, name
	s.signal()
	return nil
}

func (s *Memory) TrashFolder(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.folderIndex(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	s.folders[i].Trash = true
	s.signal()
	return nil
}

// Search finds the messages whose subject contains the first word in quotes.
func (s *Memory) Search(_ context.Context, query string, offset, limit int) (*Results, error) {
	if strings.Contains(query, "ERROR") {
		return nil, ErrQuery
	}
	_, rest, _ := strings.Cut(query, `"`)
	word, _, _ := strings.Cut(rest, `"`)
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []string
	for id, m := range s.msgs {
		if strings.Contains(strings.ToLower(m.m.Subject), strings.ToLower(word)) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	slices.Reverse(ids)
	r := &Results{}
	for i := offset; i < len(ids) && len(r.Messages) < limit; i++ {
		r.Messages = append(r.Messages, Hit{ID: ids[i], Folder: s.msgs[ids[i]].m.FolderID})
	}
	r.More = offset+len(r.Messages) < len(ids)
	return r, nil
}

func (s *Memory) Contacts(_ context.Context, prefix string) ([]mail.Address, error) {
	var out []mail.Address
	for _, a := range s.Directory {
		if strings.Contains(strings.ToLower(a.Name+" "+a.Email), strings.ToLower(prefix)) {
			out = append(out, a)
		}
	}
	return out, nil
}

func (s *Memory) OutOfOffice(context.Context) (mail.Absence, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.outOfOffice, nil
}

func (s *Memory) SetOutOfOffice(_ context.Context, a mail.Absence) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outOfOffice = a
	return nil
}

func (s *Memory) Changes(_ context.Context, folder, token string, since time.Time) (*Delta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	base := -1
	if token != "" {
		var err error
		if base, err = strconv.Atoi(token); err != nil {
			return nil, fmt.Errorf("unreadable token: %w", err)
		}
	}
	delta := &Delta{Token: strconv.Itoa(s.seq)}
	for id, m := range s.msgs {
		if m.m.FolderID == folder && m.seq > base && m.m.Date.After(since) {
			delta.Present = append(delta.Present, id)
		}
	}
	slices.Sort(delta.Present)
	if base >= 0 {
		for _, o := range s.departures {
			if o.folder == folder && o.seq > base {
				delta.Deleted = append(delta.Deleted, o.id)
			}
		}
	}
	return delta, nil
}

func (s *Memory) Message(_ context.Context, id string) (*mail.Message, error) {
	if m := s.State(id); m != nil {
		return m, nil
	}
	return nil, mail.ErrNotFound
}

func (s *Memory) Original(_ context.Context, id string) (*mail.AttachmentBlob, error) {
	m := s.State(id)
	if m == nil {
		return nil, mail.ErrNotFound
	}
	raw := fmt.Sprintf("From: %s\r\nSubject: %s\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n", m.Email, m.Subject, strings.Join(m.Paragraphs, "\r\n"))
	return &mail.AttachmentBlob{Name: "message.eml", Type: "message/rfc822", Body: io.NopCloser(strings.NewReader(raw))}, nil
}

func (s *Memory) Attachment(_ context.Context, msg, part string) (*mail.AttachmentBlob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.attachmentData[msg+"/"+part]
	if !ok {
		return nil, mail.ErrNotFound
	}
	return &mail.AttachmentBlob{Name: "piece", Type: "application/octet-stream", Body: io.NopCloser(strings.NewReader(string(b)))}, nil
}

func (s *Memory) Mark(_ context.Context, id string, read, flagged *bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.msgs[id]
	if !ok {
		return mail.ErrNotFound
	}
	if read != nil {
		m.m.Unread = !*read
	}
	if flagged != nil {
		m.m.Flagged = *flagged
	}
	s.touch(id)
	return nil
}

func (s *Memory) Trash(ctx context.Context, id string) error { return s.Move(ctx, id, "3") }

func (s *Memory) Move(_ context.Context, id, folder string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.msgs[id]
	if !ok {
		return mail.ErrNotFound
	}
	s.seq++
	s.departures = append(s.departures, departure{id: id, folder: m.m.FolderID, seq: s.seq})
	m.m.FolderID = folder
	s.touch(id)
	return nil
}

func (s *Memory) SendMIME(_ context.Context, e Outgoing) error {
	b, err := io.ReadAll(e.Body)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.Unique != "" && s.unique[e.Unique] {
		return nil
	}
	s.unique[e.Unique] = true
	s.Sent = append(s.Sent, b)
	s.SentCopies = append(s.SentCopies, e.SaveCopy)
	e.Body = nil
	s.Last = e
	return nil
}

func (s *Memory) Identity(context.Context) (mail.Identity, error) {
	return mail.Identity{Name: "Camille Bernard", Email: s.AccountAddress}, nil
}

// WaitForChange returns on a change, or after thirty seconds.
func (s *Memory) WaitForChange(ctx context.Context, _ *mail.WaitState) (bool, error) {
	s.mu.Lock()
	wake := s.wake
	s.mu.Unlock()
	select {
	case <-wake:
		return true, nil
	case <-time.After(30 * time.Second):
		return false, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}
