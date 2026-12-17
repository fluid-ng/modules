package mail

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"strconv"
	"strings"
	"time"
)

// Fixed folders of Zimbra's briefcase.
const (
	FolderFiles      = "16"
	FolderTrashFiles = "3"
)

// What the server can create empty.
const (
	KindText         = "document"
	KindSpreadsheet  = "spreadsheet"
	KindPresentation = "presentation"
)

// ErrConflict: the file has changed since it was read.
var ErrConflict = errors.New("le fichier a changé entre-temps")

// File is a document of the briefcase.
type File struct {
	ID          string
	UUID        string // unique across the server, unlike ID: item numbers are per mailbox
	FolderID    string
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

// Size writes a size the French way: « 84 Ko », « 1,2 Mo ».
func Size(n int64) string {
	switch {
	case n < 1024:
		return strconv.FormatInt(n, 10) + " o"
	case n < 1024*1024:
		return strconv.FormatInt((n+512)/1024, 10) + " Ko"
	}
	return strings.Replace(strconv.FormatFloat(float64(n)/(1024*1024), 'f', 1, 64), ".", ",", 1) + " Mo"
}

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
	// FileNamed finds a file by its name in a folder.
	FileNamed(ctx context.Context, folder, name string) (*File, error)
	// SaveFile stores an upload in a folder. ErrExistsAlready if the name is taken.
	SaveFile(ctx context.Context, folder, upload, name string) (string, error)
	// NewVersion adds a version to the file. version is the one being built upon:
	// ErrConflict if it is no longer the latest.
	NewVersion(ctx context.Context, id string, version int, upload, name string) error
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
	// EditorPage prepares a file for the document editor. ErrNotFound if the server has no editor.
	EditorPage(ctx context.Context, id string) (*EditorPage, error)
}
