// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

const viewDocument = "document"

// docZ is a document: in a search, GetItem and the versions, it has the same shape.
type docZ struct {
	ID    string `json:"id"`
	UUID  string `json:"uuid"`
	L     string `json:"l"`
	Name  string `json:"name"`
	CT    string `json:"ct"`
	S     whole  `json:"s"`
	D     whole  `json:"d"`
	CD    whole  `json:"cd"`
	Ver   whole  `json:"ver"`
	CR    string `json:"cr"`
	LEB   string `json:"leb"`
	Desc  string `json:"desc"`
	Lock  string `json:"loe"`
	Lock2 string `json:"loid"`
	TN    string `json:"tn"`
}

func (z *docZ) toFile() mail.File {
	f := mail.File{ID: z.ID, UUID: z.UUID, FolderID: folderLocal(z.L), Name: z.Name, Type: z.CT, Size: int64(z.S),
		Modified: time.UnixMilli(int64(z.D)), Version: int(z.Ver), Author: z.CR, Editor: z.LEB, Description: z.Desc, Lock: z.Lock}
	if f.Lock == "" {
		f.Lock = z.Lock2 // account not found: we at least know the file is held
	}
	if z.CD != 0 {
		f.Created = time.UnixMilli(int64(z.CD))
	}
	if strings.Contains(z.L, ":") {
		f.Remote = z.L
	}
	return f
}

// FileLink writes the file's address as Classic does (ZmBriefcaseController._sendFileListener): a
// mounted share's own REST address (rest, which the server writes for the owner's folder), or the
// account's (GetInfo rest) followed by the folder's path (absFolderPath), then the name, each
// part escaped as the server escapes it (UserServlet.getRestUrl). A file of a share mounted here
// takes the address of the share it is in: its folder's number is the owner's, and would name a
// folder of this account.
func (s *Store) FileLink(ctx context.Context, f mail.File) (string, error) {
	id := f.FolderID
	if f.Remote != "" {
		mount, err := s.mountOf(ctx, f.Remote)
		if err != nil {
			return "", err
		}
		id = mount
	}
	folder, err := s.folderRest(ctx, id)
	if err != nil {
		return "", err
	}
	return folder + "/" + url.PathEscape(f.Name), nil
}

// mountOf is the share mounted here whose folder at the owner is remote (zid:rid). The front lists
// a share's own files only, not those of its subfolders: they have none.
func (s *Store) mountOf(ctx context.Context, remote string) (string, error) {
	folders, err := s.FoldersFiles(ctx)
	if err != nil {
		return "", err
	}
	for _, d := range folders {
		if d.Remote == remote { // only a share mounted here has one
			return d.ID, nil
		}
	}
	return "", mail.ErrNotFound
}

// folderRest is a folder's address on the server, without a final slash: the one its share gives,
// or else the account's followed by the folder's path.
func (s *Store) folderRest(ctx context.Context, id string) (string, error) {
	var rep struct {
		Folder []struct {
			Rest string `json:"rest"`
			Path string `json:"absFolderPath"`
		} `json:"folder"`
		Link []struct {
			Rest string `json:"rest"`
		} `json:"link"`
	}
	if err := s.call(ctx, "GetFolder", map[string]any{"_jsns": nsMail, "folder": map[string]any{"l": id}, "depth": 0}, &rep); err != nil {
		return "", err
	}
	switch {
	case len(rep.Link) > 0 && rep.Link[0].Rest != "":
		return strings.TrimRight(rep.Link[0].Rest, "/"), nil
	case len(rep.Folder) > 0 && rep.Folder[0].Rest != "":
		return strings.TrimRight(rep.Folder[0].Rest, "/"), nil
	case len(rep.Folder) == 0 || rep.Folder[0].Path == "":
		return "", mail.ErrNotFound
	}
	var info struct {
		Rest string `json:"rest"`
	}
	if err := s.call(ctx, "GetInfo", map[string]any{"_jsns": nsAccount, "sections": "mbox"}, &info); err != nil {
		return "", err
	}
	if info.Rest == "" {
		return "", mail.ErrNotFound
	}
	segments := strings.Split(rep.Folder[0].Path, "/")
	for i := range segments {
		segments[i] = url.PathEscape(segments[i])
	}
	return strings.TrimRight(strings.TrimRight(info.Rest, "/")+strings.Join(segments, "/"), "/"), nil
}

// nameFiles is what a document folder is sorted by among its siblings: its name as shown; Fichiers
// first, whose subfolders follow its line.
func nameFiles(l *i18n.Lang, f folderZ) string {
	switch f.ID {
	case mail.FolderFiles:
		return ""
	case mail.FolderFilesShared:
		return l.T(mail.NameFilesShared)
	}
	return f.Name
}

// FoldersFiles lists the account's folders, those shared with it, then the trash.
func (s *Store) FoldersFiles(ctx context.Context) ([]mail.Folder, error) {
	var rep struct {
		Folder []folderZ `json:"folder"`
	}
	if err := s.call(ctx, "GetFolder", map[string]any{"_jsns": nsMail, "view": viewDocument, "tr": 1}, &rep); err != nil {
		return nil, err
	}
	personal := []mail.Folder{{ID: mail.FolderFiles, Name: i18n.From(ctx).T("Files"), Icon: "fichiers", View: viewDocument}}
	var shares []mail.Folder
	// depth is that of the document folders found under d: one more under each document folder,
	// so that a subfolder says how far down it is (a public share reaches all of them).
	var walk func(d *folderZ, depth int)
	walk = func(d *folderZ, depth int) {
		slices.SortStableFunc(d.Folder, func(a, b folderZ) int {
			return strings.Compare(mail.Fold(nameFiles(i18n.From(ctx), a)), mail.Fold(nameFiles(i18n.From(ctx), b)))
		})
		for i := range d.Folder {
			e := &d.Folder[i]
			if e.ID == idTrash {
				continue // a trashed folder is no longer active: see trashed
			}
			below := depth
			switch {
			case e.ID == mail.FolderFiles:
				below = 1 // its subfolders are read as its children
			case e.ID == mail.FolderFilesShared:
				personal = append(personal, mail.Folder{ID: e.ID, Name: i18n.From(ctx).T(mail.NameFilesShared), Short: i18n.From(ctx).T(mail.NameFilesShared), Icon: "user", Depth: depth, View: viewDocument})
				below = depth + 1
			case e.View == viewDocument:
				personal = append(personal, mail.Folder{ID: e.ID, Name: e.Name, Short: e.Name, Icon: "folder", Depth: depth, View: viewDocument})
				below = depth + 1
			}
			walk(e, below)
		}
		for i := range d.Link {
			l := &d.Link[i]
			if l.View == viewDocument && !bool(l.Broken) {
				shares = append(shares, mail.Folder{ID: l.ID, Name: l.Name, Short: l.Name, Icon: "user", Share: true, Link: true, Owner: l.Owner,
					Rights: l.Perm, View: viewDocument, Remote: l.ZID + ":" + strconv.Itoa(int(l.RID))})
			}
		}
	}
	if len(rep.Folder) > 0 {
		walk(&rep.Folder[0], 0)
	}
	out := append(personal, shares...)
	out = append(out, mail.Folder{ID: mail.FolderTrashFiles, Name: i18n.From(ctx).T("Trash"), Icon: "trash", View: viewDocument})
	out = append(out, trashed(&rep, viewDocument)...)
	if len(rep.Folder) > 0 {
		colorFolders(out, &rep.Folder[0])
	}
	return out, nil
}

var sortZimbra = map[mail.SortFiles]string{mail.SortName: "nameAsc", mail.SortDate: "dateDesc", mail.SortSize: "sizeDesc"}

// ListFiles reads a page of a folder, and says whether more remain.
func (s *Store) ListFiles(ctx context.Context, folder string, ordering mail.SortFiles, start, nb int) ([]mail.File, bool, error) {
	return s.searchDocs(ctx, `inid:"`+folder+`"`, sortZimbra[ordering], start, nb)
}

// SearchFiles searches the names and content of the whole briefcase.
func (s *Store) SearchFiles(ctx context.Context, q string, nb int) ([]mail.File, error) {
	l, _, err := s.searchDocs(ctx, q, "dateDesc", 0, nb)
	return l, err
}

func (s *Store) searchDocs(ctx context.Context, q, ordering string, start, nb int) ([]mail.File, bool, error) {
	var rep struct {
		Doc  []docZ `json:"doc"`
		More flag   `json:"more"`
	}
	if err := s.call(ctx, "Search", map[string]any{"_jsns": nsMail, "types": viewDocument, "query": q, "sortBy": ordering,
		"offset": start, "limit": nb}, &rep); err != nil {
		return nil, false, err
	}
	out := make([]mail.File, len(rep.Doc))
	tags := tagReader{s: s}
	for i := range rep.Doc {
		out[i] = rep.Doc[i].toFile()
		var err error
		if out[i].Tags, err = tags.read(ctx, rep.Doc[i].TN); err != nil {
			return nil, false, err
		}
	}
	return out, bool(rep.More), nil
}

func (s *Store) readDoc(ctx context.Context, item map[string]any) (*mail.File, error) {
	var rep struct {
		Doc []docZ `json:"doc"`
	}
	if err := s.call(ctx, "GetItem", map[string]any{"_jsns": nsMail, "item": item}, &rep); err != nil {
		return nil, err
	}
	if len(rep.Doc) == 0 {
		return nil, mail.ErrNotFound // a folder or a mail carries this identifier, not a file
	}
	f := rep.Doc[0].toFile()
	var err error
	if f.Tags, err = (&tagReader{s: s}).read(ctx, rep.Doc[0].TN); err != nil {
		return nil, err
	}
	return &f, nil
}

// File reads a file's record.
func (s *Store) File(ctx context.Context, id string) (*mail.File, error) {
	return s.readDoc(ctx, map[string]any{"id": id})
}

// FileNamed finds a file by its name in a folder.
func (s *Store) FileNamed(ctx context.Context, folder, name string) (*mail.File, error) {
	return s.readDoc(ctx, map[string]any{"l": folder, "name": name})
}

// FileAt finds a file by its path from the mailbox's root (GetItem path), « Briefcase/logo.png ».
func (s *Store) FileAt(ctx context.Context, path string) (*mail.File, error) {
	return s.readDoc(ctx, map[string]any{"path": path})
}

// errorDocument translates the server's refusals on a document.
func errorDocument(err error) error {
	var f *Fault
	if errors.As(err, &f) {
		switch f.Code {
		case "mail.MODIFY_CONFLICT":
			return mail.ErrConflict
		case "mail.LOCKED", "service.PERM_DENIED":
			return mail.ErrRefused
		}
	}
	return errorFolder(err)
}

func (s *Store) persistDoc(ctx context.Context, doc map[string]any) (string, error) {
	id, _, err := s.saveDocument(ctx, doc)
	return id, err
}

// saveDocument gives the document's identifier and the version the server made.
func (s *Store) saveDocument(ctx context.Context, doc map[string]any) (string, int, error) {
	var rep struct {
		Doc []struct {
			ID  string `json:"id"`
			Ver whole  `json:"ver"`
		} `json:"doc"`
	}
	if err := s.call(ctx, "SaveDocument", map[string]any{"_jsns": nsMail, "doc": doc}, &rep); err != nil {
		return "", 0, errorDocument(err)
	}
	if len(rep.Doc) == 0 {
		return "", 0, errors.New("zimbra: saved document without an identifier")
	}
	return rep.Doc[0].ID, int(rep.Doc[0].Ver), nil
}

// SaveFile files an upload in a folder. ErrExistsAlready if the name is taken.
func (s *Store) SaveFile(ctx context.Context, folder, upload, name string) (string, error) {
	return s.persistDoc(ctx, map[string]any{"l": folder, "name": name, "upload": map[string]any{"id": upload}})
}

// NewVersion adds a version. The name is given again: without it, the server would take that of the
// uploaded file, and a document would change name by changing version.
func (s *Store) NewVersion(ctx context.Context, id string, version int, upload, name, note string) (int, error) {
	doc := map[string]any{"id": id, "ver": version, "name": name, "upload": map[string]any{"id": upload}}
	if note != "" {
		doc["desc"] = note // as ZmCheckinDialog sends its « Notes »
	}
	_, made, err := s.saveDocument(ctx, doc)
	return made, err
}

// CreateDocument creates an empty document. The server adds the extension of the kind.
func (s *Store) CreateDocument(ctx context.Context, folder, name, kind string) (string, error) {
	return s.persistDoc(ctx, map[string]any{"l": folder, "name": name, "action": "create", "type": kind})
}

// SaveAttachment files an attachment in a folder.
func (s *Store) SaveAttachment(ctx context.Context, folder, msg, part, name string) (string, error) {
	return s.persistDoc(ctx, map[string]any{"l": folder, "name": name, "m": map[string]any{"id": msg, "part": part}})
}

// ReadFile opens a file's content; version 0: the latest.
func (s *Store) ReadFile(ctx context.Context, id string, version int) (*mail.AttachmentBlob, error) {
	return s.c.ReadFile(ctx, mail.Token(ctx), id, version)
}

// VersionsFile lists the versions, from the most recent to the oldest.
func (s *Store) VersionsFile(ctx context.Context, id string) ([]mail.VersionFile, error) {
	var rep struct {
		Doc []docZ `json:"doc"`
	}
	if err := s.call(ctx, "ListDocumentRevisions", map[string]any{"_jsns": nsMail, "doc": map[string]any{"id": id, "count": 100}}, &rep); err != nil {
		return nil, err
	}
	out := make([]mail.VersionFile, len(rep.Doc))
	for i := range rep.Doc {
		d := &rep.Doc[i]
		out[i] = mail.VersionFile{Version: int(d.Ver), Size: int64(d.S), Date: time.UnixMilli(int64(d.D)), Author: strings.TrimSpace(d.LEB), Note: d.Desc}
	}
	return out, nil
}

// RestoreVersion copies an old version over the latest one, erasing nothing.
func (s *Store) RestoreVersion(ctx context.Context, id string, current, version int) error {
	_, err := s.persistDoc(ctx, map[string]any{"id": id, "ver": current, "doc": map[string]any{"id": id, "ver": version}})
	return err
}

func (s *Store) actOnDoc(ctx context.Context, action map[string]any) error {
	return errorDocument(s.call(ctx, "ItemAction", map[string]any{"_jsns": nsMail, "action": action}, nil))
}

// RenameFile changes a file's name. ErrExistsAlready if the name is taken.
func (s *Store) RenameFile(ctx context.Context, id, name string) error {
	return s.actOnDoc(ctx, map[string]any{"id": id, "op": "rename", "name": name})
}

// MoveFile moves a file to another folder.
func (s *Store) MoveFile(ctx context.Context, id, folder string) error {
	return s.actOnDoc(ctx, map[string]any{"id": id, "op": "move", "l": folder})
}

// TrashFile puts a file in the trash.
func (s *Store) TrashFile(ctx context.Context, id string) error {
	return s.actOnDoc(ctx, map[string]any{"id": id, "op": "trash"})
}

// DestroyFile deletes a file for good.
func (s *Store) DestroyFile(ctx context.Context, id string) error {
	return s.actOnDoc(ctx, map[string]any{"id": id, "op": "delete"})
}

// EditorPage asks Zimbra's editing extension to prepare a file, and keeps what its page holds: the
// extension signs the configuration, then handles saving with the document server. The front
// shows the editor itself, so a browser without a Zimbra session can use it.
func (s *Store) EditorPage(ctx context.Context, id string) (*mail.EditorPage, error) {
	encoded, err := s.editorID(ctx, id)
	if err != nil {
		return nil, err
	}
	page, err := s.c.EditorPage(ctx, mail.Token(ctx), encoded)
	if err != nil {
		return nil, err
	}
	return parseEditorPage(page, s.c.Base)
}

// editorID finds the encoded id the extension wants, the one of the file's shared link: an account
// and an item bundled together, which only the server can make. Asking for the link shares
// nothing: GetDocumentShareURL just computes an address.
func (s *Store) editorID(ctx context.Context, id string) (string, error) {
	var rep content // the response element's text is the address (@XmlValue)
	if err := s.call(ctx, "GetDocumentShareURL", map[string]any{"_jsns": nsMail, "item": map[string]any{"id": id}}, &rep); err != nil {
		return "", err
	}
	link, err := url.Parse(rep.Content)
	if err != nil {
		return "", err
	}
	encoded := path.Base(link.Path)
	if encoded == "." || encoded == "/" {
		return "", errors.New("zimbra: document link without an identifier")
	}
	return encoded, nil
}

// The extension renders store/WebRoot/document/editor.jsp.
var (
	editorScript = regexp.MustCompile(`<script[^>]*\ssrc="([^"]+)"`)
	editorConfig = regexp.MustCompile(`(?s)var config = (\{.*?\});\s*config\.width`)
)

func parseEditorPage(page []byte, base string) (*mail.EditorPage, error) {
	script, config := editorScript.FindSubmatch(page), editorConfig.FindSubmatch(page)
	if script == nil || config == nil || !json.Valid(config[1]) {
		return nil, errors.New("zimbra: unreadable editor page")
	}
	root, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	ref, err := url.Parse(string(script[1]))
	if err != nil {
		return nil, err
	}
	u := root.ResolveReference(ref)
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, errors.New("zimbra: editor script refused")
	}
	return &mail.EditorPage{ScriptURL: u.String(), Config: json.RawMessage(config[1])}, nil
}

// TagFile sets or removes a label on a file.
func (s *Store) TagFile(ctx context.Context, id, tag string, set bool) error {
	return s.actOnDoc(ctx, map[string]any{"id": id, "op": map[bool]string{true: "tag", false: "!tag"}[set], "tn": tag})
}

// LockFile reserves a file, or releases it.
func (s *Store) LockFile(ctx context.Context, id string, lock bool) error {
	op := "unlock"
	if lock {
		op = "lock"
	}
	return s.actOnDoc(ctx, map[string]any{"id": id, "op": op})
}
