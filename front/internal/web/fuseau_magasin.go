// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// zonedStore gives the dates of mails, files and application passwords in the account's time
// zone: the server gives instants, and the pages write them as they come. Classic writes a mail's
// date where the browser is (AjxDateUtil.computeDateStr, a JavaScript Date) and its agenda in the
// account's zone (AjxTimezone.DEFAULT); the front writes its pages on the server, which knows only
// the account's. Every reader of those dates passes here, the pages need not think of it.
type zonedStore struct {
	mail.Store
}

// Zone is the account's time zone, or the session's end: a token Zimbra refuses stops the handler
// that asks, before it computes anything. A source without sessions only has Timezone.
func (z zonedStore) Zone(ctx context.Context) (*time.Location, error) {
	if zs, ok := z.Store.(interface {
		Zone(context.Context) (*time.Location, error)
	}); ok {
		return zs.Zone(ctx)
	}
	return z.Store.Timezone(ctx), nil
}

// Locale is the account's language when the source reads it (zimbraPrefLocale), "" when it does not.
func (z zonedStore) Locale(ctx context.Context) (string, error) {
	if ls, ok := z.Store.(interface {
		Locale(context.Context) (string, error)
	}); ok {
		return ls.Locale(ctx)
	}
	return "", nil
}

func (s *Server) zone(ctx context.Context) (*time.Location, error) {
	return s.store.(zonedStore).Zone(ctx)
}

// in puts these instants in loc. A zero one stays zero (« none »): IsZero ignores the zone.
func in(loc *time.Location, times ...*time.Time) {
	for _, t := range times {
		*t = t.In(loc)
	}
}

func (z zonedStore) conversations(ctx context.Context, l []mail.Conversation) {
	if len(l) == 0 {
		return
	}
	loc := z.Timezone(ctx)
	for i := range l {
		in(loc, &l[i].Date)
	}
}

func (z zonedStore) files(ctx context.Context, l []mail.File) {
	if len(l) == 0 {
		return
	}
	loc := z.Timezone(ctx)
	for i := range l {
		in(loc, &l[i].Modified, &l[i].Created)
	}
}

func (z zonedStore) List(ctx context.Context, folderID string, f mail.Filter, offset, limit int) ([]mail.Conversation, error) {
	l, err := z.Store.List(ctx, folderID, f, offset, limit)
	z.conversations(ctx, l)
	return l, err
}

func (z zonedStore) Search(ctx context.Context, query string, limit int) ([]mail.Conversation, error) {
	l, err := z.Store.Search(ctx, query, limit)
	z.conversations(ctx, l)
	return l, err
}

func (z zonedStore) Thread(ctx context.Context, id, folderID string) (*mail.Thread, error) {
	t, err := z.Store.Thread(ctx, id, folderID)
	if t != nil {
		loc := z.Timezone(ctx)
		in(loc, &t.Date)
		for i := range t.Messages {
			message(loc, &t.Messages[i])
		}
	}
	return t, err
}

func (z zonedStore) Message(ctx context.Context, id string) (*mail.Message, error) {
	m, err := z.Store.Message(ctx, id)
	if m != nil {
		message(z.Timezone(ctx), m)
	}
	return m, err
}

func (z zonedStore) AttachedMessage(ctx context.Context, msg, part string) (*mail.Message, error) {
	m, err := z.Store.AttachedMessage(ctx, msg, part)
	if m != nil {
		message(z.Timezone(ctx), m)
	}
	return m, err
}

// message puts a message's dates in loc: its own, and those of the invitation it carries.
func message(loc *time.Location, m *mail.Message) {
	in(loc, &m.Date, &m.Scheduled)
	if m.Invitation != nil {
		in(loc, &m.Invitation.Start, &m.Invitation.End)
	}
}

func (z zonedStore) ListFiles(ctx context.Context, folder string, ordering mail.SortFiles, start, nb int) ([]mail.File, bool, error) {
	l, more, err := z.Store.ListFiles(ctx, folder, ordering, start, nb)
	z.files(ctx, l)
	return l, more, err
}

func (z zonedStore) SearchFiles(ctx context.Context, q string, nb int) ([]mail.File, error) {
	l, err := z.Store.SearchFiles(ctx, q, nb)
	z.files(ctx, l)
	return l, err
}

func (z zonedStore) File(ctx context.Context, id string) (*mail.File, error) {
	f, err := z.Store.File(ctx, id)
	if f != nil {
		in(z.Timezone(ctx), &f.Modified, &f.Created)
	}
	return f, err
}

func (z zonedStore) FileNamed(ctx context.Context, folder, name string) (*mail.File, error) {
	f, err := z.Store.FileNamed(ctx, folder, name)
	if f != nil {
		in(z.Timezone(ctx), &f.Modified, &f.Created)
	}
	return f, err
}

func (z zonedStore) VersionsFile(ctx context.Context, id string) ([]mail.VersionFile, error) {
	l, err := z.Store.VersionsFile(ctx, id)
	if len(l) > 0 {
		loc := z.Timezone(ctx)
		for i := range l {
			in(loc, &l[i].Date)
		}
	}
	return l, err
}

func (z zonedStore) AppPasswords(ctx context.Context) ([]mail.AppPassword, error) {
	l, err := z.Store.AppPasswords(ctx)
	if len(l) > 0 {
		loc := z.Timezone(ctx)
		for i := range l {
			in(loc, &l[i].Created, &l[i].LastUsed)
		}
	}
	return l, err
}

// Me is the demo's account, when the store has one (see Server.account).
func (z zonedStore) Me() string {
	if m, ok := z.Store.(interface{ Me() string }); ok {
		return m.Me()
	}
	return ""
}

// localeWriter is a source that writes the account's language.
type localeWriter interface {
	WriteLocale(context.Context, string) error
}

// CanWriteLocale says whether the source reads and writes the account's language: the page offers the
// setting only then.
func (z zonedStore) CanWriteLocale() bool {
	_, r := z.Store.(interface {
		Locale(context.Context) (string, error)
	})
	_, w := z.Store.(localeWriter)
	return r && w
}

// WriteLocale sets the account's language when the source can.
func (z zonedStore) WriteLocale(ctx context.Context, code string) error {
	if w, ok := z.Store.(localeWriter); ok {
		return w.WriteLocale(ctx, code)
	}
	return mail.ErrRefused
}
