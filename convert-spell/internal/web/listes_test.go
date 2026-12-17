// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The contacts module's « Listes de distribution », as Classic's: the lists, a list's members,
// joining and leaving as its policies say, and an owner's changes.
func TestDistributionListsPages(t *testing.T) {
	_, h := serverAccount(t)
	if _, page := get(t, h, "/ng/contacts/c/7", nil); !strings.Contains(page, `<a class="nav" href="/ng/contacts/listes">`) {
		t.Error("pas d'entrée dans la colonne")
	}
	_, page := get(t, h, "/ng/contacts/listes", nil)
	if !strings.Contains(page, `<a class="nav on" href="/ng/contacts/listes" aria-current="page">`) || !strings.Contains(page, "Choisissez une liste.") {
		t.Error("entrée de la colonne, ou accueil")
	}
	a, d, r := strings.Index(page, ">Afterwork<"), strings.Index(page, ">Direction<"), strings.Index(page, ">Remplacements<")
	if a < 0 || d < a || r < d || strings.Count(page, `<span class="chip">Propriétaire</span>`) != 1 {
		t.Errorf("listes : %d %d %d", a, d, r)
	}
	// The list the account runs: its members, each removable, the form to add more.
	_, page = get(t, h, "/ng/contacts/listes/remplacements@exemple.fr", nil)
	for _, want := range []string{"<h2>Remplacements</h2>", "remplacements@exemple.fr · vous en êtes propriétaire · vous en êtes membre", "<h3>Membres · 4</h3>",
		`aria-label="Retirer claire.martin@exemple.fr de la liste"`, `name="adresses"`, `value="quitter"`, ">Se désabonner<",
		`href="/ng/nouveau?a=remplacements%40exemple.fr"`, `class="ligne ligne-contact sel" href="/ng/contacts/listes/remplacements@exemple.fr"`} {
		if !strings.Contains(page, want) {
			t.Errorf("remplacements : manque %s", want)
		}
	}
	// A closed list hidden from the directory: no members shown, no way out, said so.
	_, page = get(t, h, "/ng/contacts/listes/direction@exemple.fr", map[string]string{"HX-Request": "true"})
	if !strings.Contains(page, "Ses membres ne sont visibles que de ses propriétaires.") || !strings.Contains(page, "Seuls ses propriétaires peuvent vous en retirer.") ||
		strings.Contains(page, "abonnement") || strings.Contains(page, `name="adresses"`) || strings.Contains(page, "<!doctype") {
		t.Errorf("direction : %.800s", page)
	}
	if res, body := sendForm(t, h, "/ng/contacts/listes/direction@exemple.fr/abonnement", url.Values{"op": {"quitter"}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "seuls ses propriétaires") {
		t.Errorf("quitter une liste fermée : %d", res.StatusCode)
	}
	// A member who does not own the list: no member to remove, no form to add.
	if _, page = get(t, h, "/ng/contacts/listes/afterwork@exemple.fr", nil); strings.Contains(page, "de la liste\" title=\"Retirer de la liste\"") || strings.Contains(page, `name="adresses"`) ||
		!strings.Contains(page, ">sarah.benali@exemple.fr<") {
		t.Error("afterwork : un simple membre ne change pas les membres")
	}
	// An open list: left, then joined again.
	res, _ := sendForm(t, h, "/ng/contacts/listes/afterwork@exemple.fr/abonnement", url.Values{"op": {"quitter"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/contacts/listes/afterwork@exemple.fr?ok=desabonne" {
		t.Fatalf("quitter : %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	_, page = get(t, h, "/ng/contacts/listes/afterwork@exemple.fr?ok=desabonne", nil)
	if !strings.Contains(page, "Vous n’êtes plus abonné à la liste.") || !strings.Contains(page, ">S’abonner<") || strings.Contains(page, `href="/ng/contacts/listes/afterwork@exemple.fr" hx-get`) {
		t.Error("après le départ : message, bouton, et la liste quitte la colonne")
	}
	if res, _ = sendForm(t, h, "/ng/contacts/listes/afterwork@exemple.fr/abonnement", url.Values{"op": {"rejoindre"}}); !strings.HasSuffix(res.Header.Get("Location"), "?ok=abonne") {
		t.Errorf("rejoindre : %q", res.Header.Get("Location"))
	}
	// Joining a list that wants an owner's yes: asked, not done.
	_, _ = sendForm(t, h, "/ng/contacts/listes/remplacements@exemple.fr/abonnement", url.Values{"op": {"quitter"}})
	if _, page = get(t, h, "/ng/contacts/listes/remplacements@exemple.fr", nil); !strings.Contains(page, ">Demander à s’abonner<") {
		t.Error("abonnement à accepter")
	}
	if res, _ = sendForm(t, h, "/ng/contacts/listes/remplacements@exemple.fr/abonnement", url.Values{"op": {"rejoindre"}}); !strings.HasSuffix(res.Header.Get("Location"), "?ok=demande") {
		t.Errorf("demande : %q", res.Header.Get("Location"))
	}
	if res, _ = sendForm(t, h, "/ng/contacts/listes/remplacements@exemple.fr/abonnement", url.Values{"op": {"partir"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("action inconnue : %d", res.StatusCode)
	}
	// The owner's changes.
	res, _ = sendForm(t, h, "/ng/contacts/listes/remplacements@exemple.fr/membres", url.Values{"op": {"ajouter"}, "adresses": {"Anne <anne@exemple.fr>\r\nbob@exemple.fr, ; "}})
	if !strings.HasSuffix(res.Header.Get("Location"), "?ok=ajoutes") {
		t.Fatalf("ajouter : %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if _, page = get(t, h, "/ng/contacts/listes/remplacements@exemple.fr?ok=ajoutes", nil); !strings.Contains(page, "Membres ajoutés.") || !strings.Contains(page, ">anne@exemple.fr<") || !strings.Contains(page, ">bob@exemple.fr<") {
		t.Error("membres ajoutés")
	}
	if res, _ = sendForm(t, h, "/ng/contacts/listes/remplacements@exemple.fr/membres", url.Values{"op": {"retirer"}, "membre": {"bob@exemple.fr"}}); !strings.HasSuffix(res.Header.Get("Location"), "?ok=retire") {
		t.Errorf("retirer : %q", res.Header.Get("Location"))
	}
	if _, page = get(t, h, "/ng/contacts/listes/remplacements@exemple.fr", nil); strings.Contains(page, ">bob@exemple.fr<") {
		t.Error("bob reste")
	}
	for _, c := range []struct {
		path string
		form url.Values
		code int
		says string
	}{
		{"remplacements@exemple.fr", url.Values{"op": {"ajouter"}, "adresses": {"pas une adresse"}}, http.StatusUnprocessableEntity, "n’est pas valide"},
		// What a person typed comes back whole, even with a "|" in it, which a key reads as its context.
		{"remplacements@exemple.fr", url.Values{"op": {"ajouter"}, "adresses": {"jean|marc"}}, http.StatusUnprocessableEntity, "n’est pas valide : jean|marc"},
		{"remplacements@exemple.fr", url.Values{"op": {"ajouter"}, "adresses": {" , "}}, http.StatusUnprocessableEntity, "au moins une adresse"},
		{"remplacements@exemple.fr", url.Values{"op": {"retirer"}}, http.StatusUnprocessableEntity, "le membre à retirer"},
		{"remplacements@exemple.fr", url.Values{"op": {"renommer"}}, http.StatusBadRequest, "Action inconnue"},
		{"afterwork@exemple.fr", url.Values{"op": {"ajouter"}, "adresses": {"x@exemple.fr"}}, http.StatusUnprocessableEntity, "Seuls les propriétaires"},
		{"inconnue@exemple.fr", url.Values{"op": {"ajouter"}, "adresses": {"x@exemple.fr"}}, http.StatusNotFound, ""},
	} {
		if res, body := sendForm(t, h, "/ng/contacts/listes/"+c.path+"/membres", c.form); res.StatusCode != c.code || !strings.Contains(body, c.says) {
			t.Errorf("%s %v : %d %.200s", c.path, c.form, res.StatusCode, body)
		}
	}
	if res, _ = get(t, h, "/ng/contacts/listes/inconnue@exemple.fr", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("liste inconnue : %d", res.StatusCode)
	}
}

// membersStore shows the members of every list, hidden or not, except afterwork's, which it
// refuses: the record hides them both ways.
type membersStore struct{ *demo.Store }

func (m membersStore) ListMembers(ctx context.Context, address string, offset, limit int) ([]string, bool, error) {
	if address == "afterwork@exemple.fr" {
		return nil, false, mail.ErrRefused
	}
	return []string{"quelqu.un@exemple.fr"}, false, nil
}

func TestListMembersHidden(t *testing.T) {
	_, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return membersStore{s} })
	for _, address := range []string{"direction@exemple.fr", "afterwork@exemple.fr"} {
		if _, page := get(t, h, "/ng/contacts/listes/"+address, nil); !strings.Contains(page, "Ses membres ne sont visibles que de ses propriétaires.") || strings.Contains(page, "quelqu.un@exemple.fr") {
			t.Errorf("%s : membres montrés", address)
		}
	}
	if _, page := get(t, h, "/ng/contacts/listes/remplacements@exemple.fr", nil); !strings.Contains(page, "quelqu.un@exemple.fr") {
		t.Error("le propriétaire ne voit pas les membres")
	}
}

// What a list's policies let the account do, and what is said, as Classic's lock (isLocked).
func TestListViewPolicies(t *testing.T) {
	for _, c := range []struct {
		l                  mail.DistributionList
		join, leave        bool
		joinText, leaveTxt string
		policy             string
	}{
		{mail.DistributionList{Member: true, Unsubscribe: mail.PolicyApproval}, false, true, "S’abonner", "Demander à se désabonner", ""},
		{mail.DistributionList{Subscribe: mail.PolicyReject}, false, false, "S’abonner", "Se désabonner", "Seuls ses propriétaires peuvent vous y ajouter."},
		{mail.DistributionList{Member: true, Unsubscribe: mail.PolicyReject}, false, false, "S’abonner", "Se désabonner", "Seuls ses propriétaires peuvent vous en retirer."},
		{mail.DistributionList{Owner: true, Member: true, Unsubscribe: mail.PolicyReject}, false, false, "S’abonner", "Se désabonner", ""},
		{mail.DistributionList{}, true, false, "S’abonner", "Se désabonner", ""},
		{mail.DistributionList{Subscribe: mail.PolicyApproval}, true, false, "Demander à s’abonner", "Se désabonner", ""},
	} {
		v := ListView{List: c.l}
		if v.CanJoin() != c.join || v.CanLeave() != c.leave || french.T(v.JoinLabel()) != c.joinText || french.T(v.LeaveLabel()) != c.leaveTxt || french.T(v.Policy()) != c.policy {
			t.Errorf("%+v : %v %v %q %q %q", c.l, v.CanJoin(), v.CanLeave(), v.JoinLabel(), v.LeaveLabel(), v.Policy())
		}
	}
}
