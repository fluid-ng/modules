// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin/demo"
)

func (h *harness) writes() int {
	h.spy.mu.Lock()
	defer h.spy.mu.Unlock()
	return h.spy.writes
}

func TestAdminsListAndRoles(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	res, body := h.get("/ngadmin/administrateurs")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("liste : %d", res.StatusCode)
	}
	for _, want := range []string{`href="/ngadmin/administrateurs/admin@exemple.test"`, `href="/ngadmin/administrateurs/domaine@filiale.test"`,
		`href="/ngadmin/administrateurs/assistance@exemple.test"`, "compte technique", `href="/ngadmin/roles/support@exemple.test"`,
		"Rôle Assistance", `aria-current="page">Administrateurs`} {
		if !strings.Contains(body, want) {
			t.Errorf("liste : %s absent", want)
		}
	}
	if strings.Contains(body, "louis.moreau@exemple.test") {
		t.Error("un compte ordinaire n'est pas dans la liste")
	}
	if _, body := h.get("/ngadmin/comptes/louis.moreau@exemple.test"); !strings.Contains(body, `href="/ngadmin/administrateurs/louis.moreau@exemple.test"`) {
		t.Error("lien vers la fiche d'administration absent de la fiche du compte")
	}
}

// The sheet of an administrator: the role, the grants held through it, and what the server would
// let them do, computed for them on a target.
func TestAdminSheet(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	res, body := h.get("/ngadmin/administrateurs/assistance@exemple.test")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("fiche : %d", res.StatusCode)
	}
	for _, want := range []string{"admin délégué", `href="/ngadmin/roles/support@exemple.test"`, "setAccountPassword",
		`href="/ngadmin/domaines/exemple.test/droits">domaine exemple.test`, `id="retirer"`} {
		if !strings.Contains(body, want) {
			t.Errorf("fiche : %s absent", want)
		}
	}
	if !strings.Contains(h.auditLines(), `"action":"administrator.view","cible":{"type":"account"`) {
		t.Error("la consultation doit être au journal")
	}

	_, body = h.get("/ngadmin/administrateurs/assistance@exemple.test?cible_type=domain&cible=exemple.test")
	if !strings.Contains(body, "<h3>Droits sur le domaine exemple.test</h3>") || !strings.Contains(body, "<code class=\"sous\">listAccount</code>") ||
		!strings.Contains(body, "<code>zimbraAccountStatus</code>") {
		t.Error("droits effectifs sur exemple.test : ceux du rôle")
	}
	if _, body = h.get("/ngadmin/administrateurs/assistance@exemple.test?cible_type=domain&cible=filiale.test"); !strings.Contains(body, "Aucun droit ici") {
		t.Error("droits effectifs sur filiale.test : aucun")
	}
	if _, body = h.get("/ngadmin/administrateurs/assistance@exemple.test?cible_type=domain&cible=absent.test"); !strings.Contains(body, "Introuvable") {
		t.Error("cible absente")
	}
	if _, body = h.get("/ngadmin/administrateurs/assistance@exemple.test?cible_type=domain&cible="); !strings.Contains(body, "indiquez son nom") {
		t.Error("cible sans nom")
	}
	if _, body = h.get("/ngadmin/administrateurs/admin@exemple.test"); !strings.Contains(body, "Tous, sur tout.") || strings.Contains(body, `id="retirer"`) {
		t.Error("un administrateur global : tous les droits, et la console ne lui retire rien")
	}

	res, body = h.get("/ngadmin/roles/support@exemple.test")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `href="/ngadmin/administrateurs/assistance@exemple.test"`) ||
		!strings.Contains(body, "set.account.zimbraAccountStatus") || strings.Contains(body, "pas un rôle") {
		t.Errorf("rôle : %d", res.StatusCode)
	}
	if res, _ := h.get("/ngadmin/roles/absent@exemple.test"); res.StatusCode != http.StatusNotFound {
		t.Errorf("rôle absent : %d", res.StatusCode)
	}
}

// A delegated administrator sees what the server shows them: the administrators of their domain,
// no role, and the parts of a sheet they may read; the rest of the page stays.
func TestDelegatedAdminSeesWhatTheServerShows(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	_, body := h.get("/ngadmin/administrateurs")
	if !strings.Contains(body, `href="/ngadmin/administrateurs/domaine@filiale.test"`) || strings.Contains(body, "admin@exemple.test") ||
		!strings.Contains(body, "Aucun rôle visible") || strings.Contains(body, "exiger_2fa") {
		t.Error("liste d'un délégué : son domaine, aucun rôle, pas de case du second facteur")
	}
	res, body := h.get("/ngadmin/administrateurs/domaine@filiale.test?cible_type=domain&cible=filiale.test")
	if res.StatusCode != http.StatusOK || strings.Count(body, "Le serveur ne vous montre pas cette partie") != 3 {
		t.Errorf("fiche d'un délégué : %d, droits, domaines administrés et droits effectifs refusés par le serveur", res.StatusCode)
	}
	if strings.Contains(body, "Droits accordés <span") {
		t.Error("partie refusée : pas de compte, qui laisserait croire à « aucun »")
	}
	if res, _ := h.get("/ngadmin/roles/support@exemple.test"); res.StatusCode != http.StatusForbidden {
		t.Errorf("rôle vu par un délégué : %d", res.StatusCode)
	}
	// An account outside its domains answers as an account that is not there: same status, same page.
	res404, body404 := h.get("/ngadmin/administrateurs/n-existe-pas@exemple.test")
	res403, body403 := h.get("/ngadmin/administrateurs/camille.bernard@exemple.test")
	if res403.StatusCode != http.StatusNotFound || res404.StatusCode != http.StatusNotFound ||
		strings.ReplaceAll(body403, "camille.bernard", "x") != strings.ReplaceAll(body404, "n-existe-pas", "x") {
		t.Errorf("fiche d'administrateur hors de ses domaines : %d, absente : %d", res403.StatusCode, res404.StatusCode)
	}
}

// The dedicated test of naming: after five minutes, nothing is written before the password and the
// code; the server checks them; the confirmation's token is revoked; the audit holds the
// confirmation, then the intention with the flags before and after, never the password.
func TestNameAdminAsksSecondConfirmation(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	tok := h.csrf("/ngadmin/administrateurs")
	form := url.Values{"csrf": {tok}, "compte": {"Louis.Moreau@exemple.test"}, "exiger_2fa": {"on"}}
	writes := h.writes()
	res, body := h.post("/ngadmin/administrateurs/nommer", form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || h.writes() != writes {
		t.Fatalf("confirmation attendue : %d, %d écriture(s)", res.StatusCode, h.writes()-writes)
	}
	for _, f := range []string{`name="compte" value="Louis.Moreau@exemple.test"`, `name="exiger_2fa" value="on"`,
		"Nommer louis.moreau@exemple.test administrateur délégué, et exiger son second facteur", `href="/ngadmin/administrateurs">Annuler`} {
		if !strings.Contains(body, f) {
			t.Errorf("confirmation : %s absent", f)
		}
	}

	const secret = "mot-de-passe-de-confirmation"
	form.Set("confirmer", "1")
	form.Set("motdepasse", secret)
	form.Set("code", "000000")
	if res, body = h.post("/ngadmin/administrateurs/nommer", form); res.StatusCode != http.StatusUnauthorized || h.writes() != writes ||
		strings.Contains(body, secret) {
		t.Fatalf("mauvais code : %d, %d écriture(s)", res.StatusCode, h.writes()-writes)
	}
	form.Set("code", demo.Code)
	res, _ = h.post("/ngadmin/administrateurs/nommer", form)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ngadmin/administrateurs/louis.moreau@exemple.test" || h.writes() != writes+1 {
		t.Fatalf("bon code : %d %s, %d écriture(s)", res.StatusCode, res.Header.Get("Location"), h.writes()-writes)
	}
	h.spy.mu.Lock()
	revoked := slices.Contains(h.spy.logouts, h.spy.tokens[len(h.spy.tokens)-2])
	h.spy.mu.Unlock()
	if !revoked {
		t.Error("le jeton de la confirmation doit être révoqué")
	}
	_, body = h.get("/ngadmin/administrateurs/louis.moreau@exemple.test")
	if !strings.Contains(body, "est administrateur délégué.") || !strings.Contains(body, "admin délégué") || !strings.Contains(body, "exigé") {
		t.Error("nommé, second facteur exigé")
	}
	lines := h.auditLines()
	if strings.Contains(lines, secret) {
		t.Error("le mot de passe est dans le journal")
	}
	i := strings.Index(lines, `"action":"confirmation","resultat":"ok"`)
	j := strings.Index(lines, `"action":"administrator.name","soap":["ModifyAccount"],"cible":{"type":"account"`)
	if i < 0 || j < i {
		t.Fatal("journal : la confirmation, puis l'intention")
	}
	for _, want := range []string{`"zimbraIsDelegatedAdminAccount":"TRUE"`, `"zimbraFeatureTwoFactorAuthRequired":"TRUE"`} {
		if !strings.Contains(lines[j:], want) {
			t.Errorf("journal : %s absent", want)
		}
	}

	// Within the five minutes, taking the quality away goes straight through; the grants stay,
	// suspended, and the sheet says so.
	form = url.Values{"csrf": {tok}, "compte": {"assistance@exemple.test"}, "retour": {"fiche"}}
	res, _ = h.post("/ngadmin/administrateurs/retirer", form)
	if res.StatusCode != http.StatusSeeOther || h.writes() != writes+2 {
		t.Fatalf("retrait : %d", res.StatusCode)
	}
	_, body = h.get("/ngadmin/administrateurs/assistance@exemple.test")
	if !strings.Contains(body, "pas administrateur") || !strings.Contains(body, "mais suspendus") || !strings.Contains(body, "setAccountPassword") {
		t.Error("retiré : ses droits restent, suspendus")
	}
	if !strings.Contains(h.auditLines(), `"action":"administrator.remove"`) {
		t.Error("journal : retrait absent")
	}
}

// What the console refuses by itself, before asking anything: an address that is not one, an
// account that is not there, a global administrator. Nothing is written.
func TestNameAdminRefusals(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/administrateurs")
	writes := h.writes()
	for compte, want := range map[string]string{
		"louis.moreau":            "adresse complète",
		"absent@exemple.test":     "Aucun compte à cette adresse",
		"admin@exemple.test":      "administrateur global",
		"domaine@filiale.test/..": "adresse complète",
	} {
		res, body := h.post("/ngadmin/administrateurs/nommer", url.Values{"csrf": {tok}, "compte": {compte}})
		if res.StatusCode < 400 || !strings.Contains(body, want) {
			t.Errorf("%s : %d, %q attendu", compte, res.StatusCode, want)
		}
	}
	if res, _ := h.post("/ngadmin/administrateurs/nommer", url.Values{"csrf": {tok}, "compte": {"domaine@filiale.test"}}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("déjà délégué : %d", res.StatusCode)
	}
	if h.writes() != writes {
		t.Errorf("%d écriture(s)", h.writes()-writes)
	}
}

// A delegated administrator names in their domain, as the server lets them (conception § 9.2,
// n° 9); asking for the second factor as well is the server's to refuse, and it does.
func TestDelegatedAdminNames(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	tok := h.csrf("/ngadmin/administrateurs")
	writes := h.writes()
	res, body := h.post("/ngadmin/administrateurs/nommer", url.Values{"csrf": {tok}, "compte": {"hugo.lambert@filiale.test"}, "exiger_2fa": {"on"}})
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body, "Le serveur a refusé") || h.writes() != writes+1 {
		t.Errorf("second facteur demandé par un délégué : %d, %d écriture(s)", res.StatusCode, h.writes()-writes)
	}
	res, _ = h.post("/ngadmin/administrateurs/nommer", url.Values{"csrf": {tok}, "compte": {"hugo.lambert@filiale.test"}})
	if res.StatusCode != http.StatusSeeOther || h.writes() != writes+2 {
		t.Errorf("nommer dans son domaine : %d", res.StatusCode)
	}
	if res, _ := h.post("/ngadmin/administrateurs/nommer", url.Values{"csrf": {tok}, "compte": {"louis.moreau@exemple.test"}}); res.StatusCode < 400 || h.writes() != writes+2 {
		t.Errorf("hors de son domaine : %d", res.StatusCode)
	}
	lines := h.auditLines()
	if !strings.Contains(lines, `"action":"administrator.name"`) || !strings.Contains(lines, `"resultat":"refuse"`) {
		t.Error("journal : le refus du serveur et le nommage")
	}
}

// « Accorder » and « Nommer » are offered to a global administrator only. A delegate's naming,
// asked all the same, stays the server's to judge (TestDelegatedAdminNames).
func TestGrantAndNameNotOfferedToTheDelegate(t *testing.T) {
	pages := []struct{ path, form string }{
		{"/ngadmin/domaines/filiale.test/droits", `action="/ngadmin/droits/accorder"`},
		{"/ngadmin/administrateurs", `action="/ngadmin/administrateurs/nommer"`},
		{"/ngadmin/administrateurs/hugo.lambert@filiale.test", `action="/ngadmin/administrateurs/nommer"`},
	}
	for _, who := range []string{"admin@exemple.test", "domaine@filiale.test"} {
		h := newHarness(t)
		h.signIn(who)
		global := who == "admin@exemple.test"
		for _, pg := range pages {
			res, body := h.get(pg.path)
			if res.StatusCode != http.StatusOK {
				t.Errorf("%s, %s : %d", who, pg.path, res.StatusCode)
				continue
			}
			if shown := strings.Contains(body, pg.form); shown != global {
				t.Errorf("%s, %s : formulaire montré %v, attendu %v", who, pg.path, shown, global)
			}
		}
	}
}

// The intention comes before the server is asked: with the audit closed, neither a naming nor a
// grant reaches the directory.
func TestAuditDownMeansNoNamingNorGrant(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/administrateurs")
	h.server.audit.Close()
	writes, grants := h.writes(), h.grants()
	res, body := h.post("/ngadmin/administrateurs/nommer", url.Values{"csrf": {tok}, "compte": {"louis.moreau@exemple.test"}})
	if res.StatusCode != http.StatusServiceUnavailable || h.writes() != writes || !strings.Contains(body, "sans trace") {
		t.Errorf("nommer, journal fermé : %d, %d écriture(s)", res.StatusCode, h.writes()-writes)
	}
	res, _ = h.post("/ngadmin/droits/accorder", h.grantForm(tok))
	if res.StatusCode != http.StatusServiceUnavailable || h.grants() != grants {
		t.Errorf("accorder, journal fermé : %d, %d appel(s)", res.StatusCode, h.grants()-grants)
	}
}
