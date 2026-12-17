// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The task list offers its selection as the contacts' do: a tick on each task, the bar that acts
// on them, as far as the list allows; neither the trash nor a list in it.
func TestTasksSelectionOffered(t *testing.T) {
	_, h := serverAccount(t)
	_, page := get(t, h, "/ng/taches/l/15", nil)
	for _, want := range []string{`data-taches="/ng/taches/l/15" data-liste="15"`, `<div id="lot" class="lot" hidden>`,
		`<input class="coche" type="checkbox" value="t2" aria-label="Sélectionner : Rappeler Claire pour le contrat" data-coche>`,
		`data-lot-taches="terminer"`, `data-lot-taches="imprimer"`, `data-lot-taches="etiqueter"`, `data-lot-taches="deplacer"`, `data-lot-taches="trash"`} {
		if !strings.Contains(page, want) {
			t.Errorf("liste : manque %s", want)
		}
	}
	// Neither the trash, a task in it, nor a list put in it.
	account, h := serverAccount(t)
	if err := account.TrashTask(t.Context(), "t5"); err != nil {
		t.Fatal(err)
	}
	if _, page := get(t, h, "/ng/taches/l/3", nil); !strings.Contains(page, "Trier les archives du service") || strings.Contains(page, "data-coche") ||
		strings.Contains(page, `id="lot"`) || strings.Contains(page, "data-taches") {
		t.Error("corbeille : pas de sélection")
	}
	if _, page := get(t, serverWith(t, trashedList{serverStore(t)}), "/ng/taches/l/259", nil); !strings.Contains(page, "Prendre rendez-vous chez le dentiste") ||
		strings.Contains(page, "data-coche") || strings.Contains(page, "data-taches") {
		t.Error("une liste à la corbeille : pas de sélection")
	}
	// A list shared for reading: printing only.
	ro := serverWith(t, sharedList{serverStore(t), "r"})
	if _, page := get(t, ro, "/ng/taches/l/15", nil); !strings.Contains(page, `data-lot-taches="imprimer"`) || strings.Contains(page, `data-lot-taches="terminer"`) ||
		strings.Contains(page, `data-lot-taches="etiqueter"`) || strings.Contains(page, `data-lot-taches="deplacer"`) || strings.Contains(page, `data-lot-taches="trash"`) {
		t.Error("en lecture seule : imprimer seulement")
	}
	// Shared with the right to add, not to delete: everything but moving it out.
	rw := serverWith(t, sharedList{serverStore(t), "rwi"})
	if _, page := get(t, rw, "/ng/taches/l/15", nil); !strings.Contains(page, `data-lot-taches="terminer"`) || !strings.Contains(page, `data-lot-taches="etiqueter"`) ||
		strings.Contains(page, `data-lot-taches="deplacer"`) || strings.Contains(page, `data-lot-taches="trash"`) {
		t.Error("sans droit de suppression : ni déplacer ni supprimer")
	}
}

// trashedList is an account whose list 259 lies in the trash.
type trashedList struct{ *demo.Store }

func (s trashedList) ListsTasks(ctx context.Context) ([]mail.Folder, error) {
	l, err := s.Store.ListsTasks(ctx)
	for i := range l {
		if l[i].ID == "259" {
			l[i].Trash = true
		}
	}
	return l, err
}

// serverStore is a demo account, on serverAccount's day.
func serverStore(*testing.T) *demo.Store {
	return demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
}

// sharedList is an account whose list « Tâches » comes from a share, with those rights.
type sharedList struct {
	*demo.Store
	rights string
}

func (s sharedList) ListsTasks(ctx context.Context) ([]mail.Folder, error) {
	l, err := s.Store.ListsTasks(ctx)
	for i := range l {
		if l[i].ID == mail.TaskList {
			l[i].Share, l[i].Rights, l[i].Owner = true, s.rights, "autre@exemple.fr"
		}
	}
	return l, err
}

// said reads what the answer announces.
func said(res *http.Response) string {
	var a struct {
		Said string `json:"annoncer"`
	}
	_ = json.Unmarshal([]byte(res.Header.Get("HX-Trigger")), &a)
	return a.Said
}

// sendFrom posts as the page's script does from an address: the open task and the filter come
// from it.
func sendFrom(t *testing.T, h http.Handler, target, page string, form url.Values) (*http.Response, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-CSRF-Token", tokenTest)
	r.Header.Set("HX-Request", "true")
	r.Header.Set("HX-Current-URL", "http://exemple.test"+page)
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body, _ := io.ReadAll(w.Result().Body)
	return w.Result(), string(body)
}

// Several tasks at once, through a task's action address: completed, tagged, moved, put in the
// trash; the list comes back, and the open task closes when it leaves.
func TestTasksSelectionActs(t *testing.T) {
	account, h := serverAccount(t)
	ctx := t.Context()
	task := func(id string) *mail.Task {
		t.Helper()
		x, err := account.Task(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	res, body := sendFrom(t, h, "/ng/taches/l/15/t/t2,t3/action", "/ng/taches/l/15", url.Values{"op": {"terminer"}, "fait": {"1"}})
	if res.StatusCode != http.StatusOK || task("t2").Status != mail.StatusDone || task("t3").Status != mail.StatusDone || said(res) != "2 tâches mises à jour." ||
		!strings.Contains(body, `id="lignes"`) {
		t.Errorf("terminer : %d %v %s", res.StatusCode, res.Header, body)
	}
	res, _ = sendFrom(t, h, "/ng/taches/l/15/t/t4,t5/action", "/ng/taches/l/15", url.Values{"op": {"tag"}, "cible": {"Planning"}})
	for _, id := range []string{"t4", "t5"} {
		if !slices.ContainsFunc(task(id).Tags, func(g mail.Tag) bool { return g.Name == "Planning" }) {
			t.Errorf("%s étiquetée : %+v", id, task(id).Tags)
		}
	}
	if said(res) != "Étiquette posée sur 2 tâches." {
		t.Errorf("étiqueter : %v", res.Header)
	}
	// The open task among those tagged stays open.
	if res, _ := sendFrom(t, h, "/ng/taches/l/15/t/t4,t5/action", "/ng/taches/l/15/t/t4", url.Values{"op": {"!tag"}, "cible": {"Planning"}}); res.Header.Get("HX-Push-Url") != "" {
		t.Errorf("la fiche ouverte reste : %v", res.Header)
	}
	res, _ = sendFrom(t, h, "/ng/taches/l/15/t/t4,t5/action", "/ng/taches/l/15/t/t5", url.Values{"op": {"move"}, "cible": {"259"}})
	if task("t4").ListID != "259" || task("t5").ListID != "259" || res.Header.Get("HX-Push-Url") != "/ng/taches/l/15" || said(res) != "2 tâches déplacées." {
		t.Errorf("déplacer : %s %s %v", task("t4").ListID, task("t5").ListID, res.Header)
	}
	res, _ = sendFrom(t, h, "/ng/taches/l/259/t/t4,t7/action", "/ng/taches/l/259", url.Values{"op": {"trash"}})
	if task("t4").ListID != mail.ListTrashTasks || task("t7").ListID != mail.ListTrashTasks || said(res) != "2 tâches mises à la corbeille." {
		t.Errorf("corbeille : %v", res.Header)
	}
	// In a share, the trash is its owner's, for several tasks too.
	shared := serverWith(t, sharedList{serverStore(t), "rwid"})
	if res, _ := sendFrom(t, shared, "/ng/taches/l/15/t/t2,t3/action", "/ng/taches/l/15", url.Values{"op": {"trash"}}); said(res) != "2 tâches mises à la corbeille de son propriétaire." {
		t.Errorf("partage : %q", said(res))
	}
	if res, _ := sendFrom(t, shared, "/ng/taches/l/15/t/t4/action", "/ng/taches/l/15", url.Values{"op": {"trash"}}); said(res) != "Tâche mise à la corbeille de son propriétaire." {
		t.Errorf("partage, une tâche : %q", said(res))
	}
	// One task, as before.
	if res, _ := sendFrom(t, h, "/ng/taches/l/15/t/t1/action", "/ng/taches/l/15", url.Values{"op": {"trash"}}); said(res) != "Tâche mise à la corbeille." {
		t.Errorf("une tâche : %v", res.Header)
	}
	// Unreadable, too large, or what goes one at a time: refused before the server is asked.
	for _, c := range []struct{ ids, op string }{{"t5,,t6", "trash"}, {",t5", "trash"}, {strings.Repeat("t5,", maxSelectedTasks) + "t6", "trash"},
		{"t4,t7", "restaurer"}, {"t4,t7", "delete"}} {
		if res, _ := sendFrom(t, h, "/ng/taches/l/15/t/"+c.ids+"/action", "/ng/taches/l/15", url.Values{"op": {c.op}}); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%.20s… %s : %d", c.ids, c.op, res.StatusCode)
		}
	}
	if task("t5").ListID != "259" || task("t6").ListID != mail.TaskList {
		t.Error("refusées : rien n'a bougé")
	}
}

// Printing the selection: those tasks alone, done or not, said in the title.
func TestTasksSelectionPrinted(t *testing.T) {
	_, h := serverAccount(t)
	res, page := get(t, h, "/ng/taches/l/15/imprimer?t=t6,t2", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(page, "Commander les badges") || !strings.Contains(page, "Rappeler Claire pour le contrat") ||
		strings.Contains(page, "Envoyer le bilan du trimestre") || !strings.Contains(page, "Tâches · 2 tâches") {
		t.Errorf("sélection : %d %s", res.StatusCode, page)
	}
	if _, page := get(t, h, "/ng/taches/l/15/imprimer?t=t2", nil); !strings.Contains(page, "Tâches · 1 tâche<") {
		t.Error("une tâche : au singulier")
	}
	if res, _ := get(t, h, "/ng/taches/l/15/imprimer?t="+strings.Repeat("t1,", maxSelectedTasks)+"t2", nil); res.StatusCode != http.StatusBadRequest {
		t.Errorf("trop grande : %d", res.StatusCode)
	}
	if _, page := get(t, h, "/ng/taches/l/15/imprimer", nil); !strings.Contains(page, "Envoyer le bilan du trimestre") || strings.Contains(page, "Commander les badges") {
		t.Error("sans sélection : les tâches à faire, comme avant")
	}
}
