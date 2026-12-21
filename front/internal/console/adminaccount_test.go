// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
)

func (h *harness) passwordsSet() []string {
	h.spy.mu.Lock()
	defer h.spy.mu.Unlock()
	return append([]string(nil), h.spy.passwords...)
}

func (h *harness) accountWrites() int {
	h.spy.mu.Lock()
	defer h.spy.mu.Unlock()
	return h.spy.writes
}

// The password of an administrator's account: past five minutes, the confirmation comes first and
// alone. The administrator's own password, which the confirmation form also names « motdepasse »,
// never becomes the account's; the new one is typed again, and never echoed into a page.
func TestAdminPasswordAsksConfirmationFirst(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	path := "/ngadmin/comptes/domaine@filiale.test/motdepasse"
	const fresh = "nouveau-mot-de-passe-17"
	tok := h.csrf("/ngadmin/comptes/domaine@filiale.test")
	res, body := h.post(path, url.Values{"csrf": {tok}, "motdepasse": {fresh}, "confirmation": {fresh}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || len(h.passwordsSet()) != 0 {
		t.Fatalf("confirmation attendue : %d, %v", res.StatusCode, h.passwordsSet())
	}
	if strings.Contains(body, fresh) || !strings.Contains(body, "Changer le mot de passe de l&#39;administrateur domaine@filiale.test") {
		t.Error("le nouveau mot de passe ne doit pas revenir dans la page, et l'action doit être dite")
	}
	const own = "x-essai"
	if res, _ = h.post(path, confirmWith(url.Values{"csrf": {tok}}, own, "000000")); res.StatusCode != http.StatusUnauthorized || res.Header.Get("WWW-Authenticate") != `Session realm="console"` || len(h.passwordsSet()) != 0 {
		t.Fatalf("mauvais code : %d, %v", res.StatusCode, h.passwordsSet())
	}
	res, _ = h.post(path, confirmWith(url.Values{"csrf": {tok}}, own, demo.Code))
	if res.StatusCode != http.StatusSeeOther || len(h.passwordsSet()) != 0 {
		t.Fatalf("après la confirmation, rien ne doit être changé : %d, %v", res.StatusCode, h.passwordsSet())
	}
	if _, body = h.get("/ngadmin/comptes/domaine@filiale.test"); !strings.Contains(body, "Saisissez de nouveau le nouveau mot de passe") {
		t.Error("la page doit dire de saisir de nouveau le mot de passe")
	}
	if res, _ = h.post(path, url.Values{"csrf": {tok}, "motdepasse": {fresh}, "confirmation": {fresh}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("dans les cinq minutes : %d", res.StatusCode)
	}
	if got := h.passwordsSet(); len(got) != 1 || got[0] != fresh {
		t.Errorf("mot de passe posé : %v", got)
	}
}

// An account that is not an administrator's keeps the plain path, past five minutes too.
func TestUserPasswordWithoutConfirmation(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	name := "camille.bernard@exemple.test"
	tok := h.csrf("/ngadmin/comptes/" + name)
	res, _ := h.post("/ngadmin/comptes/"+name+"/motdepasse", url.Values{"csrf": {tok}, "motdepasse": {"un-autre-mot-de-passe-17"}, "confirmation": {"un-autre-mot-de-passe-17"}})
	if res.StatusCode != http.StatusSeeOther || len(h.passwordsSet()) != 1 {
		t.Fatalf("compte ordinaire : %d, %v", res.StatusCode, h.passwordsSet())
	}
}

// State, unlock and sessions of an administrator's account wait for the confirmation too.
func TestAdminAccountChangesAskConfirmation(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	tok := h.csrf("/ngadmin/comptes/domaine@filiale.test")
	writes := h.accountWrites()
	form := url.Values{"csrf": {tok}, "champs": {"etat"}, "etat": {"locked"}}
	res, body := h.post("/ngadmin/comptes/domaine@filiale.test", form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Modifier le compte de l&#39;administrateur domaine@filiale.test : zimbraAccountStatus.") ||
		h.accountWrites() != writes {
		t.Fatalf("état : %d, %d écriture(s)", res.StatusCode, h.accountWrites()-writes)
	}
	if !strings.Contains(body, `name="etat" value="locked"`) || !strings.Contains(body, `name="champs" value="etat"`) {
		t.Error("la confirmation doit reprendre les champs du formulaire")
	}
	if res, _ = h.post("/ngadmin/comptes/domaine@filiale.test", confirmWith(form, "x-essai", demo.Code)); res.StatusCode != http.StatusSeeOther ||
		h.accountWrites() != writes+1 {
		t.Fatalf("état confirmé : %d, %d écriture(s)", res.StatusCode, h.accountWrites()-writes)
	}
	h.later(2*confirmWindow + 2*time.Minute)
	for _, c := range []struct{ path, summary string }{
		{"/ngadmin/comptes/domaine@filiale.test/sessions/fermer", "Fermer les sessions de l&#39;administrateur domaine@filiale.test."},
		{"/ngadmin/comptes/domaine@filiale.test/deverrouiller", "Débloquer le compte de l&#39;administrateur domaine@filiale.test."},
	} {
		writes = h.accountWrites()
		res, body = h.post(c.path, url.Values{"csrf": {tok}})
		if res.StatusCode != http.StatusOK || !strings.Contains(body, c.summary) || h.accountWrites() != writes {
			t.Errorf("%s : %d, %d écriture(s)", c.path, res.StatusCode, h.accountWrites()-writes)
		}
	}
}

// A delegate who reads an account's two administrator flags is not asked for an ordinary account;
// one who cannot read them (set. rights only, as the Assistance role) is asked as if the account
// were an administrator's.
func TestDelegateConfirmationFollowsReadableFlags(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	h.later(confirmWindow + time.Minute)
	name := "hugo.lambert@filiale.test"
	path := "/ngadmin/comptes/" + name + "/motdepasse"
	tok := h.csrf("/ngadmin/comptes/" + name)
	form := url.Values{"csrf": {tok}, "motdepasse": {"un-autre-mot-de-passe-17"}, "confirmation": {"un-autre-mot-de-passe-17"}}
	if res, _ := h.post(path, form); res.StatusCode != http.StatusSeeOther || len(h.passwordsSet()) != 1 {
		t.Fatalf("marques lisibles : %d, %v", res.StatusCode, h.passwordsSet())
	}
	h.spy.mu.Lock()
	h.spy.rights = &admin.Rights{Known: true, Presets: map[string]bool{"setAccountPassword": true},
		Set: map[string]bool{"zimbraAccountStatus": true, "zimbraPasswordMustChange": true}}
	h.spy.mu.Unlock()
	res, body := h.post(path, form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || len(h.passwordsSet()) != 1 {
		t.Fatalf("marques illisibles : %d, %v", res.StatusCode, h.passwordsSet())
	}
}
