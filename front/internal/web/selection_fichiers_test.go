// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The files' list offers the mail's selection: its tick on each file, which also belongs to the zip
// form, and the bar that acts on them, as far as the folder allows.
func TestFilesSelectionOffered(t *testing.T) {
	account, h := serverAccount(t)
	_, page := get(t, h, "/ng/fichiers/d/16", nil)
	for _, want := range []string{`data-fichiers="/ng/fichiers/d/16" data-dossier-fichiers="16"`, `<div id="lot" class="lot" data-genre="m" hidden>`,
		`<input class="coche" type="checkbox" name="f" value="f3" form="zip-fichiers" aria-label="Sélectionner : Note de service.docx" data-coche>`,
		`type="submit" form="zip-fichiers"`, `data-lot-fichiers="etiqueter"`, `data-lot-fichiers="deplacer"`, `data-lot-fichiers="trash"`} {
		if !strings.Contains(page, want) {
			t.Errorf("dossier : manque %s", want)
		}
	}
	if strings.Contains(page, `class="coche-f"`) || strings.Contains(page, `id="lot-fichiers"`) {
		t.Error("plus de second mécanisme")
	}
	// The trash: the zip alone.
	if err := account.TrashFile(t.Context(), "f4"); err != nil {
		t.Fatal(err)
	}
	if _, page := get(t, h, "/ng/fichiers/d/3", nil); !strings.Contains(page, `value="f4"`) || !strings.Contains(page, `form="zip-fichiers"`) ||
		strings.Contains(page, `data-lot-fichiers=`) {
		t.Error("corbeille : le zip seulement")
	}
}

// Several files at once, through a file's action address: tagged, moved, put in the trash; the
// list comes back, the open file closes when it leaves and stays when others go.
func TestFilesSelectionActs(t *testing.T) {
	account, h := serverAccount(t)
	ctx := t.Context()
	folder := func(id string) string {
		t.Helper()
		f, err := account.File(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return f.FolderID
	}
	res, body := sendFrom(t, h, "/ng/fichiers/d/16/f/f1,f3/action", "/ng/fichiers/d/16/f/f2", url.Values{"op": {"tag"}, "cible": {"Planning"}})
	for _, id := range []string{"f1", "f3"} {
		if f, _ := account.File(ctx, id); !slices.ContainsFunc(f.Tags, func(g mail.Tag) bool { return g.Name == "Planning" }) {
			t.Errorf("%s étiqueté : %+v", id, f.Tags)
		}
	}
	if res.StatusCode != http.StatusOK || said(res) != "Étiquette posée sur 2 fichiers." || res.Header.Get("HX-Push-Url") != "" || !strings.Contains(body, "Budget 2027.xlsx") {
		t.Errorf("étiqueter : %d %v", res.StatusCode, res.Header)
	}
	// The open file among those tagged stays open.
	if res, body := sendFrom(t, h, "/ng/fichiers/d/16/f/f1,f3/action", "/ng/fichiers/d/16/f/f3", url.Values{"op": {"!tag"}, "cible": {"Planning"}}); said(res) != "Étiquette retirée de 2 fichiers." ||
		res.Header.Get("HX-Push-Url") != "" || !strings.Contains(body, "fiche-fichier") {
		t.Errorf("la fiche ouverte reste : %v", res.Header)
	}
	res, _ = sendFrom(t, h, "/ng/fichiers/d/16/f/f1,f3/action", "/ng/fichiers/d/16/f/f3", url.Values{"op": {"move"}, "cible": {"280"}})
	if folder("f1") != "280" || folder("f3") != "280" || said(res) != "2 fichiers déplacés." || res.Header.Get("HX-Push-Url") != "/ng/fichiers/d/16" {
		t.Errorf("déplacer : %s %s %v", folder("f1"), folder("f3"), res.Header)
	}
	res, _ = sendFrom(t, h, "/ng/fichiers/d/280/f/f1,f5/action", "/ng/fichiers/d/280", url.Values{"op": {"trash"}})
	if folder("f1") != mail.FolderTrashFiles || folder("f5") != mail.FolderTrashFiles || said(res) != "2 fichiers mis à la corbeille." {
		t.Errorf("corbeille : %v", res.Header)
	}
	// One file, as before.
	if res, _ := sendFrom(t, h, "/ng/fichiers/d/16/f/f2/action", "/ng/fichiers/d/16", url.Values{"op": {"trash"}}); said(res) != "Fichier mis à la corbeille." {
		t.Errorf("un fichier : %v", res.Header)
	}
	// Unreadable, too large, or what goes one at a time: refused before the server is asked.
	for _, c := range []struct{ ids, op string }{{"f3,,f4", "trash"}, {",f3", "trash"}, {strings.Repeat("f3,", maxArchiveFiles) + "f4", "trash"},
		{"f3,f4", "restore"}, {"f3,f4", "delete"}, {"f3,f4", "version"}, {"f3,f4", "supprimer-version"}} {
		if res, _ := sendFrom(t, h, "/ng/fichiers/d/16/f/"+c.ids+"/action", "/ng/fichiers/d/16", url.Values{"op": {c.op}, "ver": {"1"}}); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%.20s… %s : %d", c.ids, c.op, res.StatusCode)
		}
	}
	if folder("f3") != "280" || folder("f4") != mail.FolderFiles {
		t.Error("refusés : rien n'a bougé")
	}
}

// readOnlyFiles adds a share of files, for reading only, and puts Contrats (280) in the trash.
type readOnlyFiles struct{ *demo.Store }

func (s readOnlyFiles) FoldersFiles(ctx context.Context) ([]mail.Folder, error) {
	l, err := s.Store.FoldersFiles(ctx)
	for i := range l {
		if l[i].ID == "280" {
			l[i].Trash = true
		}
	}
	return append(l, mail.Folder{ID: "300", Name: "Partage RH", Share: true, Rights: "r", View: "document"}), err
}

// Moving files, one or several, goes only where the palette offers: a folder of the tree, writable,
// out of the trash; refused before the server is asked, in words: a drop on a folder of the tree
// that takes none comes here.
func TestFilesMoveTarget(t *testing.T) {
	store := readOnlyFiles{serverStore(t)}
	h := serverWith(t, store)
	for _, target := range []string{"", "999", mail.FolderTrashFiles, "280", "300"} {
		for _, ids := range []string{"f1", "f1,f3"} {
			if res, body := sendFrom(t, h, "/ng/fichiers/d/16/f/"+ids+"/action", "/ng/fichiers/d/16", url.Values{"op": {"move"}, "cible": {target}}); res.StatusCode != http.StatusUnprocessableEntity ||
				!strings.Contains(body, "Vous ne pouvez pas déplacer de fichier dans ce dossier.") {
				t.Errorf("%s vers %q : %d", ids, target, res.StatusCode)
			}
		}
	}
	for _, id := range []string{"f1", "f3"} {
		if f, _ := store.File(t.Context(), id); f.FolderID != mail.FolderFiles {
			t.Errorf("%s a bougé : %s", id, f.FolderID)
		}
	}
	// The palette offers neither: the same rule on both sides.
	if _, body := get(t, h, "/ng/palette?mode=dossiers-fichiers&adresse=/ng/fichiers/d/16/f/f1/action&dossier=16", nil); strings.Contains(body, "Partage RH") || strings.Contains(body, "Contrats") || !strings.Contains(body, "Photos") {
		t.Errorf("la palette : %.800s", body)
	}
}

// countedLocks is an account that tells which files it locked or released.
type countedLocks struct {
	*demo.Store
	changed *[]string
}

func (s countedLocks) LockFile(ctx context.Context, id string, lock bool) error {
	*s.changed = append(*s.changed, map[bool]string{true: "+", false: "-"}[lock]+id)
	return s.Store.LockFile(ctx, id, lock)
}

// otherHolds is an account whose file f4 another account has extracted.
type otherHolds struct{ *demo.Store }

func (s otherHolds) File(ctx context.Context, id string) (*mail.File, error) {
	f, err := s.Store.File(ctx, id)
	if err == nil && id == "f4" {
		f.Lock = "autre@exemple.fr"
	}
	return f, err
}

// Several files extracted at once, as Classic's selection: locked without a download, then
// released; those already in that state are left alone. A file another account holds refuses them
// all, by its name, before anything changes.
func TestFilesSelectionExtract(t *testing.T) {
	account := serverStore(t)
	var changed []string
	h := serverWith(t, countedLocks{account, &changed})
	ctx := t.Context()
	lock := func(id string) string {
		t.Helper()
		f, err := account.File(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return f.Lock
	}
	if _, page := get(t, h, "/ng/fichiers/d/16", nil); !strings.Contains(page, `data-lot-fichiers="lock" aria-label="Extraire la sélection"`) ||
		!strings.Contains(page, `data-lot-fichiers="unlock" aria-label="Annuler l’extraction de la sélection"`) {
		t.Error("la barre offre extraire et annuler l'extraction")
	}
	if err := account.LockFile(ctx, "f1", true); err != nil {
		t.Fatal(err)
	}
	res, _ := sendFrom(t, h, "/ng/fichiers/d/16/f/f1,f3/action", "/ng/fichiers/d/16", url.Values{"op": {"lock"}})
	if res.StatusCode != http.StatusOK || said(res) != "2 fichiers extraits." || lock("f1") == "" || lock("f3") == "" || !slices.Equal(changed, []string{"+f3"}) {
		t.Errorf("extraire : %d %v ; f1 %q f3 %q", res.StatusCode, res.Header, lock("f1"), lock("f3"))
	}
	changed = nil
	res, _ = sendFrom(t, h, "/ng/fichiers/d/16/f/f1,f3,f2/action", "/ng/fichiers/d/16", url.Values{"op": {"unlock"}})
	if !slices.Equal(changed, []string{"-f1", "-f3"}) {
		t.Errorf("seuls les extraits sont libérés : %v", changed)
	}
	if res.StatusCode != http.StatusOK || said(res) != "Extraction annulée pour 3 fichiers." || lock("f1") != "" || lock("f3") != "" || lock("f2") != "" {
		t.Errorf("annuler : %d %v", res.StatusCode, res.Header)
	}
	// f4 held by another: nothing changes, and the refusal names it.
	held := serverWith(t, otherHolds{account})
	if res, body := sendFrom(t, held, "/ng/fichiers/d/16/f/f4/action", "/ng/fichiers/d/16", url.Values{"op": {"unlock"}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "est extrait par autre@exemple.fr") {
		t.Errorf("un seul fichier tenu par un autre : %d %q", res.StatusCode, body)
	}
	for _, op := range []string{"lock", "unlock"} {
		res, body := sendFrom(t, held, "/ng/fichiers/d/16/f/f3,f4/action", "/ng/fichiers/d/16", url.Values{"op": {op}})
		if res.StatusCode != http.StatusUnprocessableEntity || body != "« Plan d’accès.png » est extrait par autre@exemple.fr : rien n’a changé.\n" || lock("f3") != "" {
			t.Errorf("%s, tenu par un autre : %d %q ; f3 %q", op, res.StatusCode, body, lock("f3"))
		}
	}
}
