// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"context"
	"io"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The account's archive (.tgz), as Classic's Préférences › Importer/Exporter makes and reads it
// (ZmImportExportController, and the server's ArchiveFormatter behind /home/~/?fmt=tgz).

// ArchiveKinds are the data types Classic offers, one checkbox per application, in its order
// (ZmImportExportDataTypes, from ZmOrganizer.VIEWS). All of them is sent as no type at all: the
// server then also writes the folders, tags and saved searches.
var ArchiveKinds = []string{"message,conversation", "contact", "appointment", "task", "document"}

// ErrNothingToExport: nothing in the account matches what the export asked for.
var ErrNothingToExport = i18n.New("nothing to export")

// ArchiveRights is what the class of service allows: export and import each have their feature
// (zimbraFeatureExportFolderEnabled, zimbraFeatureImportFolderEnabled), and an export can be
// limited to a number of days (zimbraExportMaxDays, 0 for no limit), which it must then give.
type ArchiveRights struct {
	Export, Import bool
	MaxDays        int
}

// ArchiveExport is what an export takes, as Classic's form sends it.
type ArchiveExport struct {
	Folder string   // a folder's identifier; "" the whole account
	Types  []string // among ArchiveKinds; nil for all of them
	// From and To bound the period, To excluded (Classic sends the day after the last); zero
	// leaves that side open.
	From, To time.Time
	Query    string // a search, in Zimbra's syntax
	// WithoutMeta writes the contents alone (meta=0): other tools read them, but the server can
	// no longer import them with their folders, flags and dates.
	WithoutMeta bool
}

// Duplicates is what an import does with an item the account already has (Classic's « Éliminer
// les doublons », the server's resolve).
type Duplicates string

const (
	DuplicatesIgnore  Duplicates = ""        // kept as it is, the archive's copy skipped
	DuplicatesModify  Duplicates = "modify"  // updated from the archive
	DuplicatesReplace Duplicates = "replace" // removed, then created again from the archive
	DuplicatesReset   Duplicates = "reset"   // the destination is emptied before the import
)

// ArchiveImport is what an import takes, besides the archive.
type ArchiveImport struct {
	Folder     string // the destination's identifier; "" the whole account
	Types      []string
	Duplicates Duplicates
	Size       int64 // the archive's length in bytes, known before it is sent
}

// ImportWarning is an entry of the archive the server did not take, with the reason it gives:
// Code is its own (formatter.MISSING_META…), Path the entry, Message its text, in English.
type ImportWarning struct {
	Code, Path, Message string
}

// CodeQuota: the account is full. The server stops the import there, and reports it among the
// warnings (ArchiveFormatter.saveCallback): what came before stays in the account.
const CodeQuota = "mail.QUOTA_EXCEEDED"

// Archives makes and reads the account's archive. An export flows from the server to the browser
// and an import the other way, without the front keeping them.
type Archives interface {
	ArchiveRights(ctx context.Context) (ArchiveRights, error)
	// ArchiveFolders lists the account's own folders, of every kind, with their paths: those an
	// export can take, and an import can go to. Neither the trash nor the shares.
	ArchiveFolders(ctx context.Context) ([]Folder, error)
	// ExportArchive opens the archive: ErrNothingToExport when nothing matches.
	ExportArchive(ctx context.Context, e ArchiveExport) (*AttachmentBlob, error)
	// ImportArchive sends it to the server, which reads it as it arrives. ErrUnreadable when it is
	// not an archive the server can read; otherwise what it did not take.
	ImportArchive(ctx context.Context, i ArchiveImport, archive io.Reader) ([]ImportWarning, error)
}
