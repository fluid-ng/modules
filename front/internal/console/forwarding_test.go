// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
)

func (h *harness) fwdAttrs(name string) admin.Attrs {
	h.t.Helper()
	a, err := h.spy.Directory.Account(h.adminCtx(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	return a.Attrs
}

func (h *harness) fwdPost(name string, form url.Values) (*http.Response, string) {
	h.t.Helper()
	if form.Get("csrf") == "" {
		form.Set("csrf", h.csrf("/ngadmin/comptes/"+name))
	}
	if form.Get("champs") == "" {
		form.Set("champs", "permis adresses sanscopie cache")
	}
	return h.post("/ngadmin/comptes/"+name+"/transfert", form)
}

func TestSplitAddresses(t *testing.T) {
	got := splitAddresses(" a@x.test, b@y.test;\nc@z.test  A@X.test\r\n")
	if !slices.Equal(got, []string{"a@x.test", "b@y.test", "c@z.test"}) {
		t.Errorf("splitAddresses : %v", got)
	}
	if got := splitAddresses(" , ;\n"); len(got) != 0 {
		t.Errorf("rien : %v", got)
	}
}

func TestForwardingChanges(t *testing.T) {
	cur := admin.Attrs{fwdUser: {"a@x.test, b@y.test"}, fwdHidden: {"h@z.test"}}
	next := admin.Attrs{fwdUser: {"a@x.test,b@y.test"}, fwdNoCopy: {"FALSE"}, fwdHidden: {"H@z.test"}, fwdEnabled: nil}
	if ch := forwardingChanges(cur, next, []string{fwdEnabled, fwdUser, fwdNoCopy, fwdHidden}); len(ch) != 0 {
		t.Errorf("rien ne change : %v", ch)
	}
	next = admin.Attrs{fwdHidden: {"h@z.test", "n@z.test"}}
	ch := forwardingChanges(cur, next, []string{fwdHidden})
	if got := addedHidden(cur, ch); !slices.Equal(got, []string{"n@z.test"}) {
		t.Errorf("ajoutée : %v", got)
	}
	if got := addedHidden(cur, forwardingChanges(cur, admin.Attrs{fwdHidden: nil}, []string{fwdHidden})); len(got) != 0 {
		t.Errorf("retirer n'ajoute rien : %v", got)
	}
}

func TestForwardsNowhere(t *testing.T) {
	none := admin.Attrs{}
	if !forwardsNowhere(none, admin.Attrs{fwdNoCopy: {"TRUE"}}) {
		t.Error("sans copie et sans adresse : refusé")
	}
	if forwardsNowhere(none, admin.Attrs{fwdNoCopy: {"TRUE"}, fwdUser: {"a@x.test"}}) {
		t.Error("une adresse de l'utilisateur suffit")
	}
	if forwardsNowhere(admin.Attrs{fwdHidden: {"h@z.test"}}, admin.Attrs{fwdNoCopy: {"TRUE"}}) {
		t.Error("une adresse cachée suffit : le courrier va quelque part")
	}
	if !forwardsNowhere(admin.Attrs{fwdNoCopy: {"TRUE"}, fwdUser: {"a@x.test"}}, admin.Attrs{fwdUser: {""}}) {
		t.Error("retirer la dernière adresse sous « sans copie » : refusé")
	}
	// Un état déjà cassé, venu d'ailleurs, n'empêche pas de changer seulement le droit de transférer.
	if forwardsNowhere(admin.Attrs{fwdNoCopy: {"TRUE"}}, admin.Attrs{fwdEnabled: {"FALSE"}}) {
		t.Error("seul le droit de transférer change : pas de refus")
	}
}

// The user's forwarding: no summary, no confirmation, for an account that is not an
// administrator's, past five minutes too. The journal holds the four attributes, before and after.
func TestForwardingUserAddresses(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	name := "camille.bernard@exemple.test"
	_, body := h.get("/ngadmin/comptes/" + name)
	for _, want := range []string{`id="transfert"`, `action="/ngadmin/comptes/camille.bernard@exemple.test/transfert"`,
		`name="champs" value="permis adresses sanscopie cache"`, "celle de la classe (non)"} {
		if !strings.Contains(body, want) {
			t.Errorf("fiche : %q absent", want)
		}
	}
	res, _ := h.fwdPost(name, url.Values{"adresses": {"a@ailleurs.test; b@ailleurs.test"}, "sanscopie": {"on"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("enregistrement : %d", res.StatusCode)
	}
	a := h.fwdAttrs(name)
	if a.Get(fwdUser) != "a@ailleurs.test,b@ailleurs.test" || a.Get(fwdNoCopy) != "TRUE" || len(a.All(fwdHidden)) != 0 || a.Get(fwdEnabled) != "" {
		t.Errorf("attributs : %v", a)
	}
	log := h.auditLines()
	if !strings.Contains(log, `"action":"account.forwarding"`) || !strings.Contains(log, `"ModifyAccount"`) {
		t.Fatalf("journal : %s", log)
	}
	for _, attr := range []string{fwdEnabled, fwdUser, fwdNoCopy, fwdHidden} {
		if strings.Count(log, `"`+attr+`"`) < 2 {
			t.Errorf("journal : %s doit paraître avant et après", attr)
		}
	}
	// La même saisie, écrite autrement : rien à enregistrer.
	res, _ = h.fwdPost(name, url.Values{"adresses": {"a@ailleurs.test, b@ailleurs.test"}, "sanscopie": {"on"}})
	if res.StatusCode != http.StatusSeeOther || h.accountWrites() != 1 {
		t.Errorf("rien à enregistrer : %d, %d écriture(s)", res.StatusCode, h.accountWrites())
	}
}

func TestForwardingRefusals(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	name := "camille.bernard@exemple.test"
	res, body := h.fwdPost(name, url.Values{"sanscopie": {"on"}})
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "le courrier n&#39;irait nulle part") {
		t.Errorf("sans copie, sans adresse : %d", res.StatusCode)
	}
	res, body = h.fwdPost(name, url.Values{"adresses": {"pas-une-adresse"}})
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "« pas-une-adresse » n&#39;est pas une adresse") {
		t.Errorf("adresse invalide : %d", res.StatusCode)
	}
	res, _ = h.fwdPost(name, url.Values{"permis": {"PEUT-ETRE"}})
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("valeur inattendue : %d", res.StatusCode)
	}
	if h.accountWrites() != 0 {
		t.Errorf("rien ne doit être écrit : %d", h.accountWrites())
	}
}

// Adding to the hidden forwarding: a summary that says it, then the second confirmation, then the
// write. Removing an address asks nothing.
func TestHiddenForwardingSummaryThenConfirmation(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	name := "camille.bernard@exemple.test"
	tok := h.csrf("/ngadmin/comptes/" + name)
	form := url.Values{"csrf": {tok}, "cache": {"veille@ailleurs.test"}}
	res, body := h.fwdPost(name, form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Vérifier les changements") || h.accountWrites() != 0 {
		t.Fatalf("récapitulatif attendu : %d, %d", res.StatusCode, h.accountWrites())
	}
	for _, want := range []string{"Le courrier de camille.bernard@exemple.test part aussi vers veille@ailleurs.test, sans que camille.bernard@exemple.test le voie.",
		`action="/ngadmin/comptes/camille.bernard@exemple.test/transfert"`, `name="cache" value="veille@ailleurs.test"`, `name="certain" value="1"`,
		`href="/ngadmin/comptes/camille.bernard@exemple.test">Annuler`} {
		if !strings.Contains(body, want) {
			t.Errorf("récapitulatif : %q absent", want)
		}
	}
	form.Set("certain", "1")
	res, body = h.fwdPost(name, form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || h.accountWrites() != 0 {
		t.Fatalf("confirmation attendue : %d, %d", res.StatusCode, h.accountWrites())
	}
	if !strings.Contains(body, "Transfert caché de camille.bernard@exemple.test : le courrier part aussi vers veille@ailleurs.test") {
		t.Error("la confirmation doit dire l'action")
	}
	res, _ = h.fwdPost(name, confirmWith(form, "x-essai", demo.Code))
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("après la confirmation : %d", res.StatusCode)
	}
	if got := h.fwdAttrs(name).All(fwdHidden); !slices.Equal(got, []string{"veille@ailleurs.test"}) {
		t.Errorf("transfert caché : %v", got)
	}
	_, body = h.get("/ngadmin/comptes/" + name)
	if !strings.Contains(body, `id="transfert-cache"`) || !strings.Contains(body, "<code>veille@ailleurs.test</code>, sans que l&#39;utilisateur le voie") {
		t.Error("la fiche doit montrer le transfert caché")
	}
	h.later(2 * confirmWindow)
	res, _ = h.fwdPost(name, url.Values{"cache": {""}})
	if res.StatusCode != http.StatusSeeOther || len(h.fwdAttrs(name).All(fwdHidden)) != 0 {
		t.Errorf("retirer : %d, %v", res.StatusCode, h.fwdAttrs(name).All(fwdHidden))
	}
}

// An administrator's account: any change waits for the second confirmation.
func TestForwardingAdminAccountAsksConfirmation(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	res, body := h.fwdPost("domaine@filiale.test", url.Values{"adresses": {"a@ailleurs.test"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Modifier le transfert de l&#39;administrateur domaine@filiale.test : transférer à.") || h.accountWrites() != 0 {
		t.Fatalf("confirmation attendue : %d, %d", res.StatusCode, h.accountWrites())
	}
}

// The delegated administrator has the same card: « Admin de domaine » holds the four attributes.
// Without them, the card only reads, and still shows the hidden forwarding.
func TestForwardingForDelegate(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	name := "hugo.lambert@filiale.test"
	_, body := h.get("/ngadmin/comptes/" + name)
	if !strings.Contains(body, `name="champs" value="permis adresses sanscopie cache"`) {
		t.Fatal("le délégué doit avoir la carte")
	}
	if res, _ := h.fwdPost(name, url.Values{"adresses": {"a@ailleurs.test"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("délégué : %d", res.StatusCode)
	}
	acc, err := h.spy.Directory.Account(h.adminCtx(), name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.spy.Directory.ModifyAccount(h.adminCtx(), acc.ID, admin.Attrs{fwdHidden: {"veille@ailleurs.test"}}); err != nil {
		t.Fatal(err)
	}
	h.spy.mu.Lock()
	h.spy.rights = &admin.Rights{Known: true, GetAll: true, Presets: map[string]bool{}}
	h.spy.mu.Unlock()
	_, body = h.get("/ngadmin/comptes/" + name)
	if strings.Contains(body, `/transfert"`) || !strings.Contains(body, `id="transfert-cache"`) || !strings.Contains(body, "a@ailleurs.test") {
		t.Error("sans droit, la carte lit seulement, transfert caché compris")
	}
	if res, _ := h.fwdPost(name, url.Values{"champs": {"permis adresses sanscopie cache"}, "adresses": {"b@ailleurs.test"}}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("sans droit : %d", res.StatusCode)
	}
	if got := h.fwdAttrs(name).Get(fwdUser); got != "a@ailleurs.test" {
		t.Errorf("sans droit, rien ne change : %q", got)
	}
}
