// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The link of a file: the account's REST address and the folder's path, escaped as the server
// escapes them; a mounted share's own address; nothing when the server gives neither.
func TestFileLink(t *testing.T) {
	f := mail.File{ID: "300", FolderID: "290", Name: "Compte rendu #1.pdf"}
	s, z := mount(t, map[string]func(map[string]any) any{
		"GetFolder": fixed(map[string]any{"folder": []any{map[string]any{"id": "290", "absFolderPath": "/Briefcase/Projets été"}}}),
		"GetInfo":   fixed(map[string]any{"rest": "https://zimbra.exemple.fr/home/a@exemple.fr", "name": "a@exemple.fr"}),
	})
	link, err := s.FileLink(ctxSession, f)
	if err != nil || link != "https://zimbra.exemple.fr/home/a@exemple.fr/Briefcase/Projets%20%C3%A9t%C3%A9/Compte%20rendu%20%231.pdf" {
		t.Errorf("%q %v", link, err)
	}
	if q := z.last("GetFolder").Body; q["folder"].(map[string]any)["l"] != "290" || q["depth"] != float64(0) {
		t.Errorf("dossier : %v", q)
	}
	if q := z.last("GetInfo").Body; q["sections"] != "mbox" || q["_jsns"] != "urn:zimbraAccount" {
		t.Errorf("compte : %v", q)
	}
	// A mounted share: the owner's address the server writes on it, without its final slash.
	z.responses["GetFolder"] = fixed(map[string]any{"link": []any{map[string]any{"id": "290", "rest": "https://zimbra.exemple.fr/home/b@exemple.fr/Partag%C3%A9/"}}})
	if link, err = s.FileLink(ctxSession, f); err != nil || link != "https://zimbra.exemple.fr/home/b@exemple.fr/Partag%C3%A9/Compte%20rendu%20%231.pdf" {
		t.Errorf("partage : %q %v", link, err)
	}
	z.responses["GetFolder"] = fixed(map[string]any{"folder": []any{map[string]any{"id": "290", "rest": "https://zimbra.exemple.fr/home/b@exemple.fr/Dossier", "absFolderPath": "/Ailleurs"}}})
	if link, _ = s.FileLink(ctxSession, f); link != "https://zimbra.exemple.fr/home/b@exemple.fr/Dossier/Compte%20rendu%20%231.pdf" {
		t.Errorf("adresse du dossier : %q", link)
	}
	for name, c := range map[string]struct{ folder, info any }{
		"sans chemin":       {map[string]any{"folder": []any{map[string]any{"id": "290"}}}, map[string]any{"rest": "https://zimbra.exemple.fr/home/a@exemple.fr"}},
		"sans dossier":      {map[string]any{}, map[string]any{"rest": "https://zimbra.exemple.fr/home/a@exemple.fr"}},
		"sans adresse REST": {map[string]any{"folder": []any{map[string]any{"id": "290", "absFolderPath": "/Briefcase"}}}, map[string]any{"name": "a@exemple.fr"}},
	} {
		z.responses["GetFolder"], z.responses["GetInfo"] = fixed(c.folder), fixed(c.info)
		if _, err := s.FileLink(ctxSession, f); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("%s : %v", name, err)
		}
	}
	z.responses["GetFolder"] = fixed(map[string]any{"folder": []any{map[string]any{"id": "290", "absFolderPath": "/Briefcase"}}})
	z.responses["GetInfo"] = fixed(newFault("service.FAILURE"))
	if _, err := s.FileLink(ctxSession, f); err == nil || errors.Is(err, mail.ErrNotFound) {
		t.Errorf("refus de GetInfo : %v", err)
	}
	z.responses["GetFolder"] = fixed(newFault("service.FAILURE"))
	if _, err := s.FileLink(ctxSession, f); err == nil || errors.Is(err, mail.ErrNotFound) {
		t.Errorf("refus de GetFolder : %v", err)
	}
}

// A file of a share mounted here: its folder is the owner's, whose number names another folder
// here (16 is also this account's Briefcase). The link is the share's, or there is none.
func TestFileLinkOfAMountedShare(t *testing.T) {
	asked := []string{}
	s, z := mount(t, map[string]func(map[string]any) any{
		"GetItem": fixed(map[string]any{"doc": []any{map[string]any{"id": "b-zid:500", "l": "b-zid:16", "name": "Note.pdf"}}}),
		"GetFolder": func(q map[string]any) any {
			if q["view"] == "document" {
				asked = append(asked, "arbre")
				return map[string]any{"folder": []any{map[string]any{"id": "1", "folder": []any{
					map[string]any{"id": "16", "name": "Briefcase", "view": "document"},
				}, "link": []any{
					map[string]any{"id": "300", "name": "Partage RH", "view": "document", "zid": "b-zid", "rid": 16, "owner": "b@exemple.fr"},
				}}}}
			}
			l := q["folder"].(map[string]any)["l"].(string)
			asked = append(asked, l)
			if l == "300" {
				return map[string]any{"link": []any{map[string]any{"id": "300", "rest": "https://zimbra.exemple.fr/home/b@exemple.fr/Briefcase/RH"}}}
			}
			return map[string]any{"folder": []any{map[string]any{"id": l, "absFolderPath": "/Briefcase"}}}
		},
		"GetInfo": fixed(map[string]any{"rest": "https://zimbra.exemple.fr/home/a@exemple.fr"}),
	})
	f, err := s.File(ctxSession, "b-zid:500")
	if err != nil || f.Remote != "b-zid:16" || f.FolderID != "16" {
		t.Fatalf("%+v %v", f, err)
	}
	link, err := s.FileLink(ctxSession, *f)
	if err != nil || link != "https://zimbra.exemple.fr/home/b@exemple.fr/Briefcase/RH/Note.pdf" {
		t.Errorf("%q %v", link, err)
	}
	z.mu.Lock()
	info := slices.ContainsFunc(z.queries, func(q query) bool { return q.Name == "GetInfo" })
	z.mu.Unlock()
	if strings.Join(asked, " ") != "arbre 300" || info {
		t.Errorf("asked: %v, GetInfo %v", asked, info)
	}
	f.Remote = "c-zid:9" // no share mounted here holds it
	if _, err := s.FileLink(ctxSession, *f); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("unmounted: %v", err)
	}
	z.responses["GetItem"] = fixed(map[string]any{"doc": []any{map[string]any{"id": "501", "l": "16", "name": "Moi.pdf"}}})
	if f, _ := s.File(ctxSession, "501"); f.Remote != "" {
		t.Errorf("own file: %+v", f)
	}
}
