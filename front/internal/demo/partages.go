// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// receivedDemo: what other accounts share with the fictitious account.
func receivedDemo() []mail.ShareReceived {
	return []mail.ShareReceived{
		{Owner: "claire.martin@exemple.fr", NameOwner: "Claire Martin", IDOwner: "zid-claire", IDFolder: "2",
			Path: "/Inbox", View: "message", Rights: mail.ReadRight},
		{Owner: "accueil@exemple.fr", NameOwner: "Accueil", IDOwner: "zid-accueil", IDFolder: "1",
			Path: "/", View: "message", Rights: mail.WriteRight},
		{Owner: "rh@exemple.fr", NameOwner: "Ressources humaines", IDOwner: "zid-rh", IDFolder: "7",
			Path: "/Contacts", View: "contact", Rights: mail.ReadRight},
		{Owner: "direction@exemple.fr", NameOwner: "Direction", IDOwner: "zid-direction", IDFolder: "10",
			Path: "/Calendar", View: "appointment", Rights: mail.WriteRight},
	}
}

// Access lists those who see a folder of the account.
func (s *Store) Access(_ context.Context, folder string) ([]mail.Access, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.access[folder]), nil
}

// Share grants access. Only an address of the fictitious domain exists.
func (s *Store) Share(_ context.Context, folder, address, rights string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !strings.HasSuffix(strings.ToLower(address), "@exemple.fr") {
		return mail.ErrUnknown
	}
	if s.access == nil {
		s.access = map[string][]mail.Access{}
	}
	l := s.access[folder]
	i := slices.IndexFunc(l, func(a mail.Access) bool { return strings.EqualFold(a.Name, address) })
	if i >= 0 {
		l[i].Rights = rights // like Zimbra: a second share replaces the first
		return nil
	}
	s.access[folder] = append(l, mail.Access{Name: address, ID: "zid-" + strings.ToLower(address), Rights: rights, Type: mail.GranteeUser})
	return nil
}

// ShareExternal invites an address outside the fictitious domain.
func (s *Store) ShareExternal(_ context.Context, folder, address, note string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shareNotices = append(s.shareNotices, ShareNotice{Folder: folder, Address: address, Action: mail.ShareNew, Note: note})
	if s.access == nil {
		s.access = map[string][]mail.Access{}
	}
	s.access[folder] = append(slices.DeleteFunc(s.access[folder], func(a mail.Access) bool { return strings.EqualFold(a.Name, address) }),
		mail.Access{Name: address, ID: address, Rights: mail.ReadRight, External: true, Type: mail.GranteeGuest})
	return nil
}

// publicID is the server's grantee of a public access (GuestAccount.GUID_PUBLIC).
const publicID = "99999999-9999-9999-9999-999999999999"

// SharePublic opens a folder to the public, read-only.
func (s *Store) SharePublic(_ context.Context, folder string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.access == nil {
		s.access = map[string][]mail.Access{}
	}
	s.access[folder] = append(slices.DeleteFunc(s.access[folder], func(a mail.Access) bool { return a.Type == mail.GranteePublic }),
		mail.Access{Name: publicID, ID: publicID, Rights: mail.ReadRight, Type: mail.GranteePublic})
	return nil
}

// PublicLink is the folder's address, as the server would write it for the fictitious account.
func (s *Store) PublicLink(ctx context.Context, folder string) (string, error) {
	for _, read := range []func(context.Context) ([]mail.Folder, error){s.Calendars, s.FoldersFiles} {
		l, err := read(ctx)
		if err != nil {
			return "", err
		}
		for _, f := range l {
			if f.ID == folder {
				return "https://exemple.fr/home/" + url.PathEscape(meDemo.Email) + "/" + url.PathEscape(f.Name), nil
			}
		}
	}
	return "", mail.ErrNotFound
}

// RemoveAccess takes back a grantee's access.
func (s *Store) RemoveAccess(_ context.Context, folder, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.access[folder] = slices.DeleteFunc(s.access[folder], func(a mail.Access) bool { return a.ID == id })
	return nil
}

// noticeShareDemo is the mail that announces a share. p points into the list of received shares:
// the message follows what becomes of it.
func noticeShareDemo(now time.Time, p *mail.ShareReceived) mail.Thread {
	subject := "Partage créé : agenda de " + p.NameOwner
	m := mail.Message{ID: "12", FolderID: "2", Subject: subject, From: p.NameOwner, Email: p.Owner, Initials: "DI",
		Snippet: p.NameOwner + " a partagé son agenda avec vous.", Date: now.Add(-3 * time.Hour), To: meDemo.Name, Charge: true,
		Paragraphs: []string{p.NameOwner + " a partagé son agenda avec vous.", "Rôle : lecture et écriture."},
		ReplyTo:    mail.Address{Name: p.NameOwner, Email: p.Owner}, Share: p}
	return mail.Thread{Conversation: mail.Conversation{ID: "12", FolderID: "2", From: p.NameOwner, Email: p.Owner, Initials: "DI",
		Subject: subject, Snippet: m.Snippet, Date: m.Date, Count: 1}, Messages: []mail.Message{m}}
}

// SharesReceived lists what the other accounts share.
func (s *Store) SharesReceived(context.Context) ([]mail.ShareReceived, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.received), nil
}

// SharesOf lists what an account shares with this one.
func (s *Store) SharesOf(_ context.Context, owner string) ([]mail.ShareReceived, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []mail.ShareReceived
	for _, r := range s.received {
		if r.IDOwner == owner {
			out = append(out, r)
		}
	}
	return out, nil
}

// DeclineShare keeps the message that declines a share: the demo sends nothing.
func (s *Store) DeclineShare(_ context.Context, d mail.ShareDecline) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.declined = append(s.declined, d)
	return nil
}

// Declined are the messages that declined a share, the latest last.
func (s *Store) Declined() []mail.ShareDecline {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.declined)
}

// Mount adds a received share to the account's list, with a bit of content.
func (s *Store) Mount(_ context.Context, p mail.ShareReceived) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.received, func(r mail.ShareReceived) bool {
		return r.IDOwner == p.IDOwner && r.IDFolder == p.IDFolder
	})
	if i < 0 {
		return mail.ErrNotFound
	}
	if s.received[i].Mounted {
		return mail.ErrExistsAlready
	}
	s.received[i].Mounted = true
	if p.View != "message" {
		s.mountOther(p)
		return nil
	}
	name := "Réception (" + p.NameOwner + ")"
	if p.Path == "/" {
		name = "Boîte (" + p.NameOwner + ")"
	}
	link := s.newID()
	sub := p.IDOwner + ":258"
	s.folders = append(s.folders,
		mail.Folder{ID: link, Name: name, Short: name, Icon: "user", Share: true, Link: true, Owner: p.Owner, Rights: p.Rights},
		mail.Folder{ID: sub, Name: "Dossiers", Short: "Dossiers", Icon: "folder", Depth: 1, Share: true, Owner: p.Owner, Rights: p.Rights})
	s.parents[link], s.parents[sub] = "", link
	when := time.Now().Add(-3 * time.Hour)
	message := func(id, folder, subject, text string) mail.Thread {
		m := mail.Message{ID: id, FolderID: folder, Subject: subject, From: "Julien Roux", Email: "julien.roux@exemple.fr", Initials: "JR",
			Snippet: text, Date: when, Unread: true, To: p.NameOwner, Paragraphs: []string{text},
			ReplyTo: mail.Address{Name: "Julien Roux", Email: "julien.roux@exemple.fr"}, ListTo: []mail.Address{{Name: p.NameOwner, Email: p.Owner}}}
		return mail.Thread{Conversation: mail.Conversation{ID: id, FolderID: folder, From: m.From, Email: m.Email, Initials: m.Initials,
			Subject: subject, Snippet: text, Date: when, Count: 1, Unread: true}, Messages: []mail.Message{m}}
	}
	s.convs = append(s.convs,
		message(p.IDOwner+":901", link, "Remplacement de "+p.NameOwner, "Peux-tu regarder ce dossier pendant mon absence ?"),
		message(p.IDOwner+":902", sub, "Archive du projet", "Le classement est à jour."))
	return nil
}

// rightRefused says whether the account cannot modify this conversation: it is in a read-only
// share.
func (s *Store) rightRefused(folder string) bool {
	i := s.position(folder)
	return i >= 0 && s.folders[i].Share && !strings.Contains(s.folders[i].Rights, "w")
}

// mayLabel says whether the account may label the events of a share it may not write (mail.TagRight).
func (s *Store) mayLabel(folder string) bool {
	i := s.position(folder)
	return i >= 0 && strings.Contains(s.folders[i].Rights, mail.TagRight)
}

// removeShare takes a share off the list, and makes it offerable again.
func (s *Store) removeShare(id string) {
	i := s.position(id)
	if i < 0 {
		return
	}
	owner := s.folders[i].Owner
	s.destroy(id)
	for r := range s.received {
		if s.received[r].Owner == owner {
			s.received[r].Mounted = false
		}
	}
}

// Senders lists the addresses one can write from.
func (s *Store) Senders(ctx context.Context) ([]mail.Sender, error) {
	personas, _ := s.Personas(ctx)
	out := make([]mail.Sender, 0, len(personas)+1)
	for i := range personas {
		out = append(out, mail.Sender{Name: personas[i].FromName, Email: personas[i].FromAddress, Persona: &personas[i]})
	}
	return append(out, mail.Sender{Name: "Direction", Email: "direction@exemple.fr", Delegate: true}), nil
}

// mountOther mounts a contacts or calendar share.
func (s *Store) mountOther(p mail.ShareReceived) {
	name := "Contacts (" + p.NameOwner + ")"
	if p.View == "appointment" {
		name = "Agenda (" + p.NameOwner + ")"
	}
	link := s.newID()
	s.folders = append(s.folders, mail.Folder{ID: link, Name: name, Short: name, Icon: "user", Share: true, Link: true,
		Owner: p.Owner, Rights: p.Rights, View: p.View, Color: "violet"})
	s.parents[link] = ""
	if p.View == "appointment" {
		s.folders[len(s.folders)-1].Ticked = true
		j := time.Now().In(s.zone())
		d := time.Date(j.Year(), j.Month(), j.Day(), 15, 0, 0, 0, s.zone())
		s.events = append(s.events, mail.Event{ID: p.IDOwner + ":700-701", CalendarID: link, Title: "Comité de direction", Location: "Bureau 12", Start: d, End: d.Add(time.Hour),
			Organizer: true, OrganizerEmail: p.Owner, OrganizerName: p.NameOwner})
	}
	if p.View == "contact" {
		s.contacts = append(s.contacts,
			mail.Contact{ID: p.IDOwner + ":301", AddressBookID: link, FirstName: "Inès", NameFamily: "Garcia", Position: "Chargée de recrutement", Emails: []string{"ines.garcia@exemple.fr"}},
			mail.Contact{ID: p.IDOwner + ":302", AddressBookID: link, FirstName: "Paul", NameFamily: "Dubois", Service: "Paie", Emails: []string{"paul.dubois@exemple.fr"}})
	}
}

// FolderRights answers for a mounted share, and for the account's own folders.
func (s *Store) FolderRights(_ context.Context, id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.folders {
		if d.Remote == id || d.ID == id {
			if d.Share {
				return d.Rights, nil
			}
			return mail.ManageRight, nil
		}
	}
	return "", mail.ErrNotFound
}

// SharesGiven is the demo's grants, folder by folder.
func (s *Store) SharesGiven(context.Context) (map[string][]mail.Access, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string][]mail.Access{}
	for f, l := range s.access {
		if len(l) > 0 {
			out[f] = slices.Clone(l)
		}
	}
	return out, nil
}

// ChangeRights gives a grantee other rights.
func (s *Store) ChangeRights(_ context.Context, folder string, a mail.Access, rights string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.access[folder], func(x mail.Access) bool { return x.ID == a.ID })
	if i < 0 {
		return mail.ErrNotFound
	}
	s.access[folder][i].Rights = rights
	return nil
}

// NotifyShare sends nothing: the demo's grantees have no mailbox.
func (s *Store) NotifyShare(_ context.Context, folder, address, action, note string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shareNotices = append(s.shareNotices, ShareNotice{Folder: folder, Address: address, Action: action, Note: note})
	return nil
}

// ShareNotice is a message the demo would have sent about a share.
type ShareNotice struct {
	Folder, Address, Action, Note string
}

// Notices are the messages the demo would have sent about shares, the latest last.
func (s *Store) Notices() []ShareNotice {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.shareNotices)
}
