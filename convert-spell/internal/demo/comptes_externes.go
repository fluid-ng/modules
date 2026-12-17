// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"cmp"
	"context"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The demo's external accounts. One, made long ago in Classic, still goes in clear: the front
// shows it, and asks for SSL or STARTTLS before saving it. A test fails on the password
// « mauvais », and on a server whose name says « injoignable ».

const maxExternalDemo = 20

func externalsDemo() []mail.ExternalAccount {
	return []mail.ExternalAccount{{ID: "ds-1", Name: "Ancienne adresse", Kind: mail.ExternalPOP, Host: "pop.ailleurs.invalid", Port: 110,
		Security: mail.SecurityClear, Username: "camille", Folder: mail.FolderInbox, Enabled: true, LeaveOnServer: true, Interval: 10 * time.Minute}}
}

// ExternalSettings: both allowed; ForbidExternal sets a class of service without them.
func (s *Store) ExternalSettings(context.Context) (mail.ExternalSettings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return mail.ExternalSettings{POP: !s.noExternal, IMAP: !s.noExternal}, nil
}

// ForbidExternal is for the tests.
func (s *Store) ForbidExternal() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noExternal = true
}

func (s *Store) ExternalAccounts(context.Context) ([]mail.ExternalAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.externals), nil
}

func (s *Store) TestExternal(_ context.Context, a mail.ExternalAccount, password string) error {
	switch {
	case strings.Contains(a.Host, "injoignable"):
		return mail.ErrExternalUnreachable
	case password == "mauvais":
		return mail.ErrExternalLogin
	}
	return nil
}

func (s *Store) SaveExternal(ctx context.Context, a mail.ExternalAccount, password string) (string, error) {
	s.mu.Lock()
	taken := slices.ContainsFunc(s.externals, func(x mail.ExternalAccount) bool { return x.ID != a.ID && strings.EqualFold(x.Name, a.Name) })
	i := slices.IndexFunc(s.externals, func(x mail.ExternalAccount) bool { return x.ID == a.ID })
	count := len(s.externals)
	s.mu.Unlock()
	switch {
	case taken:
		return "", mail.ErrExistsAlready
	case a.ID != "" && i < 0:
		return "", mail.ErrNotFound
	case a.ID == "" && count >= maxExternalDemo:
		return "", mail.ErrTooManyExternal
	}
	if a.ID != "" {
		s.mu.Lock()
		defer s.mu.Unlock()
		old := s.externals[i]
		a.Folder, a.TwoWay, a.Interval, a.LastError, a.FailingSince = old.Folder, old.TwoWay, old.Interval, old.LastError, old.FailingSince
		s.externals[i] = a
		return a.ID, nil
	}
	// A new folder at the root, of its name, as the server makes one (l=-1).
	name := a.Name
	for n := 2; ; n++ {
		if err := s.CreateFolder(ctx, name, "", ""); err == nil {
			break
		}
		name = a.Name + "_" + strconv.Itoa(n) // the server adds a number likewise
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.folders {
		if f.Short == name && s.parents[f.ID] == "" {
			a.Folder = f.ID
		}
	}
	a.ID = "ds-" + s.newID()
	s.externals = append(s.externals, a)
	return a.ID, nil
}

func (s *Store) DeleteExternal(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.externals, func(x mail.ExternalAccount) bool { return x.ID == id })
	if i < 0 {
		return mail.ErrNotFound
	}
	s.externals = slices.Delete(s.externals, i, i+1)
	return nil
}

// demoCollection: how long the demo says a collection runs.
const demoCollection = 2 * time.Second

// ImportExternal brings one message into the account's folder.
func (s *Store) ImportExternal(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.externals, func(x mail.ExternalAccount) bool { return x.ID == id })
	if i < 0 {
		return mail.ErrNotFound
	}
	a := s.externals[i]
	if s.collected == nil {
		s.collected = map[string]time.Time{}
	}
	s.collected[id] = time.Now()
	folder := cmp.Or(a.Folder, mail.FolderInbox)
	m := mail.Message{ID: s.newID(), FolderID: folder, Subject: "Relevé depuis " + a.Host, From: a.Name, Email: a.Username + "@" + a.Host, Initials: "R",
		Date: time.Now(), Paragraphs: []string{"Un message relevé dans " + a.Name + "."}, Charge: true, Unread: true}
	s.convs = append([]mail.Thread{{Conversation: mail.Conversation{ID: m.ID, FolderID: folder, From: m.From, Email: m.Email, Initials: "R",
		Subject: m.Subject, Snippet: m.Paragraphs[0], Date: m.Date, Count: 1, Unread: true}, Messages: []mail.Message{m}}}, s.convs...)
	return nil
}

func (s *Store) ImportStatus(_ context.Context, id string) (mail.ImportStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.ContainsFunc(s.externals, func(x mail.ExternalAccount) bool { return x.ID == id }) {
		return mail.ImportStatus{}, mail.ErrNotFound
	}
	if time.Since(s.collected[id]) < demoCollection {
		return mail.ImportStatus{Running: true}, nil
	}
	return mail.ImportStatus{Success: true}, nil
}

// Resolve gives the demo's servers an address: one of documentation, which the demo allows
// (-demo opens 192.0.2.0/24), and a private one for a name that says « interne », which the front
// refuses.
func Resolve(_ context.Context, host string) ([]netip.Addr, error) {
	if strings.Contains(host, "interne") {
		return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil
	}
	return []netip.Addr{netip.MustParseAddr("192.0.2.10")}, nil
}

// DemoRanges is what the demo opens to external accounts.
const DemoRanges = "192.0.2.0/24"
