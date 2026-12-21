// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"fmt"
	"strconv"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// sectionOffice is the metadata section of a file where the front notes an editing session that
// saved while still open: on the item, it is the same for every account that reaches the file.
// The name keeps what it was before the renaming to Fluid-NG, on purpose: it is written on the files
// themselves and only the front reads it; another name would lose the notes already written, unless
// the old one were read for ever.
const sectionOffice = "zwc:zcsng-office"

// OfficeNote reads it (GetCustomMetadata). A section never written, or a note that names no
// session, is no note.
func (s *Store) OfficeNote(ctx context.Context, id string) (mail.OfficeNote, error) {
	var rep struct {
		Meta []struct {
			Section string            `json:"section"`
			Attrs   map[string]string `json:"_attrs"`
		} `json:"meta"`
	}
	if err := s.call(ctx, "GetCustomMetadata", map[string]any{"_jsns": nsMail, "id": id, "meta": map[string]any{"section": sectionOffice}}, &rep); err != nil {
		return mail.OfficeNote{}, errorDocument(err)
	}
	for _, m := range rep.Meta {
		if m.Section != sectionOffice {
			continue
		}
		// A number that does not read is 0, which names no session.
		base, _ := strconv.Atoi(m.Attrs["base"])
		forced, _ := strconv.Atoi(m.Attrs["forcee"])
		if n := (mail.OfficeNote{Base: base, Forced: forced, Seal: m.Attrs["sceau"]}); n.Valid() {
			return n, nil
		}
	}
	return mail.OfficeNote{}, nil
}

// WriteOfficeNote keeps it (SetCustomMetadata); the zero note sends the section without attributes,
// which the server takes as its removal. A note that names no session is never written.
func (s *Store) WriteOfficeNote(ctx context.Context, id string, n mail.OfficeNote) error {
	meta := map[string]any{"section": sectionOffice}
	switch {
	case n == mail.OfficeNote{}:
	case n.Valid() && n.Seal != "":
		meta["_attrs"] = map[string]string{"base": strconv.Itoa(n.Base), "forcee": strconv.Itoa(n.Forced), "sceau": n.Seal}
	default:
		return fmt.Errorf("inconsistent session note: %+v", n)
	}
	return errorDocument(s.call(ctx, "SetCustomMetadata", map[string]any{"_jsns": nsMail, "id": id, "meta": meta}, nil))
}

// PurgeVersion deletes one version (PurgeRevision, as Classic's « Supprimer » of a version), never
// the older ones with it.
func (s *Store) PurgeVersion(ctx context.Context, id string, version int) error {
	if version <= 0 {
		return fmt.Errorf("invalid version to remove: %d", version)
	}
	return errorDocument(s.call(ctx, "PurgeRevision", map[string]any{"_jsns": nsMail,
		"revision": map[string]any{"id": id, "ver": version, "includeOlderRevisions": false}}, nil))
}
