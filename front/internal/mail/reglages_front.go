// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"context"
	"regexp"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// FrontPrefs are the front's own settings of the account, kept with its mailbox: they follow it on
// every device; Classic has none of them. The zero value is the default.
type FrontPrefs struct {
	QuickOff   bool   // the quick reply is not offered under an open conversation
	QuickPlace string // QuickByOrder, QuickAbove or QuickBelow
	// SendArchive: the main button of a reply or a forward is « Envoyer et archiver ».
	SendArchive bool
	// ArchiveFolder is the folder « Archiver » files into, as Classic's archive zimlet keeps it;
	// "" for the default, « Archives » at the root.
	ArchiveFolder string
	// MiniCalendar shows a small calendar at the bottom of Courrier's folders, a mail dropped on a
	// day making an event of it. Off by default: Classic's own setting
	// (zimbraPrefCalendarAlwaysShowMiniCal) is not read, its default would show it to everyone.
	MiniCalendar bool
	// Folded are the folders of Courrier's column folded one by one, their subfolders hidden; all
	// open by default. Classic's own (zimbraPrefFoldersExpanded) is not shared: it keeps the open
	// ones, a folder it does not name being folded, and it writes its section whole.
	Folded []string
	// NoKeys: the shortcuts of a single key (letters, digits, punctuation) do nothing. On by default, and the combinations with
	// Ctrl, ⌘ or Alt stay: WCAG 2.1, criterion 2.1.4 asks that such shortcuts can be turned off.
	NoKeys bool
	// Color is the interface's accent color, one of Colors' values; "" for the default, blue.
	Color string
	// NoMiniCalendar: the source keeps no mini calendar (the core does not act on it yet): the agenda page does not offer the choice.
	NoMiniCalendar bool
	// NoArchiveFolder: the source keeps no archive folder (the core archives into the account's Archive): the card of the archiving offers the main
	// button only.
	NoArchiveFolder bool
}

// A color of the interface: its value as the account keeps it (the default is "", written « bleu »)
// and its name, written under the swatches.
type ColorChoice struct{ Value, Name string }

// Colors are the accent colors offered, the default first. Green is Fluid-NG's own.
var Colors = []ColorChoice{{"", i18n.Mark("Blue")}, {"violet", i18n.Mark("Purple")}, {"rose", i18n.Mark("Pink")}, {"rouge", i18n.Mark("Red")},
	{"orange", i18n.Mark("Orange")}, {"jaune", i18n.Mark("Yellow")}, {"vert", i18n.Mark("Green")}, {"graphite", i18n.Mark("Graphite")}}

// ColorKnown says whether c is one of Colors' values.
func ColorKnown(c string) bool {
	for _, k := range Colors {
		if k.Value == c {
			return true
		}
	}
	return false
}

// MaxFolded bounds the folders kept folded.
const MaxFolded = 200

// folderID is a folder by its identifier: the account's own, or one of a share, « account:folder ».
var folderID = regexp.MustCompile(`^(?:[0-9]{1,10}|[0-9a-fA-F-]{36}:[0-9]{1,10})$`)

// FolderIDKnown says whether id can name a folder of the column.
func FolderIDKnown(id string) bool { return folderID.MatchString(id) }

// Where the quick reply goes: by the conversation's order (above when the most recent is on top),
// above or below the messages.
const (
	QuickByOrder = ""
	QuickAbove   = "dessus"
	QuickBelow   = "dessous"
)

// QuickPlaceKnown says whether p is one of the quick reply's places.
func QuickPlaceKnown(p string) bool { return p == QuickByOrder || p == QuickAbove || p == QuickBelow }

// FrontSettings reads and writes them. Each Write writes its choice alone: the others stay as they
// are. WriteArchiving writes the archive folder ("" for the default) and the main button.
type FrontSettings interface {
	FrontPrefs(ctx context.Context) (FrontPrefs, error)
	WriteQuickReply(ctx context.Context, off bool, place string) error
	WriteArchiving(ctx context.Context, folder string, sendArchive bool) error
	WriteMiniCalendar(ctx context.Context, on bool) error
	// WriteColor writes the accent color (one of Colors' values), alone.
	WriteColor(ctx context.Context, color string) error
	// WriteKeys writes whether the shortcuts of a single key are off, alone.
	WriteKeys(ctx context.Context, off bool) error
	// WriteFolded writes the folders folded, the whole list.
	WriteFolded(ctx context.Context, ids []string) error
}

type archiveKey struct{}

// WithArchiveFolder says which folder the account chose to archive into (FrontPrefs.ArchiveFolder),
// so that the store files and lists « Archives » there without reading it again.
func WithArchiveFolder(ctx context.Context, folder string) context.Context {
	return context.WithValue(ctx, archiveKey{}, folder)
}

// ArchiveFolderChosen gives it; "" for the default.
func ArchiveFolderChosen(ctx context.Context) string {
	f, _ := ctx.Value(archiveKey{}).(string)
	return f
}
