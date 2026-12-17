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
	return f
}

// FoldersFiles lists the account's folders, those shared with it, then the trash.
func (s *Store) FoldersFiles(ctx context.Context) ([]mail.Folder, error) {
	var rep struct {
		Folder []folderZ `json:"folder"`
	}
	if err := s.call(ctx, "GetFolder", map[string]any{"_jsns": nsMail, "view": viewDocument, "tr": 1}, &rep); err != nil {
		return nil, err
	}
	personal := []mail.Folder{{ID: mail.FolderFiles, Name: "Fichiers", Icon: "fichiers", View: viewDocument}}
	var shares []mail.Folder
	var walk func(d *folderZ, prof int)
	walk = func(d *folderZ, prof int) {
		slices.SortStableFunc(d.Folder, func(a, b folderZ) int { return strings.Compare(mail.Fold(a.Name), mail.Fold(b.Name)) })
		for i := range d.Folder {
			e := &d.Folder[i]
			if e.ID == idTrash {
				continue // a trashed folder is no longer active: see trashed
			}
			depth := prof
			if e.View == viewDocument && e.ID != mail.FolderFiles {
				personal = append(personal, mail.Folder{ID: e.ID, Name: e.Name, Short: e.Name, Icon: "folder", Depth: prof, View: viewDocument})
			}
			if e.ID == mail.FolderFiles {
				depth = 1 // its subfolders are read as its children
			}
			walk(e, depth)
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
	out = append(out, mail.Folder{ID: mail.FolderTrashFiles, Name: "Corbeille", Icon: "trash", View: viewDocument})
	return append(out, trashed(&rep, viewDocument)...), nil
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
	for i := range rep.Doc {
		out[i] = rep.Doc[i].toFile()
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
	var rep struct {
		Doc []struct {
			ID string `json:"id"`
		} `json:"doc"`
	}
	if err := s.call(ctx, "SaveDocument", map[string]any{"_jsns": nsMail, "doc": doc}, &rep); err != nil {
		return "", errorDocument(err)
	}
	if len(rep.Doc) == 0 {
		return "", errors.New("zimbra : document enregistré sans identifiant")
	}
	return rep.Doc[0].ID, nil
}

// SaveFile files an upload in a folder. ErrExistsAlready if the name is taken.
func (s *Store) SaveFile(ctx context.Context, folder, upload, name string) (string, error) {
	return s.persistDoc(ctx, map[string]any{"l": folder, "name": name, "upload": map[string]any{"id": upload}})
}

// NewVersion adds a version. The name is given again: without it, the server would take that of the
// uploaded file, and a document would change name by changing version.
func (s *Store) NewVersion(ctx context.Context, id string, version int, upload, name string) error {
	_, err := s.persistDoc(ctx, map[string]any{"id": id, "ver": version, "name": name, "upload": map[string]any{"id": upload}})
	return err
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
		out[i] = mail.VersionFile{Version: int(d.Ver), Size: int64(d.S), Date: time.UnixMilli(int64(d.D)), Author: strings.TrimSpace(d.LEB)}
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
		return "", errors.New("zimbra : lien de document sans identifiant")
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
		return nil, errors.New("zimbra : page de l'éditeur illisible")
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
		return nil, errors.New("zimbra : script de l'éditeur refusé")
	}
	return &mail.EditorPage{ScriptURL: u.String(), Config: json.RawMessage(config[1])}, nil
}

// LockFile reserves a file, or releases it.
func (s *Store) LockFile(ctx context.Context, id string, lock bool) error {
	op := "unlock"
	if lock {
		op = "lock"
	}
	return s.actOnDoc(ctx, map[string]any{"id": id, "op": op})
}
