// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// A browser's request to the editor's routes: the token in the cookie and the header, JSON in the body.
func editorPost(t *testing.T, h http.Handler, path string, body any, mutate ...func(*http.Request)) (*httptest.ResponseRecorder, map[string]string) {
	t.Helper()
	raw, _ := json.Marshal(body)
	const token = "0123456789abcdef0123456789abcdef0123456789a"
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(raw)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", token)
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: token})
	for _, m := range mutate {
		m(r)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var out map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w, out
}

func namesIn(t *testing.T, store *demo.Store, folder string) []string {
	t.Helper()
	files, _, err := store.ListFiles(t.Context(), folder, mail.SortDate, 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range files {
		names = append(names, f.Name)
	}
	return names
}

func contentOf(t *testing.T, store *demo.Store, id string) string {
	t.Helper()
	b, err := store.ReadFile(t.Context(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Body.Close()
	raw, _ := io.ReadAll(b.Body)
	return string(raw)
}

// Duplicate: a copy beside the file, « x (copie).docx », then « x (copie 2).docx », the content byte for byte, with neither the lock
// nor the labels of the original; the palette offers it, and renaming, for the file open, and not in the trash or a folder read-only.
func TestDuplicateAFile(t *testing.T) {
	acc, handler := serverAccount(t)
	res, _ := sendForm(t, handler, "/ng/fichiers/d/"+mail.FolderFiles+"/f/f2/action", url.Values{"op": {"lock"}})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("extraction : %d", res.StatusCode)
	}
	for i, want := range []string{"Budget 2027 (copie).xlsx", "Budget 2027 (copie 2).xlsx"} {
		res, body := sendForm(t, handler, "/ng/fichiers/d/"+mail.FolderFiles+"/f/f2/action", url.Values{"op": {"copy"}})
		if res.StatusCode != http.StatusOK || !strings.Contains(body, want) {
			t.Fatalf("copie %d : %d %.300s", i+1, res.StatusCode, body)
		}
	}
	f, err := acc.FileNamed(t.Context(), mail.FolderFiles, "Budget 2027 (copie 2).xlsx")
	if err != nil {
		t.Fatalf("la copie n'est pas là : %v", err)
	}
	orig, _ := acc.FileNamed(t.Context(), mail.FolderFiles, "Budget 2027.xlsx")
	if contentOf(t, acc, f.ID) != contentOf(t, acc, orig.ID) || f.Lock != "" || len(f.Tags) != 0 || f.Version != 1 || f.ID == orig.ID {
		t.Errorf("copie : %+v, original : %+v", f, orig)
	}
	if orig.Lock == "" || len(orig.Tags) == 0 {
		t.Errorf("l'original a changé : %+v", orig)
	}

	// The palette, for the file open.
	_, pal := get(t, handler, "/ng/palette?module=fichiers&dossier="+mail.FolderFiles+"&fichier=f2", nil)
	if !strings.Contains(pal, "Renommer ce fichier") || !strings.Contains(pal, "Dupliquer ce fichier") || !strings.Contains(pal, `data-url="/ng/fichiers/d/`+mail.FolderFiles+`/f/f2/renommer"`) {
		t.Errorf("palette : ni renommer ni dupliquer : %.600s", pal)
	}
	if _, pal = get(t, handler, "/ng/palette?module=fichiers&dossier="+mail.FolderFiles, nil); strings.Contains(pal, "Dupliquer ce fichier") {
		t.Error("palette : offert sans fichier")
	}
	// The record shows both with a word.
	_, page := get(t, handler, "/ng/fichiers/d/"+mail.FolderFiles+"/f/f2", map[string]string{"HX-Request": "true"})
	if !strings.Contains(page, `<span class="lib lib-repli">Renommer</span>`) || !strings.Contains(page, `<span class="lib lib-repli">Dupliquer</span>`) {
		t.Errorf("la fiche n'a pas de mot pour renommer et dupliquer")
	}

	// Not in the trash, and not for what the account cannot write in.
	if res, _ = sendForm(t, handler, "/ng/fichiers/d/"+mail.FolderFiles+"/f/f1/action", url.Values{"op": {"trash"}}); res.StatusCode != http.StatusOK {
		t.Fatalf("corbeille : %d", res.StatusCode)
	}
	_, pal = get(t, handler, "/ng/palette?module=fichiers&dossier="+mail.FolderTrashFiles+"&fichier=f1", nil)
	if strings.Contains(pal, "Dupliquer ce fichier") || strings.Contains(pal, "Renommer ce fichier") {
		t.Error("palette : offert pour un fichier de la corbeille")
	}
	if res, _ = sendForm(t, handler, "/ng/fichiers/d/"+mail.FolderTrashFiles+"/f/f1/action", url.Values{"op": {"copy"}}); res.StatusCode == http.StatusOK {
		t.Error("copie d'un fichier de la corbeille acceptée")
	}
}

// The editor's page declares « Save Copy as… » and « Rename… », and the front acts on them: the copy is fetched from Document Server
// alone, within a bound, and filed beside the file open, under the title chosen or its copy name; the rename is Files' own, and the
// new title is given to Document Server.
func TestEditorSavesACopyAndRenames(t *testing.T) {
	o := openInEditor(t)
	_, page := get(t, o.h, "/ng/fichiers/d/16/f/f3/editer", nil)
	for _, want := range []string{`data-copy="/ng/fichiers/d/16/f/f3/editer/copie"`, `data-rename="/ng/fichiers/d/16/f/f3/editer/renommer"`, `data-csrf="`} {
		if !strings.Contains(page, want) {
			t.Errorf("la page de l'éditeur n'a pas %s", want)
		}
	}
	copyTo := "/ng/fichiers/d/16/f/f3/editer/copie"
	saved := func(title, address string) (*httptest.ResponseRecorder, map[string]string) {
		return editorPost(t, o.h, copyTo, map[string]any{"title": title, "fileType": "docx", "url": address})
	}
	// With the title chosen, from Document Server's address.
	res, out := saved("Ma copie", o.server.URL+"/cache/files/save-contenu")
	if res.Code != http.StatusOK || out["nom"] != "Ma copie.docx" || !strings.HasSuffix(out["adresse"], "/f/"+out["adresse"][strings.LastIndex(out["adresse"], "/f/")+3:]) {
		t.Fatalf("copie : %d %v", res.Code, out)
	}
	f, err := o.store.FileNamed(t.Context(), "16", "Ma copie.docx")
	if err != nil || contentOf(t, o.store, f.ID) != "contenu" {
		t.Fatalf("la copie n'est pas dans le dossier du fichier : %v", err)
	}
	// The title taken: its copy name, as Duplicate does.
	if _, out = saved("Ma copie.docx", o.server.URL+"/cache/files/save-autre"); out["nom"] != "Ma copie (copie).docx" {
		t.Errorf("titre pris : %v", out)
	}
	// An address that is not Document Server's cache: refused, nothing created, nothing fetched.
	before := len(namesIn(t, o.store, "16"))
	asked := len(o.seen.all())
	for _, address := range []string{"https://elsewhere.test/cache/files/save-x", o.server.URL + "/secret", o.server.URL + "/cache/files/../secret", "http://169.254.169.254/latest", ""} {
		if res, _ = saved("Refusée", address); res.Code == http.StatusOK {
			t.Errorf("%q accepté", address)
		}
	}
	if n := len(namesIn(t, o.store, "16")); n != before {
		t.Errorf("une copie est née d'une adresse refusée : %d fichiers, %d avant", n, before)
	}
	for _, name := range o.seen.all()[asked:] {
		if !strings.HasPrefix(name, strings.TrimPrefix(o.server.URL, "http://")) {
			t.Errorf("le front a joint %s", name)
		}
	}
	// A copy over the bound: nothing created.
	keep := maxSaveAs
	maxSaveAs = 1 << 10
	t.Cleanup(func() { maxSaveAs = keep })
	if res, _ = saved("Trop grosse", o.server.URL+"/cache/files/grand"); res.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("copie trop grosse : %d", res.Code)
	}
	if _, err := o.store.FileNamed(t.Context(), "16", "Trop grosse.docx"); err == nil {
		t.Error("une copie trop grosse a été gardée")
	}
	maxSaveAs = keep
	// A name that cannot be, a type that is not one, no token, another site.
	for _, body := range []map[string]any{{"title": "a/b", "fileType": "docx", "url": o.server.URL + "/cache/files/save-x"},
		{"title": "Bon", "fileType": "d o", "url": o.server.URL + "/cache/files/save-x"}} {
		if res, _ = editorPost(t, o.h, copyTo, body); res.Code != http.StatusBadRequest {
			t.Errorf("%v : %d", body, res.Code)
		}
	}
	if res, _ = editorPost(t, o.h, copyTo, map[string]any{"title": "X", "fileType": "docx", "url": o.server.URL + "/cache/files/save-x"},
		func(r *http.Request) { r.Header.Del("X-CSRF-Token") }); res.Code != http.StatusForbidden {
		t.Errorf("sans jeton : %d", res.Code)
	}
	if res, _ = editorPost(t, o.h, copyTo, map[string]any{"title": "X", "fileType": "docx", "url": o.server.URL + "/cache/files/save-x"},
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }); res.Code != http.StatusForbidden {
		t.Errorf("d'un autre site : %d", res.Code)
	}

	// Rename: the extension stays, the list shows it, Document Server is given the title.
	renameTo := "/ng/fichiers/d/16/f/f3/editer/renommer"
	res, out = editorPost(t, o.h, renameTo, map[string]any{"title": "Note renommée"})
	if res.Code != http.StatusOK || out["nom"] != "Note renommée.docx" {
		t.Fatalf("renommer : %d %v", res.Code, out)
	}
	if names := namesIn(t, o.store, "16"); !slicesContain(names, "Note renommée.docx") || slicesContain(names, "Note de service.docx") {
		t.Errorf("la liste ne montre pas le nouveau nom : %v", names)
	}
	cmds := o.seen.commands
	if len(cmds) != 1 || !strings.Contains(cmds[0], `"c":"meta"`) || !strings.Contains(cmds[0], `"key":"`+o.key+`"`) || !strings.Contains(cmds[0], `"title":"Note renommée.docx"`) ||
		!strings.Contains(cmds[0], `"token":"`) {
		t.Errorf("Document Server n'a pas reçu le titre : %v", cmds)
	}
	// A name taken, a name that cannot be: refused, nothing changes.
	if res, _ = editorPost(t, o.h, renameTo, map[string]any{"title": "Ma copie"}); res.Code != http.StatusConflict {
		t.Errorf("nom pris : %d", res.Code)
	}
	if res, _ = editorPost(t, o.h, renameTo, map[string]any{"title": ""}); res.Code != http.StatusBadRequest {
		t.Errorf("nom vide : %d", res.Code)
	}
	if len(o.seen.commands) != 1 {
		t.Errorf("un titre refusé a été donné à Document Server : %v", o.seen.commands)
	}
}

func slicesContain(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// mountStore plays a share mounted in Files: its folder is listed under an identifier of this account's own (the mount), the files
// in it report the owner's folder number, bare, which is also the number of a folder of this account; the copies filed are kept
// with the folder they were filed under.
type mountStore struct {
	*demo.Store
	rights     string
	noMount    bool
	foldersErr bool
	saved      []string // « folder/name »
}

const (
	mountID     = "m-claire"
	ownerFolder = "280" // the owner's folder number, which is this account's « Contrats » too
)

func (s *mountStore) file(id string) *mail.File {
	return &mail.File{ID: id, UUID: "u-" + id, FolderID: ownerFolder, Remote: "zid:" + ownerFolder, Name: "Partagé.docx", Version: 1}
}

func (s *mountStore) File(ctx context.Context, id string) (*mail.File, error) {
	if strings.HasPrefix(id, "zid:") {
		return s.file(id), nil
	}
	return s.Store.File(ctx, id)
}

func (s *mountStore) FoldersFiles(ctx context.Context) ([]mail.Folder, error) {
	l, err := s.Store.FoldersFiles(ctx)
	if err == nil && s.foldersErr {
		err = errors.New("folders unreadable")
	}
	if err != nil || s.noMount {
		return l, err
	}
	return append(l, mail.Folder{ID: mountID, Name: "Partage de Claire", Icon: "folder", View: "document", Share: true, Remote: "zid:" + ownerFolder, Rights: s.rights}), nil
}

func (s *mountStore) FolderRights(ctx context.Context, id string) (string, error) {
	if id == "zid:"+ownerFolder {
		return s.rights, nil
	}
	return s.Store.FolderRights(ctx, id)
}

func (s *mountStore) ReadFile(ctx context.Context, id string, v int) (*mail.AttachmentBlob, error) {
	if strings.HasPrefix(id, "zid:") {
		return &mail.AttachmentBlob{Name: "Partagé.docx", Type: "application/octet-stream", Body: io.NopCloser(strings.NewReader("du partage"))}, nil
	}
	return s.Store.ReadFile(ctx, id, v)
}

func (s *mountStore) SaveFile(ctx context.Context, folder, upload, name string) (string, error) {
	if folder == mountID {
		s.saved = append(s.saved, folder+"/"+name)
		return "zid:99", nil
	}
	s.saved = append(s.saved, folder+"/"+name)
	return s.Store.SaveFile(ctx, folder, upload, name)
}

func mounted(t *testing.T, rights string, noMount ...bool) (*mountStore, http.Handler) {
	t.Helper()
	st := &mountStore{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), rights: rights, noMount: len(noMount) > 0}
	s, err := New(st, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return st, s.Handler()
}

// A file of a share mounted here is copied into the share, the mount, and never into the folder of this account that has the owner's
// number; read-only, nothing is offered or done; with no mount to name it, it is refused.
func TestDuplicateInASharedFolder(t *testing.T) {
	st, h := mounted(t, "rwidx")
	_, pal := get(t, h, "/ng/palette?module=fichiers&dossier="+mountID+"&fichier=zid:7", nil)
	if !strings.Contains(pal, "Dupliquer ce fichier") {
		t.Errorf("palette : rien pour un partage en écriture : %.300s", pal)
	}
	res, _ := sendForm(t, h, "/ng/fichiers/d/"+mountID+"/f/zid:7/action", url.Values{"op": {"copy"}})
	if res.StatusCode != http.StatusOK {
		t.Errorf("copie : %d", res.StatusCode)
	}
	if len(st.saved) != 1 || st.saved[0] != mountID+"/Partagé (copie).docx" {
		t.Errorf("la copie n'est pas dans le partage : %v", st.saved)
	}
	if _, err := st.Store.FileNamed(t.Context(), ownerFolder, "Partagé (copie).docx"); err == nil {
		t.Error("la copie est dans le dossier de ce compte qui a le numéro du propriétaire")
	}

	// Read-only: neither offered nor done.
	st, h = mounted(t, "r")
	_, pal = get(t, h, "/ng/palette?module=fichiers&dossier="+mountID+"&fichier=zid:7", nil)
	if strings.Contains(pal, "Dupliquer ce fichier") || strings.Contains(pal, "Renommer ce fichier") {
		t.Error("palette : offert pour un partage en lecture seule")
	}
	if res, _ = sendForm(t, h, "/ng/fichiers/d/"+mountID+"/f/zid:7/action", url.Values{"op": {"copy"}}); res.StatusCode == http.StatusOK || len(st.saved) != 0 {
		t.Errorf("copie en lecture seule : %d, %v", res.StatusCode, st.saved)
	}

	// Writable, but the mount is not listed: refused.
	st, h = mounted(t, "rwidx", true)
	_, pal = get(t, h, "/ng/palette?module=fichiers&dossier="+ownerFolder+"&fichier=zid:7", nil)
	if strings.Contains(pal, "Dupliquer ce fichier") {
		t.Error("palette : offert sans montage")
	}
	if res, _ = sendForm(t, h, "/ng/fichiers/d/"+ownerFolder+"/f/zid:7/action", url.Values{"op": {"copy"}}); res.StatusCode == http.StatusOK || len(st.saved) != 0 {
		t.Errorf("copie sans montage : %d, %v", res.StatusCode, st.saved)
	}
}

// The same from the editor: the copy goes into the share, the address it says is the mount's; read-only, 403.
func TestEditorSavesACopyInASharedFolder(t *testing.T) {
	for _, c := range []struct {
		rights  string
		noMount bool
		code    int
	}{{"rwidx", false, http.StatusOK}, {"r", false, http.StatusForbidden}, {"rwidx", true, http.StatusForbidden}} {
		var st *mountStore
		o := openInEditor(t, func(d *demo.Store) mail.Store {
			st = &mountStore{Store: d, rights: c.rights, noMount: c.noMount}
			return st
		})
		res, out := editorPost(t, o.h, "/ng/fichiers/d/"+mountID+"/f/zid:7/editer/copie", map[string]any{"title": "Ma copie", "fileType": "docx", "url": o.server.URL + "/cache/files/save-contenu"})
		if res.Code != c.code {
			t.Errorf("%+v : %d %v", c, res.Code, out)
			continue
		}
		if c.code == http.StatusOK {
			if len(st.saved) != 1 || st.saved[0] != mountID+"/Ma copie.docx" || !strings.HasPrefix(out["adresse"], "/ng/fichiers/d/"+mountID+"/f/") {
				t.Errorf("la copie de l'éditeur n'est pas dans le partage : %v, adresse %q", st.saved, out["adresse"])
			}
		} else if len(st.saved) != 0 {
			t.Errorf("%+v : copie faite : %v", c, st.saved)
		}
	}
}

// Where the copy could not be filed (a share with no mount listed), the record has no « Duplicate » and the editor does not declare
// « Save Copy as… »; where the folders cannot be read, the editor's copy fails as a gateway, not as a refusal.
func TestNoCopyOfferedWhereItCannotBeFiled(t *testing.T) {
	for _, c := range []struct {
		noMount bool
		want    bool
	}{{false, true}, {true, false}} {
		var st *mountStore
		o := openInEditor(t, func(d *demo.Store) mail.Store {
			st = &mountStore{Store: d, rights: "rwidx", noMount: c.noMount}
			return st
		})
		_, page := get(t, o.h, "/ng/fichiers/d/"+ownerFolder+"/f/zid:7/editer", nil)
		if got := strings.Contains(page, ` data-copy="`); got != c.want {
			t.Errorf("sans montage %v : « Enregistrer une copie » déclaré %v", c.noMount, got)
		}
		_, fiche := get(t, o.h, "/ng/fichiers/d/"+ownerFolder+"/f/zid:7", map[string]string{"HX-Request": "true"})
		if !strings.Contains(fiche, `<span class="lib lib-repli">Renommer</span>`) || strings.Contains(fiche, `<span class="lib lib-repli">Dupliquer</span>`) != c.want {
			t.Errorf("sans montage %v : la fiche : %.200s", c.noMount, fiche)
		}
	}
	// A share read-only: the editor declares no copy, which the server would refuse.
	ro := openInEditor(t, func(d *demo.Store) mail.Store { return &mountStore{Store: d, rights: "r"} })
	if _, page := get(t, ro.h, "/ng/fichiers/d/"+ownerFolder+"/f/zid:7/editer", nil); strings.Contains(page, ` data-copy="`) {
		t.Error("« Enregistrer une copie » déclaré dans un partage en lecture seule")
	}
	var st *mountStore
	o := openInEditor(t, func(d *demo.Store) mail.Store {
		st = &mountStore{Store: d, rights: "rwidx"}
		return st
	})
	st.foldersErr = true
	res, _ := editorPost(t, o.h, "/ng/fichiers/d/"+mountID+"/f/zid:7/editer/copie", map[string]any{"title": "X", "fileType": "docx", "url": o.server.URL + "/cache/files/save-x"})
	if res.Code != http.StatusBadGateway || len(st.saved) != 0 {
		t.Errorf("dossiers illisibles : %d, %v", res.Code, st.saved)
	}
}
