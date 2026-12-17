// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// sharingRules gives the demo the class of service's sharing settings, or an account the front
// cannot read.
type sharingRules struct {
	*demo.Store
	public, external bool
	unreadable       bool
}

func (s sharingRules) Info(ctx context.Context) (mail.Info, error) {
	i, err := s.Store.Info(ctx)
	i.PublicSharing, i.ExternalSharing = s.public, s.external
	if s.unreadable {
		return mail.Info{PublicSharing: true, ExternalSharing: true}, errors.New("GetInfo")
	}
	return i, err
}

func publicAccess(t *testing.T, s *demo.Store, folder string) []mail.Access {
	t.Helper()
	l, err := s.Access(t.Context(), folder)
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(l, func(a mail.Access) bool { return a.Type != mail.GranteePublic })
}

// A calendar is made public in two steps; then the dialog gives its addresses, and the access
// comes off like any other.
func TestSharePublicCalendar(t *testing.T) {
	s, h := serverAccount(t)
	if _, body := get(t, h, "/ng/partage/258", nil); !strings.Contains(body, "Rendre public…") {
		t.Fatalf("pas d'offre : %.400q", body)
	}
	_, body := sendScript(t, h, "/ng/partage/258/public", "/ng/agenda", url.Values{})
	if !strings.Contains(body, "Rendre <strong>« Équipe »</strong> public") || !strings.Contains(body, `hx-vals='{"op":"oui"}'`) ||
		len(publicAccess(t, s, "258")) != 0 {
		t.Fatalf("première étape : %.600q", body)
	}
	_, body = sendScript(t, h, "/ng/partage/258/public", "/ng/agenda", url.Values{"op": {"oui"}})
	l := publicAccess(t, s, "258")
	if len(l) != 1 || l[0].Rights != mail.ReadRight || !strings.Contains(body, "« Équipe » est public.") || strings.Contains(body, "Rendre public…") {
		t.Fatalf("après : %+v %.600q", l, body)
	}
	for _, link := range []string{"https://exemple.fr/home/camille.bernard@exemple.fr/%C3%89quipe.ics", "https://exemple.fr/home/camille.bernard@exemple.fr/%C3%89quipe.html",
		"webcals://exemple.fr/home/camille.bernard@exemple.fr/%C3%89quipe"} {
		if !strings.Contains(body, `href="`+link+`"`) {
			t.Errorf("lien %s absent", link)
		}
	}
	if !strings.Contains(body, `<span class="acces-nom">Public</span>`) || strings.Contains(body, ">99999999") || strings.Contains(body, "ZgotmplZ") {
		t.Errorf("accès nommé : %.800q", body)
	}
	if _, body = sendScript(t, h, "/ng/partage/258/public", "/ng/agenda", url.Values{"op": {"oui"}}); !strings.Contains(body, "Ce dossier est déjà public.") || len(publicAccess(t, s, "258")) != 1 {
		t.Errorf("deux fois : %.300q", body)
	}
	if _, body = sendScript(t, h, "/ng/partage/258/retirer", "/ng/agenda", url.Values{"zid": {l[0].ID}}); len(publicAccess(t, s, "258")) != 0 || !strings.Contains(body, "Rendre public…") {
		t.Errorf("retrait : %.300q", body)
	}
	if res, _ := submit(t, h, http.MethodPost, "/ng/partage/258/public", map[string]string{cookieCSRF: tokenTest}, url.Values{"op": {"oui"}}, nil); res.StatusCode != http.StatusForbidden ||
		len(publicAccess(t, s, "258")) != 0 {
		t.Errorf("sans jeton : %d", res.StatusCode)
	}
}

// Mail, contacts and tasks are never made public; nor anything when the class of service does not
// allow it, or when the account's settings cannot be read. The request alone changes nothing.
func TestSharePublicRefused(t *testing.T) {
	s, h := serverAccount(t)
	for _, folder := range []string{"2", "257", mail.AddressBookContacts, mail.TaskList} {
		if _, body := get(t, h, "/ng/partage/"+folder, nil); strings.Contains(body, "Rendre public") {
			t.Errorf("%s : offert", folder)
		}
		_, body := sendScript(t, h, "/ng/partage/"+folder+"/public", "/ng/", url.Values{"op": {"oui"}})
		if !strings.Contains(body, "Seuls un agenda ou un dossier de fichiers se rendent publics.") || len(publicAccess(t, s, folder)) != 0 {
			t.Errorf("%s : %.300q", folder, body)
		}
	}
	for name, rules := range map[string]sharingRules{"interdit": {public: false, external: true}, "illisible": {public: true, external: true, unreadable: true}} {
		account, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { rules.Store = s; return rules })
		if _, body := get(t, h, "/ng/partage/258", nil); strings.Contains(body, "Rendre public") {
			t.Errorf("%s : offert", name)
		}
		for _, op := range []string{"", "oui"} {
			_, body := sendScript(t, h, "/ng/partage/258/public", "/ng/agenda", url.Values{"op": {op}})
			if !strings.Contains(body, "Le partage public n’est pas permis pour ce compte.") || len(publicAccess(t, account, "258")) != 0 {
				t.Errorf("%s %q : %.300q", name, op, body)
			}
		}
	}
	// One made before the class of service changed stays listed, and comes off.
	account, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return sharingRules{Store: s} })
	if err := account.SharePublic(t.Context(), "258"); err != nil {
		t.Fatal(err)
	}
	if _, body := get(t, h, "/ng/partage/258", nil); !strings.Contains(body, `<span class="acces-nom">Public</span>`) || !strings.Contains(body, ".ics") {
		t.Errorf("public d'avant : %.400q", body)
	}
	sendScript(t, h, "/ng/partage/258/retirer", "/ng/agenda", url.Values{"zid": {publicAccess(t, account, "258")[0].ID}})
	if len(publicAccess(t, account, "258")) != 0 {
		t.Error("public d'avant non retiré")
	}
}

// Without the class of service's leave, an address outside the server is not invited, neither on
// the first step nor on a confirmation sent as is.
func TestShareExternalRefused(t *testing.T) {
	for name, rules := range map[string]sharingRules{"interdit": {public: true}, "illisible": {public: true, external: true, unreadable: true}} {
		account, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { rules.Store = s; return rules })
		_, body := sendScript(t, h, "/ng/partage/257", "/ng/d/2", url.Values{"adresse": {"marc@ailleurs.invalid"}, "droits": {"r"}})
		if !strings.Contains(body, "marc@ailleurs.invalid n’a pas de compte sur ce serveur. Le partage avec une adresse extérieure n’est pas permis pour ce compte.") ||
			strings.Contains(body, `name="externe"`) {
			t.Errorf("%s, première étape : %.500q", name, body)
		}
		_, body = sendScript(t, h, "/ng/partage/257", "/ng/d/2", url.Values{"adresse": {"marc@ailleurs.invalid"}, "droits": {"r"}, "externe": {"marc@ailleurs.invalid"}})
		if l, _ := account.Access(t.Context(), "257"); !strings.Contains(body, french.T(externalRefused)) || len(l) != 0 {
			t.Errorf("%s, confirmation : %+v %.300q", name, l, body)
		}
		// An account of the server is still shared with.
		if _, body = sendScript(t, h, "/ng/partage/257", "/ng/d/2", url.Values{"adresse": {"julien.roux@exemple.fr"}, "droits": {"r"}}); !strings.Contains(body, "Accès donné à julien.roux@exemple.fr") {
			t.Errorf("%s, interne : %.300q", name, body)
		}
	}
}

// filesTree is a tree of files with shares of its own on one branch, and links of a given scheme. Its
// depths are those of the real store (zimbra.TestFoldersFilesDepth): 1 under Fichiers, one more a
// level down.
type filesTree struct {
	*demo.Store
	link string
}

func (s filesTree) FoldersFiles(context.Context) ([]mail.Folder, error) {
	return []mail.Folder{{ID: mail.FolderFiles, Name: "Fichiers", View: "document"}, {ID: "300", Name: "Devis", Depth: 1, View: "document"},
		{ID: "301", Name: "2026", Depth: 2, View: "document"}, {ID: "302", Name: "Équipe", Depth: 1, View: "document"},
		{ID: "303", Name: "Notes", Depth: 2, View: "document"}, {ID: "304", Name: "Brouillons", Depth: 3, View: "document"},
		{ID: "305", Name: "Plans", Depth: 1, View: "document"}, {ID: "306", Name: "Reçu", Share: true, View: "document"},
		{ID: mail.FolderTrashFiles, Name: "Corbeille", Icon: "trash", View: "document"}}, nil
}

func (s filesTree) SharesGiven(context.Context) (map[string][]mail.Access, error) {
	return map[string][]mail.Access{"302": {{Name: "julien.roux@exemple.fr", Type: mail.GranteeUser, Rights: "r"}}}, nil
}

func (s filesTree) PublicLink(_ context.Context, folder string) (string, error) {
	return s.link + "/home/camille/" + folder, nil
}

func (s filesTree) Access(ctx context.Context, folder string) ([]mail.Access, error) {
	l, err := s.Store.Access(ctx, folder)
	for i := range l {
		if l[i].Type == mail.GranteePublic {
			l[i].Expires = time.Date(2026, 12, 9, 22, 30, 0, 0, time.UTC)
		}
	}
	return l, err
}

// The confirmation names the subfolders that become public too, not a branch with shares of its
// own; a folder of files gives its address alone, and an end the server set.
func TestSharePublicFiles(t *testing.T) {
	account, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return filesTree{s, "https://exemple.fr"} })
	_, body := sendScript(t, h, "/ng/partage/16/public", "/ng/fichiers", url.Values{})
	if !strings.Contains(body, "Ses sous-dossiers le deviennent aussi : « Devis », « 2026 », « Plans ».") {
		t.Errorf("sous-dossiers : %.800q", body)
	}
	_, body = sendScript(t, h, "/ng/partage/300/public", "/ng/fichiers", url.Values{})
	if !strings.Contains(body, "Ses sous-dossiers le deviennent aussi : « 2026 ».") {
		t.Errorf("sous-dossiers de Devis : %.800q", body)
	}
	if _, body = sendScript(t, h, "/ng/partage/305/public", "/ng/fichiers", url.Values{}); strings.Contains(body, "Ses sous-dossiers") {
		t.Errorf("Plans n'a pas de sous-dossier : %.800q", body)
	}
	_, body = sendScript(t, h, "/ng/partage/300/public", "/ng/fichiers", url.Values{"op": {"oui"}})
	if l := publicAccess(t, account, "300"); len(l) != 1 || !strings.Contains(body, `href="https://exemple.fr/home/camille/300"`) || strings.Contains(body, ".ics") ||
		!strings.Contains(body, "Adresse du dossier") || !strings.Contains(body, "jusqu’au 9 décembre 2026") {
		t.Errorf("fichiers publics : %+v %.900q", l, body)
	}
	// In http, a calendar has no subscription address.
	account, h, _ = tasksAtTime(t, func(s *demo.Store) mail.Store { return filesTree{s, "http://exemple.fr"} })
	_, body = sendScript(t, h, "/ng/partage/258/public", "/ng/agenda", url.Values{"op": {"oui"}})
	if !strings.Contains(body, `href="http://exemple.fr/home/camille/258.ics"`) || strings.Contains(body, "webcal") {
		t.Errorf("agenda en http : %.900q", body)
	}
}

// Only an address of the server's, http or https, or its webcals:, becomes a link.
func TestPublicLinkKept(t *testing.T) {
	for address, ok := range map[string]bool{"https://exemple.fr/home/a/Agenda": true, "http://exemple.fr/home/a": true, "webcals://exemple.fr/home/a/Agenda": true,
		"javascript:alert(1)": false, "https://x@exemple.fr/home": false, "smb://exemple.fr/partage": false, "webcal://exemple.fr/home/a": false, "/home/a": false, "ftp://exemple.fr/a": false, "https://": false} {
		if l, got := publicLink("x", address); got != ok || ok && string(l.Href) != address {
			t.Errorf("%s : %v %+v", address, got, l)
		}
	}
}

// The depths of filesTree, set by hand, stay those a real tree can have: a folder of depth d > 0
// comes after one of depth d-1, with none shallower in between.
func TestFilesTreeDepthsHold(t *testing.T) {
	folders, _ := filesTree{}.FoldersFiles(t.Context())
	for i, f := range folders {
		if f.Share || f.Trash || f.ID == mail.FolderTrashFiles || f.Depth == 0 {
			continue
		}
		parent := false
		for j := i - 1; j >= 0 && folders[j].Depth >= f.Depth-1; j-- {
			if folders[j].Depth == f.Depth-1 {
				parent = true
				break
			}
		}
		if !parent {
			t.Errorf("%s, profondeur %d : aucun parent de profondeur %d avant lui", f.Name, f.Depth, f.Depth-1)
		}
	}
}

// guestLeft is a server whose guest access, opened for an unknown address, could not be taken back.
type guestLeft struct{ *demo.Store }

func (guestLeft) Share(context.Context, string, string, string) error {
	return mail.ErrGuestLeft
}

// The page says the access stayed, and where to take it back.
func TestShareGuestLeftIsSaid(t *testing.T) {
	_, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return guestLeft{s} })
	_, body := sendScript(t, h, "/ng/partage/257", "/ng/d/2", url.Values{"adresse": {"marc@ailleurs.invalid"}, "droits": {"r"}})
	if !strings.Contains(body, "marc@ailleurs.invalid n’a pas de compte sur ce serveur, et l’accès ouvert pour elle n’a pas pu être retiré. Retirez-le dans Réglages › Partages") {
		t.Errorf("%.600q", body)
	}
}
