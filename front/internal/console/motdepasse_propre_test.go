// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/admin"
)

const (
	ownFresh   = "nouveau-mot-de-passe-17"
	ownMessage = "Votre mot de passe a changé. Reconnectez-vous avec le nouveau."
)

// passwordResults are the results the journal gives to the changes of password.
func (h *harness) passwordResults() []string {
	var out []string
	for _, line := range strings.Split(h.auditLines(), "\n") {
		var e Event
		if json.Unmarshal([]byte(line), &e) == nil && e.Action == "account.password" && e.Phase == "resultat" {
			out = append(out, e.Result)
		}
	}
	return out
}

func ownForm(tok, password string) url.Values {
	// « doitchanger » as the page used to send it, checked by default.
	return url.Values{"csrf": {tok}, "motdepasse": {password}, "confirmation": {password}, "doitchanger": {"on"}}
}

// An administrator who changes their own password: the server ends their token with it. The journal
// says it is done, and the sign-in page says why it shows, once. The account is known by its
// identifier, however the address was written.
func TestOwnPasswordChanged(t *testing.T) {
	for _, c := range []struct{ name, account, address string }{
		{"global", "admin@exemple.test", "admin@exemple.test"},
		{"délégué", "domaine@filiale.test", "domaine@filiale.test"},
		{"autre casse", "admin@exemple.test", "Admin@Exemple.TEST"},
		{"alias", "admin@exemple.test", "postmaster@exemple.test"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.spy.aliases = map[string]string{"postmaster@exemple.test": "admin@exemple.test"}
			h.signIn(c.account)
			tok := h.csrf("/ngadmin/comptes/" + c.account)
			writes := h.accountWrites()
			res, _ := h.post("/ngadmin/comptes/"+c.address+"/motdepasse", ownForm(tok, ownFresh))
			if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ngadmin/connexion" {
				t.Fatalf("vers la connexion : %d %q", res.StatusCode, res.Header.Get("Location"))
			}
			if got := h.passwordResults(); len(got) != 1 || got[0] != "ok" {
				t.Errorf("journal : %v", got)
			}
			if h.accountWrites() != writes {
				t.Error("on n'exige pas de soi-même un nouveau changement")
			}
			if _, body := h.get("/ngadmin/connexion"); !strings.Contains(body, ownMessage) {
				t.Error("la page de connexion doit dire que le mot de passe a changé")
			}
			if _, body := h.get("/ngadmin/connexion"); strings.Contains(body, ownMessage) {
				t.Error("le message ne se dit qu'une fois")
			}
			if res, _ := h.get("/ngadmin/domaines"); res.StatusCode != http.StatusSeeOther {
				t.Errorf("la session de la console doit être close : %d", res.StatusCode)
			}
		})
	}
}

// The console's forms are boosted by htmx: the whole page changes, not its body alone.
func TestOwnPasswordChangedByHtmx(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/comptes/admin@exemple.test")
	req, err := http.NewRequest(http.MethodPost, h.srv.URL+"/ngadmin/comptes/admin@exemple.test/motdepasse",
		strings.NewReader(ownForm(tok, ownFresh).Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("HX-Request", "true")
	res, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || res.Header.Get("HX-Redirect") != "/ngadmin/connexion" {
		t.Fatalf("HX-Redirect : %d %q", res.StatusCode, res.Header.Get("HX-Redirect"))
	}
}

// An error of the server on the change itself is never read as a success, and a refusal keeps the
// session.
func TestOwnPasswordNotChanged(t *testing.T) {
	for _, c := range []struct {
		name, password string
		failing        error
		status         int
		result         string
	}{
		{"refusé par la politique", "court", nil, http.StatusBadRequest, "refuse"},
		{"sans réponse", ownFresh, errors.New("connection reset"), http.StatusBadGateway, "erreur"},
		{"jeton déjà mort", ownFresh, admin.ErrSession, http.StatusSeeOther, "erreur"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.signIn("admin@exemple.test")
			tok := h.csrf("/ngadmin/comptes/admin@exemple.test")
			h.spy.passwordErr = c.failing
			res, _ := h.post("/ngadmin/comptes/admin@exemple.test/motdepasse", ownForm(tok, c.password))
			if res.StatusCode != c.status {
				t.Fatalf("%d", res.StatusCode)
			}
			if got := h.passwordResults(); len(got) != 1 || got[0] != c.result {
				t.Errorf("journal : %v", got)
			}
			if _, body := h.get("/ngadmin/connexion"); strings.Contains(body, ownMessage) {
				t.Error("rien n'a changé : rien à dire")
			}
		})
	}
}

// Another account's password: the administrator stays signed in, and what they ticked is applied.
func TestOtherPasswordKeepsTheSession(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	name := "camille.bernard@exemple.test"
	tok := h.csrf("/ngadmin/comptes/" + name)
	writes := h.accountWrites()
	res, _ := h.post("/ngadmin/comptes/"+name+"/motdepasse", ownForm(tok, ownFresh))
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ngadmin/comptes/"+url.PathEscape(name) {
		t.Fatalf("la fiche : %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if h.accountWrites() != writes+1 {
		t.Error("« doit changer » doit être posé")
	}
	if got := h.passwordResults(); len(got) != 1 || got[0] != "ok" {
		t.Errorf("journal : %v", got)
	}
	if res, body := h.get("/ngadmin/comptes/" + name); res.StatusCode != http.StatusOK || !strings.Contains(body, `type="checkbox" name="doitchanger" checked>`) {
		t.Errorf("la fiche d'un autre garde sa case : %d", res.StatusCode)
	}
	if _, body := h.get("/ngadmin/comptes/admin@exemple.test"); strings.Contains(body, `type="checkbox" name="doitchanger" checked>`) {
		t.Error("sa propre fiche n'offre pas « doit changer » avec le mot de passe")
	}
}
