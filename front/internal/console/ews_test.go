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

func (h *harness) ewsPost(name, value string, extra url.Values) (*http.Response, string) {
	h.t.Helper()
	f := url.Values{"csrf": {h.csrf("/ngadmin/comptes/" + name)}, "ews": {value}}
	for k, v := range extra {
		f[k] = v
	}
	return h.post("/ngadmin/comptes/"+name+"/ews", f)
}

// offerEws makes Exchange available on the server of the test: the program's package is installed, and Zimbra carries
// the flag from build 5.
func (h *harness) offerEws() {
	h.t.Helper()
	h.server.ewsFlagFrom = 5
	h.server.packages = func() (map[string]string, error) { return map[string]string{ewsPackage: "0.1.0-a"}, nil }
	h.server.zimbraVersion = func() (string, error) { return "10.1.21.1796648400-1.u22+zcsng7", nil }
}

// Nothing of Exchange is shown unless the program is installed and Zimbra carries the flag: no card, no case on the
// class, no line on the modules page. Each case that lacks one of the two is told apart.
func TestEwsIsShownOnlyWhenTheServerOffersIt(t *testing.T) {
	zimbra := func(v string) func() (string, error) { return func() (string, error) { return v, nil } }
	pkgs := func(m map[string]string) func() (map[string]string, error) {
		return func() (map[string]string, error) { return m, nil }
	}
	for _, c := range []struct {
		name  string
		setup func(h *harness)
		shown bool
	}{
		{"tout y est", func(h *harness) {}, true},
		{"programme absent", func(h *harness) { h.server.packages = pkgs(map[string]string{"fluid-ng-admin": "0.7.5-e"}) }, false},
		{"paquets illisibles", func(h *harness) {
			h.server.packages = func() (map[string]string, error) { return nil, http.ErrNotSupported }
		}, false},
		{"Zimbra sans le drapeau (build trop ancien)", func(h *harness) { h.server.zimbraVersion = zimbra("10.1.21.1796648400-1.u22+zcsng3") }, false},
		{"Zimbra sans numéro de build", func(h *harness) { h.server.zimbraVersion = zimbra("10.1.21-1") }, false},
		{"Zimbra illisible", func(h *harness) {
			h.server.zimbraVersion = func() (string, error) { return "", http.ErrNotSupported }
		}, false},
		{"aucune version ne porte le drapeau encore", func(h *harness) { h.server.ewsFlagFrom = 0 }, false}, // ewsFlagBuild is 0 in the sources
	} {
		h := newHarness(t)
		h.signIn("admin@exemple.test")
		h.offerEws()
		c.setup(h)
		_, account := h.get("/ngadmin/comptes/" + syncName)
		_, class := h.get("/ngadmin/cos/default")
		_, modules := h.get("/ngadmin/modules")
		got := map[string]bool{
			"carte":   strings.Contains(account, `id="ews"`),
			"case":    strings.Contains(class, `name="ews"`),
			"modules": strings.Contains(modules, "fluid-ng-exchange-zimbra"),
		}
		for part, in := range got {
			if in != c.shown {
				t.Errorf("%s : %s montré = %v, attendu %v", c.name, part, in, c.shown)
			}
		}
		if !c.shown && (strings.Contains(account, "Exchange") || strings.Contains(class, "Exchange") || strings.Contains(modules, "Exchange")) {
			t.Errorf("%s : une mention d'Exchange reste", c.name)
		}
	}
}

// What is shown when it is offered: the card, the limits, the case of the class; no line on the program being absent.
func TestEwsCardWhenOffered(t *testing.T) {
	h := newHarness(t)
	h.offerEws()
	h.signIn("admin@exemple.test")
	_, body := h.get("/ngadmin/comptes/" + syncName)
	for _, want := range []string{`id="ews"`, `action="/ngadmin/comptes/camille.bernard@exemple.test/ews"`,
		`<option value="">hérité de la classe (fermé)</option>`, `id="ews-ferme">Exchange (EWS) est fermé pour ce compte, par sa classe de service`,
		`id="ews-limites"`, "pas de MAPI", "double authentification est refusée par ce programme"} {
		if !strings.Contains(body, want) {
			t.Errorf("fiche : %q absent", want)
		}
	}
	if strings.Contains(body, `id="ews-pas-offert"`) {
		t.Error("offert : pas de ligne « ce serveur ne propose pas »")
	}
	_, class := h.get("/ngadmin/cos/default")
	if !strings.Contains(class, `name="ews"`) || !strings.Contains(class, `name="champs" value="ews"`) {
		t.Error("la case de la classe est absente alors qu'Exchange est offert")
	}
	_, modules := h.get("/ngadmin/modules")
	if !strings.Contains(modules, "fluid-ng-exchange-zimbra") {
		t.Error("la page des modules doit lister le programme quand Exchange est offert")
	}
}

// A setting already open by hand stays visible when the server does not offer Exchange, to be closed; it says so.
func TestAnOpenEwsSettingStaysVisibleToBeClosed(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.server.packages = func() (map[string]string, error) { return map[string]string{}, nil }
	h.setAccount(syncName, admin.Attrs{ewsEnabled: {"TRUE"}})
	_, body := h.get("/ngadmin/comptes/" + syncName)
	if !strings.Contains(body, `id="ews"`) || !strings.Contains(body, `<option value="TRUE" selected>ouvert</option>`) ||
		!strings.Contains(body, `id="ews-pas-offert">Ce serveur ne propose pas Exchange (EWS)`) {
		t.Fatal("ouvert à la main, le réglage doit rester visible, avec la mention que le serveur ne l'offre pas")
	}
	h.later(confirmWindow + time.Minute)
	if res, _ := h.ewsPost(syncName, "FALSE", nil); res.StatusCode != http.StatusSeeOther || h.fwdAttrs(syncName).Get(ewsEnabled) != "FALSE" {
		t.Errorf("fermer : %d, %q", res.StatusCode, h.fwdAttrs(syncName).Get(ewsEnabled))
	}
	_, body = h.get("/ngadmin/comptes/" + syncName)
	if strings.Contains(body, `id="ews"`) {
		t.Error("fermé et non offert : plus rien")
	}
	// A class that has it open keeps its case, and its list of fields, so that it can be closed.
	cos := h.cosID("default")
	if _, err := h.demoDir().ModifyCOS(h.asAdmin(), cos, admin.Attrs{ewsEnabled: {"TRUE"}}); err != nil {
		t.Fatal(err)
	}
	_, class := h.get("/ngadmin/cos/default")
	if !strings.Contains(class, `name="ews"`) || !strings.Contains(class, `name="champs" value="ews"`) {
		t.Error("une classe qui l'a ouvert garde la case et sa ligne de champs")
	}
}

// journal.
func TestEwsOpenAsksConfirmation(t *testing.T) {
	h := newHarness(t)
	h.offerEws()
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	res, body := h.ewsPost(syncName, "TRUE", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || h.accountWrites() != 0 {
		t.Fatalf("confirmation attendue : %d, %d", res.StatusCode, h.accountWrites())
	}
	if !strings.Contains(body, "Exchange (EWS) de camille.bernard@exemple.test : hérité de la classe (fermé) → ouvert. Un client Exchange pourra se connecter à ce compte par mot de passe.") ||
		!strings.Contains(body, `name="ews" value="TRUE"`) {
		t.Error("la confirmation doit dire l'action et porter le choix")
	}
	res, _ = h.ewsPost(syncName, "TRUE", url.Values{"confirmer": {"1"}, "motdepasse": {"x-essai"}, "code": {"000000"}})
	if res.StatusCode != http.StatusUnauthorized || h.accountWrites() != 0 {
		t.Errorf("mauvais code : %d, %d", res.StatusCode, h.accountWrites())
	}
	res, _ = h.ewsPost(syncName, "TRUE", url.Values{"confirmer": {"1"}, "motdepasse": {"x-essai"}, "code": {demo.Code}})
	if res.StatusCode != http.StatusSeeOther || h.fwdAttrs(syncName).Get(ewsEnabled) != "TRUE" {
		t.Fatalf("après la confirmation : %d, %q", res.StatusCode, h.fwdAttrs(syncName).Get(ewsEnabled))
	}
	log := h.auditLines()
	if !strings.Contains(log, `"action":"account.ews"`) || !strings.Contains(log, `"ModifyAccount"`) || strings.Count(log, `"`+ewsEnabled+`"`) < 2 {
		t.Errorf("journal : %s", log)
	}
	_, body = h.get("/ngadmin/comptes/" + syncName)
	if strings.Contains(body, `id="ews-ferme"`) || !strings.Contains(body, `<option value="TRUE" selected>ouvert</option>`) {
		t.Error("la fiche doit dire ouvert")
	}
}

// Closing asks nothing more; the same choice again writes nothing; ActiveSync is left as it was.
func TestEwsCloseAsksNothingAndLeavesActiveSyncAlone(t *testing.T) {
	h := newHarness(t)
	h.offerEws()
	h.signIn("admin@exemple.test")
	h.setAccount(syncName, admin.Attrs{ewsEnabled: {"TRUE"}, mobileSync: {"TRUE"}})
	h.later(confirmWindow + time.Minute)
	res, _ := h.ewsPost(syncName, "FALSE", nil)
	if res.StatusCode != http.StatusSeeOther || h.fwdAttrs(syncName).Get(ewsEnabled) != "FALSE" || h.fwdAttrs(syncName).Get(mobileSync) != "TRUE" {
		t.Fatalf("fermer : %d, %q, ActiveSync %q", res.StatusCode, h.fwdAttrs(syncName).Get(ewsEnabled), h.fwdAttrs(syncName).Get(mobileSync))
	}
	if res, _ := h.ewsPost(syncName, "FALSE", nil); res.StatusCode != http.StatusSeeOther || h.accountWrites() != 1 {
		t.Errorf("rien à enregistrer : %d, %d écriture(s)", res.StatusCode, h.accountWrites())
	}
}

// Back to the class: the attribute is removed from the account.
func TestEwsBackToTheClass(t *testing.T) {
	h := newHarness(t)
	h.offerEws()
	h.signIn("admin@exemple.test")
	h.setAccount(syncName, admin.Attrs{ewsEnabled: {"FALSE"}})
	h.later(confirmWindow + time.Minute)
	if res, _ := h.ewsPost(syncName, "", nil); res.StatusCode != http.StatusSeeOther || len(h.fwdAttrs(syncName)[ewsEnabled]) != 0 {
		t.Errorf("la classe ferme : %d, %v", res.StatusCode, h.fwdAttrs(syncName)[ewsEnabled])
	}
}

func TestEwsRefusals(t *testing.T) {
	h := newHarness(t)
	h.offerEws()
	h.signIn("admin@exemple.test")
	if res, _ := h.ewsPost(syncName, "PEUT-ETRE", nil); res.StatusCode != http.StatusBadRequest {
		t.Errorf("valeur inattendue : %d", res.StatusCode)
	}
	h = newHarness(t)
	h.offerEws()
	h.signIn("domaine@filiale.test")
	name := "hugo.lambert@filiale.test"
	h.spy.mu.Lock()
	h.spy.rights = &admin.Rights{Known: true, GetAll: true, Presets: map[string]bool{}}
	h.spy.mu.Unlock()
	_, body := h.get("/ngadmin/comptes/" + name)
	if strings.Contains(body, `/ews"`) || !strings.Contains(body, "<dt>Exchange (EWS)</dt><dd>hérité de la classe (fermé)</dd>") {
		t.Error("sans le droit, la carte se lit seulement")
	}
	res, body := h.ewsPost(name, "TRUE", nil)
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body, "le droit de poser zimbraFeatureEwsEnabled") {
		t.Errorf("sans le droit : %d", res.StatusCode)
	}
	if h.accountWrites() != 0 {
		t.Errorf("rien ne doit être écrit : %d", h.accountWrites())
	}
}

// A class that opens Exchange for all its accounts goes through the confirmation too, in either direction.
func TestCOSEwsNeedsConfirmation(t *testing.T) {
	h := newHarness(t)
	h.offerEws()
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	_, sheet := h.get("/ngadmin/cos/default")
	if !strings.Contains(sheet, `<input type="checkbox" name="ews"  >`) {
		t.Fatal("la case Exchange doit être sur la fiche de la classe")
	}
	post := func(f url.Values) (*http.Response, string) {
		f.Set("csrf", h.csrf("/ngadmin/cos/default"))
		f.Set("champs", "ews")
		return h.post("/ngadmin/cos/default", f)
	}
	writes := h.cosWrites()
	res, body := post(url.Values{"ews": {"on"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || !strings.Contains(body, "Exchange (EWS) : non réglé → oui") ||
		h.cosWrites() != writes {
		i := strings.Index(body, "→")
		t.Fatalf("ouvrir : confirmation attendue, %d, %q", res.StatusCode, body[max(0, i-200):min(len(body), i+100)])
	}
	if res, _ = post(confirmWith(url.Values{"ews": {"on"}}, "x-essai", demo.Code)); res.StatusCode != http.StatusSeeOther || h.cosWrites() != writes+1 {
		t.Fatalf("après la confirmation : %d", res.StatusCode)
	}
}

// Closing asks nothing, except on an administrator's account, as every change there.
func TestEwsCloseOnAnAdministratorAccountAsksConfirmation(t *testing.T) {
	h := newHarness(t)
	h.offerEws()
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	h.setAccount("domaine@filiale.test", admin.Attrs{ewsEnabled: {"TRUE"}})
	res, body := h.ewsPost("domaine@filiale.test", "FALSE", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Exchange (EWS) de domaine@filiale.test : ouvert → fermé.") || h.accountWrites() != 0 {
		t.Fatalf("confirmation attendue : %d, %d", res.StatusCode, h.accountWrites())
	}
}
