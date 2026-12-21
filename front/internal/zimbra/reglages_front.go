// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// sectionFront is the mailbox metadata section of the front's own settings (mail.FrontPrefs). Its
// own, apart from sectionClient, which is written whole: a key written here never erases another.
// The name keeps what it was before the renaming to Fluid-NG, on purpose: it is written in the mailbox
// of every user, and only the webmail reads it; another name would lose the settings of an account that
// stayed idle, unless the old one were read for ever.
const sectionFront = "zwc:zcsng-front"

// The section's keys and their values; the default place is written as such, never empty.
const (
	metaQuick      = "reponseRapide"      // « oui », « non »
	metaQuickPlace = "placeReponseRapide" // « ordre », « dessus », « dessous »
	quickByOrder   = "ordre"
	metaSendButton = "boutonEnvoi"     // « envoyer », « archiver »
	metaMiniCal    = "miniCalendrier"  // « oui », « non »
	metaKeys       = "touches"         // the shortcuts of a single key: « on » (the default), « off »
	metaFolded     = "dossiersReplies" // the folders folded in Courrier's column, by identifier, « 257,300 »
)

// The accent color's key: « bleu » is the default, written as such, never empty.
const (
	metaColor    = "couleur"
	colorDefault = "bleu"
)

// sectionArchive is where Classic's archive zimlet (com_zimbra_mailarchive) keeps the folder it
// archives into, archivedFolder, « -1 » for none: the front reads and writes the same key, so that
// both archive in the same place. Its other keys (showSendAndArchive…) are the zimlet's.
const (
	sectionArchive = "zwc:archiveZimlet"
	metaArchive    = "archivedFolder"
)

// FrontPrefs reads them (GetMailboxMetadata); a section never written, or a value not known, is
// the default.
func (s *Store) FrontPrefs(ctx context.Context) (mail.FrontPrefs, error) {
	front, err := s.section(ctx, sectionFront)
	if err != nil {
		return mail.FrontPrefs{}, err
	}
	archive, err := s.section(ctx, sectionArchive)
	if err != nil {
		return mail.FrontPrefs{}, err
	}
	p := mail.FrontPrefs{QuickOff: front[metaQuick] == "non", SendArchive: front[metaSendButton] == "archiver", MiniCalendar: front[metaMiniCal] == "oui", NoKeys: front[metaKeys] == "off"}
	if place := front[metaQuickPlace]; place != quickByOrder && mail.QuickPlaceKnown(place) {
		p.QuickPlace = place
	}
	if id := archive[metaArchive]; ownFolder.MatchString(id) {
		p.ArchiveFolder = id
	}
	p.Folded = foldedOf(front[metaFolded])
	if c := front[metaColor]; c != colorDefault && mail.ColorKnown(c) {
		p.Color = c
	}
	return p, nil
}

// foldedOf reads the folders folded: each a folder's identifier, once, mail.MaxFolded at most; what
// is not one is left out.
func foldedOf(v string) []string {
	var out []string
	for _, id := range strings.Split(v, ",") {
		if id = strings.TrimSpace(id); mail.FolderIDKnown(id) && !slices.Contains(out, id) && len(out) < mail.MaxFolded {
			out = append(out, id)
		}
	}
	return out
}

// ownFolder is a folder of the account, by its identifier: Classic's « -1 » is none.
var ownFolder = regexp.MustCompile(`^[0-9]{1,10}$`)

// section reads a section's keys (GetMailboxMetadata); one never written has none.
func (s *Store) section(ctx context.Context, name string) (map[string]string, error) {
	var rep struct {
		Meta []struct {
			Section string            `json:"section"`
			Attrs   map[string]string `json:"_attrs"`
		} `json:"meta"`
	}
	err := s.call(ctx, "GetMailboxMetadata", map[string]any{"_jsns": nsMail, "meta": map[string]any{"section": name}}, &rep)
	if f := (*Fault)(nil); errors.As(err, &f) && strings.Contains(f.Code, "NO_SUCH") {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	for _, m := range rep.Meta {
		if m.Section == name && m.Attrs != nil {
			return m.Attrs, nil
		}
	}
	return map[string]string{}, nil
}

// WriteQuickReply writes the quick reply's two keys, alone (ModifyMailboxMetadata): the section's
// others stay. A section not yet there is made with them.
func (s *Store) WriteQuickReply(ctx context.Context, off bool, place string) error {
	if !mail.QuickPlaceKnown(place) {
		return fmt.Errorf("unknown place of the quick reply: %q", place)
	}
	attrs := map[string]string{metaQuick: map[bool]string{true: "non", false: "oui"}[off], metaQuickPlace: place}
	if place == mail.QuickByOrder {
		attrs[metaQuickPlace] = quickByOrder
	}
	return s.writeSection(ctx, sectionFront, attrs)
}

// WriteArchiving writes the archive folder into the archive zimlet's key (« -1 » for the default),
// then the main button into the front's section: each key alone.
func (s *Store) WriteArchiving(ctx context.Context, folder string, sendArchive bool) error {
	if folder != "" && !ownFolder.MatchString(folder) {
		return fmt.Errorf("unknown archive folder: %q", folder)
	}
	if err := s.writeSection(ctx, sectionArchive, map[string]string{metaArchive: cmp.Or(folder, "-1")}); err != nil {
		return err
	}
	return s.writeSection(ctx, sectionFront, map[string]string{metaSendButton: map[bool]string{true: "archiver", false: "envoyer"}[sendArchive]})
}

// WriteMiniCalendar writes whether the small calendar shows in Courrier, alone.
func (s *Store) WriteMiniCalendar(ctx context.Context, on bool) error {
	return s.writeSection(ctx, sectionFront, map[string]string{metaMiniCal: map[bool]string{true: "oui", false: "non"}[on]})
}

// WriteKeys writes whether the shortcuts of a single key work, alone.
func (s *Store) WriteKeys(ctx context.Context, off bool) error {
	return s.writeSection(ctx, sectionFront, map[string]string{metaKeys: map[bool]string{true: "off", false: "on"}[off]})
}

// WriteColor writes the accent color, alone; the default is written « bleu », never empty.
func (s *Store) WriteColor(ctx context.Context, color string) error {
	if !mail.ColorKnown(color) {
		return fmt.Errorf("unknown colour: %q", color)
	}
	return s.writeSection(ctx, sectionFront, map[string]string{metaColor: cmp.Or(color, colorDefault)})
}

// WriteFolded writes the folders folded, the whole list; none, the key emptied.
func (s *Store) WriteFolded(ctx context.Context, ids []string) error {
	if len(ids) > mail.MaxFolded {
		return fmt.Errorf("%d folders folded, %d at most", len(ids), mail.MaxFolded)
	}
	for _, id := range ids {
		if !mail.FolderIDKnown(id) {
			return fmt.Errorf("unknown folder: %q", id)
		}
	}
	return s.writeSection(ctx, sectionFront, map[string]string{metaFolded: strings.Join(ids, ",")})
}

// writeSection writes these keys alone (ModifyMailboxMetadata): the section's others stay. A
// section not yet there is made with them.
func (s *Store) writeSection(ctx context.Context, name string, attrs map[string]string) error {
	meta := map[string]any{"_jsns": nsMail, "meta": map[string]any{"section": name, "_attrs": attrs}}
	err := s.call(ctx, "ModifyMailboxMetadata", meta, nil)
	if f := (*Fault)(nil); errors.As(err, &f) && strings.Contains(f.Code, "NO_SUCH") {
		return s.call(ctx, "SetMailboxMetadata", meta, nil)
	}
	return err
}
