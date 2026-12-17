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

// In the demo, « default » closes ActiveSync and « direction » opens it; camille.bernard is in
// « direction ».
const syncName = "camille.bernard@exemple.test"

func (h *harness) syncPost(name, value string, extra url.Values) (*http.Response, string) {
	h.t.Helper()
	f := url.Values{"csrf": {h.csrf("/ngadmin/comptes/" + name)}, "activesync": {value}}
	for k, v := range extra {
		f[k] = v
	}
	return h.post("/ngadmin/comptes/"+name+"/activesync", f)
}

func TestActiveSyncView(t *testing.T) {
	for _, c := range []struct {
		own, class   string
		open, closed bool
		words        string
	}{
		{"", "TRUE", true, false, "hérité de la classe (ouvert)"},
		{"", "FALSE", false, true, "hérité de la classe (fermé)"},
		{"", "", false, false, "hérité de la classe"},
		{"TRUE", "FALSE", true, false, "ouvert"},
		{"FALSE", "TRUE", false, true, "fermé"},
		{"FALSE", "", false, true, "fermé"},
	} {
		v := activeSyncView{Own: c.own, Class: c.class}
		if v.Open() != c.open || v.Closed() != c.closed || v.WordsIn(french) != c.words {
			t.Errorf("%q sur %q : ouvert %v, fermé %v, %q", c.own, c.class, v.Open(), v.Closed(), v.WordsIn(french))
		}
	}
	if (activeSyncView{}).Show() || !(activeSyncView{Can: true}).Show() || !(activeSyncView{Class: "FALSE"}).Show() {
		t.Error("Show : la carte paraît à qui peut la changer, ou quand elle a quelque chose à dire")
	}
}

func TestNewActiveSyncView(t *testing.T) {
	a := &admin.Account{Attrs: admin.Attrs{mobileSync: {"true"}}}
	if v := newActiveSyncView(a, admin.Rights{Known: true}, "", true); v.Own != "TRUE" || v.Class != "FALSE" || v.Can {
		t.Errorf("valeur propre en minuscules, classe sans l'attribut : %+v", v)
	}
	a = &admin.Account{Attrs: admin.Attrs{mobileSync: {"peut-être"}}}
	if v := newActiveSyncView(a, admin.AllRights, "TRUE", false); v.Own != "" || v.Class != "" || !v.Can {
		t.Errorf("valeur inconnue, classe illisible : %+v", v)
	}
}

func TestClassSetting(t *testing.T) {
	cos := []admin.COS{{ID: "d", Name: "default", Attrs: admin.Attrs{mobileSync: {"FALSE"}}}, {ID: "x", Name: "direction", Attrs: admin.Attrs{mobileSync: {"TRUE"}}},
		{ID: "n", Name: "nue", Attrs: admin.Attrs{}}}
	own := &admin.Account{Attrs: admin.Attrs{"zimbraCOSId": {"x"}}}
	none := &admin.Account{Attrs: admin.Attrs{}}
	for _, c := range []struct {
		name  string
		a     *admin.Account
		def   string
		read  bool
		want  string
		known bool
	}{
		{"sa classe", own, "", false, "TRUE", true},
		{"celle du domaine", none, "x", true, "TRUE", true},
		{"default", none, "", true, "FALSE", true},
		{"domaine illisible", none, "x", false, "", false},
		{"classe non listée", &admin.Account{Attrs: admin.Attrs{"zimbraCOSId": {"autre"}}}, "", true, "", false},
		{"classe sans l'attribut", &admin.Account{Attrs: admin.Attrs{"zimbraCOSId": {"n"}}}, "", true, "", true},
	} {
		if got, known := classSetting(c.a, cos, c.def, c.read, mobileSync); got != c.want || known != c.known {
			t.Errorf("%s : %q, %v", c.name, got, known)
		}
	}
}

// The card is there only with fluid-ng-eas, as the link to the devices.
func TestActiveSyncCardOnlyWithEAS(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	if _, body := h.get("/ngadmin/comptes/" + syncName); strings.Contains(body, `id="activesync"`) {
		t.Error("carte ActiveSync sans fluid-ng-eas")
	}
	h.withEAS()
	_, body := h.get("/ngadmin/comptes/" + syncName)
	for _, want := range []string{`id="activesync"`, `action="/ngadmin/comptes/camille.bernard@exemple.test/activesync"`,
		`<option value="">hérité de la classe (ouvert)</option>`} {
		if !strings.Contains(body, want) {
			t.Errorf("fiche : %q absent", want)
		}
	}
	if strings.Contains(body, `id="activesync-ferme"`) {
		t.Error("ouvert par la classe : rien à signaler")
	}
}

// Opening: the second confirmation first, past five minutes, then the write, with the attribute
// before and after in the journal. The card then says it.
func TestActiveSyncOpenAsksConfirmation(t *testing.T) {
	h := newHarness(t)
	h.withEAS()
	h.signIn("admin@exemple.test")
	h.setAccount(syncName, admin.Attrs{"zimbraCOSId": {h.cosID("default")}})
	_, body := h.get("/ngadmin/comptes/" + syncName)
	if !strings.Contains(body, `id="activesync-ferme">ActiveSync est fermé pour ce compte, par sa classe de service`) ||
		!strings.Contains(body, "hérité de la classe (fermé)") {
		t.Fatal("la fiche doit dire qu'ActiveSync est fermé par la classe")
	}
	h.later(confirmWindow + time.Minute)
	res, body := h.syncPost(syncName, "TRUE", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || h.accountWrites() != 0 {
		t.Fatalf("confirmation attendue : %d, %d", res.StatusCode, h.accountWrites())
	}
	if !strings.Contains(body, "ActiveSync de camille.bernard@exemple.test : hérité de la classe (fermé) → ouvert. Un téléphone pourra se synchroniser avec ce compte par mot de passe.") ||
		!strings.Contains(body, `name="activesync" value="TRUE"`) {
		t.Error("la confirmation doit dire l'action et porter le choix")
	}
	res, _ = h.syncPost(syncName, "TRUE", url.Values{"confirmer": {"1"}, "motdepasse": {"x-essai"}, "code": {"000000"}})
	if res.StatusCode != http.StatusUnauthorized || h.accountWrites() != 0 {
		t.Errorf("mauvais code : %d, %d", res.StatusCode, h.accountWrites())
	}
	res, _ = h.syncPost(syncName, "TRUE", url.Values{"confirmer": {"1"}, "motdepasse": {"x-essai"}, "code": {demo.Code}})
	if res.StatusCode != http.StatusSeeOther || h.fwdAttrs(syncName).Get(mobileSync) != "TRUE" {
		t.Fatalf("après la confirmation : %d, %q", res.StatusCode, h.fwdAttrs(syncName).Get(mobileSync))
	}
	log := h.auditLines()
	if !strings.Contains(log, `"action":"account.activesync"`) || !strings.Contains(log, `"ModifyAccount"`) || strings.Count(log, `"`+mobileSync+`"`) < 2 {
		t.Errorf("journal : %s", log)
	}
	_, body = h.get("/ngadmin/comptes/" + syncName)
	if strings.Contains(body, `id="activesync-ferme"`) || !strings.Contains(body, `<option value="TRUE" selected>ouvert</option>`) {
		t.Error("la fiche doit dire ouvert")
	}
}

// Closing asks nothing more, past five minutes too; the card then says it, by the account's own
// setting.
func TestActiveSyncCloseAsksNothing(t *testing.T) {
	h := newHarness(t)
	h.withEAS()
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	res, _ := h.syncPost(syncName, "FALSE", nil)
	if res.StatusCode != http.StatusSeeOther || h.fwdAttrs(syncName).Get(mobileSync) != "FALSE" {
		t.Fatalf("fermer : %d, %q", res.StatusCode, h.fwdAttrs(syncName).Get(mobileSync))
	}
	_, body := h.get("/ngadmin/comptes/" + syncName)
	if !strings.Contains(body, `id="activesync-ferme">ActiveSync est fermé pour ce compte : ses téléphones`) {
		t.Error("la fiche doit dire fermé, par le compte")
	}
	// The same choice again: nothing to write.
	if res, _ := h.syncPost(syncName, "FALSE", nil); res.StatusCode != http.StatusSeeOther || h.accountWrites() != 1 {
		t.Errorf("rien à enregistrer : %d, %d écriture(s)", res.StatusCode, h.accountWrites())
	}
}

// Back to the class: it opens when the class opens, and then asks the confirmation; it closes
// when the class closes, and asks nothing. The attribute is removed from the account.
func TestActiveSyncBackToTheClass(t *testing.T) {
	h := newHarness(t)
	h.withEAS()
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	h.setAccount(syncName, admin.Attrs{mobileSync: {"FALSE"}})
	res, body := h.syncPost(syncName, "", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "ActiveSync de camille.bernard@exemple.test : fermé → hérité de la classe (ouvert). Un téléphone") {
		t.Fatalf("la classe ouvre : confirmation attendue, %d", res.StatusCode)
	}
	h.setAccount(syncName, admin.Attrs{mobileSync: {"TRUE"}, "zimbraCOSId": {h.cosID("default")}})
	if res, _ := h.syncPost(syncName, "", nil); res.StatusCode != http.StatusSeeOther || len(h.fwdAttrs(syncName)[mobileSync]) != 0 {
		t.Errorf("la classe ferme : %d, %v", res.StatusCode, h.fwdAttrs(syncName)[mobileSync])
	}
}

// A class the console cannot read, one the delegate does not hold: giving the account back to it
// may open, and asks the confirmation.
func TestActiveSyncUnknownClassAsksConfirmation(t *testing.T) {
	h := newHarness(t)
	h.withEAS()
	name := "hugo.lambert@filiale.test"
	h.setAccount(name, admin.Attrs{mobileSync: {"FALSE"}, "zimbraCOSId": {h.cosID("direction")}})
	h.signIn("domaine@filiale.test")
	h.later(confirmWindow + time.Minute)
	_, body := h.get("/ngadmin/comptes/" + name)
	if !strings.Contains(body, `<option value="">hérité de la classe</option>`) {
		t.Error("classe illisible : la carte ne dit pas sa valeur")
	}
	res, body := h.syncPost(name, "", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || h.accountWrites() != 0 {
		t.Errorf("confirmation attendue : %d, %d", res.StatusCode, h.accountWrites())
	}
}

// An administrator's account: closing too waits for the confirmation.
func TestActiveSyncAdminAccount(t *testing.T) {
	h := newHarness(t)
	h.withEAS()
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	h.setAccount("domaine@filiale.test", admin.Attrs{mobileSync: {"TRUE"}})
	res, body := h.syncPost("domaine@filiale.test", "FALSE", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "ActiveSync de domaine@filiale.test : ouvert → fermé.") || h.accountWrites() != 0 {
		t.Fatalf("confirmation attendue : %d, %d", res.StatusCode, h.accountWrites())
	}
}

// A value the card does not offer; then a delegate without the right: the card reads only, and the
// console refuses before the server.
func TestActiveSyncRefusals(t *testing.T) {
	h := newHarness(t)
	h.withEAS()
	h.signIn("domaine@filiale.test")
	name := "hugo.lambert@filiale.test"
	if res, _ := h.syncPost(name, "PEUT-ETRE", nil); res.StatusCode != http.StatusBadRequest {
		t.Errorf("valeur inattendue : %d", res.StatusCode)
	}
	h.spy.mu.Lock()
	h.spy.rights = &admin.Rights{Known: true, GetAll: true, Presets: map[string]bool{}}
	h.spy.mu.Unlock()
	_, body := h.get("/ngadmin/comptes/" + name)
	if strings.Contains(body, `/activesync"`) || !strings.Contains(body, "<dt>ActiveSync</dt><dd>hérité de la classe (fermé)</dd>") {
		t.Error("sans le droit, la carte se lit seulement")
	}
	res, body := h.syncPost(name, "FALSE", nil)
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body, "le droit de poser zimbraFeatureMobileSyncEnabled") {
		t.Errorf("sans le droit : %d", res.StatusCode)
	}
	if h.accountWrites() != 0 {
		t.Errorf("rien ne doit être écrit : %d", h.accountWrites())
	}
}

// « Admin de domaine » holds the attribute: the delegate has the card, and the confirmation to open.
func TestActiveSyncForDelegate(t *testing.T) {
	h := newHarness(t)
	h.withEAS()
	h.signIn("domaine@filiale.test")
	name := "hugo.lambert@filiale.test"
	_, body := h.get("/ngadmin/comptes/" + name)
	if !strings.Contains(body, `action="/ngadmin/comptes/`+name+`/activesync"`) {
		t.Fatal("le délégué doit avoir la carte")
	}
	if res, _ := h.syncPost(name, "FALSE", nil); res.StatusCode != http.StatusSeeOther || h.fwdAttrs(name).Get(mobileSync) != "FALSE" {
		t.Errorf("délégué, fermer : %d", res.StatusCode)
	}
}

// The devices page says it when ActiveSync is closed for the account, and where it opens.
func TestDevicesSayActiveSyncClosed(t *testing.T) {
	h := newHarness(t)
	h.withEAS()
	h.signIn("admin@exemple.test")
	name, _ := h.withDevice("exemple.test")
	h.setAccount(name, admin.Attrs{mobileSync: {"FALSE"}})
	_, body := h.get("/ngadmin/comptes/" + name + "/appareils")
	if !strings.Contains(body, `id="activesync-ferme">ActiveSync est fermé pour ce compte : fluid-ng-eas refuse ses appareils`) ||
		!strings.Contains(body, `href="/ngadmin/comptes/`+name+`#activesync">fiche du compte</a>`) {
		t.Error("la page des appareils doit dire fermé")
	}
	h.setAccount(name, admin.Attrs{mobileSync: {"TRUE"}})
	if _, body := h.get("/ngadmin/comptes/" + name + "/appareils"); strings.Contains(body, `id="activesync-ferme"`) {
		t.Error("ouvert : rien à signaler")
	}
	h.setAccount(name, admin.Attrs{mobileSync: nil, "zimbraCOSId": {h.cosID("default")}})
	if _, body := h.get("/ngadmin/comptes/" + name + "/appareils"); !strings.Contains(body, "ActiveSync est fermé pour ce compte, par sa classe de service") {
		t.Error("fermé par la classe : la page doit le dire")
	}
}

// The class of service: ActiveSync goes through the second confirmation, both ways.
func TestCOSActiveSyncNeedsConfirmation(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	_, sheet := h.get("/ngadmin/cos/default")
	if !strings.Contains(sheet, `<input type="checkbox" name="activesync"  >`) {
		t.Fatal("la case ActiveSync doit être sur la fiche de la classe")
	}
	post := func(f url.Values) (*http.Response, string) {
		f.Set("csrf", h.csrf("/ngadmin/cos/default"))
		f.Set("champs", "activesync")
		return h.post("/ngadmin/cos/default", f)
	}
	writes := h.cosWrites()
	res, body := post(url.Values{"activesync": {"on"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || !strings.Contains(body, "ActiveSync : non → oui") ||
		h.cosWrites() != writes {
		t.Fatalf("ouvrir : confirmation attendue, %d", res.StatusCode)
	}
	if res, _ = post(confirmWith(url.Values{"activesync": {"on"}}, "x-essai", demo.Code)); res.StatusCode != http.StatusSeeOther || h.cosWrites() != writes+1 {
		t.Fatalf("après la confirmation : %d", res.StatusCode)
	}
	h.later(3 * confirmWindow) // later sets the clock from now: 15 minutes, 9 after the confirmation
	res, body = post(url.Values{})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "ActiveSync : oui → non") || h.cosWrites() != writes+1 {
		t.Errorf("fermer : confirmation attendue, %d", res.StatusCode)
	}
}

// Without a second factor required, an administrator who has none confirms a gesture with the password alone, and
// the journal says it; required, the same answer is a refusal.
func TestConfirmationOnThePasswordWhenTheSecondFactorIsNotRequired(t *testing.T) {
	h := newHarness(t)
	h.withEAS()
	tok := h.csrf("/ngadmin/connexion")
	if res, _ := h.post("/ngadmin/connexion", url.Values{"csrf": {tok}, "compte": {"sans2fa@exemple.test"}, "motdepasse": {"demo"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("entrée : %d", res.StatusCode)
	}
	h.setAccount(syncName, admin.Attrs{"zimbraCOSId": {h.cosID("default")}})
	h.later(confirmWindow + time.Minute)
	if res, body := h.syncPost(syncName, "TRUE", nil); res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") ||
		!strings.Contains(body, "Code, si votre compte a un second facteur") || strings.Contains(body, `name="code" inputmode="numeric" autocomplete="one-time-code" required`) {
		t.Fatalf("la confirmation doit dire que le code est facultatif : %d", res.StatusCode)
	}
	res, _ := h.syncPost(syncName, "TRUE", url.Values{"confirmer": {"1"}, "motdepasse": {"x-essai"}})
	if res.StatusCode != http.StatusSeeOther || h.fwdAttrs(syncName).Get(mobileSync) != "TRUE" {
		t.Fatalf("après le mot de passe seul : %d, %q", res.StatusCode, h.fwdAttrs(syncName).Get(mobileSync))
	}
	if !strings.Contains(h.auditLines(), `"action":"confirmation"`) || !strings.Contains(h.auditLines(), `"detail":"without a second factor"`) {
		t.Errorf("journal : %s", h.auditLines())
	}

	h2 := newHarness(t)
	h2.withEAS()
	h2.server.RequireSecondFactor(true)
	h2.signIn("admin@exemple.test")
	h2.setAccount(syncName, admin.Attrs{"zimbraCOSId": {h2.cosID("default")}})
	h2.later(confirmWindow + time.Minute)
	if res, _ := h2.syncPost(syncName, "TRUE", url.Values{"confirmer": {"1"}, "motdepasse": {"x-essai"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("exigé, sans code : %d", res.StatusCode)
	}
}
