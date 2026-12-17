// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// A personal folder changes place by its menu or by dragging it, with Classic's rules: never inside
// itself, nor where it already is, nor into Brouillons or Indésirables, nor beside a folder of its
// name.
func TestMoveFolder(t *testing.T) {
	account, h := serverAccount(t)
	ctx := t.Context()
	for _, c := range [][2]string{{"Clients", ""}, {"2026", "257"}, {"Projets", "2"}, {"projets", "5"}, {"Vieux", ""}} {
		if err := account.CreateFolder(ctx, c[0], c[1], ""); err != nil {
			t.Fatal(err)
		}
	}
	projets, clients, year := folder(t, account, "Projets").ID, folder(t, account, "Clients").ID, folder(t, account, "2026").ID
	inboxProjets, old := folder(t, account, "Projets").ID, folder(t, account, "Vieux").ID
	if err := account.ActFolder(ctx, old, "trash"); err != nil {
		t.Fatal(err)
	}
	for _, f := range mustFolders(t, account) {
		if f.Short == "Projets" && f.ID != "257" {
			inboxProjets = f.ID
		}
	}
	if projets != "257" {
		t.Fatalf("Projets de la racine attendu en premier : %s", projets)
	}
	offered := func(id string) []string {
		t.Helper()
		_, body := get(t, h, "/ng/palette?mode=dossier-vers&dossier="+id, nil)
		var titles []string
		for _, m := range regexp.MustCompile(`hx-post="/ng/dossiers/`+id+`/deplacer" hx-vals="([^"]+)"`).FindAllStringSubmatch(body, -1) {
			titles = append(titles, m[1])
		}
		return titles
	}
	vers := func(to string) string { return `{&#34;vers&#34;:&#34;` + to + `&#34;}` }

	// Projets, at the root: neither the root, nor itself, nor its 2026, nor Boîte de réception, which
	// has a Projets already, nor Envoyés, which has a projets; Clients.
	got := strings.Join(offered(projets), " ")
	for _, want := range []string{vers(clients)} {
		if !strings.Contains(got, want) {
			t.Errorf("Projets : %s manque dans %s", want, got)
		}
	}
	for _, not := range []string{vers(targetRoot), vers(projets), vers(year), vers("2"), vers("5"), vers("6"), vers("4"), vers("3"), vers("archive"), vers("flag")} {
		if strings.Contains(got, not) {
			t.Errorf("Projets : %s proposé", not)
		}
	}
	// 2026, under Projets: the root, yes; Projets, where it is, no.
	got = strings.Join(offered(year), " ")
	if !strings.Contains(got, vers(targetRoot)) || !strings.Contains(got, vers(clients)) || strings.Contains(got, vers(projets)) {
		t.Errorf("2026 : %s", got)
	}
	// Projets of Boîte de réception: not the root, where a Projets is.
	if got := strings.Join(offered(inboxProjets), " "); strings.Contains(got, vers(targetRoot)) || !strings.Contains(got, vers(clients)) {
		t.Errorf("Boîte de réception / Projets : %s", got)
	}
	if _, body := get(t, h, "/ng/palette?mode=dossier-vers&dossier=2", nil); !strings.Contains(body, "ne se déplace pas") {
		t.Error("Boîte de réception proposée au déplacement")
	}

	// 2026 into Clients: the folder follows, with its new depth and path.
	res, _ := sendScript(t, h, "/ng/dossiers/"+year+"/deplacer", "/ng/d/2", url.Values{"vers": {clients}})
	if res.StatusCode != http.StatusNoContent || res.Header.Get("HX-Redirect") != "/ng/d/2" {
		t.Fatalf("2026 vers Clients : code %d", res.StatusCode)
	}
	if f := folder(t, account, "2026"); f.Path != "/Clients/2026" || f.Depth != 1 {
		t.Errorf("2026 : %q, profondeur %d", f.Path, f.Depth)
	}
	// Clients, with 2026, into Projets; then Projets into 2026, which is now inside it.
	if res, _ := sendScript(t, h, "/ng/dossiers/"+clients+"/deplacer", "/ng/d/2", url.Values{"vers": {projets}}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("Clients vers Projets : code %d", res.StatusCode)
	}
	if f := folder(t, account, "2026"); f.Path != "/Projets/Clients/2026" || f.Depth != 2 {
		t.Errorf("2026 suit Clients : %q, profondeur %d", f.Path, f.Depth)
	}

	for _, c := range []struct{ id, to, why string }{
		{projets, year, "ne peut pas aller là"},         // inside itself
		{projets, "6", "ne peut pas aller là"},          // Brouillons
		{projets, "4", "ne peut pas aller là"},          // Indésirables
		{projets, "2", "porte déjà ce nom"},             // a Projets is there
		{projets, targetRoot, "ne peut pas aller là"},   // already there
		{projets, "5", "porte déjà ce nom"},             // a projets is there
		{inboxProjets, targetRoot, "porte déjà ce nom"}, // a Projets is there
		{inboxProjets, "2", "ne peut pas aller là"},     // already there
		{old, clients, "ne se déplace pas"},             // in the trash
		{projets, "inconnu", "ne peut pas aller là"},
		{"2", projets, "ne se déplace pas"},
		{"t-1", projets, "ne se déplace pas"},
	} {
		res, body := sendScript(t, h, "/ng/dossiers/"+c.id+"/deplacer", "/ng/d/2", url.Values{"vers": {c.to}})
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, c.why) {
			t.Errorf("%s vers %s : code %d, %q", c.id, c.to, res.StatusCode, body)
		}
	}
	// A name taken at the place, when the server is the one to say it.
	if err := account.CreateFolder(ctx, "Clients", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := account.MoveFolder(ctx, clients, ""); err == nil {
		t.Error("deux Clients à la racine")
	}
	// Back to the root.
	if res, _ := sendScript(t, h, "/ng/dossiers/"+year+"/deplacer", "/ng/d/2", url.Values{"vers": {targetRoot}}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("2026 vers la racine : code %d", res.StatusCode)
	}
	if f := folder(t, account, "2026"); f.Path != "/2026" || f.Depth != 0 {
		t.Errorf("2026 à la racine : %q, profondeur %d", f.Path, f.Depth)
	}
	r := httptest.NewRequest(http.MethodPost, "/ng/dossiers/"+year+"/deplacer", strings.NewReader("vers="+projets))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || folder(t, account, "2026").Path != "/2026" {
		t.Errorf("sans jeton : code %d", w.Code)
	}

	// The menu offers it, and the column lets it be dragged, onto the « Dossiers » title too.
	if _, body := get(t, h, "/ng/palette?mode=dossier&dossier="+projets, nil); !strings.Contains(body, `data-action="dossier-deplacer"`) {
		t.Error("« Déplacer ce dossier… » absent du menu")
	}
	_, body := get(t, h, "/ng/d/2", nil)
	if !strings.Contains(body, `draggable="true" data-dossier-mobile="`+projets+`"`) || !strings.Contains(body, "data-depot-racine") {
		t.Error("dossier à glisser absent de la colonne")
	}
	if strings.Contains(body, `data-dossier-mobile="2"`) {
		t.Error("Boîte de réception à glisser")
	}
}

func mustFolders(t *testing.T, s interface {
	Folders(context.Context) ([]mail.Folder, error)
}) []mail.Folder {
	t.Helper()
	l, err := s.Folders(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// refusingMoves is an account whose server refuses every move, as Zimbra does for a right it does
// not have.
type refusingMoves struct{ *demo.Store }

func (refusingMoves) MoveFolder(context.Context, string, string) error {
	return fmt.Errorf("FolderAction : %w", mail.ErrRefused)
}

func TestMoveFolderServerRefuses(t *testing.T) {
	account := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	if err := account.CreateFolder(t.Context(), "Clients", "", ""); err != nil {
		t.Fatal(err)
	}
	s, err := New(refusingMoves{account}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	res, body := sendScript(t, s.Handler(), "/ng/dossiers/"+folder(t, account, "Clients").ID+"/deplacer", "/ng/d/2", url.Values{"vers": {"257"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "ne peut pas aller là") {
		t.Errorf("code %d, %q", res.StatusCode, body)
	}
}
