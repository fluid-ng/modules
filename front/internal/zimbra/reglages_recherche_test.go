// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func TestSearchPrefs(t *testing.T) {
	features := map[string]any{"attrs": map[string]any{"_attrs": map[string]any{"zimbraFeatureAntispamEnabled": "TRUE", "zimbraFeatureSharingEnabled": "TRUE"}}}
	yes := map[bool]string{true: "TRUE", false: "FALSE"}
	for _, c := range []mail.SearchPrefs{{Junk: true}, {Trash: true}, {Shared: true}} {
		s, f := mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(features), "GetPrefs": fixed(map[string]any{"_attrs": map[string]any{
			"zimbraPrefIncludeSpamInSearch": yes[c.Junk], "zimbraPrefIncludeTrashInSearch": yes[c.Trash], "zimbraPrefIncludeSharedItemsInSearch": yes[c.Shared]}})})
		c.JunkOffered, c.SharedOffered = true, true
		if p, err := s.SearchPrefs(ctxSession); err != nil || p != c {
			t.Errorf("%+v : %v %+v", c, err, p)
		}
		var names []any
		for _, n := range f.last("GetPrefs").Body["pref"].([]any) {
			names = append(names, n.(map[string]any)["name"])
		}
		if !slices.Equal(names, []any{"zimbraPrefIncludeSpamInSearch", "zimbraPrefIncludeTrashInSearch", "zimbraPrefIncludeSharedItemsInSearch"}) {
			t.Errorf("%v", names)
		}
	}
	// Unset, Classic's defaults (ZmSettings.js): off, the antispam and sharing offered.
	for _, c := range []struct {
		attrs        map[string]any
		junk, shared bool
	}{
		{map[string]any{}, true, true},
		{map[string]any{"zimbraFeatureAntispamEnabled": "FALSE"}, false, true},
		{map[string]any{"zimbraFeatureSharingEnabled": "FALSE"}, true, false},
	} {
		s, _ := mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(map[string]any{"attrs": map[string]any{"_attrs": c.attrs}}),
			"GetPrefs": fixed(map[string]any{"_attrs": map[string]any{}})})
		if p, err := s.SearchPrefs(ctxSession); err != nil || p.Junk || p.Trash || p.Shared || p.JunkOffered != c.junk || p.SharedOffered != c.shared {
			t.Errorf("%v : %v %+v", c.attrs, err, p)
		}
	}
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyPrefs": fixed(map[string]any{})})
	for _, c := range []struct {
		p    mail.SearchPrefs
		want map[string]any
	}{
		{mail.SearchPrefs{Junk: true, JunkOffered: true, Shared: true, SharedOffered: true},
			map[string]any{"zimbraPrefIncludeSpamInSearch": "TRUE", "zimbraPrefIncludeTrashInSearch": "FALSE", "zimbraPrefIncludeSharedItemsInSearch": "TRUE"}},
		{mail.SearchPrefs{Junk: true, Trash: true, Shared: true, SharedOffered: true},
			map[string]any{"zimbraPrefIncludeTrashInSearch": "TRUE", "zimbraPrefIncludeSharedItemsInSearch": "TRUE"}},
		{mail.SearchPrefs{Junk: true, JunkOffered: true, Shared: true},
			map[string]any{"zimbraPrefIncludeSpamInSearch": "TRUE", "zimbraPrefIncludeTrashInSearch": "FALSE"}},
	} {
		if err := s.WriteSearchPrefs(ctxSession, c.p); err != nil {
			t.Fatal(err)
		}
		a := f.last("ModifyPrefs").Body["_attrs"].(map[string]any)
		if len(a) != len(c.want) {
			t.Errorf("%+v : %v", c.p, a)
		}
		for k, v := range c.want {
			if a[k] != v {
				t.Errorf("%+v : %v", c.p, a)
			}
		}
	}
}

// The shared folders in a search of the account, as Classic adds them: each mail folder of the
// shares mounted, then the account's own; kept a minute per session.
func TestSearchSharedHint(t *testing.T) {
	tree := map[string]any{"folder": []any{map[string]any{"id": "1", "name": "USER_ROOT",
		"folder": []any{map[string]any{"id": "2", "name": "Inbox"}},
		"link": []any{
			map[string]any{"id": "300", "name": "Boîte d'Anne", "owner": "anne@exemple.test", "zid": "z1", "rid": 1, "perm": "r", "view": "message",
				"folder": []any{map[string]any{"id": "z1:258", "name": "Projets"}}},
			map[string]any{"id": "301", "name": "Agenda", "owner": "b@exemple.test", "view": "appointment"},
			map[string]any{"id": "302", "name": "Parti", "owner": "c@exemple.test", "broken": true},
		}}}}
	shared := "TRUE"
	prefs := func(map[string]any) any {
		return map[string]any{"_attrs": map[string]any{"zimbraPrefIncludeSharedItemsInSearch": shared}}
	}
	missing := 0
	search := func(map[string]any) any {
		if missing > 0 {
			missing--
			return newFault("mail.NO_SUCH_FOLDER")
		}
		return map[string]any{}
	}
	sharing := "TRUE"
	info := func(map[string]any) any {
		return map[string]any{"attrs": map[string]any{"_attrs": map[string]any{"zimbraFeatureSharingEnabled": sharing}}}
	}
	s, f := mount(t, map[string]func(map[string]any) any{"GetTag": fixed(tags), "GetPrefs": prefs, "GetFolder": fixed(tree), "Search": search,
		"ModifyPrefs": fixed(map[string]any{}), "GetInfo": info, "CreateMountpoint": fixed(map[string]any{})})
	count := func(name string) int {
		n := 0
		for _, m := range f.names() {
			if m == name {
				n++
			}
		}
		return n
	}
	hinted := "(" + translate("facture") + `) (inid:300 OR inid:"z1:258" OR is:local)`
	if _, err := s.Search(ctxSession, "facture", 10); err != nil {
		t.Fatal(err)
	}
	if q := f.last("Search").Body["query"]; q != hinted {
		t.Errorf("partagés : %v", q)
	}
	if _, err := s.Search(ctxSession, "facture", 10); err != nil || count("GetPrefs") != 1 {
		t.Errorf("gardé une minute : %v, %d GetPrefs", err, count("GetPrefs"))
	}
	// A share mounted by the front: asked again at once.
	if err := s.Mount(ctxSession, mail.ShareReceived{IDOwner: "z2", IDFolder: "2", View: "message", NameOwner: "Bruno"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Search(ctxSession, "facture", 10); err != nil || count("GetPrefs") != 2 {
		t.Errorf("partage ajouté : %v, %d GetPrefs", err, count("GetPrefs"))
	}
	// Written by the front: asked again at once.
	shared = "FALSE"
	if err := s.WriteSearchPrefs(ctxSession, mail.SearchPrefs{}); err != nil {
		t.Fatal(err)
	}
	folders := count("GetFolder")
	if _, err := s.Search(ctxSession, "facture", 10); err != nil {
		t.Fatal(err)
	}
	if q := f.last("Search").Body["query"]; q != translate("facture") || count("GetPrefs") != 3 || count("GetFolder") != folders {
		t.Errorf("sans les partagés : %v, %d GetPrefs, %d GetFolder", q, count("GetPrefs"), count("GetFolder")-folders)
	}
	// A share removed within the minute: once more, with the folders as they are now.
	shared = "TRUE"
	s.shared.forget(mail.Token(ctxSession))
	if _, err := s.Search(ctxSession, "facture", 10); err != nil {
		t.Fatal(err)
	}
	missing = 1
	before := count("GetPrefs")
	if _, err := s.Search(ctxSession, "facture", 10); err != nil || count("GetPrefs") != before+1 {
		t.Errorf("dossier disparu : %v, %d GetPrefs", err, count("GetPrefs")-before)
	}
	missing = 2
	if _, err := s.Search(ctxSession, "facture", 10); err == nil {
		t.Error("deux refus : l'erreur, sans boucle")
	}
	// Sharing taken out of the class of service: as Classic, no shared folders.
	sharing = "FALSE"
	s.shared.forget(mail.Token(ctxSession))
	if _, err := s.Search(ctxSession, "facture", 10); err != nil || f.last("Search").Body["query"] != translate("facture") {
		t.Errorf("partage retiré : %v %v", err, f.last("Search").Body["query"])
	}
	// Asked for, but no mail share mounted: nothing added.
	sharing = "TRUE"
	s, f = mount(t, map[string]func(map[string]any) any{"GetTag": fixed(tags), "GetPrefs": prefs, "Search": fixed(map[string]any{}), "GetInfo": info,
		"GetFolder": fixed(map[string]any{"folder": []any{map[string]any{"id": "1", "name": "USER_ROOT"}}})})
	if _, err := s.Search(ctxSession, "facture", 10); err != nil || f.last("Search").Body["query"] != translate("facture") {
		t.Errorf("aucun partage : %v %v", err, f.last("Search").Body["query"])
	}
}
