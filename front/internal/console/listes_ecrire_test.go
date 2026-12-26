// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// who can write to a list (sendToDistList), the card of its page.

// GroupMemberships: membershipsErr stands for the server's answer.
func (s *spy) GroupMemberships(ctx context.Context, name string) ([]admin.Membership, error) {
	s.mu.Lock()
	err := s.membershipsErr
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return s.Directory.GroupMemberships(ctx, name)
}

// senderGrant grants sendToDistList in the demo, as the global administrator.
func (h *harness) senderGrant(targetType, target, granteeType, grantee string, deny bool) {
	h.t.Helper()
	g := admin.Grant{TargetType: targetType, Target: target, GranteeType: granteeType, Grantee: grantee, Right: "sendToDistList", Deny: deny}
	if err := h.demoDir().GrantRight(h.asAdmin(), g); err != nil {
		h.t.Fatal(err)
	}
}

// milter sets zimbraMilterServerEnabled in the global configuration of the demo.
func (h *harness) milter(on bool) {
	h.t.Helper()
	v := "FALSE"
	if on {
		v = "TRUE"
	}
	if _, err := h.demoDir().ModifyConfig(h.asAdmin(), admin.Attrs{"zimbraMilterServerEnabled": {v}}); err != nil {
		h.t.Fatal(err)
	}
}

// sendersCard: the card « Qui peut écrire » of a page, up to the next card; "" without it.
func sendersCard(body string) string {
	_, after, ok := strings.Cut(body, `<div class="carte" id="ecrire">`)
	if !ok {
		return ""
	}
	if i := strings.Index(after, `<div class="carte"`); i >= 0 {
		after = after[:i]
	}
	return after
}

const (
	openList     = "Tout le monde peut écrire à cette liste, l’extérieur compris."
	milterOff    = "Le serveur de messagerie ne contrôle pas encore les expéditeurs (mail.exemple.test) : ces règles n’ont pas d’effet tant que son milter est coupé."
	milterUnsure = "La console ne sait pas si le serveur de messagerie contrôle les expéditeurs."
)

// A list without any grant of the right, read everywhere: anyone can write to it. The milter is off
// in Zimbra's default configuration, and the card says the rules have no effect; on, it says
// nothing of it. In English too.
func TestListSendersOpen(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.newList("equipe@exemple.test")
	res, body := h.get("/ngadmin/listes/equipe@exemple.test")
	c := sendersCard(body)
	if res.StatusCode != http.StatusOK || !strings.Contains(c, "<h2>Qui peut écrire</h2>") || !strings.Contains(c, openList) {
		t.Fatalf("liste ouverte : %d %q", res.StatusCode, c)
	}
	if !strings.Contains(c, milterOff) || strings.Contains(c, milterUnsure) {
		t.Errorf("milter coupé : %q", c)
	}
	if !strings.Contains(strings.Split(body, `id="ecrire"`)[0], `id="proprietaires"`) {
		t.Error("la carte vient après celle des propriétaires")
	}
	h.milter(true)
	_, body = h.get("/ngadmin/listes/equipe@exemple.test")
	if c := sendersCard(body); !strings.Contains(c, openList) || strings.Contains(c, "milter") || strings.Contains(c, milterUnsure) {
		t.Errorf("milter allumé : %q", c)
	}
	h.accept = "en"
	_, body = h.get("/ngadmin/listes/equipe@exemple.test")
	if c := sendersCard(body); !strings.Contains(c, "<h2>Who can write</h2>") || !strings.Contains(c, "Anyone can write to this list, the outside included.") {
		t.Errorf("en anglais : %q", c)
	}
}

// Every grant of the right that decides for the list, in words: on the list, on a list that contains
// it, on its domain, on the global configuration, each with where it comes from; a refusal labelled.
// Another right on the list (an owner) is not among them.
func TestListSendersRules(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.newList("equipe@exemple.test")
	h.newList("tous@exemple.test", "equipe@exemple.test")
	h.senderGrant(admin.TargetDL, "equipe@exemple.test", admin.GranteeGroup, "equipe@exemple.test", false)
	h.senderGrant(admin.TargetDL, "equipe@exemple.test", admin.GranteeAccount, "camille.bernard@exemple.test", true)
	h.senderGrant(admin.TargetDL, "equipe@exemple.test", admin.GranteePublic, "", false)
	h.senderGrant(admin.TargetDL, "equipe@exemple.test", admin.GranteeAll, "", false)
	h.senderGrant(admin.TargetDL, "equipe@exemple.test", admin.GranteeExtDomain, "partenaire.test", false)
	h.senderGrant(admin.TargetDL, "equipe@exemple.test", admin.GranteeEmail, "contact@ailleurs.test", false)
	h.senderGrant(admin.TargetDL, "tous@exemple.test", admin.GranteeDomain, "exemple.test", false)
	h.senderGrant(admin.TargetDomain, "exemple.test", admin.GranteeAccount, "louis.moreau@exemple.test", true)
	h.senderGrant(admin.TargetGlobal, "", admin.GranteeGroup, "tous@exemple.test", false)
	owner := admin.Grant{TargetType: admin.TargetDL, Target: "equipe@exemple.test", GranteeType: admin.GranteeAccount,
		Grantee: "ines.david@exemple.test", Right: "ownDistList"}
	if err := h.demoDir().GrantRight(h.asAdmin(), owner); err != nil {
		t.Fatal(err)
	}
	_, body := h.get("/ngadmin/listes/equipe@exemple.test")
	c := sendersCard(body)
	for _, want := range []string{
		"<td>les membres de la liste</td>",
		`<td>camille.bernard@exemple.test <span class="etiquette locked">refusé</span></td>`,
		"<td>tout le monde, l’extérieur compris</td>",
		"<td>tout compte de ce serveur</td>",
		"<td>le domaine extérieur partenaire.test</td>",
		"<td>l’adresse contact@ailleurs.test</td>",
		`<td>les comptes du domaine exemple.test</td>
      <td class="sous">vient de la liste tous@exemple.test</td>`,
		`<td>louis.moreau@exemple.test <span class="etiquette locked">refusé</span></td>
      <td class="sous">vient du domaine</td>`,
		`<td>les membres de tous@exemple.test</td>
      <td class="sous">vient de la configuration globale</td>`,
		"Dès qu’une règle existe, seuls les expéditeurs qu’une règle permet peuvent écrire. Pour un expéditeur, décide la place la plus proche où une règle le concerne : cette liste, puis les listes qui la contiennent, le domaine, la configuration globale. À cette place, la règle la plus précise l’emporte : une adresse ou un domaine extérieur, puis les membres d’une liste, les comptes d’un domaine, tout compte de ce serveur, tout le monde ; un refus ne l’emporte qu’à précision égale.",
	} {
		if !strings.Contains(c, want) {
			t.Errorf("la carte ne dit pas %q", want)
		}
	}
	if strings.Contains(c, openList) || strings.Contains(c, "ines.david@exemple.test") || strings.Contains(c, "ne peut pas tout lire") {
		t.Errorf("la carte : %q", c)
	}
}

// What the console cannot read is not taken for « nobody »: a delegated administrator reads the
// grants of its domain and of its lists, not the global ones nor those of a list of another domain;
// the card names them and does not say anyone can write. Allowed to read the global grants, it says
// so. The milter, on servers it may not list, is unknown.
func TestListSendersUnread(t *testing.T) {
	d := newHarness(t)
	d.signIn("domaine@filiale.test")
	d.newList("ventes@filiale.test")
	d.newList("achats@filiale.test")
	d.newList("tous@exemple.test", "achats@filiale.test")
	_, body := d.get("/ngadmin/listes/ventes@filiale.test")
	c := sendersCard(body)
	if !strings.Contains(c, "La console ne peut pas tout lire : d’autres règles peuvent s’appliquer (la configuration globale).") ||
		strings.Contains(c, openList) || !strings.Contains(c, milterUnsure) || strings.Contains(c, milterOff) {
		t.Errorf("délégué : %q", c)
	}
	_, body = d.get("/ngadmin/listes/achats@filiale.test")
	if c := sendersCard(body); !strings.Contains(c, "(tous@exemple.test, la configuration globale)") || strings.Contains(c, openList) {
		t.Errorf("délégué, liste parente d'un autre domaine : %q", c)
	}
	d.spy.mu.Lock()
	d.spy.openGlobal = true
	d.spy.mu.Unlock()
	_, body = d.get("/ngadmin/listes/ventes@filiale.test")
	if c := sendersCard(body); !strings.Contains(c, openList) || strings.Contains(c, "ne peut pas tout lire") {
		t.Errorf("délégué qui lit le global : %q", c)
	}
}

// The grants of the list refused: the card says the server does not show them, nothing else; the
// rest of the page is there. The lists that contain it unreadable: named among what the console
// could not read.
func TestListSendersRefused(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.newList("equipe@exemple.test", "ines.david@exemple.test")
	h.spy.mu.Lock()
	h.spy.grantsErr = map[string]error{"equipe@exemple.test": &admin.Refused{Reason: "permission denied: need right viewGrants"}}
	h.spy.mu.Unlock()
	res, body := h.get("/ngadmin/listes/equipe@exemple.test")
	c := sendersCard(body)
	if res.StatusCode != http.StatusOK || !strings.Contains(c, "Le serveur ne vous montre pas qui peut écrire à cette liste.") ||
		strings.Contains(c, openList) || strings.Contains(c, "milter") || !strings.Contains(body, "ines.david@exemple.test") {
		t.Errorf("lecture refusée : %d %q", res.StatusCode, c)
	}
	h.spy.mu.Lock()
	h.spy.grantsErr = nil
	h.spy.membershipsErr = &admin.Refused{Reason: "permission denied"}
	h.spy.mu.Unlock()
	_, body = h.get("/ngadmin/listes/equipe@exemple.test")
	if c := sendersCard(body); !strings.Contains(c, "d’autres règles peuvent s’appliquer (les listes qui la contiennent).") || strings.Contains(c, openList) {
		t.Errorf("listes parentes illisibles : %q", c)
	}
}

// A session the server no longer knows, while reading the grants or the mail servers: back to the
// sign-in, as anywhere.
func TestListSendersSessionGone(t *testing.T) {
	for _, gone := range []string{"global", "serveur"} {
		h := newHarness(t)
		h.signIn("admin@exemple.test")
		h.newList("equipe@exemple.test")
		h.spy.mu.Lock()
		if gone == "global" {
			h.spy.grantsErr = map[string]error{"": admin.ErrSession}
		} else {
			h.spy.serverErr = admin.ErrSession
		}
		h.spy.mu.Unlock()
		res, body := h.get("/ngadmin/listes/equipe@exemple.test")
		if res.StatusCode != http.StatusSeeOther || !strings.Contains(res.Header.Get("Location"), "/ngadmin/connexion") || strings.Contains(body, `id="ecrire"`) {
			t.Errorf("%s : %d %q", gone, res.StatusCode, res.Header.Get("Location"))
		}
	}
}

// --- adding and removing a rule ---

// senderForm: the form of the card, with the session's token and the list's id.
func (h *harness) senderForm(list, who, value string, deny bool) url.Values {
	h.t.Helper()
	f := h.listForm(list, "qui", who, "valeur", value)
	if deny {
		f.Set("refuser", "on")
	}
	return f
}

// withEffect: the same form, sent again from the effect page.
func withEffect(f url.Values) url.Values {
	out := url.Values{}
	for k, v := range f {
		out[k] = slices.Clone(v)
	}
	out.Set("effet", "1")
	return out
}

// senderGrants: the grants of sendToDistList on a list, in the demo.
func (h *harness) senderGrants(list string) []admin.Grant {
	h.t.Helper()
	gs, err := h.demoDir().Grants(h.asAdmin(), admin.TargetDL, list)
	if err != nil {
		h.t.Fatal(err)
	}
	return slices.DeleteFunc(gs, func(g admin.Grant) bool { return g.Right != "sendToDistList" })
}

func hasSender(gs []admin.Grant, granteeType, grantee string, deny bool) bool {
	return slices.ContainsFunc(gs, func(g admin.Grant) bool {
		return g.GranteeType == granteeType && strings.EqualFold(g.Grantee, grantee) && g.Deny == deny
	})
}

const firstRule = "Désormais, la liste n’accepte plus que le courrier des expéditeurs qu’une règle permet ; tout autre est refusé."

// The first rule of an open list goes through the effect page, which says it; once there, the next
// ones go straight. Each choice of the form becomes its grantee type: an account, a list, an outside
// address, the members of the list, a domain of this server, an outside domain, any account, anyone.
// The same rule again sends nothing. The journal has the gesture.
func TestListSenderAdd(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.newList("equipe@exemple.test")
	h.newList("tous@exemple.test")
	const add = "/ngadmin/listes/equipe@exemple.test/ecrire"
	if _, body := h.get("/ngadmin/listes/equipe@exemple.test"); !strings.Contains(sendersCard(body), `action="`+add+`"`) ||
		!strings.Contains(sendersCard(body), `name="qui"`) {
		t.Fatal("pas de formulaire dans la carte")
	}
	n := h.grantCount()
	f := h.senderForm("equipe@exemple.test", "adresse", "Louis.Moreau@exemple.test", false)
	res, body := h.post(add, f)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Permis d’écrire : louis.moreau@exemple.test.") ||
		!strings.Contains(body, firstRule) || !strings.Contains(body, `name="effet" value="1"`) || h.grantCount() != n {
		t.Fatalf("page d'effet : %d", res.StatusCode)
	}
	if res, _ = h.post(add, withEffect(f)); res.StatusCode != http.StatusSeeOther ||
		!hasSender(h.senderGrants("equipe@exemple.test"), admin.GranteeAccount, "louis.moreau@exemple.test", false) {
		t.Fatalf("après la page d'effet : %d", res.StatusCode)
	}
	if _, body = h.get("/ngadmin/listes/equipe@exemple.test"); !strings.Contains(body, "Règle ajoutée.") {
		t.Error("le message")
	}
	if log := h.auditLines(); !strings.Contains(log, `"action":"list.sender.add","cible":{"type":"dl"`) || !strings.Contains(log, `"GrantRight"`) ||
		!strings.Contains(log, `"apres":{"beneficiaire":"louis.moreau@exemple.test","refus":false,"type":"usr"}`) {
		t.Error("l'ajout n'est pas au journal")
	}
	for _, c := range []struct {
		who, value, granteeType, grantee string
		deny                             bool
	}{
		{"adresse", "tous@exemple.test", admin.GranteeGroup, "tous@exemple.test", false},
		{"adresse", "contact@ailleurs.test", admin.GranteeEmail, "contact@ailleurs.test", false},
		{"membres", "", admin.GranteeGroup, "equipe@exemple.test", false},
		{"domaine", "exemple.test", admin.GranteeDomain, "exemple.test", false},
		{"domaine", "Partenaire.test", admin.GranteeExtDomain, "partenaire.test", false},
		{"comptes", "", admin.GranteeAll, "", false},
		{"public", "", admin.GranteePublic, "", true},
	} {
		res, _ := h.post(add, h.senderForm("equipe@exemple.test", c.who, c.value, c.deny))
		if res.StatusCode != http.StatusSeeOther || !hasSender(h.senderGrants("equipe@exemple.test"), c.granteeType, c.grantee, c.deny) {
			t.Errorf("%s %s : %d, %+v", c.who, c.value, res.StatusCode, h.senderGrants("equipe@exemple.test"))
		}
	}
	n = h.grantCount()
	if res, _ = h.post(add, h.senderForm("equipe@exemple.test", "adresse", "louis.moreau@exemple.test", false)); res.StatusCode != http.StatusSeeOther ||
		h.grantCount() != n {
		t.Errorf("la même règle : %d", res.StatusCode)
	}
	if _, body = h.get("/ngadmin/listes/equipe@exemple.test"); !strings.Contains(body, "Cette règle est déjà sur la liste.") ||
		strings.Count(sendersCard(body), `/ecrire/retirer"`) != 8 {
		t.Errorf("la carte : %d formulaires de retrait", strings.Count(sendersCard(body), `/ecrire/retirer"`))
	}
}

// The effect page of an open list: a refusal alone closes it to everyone; an allowance of any
// account closes it to the outside; anyone allowed asks nothing (n1). What the console cannot read is
// said on the page; allowed to read it, the page says the first rule.
func TestListSenderEffects(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	for _, l := range []string{"un", "deux", "trois"} {
		h.newList(l + "@exemple.test")
	}
	res, body := h.post("/ngadmin/listes/un@exemple.test/ecrire", h.senderForm("un@exemple.test", "adresse", "louis.moreau@exemple.test", true))
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Refusé : louis.moreau@exemple.test.") ||
		!strings.Contains(body, "Ce refus seul ferme la liste à tout le monde : dès qu’une règle existe, un expéditeur qu’aucune règle ne permet est refusé.") {
		t.Errorf("un refus seul : %d", res.StatusCode)
	}
	res, body = h.post("/ngadmin/listes/deux@exemple.test/ecrire", h.senderForm("deux@exemple.test", "comptes", "", false))
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Permis d’écrire : tout compte de ce serveur.") ||
		!strings.Contains(body, "Les expéditeurs hors de ce serveur ne peuvent plus lui écrire.") {
		t.Errorf("tout compte : %d", res.StatusCode)
	}
	if res, _ = h.post("/ngadmin/listes/trois@exemple.test/ecrire", h.senderForm("trois@exemple.test", "public", "", false)); res.StatusCode != http.StatusSeeOther ||
		!hasSender(h.senderGrants("trois@exemple.test"), admin.GranteePublic, "", false) {
		t.Errorf("tout le monde : %d", res.StatusCode)
	}

	d := newHarness(t)
	d.signIn("domaine@filiale.test")
	d.newList("ventes@filiale.test")
	n := d.grantCount()
	res, body = d.post("/ngadmin/listes/ventes@filiale.test/ecrire", d.senderForm("ventes@filiale.test", "membres", "", false))
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "La console ne peut pas tout lire : d’autres règles peuvent s’appliquer (la configuration globale).") ||
		d.grantCount() != n {
		t.Errorf("délégué, lecture incomplète : %d", res.StatusCode)
	}
	d.spy.mu.Lock()
	d.spy.openGlobal = true
	d.spy.mu.Unlock()
	if _, body = d.post("/ngadmin/listes/ventes@filiale.test/ecrire", d.senderForm("ventes@filiale.test", "membres", "", false)); !strings.Contains(body, firstRule) ||
		strings.Contains(body, "ne peut pas tout lire") {
		t.Error("délégué qui lit le global")
	}
}

// What the address or the domain is: a refusal to read it, and the console says it cannot tell and
// sends nothing (c3). A form without a valid value, or without a choice, sends nothing.
func TestListSenderUnknownAddress(t *testing.T) {
	d := newHarness(t)
	d.signIn("domaine@filiale.test")
	d.newList("ventes@filiale.test")
	n := d.grantCount()
	for _, c := range []struct{ who, value, want string }{
		{"adresse", "camille.bernard@exemple.test", "La console ne sait pas ce qu’est camille.bernard@exemple.test : rien n’a été fait."},
		{"domaine", "exemple.test", "La console ne sait pas ce qu’est exemple.test : rien n’a été fait."},
	} {
		res, body := d.post("/ngadmin/listes/ventes@filiale.test/ecrire", withEffect(d.senderForm("ventes@filiale.test", c.who, c.value, false)))
		if res.StatusCode != http.StatusForbidden || !strings.Contains(body, c.want) || d.grantCount() != n {
			t.Errorf("%s : %d", c.value, res.StatusCode)
		}
	}
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.newList("equipe@exemple.test")
	n = h.grantCount()
	for _, c := range []struct{ who, value, want string }{
		{"adresse", "pas-une-adresse", "Indiquez une adresse complète, comme prenom@domaine."},
		{"domaine", "pas un domaine", "Indiquez un nom de domaine, comme exemple.fr."},
		{"autre", "", "Choisissez à qui s’applique la règle."},
	} {
		res, body := h.post("/ngadmin/listes/equipe@exemple.test/ecrire", h.senderForm("equipe@exemple.test", c.who, c.value, false))
		if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, c.want) || h.grantCount() != n {
			t.Errorf("%s %q : %d", c.who, c.value, res.StatusCode)
		}
	}
	// The guards of every gesture on a list: another id.
	f := h.senderForm("equipe@exemple.test", "public", "", false)
	f.Set("id", "autre")
	if res, _ := h.post("/ngadmin/listes/equipe@exemple.test/ecrire", f); res.StatusCode != http.StatusConflict || h.grantCount() != n {
		t.Errorf("autre id : %d", res.StatusCode)
	}
	// The grants of the list unreadable: no form.
	h.spy.mu.Lock()
	h.spy.grantsErr = map[string]error{"equipe@exemple.test": &admin.Refused{Reason: "permission denied"}}
	h.spy.mu.Unlock()
	if _, body := h.get("/ngadmin/listes/equipe@exemple.test"); strings.Contains(sendersCard(body), `name="qui"`) {
		t.Error("un formulaire sans lecture")
	}
}

// Removing a rule of the list, as read, with its modifiers: the message says what remains, read
// elsewhere, or that anyone can write again. A rule no longer there is said. A rule held elsewhere
// has no form. Anyone (pub) goes without a name. The journal has the gesture.
func TestListSenderRemove(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.newList("equipe@exemple.test")
	h.senderGrant(admin.TargetDL, "equipe@exemple.test", admin.GranteeAccount, "louis.moreau@exemple.test", true)
	h.senderGrant(admin.TargetDomain, "exemple.test", admin.GranteeAccount, "ines.david@exemple.test", false)
	const remove = "/ngadmin/listes/equipe@exemple.test/ecrire/retirer"
	_, body := h.get("/ngadmin/listes/equipe@exemple.test")
	if c := sendersCard(body); strings.Count(c, `action="`+remove+`"`) != 1 || !strings.Contains(c, `name="beneficiaire" value="louis.moreau@exemple.test"`) {
		t.Fatalf("formulaires de retrait : %q", c)
	}
	n := h.grantCount()
	gone := h.listForm("equipe@exemple.test", "type", admin.GranteeAccount, "beneficiaire", "louis.moreau@exemple.test")
	if res, body := h.post(remove, gone); res.StatusCode != http.StatusNotFound || !strings.Contains(body, "Cette règle n’est plus sur la liste.") || h.grantCount() != n {
		t.Errorf("un accord qui n'existe pas : %d", res.StatusCode)
	}
	gone.Set("refus", "1")
	if res, _ := h.post(remove, gone); res.StatusCode != http.StatusSeeOther || len(h.senderGrants("equipe@exemple.test")) != 0 {
		t.Fatalf("retrait : %d", res.StatusCode)
	}
	if _, body = h.get("/ngadmin/listes/equipe@exemple.test"); !strings.Contains(body, "Règle retirée. Des règles tenues ailleurs s’appliquent encore (le domaine).") {
		t.Error("le message : ce qui reste ailleurs")
	}
	if log := h.auditLines(); !strings.Contains(log, `"action":"list.sender.remove","cible":{"type":"dl"`) || !strings.Contains(log, `"RevokeRight"`) ||
		!strings.Contains(log, `"apres":{"beneficiaire":"louis.moreau@exemple.test","refus":true,"type":"usr"}`) {
		t.Error("le retrait n'est pas au journal")
	}
	g := admin.Grant{TargetType: admin.TargetDomain, Target: "exemple.test", GranteeType: admin.GranteeAccount, Grantee: "ines.david@exemple.test", Right: "sendToDistList"}
	if err := h.demoDir().RevokeRight(h.asAdmin(), g); err != nil {
		t.Fatal(err)
	}
	h.senderGrant(admin.TargetDL, "equipe@exemple.test", admin.GranteePublic, "", false)
	if res, _ := h.post(remove, h.listForm("equipe@exemple.test", "type", admin.GranteePublic, "beneficiaire", "")); res.StatusCode != http.StatusSeeOther ||
		len(h.senderGrants("equipe@exemple.test")) != 0 {
		t.Fatalf("retrait de tout le monde : %d", res.StatusCode)
	}
	if _, body = h.get("/ngadmin/listes/equipe@exemple.test"); !strings.Contains(body, "Règle retirée : tout le monde peut de nouveau écrire à cette liste, l’extérieur compris.") {
		t.Error("le message : la liste rouverte")
	}
}

// An address that the server refuses to read as an account is not told apart from an outside address: the console does not
// guess what it is, and writes no rule (the refusal of the directory stays a refusal where the console decides).
func TestListSenderAddressRefusedIsNotGuessed(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.newList("equipe@exemple.test")
	h.spy.mu.Lock()
	h.spy.accountErr = map[string]error{"hors.perimetre@exemple.test": &admin.Refused{Reason: "permission denied"}}
	h.spy.mu.Unlock()
	n := h.grantCount()
	res, body := h.post("/ngadmin/listes/equipe@exemple.test/ecrire", h.senderForm("equipe@exemple.test", "adresse", "hors.perimetre@exemple.test", false))
	if res.StatusCode == http.StatusSeeOther || h.grantCount() != n || !strings.Contains(body, "La console ne sait pas ce qu’est hors.perimetre@exemple.test : rien n’a été fait.") {
		t.Errorf("adresse refusée : %d, droits écrits %d", res.StatusCode, h.grantCount()-n)
	}
}
