// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

func TestFoldersFiles(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetFolder": fixed(map[string]any{"folder": []any{map[string]any{"id": "1", "folder": []any{
		map[string]any{"id": "16", "name": "Briefcase", "view": "document", "folder": []any{map[string]any{"id": "300", "name": "Contrats", "view": "document", "color": 9}}},
		map[string]any{"id": "3", "name": "Trash", "folder": []any{map[string]any{"id": "301", "name": "Vieux", "view": "document"}}},
		map[string]any{"id": "2", "name": "Inbox", "view": "message"},
	}, "link": []any{map[string]any{"id": "302", "name": "Équipe", "view": "document", "owner": "a@exemple.test", "zid": "z1", "rid": 12, "perm": "r", "color": 4}}}}})})
	l, err := s.FoldersFiles(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	if l[0].Color != "" || l[1].Color != "orange" || l[2].Color != "violet" {
		t.Errorf("couleurs : %+v", l)
	}
	var names []string
	for _, f := range l {
		names = append(names, f.ID)
	}
	if len(l) != 5 || l[0].ID != "16" || l[0].Icon != "fichiers" || l[1].ID != "300" || l[1].Depth != 1 || !l[2].Share || l[3].ID != "3" || !l[4].Trash {
		t.Errorf("%v : %+v", names, l)
	}
}

// Each level of Fichiers says its depth: Devis 1, 2026 below it 2, Archives 3. The fake trees of the
// web tests (filesTree) take these depths.
func TestFoldersFilesDepth(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetFolder": fixed(map[string]any{"folder": []any{map[string]any{"id": "1", "folder": []any{
		map[string]any{"id": "16", "name": "Briefcase", "view": "document", "folder": []any{
			map[string]any{"id": "300", "name": "Devis", "view": "document", "folder": []any{
				map[string]any{"id": "301", "name": "2026", "view": "document", "folder": []any{
					map[string]any{"id": "302", "name": "Archives", "view": "document"}}}}},
			map[string]any{"id": "303", "name": "Plans", "view": "document"}}},
		map[string]any{"id": "304", "name": "Projets", "view": "document", "folder": []any{map[string]any{"id": "305", "name": "Lot 1", "view": "document"}}},
	}}}})})
	l, err := s.FoldersFiles(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	depths := map[string]int{}
	for _, f := range l {
		depths[f.ID] = f.Depth
	}
	want := map[string]int{"16": 0, "300": 1, "301": 2, "302": 3, "303": 1, "304": 0, "305": 1}
	for id, d := range want {
		if depths[id] != d {
			t.Errorf("%s : profondeur %d, %d attendue (%v)", id, depths[id], d, depths)
		}
	}
}

// « Files shared with me » under its French name, sorted by it; Fichiers and its subfolders first,
// whatever their server name sorts after.
func TestFoldersFilesSharedWithMe(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetFolder": fixed(map[string]any{"folder": []any{map[string]any{"id": "1", "folder": []any{
		map[string]any{"id": "310", "name": "Gestion", "view": "document"},
		map[string]any{"id": "20", "name": "Files shared with me", "view": "document"},
		map[string]any{"id": "16", "name": "Briefcase", "view": "document", "folder": []any{map[string]any{"id": "300", "name": "Devis", "view": "document"}}},
		map[string]any{"id": "311", "name": "Archives", "view": "document"},
		map[string]any{"id": "312", "name": "Fichiers zip", "view": "document"},
	}}}})})
	l, err := s.FoldersFiles(i18n.With(ctxSession, i18n.Choose("fr")))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, f := range l {
		ids = append(ids, f.ID)
	}
	if strings.Join(ids, " ") != "16 300 311 20 312 310 3" {
		t.Errorf("ordre : %v", ids)
	}
	if f := l[3]; f.Name != "Fichiers partagés avec moi" || f.Short != f.Name || f.Icon != "user" || f.Depth != 0 || f.View != "document" {
		t.Errorf("dossier du serveur : %+v", f)
	}
}

func TestFolderSiblingsAreSorted(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetFolder": fixed(map[string]any{"folder": []any{map[string]any{"id": "1", "folder": []any{
		map[string]any{"id": "16", "name": "Briefcase", "view": "document", "folder": []any{
			map[string]any{"id": "301", "name": "Zèbre", "view": "document"},
			map[string]any{"id": "302", "name": "écoles", "view": "document"},
			map[string]any{"id": "303", "name": "Budget", "view": "document"},
		}}}}}})})
	l, err := s.FoldersFiles(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) < 4 || l[1].ID != "303" || l[2].ID != "302" || l[3].ID != "301" {
		t.Errorf("%+v", l)
	}
}

func TestListFiles(t *testing.T) {
	d := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC).UnixMilli()
	s, f := mount(t, map[string]func(map[string]any) any{"Search": fixed(map[string]any{"more": true, "doc": []any{
		map[string]any{"id": "500", "uuid": "u500", "l": "z1:16", "name": "Budget.xlsx", "ct": "application/vnd.ms-excel", "s": 2048, "d": d, "cd": d - 1000, "ver": 3, "cr": "a@exemple.test", "leb": "b@exemple.test", "loe": "c@exemple.test"},
	}})})
	l, rest, err := s.ListFiles(ctxSession, "16", mail.SortSize, 200, 50)
	if err != nil || !rest || len(l) != 1 {
		t.Fatalf("%v %v %+v", err, rest, l)
	}
	x := l[0]
	if x.ID != "500" || x.UUID != "u500" || x.FolderID != "16" || x.Size != 2048 || x.Version != 3 || x.Author != "a@exemple.test" || x.Editor != "b@exemple.test" || x.Lock != "c@exemple.test" || x.Modified.UnixMilli() != d {
		t.Errorf("%+v", x)
	}
	c := f.last("Search").Body
	if c["types"] != "document" || c["query"] != `inid:"16"` || c["sortBy"] != "sizeDesc" || c["offset"] != float64(200) || c["limit"] != float64(50) {
		t.Errorf("%v", c)
	}
}

// editorJSP is store/WebRoot/document/editor.jsp once rendered, shortened.
const editorJSP = `<!DOCTYPE html>
<html>
    <head>
        <title>Note.docx</title>
        <script type="text/javascript" src="https://zimbra.exemple.test/zdocument/abc/web-apps/apps/api/documents/api.js"></script>
        <script type="text/javascript" language="javascript">
        var docEditor;
        var onAppReady = function () {
            innerAlert("Document editor ready");
        };
        var config = {"document":{"title":"a } ; b","key":"k1"},"token":"signed"};
        config.width = "100%";
        config.height = "100%";
        </script>
    </head>
</html>`

func TestParseEditorPage(t *testing.T) {
	p, err := parseEditorPage([]byte(editorJSP), "https://zimbra.exemple.test")
	if err != nil {
		t.Fatal(err)
	}
	if p.ScriptURL != "https://zimbra.exemple.test/zdocument/abc/web-apps/apps/api/documents/api.js" {
		t.Errorf("%q", p.ScriptURL)
	}
	if string(p.Config) != `{"document":{"title":"a } ; b","key":"k1"},"token":"signed"}` {
		t.Errorf("%s", p.Config)
	}
	relative := strings.Replace(editorJSP, "https://zimbra.exemple.test/zdocument", "/zdocument", 1)
	if p, err = parseEditorPage([]byte(relative), "https://zimbra.exemple.test"); err != nil || !strings.HasPrefix(p.ScriptURL, "https://zimbra.exemple.test/zdocument/") {
		t.Errorf("a relative script resolves on the server: %v %+v", err, p)
	}
	for name, page := range map[string]string{
		"not the page": "<html></html>",
		"broken json":  strings.Replace(editorJSP, `"token":"signed"`, `"token":`, 1),
		"odd scheme":   strings.Replace(editorJSP, "https://zimbra.exemple.test/zdocument", "javascript:alert(1)//", 1),
	} {
		if _, err := parseEditorPage([]byte(page), "https://zimbra.exemple.test"); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
}

func TestEditorID(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetDocumentShareURL": fixed(map[string]any{"_content": "https://public.exemple.test/service/shf/ENCODED-id_1"})})
	got, err := s.editorID(ctxSession, "7")
	if err != nil || got != "ENCODED-id_1" {
		t.Fatalf("%v %q", err, got)
	}
	if item := f.last("GetDocumentShareURL").Body["item"].(map[string]any); item["id"] != "7" {
		t.Errorf("%v", item)
	}
}

func TestEditorIDWithoutToLink(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetDocumentShareURL": fixed(map[string]any{})})
	if got, err := s.editorID(ctxSession, "7"); err == nil {
		t.Errorf("no link must be an error, got %q", got)
	}
}

func TestEditorPageUsesTheSessionToken(t *testing.T) {
	var cookie, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		if c, err := r.Cookie("ZM_AUTH_TOKEN"); err == nil {
			cookie = c.Value
		}
		switch r.URL.Path {
		case "/service/extension/doc/refused":
			w.WriteHeader(http.StatusForbidden)
		case "/service/extension/doc/absent":
			w.WriteHeader(http.StatusNotFound)
		default:
			_, _ = w.Write([]byte(editorJSP))
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL)
	if _, err := c.EditorPage(t.Context(), "jeton-de-test", "abc"); err != nil || cookie != "jeton-de-test" || path != "/service/extension/doc/abc" {
		t.Errorf("%v, cookie %q, path %q", err, cookie, path)
	}
	if _, err := c.EditorPage(t.Context(), "j", "refused"); !errors.Is(err, mail.ErrRefused) {
		t.Errorf("a refusal concerns the document, not the session: %v", err)
	}
	if _, err := c.EditorPage(t.Context(), "j", "absent"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("%v", err)
	}
}

func TestFileNotFound(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetItem": fixed(map[string]any{"folder": []any{map[string]any{"id": "7"}}})})
	if _, err := s.File(ctxSession, "7"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("un autre genre d'élément n'est pas un fichier : %v", err)
	}
}

// A name or a path that no file has: the server answers mail.NO_SUCH_DOC, and that is a file not
// found, not a failure (a free name for an image of a signature, a removed image).
func TestFileNamedNotFound(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetItem": fixed(newFault("mail.NO_SUCH_DOC"))})
	if _, err := s.FileNamed(ctxSession, "16", "logo.png"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("nom libre : %v", err)
	}
	if asked := mustJSON(t, f.last("GetItem").Body); asked != `{"_jsns":"urn:zimbraMail","item":{"l":"16","name":"logo.png"}}` {
		t.Errorf("demandé : %s", asked)
	}
	if _, err := s.FileAt(ctxSession, "Briefcase/logo.png"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("chemin sans fichier : %v", err)
	}
	if asked := mustJSON(t, f.last("GetItem").Body); asked != `{"_jsns":"urn:zimbraMail","item":{"path":"Briefcase/logo.png"}}` {
		t.Errorf("demandé : %s", asked)
	}
}

func TestSaveDocuments(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"SaveDocument": fixed(map[string]any{"doc": []any{map[string]any{"id": "501", "ver": 2}}})})
	doc := func() map[string]any { return f.last("SaveDocument").Body["doc"].(map[string]any) }
	if id, err := s.SaveFile(ctxSession, "16", "aid1", "a.txt"); err != nil || id != "501" {
		t.Fatal(id, err)
	}
	if d := doc(); d["l"] != "16" || d["name"] != "a.txt" || d["upload"].(map[string]any)["id"] != "aid1" {
		t.Errorf("%v", d)
	}
	if made, err := s.NewVersion(ctxSession, "501", 1, "aid2", "a.txt", ""); err != nil || made != 2 {
		t.Fatal(made, err)
	}
	if d := doc(); d["id"] != "501" || d["ver"] != float64(1) || d["name"] != "a.txt" || d["l"] != nil || d["desc"] != nil {
		t.Errorf("le nom doit être redonné, sinon le serveur prend celui du dépôt ; sans note, pas de desc : %v", d)
	}
	if _, err := s.NewVersion(ctxSession, "501", 2, "aid3", "a.txt", "Relue"); err != nil {
		t.Fatal(err)
	}
	if d := doc(); d["desc"] != "Relue" {
		t.Errorf("la note part en desc, comme ZmCheckinDialog : %v", d)
	}
	if err := s.RestoreVersion(ctxSession, "501", 4, 2); err != nil {
		t.Fatal(err)
	}
	if d := doc(); d["ver"] != float64(4) || d["doc"].(map[string]any)["ver"] != float64(2) || d["doc"].(map[string]any)["id"] != "501" {
		t.Errorf("%v", d)
	}
	if _, err := s.CreateDocument(ctxSession, "16", "Note", mail.KindSpreadsheet); err != nil {
		t.Fatal(err)
	}
	if d := doc(); d["action"] != "create" || d["type"] != "spreadsheet" || d["name"] != "Note" {
		t.Errorf("%v", d)
	}
	if _, err := s.SaveAttachment(ctxSession, "16", "42", "2", "pj.pdf"); err != nil {
		t.Fatal(err)
	}
	if d := doc(); d["m"].(map[string]any)["id"] != "42" || d["m"].(map[string]any)["part"] != "2" {
		t.Errorf("%v", d)
	}
}

func TestErrorsOfDocument(t *testing.T) {
	for code, expected := range map[string]error{"mail.ALREADY_EXISTS": mail.ErrExistsAlready, "mail.MODIFY_CONFLICT": mail.ErrConflict, "mail.LOCKED": mail.ErrRefused, "mail.INVALID_NAME": mail.ErrNameRefused} {
		s, _ := mount(t, map[string]func(map[string]any) any{"SaveDocument": fixed(newFault(code)), "ItemAction": fixed(newFault(code))})
		if _, err := s.SaveFile(ctxSession, "16", "a", "b"); !errors.Is(err, expected) {
			t.Errorf("%s : %v", code, err)
		}
		if err := s.RenameFile(ctxSession, "5", "b"); !errors.Is(err, expected) {
			t.Errorf("%s (action) : %v", code, err)
		}
	}
}

func TestActionsOnDocument(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"ItemAction": fixed(map[string]any{})})
	action := func() map[string]any { return f.last("ItemAction").Body["action"].(map[string]any) }
	for _, c := range []struct {
		gesture func() error
		op      string
	}{
		{func() error { return s.TrashFile(ctxSession, "5") }, "trash"},
		{func() error { return s.DestroyFile(ctxSession, "5") }, "delete"},
		{func() error { return s.LockFile(ctxSession, "5", true) }, "lock"},
		{func() error { return s.LockFile(ctxSession, "5", false) }, "unlock"},
	} {
		if err := c.gesture(); err != nil {
			t.Fatal(err)
		}
		if a := action(); a["op"] != c.op || a["id"] != "5" {
			t.Errorf("%v", a)
		}
	}
	if err := s.MoveFile(ctxSession, "5", "300"); err != nil {
		t.Fatal(err)
	}
	if a := action(); a["op"] != "move" || a["l"] != "300" {
		t.Errorf("%v", a)
	}
}

func TestVersionsFile(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"ListDocumentRevisions": fixed(map[string]any{"doc": []any{
		map[string]any{"id": "5", "ver": 2, "s": 10, "d": 1000, "leb": "a@exemple.test", "desc": "Relue"}, map[string]any{"id": "5", "ver": 1, "s": 5, "d": 500}}})})
	l, err := s.VersionsFile(ctxSession, "5")
	if err != nil || len(l) != 2 || l[0].Version != 2 || l[0].Author != "a@exemple.test" || l[0].Note != "Relue" || l[1].Size != 5 || l[1].Note != "" {
		t.Fatalf("%v %+v", err, l)
	}
	if d := f.last("ListDocumentRevisions").Body["doc"].(map[string]any); d["id"] != "5" {
		t.Errorf("%v", d)
	}
}

func TestEditingAnnouncedByServer(t *testing.T) {
	for value, expected := range map[string]bool{"TRUE": true, "FALSE": false} {
		s, _ := mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(map[string]any{"attrs": map[string]any{"_attrs": map[string]any{"zimbraFeatureDocumentEditingEnabled": value}}})})
		i, err := s.Info(ctxSession)
		if err != nil || i.EditingDocuments != expected {
			t.Errorf("%s : %v %+v", value, err, i)
		}
	}
}

func TestWaitForChange(t *testing.T) {
	var scopes []map[string]any
	answers := []string{
		`{"Header":{"context":{"session":{"id":"s1","_content":"s1"}}},"Body":{"NoOpResponse":{}}}`,
		`{"Header":{"context":{"session":{"id":"s1"}}},"Body":{"NoOpResponse":{}}}`,
		`{"Header":{"context":{"session":{"id":"s1"},"notify":[{"seq":4,"modified":{}},{"seq":"5"}]}},"Body":{"NoOpResponse":{}}}`,
		`{"Header":{"context":{"session":{"id":"s2"}}},"Body":{"NoOpResponse":{}}}`,
		`{"Body":{"Fault":{"Detail":{"Error":{"Code":"service.AUTH_EXPIRED"}}}}}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env struct {
			Header struct {
				Context map[string]any `json:"context"`
			}
			Body struct{ NoOpRequest map[string]any }
		}
		if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
			t.Fatal(err)
		}
		if env.Body.NoOpRequest["wait"] != float64(1) {
			t.Errorf("%v", env.Body.NoOpRequest)
		}
		scopes = append(scopes, env.Header.Context)
		_, _ = w.Write([]byte(answers[len(scopes)-1]))
	}))
	defer srv.Close()
	c := NewClient(srv.URL)
	var st mail.WaitState
	if changed, err := c.WaitForChange(t.Context(), "j", &st); err != nil || changed || st.Session != "s1" {
		t.Fatalf("a new session is not a change: %v %v %+v", changed, err, st)
	}
	if changed, err := c.WaitForChange(t.Context(), "j", &st); err != nil || changed {
		t.Fatalf("a timeout is not a change: %v %v", changed, err)
	}
	if scopes[1]["session"].(map[string]any)["id"] != "s1" {
		t.Errorf("the session must be kept: %v", scopes[1])
	}
	if changed, err := c.WaitForChange(t.Context(), "j", &st); err != nil || !changed || st.Sequence != 5 {
		t.Fatalf("%v %v %+v", changed, err, st)
	}
	if changed, err := c.WaitForChange(t.Context(), "j", &st); err != nil || !changed || st.Session != "s2" {
		t.Fatalf("a replaced session may have lost changes: %v %v %+v", changed, err, st)
	}
	if scopes[3]["notify"].(map[string]any)["seq"] != float64(5) {
		t.Errorf("the sequence must be acknowledged: %v", scopes[3])
	}
	if _, err := c.WaitForChange(t.Context(), "j", &st); !errors.Is(err, mail.ErrSession) {
		t.Errorf("%v", err)
	}
}
