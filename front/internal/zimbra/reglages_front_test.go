// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The front's own settings are kept in the mailbox metadata, section zwc:zcsng-front: read back; a
// section never written, a value not known, is the default.
func TestFrontPrefs(t *testing.T) {
	meta := func(attrs map[string]any) any {
		return map[string]any{"meta": []any{map[string]any{"section": "zwc:zcsng-front", "_attrs": attrs}}}
	}
	for _, c := range []struct {
		answer any
		want   mail.FrontPrefs
	}{
		{meta(map[string]any{"reponseRapide": "non", "placeReponseRapide": "dessous"}), mail.FrontPrefs{QuickOff: true, QuickPlace: "dessous"}},
		{meta(map[string]any{"reponseRapide": "oui", "placeReponseRapide": "dessus"}), mail.FrontPrefs{QuickPlace: "dessus"}},
		{meta(map[string]any{"reponseRapide": "oui", "placeReponseRapide": "ordre"}), mail.FrontPrefs{}},
		{meta(map[string]any{"reponseRapide": "peut-être", "placeReponseRapide": "ailleurs"}), mail.FrontPrefs{}},
		{meta(map[string]any{"miniCalendrier": "oui"}), mail.FrontPrefs{MiniCalendar: true}},
		{meta(map[string]any{"miniCalendrier": "non"}), mail.FrontPrefs{}},
		{meta(map[string]any{"miniCalendrier": "1"}), mail.FrontPrefs{}},
		{meta(map[string]any{"touches": "off"}), mail.FrontPrefs{NoKeys: true}},
		{meta(map[string]any{"touches": "on"}), mail.FrontPrefs{}},
		{meta(map[string]any{"touches": "non"}), mail.FrontPrefs{}},
		{meta(map[string]any{"couleur": "vert"}), mail.FrontPrefs{Color: "vert"}},
		{meta(map[string]any{"couleur": "bleu"}), mail.FrontPrefs{}},
		{meta(map[string]any{"couleur": "mauve"}), mail.FrontPrefs{}},
		{meta(map[string]any{"dossiersReplies": "257,b2a1c3d4-0000-4000-8000-00000000abcd:300,257, 300 ,x,t-1,,1234567890123"}), mail.FrontPrefs{Folded: []string{"257", "b2a1c3d4-0000-4000-8000-00000000abcd:300", "300"}}},
		{meta(map[string]any{"dossiersReplies": ""}), mail.FrontPrefs{}},
		{map[string]any{"meta": []any{map[string]any{"section": "zwc:autre", "_attrs": map[string]any{"reponseRapide": "non"}}}}, mail.FrontPrefs{}},
		{map[string]any{}, mail.FrontPrefs{}},
		{newFault("mail.NO_SUCH_METADATA"), mail.FrontPrefs{}},
	} {
		s, f := mount(t, map[string]func(map[string]any) any{"GetMailboxMetadata": fixed(c.answer)})
		got, err := s.FrontPrefs(ctxSession)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v : %+v %v", c.answer, got, err)
		}
		var asked []string
		f.mu.Lock()
		for _, q := range f.queries {
			asked = append(asked, mustJSON(t, q.Body["meta"]))
		}
		f.mu.Unlock()
		if !slices.Equal(asked, []string{`{"section":"zwc:zcsng-front"}`, `{"section":"zwc:archiveZimlet"}`}) {
			t.Errorf("demandé : %s", asked)
		}
	}
	s, _ := mount(t, map[string]func(map[string]any) any{"GetMailboxMetadata": fixed(newFault("service.FAILURE"))})
	if _, err := s.FrontPrefs(ctxSession); err == nil {
		t.Error("une autre panne se dit")
	}
}

// The quick reply's choice is written alone (ModifyMailboxMetadata): the section's other keys stay;
// the default place is written as such. A section not there yet is made (SetMailboxMetadata). An
// unknown place goes nowhere.
func TestWriteQuickReply(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyMailboxMetadata": fixed(map[string]any{})})
	for _, c := range []struct {
		off   bool
		place string
		want  string
	}{
		{true, "", `{"_attrs":{"placeReponseRapide":"ordre","reponseRapide":"non"},"section":"zwc:zcsng-front"}`},
		{false, "dessous", `{"_attrs":{"placeReponseRapide":"dessous","reponseRapide":"oui"},"section":"zwc:zcsng-front"}`},
	} {
		if err := s.WriteQuickReply(ctxSession, c.off, c.place); err != nil {
			t.Fatal(err)
		}
		if got := mustJSON(t, f.last("ModifyMailboxMetadata").Body["meta"]); got != c.want {
			t.Errorf("écrit : %s", got)
		}
	}
	before := len(f.names())
	if s.WriteQuickReply(ctxSession, false, "ailleurs") == nil || len(f.names()) != before {
		t.Error("une place inconnue écrite")
	}
	s, f = mount(t, map[string]func(map[string]any) any{"ModifyMailboxMetadata": fixed(newFault("mail.NO_SUCH_METADATA")),
		"SetMailboxMetadata": fixed(map[string]any{})})
	if err := s.WriteQuickReply(ctxSession, true, "dessus"); err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(t, f.last("SetMailboxMetadata").Body["meta"]); got != `{"_attrs":{"placeReponseRapide":"dessus","reponseRapide":"non"},"section":"zwc:zcsng-front"}` {
		t.Errorf("section faite : %s", got)
	}
	s, _ = mount(t, map[string]func(map[string]any) any{"ModifyMailboxMetadata": fixed(newFault("service.PERM_DENIED"))})
	if s.WriteQuickReply(ctxSession, true, "") == nil {
		t.Error("un refus se dit")
	}
}

// The archive folder is read where Classic's archive zimlet keeps it (zwc:archiveZimlet,
// archivedFolder; « -1 » none), the main button in the front's section; both written key by key.
func TestArchivingPrefs(t *testing.T) {
	answer := func(front, archive map[string]any) func(map[string]any) any {
		return func(b map[string]any) any {
			section := b["meta"].(map[string]any)["section"]
			attrs := map[string]any{"zwc:zcsng-front": front, "zwc:archiveZimlet": archive}[section.(string)]
			return map[string]any{"meta": []any{map[string]any{"section": section, "_attrs": attrs}}}
		}
	}
	for _, c := range []struct {
		front, archive map[string]any
		want           mail.FrontPrefs
	}{
		{map[string]any{"boutonEnvoi": "archiver"}, map[string]any{"archivedFolder": "257", "showSendAndArchive": "true"}, mail.FrontPrefs{SendArchive: true, ArchiveFolder: "257"}},
		{map[string]any{"boutonEnvoi": "envoyer"}, map[string]any{"archivedFolder": "-1"}, mail.FrontPrefs{}},
		{map[string]any{"boutonEnvoi": "toujours"}, map[string]any{"archivedFolder": "7b9f2f7b-69bf-4b03-8744-3d6df5e84e26:2"}, mail.FrontPrefs{}},
		{map[string]any{}, map[string]any{"archivedFolder": "../2"}, mail.FrontPrefs{}},
	} {
		s, _ := mount(t, map[string]func(map[string]any) any{"GetMailboxMetadata": answer(c.front, c.archive)})
		if got, err := s.FrontPrefs(ctxSession); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v %v : %+v %v", c.front, c.archive, got, err)
		}
	}
	s, _ := mount(t, map[string]func(map[string]any) any{"GetMailboxMetadata": func(b map[string]any) any {
		if b["meta"].(map[string]any)["section"] == "zwc:archiveZimlet" {
			return newFault("service.FAILURE")
		}
		return map[string]any{}
	}})
	if _, err := s.FrontPrefs(ctxSession); err == nil {
		t.Error("une panne de la section d'archivage se dit")
	}
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyMailboxMetadata": fixed(map[string]any{})})
	for _, c := range []struct {
		folder  string
		archive bool
		want    []string
	}{
		{"257", true, []string{`{"_attrs":{"archivedFolder":"257"},"section":"zwc:archiveZimlet"}`, `{"_attrs":{"boutonEnvoi":"archiver"},"section":"zwc:zcsng-front"}`}},
		{"", false, []string{`{"_attrs":{"archivedFolder":"-1"},"section":"zwc:archiveZimlet"}`, `{"_attrs":{"boutonEnvoi":"envoyer"},"section":"zwc:zcsng-front"}`}},
	} {
		before := len(f.names())
		if err := s.WriteArchiving(ctxSession, c.folder, c.archive); err != nil {
			t.Fatal(err)
		}
		var got []string
		f.mu.Lock()
		made := slices.Clone(f.queries[before:])
		f.mu.Unlock()
		for _, n := range made {
			got = append(got, mustJSON(t, n.Body["meta"]))
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("écrit : %q", got)
		}
	}
	before := len(f.names())
	for _, bad := range []string{"abc", "7b9f2f7b-69bf-4b03-8744-3d6df5e84e26:2", "-1"} {
		if s.WriteArchiving(ctxSession, bad, false) == nil {
			t.Errorf("%q écrit", bad)
		}
	}
	if len(f.names()) != before {
		t.Error("un dossier inconnu ne part pas")
	}
}

// Chosen, the archive folder files what « Archiver » archives, and takes Archives' icon in its place
// in the column, its subfolders with it; Archives is then a folder like the others. Chosen in the
// trash, or gone, Archives serves.
func TestChosenArchiveFolder(t *testing.T) {
	tree := map[string]any{"folder": []any{map[string]any{"id": "1", "name": "USER_ROOT", "folder": []any{
		map[string]any{"id": "2", "name": "Inbox", "view": "message"},
		map[string]any{"id": "3", "name": "Trash", "view": "message", "folder": []any{map[string]any{"id": "280", "name": "Jeté", "view": "message"}}},
		map[string]any{"id": "300", "name": "Archives", "view": "message"},
		map[string]any{"id": "257", "name": "Projets", "view": "message", "folder": []any{map[string]any{"id": "258", "name": "Anciens", "view": "message"}}},
	}}}}
	s, f := mount(t, map[string]func(map[string]any) any{"GetFolder": fixed(tree), "GetTag": fixed(map[string]any{}), "ConvAction": fixed(map[string]any{})})
	icons := func(ctx context.Context) map[string]string {
		l, err := s.Folders(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, d := range l {
			if d.ID == "300" || d.ID == "257" || d.ID == "258" || d.ID == "archive" {
				out[d.ID] = d.Icon
			}
		}
		return out
	}
	archivedTo := func(ctx context.Context) string {
		if err := s.Act(ctx, "-12", mail.Archive, ""); err != nil {
			t.Fatal(err)
		}
		a, _ := f.last("ConvAction").Body["action"].(map[string]any)
		return a["l"].(string)
	}
	for _, c := range []struct {
		chosen string
		icons  map[string]string
		to     string
	}{
		{"", map[string]string{"300": "archive", "257": "folder", "258": "folder"}, "300"},
		{"257", map[string]string{"300": "folder", "257": "archive", "258": "folder"}, "257"},
		{"258", map[string]string{"300": "folder", "257": "folder", "258": "archive"}, "258"},
		{"280", map[string]string{"300": "archive", "257": "folder", "258": "folder"}, "300"},
		{"999", map[string]string{"300": "archive", "257": "folder", "258": "folder"}, "300"},
		{"2", map[string]string{"300": "archive", "257": "folder", "258": "folder"}, "300"},
	} {
		ctx := mail.WithArchiveFolder(ctxSession, c.chosen)
		if got := icons(ctx); !maps.Equal(got, c.icons) {
			t.Errorf("choisi %q : %v, attendu %v", c.chosen, got, c.icons)
		}
		if got := archivedTo(ctx); got != c.to {
			t.Errorf("choisi %q : archivé dans %s, attendu %s", c.chosen, got, c.to)
		}
	}
}

// The folders folded are written whole, alone in the section; none empties the key (the server then
// takes it away). An identifier that names no folder, or too many of them, writes nothing.
func TestWriteFolded(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyMailboxMetadata": fixed(map[string]any{})})
	if err := s.WriteFolded(ctxSession, []string{"257", "b2a1c3d4-0000-4000-8000-00000000abcd:300"}); err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(t, f.last("ModifyMailboxMetadata").Body["meta"]); got != `{"_attrs":{"dossiersReplies":"257,b2a1c3d4-0000-4000-8000-00000000abcd:300"},"section":"zwc:zcsng-front"}` {
		t.Errorf("écrit %s", got)
	}
	if err := s.WriteFolded(ctxSession, nil); err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(t, f.last("ModifyMailboxMetadata").Body["meta"]); got != `{"_attrs":{"dossiersReplies":""},"section":"zwc:zcsng-front"}` {
		t.Errorf("aucun : %s", got)
	}
	calls := len(f.queries)
	many := make([]string, mail.MaxFolded+1)
	for i := range many {
		many[i] = strconv.Itoa(300 + i)
	}
	if s.WriteFolded(ctxSession, []string{"257", "x,300"}) == nil || s.WriteFolded(ctxSession, many) == nil || len(f.queries) != calls {
		t.Errorf("écrit malgré tout : %d appels", len(f.queries)-calls)
	}
}

// The small calendar's choice is written alone, as the others.
func TestWriteMiniCalendar(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyMailboxMetadata": fixed(map[string]any{})})
	for on, want := range map[bool]string{true: `{"_attrs":{"miniCalendrier":"oui"},"section":"zwc:zcsng-front"}`, false: `{"_attrs":{"miniCalendrier":"non"},"section":"zwc:zcsng-front"}`} {
		if err := s.WriteMiniCalendar(ctxSession, on); err != nil {
			t.Fatal(err)
		}
		if got := mustJSON(t, f.last("ModifyMailboxMetadata").Body["meta"]); got != want {
			t.Errorf("%v : écrit %s", on, got)
		}
	}
}

// The shortcuts of a single key are written alone, on by default.
func TestWriteKeys(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyMailboxMetadata": fixed(map[string]any{})})
	for off, want := range map[bool]string{true: `{"_attrs":{"touches":"off"},"section":"zwc:zcsng-front"}`, false: `{"_attrs":{"touches":"on"},"section":"zwc:zcsng-front"}`} {
		if err := s.WriteKeys(ctxSession, off); err != nil {
			t.Fatal(err)
		}
		if got := mustJSON(t, f.last("ModifyMailboxMetadata").Body["meta"]); got != want {
			t.Errorf("%v : écrit %s", off, got)
		}
	}
}

// The accent color is written alone; blue, the default, is written « bleu », never empty; a color that is none is refused.
func TestWriteColor(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyMailboxMetadata": fixed(map[string]any{})})
	for color, want := range map[string]string{"vert": `{"_attrs":{"couleur":"vert"},"section":"zwc:zcsng-front"}`, "": `{"_attrs":{"couleur":"bleu"},"section":"zwc:zcsng-front"}`} {
		if err := s.WriteColor(ctxSession, color); err != nil {
			t.Fatal(err)
		}
		if got := mustJSON(t, f.last("ModifyMailboxMetadata").Body["meta"]); got != want {
			t.Errorf("%q : écrit %s", color, got)
		}
	}
	calls := len(f.queries)
	if s.WriteColor(ctxSession, "mauve") == nil || len(f.queries) != calls {
		t.Errorf("écrit malgré tout : %d appels", len(f.queries)-calls)
	}
}
