// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// actsStore keeps, in order, what the front asks Act, and can fail one action. A mail folder
// shared with the account is added to the demo's: 261, Claire's inbox.
type actsStore struct {
	*demo.Store
	acts   *[]string
	failOn mail.Action
}

const sharedInbox = "261"

func (s actsStore) Act(ctx context.Context, id string, a mail.Action, target string) error {
	*s.acts = append(*s.acts, strings.TrimSpace(string(a)+" "+id+" "+target))
	if a == s.failOn {
		return errors.New("panne")
	}
	return s.Store.Act(ctx, id, a, target)
}

func (s actsStore) Folders(ctx context.Context) ([]mail.Folder, error) {
	l, err := s.Store.Folders(ctx)
	return append(l, mail.Folder{ID: sharedInbox, Name: "Claire", Share: true, Link: true,
		Remote: "7b9f2f7b-69bf-4b03-8744-3d6df5e84e26:2", Owner: "claire.martin@exemple.fr"}), err
}

func serverActs(t *testing.T, failOn mail.Action) (*demo.Store, *[]string, http.Handler) {
	t.Helper()
	account := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	acts := &[]string{}
	s, err := New(actsStore{Store: account, acts: acts, failOn: failOn}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return account, acts, s.Handler()
}

// searchAct posts an action on a search's selection, as front.js does: each row's folder in
// dossiers, the search in r.
func searchAct(t *testing.T, h http.Handler, ids string, form url.Values) (*http.Response, string) {
	t.Helper()
	form.Set("csrf", tokenTest)
	form.Set("liste", "1")
	form.Set("r", "est:tout")
	return submit(t, h, http.MethodPost, "/ng/d/recherche/m/"+ids+"/action", map[string]string{cookieCSRF: tokenTest}, form,
		map[string]string{"HX-Request": "true"})
}

func trigger(t *testing.T, res *http.Response, name string) map[string]any {
	t.Helper()
	var m map[string]map[string]any
	if h := res.Header.Get("HX-Trigger"); h != "" {
		if err := json.Unmarshal([]byte(h), &m); err != nil {
			t.Fatalf("HX-Trigger %q : %v", h, err)
		}
	}
	return m[name]
}

// A search's list offers the same selection as a folder's: a box per row.
func TestSearchListSelectable(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/recherche?q=formation", nil)
	if !strings.Contains(body, `data-coche>`) || !strings.Contains(body, `data-dossier-conv="2"`) {
		t.Errorf("la liste d'une recherche sans case :\n%.600s", body)
	}
}

// A search's selection is acted on folder by folder, each as from its own list, in the order of
// the rows; the groups do not mix, and the list comes back once.
func TestSearchSelectionByFolder(t *testing.T) {
	_, acts, h := serverActs(t, "")
	res, _ := searchAct(t, h, "1,4,2", url.Values{"op": {"flag"}, "dossiers": {"2,257,2"}})
	if res.StatusCode != http.StatusOK || !slices.Equal(*acts, []string{"flag 1,2", "flag 4"}) {
		t.Errorf("%d, actions %q", res.StatusCode, *acts)
	}
	// The open one, part of it, gets its button back acting from its own folder, as its others do.
	res, body := searchAct(t, h, "1,4", url.Values{"op": {"!flag"}, "dossiers": {"2,257"}, "ouverte": {"4"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `"/ng/d/257/m/4/action"`) || strings.Contains(body, "/ng/d/recherche/m/4/action") {
		t.Errorf("bouton de l'ouverte : %d\n%.600s", res.StatusCode, body)
	}
	// What does not say each row's folder, or says it badly, is refused before anything.
	for _, folders := range []string{"", "2", "2,257", "2,257,2,2", "2,recherche,2", "2,../3,2", "2,flag,2", "2,,2"} {
		*acts = nil
		res, _ := searchAct(t, h, "1,4,2", url.Values{"op": {"flag"}, "dossiers": {folders}})
		if res.StatusCode != http.StatusBadRequest || len(*acts) != 0 {
			t.Errorf("dossiers %q : %d, actions %q", folders, res.StatusCode, *acts)
		}
	}
}

// One group refused, the whole selection is: nothing is done, and it says why. A share's item is
// known by its identifier as well as by its folder: in a search by message, its row gives its
// owner's folder (« 2 ») as if it were ours.
func TestSearchSelectionRefusedWhole(t *testing.T) {
	_, acts, h := serverActs(t, "")
	owner := "7b9f2f7b-69bf-4b03-8744-3d6df5e84e26"
	for _, c := range []struct{ ids, folders, op, why string }{
		{"1," + owner + ":300", "2,2", "archive", "L’archivage n’est pas proposé dans un dossier partagé."},
		{"1," + owner + ":300", "2," + sharedInbox, "archive", "L’archivage n’est pas proposé dans un dossier partagé."},
		{"1,4", "2," + sharedInbox, "archive", "L’archivage n’est pas proposé dans un dossier partagé."},
		{"1,4", "2,257", "delete", "Seul ce qui est dans la corbeille peut être supprimé définitivement."},
		{"1," + owner + ":300", "2,3", "trash", "Un mail d’un partage ne se supprime pas définitivement d’ici."},
		{"1," + owner + ":300", "2,2", "restaurer", "Un mail d’un partage se remet en place depuis le dossier partagé."},
	} {
		*acts = nil
		res, body := searchAct(t, h, c.ids, url.Values{"op": {c.op}, "dossiers": {c.folders}, "definitif": {"1"}})
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, c.why) || len(*acts) != 0 {
			t.Errorf("%s %s (%s) : %d, actions %q\n%.300s", c.op, c.ids, c.folders, res.StatusCode, *acts, body)
		}
	}
	// From a folder too, a share's item does not go to the account's archives.
	*acts = nil
	res, _ := submit(t, h, http.MethodPost, "/ng/d/2/m/"+owner+":300/action", map[string]string{cookieCSRF: tokenTest},
		url.Values{"op": {"archive"}, "csrf": {tokenTest}}, map[string]string{"HX-Request": "true"})
	if res.StatusCode != http.StatusUnprocessableEntity || len(*acts) != 0 {
		t.Errorf("archivage d'un élément d'un partage depuis 2 : %d, actions %q", res.StatusCode, *acts)
	}
}

// # on a search's selection that has some of the trash: as Classic (ZmList.deleteItems), that part
// goes for good and the rest to the trash, once asked. Asked first, nothing done; then the trash of
// the rest first, what can be undone, then the final delete of the trash's part, whose identifiers
// were set aside before the first call: the conversation just put in the trash is not deleted with
// them. If the final delete fails, the rest is in the trash, nothing is lost for good.
func TestSearchTrashWithTrashed(t *testing.T) {
	account, acts, h := serverActs(t, "")
	ctx := context.Background()
	if err := account.Act(ctx, "5", mail.Trash, ""); err != nil {
		t.Fatal(err)
	}
	res, _ := searchAct(t, h, "1,5", url.Values{"op": {"trash"}, "dossiers": {"2,3"}})
	ask := trigger(t, res, "definitif")
	if res.StatusCode != http.StatusNoContent || ask == nil || ask["ids"] != "1,5" || ask["n"] != 1.0 || ask["autres"] != 1.0 || len(*acts) != 0 {
		t.Fatalf("sans confirmation : %d %v, actions %q", res.StatusCode, ask, *acts)
	}
	res, _ = searchAct(t, h, "1,5", url.Values{"op": {"trash"}, "dossiers": {"2,3"}, "definitif": {"1"}})
	gone := trigger(t, res, "detruit")
	if res.StatusCode != http.StatusOK || !slices.Equal(*acts, []string{"trash 1", "delete 5"}) || gone["n"] != 1.0 || gone["corbeille"] != 1.0 {
		t.Errorf("confirmé : %d, actions %q, %v", res.StatusCode, *acts, gone)
	}
	if th, err := account.Thread(ctx, "1", "3"); err != nil || th == nil {
		t.Errorf("1 mise à la corbeille n'y est plus : %v", err)
	}
	if _, err := account.Thread(ctx, "5", "3"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("5 n'est pas supprimée : %v", err)
	}

	// The final delete fails: the trash of the rest is done, and stays.
	account, acts, h = serverActs(t, mail.Destroy)
	if err := account.Act(ctx, "5", mail.Trash, ""); err != nil {
		t.Fatal(err)
	}
	res, _ = searchAct(t, h, "1,5", url.Values{"op": {"trash"}, "dossiers": {"2,3"}, "definitif": {"1"}})
	if res.StatusCode < 500 || !slices.Equal(*acts, []string{"trash 1", "delete 5"}) {
		t.Errorf("panne de la suppression : %d, actions %q", res.StatusCode, *acts)
	}
	if _, err := account.Thread(ctx, "5", "3"); err != nil {
		t.Errorf("5 perdue malgré la panne : %v", err)
	}

	// All of it in the trash: asked, then deleted for good, nothing else.
	*acts = nil
	res, _ = searchAct(t, h, "5", url.Values{"op": {"trash"}, "dossiers": {"3"}})
	if ask := trigger(t, res, "definitif"); ask == nil || ask["autres"] != 0.0 || len(*acts) != 0 {
		t.Errorf("tout dans la corbeille : %v, actions %q", ask, *acts)
	}
}

// Undone from a search, each goes back to its own folder; one folder alone is undone as from it. A
// share's item found by a search is not offered an undo.
func TestSearchUndoByFolder(t *testing.T) {
	_, acts, h := serverActs(t, "")
	res, _ := searchAct(t, h, "1,4", url.Values{"op": {"archive"}, "dossiers": {"2,257"}})
	undo := trigger(t, res, "annuler")
	if undo == nil || undo["dossier"] != "recherche" || undo["dossiers"] != "2,257" || undo["ids"] != "1,4" {
		t.Fatalf("annuler : %v", undo)
	}
	*acts = nil
	res, _ = searchAct(t, h, "1,4", url.Values{"op": {"restaurer"}, "cible": {"recherche"}, "dossiers": {"2,257"}})
	if res.StatusCode != http.StatusOK || !slices.Equal(*acts, []string{"restaurer 1 2", "restaurer 4 257"}) {
		t.Errorf("restaurer : %d, actions %q", res.StatusCode, *acts)
	}
	res, _ = searchAct(t, h, "2,3", url.Values{"op": {"archive"}, "dossiers": {"2,2"}})
	if undo := trigger(t, res, "annuler"); undo == nil || undo["dossier"] != "2" || undo["dossiers"] != "" {
		t.Errorf("un seul dossier : %v", undo)
	}
	for _, c := range []struct{ ids, folders string }{{"6,7b9f2f7b-69bf-4b03-8744-3d6df5e84e26:300", "2,2"}} {
		if u, f := undoOf(searchList, mustGroups(t, c.ids, c.folders), c.folders); u != "" || f != "" {
			t.Errorf("%s : %q %q", c.ids, u, f)
		}
	}
}

func mustGroups(t *testing.T, ids, folders string) []actionGroup {
	t.Helper()
	g, ok := groupsOf(searchList, strings.Split(ids, ","), folders)
	if !ok {
		t.Fatalf("%s %s", ids, folders)
	}
	return g
}

// By message, a final delete holds only for what is in the trash, whatever folder the request names:
// a selection gone stale (the message left the trash elsewhere since the list showed it) or a
// forged « 3 », by a folder's route or a search's, deletes nothing. The constraint is the
// server's (MsgAction with tcon « t », TestOpenAndActByMessage), which the demo applies as Zimbra
// does.
func TestFinalDeleteOnlyInTrashByMessage(t *testing.T) {
	account, _, h := serverActs(t, "")
	ctx := mail.WithMessages(context.Background(), true)
	cookies := map[string]string{cookieCSRF: tokenTest, cookieView: "message"}
	there := func(id string) bool { _, err := account.Thread(ctx, id, ""); return err == nil }
	// Stale: in the trash when the list showed it, back in the inbox since.
	if err := account.Act(ctx, "31", mail.Trash, ""); err != nil {
		t.Fatal(err)
	}
	if err := account.Act(ctx, "31", mail.Restore, "2"); err != nil {
		t.Fatal(err)
	}
	res, _ := submit(t, h, http.MethodPost, "/ng/d/3/m/31/action", cookies, url.Values{"op": {"delete"}, "csrf": {tokenTest}}, map[string]string{"HX-Request": "true"})
	if res.StatusCode != http.StatusOK || !there("31") {
		t.Errorf("sélection périmée : 31 supprimé définitivement (%d)", res.StatusCode)
	}
	// Forged: never in the trash, named « 3 » by a search's selection.
	form := url.Values{"op": {"trash"}, "dossiers": {"3"}, "definitif": {"1"}, "csrf": {tokenTest}, "liste": {"1"}, "r": {"est:tout"}}
	res, _ = submit(t, h, http.MethodPost, "/ng/d/recherche/m/32/action", cookies, form, map[string]string{"HX-Request": "true"})
	if res.StatusCode != http.StatusOK || !there("32") {
		t.Errorf("« 3 » forgé : 32 supprimé définitivement (%d)", res.StatusCode)
	}
}
