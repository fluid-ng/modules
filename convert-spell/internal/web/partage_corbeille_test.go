// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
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

// binStore keeps what the front asks Act; a share's items are taken as the server would, the
// account's go to the demo. The account has Claire's inbox mounted (261) and its subfolder.
type binStore struct {
	*demo.Store
	acts *[]string
}

func (s binStore) Act(ctx context.Context, id string, a mail.Action, target string) error {
	*s.acts = append(*s.acts, strings.TrimSpace(string(a)+" "+id+" "+target))
	if strings.Contains(id, ":") {
		return nil
	}
	return s.Store.Act(ctx, id, a, target)
}

func (s binStore) Folders(ctx context.Context) ([]mail.Folder, error) {
	l, err := s.Store.Folders(ctx)
	return append(l,
		mail.Folder{ID: sharedInbox, Name: "Claire", Icon: "user", Share: true, Link: true, Remote: ownerShare + ":2", Owner: "claire.martin@exemple.fr"},
		mail.Folder{ID: ownerShare + ":258", Name: "Dossiers", Icon: "folder", Depth: 1, Share: true, Owner: "claire.martin@exemple.fr"}), err
}

func serverBin(t *testing.T) (*[]string, http.Handler) {
	t.Helper()
	acts := &[]string{}
	s, err := New(binStore{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), acts: acts}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return acts, s.Handler()
}

// actFrom posts an action as the list does, from a folder or a search's row (its folder in the
// address), the search in r.
func actFrom(t *testing.T, h http.Handler, folder, ids string, form url.Values) (*http.Response, string) {
	t.Helper()
	form.Set("csrf", tokenTest)
	form.Set("liste", "1")
	form.Set("r", "est:tout")
	return submit(t, h, http.MethodPost, "/ng/d/"+folder+"/m/"+ids+"/action", map[string]string{cookieCSRF: tokenTest}, form,
		map[string]string{"HX-Request": "true"})
}

// A share's mail put in the trash, or junk, goes to its owner's, which the share does not open:
// no Annuler, whatever it was done from (a search's row, which says its owner's folder; the mounted
// share; a search's selection), and the browser is told why. The account's own keep their undo; a
// share's moved inside the share from the mounted folder keeps it too.
func TestShareBinNoUndo(t *testing.T) {
	acts, h := serverBin(t)
	for _, c := range []struct {
		folder, ids, op, target, folders string
		n                                float64
	}{
		{ownerShare + ":2", ownerShare + ":300", "trash", "", "", 1},
		{sharedInbox, ownerShare + ":300", "trash", "", "", 1},
		{sharedInbox, ownerShare + ":300", "spam", "", "", 1},
		{ownerShare + ":258", ownerShare + ":301", "spam", "", "", 1},
		{searchList, "1," + ownerShare + ":300", "trash", "", "2," + ownerShare + ":2", 2},
	} {
		*acts = nil
		form := url.Values{"op": {c.op}}
		if c.folders != "" {
			form.Set("dossiers", c.folders)
		}
		res, body := actFrom(t, h, c.folder, c.ids, form)
		said := trigger(t, res, "sansretour")
		if res.StatusCode != http.StatusOK || trigger(t, res, "annuler") != nil || said == nil || said["n"] != c.n || said["op"] != c.op || len(*acts) == 0 {
			t.Errorf("%s %s depuis %s : %d, annonce %v, actions %q\n%.300s", c.op, c.ids, c.folder, res.StatusCode, said, *acts, body)
		}
	}
	res, _ := actFrom(t, h, "2", "1", url.Values{"op": {"trash"}})
	if u := trigger(t, res, "annuler"); u == nil || u["dossier"] != "2" || trigger(t, res, "sansretour") != nil {
		t.Errorf("le compte : %v", u)
	}
	res, _ = actFrom(t, h, sharedInbox, ownerShare+":300", url.Values{"op": {"move"}, "cible": {ownerShare + ":258"}})
	if u := trigger(t, res, "annuler"); u == nil || u["dossier"] != sharedInbox || trigger(t, res, "sansretour") != nil {
		t.Errorf("déplacé dans le partage : %v", u)
	}
	// From a search's row, its owner's folder is not the account's: nothing to undo into it.
	res, _ = actFrom(t, h, ownerShare+":2", ownerShare+":300", url.Values{"op": {"move"}, "cible": {ownerShare + ":258"}})
	if res.StatusCode != http.StatusOK || trigger(t, res, "annuler") != nil || trigger(t, res, "sansretour") != nil {
		t.Errorf("déplacé depuis une recherche : %d %s", res.StatusCode, res.Header.Get("HX-Trigger"))
	}
}

// Put back, a share's mail goes back into the share only: into a folder of the account's own (the
// inbox an earlier row gave), it would leave its owner's mailbox; refused, nothing asked.
func TestShareRestoreStaysInShare(t *testing.T) {
	acts, h := serverBin(t)
	for _, c := range [][2]string{{"2", "2"}, {"2", "257"}, {sharedInbox, "2"}, {ownerShare + ":2", "999"}} {
		*acts = nil
		res, body := actFrom(t, h, c[0], ownerShare+":300", url.Values{"op": {"restaurer"}, "cible": {c[1]}})
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Un mail d’un partage se remet en place depuis le dossier partagé.") || len(*acts) != 0 {
			t.Errorf("%s vers %s : %d, actions %q", c[0], c[1], res.StatusCode, *acts)
		}
	}
	for _, c := range [][2]string{{sharedInbox, sharedInbox}, {ownerShare + ":258", ownerShare + ":258"}, {sharedInbox, ownerShare + ":2"}} {
		*acts = nil
		res, _ := actFrom(t, h, c[0], ownerShare+":300", url.Values{"op": {"restaurer"}, "cible": {c[1]}})
		if res.StatusCode != http.StatusOK || !slices.Equal(*acts, []string{"restaurer " + ownerShare + ":300 " + c[1]}) {
			t.Errorf("%s vers %s : %d, actions %q", c[0], c[1], res.StatusCode, *acts)
		}
	}
	// The account's own mail is put back as before, into its folder.
	*acts = nil
	if res, _ := actFrom(t, h, "2", "1", url.Values{"op": {"restaurer"}, "cible": {"2"}}); res.StatusCode != http.StatusOK || len(*acts) != 1 {
		t.Errorf("le compte : %d, actions %q", res.StatusCode, *acts)
	}
}
