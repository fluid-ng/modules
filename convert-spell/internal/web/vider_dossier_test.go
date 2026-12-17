// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// countIn is how many mails a folder holds.
func countIn(t *testing.T, s *demo.Store, id string) int {
	t.Helper()
	l, err := s.Folders(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(l, func(f mail.Folder) bool { return f.ID == id }); i >= 0 {
		return l[i].Count
	}
	return -1
}

// « Vider ce dossier » on a folder of the account that holds mail, its count carried to the
// confirmation; never Boîte de réception, Envoyés, Brouillons, a share, what lies in the trash, nor
// an empty folder.
func TestEmptyFolderOffered(t *testing.T) {
	s, h := serverAccount(t)
	ctx := mail.WithMessages(t.Context(), true)
	// Two mails of the inbox into Projets.
	ids, _, _ := s.FolderMessages(ctx, "2", "", 2)
	if err := s.Act(ctx, strings.Join(ids, ","), mail.Move, "257"); err != nil {
		t.Fatal(err)
	}
	n := countIn(t, s, "257")
	_, body := get(t, h, "/ng/palette?mode=dossier&dossier=257", nil)
	if n < 2 || !strings.Contains(body, `data-action="dossier-vider-mails" data-id="257" data-nom="Projets" data-nombre="`+strconv.Itoa(n)+`"`) || !strings.Contains(body, "Vider ce dossier") {
		t.Errorf("Projets (%d mails) : %.600s", n, body)
	}
	for _, id := range []string{"2", "5", "6", "3", "4"} {
		if _, body := get(t, h, "/ng/palette?mode=dossier&dossier="+id, nil); strings.Contains(body, "dossier-vider-mails") {
			t.Errorf("%s : pas de « Vider ce dossier »", id)
		}
	}
	// An empty folder has nothing to empty.
	if err := s.CreateFolder(t.Context(), "Vide", "", ""); err != nil {
		t.Fatal(err)
	}
	empty := folder(t, s, "Vide")
	if _, body := get(t, h, "/ng/palette?mode=dossier&dossier="+empty.ID, nil); strings.Contains(body, "dossier-vider-mails") {
		t.Error("un dossier vide : rien à vider")
	}
	// A share: its owner's mail would go for good.
	for _, f := range []mail.Folder{{ID: "zid:257", Icon: "folder", Count: 3, Share: true}, {ID: "302", Icon: "folder", Count: 3, Share: true}, {ID: "300", Icon: "user", Count: 3, Share: true, Link: true},
		{ID: "301", Icon: "folder", Count: 3, Trash: true}, {ID: "t-x", Icon: "tag", Count: 3, IsTag: true}, {ID: "archive", Icon: "archive", Count: 3},
		{ID: "10", Icon: "folder", Count: 3, View: "appointment"}} {
		if emptiable(f) {
			t.Errorf("%+v : pas à vider", f)
		}
	}
	if !emptiable(mail.Folder{ID: "300", Icon: "archive", Count: 1}) || !emptiable(mail.Folder{ID: "258", Icon: "folder", Count: 1}) {
		t.Error("Archives, un dossier personnel : à vider")
	}
}

// Emptying takes the folder's mails for good, never its subfolders; refused where it is not offered.
func TestEmptyFolder(t *testing.T) {
	s, h := serverAccount(t)
	ctx := mail.WithMessages(t.Context(), true)
	ids, _, _ := s.FolderMessages(ctx, "2", "", 3)
	if err := s.CreateFolder(t.Context(), "Sous", "257", ""); err != nil {
		t.Fatal(err)
	}
	sub := folder(t, s, "Sous")
	if err := s.Act(ctx, strings.Join(ids[:2], ","), mail.Move, "257"); err != nil {
		t.Fatal(err)
	}
	if err := s.Act(ctx, ids[2], mail.Move, sub.ID); err != nil {
		t.Fatal(err)
	}
	res, _ := sendScript(t, h, "/ng/dossiers/257/action", "/ng/d/257", url.Values{"op": {"empty"}})
	if res.StatusCode != http.StatusNoContent || countIn(t, s, "257") != 0 || countIn(t, s, sub.ID) != 1 {
		t.Errorf("vider Projets : %d ; Projets %d, Sous %d", res.StatusCode, countIn(t, s, "257"), countIn(t, s, sub.ID))
	}
	// Now empty, Projets is refused like the folders never offered.
	for _, id := range []string{"257", "2", "5", "6"} {
		if res, _ := sendScript(t, h, "/ng/dossiers/"+id+"/action", "/ng/d/2", url.Values{"op": {"empty"}}); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("vider %s : %d", id, res.StatusCode)
		}
	}
	if countIn(t, s, "2") == 0 {
		t.Error("la boîte de réception est restée")
	}
}
