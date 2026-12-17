// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// A public access is granted read only, with no one named; its end, when the server set one, is
// read back with the folder's grants.
func TestSharePublic(t *testing.T) {
	s, z := mount(t, map[string]func(map[string]any) any{
		"FolderAction": fixed(map[string]any{}),
		"GetFolder": fixed(map[string]any{"folder": []any{map[string]any{"id": "258", "acl": map[string]any{"grant": []any{
			map[string]any{"gt": "pub", "zid": "99999999-9999-9999-9999-999999999999", "perm": "r", "expiry": "1796860800000"},
			map[string]any{"gt": "usr", "zid": "z1", "d": "julien.roux@exemple.fr", "perm": "rwidx"}}}}}}),
	})
	if err := s.SharePublic(ctxSession, "258"); err != nil {
		t.Fatal(err)
	}
	a := z.last("FolderAction").Body["action"].(map[string]any)
	g := a["grant"].(map[string]any)
	if a["id"] != "258" || a["op"] != "grant" || g["gt"] != "pub" || g["perm"] != "r" || len(g) != 2 {
		t.Errorf("accord : %v", a)
	}
	l, err := s.Access(ctxSession, "258")
	if err != nil || len(l) != 2 {
		t.Fatalf("%+v %v", l, err)
	}
	if l[0].Type != mail.GranteePublic || l[0].Label(i18n.Choose("fr")) != "Public" || !l[0].Expires.Equal(time.UnixMilli(1796860800000)) || !l[1].Expires.IsZero() {
		t.Errorf("accès : %+v", l)
	}
}

// The account's sharing settings, as GetInfo gives them; absent, they are refused.
func TestSharingSettings(t *testing.T) {
	for attrs, want := range map[string][2]bool{"TRUE,FALSE": {true, false}, "FALSE,TRUE": {false, true}, ",": {false, false}, "true,TRUE": {true, true}} {
		public, external, _ := strings.Cut(attrs, ",")
		v := map[string]any{}
		if public != "" {
			v["zimbraPublicSharingEnabled"] = public
		}
		if external != "" {
			v["zimbraExternalSharingEnabled"] = external
		}
		s, _ := mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(map[string]any{"attrs": map[string]any{"_attrs": v}})})
		i, err := s.Info(ctxSession)
		if err != nil || i.PublicSharing != want[0] || i.ExternalSharing != want[1] {
			t.Errorf("%s : %v %v %v", attrs, i.PublicSharing, i.ExternalSharing, err)
		}
	}
}

// A folder's address: the account's followed by its path, escaped, without a final slash.
func TestPublicLink(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{
		"GetFolder": fixed(map[string]any{"folder": []any{map[string]any{"id": "258", "absFolderPath": "/Équipe projet"}}}),
		"GetInfo":   fixed(map[string]any{"rest": "https://zimbra.exemple.fr/home/a@exemple.fr/"}),
	})
	if link, err := s.PublicLink(ctxSession, "258"); err != nil || link != "https://zimbra.exemple.fr/home/a@exemple.fr/%C3%89quipe%20projet" {
		t.Errorf("%q %v", link, err)
	}
}

// The public and all authenticated users get the identifiers Classic sends to take them back,
// whatever zid the server's answer gives, or none; a person keeps hers.
func TestAccessKnownGrantees(t *testing.T) {
	s, z := mount(t, map[string]func(map[string]any) any{
		"FolderAction": fixed(map[string]any{}),
		"GetFolder": fixed(map[string]any{"folder": []any{map[string]any{"id": "10", "acl": map[string]any{"grant": []any{
			map[string]any{"gt": "pub", "perm": "r"}, map[string]any{"gt": "all", "zid": "autre", "perm": "r"},
			map[string]any{"gt": "usr", "zid": "z1", "d": "julien.roux@exemple.fr", "perm": "r"}}}}}}),
	})
	l, err := s.Access(ctxSession, "10")
	if err != nil || len(l) != 3 || l[0].ID != zidPublic || l[1].ID != zidAll || l[2].ID != "z1" || l[0].Label(i18n.Choose("fr")) != "Public" {
		t.Fatalf("%+v %v", l, err)
	}
	if err := s.RemoveAccess(ctxSession, "10", l[0].ID); err != nil {
		t.Fatal(err)
	}
	if a := z.last("FolderAction").Body["action"].(map[string]any); a["op"] != "!grant" || a["id"] != "10" || a["zid"] != "99999999-9999-9999-9999-999999999999" {
		t.Errorf("retrait : %v", a)
	}
}
