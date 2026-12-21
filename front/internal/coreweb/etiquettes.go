// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// capTags is the capability of the core's labels (zcs-ng-core, jmapmail: tags.go). A label is more than a keyword: a name and a color
// (RFC 8621 gives none to a keyword).
const capTags = "https://fluid-ng.com/ns/jmap/tags"

// coreTag is a Tag of the core. Its identifier is its keyword in base64url.
type coreTag struct {
	ID       string  `json:"id"`
	Keyword  string  `json:"keyword"`
	Name     string  `json:"name"`
	Color    *string `json:"color"`
	IsListed bool    `json:"isListed"`
}

var rgbColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// shown says whether the front shows the label: one the core lists, and not the keyword that keeps the origin of a forward (a keyword
// an IMAP client names makes the core give a label that is not listed: that one it must not offer either).
func (t coreTag) shown() bool { return t.IsListed && t.Name != "" && !isOriginKeyword(t.Keyword) }

// tag is the label as the sidebar and the lists show it: its name, the palette color closest to its color, and its own color when it
// has one.
func (t coreTag) tag() mail.Tag {
	out := mail.Tag{Name: t.Name, Color: "bleu"}
	if t.Color != nil && rgbColor.MatchString(*t.Color) {
		out.RGB = strings.ToLower(*t.Color)
		out.Color = mail.NearestColor(out.RGB)
	}
	return out
}

// folderID is the identifier of the label in the sidebar, as Classic's: « t- » then its own.
func (t coreTag) folderID() string { return "t-" + t.ID }

// folder is the label as a line of the sidebar.
func (t coreTag) folder() mail.Folder {
	g := t.tag()
	return mail.Folder{ID: t.folderID(), Name: t.Name, Icon: "tag", Color: g.Color, RGB: g.RGB, IsTag: true}
}

// tagByFolder finds the label of an identifier of the sidebar.
func (m *folderMap) tagByFolder(folderID string) (coreTag, bool) {
	id, ok := strings.CutPrefix(folderID, "t-")
	if !ok {
		return coreTag{}, false
	}
	i := slices.IndexFunc(m.tags, func(t coreTag) bool { return t.ID == id && t.shown() })
	if i < 0 {
		return coreTag{}, false
	}
	return m.tags[i], true
}

// tagsOf gives the labels a message wears, by name: the keywords it carries that the core knows as shown labels.
func tagsOf(m *folderMap, acct string, keywords ...map[string]bool) []mail.Tag {
	// The labels are the token's own: a message of a shared mailbox wears the keywords its owner put, which are not these labels.
	if m == nil || len(m.tags) == 0 || acct != "" {
		return nil
	}
	var out []mail.Tag
	seen := map[string]bool{}
	for _, t := range m.tags {
		if !t.shown() || seen[t.Keyword] {
			continue
		}
		for _, k := range keywords {
			if k[t.Keyword] {
				seen[t.Keyword] = true
				out = append(out, t.tag())
				break
			}
		}
	}
	slices.SortFunc(out, func(a, b mail.Tag) int { return strings.Compare(mail.Fold(a.Name), mail.Fold(b.Name)) })
	return out
}

// sameName says whether two names are the same label's: without the case and only that, as the core compares them (strings.EqualFold:
// « Ete » is not « Été », and the core has both).
func sameName(a, b string) bool { return strings.EqualFold(a, b) }

// tagByName finds a shown label by its name, compared as the core compares them.
func (m *folderMap) tagByName(name string) (coreTag, bool) {
	i := slices.IndexFunc(m.tags, func(t coreTag) bool { return t.shown() && sameName(t.Name, name) })
	if i < 0 {
		return coreTag{}, false
	}
	return m.tags[i], true
}

var (
	errTooManyTags = mail.Say(i18n.New("The account has as many labels as it can have."))
	errNoSuchTag   = mail.Say(i18n.New("This label is no longer there."))
)

// The palette's colors as they are written to the core, #rrggbb: those of the front's own page (front.css), which the core keeps and
// gives back, and which NearestColor reads as the same palette color.
var paletteRGB = map[string]string{"bleu": "#3b5bdb", "cyan": "#0e7490", "vert": "#15803d", "violet": "#6d28d9", "rouge": "#dc2626",
	"jaune": "#ca8a04", "rose": "#be185d", "gris": "#6b7280", "orange": "#ea580c"}

// tagError is what the front says of the refusal of a change of a label.
func tagError(r setRefusal) error {
	switch r.Type {
	case "notFound":
		return errNoSuchTag
	case "overQuota":
		return errTooManyTags
	case "invalidProperties":
		if slices.Contains(r.Properties, "name") { // a name taken is told apart by the front itself (see setTags): the description is no contract
			return mail.ErrNameRefused
		}
	}
	return r.err()
}

// setTags makes one change of the labels, in a call of its own, and gives the refusal there is. The folders are read again after it:
// the sidebar and the next gesture see the label as it is now.
func (s *Store) setTags(ctx context.Context, args map[string]any, id, name string) error {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return err
	}
	if !j.offers(capTags) {
		return mail.ErrNotOffered
	}
	defer j.staleFolders()
	args["accountId"] = j.mailAccount()
	_, rs, err := s.api(ctx, []string{capCore, capTags}, call("Tag/set", args, "g"))
	if err != nil {
		return err
	}
	var got struct {
		NotCreated   map[string]setRefusal `json:"notCreated"`
		NotUpdated   map[string]setRefusal `json:"notUpdated"`
		NotDestroyed map[string]setRefusal `json:"notDestroyed"`
	}
	if err := decode(rs[0], "Tag/set", &got); err != nil {
		return setError(err)
	}
	for _, refused := range []map[string]setRefusal{got.NotCreated, got.NotUpdated, got.NotDestroyed} {
		if r, bad := refused[id]; bad {
			err := tagError(r)
			if name != "" && errors.Is(err, mail.ErrNameRefused) && s.nameTaken(ctx, j, name, id) {
				return mail.ErrExistsAlready
			}
			return err
		}
	}
	return nil
}

// nameTaken says whether a label other than the one of that identifier (none, for a new one) has the name, as the core reads the
// labels now.
func (s *Store) nameTaken(ctx context.Context, j *jmapSession, name, but string) bool {
	j.staleFolders() // the map kept may be older than the label that has the name: the core is asked
	_, m, err := s.mailboxes(ctx)
	return err == nil && slices.ContainsFunc(m.tags, func(t coreTag) bool { return t.ID != but && sameName(t.Name, name) })
}

// tagOf reads the core's identifier of a label from the identifier of the sidebar.
func tagOf(folderID string) (string, bool) {
	id, ok := strings.CutPrefix(folderID, "t-")
	if !ok || id == "" {
		return "", false
	}
	return id, true
}

// CreateTag makes a label, named as the writer typed it: the core refuses a name another label has (without the case), and the
// labels beyond what an account may have.
func (s *Store) CreateTag(ctx context.Context, name string) error {
	return s.setTags(ctx, map[string]any{"create": map[string]any{"n": map[string]any{"name": name}}}, "n", name)
}

// RenameTag changes the name of a label, which the messages that wear it keep.
func (s *Store) RenameTag(ctx context.Context, id, name string) error {
	t, ok := tagOf(id)
	if !ok {
		return mail.ErrNotFound
	}
	return s.setTags(ctx, map[string]any{"update": map[string]any{t: map[string]any{"name": name}}}, t, name)
}

// DeleteTag removes a label, and its keyword from the messages that wear it, which remain (as Classic did).
func (s *Store) DeleteTag(ctx context.Context, id string) error {
	t, ok := tagOf(id)
	if !ok {
		return mail.ErrNotFound
	}
	return s.setTags(ctx, map[string]any{"destroy": []string{t}, "onDestroyRemoveKeyword": true}, t, "")
}

// ColorFolder gives a label one of the palette's colors, or none (""): the front's own default then. A folder is not colored here:
// the core's folders have no color.
func (s *Store) ColorFolder(ctx context.Context, id, color string) error {
	t, ok := tagOf(id)
	if !ok {
		return mail.ErrNotOffered
	}
	var c any
	if color != "" {
		rgb, known := paletteRGB[color]
		if !known {
			return mail.ErrNameRefused
		}
		c = rgb
	}
	return s.setTags(ctx, map[string]any{"update": map[string]any{t: map[string]any{"color": c}}}, t, "")
}
