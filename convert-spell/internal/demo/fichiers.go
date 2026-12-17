// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// sizeMaxUpload plays the refusal of zimbraFileUploadMaxSize.
const sizeMaxUpload = 10 << 20

type upload struct {
	name, typeMIME string
	body           []byte
}

// fileDemo keeps all the versions of a file. Its record describes the latest.
type fileDemo struct {
	mail.File
	versions []versionDemo // from oldest to most recent
}

type versionDemo struct {
	mail.VersionFile
	body []byte
}

const pixelPNG = "iVBORw0KGgoAAAANSUhEUgAAAAoAAAAKCAIAAAACUFjqAAAAEklEQVR4nGNk+M+AB5gYcAMAHBUBCRzC4tsAAAAASUVORK5CYII="

func foldersFilesDemo() []mail.Folder {
	return []mail.Folder{
		{ID: mail.FolderFiles, Name: "Fichiers", Icon: "fichiers", View: "document"},
		{ID: "280", Name: "Contrats", Short: "Contrats", Icon: "folder", Depth: 1, View: "document", Color: "orange"},
		{ID: "281", Name: "Photos", Short: "Photos", Icon: "folder", Depth: 1, View: "document"},
	}
}

func filesDemo(now time.Time) []fileDemo {
	png, _ := base64.StdEncoding.DecodeString(pixelPNG)
	f := func(id, folder, name, typeMIME, author string, age time.Duration, body ...[]byte) fileDemo {
		d := fileDemo{File: mail.File{ID: id, UUID: demoUUID(id), FolderID: folder, Name: name, Type: typeMIME, Author: author, Editor: author, Created: now.Add(-age)}}
		for i, c := range body {
			d.versions = append(d.versions, versionDemo{mail.VersionFile{Version: i + 1, Size: int64(len(c)),
				Date: now.Add(-age + time.Duration(i)*time.Hour), Author: author}, c})
		}
		d.updateCard()
		return d
	}
	me := meDemo.Email
	files := []fileDemo{
		f("f1", mail.FolderFiles, "Compte rendu de réunion.txt", "text/plain", me, 72*time.Hour, []byte("Première rédaction.\n"), []byte("Première rédaction, relue.\n"), []byte("Version validée par l’équipe.\n")),
		f("f2", mail.FolderFiles, "Budget 2027.xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "claire.martin@exemple.fr", 30*time.Hour, bytes.Repeat([]byte("tableur "), 4000)),
		f("f3", mail.FolderFiles, "Note de service.docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", me, 5*time.Hour, bytes.Repeat([]byte("note "), 900)),
		f("f4", mail.FolderFiles, "Plan d’accès.png", "image/png", me, 200*time.Hour, png),
		f("f5", "280", "Contrat de prestation.pdf", "application/pdf", "marc.lefevre@exemple.fr", 400*time.Hour, []byte("%PDF-1.4\n1 0 obj<<>>endobj\ntrailer<<>>\n")),
		f("f6", "281", "Rentrée 2026.png", "image/png", me, 24*time.Hour, png),
	}
	files[1].Tags = []mail.Tag{{Name: "Finance", Color: "orange"}}
	return files
}

// demoRun tells demo runs apart: the same item number must not look like the same document to a
// Document Server that outlives the demo.
var demoRun = strconv.FormatInt(time.Now().UnixNano(), 36)

func demoUUID(id string) string { return demoRun + "-" + id }

// updateCard copies onto the record what the latest version says.
func (f *fileDemo) updateCard() {
	d := f.versions[len(f.versions)-1]
	f.Version, f.Size, f.Modified, f.Editor = d.Version, d.Size, d.Date, d.Author
}

func (s *Store) fileIndex(id string) int {
	return slices.IndexFunc(s.files, func(f fileDemo) bool { return f.ID == id })
}

func (s *Store) nameOfFileTaken(folder, name, except string) bool {
	// A folder there with that name takes it too, as on the server, where a folder's items share
	// their names.
	return s.nameTaken(name, folder, "") || slices.ContainsFunc(s.files, func(f fileDemo) bool {
		return f.FolderID == folder && f.ID != except && strings.EqualFold(f.Name, name)
	})
}

// FoldersFiles lists the account's folders, those shared with it, then the trash.
func (s *Store) FoldersFiles(context.Context) ([]mail.Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var personal, trashed []mail.Folder
	for _, d := range s.folders {
		switch {
		case d.View != "document":
		case d.Trash:
			trashed = append(trashed, d)
		default:
			personal = append(personal, d)
		}
	}
	return append(append(personal, mail.Folder{ID: mail.FolderTrashFiles, Name: "Corbeille", Icon: "trash", View: "document"}), trashed...), nil
}

// FileLink is the address a Zimbra server of the demo's domain would give.
func (s *Store) FileLink(_ context.Context, f mail.File) (string, error) {
	return "https://zimbra.exemple.fr/home/" + s.Me() + "/Briefcase/" + url.PathEscape(f.Name), nil
}

// ListFiles reads a page of a folder, and says whether more remain.
func (s *Store) ListFiles(_ context.Context, folder string, ordering mail.SortFiles, start, nb int) ([]mail.File, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var l []mail.File
	for _, f := range s.files {
		if f.FolderID == folder {
			l = append(l, f.File)
		}
	}
	slices.SortStableFunc(l, func(a, b mail.File) int {
		switch ordering {
		case mail.SortDate:
			return b.Modified.Compare(a.Modified)
		case mail.SortSize:
			return int(b.Size - a.Size)
		}
		return strings.Compare(mail.Fold(a.Name), mail.Fold(b.Name))
	})
	if start >= len(l) {
		return nil, false, nil
	}
	end := min(start+nb, len(l))
	return l[start:end], end < len(l), nil
}

// SearchFiles searches the names across the whole briefcase.
func (s *Store) SearchFiles(_ context.Context, q string, nb int) ([]mail.File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var l []mail.File
	for _, f := range s.files {
		if strings.Contains(mail.Fold(f.Name), mail.Fold(q)) && f.FolderID != mail.FolderTrashFiles {
			l = append(l, f.File)
		}
	}
	return l[:min(nb, len(l))], nil
}

// File reads a file's record.
func (s *Store) File(_ context.Context, id string) (*mail.File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.fileIndex(id)
	if i < 0 {
		return nil, mail.ErrNotFound
	}
	f := s.files[i].File
	return &f, nil
}

// FileNamed finds a file by its name in a folder.
func (s *Store) FileNamed(_ context.Context, folder, name string) (*mail.File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.files {
		if f.FolderID == folder && strings.EqualFold(f.Name, name) {
			c := f.File
			return &c, nil
		}
	}
	return nil, mail.ErrNotFound
}

// FileAt finds a file by its path from the root: « Briefcase », then its folders by name.
func (s *Store) FileAt(_ context.Context, path string) (*mail.File, error) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 2 || parts[0] != "Briefcase" {
		return nil, mail.ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	folder := mail.FolderFiles
	for _, name := range parts[1 : len(parts)-1] {
		i := slices.IndexFunc(s.folders, func(f mail.Folder) bool { return f.View == "document" && !f.Trash && f.Name == name })
		if i < 0 {
			return nil, mail.ErrNotFound
		}
		folder = s.folders[i].ID
	}
	for _, f := range s.files {
		if f.FolderID == folder && f.Name == parts[len(parts)-1] {
			c := f.File
			return &c, nil
		}
	}
	return nil, mail.ErrNotFound
}

func (s *Store) addFile(folder, name, typeMIME string, body []byte) (string, error) {
	if s.rightRefused(folder) {
		return "", mail.ErrRefused
	}
	if s.nameOfFileTaken(folder, name, "") {
		return "", mail.ErrExistsAlready
	}
	if typeMIME == "" || typeMIME == "application/octet-stream" {
		typeMIME = mime.TypeByExtension(path.Ext(name))
	}
	now := time.Now()
	id := "f" + s.newID()
	f := fileDemo{File: mail.File{ID: id, UUID: demoUUID(id), FolderID: folder, Name: name, Type: typeMIME, Author: meDemo.Email, Created: now},
		versions: []versionDemo{{mail.VersionFile{Version: 1, Size: int64(len(body)), Date: now, Author: meDemo.Email}, body}}}
	f.updateCard()
	s.files = append(s.files, f)
	return f.ID, nil
}

// SaveFile stores an upload in a folder. ErrExistsAlready if the name is taken.
func (s *Store) SaveFile(_ context.Context, folder, aid, name string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.depots[aid]
	if !ok {
		return "", mail.ErrNotFound
	}
	id, err := s.addFile(folder, name, d.typeMIME, d.body)
	if err == nil {
		delete(s.depots, aid)
	}
	return id, err
}

func (s *Store) addVersion(i int, current int, body []byte) error {
	f := &s.files[i]
	if f.Version != current {
		return mail.ErrConflict
	}
	f.versions = append(f.versions, versionDemo{mail.VersionFile{Version: f.Version + 1, Size: int64(len(body)), Date: time.Now(), Author: meDemo.Email}, body})
	f.updateCard()
	return nil
}

// PurgeVersion deletes one version, never the latest, as the server.
func (s *Store) PurgeVersion(_ context.Context, id string, version int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.fileIndex(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	f := &s.files[i]
	j := slices.IndexFunc(f.versions, func(x versionDemo) bool { return x.Version == version })
	if j < 0 || j == len(f.versions)-1 {
		return mail.ErrNotFound
	}
	f.versions = slices.Delete(f.versions, j, j+1)
	return nil
}

// OfficeNote reads the note of an editing session on the file.
func (s *Store) OfficeNote(_ context.Context, id string) (mail.OfficeNote, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fileIndex(id) < 0 {
		return mail.OfficeNote{}, mail.ErrNotFound
	}
	return s.officeNotes[id], nil
}

// WriteOfficeNote keeps it; the zero note, kept, reads as no note.
func (s *Store) WriteOfficeNote(_ context.Context, id string, n mail.OfficeNote) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fileIndex(id) < 0 {
		return mail.ErrNotFound
	}
	if s.officeNotes == nil {
		s.officeNotes = map[string]mail.OfficeNote{}
	}
	s.officeNotes[id] = n
	return nil
}

// NewVersion adds a version to the file.
func (s *Store) NewVersion(_ context.Context, id string, version int, aid, name, note string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.fileIndex(id)
	d, ok := s.depots[aid]
	if i < 0 || !ok {
		return 0, mail.ErrNotFound
	}
	if name != "" {
		s.files[i].Name = name
	}
	delete(s.depots, aid)
	if err := s.addVersion(i, version, d.body); err != nil {
		return 0, err
	}
	f := &s.files[i]
	f.versions[len(f.versions)-1].Note = note
	f.Description = note
	return f.Version, nil
}

// CreateDocument creates an empty document. Like the server, it adds the extension of the kind.
func (s *Store) CreateDocument(_ context.Context, folder, name, kind string) (string, error) {
	ext, typeMIME := ".docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	switch kind {
	case mail.KindSpreadsheet:
		ext, typeMIME = ".xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case mail.KindPresentation:
		ext, typeMIME = ".pptx", "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addFile(folder, name+ext, typeMIME, []byte("PK"))
}

// SaveAttachment stores an attachment in a folder.
func (s *Store) SaveAttachment(_ context.Context, folder, _, _, name string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addFile(folder, name, "", []byte("pièce jointe de démonstration\n"))
}

// ReadFile opens a file's content; version 0: the latest.
func (s *Store) ReadFile(_ context.Context, id string, version int) (*mail.AttachmentBlob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.fileIndex(id)
	if i < 0 {
		return nil, mail.ErrNotFound
	}
	f := &s.files[i]
	v := f.versions[len(f.versions)-1]
	if version > 0 {
		j := slices.IndexFunc(f.versions, func(x versionDemo) bool { return x.Version == version })
		if j < 0 {
			return nil, mail.ErrNotFound
		}
		v = f.versions[j]
	}
	return &mail.AttachmentBlob{Name: f.Name, Type: f.Type, Body: io.NopCloser(bytes.NewReader(v.body))}, nil
}

// VersionsFile lists the versions, from most recent to oldest.
func (s *Store) VersionsFile(_ context.Context, id string) ([]mail.VersionFile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.fileIndex(id)
	if i < 0 {
		return nil, mail.ErrNotFound
	}
	var l []mail.VersionFile
	for _, v := range slices.Backward(s.files[i].versions) {
		l = append(l, v.VersionFile)
	}
	return l, nil
}

// RestoreVersion copies an old version over the latest, erasing nothing.
func (s *Store) RestoreVersion(_ context.Context, id string, current, version int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.fileIndex(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	j := slices.IndexFunc(s.files[i].versions, func(x versionDemo) bool { return x.Version == version })
	if j < 0 {
		return mail.ErrNotFound
	}
	return s.addVersion(i, current, s.files[i].versions[j].body)
}

// RenameFile changes a file's name. ErrExistsAlready if the name is taken.
func (s *Store) RenameFile(_ context.Context, id, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.fileIndex(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	if s.nameOfFileTaken(s.files[i].FolderID, name, id) {
		return mail.ErrExistsAlready
	}
	s.files[i].Name = name
	return nil
}

// MoveFile moves a file to another folder.
func (s *Store) MoveFile(_ context.Context, id, folder string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.fileIndex(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	if s.nameOfFileTaken(folder, s.files[i].Name, id) {
		return mail.ErrExistsAlready
	}
	s.files[i].FolderID = folder
	return nil
}

// TrashFile moves a file to the trash.
func (s *Store) TrashFile(ctx context.Context, id string) error {
	return s.MoveFile(ctx, id, mail.FolderTrashFiles)
}

// DestroyFile deletes a file for good.
func (s *Store) DestroyFile(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.fileIndex(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	s.files = slices.Delete(s.files, i, i+1)
	return nil
}

// EditorPage points to a fake editor: the demo has no document server.
func (s *Store) EditorPage(_ context.Context, id string) (*mail.EditorPage, error) {
	return &mail.EditorPage{ScriptURL: "https://documents.invalid/web-apps/apps/api/documents/api.js",
		Config: json.RawMessage(`{"document":{"key":"` + id + `"},"token":"<demo>"}`)}, nil
}

// TagFile sets or removes a label on a file.
func (s *Store) TagFile(_ context.Context, id, tag string, set bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.fileIndex(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	tags := slices.DeleteFunc(slices.Clone(s.files[i].Tags), func(t mail.Tag) bool { return strings.EqualFold(t.Name, tag) })
	if set {
		tags = append(tags, s.tagOf(tag))
	}
	s.files[i].Tags = tags
	return nil
}

// LockFile reserves a file, or releases it.
func (s *Store) LockFile(_ context.Context, id string, lock bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.fileIndex(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	s.files[i].Lock = ""
	if lock {
		s.files[i].Lock = meDemo.Email
	}
	return nil
}
