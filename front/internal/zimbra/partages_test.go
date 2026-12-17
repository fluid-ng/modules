// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func notice(root, action, zid, rid string) string {
	return `<` + root + ` action="` + action + `" version="0.2" xmlns="urn:zimbraShare">` +
		`<grantee id="moi" email="moi@exemple.test" name="Moi"/><grantor id="` + zid + `" email="a@exemple.test" name="Anne"/>` +
		`<link view="appointment" perm="r" name="Calendar" id="` + rid + `"/></` + root + `>`
}

func TestShareAnnouncement(t *testing.T) {
	sharePage := fixed(map[string]any{"share": []any{map[string]any{"ownerId": "z1", "ownerEmail": "a@exemple.test", "ownerName": "Anne",
		"folderId": "10", "folderPath": "/Calendar", "view": "appointment", "rights": "r"}}})
	type part = map[string]any
	for _, c := range []struct {
		name    string
		folder  string
		shr     any
		found   bool
		request bool // the server is queried
		refused bool
	}{
		{name: "avis", folder: "2", shr: []any{part{"content": notice("share", "new", "z1", "10")}}, found: true, request: true},
		{name: "droits modifiés", folder: "2", shr: []any{part{"content": notice("share", "edit", "z1", "10")}}, found: true, request: true},
		{name: "objet seul", folder: "2", shr: part{"content": notice("share", "new", "z1", "10")}, found: true, request: true},
		{name: "dans un sous-dossier", folder: "257", shr: []any{part{"content": notice("share", "new", "z1", "10")}}, found: true, request: true},
		{name: "autre dossier", folder: "2", shr: []any{part{"content": notice("share", "new", "z1", "99")}}, request: true},
		{name: "retiré", folder: "2", shr: []any{part{"content": notice("revoke", "", "z1", "10")}}},
		{name: "corbeille", folder: "3", shr: []any{part{"content": notice("share", "new", "z1", "10")}}},
		{name: "envoyés", folder: "5", shr: []any{part{"content": notice("share", "new", "z1", "10")}}},
		{name: "XML cassé", folder: "2", shr: []any{part{"content": "<share action="}}},
		{name: "forme inattendue", folder: "2", shr: 12},
		{name: "serveur en erreur", folder: "2", shr: []any{part{"content": notice("share", "new", "z1", "10")}}, request: true, refused: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			info := sharePage
			if c.refused {
				info = fixed(newFault("service.INVALID_REQUEST"))
			}
			s, f := mount(t, map[string]func(map[string]any) any{
				"GetMsg":       fixed(map[string]any{"m": []any{part{"id": "7", "l": c.folder, "shr": c.shr, "mp": []any{part{"ct": "text/plain", "body": true, "content": "Partage"}}}}}),
				"GetShareInfo": info,
				"GetFolder":    fixed(map[string]any{"folder": []any{part{"id": "1"}}}),
			})
			m, err := s.Message(ctxSession, "7")
			if err != nil {
				t.Fatalf("un avis ne doit jamais empêcher de lire le mail : %v", err)
			}
			if (m.Share != nil) != c.found {
				t.Fatalf("partage : %+v", m.Share)
			}
			if c.found && (m.Share.IDOwner != "z1" || m.Share.IDFolder != "10") {
				t.Errorf("%+v", m.Share)
			}
			f.mu.Lock()
			requests := slices.IndexFunc(f.queries, func(r query) bool { return r.Name == "GetShareInfo" }) >= 0
			f.mu.Unlock()
			if requests != c.request {
				t.Fatalf("GetShareInfo demandé : %v", requests)
			}
			if requests {
				o := f.last("GetShareInfo").Body["owner"].(map[string]any)
				if o["by"] != "id" || o["_content"] != "z1" {
					t.Errorf("propriétaire : %v", o)
				}
			}
		})
	}
}

func TestMountCalendarTicked(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"CreateMountpoint": fixed(map[string]any{})})
	if err := s.Mount(ctxSession, mail.ShareReceived{NameOwner: "Anne", IDOwner: "z1", IDFolder: "10", Path: "/Calendar", View: "appointment"}); err != nil {
		t.Fatal(err)
	}
	if l := f.last("CreateMountpoint").Body["link"].(map[string]any); l["f"] != "#" || l["zid"] != "z1" || l["rid"] != "10" || l["name"] != "Calendar (Anne)" {
		t.Errorf("%v", l)
	}
	if err := s.Mount(ctxSession, mail.ShareReceived{IDOwner: "z1", IDFolder: "2", Path: "/Inbox", View: "message", NameOwner: "Anne"}); err != nil {
		t.Fatal(err)
	}
	if l := f.last("CreateMountpoint").Body["link"].(map[string]any); l["f"] != nil {
		t.Errorf("un dossier de courrier n'a pas à être coché : %v", l)
	}
}
