// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/admin"
)

const locked = "sarah.dubois@exemple.test"

func (h *harness) account(name string) string {
	_, body := h.get("/ngadmin/comptes/" + name + "/sessions")
	return body
}

func TestSessionsPage(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	if _, body := h.get("/ngadmin/comptes/camille.bernard@exemple.test"); !strings.Contains(body, `href="/ngadmin/comptes/camille.bernard@exemple.test/sessions"`) {
		t.Error("lien « Sessions et verrou » absent de la fiche du compte")
	}
	res, body := h.get("/ngadmin/comptes/camille.bernard@exemple.test/sessions")
	if res.StatusCode != http.StatusOK || strings.Count(body, "<td>Webmail et SOAP</td>") != 2 || strings.Count(body, "<td>IMAP</td>") != 1 ||
		!strings.Contains(body, "Sessions ouvertes <span class=\"sous\">· 3</span>") {
		t.Errorf("sessions de camille : %d", res.StatusCode)
	}
	if strings.Contains(body, "Débloquer") {
		t.Error("un compte actif n'a rien à débloquer")
	}
	// The policy is the class of service's: the console reads accounts without it (applyCos false).
	// Camille has her own (direction).
	if !strings.Contains(body, "<dd>après 5 échecs, pour 30m</dd>") {
		t.Error("la politique de verrouillage de sa classe de service")
	}
	if !strings.Contains(h.auditLines(), `"action":"account.sessions.view"`) {
		t.Error("la consultation doit être au journal")
	}
}

func TestUnlock(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	body := h.account(locked)
	// Sarah has no class of service of her own: her domain's default.
	for _, want := range []string{"Bloqué (échecs)", "Bloqué le", "<dd>10, le dernier le", `id="debloquer"`, "<dd>après 10 échecs, pour 1h</dd>"} {
		if !strings.Contains(body, want) {
			t.Errorf("verrou : %s absent", want)
		}
	}
	tok := h.csrf("/ngadmin/comptes/" + locked + "/sessions")
	writes := h.writes()
	res, _ := h.post("/ngadmin/comptes/"+locked+"/deverrouiller", url.Values{"csrf": {tok}})
	if res.StatusCode != http.StatusSeeOther || h.writes() != writes+1 {
		t.Fatalf("déblocage : %d", res.StatusCode)
	}
	body = h.account(locked)
	if !strings.Contains(body, "est débloqué") || !strings.Contains(body, "<dd>0</dd>") || strings.Contains(body, `id="debloquer"`) {
		t.Error("débloqué : actif, et les échecs oubliés")
	}
	lines := h.auditLines()
	j := strings.Index(lines, `"action":"account.unlock","soap":["ModifyAccount"]`)
	if j < 0 || !strings.Contains(lines[j:], `"avant":{"echecs":10,"zimbraAccountStatus":"lockout"`) || !strings.Contains(lines[j:], `"zimbraAccountStatus":"active"`) {
		t.Error("journal : le verrou avant, l'état après")
	}
	// Not locked: nothing to write.
	if res, _ := h.post("/ngadmin/comptes/"+locked+"/deverrouiller", url.Values{"csrf": {tok}}); res.StatusCode != http.StatusSeeOther || h.writes() != writes+1 {
		t.Errorf("rien à débloquer : %d, %d écriture(s)", res.StatusCode, h.writes()-writes)
	}
}

// Without a class of service of its own, the account follows its domain's default; when the classes
// cannot be read, the page says so instead of « désactivé ».
func TestLockPolicyCOS(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	_, body := h.get("/ngadmin/comptes/camille.bernard@exemple.test")
	m := regexp.MustCompile(`<option value="([^"]+)" selected>direction</option>`).FindStringSubmatch(body)
	if m == nil {
		t.Fatal("classe de service de camille introuvable")
	}
	// Sarah loses her own class (default), her domain's default becomes direction.
	h.spy.mu.Lock()
	h.spy.noOwnCOS, h.spy.domainCOS = locked, m[1]
	h.spy.mu.Unlock()
	if body := h.account(locked); !strings.Contains(body, "<dd>après 5 échecs, pour 30m</dd>") {
		t.Error("la classe par défaut du domaine")
	}
	h.spy.mu.Lock()
	h.spy.cosErr = &admin.Refused{Reason: "permission denied: need right listCos"}
	h.spy.mu.Unlock()
	res, body := h.get("/ngadmin/comptes/camille.bernard@exemple.test/sessions")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "selon sa classe de service, que vous ne pouvez pas lire") {
		t.Errorf("classes illisibles : %d", res.StatusCode)
	}
}

// lockOf takes the policy from the account when it sets it, else from its class of service; without
// the class of service, it does not guess.
func TestLockPolicy(t *testing.T) {
	cos := admin.Attrs{"zimbraPasswordLockoutEnabled": {"TRUE"}, "zimbraPasswordLockoutMaxFailures": {"10"},
		"zimbraPasswordLockoutDuration": {"1h"}}
	if l := lockOf(admin.Attrs{"zimbraAccountStatus": {"lockout"}}, cos); !l.Locked || !l.Policy || !l.Enabled ||
		l.MaxFailures != "10" || l.Duration != "1h" {
		t.Errorf("hérité de la classe de service : %+v", l)
	}
	own := admin.Attrs{"zimbraPasswordLockoutEnabled": {"FALSE"}, "zimbraPasswordLockoutMaxFailures": {"3"}}
	if l := lockOf(own, cos); l.Enabled || l.MaxFailures != "3" || l.Duration != "1h" {
		t.Errorf("le compte l'emporte : %+v", l)
	}
	if l := lockOf(own, nil); l.Policy {
		t.Errorf("sans classe de service, une politique incomplète n'est pas connue : %+v", l)
	}
	own.Set("zimbraPasswordLockoutDuration", "2h")
	if l := lockOf(own, nil); !l.Policy || l.Enabled {
		t.Errorf("toute sur le compte : %+v", l)
	}
}

// Closing the sessions changes zimbraAuthTokenValidityValue: the token sessions go, IMAP stays.
func TestCloseSessions(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/comptes/camille.bernard@exemple.test/sessions")
	res, _ := h.post("/ngadmin/comptes/camille.bernard@exemple.test/sessions/fermer", url.Values{"csrf": {tok}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("fermeture : %d", res.StatusCode)
	}
	body := h.account("camille.bernard@exemple.test")
	if !strings.Contains(body, "fermées") || strings.Contains(body, "<td>Webmail et SOAP</td>") || !strings.Contains(body, "<td>IMAP</td>") {
		t.Error("après fermeture : plus de session par jeton, IMAP reste")
	}
	if !strings.Contains(h.auditLines(), `"action":"account.sessions.close","soap":["ModifyAccount"],"cible":{"type":"account"`) ||
		!strings.Contains(h.auditLines(), `"apres":{"zimbraAuthTokenValidityValue":"1"}`) {
		t.Error("journal : la nouvelle valeur")
	}
	// Twice: the value goes on.
	h.post("/ngadmin/comptes/camille.bernard@exemple.test/sessions/fermer", url.Values{"csrf": {tok}})
	if !strings.Contains(h.auditLines(), `"apres":{"zimbraAuthTokenValidityValue":"2"}`) {
		t.Error("la valeur doit changer à chaque fois")
	}
}

// Closing one's own sessions ends the console's too.
func TestCloseOwnSessions(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	body := h.account("admin@exemple.test")
	if !strings.Contains(body, "votre propre compte") || !strings.Contains(body, "<td>Administration</td>") {
		t.Error("sa propre session d'administration, et l'avertissement")
	}
	tok := h.csrf("/ngadmin/comptes/admin@exemple.test/sessions")
	res, _ := h.post("/ngadmin/comptes/admin@exemple.test/sessions/fermer", url.Values{"csrf": {tok}})
	if res.StatusCode != http.StatusSeeOther || !strings.Contains(res.Header.Get("Location"), "/ngadmin/connexion") {
		t.Errorf("la console doit renvoyer aussitôt à la connexion : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if res, _ := h.get("/ngadmin/domaines"); res.StatusCode != http.StatusSeeOther || !strings.Contains(res.Header.Get("Location"), "/ngadmin/connexion") {
		t.Errorf("la session de la console doit être finie : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
}

// A delegated administrator: no getSessions, said in its place; closing the sessions of an account
// of his domain is his (zimbraAuthTokenValidityValue is domainAdminModifiable).
func TestSessionsDelegated(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	res, body := h.get("/ngadmin/comptes/hugo.lambert@filiale.test/sessions")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Le serveur ne vous montre pas cette partie") {
		t.Errorf("sessions d'un délégué : %d", res.StatusCode)
	}
	tok := h.csrf("/ngadmin/comptes/hugo.lambert@filiale.test/sessions")
	if res, _ := h.post("/ngadmin/comptes/hugo.lambert@filiale.test/sessions/fermer", url.Values{"csrf": {tok}}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("fermer dans son domaine : %d", res.StatusCode)
	}
	if res, _ := h.get("/ngadmin/comptes/camille.bernard@exemple.test/sessions"); res.StatusCode != http.StatusNotFound {
		t.Errorf("hors de son domaine (répond comme un compte absent) : %d", res.StatusCode)
	}
}

func TestSessionsAuditDownMeansNoWrite(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/comptes/" + locked + "/sessions")
	h.server.audit.Close()
	writes := h.writes()
	r1, _ := h.post("/ngadmin/comptes/"+locked+"/deverrouiller", url.Values{"csrf": {tok}})
	r2, _ := h.post("/ngadmin/comptes/camille.bernard@exemple.test/sessions/fermer", url.Values{"csrf": {tok}})
	if r1.StatusCode != http.StatusServiceUnavailable || r2.StatusCode != http.StatusServiceUnavailable || h.writes() != writes {
		t.Errorf("journal fermé : %d, %d, %d écriture(s)", r1.StatusCode, r2.StatusCode, h.writes()-writes)
	}
}
