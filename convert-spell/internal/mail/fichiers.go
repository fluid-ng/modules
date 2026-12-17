// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"context"
	"encoding/json"
	"path"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// Fixed folders of Zimbra's briefcase. FolderFilesShared is the system folder « Files shared with
// me », at the root: the server names it in English, Classic shows it under its own name
// (ZmFolder.MSG_KEY, filesSharedWithMe), and so does the front (NameFilesShared). Being the
// server's, it is neither renamed, moved, shared nor deleted.
const (
	FolderFiles       = "16"
	FolderTrashFiles  = "3"
	FolderFilesShared = "20"
)

// NameFilesShared is the name of the folder of the files shared with the account: a key.
var NameFilesShared = i18n.Mark("Files shared with me")

// What the server can create empty, and the two plain-text kinds the front creates itself.
const (
	KindText         = "document"
	KindSpreadsheet  = "spreadsheet"
	KindPresentation = "presentation"
	KindPlainText    = "texte"
	KindMarkdown     = "markdown"
)

// ErrConflict: the file has changed since it was read.
var ErrConflict = i18n.New("the file changed in the meantime")

// File is a document of the briefcase.
type File struct {
	ID          string
	UUID        string // unique across the server, unlike ID: item numbers are per mailbox
	FolderID    string
	Remote      string // in a share mounted here: its folder at the owner (zid:rid); FolderID is then no folder of this account
	Name        string
	Type        string // type MIME
	Size        int64
	Modified    time.Time
	Created     time.Time
	Version     int
	Author      string // who uploaded it
	Editor      string // who wrote the latest version
	Description string
	Lock        string // address of whoever holds it, empty if it is free
	Tags        []Tag  // the account's labels, on the file and all its versions
}

// Ext is the extension displayed on the thumbnail: DOC, PDF...
func (f File) Ext() string {
	e := strings.ToUpper(strings.TrimPrefix(path.Ext(f.Name), "."))
	switch {
	case e == "":
		return "—"
	case len(e) > 4:
		return e[:4]
	}
	return e
}

// typeSimple removes the parameters of a MIME type.
func (f File) typeSimple() string {
	t, _, _ := strings.Cut(f.Type, ";")
	return strings.ToLower(strings.TrimSpace(t))
}

// Image says whether the browser can show the file as an image. SVG is not one: it is
// a document that can carry scripts.
func (f File) Image() bool {
	switch f.typeSimple() {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

// PDF says whether the file is a PDF.
func (f File) PDF() bool { return f.typeSimple() == "application/pdf" }

// editableExtensions: what the editor can modify. The other formats that Zimbra accepts
// (PDF, EPUB...) would open there only read-only.
var editableExtensions = map[string]bool{
	"doc": true, "docx": true, "docm": true, "dot": true, "dotx": true, "dotm": true, "odt": true, "fodt": true, "ott": true, "rtf": true, "txt": true,
	"xls": true, "xlsx": true, "xlsm": true, "xlt": true, "xltx": true, "xltm": true, "ods": true, "fods": true, "ots": true, "csv": true,
	"pps": true, "ppsx": true, "ppsm": true, "ppt": true, "pptx": true, "pptm": true, "pot": true, "potx": true, "potm": true, "odp": true, "fodp": true, "otp": true,
}

// Editable says whether the document editor can modify this file.
func (f File) Editable() bool {
	return editableExtensions[strings.ToLower(strings.TrimPrefix(path.Ext(f.Name), "."))]
}

// PlainText says whether the file is plain text, which the front's own editor writes as it is
// typed: the document editor would turn a .txt into a word-processor document.
func (f File) PlainText() bool {
	switch strings.ToLower(strings.TrimPrefix(path.Ext(f.Name), ".")) {
	case "txt", "text", "md", "markdown":
		return true
	}
	return false
}

// Markdown says whether the file is Markdown, shown formatted.
func (f File) Markdown() bool {
	e := strings.ToLower(path.Ext(f.Name))
	return e == ".md" || e == ".markdown"
}

// EditorPage is what a browser needs to open the document editor.
type EditorPage struct {
	ScriptURL string          // the editor's script
	Config    json.RawMessage // its configuration, signed by the server
}

// VersionFile is a saved version of a file.
type VersionFile struct {
	Version int
	Size    int64
	Date    time.Time
	Author  string
	Note    string // the version's note, as Classic's « Notes » of a check-in (desc)
}

// SortFiles is the order of the list.
type SortFiles string

// Offered orders.
const (
	SortName SortFiles = ""
	SortDate SortFiles = "date"
	SortSize SortFiles = "taille"
)

// ReadSortFiles reads the requested order. If unknown, it falls back to name.
func ReadSortFiles(s string) SortFiles {
	if t := SortFiles(s); t == SortDate || t == SortSize {
		return t
	}
	return SortName
}

// SizeIn writes a size in l, rounded to the nearest: « 84 KB », « 1.2 MB » in English, « 84 Ko »,
// « 1,2 Mo » in French.
func SizeIn(l *i18n.Lang, n int64) string {
	switch {
	case n < 1024:
		return l.B(n)
	case n < 1024*1024:
		return l.KB((n + 512) / 1024)
	}
	return l.MB(l.Decimal(float64(n) / (1024 * 1024)))
}

// OfficeNote is what the front notes on a file while an editing session that saved still open
// (Document Server's status 6) goes on: the version its key names (Base) and the version that save
// made (Forced). Whoever opens the file while Forced is still the latest joins that session. Seal
// is the front's MAC of the note: anyone who may write on the file may write the note too.
type OfficeNote struct {
	Base, Forced int
	Seal         string
}

// Valid says whether the note can name a session: a forced version after its base.
func (n OfficeNote) Valid() bool { return n.Base > 0 && n.Forced > n.Base }

// Files is what, in a Store, manages the briefcase. Folders are created, shared and
// deleted like the others.
type Files interface {
	// FoldersFiles lists the account's folders, those shared with it, then the trash.
	FoldersFiles(ctx context.Context) ([]Folder, error)
	// ListFiles reads a page of a folder, and says whether more remain.
	ListFiles(ctx context.Context, folder string, ordering SortFiles, start, nb int) ([]File, bool, error)
	// SearchFiles searches the names and content of the whole briefcase.
	SearchFiles(ctx context.Context, q string, nb int) ([]File, error)
	// File reads a file's record.
	File(ctx context.Context, id string) (*File, error)
	// FileLink is the address at which the server serves the file, the one Classic's « Envoyer le
	// lien » sends. ErrNotFound: the server gives none for its folder.
	FileLink(ctx context.Context, f File) (string, error)
	// FileNamed finds a file by its name in a folder.
	FileNamed(ctx context.Context, folder, name string) (*File, error)
	// FileAt finds a file by its path from the mailbox's root, « Briefcase/logo.png », as the doc:
	// addresses of Classic's signatures name it.
	FileAt(ctx context.Context, path string) (*File, error)
	// SaveFile stores an upload in a folder. ErrExistsAlready if the name is taken.
	SaveFile(ctx context.Context, folder, upload, name string) (string, error)
	// NewVersion adds a version to the file, with its note if any, and gives its number. version is
	// the one being built upon: ErrConflict if it is no longer the latest.
	NewVersion(ctx context.Context, id string, version int, upload, name, note string) (int, error)
	// CreateDocument creates an empty document. The server adds the extension of the kind.
	CreateDocument(ctx context.Context, folder, name, kind string) (string, error)
	// SaveAttachment stores an attachment in a folder.
	SaveAttachment(ctx context.Context, folder, msg, part, name string) (string, error)
	// ReadFile opens a file's content; version 0: the latest.
	ReadFile(ctx context.Context, id string, version int) (*AttachmentBlob, error)
	// VersionsFile lists the versions, from most recent to oldest.
	VersionsFile(ctx context.Context, id string) ([]VersionFile, error)
	// RestoreVersion copies an old version over the latest, erasing nothing.
	RestoreVersion(ctx context.Context, id string, current, version int) error
	// PurgeVersion deletes one version of a file, never the latest.
	PurgeVersion(ctx context.Context, id string, version int) error
	// OfficeNote reads what the front noted on the file for an editing session; the zero note if
	// there is none.
	OfficeNote(ctx context.Context, id string) (OfficeNote, error)
	// WriteOfficeNote keeps it on the file; the zero note erases it.
	WriteOfficeNote(ctx context.Context, id string, n OfficeNote) error
	// RenameFile changes a file's name. ErrExistsAlready if the name is taken.
	RenameFile(ctx context.Context, id, name string) error
	// MoveFile moves a file to another folder.
	MoveFile(ctx context.Context, id, folder string) error
	// TrashFile moves a file to the trash.
	TrashFile(ctx context.Context, id string) error
	// DestroyFile deletes a file for good.
	DestroyFile(ctx context.Context, id string) error
	// LockFile reserves a file, or releases it.
	LockFile(ctx context.Context, id string, lock bool) error
	// TagFile sets the label named tag on a file, or removes it.
	TagFile(ctx context.Context, id, tag string, set bool) error
	// EditorPage prepares a file for the document editor. ErrNotFound if the server has no editor.
	EditorPage(ctx context.Context, id string) (*EditorPage, error)
}
