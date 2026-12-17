// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Access reads who sees an account folder.
func (s *Store) Access(ctx context.Context, folder string) ([]mail.Access, error) {
	var rep struct {
		Folder []aclFolderZ `json:"folder"`
	}
	err := s.call(ctx, "GetFolder", map[string]any{"_jsns": nsMail, "folder": map[string]any{"l": folder}, "depth": 0, "needGranteeName": 1}, &rep)
	if err != nil {
		return nil, err
	}
	if len(rep.Folder) == 0 {
		return nil, mail.ErrNotFound
	}
	return rep.Folder[0].access(), nil
}

// aclFolderZ is a folder with its grants, as GetFolder gives them with needGranteeName.
type aclFolderZ struct {
	ID  string `json:"id"`
	ACL struct {
		Grant []struct {
			GT     string `json:"gt"`
			D      string `json:"d"`
			ZID    string `json:"zid"`
			Perm   string `json:"perm"`
			Expiry whole  `json:"expiry"`
		} `json:"grant"`
	} `json:"acl"`
	Folder []aclFolderZ `json:"folder"`
}

// The server's identifiers of the public and of all authenticated users (GuestAccount.GUID_PUBLIC,
// GUID_AUTHUSER), which Classic sends to take such an access back (ZmShare.ZID_PUBLIC, ZID_ALL).
const (
	zidPublic = "99999999-9999-9999-9999-999999999999"
	zidAll    = "00000000-0000-0000-0000-000000000000"
)

func (f aclFolderZ) access() []mail.Access {
	var out []mail.Access
	for _, g := range f.ACL.Grant {
		switch g.GT { // whatever the answer says, as Classic
		case mail.GranteePublic:
			g.ZID = zidPublic
		case mail.GranteeAll:
			g.ZID = zidAll
		}
		name := g.D
		if name == "" {
			name = g.ZID // removed account or list, or public access
		}
		gone := g.D == "" && (g.GT == mail.GranteeUser || g.GT == mail.GranteeGroup)
		a := mail.Access{Name: name, ID: g.ZID, Rights: g.Perm, External: g.GT == mail.GranteeGuest, Type: g.GT, Gone: gone}
		if g.Expiry > 0 {
			a.Expires = time.UnixMilli(int64(g.Expiry))
		}
		out = append(out, a)
	}
	return out
}

// SharesGiven reads the whole tree once, with the grantees' names, as Classic's Partage page does
// (ZmSharingView.showGrants): every module's folders are folders. Mounted shares are left out.
func (s *Store) SharesGiven(ctx context.Context) (map[string][]mail.Access, error) {
	var rep struct {
		Folder []aclFolderZ `json:"folder"`
	}
	if err := s.call(ctx, "GetFolder", map[string]any{"_jsns": nsMail, "needGranteeName": 1}, &rep); err != nil {
		return nil, err
	}
	out := map[string][]mail.Access{}
	var walk func(f aclFolderZ)
	walk = func(f aclFolderZ) {
		if l := f.access(); len(l) > 0 {
			out[f.ID] = l
		}
		for _, c := range f.Folder {
			walk(c)
		}
	}
	for _, f := range rep.Folder {
		walk(f)
	}
	return out, nil
}

// ChangeRights grants the same grantee again, with other rights, as Classic's ZmSharePropsDialog
// does (FolderAction grant): the server replaces the grant.
func (s *Store) ChangeRights(ctx context.Context, folder string, a mail.Access, rights string) error {
	return s.call(ctx, "FolderAction", map[string]any{"_jsns": nsMail, "action": map[string]any{
		"id": folder, "op": "grant", "grant": map[string]any{"gt": a.Type, "zid": a.ID, "d": a.Name, "perm": rights}}}, nil)
}

// NotifyShare has the server write the message (SendShareNotification): the share's, its new
// rights (action « edit »), or its end (« revoke »), which the server writes without the grant,
// gone by then.
func (s *Store) NotifyShare(ctx context.Context, folder, address, action, note string) error {
	req := shareNotice(folder, address, note)
	if action != mail.ShareNew {
		req["action"] = action
	}
	return s.call(ctx, "SendShareNotification", req, nil)
}

// shareNotice is the SendShareNotification of a share, with the account's note when there is one,
// which the server adds to its message as Classic's « Ajouter une note au mail standard ».
func shareNotice(folder, address, note string) map[string]any {
	req := map[string]any{"_jsns": nsMail, "item": map[string]any{"id": folder}, "e": []any{map[string]any{"a": address}}}
	if note != "" {
		req["notes"] = map[string]any{"_content": note}
	}
	return req
}

// accountInternal recognizes the identifier of an account or a list of the server.
var accountInternal = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F-]{27}$`)

// Share grants access, without a message: NotifyShare sends it, as Classic does after its grant,
// unless the account asks for none (« Ne pas envoyer de mail à propos de ce partage »).
func (s *Store) Share(ctx context.Context, folder, address, rights string) error {
	var rep struct {
		Action struct {
			ZID string `json:"zid"`
		} `json:"action"`
	}
	// usr also holds for a list: the server corrects the type.
	if err := s.call(ctx, "FolderAction", map[string]any{"_jsns": nsMail, "action": map[string]any{
		"id": folder, "op": "grant", "grant": map[string]any{"gt": "usr", "d": address, "perm": rights}}}, &rep); err != nil {
		return err
	}
	// An unknown address is not an error for Zimbra: it opens a guest access to the address itself.
	// A typo would thus open the folder to the outside: the access is taken back before any
	// invitation. Opening to the outside is asked for: see ShareExternal.
	if !accountInternal.MatchString(rep.Action.ZID) {
		err := s.RemoveAccess(ctx, folder, address)
		if err != nil && ctx.Err() == nil {
			err = s.RemoveAccess(ctx, folder, address) // once more: it must not stay
		}
		if err != nil {
			slog.Warn("sharing: taking back a guest access", "err", err)
			return fmt.Errorf("%w: %w", mail.ErrGuestLeft, err)
		}
		return mail.ErrUnknown
	}
	return nil
}

// ShareExternal invites an address outside the server. The SendShareNotification mail carries the
// link by which it creates its access: without it, it would not get in, and the access is useless.
// Read-only is a choice of the front, the same as the Classic client's.
func (s *Store) ShareExternal(ctx context.Context, folder, address, note string) error {
	if err := s.call(ctx, "FolderAction", map[string]any{"_jsns": nsMail, "action": map[string]any{
		"id": folder, "op": "grant", "grant": map[string]any{"gt": "guest", "d": address, "perm": mail.ReadRight}}}, nil); err != nil {
		return err
	}
	err := s.call(ctx, "SendShareNotification", shareNotice(folder, address, note), nil)
	if err != nil {
		if e := s.RemoveAccess(ctx, folder, address); e != nil {
			slog.Warn("external sharing: taking back the access", "err", e)
		}
	}
	return err
}

// SharePublic opens a folder to the public, as Classic's « Public » (ZmShare.TYPE_PUBLIC): read
// only, and no one to tell. When the class of service gives public shares a lifetime, the server
// sets its end.
func (s *Store) SharePublic(ctx context.Context, folder string) error {
	return s.call(ctx, "FolderAction", map[string]any{"_jsns": nsMail, "action": map[string]any{
		"id": folder, "op": "grant", "grant": map[string]any{"gt": mail.GranteePublic, "perm": mail.ReadRight}}}, nil)
}

// PublicLink is the folder's address on the server, as Classic shows it (getRestUrl).
func (s *Store) PublicLink(ctx context.Context, folder string) (string, error) {
	return s.folderRest(ctx, folder)
}

// RemoveAccess takes back a grantee's access.
func (s *Store) RemoveAccess(ctx context.Context, folder, id string) error {
	return s.call(ctx, "FolderAction", map[string]any{"_jsns": nsMail, "action": map[string]any{"id": folder, "op": "!grant", "zid": id}}, nil)
}

// linkOf tells whether a share is already mounted somewhere in the tree.
func linkOf(d *folderZ, zid, rid string) bool {
	for i := range d.Link {
		if d.Link[i].ZID == zid && strconv.Itoa(int(d.Link[i].RID)) == rid {
			return true
		}
	}
	for i := range d.Folder {
		if linkOf(&d.Folder[i], zid, rid) {
			return true
		}
	}
	return false
}

// SharesReceived reads what the other accounts share with this one.
//
// Without an owner, the server answers from the directory, which a task feeds at intervals
// (15 minutes by default): a brand-new share may be missing from it.
func (s *Store) SharesReceived(ctx context.Context) ([]mail.ShareReceived, error) {
	return s.readShares(ctx, map[string]any{"_jsns": "urn:zimbraAccount", "includeSelf": 0})
}

// SharesOf lists what an account shares with this one. The server then looks at the owner's
// folders: the response is immediate.
func (s *Store) SharesOf(ctx context.Context, owner string) ([]mail.ShareReceived, error) {
	return s.readShares(ctx, map[string]any{"_jsns": "urn:zimbraAccount", "includeSelf": 0,
		"owner": map[string]any{"by": "id", "_content": owner}})
}

// noticeShare reads the XML of a notice mail. Any sender can write it: it only says what to ask the
// server, and nothing it contains is displayed.
func noticeShare(rawSource json.RawMessage) (zid, rid string) {
	type part struct {
		Content string `json:"content"`
	}
	var l []part
	if json.Unmarshal(rawSource, &l) != nil {
		var une part
		if json.Unmarshal(rawSource, &une) != nil {
			return "", ""
		}
		l = []part{une}
	}
	for _, p := range l {
		var a struct {
			XMLName xml.Name
			Action  string `xml:"action,attr"`
			Grantor struct {
				ID string `xml:"id,attr"`
			} `xml:"grantor"`
			Link struct {
				ID string `xml:"id,attr"`
			} `xml:"link"`
		}
		if xml.Unmarshal([]byte(p.Content), &a) != nil || a.XMLName.Local != "share" {
			continue
		}
		if a.Action == "new" || a.Action == "edit" {
			return a.Grantor.ID, folderLocal(a.Link.ID)
		}
	}
	return "", ""
}

// shareAnnouncement finds the share that a message announces, as the server knows it. As in the
// Classic client, a notice in the trash or in sent items offers nothing anymore. A failure never
// prevents reading the mail: its text remains.
func (s *Store) shareAnnouncement(ctx context.Context, msg msgZ) *mail.ShareReceived {
	if len(msg.Shr) == 0 {
		return nil
	}
	if l := folderLocal(msg.L); l == idTrash || l == idSent {
		return nil
	}
	zid, rid := noticeShare(msg.Shr)
	if zid == "" || rid == "" {
		return nil
	}
	l, err := s.SharesOf(ctx, zid)
	if err != nil {
		return nil
	}
	for i := range l {
		if l[i].IDFolder == rid {
			return &l[i]
		}
	}
	return nil
}

func (s *Store) readShares(ctx context.Context, query map[string]any) ([]mail.ShareReceived, error) {
	var rep struct {
		Share []struct {
			OwnerID    string `json:"ownerId"`
			OwnerEmail string `json:"ownerEmail"`
			OwnerName  string `json:"ownerName"`
			FolderID   whole  `json:"folderId"`
			FolderPath string `json:"folderPath"`
			View       string `json:"view"`
			Rights     string `json:"rights"`
			Mid        string `json:"mid"`
		} `json:"share"`
	}
	if err := s.call(ctx, "GetShareInfo", query, &rep); err != nil {
		return nil, err
	}
	var root folderZ
	var tree struct {
		Folder []folderZ `json:"folder"`
	}
	if err := s.call(ctx, "GetFolder", map[string]any{"_jsns": nsMail}, &tree); err == nil && len(tree.Folder) > 0 {
		root = tree.Folder[0]
	}
	out := make([]mail.ShareReceived, 0, len(rep.Share))
	for _, p := range rep.Share {
		id := strconv.Itoa(int(p.FolderID))
		out = append(out, mail.ShareReceived{Owner: p.OwnerEmail, NameOwner: p.OwnerName, IDOwner: p.OwnerID,
			IDFolder: id, Path: p.FolderPath, View: p.View, Rights: p.Rights, Mounted: p.Mid != "" || linkOf(&root, p.OwnerID, id)})
	}
	return out, nil
}

// nameMount names a share in the account's list: its folder, and whose it is.
func nameMount(l *i18n.Lang, p mail.ShareReceived) string {
	folder := p.Path[strings.LastIndex(p.Path, "/")+1:]
	if folder == "" {
		folder = l.T("Mailbox|name of a mount")
	}
	name := p.NameOwner
	if name == "" {
		name, _, _ = strings.Cut(p.Owner, "@")
	}
	return strings.NewReplacer("/", " ", ":", " ", "\"", " ").Replace(folder + " (" + name + ")")
}

// Mount adds a received share to the account's list.
func (s *Store) Mount(ctx context.Context, p mail.ShareReceived) error {
	defer s.shared.forget(mail.Token(ctx)) // a search of the account may now look into it
	link := map[string]any{"l": idRoot, "name": nameMount(i18n.From(ctx), p), "view": p.View, "zid": p.IDOwner, "rid": p.IDFolder}
	if p.View == "appointment" {
		link["f"] = "#" // checked: its events are displayed from the start, as in the Classic client
	}
	return errorFolder(s.call(ctx, "CreateMountpoint", map[string]any{"_jsns": nsMail, "link": link}, nil))
}

// Senders lists the account's identities, then the addresses delegated to it.
func (s *Store) Senders(ctx context.Context) ([]mail.Sender, error) {
	personas, err := s.Personas(ctx)
	if err != nil {
		return nil, err
	}
	out := []mail.Sender{}
	seen := map[string]bool{}
	add := func(e mail.Sender) {
		if e.Email != "" && !seen[strings.ToLower(e.Email)] {
			seen[strings.ToLower(e.Email)] = true
			out = append(out, e)
		}
	}
	// Two personas may share an address: each stays a choice of its own.
	for i := range personas {
		p := &personas[i]
		seen[strings.ToLower(p.FromAddress)] = true
		out = append(out, mail.Sender{Name: p.FromName, Email: p.FromAddress, Persona: p})
	}
	var rights struct {
		Targets []struct {
			Right  string `json:"right"`
			Target []struct {
				D     string `json:"d"`
				Name  string `json:"name"`
				Email []struct {
					Addr string `json:"addr"`
				} `json:"email"`
			} `json:"target"`
		} `json:"targets"`
	}
	// Without a readable delegation, one writes at least under one's own addresses.
	if err := s.call(ctx, "DiscoverRights", map[string]any{"_jsns": "urn:zimbraAccount",
		"right": []any{content{"sendAs"}, content{"sendOnBehalfOf"}}}, &rights); err != nil {
		if errors.Is(err, mail.ErrSession) {
			return nil, err
		}
		slog.Warn("delegated rights", "err", err)
		return out, nil
	}
	for _, t := range rights.Targets {
		for _, c := range t.Target {
			name := c.D
			if name == "" {
				name = c.Name
			}
			for _, e := range c.Email {
				add(mail.Sender{Name: name, Email: e.Addr, Delegate: t.Right == "sendOnBehalfOf"})
			}
		}
	}
	return out, nil
}
