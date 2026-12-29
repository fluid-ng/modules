// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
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

// orderDemo is a source that keeps an order of its own for the folders: the personal folders of the root, in the order the demo gives
// them, each with the neighbours it has; a move is only noted.
type orderDemo struct {
	*demo.Store
	moves *[]string
}

func (o orderDemo) Folders(ctx context.Context) ([]mail.Folder, error) {
	all, err := o.Store.Folders(ctx)
	var roots []int
	for i, f := range all {
		if f.Icon == "folder" && f.Depth == 0 && !f.Trash {
			roots = append(roots, i)
		}
	}
	for n, i := range roots {
		all[i].CanMoveUp, all[i].CanMoveDown = n > 0, n < len(roots)-1
	}
	return all, err
}

func (o orderDemo) ReorderFolder(_ context.Context, id string, delta int) (mail.Placement, error) {
	*o.moves = append(*o.moves, id+":"+map[int]string{-1: "up", 1: "down"}[delta])
	return mail.Placement{Name: "Clients", Position: 2, Total: 3}, nil
}

func orderServer(t *testing.T) (*demo.Store, http.Handler, *[]string) {
	t.Helper()
	account := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	var moves []string
	s, err := New(orderDemo{account, &moves}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return account, s.Handler(), &moves
}

// A source that orders its folders offers « Monter » and « Descendre » where the folder has a neighbour to pass, and says the place it
// is at after the move; a source that sorts them by name offers neither, and the route refuses.
func TestAFolderMovesUpAndDownWhereTheSourceKeepsAnOrder(t *testing.T) {
	account, h, moves := orderServer(t)
	for _, n := range []string{"Ordre A", "Ordre B", "Ordre C"} {
		if err := account.CreateFolder(t.Context(), n, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	all, err := orderDemo{account, moves}.Folders(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var roots []mail.Folder
	for _, f := range all {
		if f.Icon == "folder" && f.Depth == 0 && !f.Trash {
			roots = append(roots, f)
		}
	}
	if len(roots) < 3 {
		t.Fatalf("%d personal folders at the root", len(roots))
	}
	first, middle, last := roots[0].ID, roots[1].ID, roots[len(roots)-1].ID
	menu := func(id string) string {
		_, body := get(t, h, "/ng/palette?mode=dossier&dossier="+id, nil)
		return body
	}
	for _, c := range []struct {
		id       string
		up, down bool
	}{{first, false, true}, {middle, true, true}, {last, true, false}} {
		body := menu(c.id)
		if got := strings.Contains(body, `data-action="folder-up"`); got != c.up {
			t.Errorf("%s : « Monter » %v, attendu %v", c.id, got, c.up)
		}
		if got := strings.Contains(body, `data-action="folder-down"`); got != c.down {
			t.Errorf("%s : « Descendre » %v, attendu %v", c.id, got, c.down)
		}
	}
	res, body := sendScript(t, h, "/ng/dossiers/"+middle+"/ordre", "/ng/d/2", url.Values{"sens": {"haut"}})
	if res.StatusCode != http.StatusOK || body != "« Clients » est maintenant le dossier 2 sur 3." {
		t.Errorf("monter : code %d, %q", res.StatusCode, body)
	}
	if res, _ := sendScript(t, h, "/ng/dossiers/"+middle+"/ordre", "/ng/d/2", url.Values{"sens": {"bas"}}); res.StatusCode != http.StatusOK {
		t.Errorf("descendre : code %d", res.StatusCode)
	}
	if want := []string{middle + ":up", middle + ":down"}; strings.Join(*moves, ",") != strings.Join(want, ",") {
		t.Errorf("le dossier a reçu %v, attendu %v", *moves, want)
	}
	for _, c := range []struct {
		id, sens string
		code     int
	}{
		{middle, "", http.StatusBadRequest},
		{middle, "droite", http.StatusBadRequest},
		{"2", "haut", http.StatusUnprocessableEntity}, // Boîte de réception : pas un dossier qu'on range
		{"inconnu", "haut", http.StatusNotFound},      // pas un dossier
	} {
		if res, body := sendScript(t, h, "/ng/dossiers/"+c.id+"/ordre", "/ng/d/2", url.Values{"sens": {c.sens}}); res.StatusCode != c.code {
			t.Errorf("%s %q : code %d (%q), attendu %d", c.id, c.sens, res.StatusCode, body, c.code)
		}
	}
	// Without the check value of the form, nothing moves.
	n := len(*moves)
	r := httptest.NewRequest(http.MethodPost, "/ng/dossiers/"+middle+"/ordre", strings.NewReader("sens=haut"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || len(*moves) != n {
		t.Errorf("sans jeton : code %d, %d déplacements de plus", w.Code, len(*moves)-n)
	}
}

func TestASourceThatSortsFoldersByNameOffersNoOrder(t *testing.T) {
	account, h := serverAccount(t)
	if err := account.CreateFolder(t.Context(), "Ordre A", "", ""); err != nil {
		t.Fatal(err)
	}
	id := folder(t, account, "Ordre A").ID
	_, body := get(t, h, "/ng/palette?mode=dossier&dossier="+id, nil)
	if strings.Contains(body, "folder-up") || strings.Contains(body, "folder-down") {
		t.Error("« Monter » ou « Descendre » offert sans ordre à garder")
	}
	if res, _ := sendScript(t, h, "/ng/dossiers/"+id+"/ordre", "/ng/d/2", url.Values{"sens": {"haut"}}); res.StatusCode == http.StatusOK {
		t.Errorf("la route répond %d sans source qui ordonne", res.StatusCode)
	}
}
