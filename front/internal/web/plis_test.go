// SPDX-License-Identifier: AGPL-3.0-or-later
package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

const shareFolded = "b2a1c3d4-0000-4000-8000-00000000abcd:300"

// The column as the store flattens it: system folders, personal folders with their subfolders right
// after them, one under the trash, a share's, a label.
var columnFolds = []mail.Folder{
	{ID: "2", Icon: "inbox"}, {ID: "3", Icon: "trash"},
	{ID: "257", Icon: "folder"}, {ID: "258", Icon: "folder", Depth: 1}, {ID: "259", Icon: "folder", Depth: 2}, {ID: "260", Icon: "folder", Depth: 1},
	{ID: "261", Icon: "folder"},
	{ID: "270", Icon: "folder", Trash: true}, {ID: "271", Icon: "folder", Depth: 1, Trash: true},
	{ID: "290", Icon: "user", Share: true, Link: true}, {ID: shareFolded, Icon: "folder", Depth: 1, Share: true},
	{ID: "t-1", Icon: "tag", IsTag: true},
}

// Each folder's parent is the closest one before it, a level up: a folder with subfolders has a
// chevron; folded, all under it are hidden, those under a folder folded below it too; the folder
// open in the list is never hidden, the way to it open on its page. A folder without subfolders
// never shows folded; labels have no fold.
func TestFolds(t *testing.T) {
	f := folds(columnFolds, "2", []string{"257", "258", "290", "261"})
	for id, want := range map[string]Fold{
		"2": {}, "3": {}, "257": {Parent: true, Folded: true}, "258": {Parent: true, Folded: true, Hidden: true, Ancestors: "257"},
		"259": {Hidden: true, Ancestors: "258 257"}, "260": {Hidden: true, Ancestors: "257"}, "261": {},
		"270": {Parent: true}, "271": {Ancestors: "270"}, "290": {Parent: true, Folded: true}, shareFolded: {Hidden: true, Ancestors: "290"},
	} {
		if f[id] != want {
			t.Errorf("%s : %+v, %+v attendu", id, f[id], want)
		}
	}
	if _, ok := f["t-1"]; ok {
		t.Error("une étiquette a un pli")
	}
	// Open in the list: the way to it shows open, the rest as it is.
	f = folds(columnFolds, "259", []string{"257", "258", "290"})
	if f["257"].Folded || f["258"].Folded || f["259"].Hidden || f["260"].Hidden || !f["290"].Folded || !f[shareFolded].Hidden {
		t.Errorf("chemin ouvert : %+v", f)
	}
	if f = folds(columnFolds, "", nil); slices.ContainsFunc(columnFolds, func(c mail.Folder) bool { return f[c.ID].Folded || f[c.ID].Hidden }) {
		t.Errorf("tout ouvert par défaut : %+v", f)
	}
	// A level skipped (a folder whose parent is not in the column) has no parent: nothing folds it.
	f = folds([]mail.Folder{{ID: "300"}, {ID: "301", Depth: 2}}, "", []string{"300"})
	if f["300"].Parent || f["301"].Hidden || f["301"].Ancestors != "" {
		t.Errorf("niveau sauté : %+v", f)
	}
}

// foldRow finds a folder's line in the column: its chevron and whether it is hidden.
var foldRow = regexp.MustCompile(`<div class="nav-ligne"( data-ancetres="[^"]*")?( hidden)?>\n(<button class="ibtn nav-pli prof-\d" type="button" data-replier-dossier="([^"]+)" aria-expanded="(true|false)")?[^\n]*\n?<a class="nav prof-\d[^"]*" href="/ng/d/([^"]+)"`)

type foldLine struct {
	hidden    bool
	ancestors string
	chevron   string // "", "true" (open) or "false" (folded)
}

func foldLines(page string) map[string]foldLine {
	out := map[string]foldLine{}
	for _, m := range foldRow.FindAllStringSubmatch(page, -1) {
		out[m[6]] = foldLine{hidden: m[2] != "", ancestors: strings.TrimSuffix(strings.TrimPrefix(m[1], ` data-ancetres="`), `"`), chevron: m[5]}
	}
	return out
}

// In Courrier's column, a folder with subfolders has its chevron; folded, the account keeps it and the
// page comes so; the folder open shows the way to it; opened, the account forgets it.
func TestFoldFolder(t *testing.T) {
	account, h := serverAccount(t)
	ctx := context.Background()
	for _, c := range [][2]string{{"Clients", "257"}, {"Archives 2025", ""}} {
		if err := account.CreateFolder(ctx, c[0], c[1], ""); err != nil {
			t.Fatal(err)
		}
	}
	id := func(name string) string {
		l, _ := account.Folders(ctx)
		for _, f := range l {
			if f.Short == name || f.Name == name {
				return f.ID
			}
		}
		t.Fatalf("pas de dossier %s", name)
		return ""
	}
	clients := id("Clients")
	if err := account.CreateFolder(ctx, "Martin", clients, ""); err != nil {
		t.Fatal(err)
	}
	martin := id("Martin")
	_, page := get(t, h, "/ng/d/2", nil)
	l := foldLines(page)
	if l["257"].chevron != "true" || l[clients] != (foldLine{ancestors: "257", chevron: "true"}) || l[martin] != (foldLine{ancestors: clients + " 257"}) ||
		l[id("Archives 2025")] != (foldLine{}) || !strings.Contains(page, `aria-label="Sous-dossiers de Projets"`) {
		t.Fatalf("colonne : %+v", l)
	}
	post := func(folder, fold string, cookies map[string]string) *http.Response {
		if cookies == nil {
			cookies = map[string]string{cookieCSRF: tokenTest}
		}
		res, _ := submit(t, h, http.MethodPost, "/ng/dossiers/"+url.PathEscape(folder)+"/replier", cookies, url.Values{"csrf": {tokenTest}, "replie": {fold}}, nil)
		return res
	}
	res := post("257", "1", nil)
	kept := cookieNamed(res, cookieFront)
	if p, _ := account.FrontPrefs(ctx); res.StatusCode != http.StatusNoContent || !slices.Equal(p.Folded, []string{"257"}) || kept == nil || !strings.HasSuffix(kept.Value, "-257") {
		t.Fatalf("replié : %d %+v %+v", res.StatusCode, p, kept)
	}
	// Another session reads it from the account; this one from its copy.
	for _, cookie := range []string{"", cookieFront + "=" + kept.Value} {
		_, page = get(t, h, "/ng/d/2", map[string]string{"Cookie": cookie})
		if l = foldLines(page); l["257"].chevron != "false" || !l[clients].hidden || !l[martin].hidden {
			t.Errorf("page suivante (%q) : %+v", cookie, l)
		}
	}
	// The folder open is never hidden: the way to it opens on its page.
	_, page = get(t, h, "/ng/d/"+martin, nil)
	if l = foldLines(page); l["257"].chevron != "true" || l[clients].hidden || l[martin].hidden {
		t.Errorf("dossier ouvert caché : %+v", l)
	}
	// A folder gone is taken out when another one is written; opened, the account forgets it.
	if err := account.WriteFolded(ctx, []string{"257", "999", shareFolded}); err != nil {
		t.Fatal(err)
	}
	if res = post(clients, "1", nil); res.StatusCode != http.StatusNoContent {
		t.Fatalf("Clients : %d", res.StatusCode)
	}
	if p, _ := account.FrontPrefs(ctx); !slices.Equal(p.Folded, []string{"257", clients}) {
		t.Errorf("disparus retirés : %v", p.Folded)
	}
	post("257", "0", nil)
	if p, _ := account.FrontPrefs(ctx); !slices.Equal(p.Folded, []string{clients}) {
		t.Errorf("rouvert : %v", p.Folded)
	}
	_, page = get(t, h, "/ng/d/2", nil)
	if l = foldLines(page); l["257"].chevron != "true" || l[clients].hidden || l[clients].chevron != "false" || !l[martin].hidden {
		t.Errorf("Projets ouvert, Clients replié : %+v", l)
	}
	// Refused: no token, a folder unknown, a label, an unknown state; nothing written.
	before, _ := account.FrontPrefs(ctx)
	for _, c := range []struct {
		folder, fold string
		cookies      map[string]string
		code         int
	}{
		{"257", "1", map[string]string{}, http.StatusForbidden}, {"999", "1", nil, http.StatusNotFound}, {"t-1", "1", nil, http.StatusBadRequest},
		{"257", "oui", nil, http.StatusBadRequest}, {"../reglages", "1", nil, http.StatusBadRequest},
	} {
		if res := post(c.folder, c.fold, c.cookies); res.StatusCode != c.code {
			t.Errorf("%s %s : %d, %d attendu", c.folder, c.fold, res.StatusCode, c.code)
		}
	}
	if after, _ := account.FrontPrefs(ctx); !slices.Equal(before.Folded, after.Folded) {
		t.Errorf("un refus a écrit : %v", after.Folded)
	}
}

// Folded folders past the bound: refused, said. A copy too long for a cookie is none: the next page
// reads the account.
func TestFoldFolderBounds(t *testing.T) {
	account, h := serverAccount(t)
	ctx := context.Background()
	var many []string
	for i := range mail.MaxFolded + 1 {
		if err := account.CreateFolder(ctx, "D"+strconv.Itoa(i), "", ""); err != nil {
			t.Fatal(err)
		}
	}
	l, _ := account.Folders(ctx)
	for _, f := range l {
		if strings.HasPrefix(f.Name, "D") && len(many) < mail.MaxFolded+1 {
			many = append(many, f.ID)
		}
	}
	if err := account.WriteFolded(ctx, many[:mail.MaxFolded]); err != nil {
		t.Fatal(err)
	}
	res, body := submit(t, h, http.MethodPost, "/ng/dossiers/"+many[mail.MaxFolded]+"/replier", map[string]string{cookieCSRF: tokenTest},
		url.Values{"csrf": {tokenTest}, "replie": {"1"}}, nil)
	if p, _ := account.FrontPrefs(ctx); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Trop de dossiers repliés") || len(p.Folded) != mail.MaxFolded {
		t.Errorf("au-delà : %d %d", res.StatusCode, len(p.Folded))
	}
	s, _ := New(account, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	w := httptest.NewRecorder()
	shares := make([]string, 40)
	for i := range shares {
		shares[i] = "b2a1c3d4-0000-4000-8000-00000000abcd:" + strconv.Itoa(300+i)
	}
	s.keepFront(w, httptest.NewRequest(http.MethodGet, "/ng/d/2", nil), mail.FrontPrefs{Folded: shares})
	if c := cookieNamed(w.Result(), cookieFront); c == nil || c.MaxAge >= 0 {
		t.Errorf("copie trop longue : %+v", c)
	}
}
