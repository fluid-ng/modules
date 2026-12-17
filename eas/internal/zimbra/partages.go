package zimbra

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"log/slog"
	"regexp"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Access reads who sees an account folder.
func (s *Store) Access(ctx context.Context, folder string) ([]mail.Access, error) {
	var rep struct {
		Folder []struct {
			ACL struct {
				Grant []struct {
					GT   string `json:"gt"`
					D    string `json:"d"`
					ZID  string `json:"zid"`
					Perm string `json:"perm"`
				} `json:"grant"`
			} `json:"acl"`
		} `json:"folder"`
	}
	err := s.call(ctx, "GetFolder", map[string]any{"_jsns": nsMail, "folder": map[string]any{"l": folder}, "depth": 0, "needGranteeName": 1}, &rep)
	if err != nil {
		return nil, err
	}
	if len(rep.Folder) == 0 {
		return nil, mail.ErrNotFound
	}
	var out []mail.Access
	for _, g := range rep.Folder[0].ACL.Grant {
		name := g.D
		if name == "" {
			name = g.ZID // deleted group, or public access
		}
		out = append(out, mail.Access{Name: name, ID: g.ZID, Rights: g.Perm, External: g.GT == "guest"})
	}
	return out, nil
}

// accountInternal recognizes the identifier of an account or a list of the server.
var accountInternal = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F-]{27}$`)

// Share grants access then notifies the grantee. The access is granted even if the notification
// message fails: it will appear in their received shares.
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
		if err := s.RemoveAccess(ctx, folder, address); err != nil {
			slog.Warn("partage : reprise d'un accès d'invité", "err", err)
			return err
		}
		return mail.ErrUnknown
	}
	if err := s.call(ctx, "SendShareNotification", map[string]any{"_jsns": nsMail, "item": map[string]any{"id": folder},
		"e": []any{map[string]any{"a": address}}}, nil); err != nil {
		slog.Warn("partage : prévenance", "err", err)
	}
	return nil
}

// ShareExternal invites an address outside the server. The SendShareNotification mail carries the
// link by which it creates its access: without it, it would not get in, and the access is useless.
// Read-only is a choice of the front, the same as the Classic client's.
func (s *Store) ShareExternal(ctx context.Context, folder, address string) error {
	if err := s.call(ctx, "FolderAction", map[string]any{"_jsns": nsMail, "action": map[string]any{
		"id": folder, "op": "grant", "grant": map[string]any{"gt": "guest", "d": address, "perm": mail.ReadRight}}}, nil); err != nil {
		return err
	}
	err := s.call(ctx, "SendShareNotification", map[string]any{"_jsns": nsMail, "item": map[string]any{"id": folder},
		"e": []any{map[string]any{"a": address}}}, nil)
	if err != nil {
		if e := s.RemoveAccess(ctx, folder, address); e != nil {
			slog.Warn("partage externe : reprise de l'accès", "err", e)
		}
	}
	return err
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
func nameMount(p mail.ShareReceived) string {
	folder := p.Path[strings.LastIndex(p.Path, "/")+1:]
	if folder == "" {
		folder = "Boîte"
	}
	name := p.NameOwner
	if name == "" {
		name, _, _ = strings.Cut(p.Owner, "@")
	}
	return strings.NewReplacer("/", " ", ":", " ", "\"", " ").Replace(folder + " (" + name + ")")
}

// Mount adds a received share to the account's list.
func (s *Store) Mount(ctx context.Context, p mail.ShareReceived) error {
	link := map[string]any{"l": idRoot, "name": nameMount(p), "view": p.View, "zid": p.IDOwner, "rid": p.IDFolder}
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
		slog.Warn("droits délégués", "err", err)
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
