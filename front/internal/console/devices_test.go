// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
	"github.com/fluid-ng/modules/front/internal/easadmin"
)

// withEAS gives the harness the demo EAS, as -demo does: exemple.test allows remote wipe,
// filiale.test does not.
func (h *harness) withEAS() *easadmin.Demo {
	d := easadmin.NewDemo(time.Now(), easadmin.DirectoryCheck(h.spy), "exemple.test")
	h.server.UseEAS(d)
	return d
}

var accountLink = regexp.MustCompile(`href="/ngadmin/comptes/([^"/]+@[^"/]+)"`)

// withDevice finds an account of the domain that has devices in the demo EAS: they are made from
// its name, the same in any instance.
func (h *harness) withDevice(domain string) (string, easadmin.Device) {
	h.t.Helper()
	probe := easadmin.NewDemo(time.Now(), func(context.Context, string, string, string, string) (bool, error) { return true, nil })
	_, body := h.get("/ngadmin/domaines/" + domain)
	for _, m := range accountLink.FindAllStringSubmatch(body, -1) {
		if l, _ := probe.Devices(context.Background(), easadmin.Caller{}, m[1]); len(l.List) > 0 {
			return m[1], l.List[0]
		}
	}
	h.t.Fatalf("aucun compte de %s avec un appareil dans la démo", domain)
	return "", easadmin.Device{}
}

func (h *harness) wipeForm(account string, dev easadmin.Device, extra url.Values) url.Values {
	f := url.Values{"csrf": {h.csrf("/ngadmin/comptes/" + account + "/appareils")}, "appareil": {dev.ID}, "type": {easadmin.KindFull}}
	for k, v := range extra {
		f[k] = v
	}
	return f
}

func TestDevicesOnlyWithEAS(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	if _, body := h.get("/ngadmin/comptes/camille.bernard@exemple.test"); strings.Contains(body, "/appareils") {
		t.Error("lien vers les appareils sans fluid-ng-eas")
	}
	if res, _ := h.get("/ngadmin/comptes/camille.bernard@exemple.test/appareils"); res.StatusCode != http.StatusNotFound {
		t.Errorf("page des appareils sans fluid-ng-eas : %d", res.StatusCode)
	}
	h.withEAS()
	if _, body := h.get("/ngadmin/comptes/camille.bernard@exemple.test"); !strings.Contains(body, `href="/ngadmin/comptes/camille.bernard@exemple.test/appareils"`) {
		t.Error("lien « Appareils ActiveSync » absent de la fiche du compte")
	}
	if _, body := h.get("/ngadmin/domaines/exemple.test"); !strings.Contains(body, `href="/ngadmin/domaines/exemple.test/appareils"`) {
		t.Error("lien « Appareils ActiveSync » absent de la fiche du domaine")
	}
}

func TestDevicesPage(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.withEAS()
	account, dev := h.withDevice("exemple.test")
	res, body := h.get("/ngadmin/comptes/" + account + "/appareils")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `<code class="sous">`+dev.ID+"</code>") || !strings.Contains(body, "Effacer : remise à l&#39;état d&#39;usine") {
		t.Fatalf("appareils de %s : %d", account, res.StatusCode)
	}
	if !strings.Contains(body, `disabled title="nécessite une montée de protocole (prévue)">Compte seul</button>`) {
		t.Error("« Compte seul » montré, désactivé, avec sa raison")
	}
	if !strings.Contains(h.auditLines(), `"action":"account.devices.view","cible":{"type":"account"`) {
		t.Error("la consultation doit être au journal")
	}
}

// Wiping cannot be undone: the password and the code are asked every time, even a minute after
// the last code.
// The wipe asks the password and a code: the sign-in's do not open the window (lots_test.go
// checks the window itself).
func TestWipeReauthenticated(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	d := h.withEAS()
	account, dev := h.withDevice("exemple.test")
	res, body := h.post("/ngadmin/comptes/"+account+"/appareils/effacer", h.wipeForm(account, dev, nil))
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `name="motdepasse"`) {
		t.Fatalf("effacement sans confirmation, code de la connexion encore frais : %d", res.StatusCode)
	}
	for _, want := range []string{dev.ID, "revient à l&#39;état d&#39;usine, sans retour possible", "valent 15 minutes",
		`name="appareil" value="` + dev.ID + `"`, `name="type" value="complet"`} {
		if !strings.Contains(body, want) {
			t.Errorf("récapitulatif : %q absent", want)
		}
	}
	if l, _ := d.Devices(context.Background(), easadmin.Caller{Token: h.sessionToken()}, account); l.List[0].Wipe != "" {
		t.Fatal("effacé avant la confirmation")
	}
	// A wrong code: nothing asked of EAS.
	res, _ = h.post("/ngadmin/comptes/"+account+"/appareils/effacer", h.wipeForm(account, dev, url.Values{"confirmer": {"1"},
		"motdepasse": {"x-essai"}, "code": {"000000"}}))
	if res.StatusCode != http.StatusUnauthorized || strings.Contains(h.auditLines(), `"action":"account.device.wipe"`) {
		t.Fatalf("mauvais code : %d", res.StatusCode)
	}
	res, _ = h.post("/ngadmin/comptes/"+account+"/appareils/effacer", h.wipeForm(account, dev, url.Values{"confirmer": {"1"},
		"motdepasse": {"x-essai"}, "code": {demo.Code}}))
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("effacement confirmé : %d", res.StatusCode)
	}
	if _, body = h.get(res.Header.Get("Location")); !strings.Contains(body, "Effacement demandé pour") || !strings.Contains(body, "effacement demandé</span>") {
		t.Error("l'effacement demandé n'est pas dit")
	}
	lines := h.auditLines()
	for _, want := range []string{`"phase":"intention"`, `"action":"account.device.wipe"`, `"appareil":"` + easadmin.Short(dev.ID) + `"`,
		`"apres":{"effacement":"complet"}`} {
		if !strings.Contains(lines, want) {
			t.Errorf("journal : %s absent", want)
		}
	}
	if strings.Contains(lines, dev.ID) {
		t.Error("l'identifiant entier de l'appareil au journal : ses 8 premiers caractères suffisent")
	}
	// Asked again: already asked, nothing more.
	before := strings.Count(lines, `"action":"account.device.wipe"`)
	res, _ = h.post("/ngadmin/comptes/"+account+"/appareils/effacer", h.wipeForm(account, dev, url.Values{"confirmer": {"1"},
		"motdepasse": {"x-essai"}, "code": {demo.Code}}))
	if res.StatusCode != http.StatusSeeOther || strings.Count(h.auditLines(), `"action":"account.device.wipe"`) != before {
		t.Errorf("second effacement du même appareil : %d", res.StatusCode)
	}
}

func TestAccountOnlyNeverSent(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.withEAS()
	account, dev := h.withDevice("exemple.test")
	res, body := h.post("/ngadmin/comptes/"+account+"/appareils/effacer", h.wipeForm(account, dev, url.Values{"type": {easadmin.KindAccountOnly}}))
	if res.StatusCode != http.StatusConflict || !strings.Contains(body, "nécessite une montée de protocole") || strings.Contains(body, `name="motdepasse"`) {
		t.Errorf("compte seul : %d", res.StatusCode)
	}
	if res, _ := h.post("/ngadmin/comptes/"+account+"/appareils/effacer", h.wipeForm(account, dev, url.Values{"type": {"tout"}})); res.StatusCode != http.StatusBadRequest {
		t.Errorf("type inconnu : %d", res.StatusCode)
	}
	if strings.Contains(h.auditLines(), `"action":"account.device.wipe"`) {
		t.Error("une intention écrite pour ce qui ne part pas")
	}
}

// A domain that has not opted in: no wipe offered, and none asked.
func TestWipeNeedsTheDomain(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.withEAS()
	account, dev := h.withDevice("filiale.test")
	_, body := h.get("/ngadmin/comptes/" + account + "/appareils")
	if strings.Contains(body, "/appareils/effacer") || !strings.Contains(body, "n&#39;est pas permis pour les comptes de filiale.test") {
		t.Error("domaine sans l'option : bouton offert, ou rien dit")
	}
	res, body := h.post("/ngadmin/comptes/"+account+"/appareils/effacer", h.wipeForm(account, dev, nil))
	if res.StatusCode != http.StatusForbidden || strings.Contains(body, `name="motdepasse"`) {
		t.Errorf("effacement dans un domaine sans l'option : %d", res.StatusCode)
	}
}

// EAS judges, with the rights « Admin de domaine » holds: setting zimbraFeatureMobileSyncEnabled on an
// account of its domain shows the devices; on the domain, getDomain reads the opt-in, and nothing
// offers to change it, which needs modifyDomain: a POST anyway is refused by EAS, which names the right.
func TestDevicesForDelegate(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	account, dev := h.withDevice("filiale.test")
	h = newHarness(t)
	h.signIn("domaine@filiale.test")
	h.withEAS()
	if _, body := h.get("/ngadmin/comptes/" + account); !strings.Contains(body, `/ngadmin/comptes/`+account+`/appareils"`) {
		t.Error("le lien vers les appareils, droit tenu")
	}
	res, body := h.get("/ngadmin/comptes/" + account + "/appareils")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, easadmin.Short(dev.ID)) {
		t.Errorf("appareils d'un compte de son domaine : %d", res.StatusCode)
	}
	res, body = h.get("/ngadmin/domaines/filiale.test/appareils")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "effacement à distance non permis") || strings.Contains(body, `name="effacement"`) {
		t.Errorf("réglage du domaine, lu sans formulaire : %d", res.StatusCode)
	}
	tok := h.csrf("/ngadmin/domaines/filiale.test/appareils")
	res, body = h.post("/ngadmin/domaines/filiale.test/appareils", url.Values{"csrf": {tok}, "effacement": {"permis"}})
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body, "le droit modifyDomain sur le domaine") {
		t.Errorf("changer le réglage sans modifyDomain : %d", res.StatusCode)
	}
	if !strings.Contains(h.auditLines(), `"action":"domain.remote_wipe"`) || !strings.Contains(h.auditLines(), `"code":"eas.right"`) {
		t.Error("le refus au journal")
	}
}

// Without the right, no link; a refusal by EAS names the right it checked, and is journaled. An EAS
// before 0.1.0-zcsng15 names none: the console says the right that one checked.
func TestDevicesRefusalNamesRight(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	account, _ := h.withDevice("filiale.test")
	h = newHarness(t)
	h.signIn("domaine@filiale.test")
	h.withEAS()
	h.spy.rights = &admin.Rights{Known: true}
	if _, body := h.get("/ngadmin/comptes/" + account); strings.Contains(body, `/ngadmin/comptes/`+account+`/appareils"`) {
		t.Error("pas de lien sans le droit")
	}
	res, body := h.get("/ngadmin/comptes/" + account + "/appareils")
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body, "le droit set.account.zimbraFeatureMobileSyncEnabled sur le compte") {
		t.Errorf("refus qui nomme le droit : %d", res.StatusCode)
	}
	if !strings.Contains(h.auditLines(), `"action":"account.devices.view","cible":{"type":"account"`) ||
		!strings.Contains(h.auditLines(), `"resultat":"refuse","code":"eas.right"`) {
		t.Error("le refus doit être au journal")
	}
	for on, want := range map[string]string{"account": "modifyAccount sur le compte", "domain": "modifyDomain sur le domaine"} {
		if _, pb := easProblem(french, &easadmin.Error{Status: http.StatusForbidden, Reason: easadmin.ReasonRight}, on, "f.test"); !strings.Contains(pb.Message, want) {
			t.Errorf("EAS sans droit nommé, %s : %q", on, pb.Message)
		}
	}
}

func TestDomainOptIn(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.withEAS()
	_, body := h.get("/ngadmin/domaines/filiale.test/appareils")
	if !strings.Contains(body, "effacement à distance non permis") || !strings.Contains(body, `name="effacement" value="permis"`) {
		t.Fatal("filiale.test : l'option et le moyen de la donner")
	}
	tok := h.csrf("/ngadmin/domaines/filiale.test/appareils")
	// The code of the sign-in is fresh: the second confirmation is not asked again.
	res, _ := h.post("/ngadmin/domaines/filiale.test/appareils", url.Values{"csrf": {tok}, "effacement": {"permis"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("permettre : %d", res.StatusCode)
	}
	if !strings.Contains(h.auditLines(), `"action":"domain.remote_wipe","cible":{"type":"domain"`) ||
		!strings.Contains(h.auditLines(), `"avant":{"effacement_permis":false}`) || !strings.Contains(h.auditLines(), `"apres":{"effacement_permis":true}`) {
		t.Error("journal : le réglage avant et après")
	}
	account, _ := h.withDevice("filiale.test")
	if _, body := h.get("/ngadmin/comptes/" + account + "/appareils"); !strings.Contains(body, "/appareils/effacer") {
		t.Error("option donnée, et toujours pas de bouton")
	}
	// Later, the second confirmation is asked.
	h.later(confirmWindow + time.Minute)
	res, body = h.post("/ngadmin/domaines/filiale.test/appareils", url.Values{"csrf": {tok}, "effacement": {"refuse"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `name="motdepasse"`) || !strings.Contains(body, `name="effacement" value="refuse"`) {
		t.Errorf("retirer l'option, 6 minutes plus tard : %d", res.StatusCode)
	}
	if res, _ := h.post("/ngadmin/domaines/filiale.test/appareils", url.Values{"csrf": {tok}, "effacement": {"oui"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("choix inconnu : %d", res.StatusCode)
	}
}

// EAS's console interface off, or nothing on the socket: said, not hidden.
func TestEASDown(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	dir, err := os.MkdirTemp("", "eas")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "admin.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	go http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "console interface off", http.StatusNotFound)
	}))
	h.server.UseEAS(easadmin.New(path))
	res, body := h.get("/ngadmin/comptes/camille.bernard@exemple.test/appareils")
	if res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, "fluid-ng-eas-config status") {
		t.Errorf("interface éteinte : %d", res.StatusCode)
	}
	l.Close()
	os.Remove(path)
	if _, body := h.get("/ngadmin/comptes/camille.bernard@exemple.test"); strings.Contains(body, "/appareils") {
		t.Error("socket absent : le lien doit disparaître")
	}
}

// An error of EAS (here a 502: it could not check the right with Zimbra) is shown as an error, not as
// an empty list: the page must not read « aucun appareil » when EAS did not answer.
func TestDeviceErrorNotEmptyList(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	dir, err := os.MkdirTemp("", "eas")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "admin.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "upstream check failed", http.StatusBadGateway)
	}))
	h.server.UseEAS(easadmin.New(path))
	res, body := h.get("/ngadmin/comptes/camille.bernard@exemple.test/appareils")
	if res.StatusCode != http.StatusBadGateway {
		t.Errorf("502 attendu, eu %d", res.StatusCode)
	}
	if !strings.Contains(body, "pas pu vérifier vos droits") {
		t.Errorf("le message d'erreur manque : %.300q", body)
	}
	if !strings.Contains(body, `class="message erreur"`) {
		t.Error("l'erreur doit s'afficher comme une erreur, pas en « vide »")
	}
	if strings.Contains(body, "Aucun appareil") {
		t.Error("une erreur ne doit pas se lire « aucun appareil »")
	}
}

// stubEAS answers with what a device could have said of itself.
type stubEAS struct{ list easadmin.Devices }

func (s stubEAS) Available() bool              { return true }
func (s stubEAS) Health(context.Context) error { return nil }
func (s stubEAS) Devices(context.Context, easadmin.Caller, string) (easadmin.Devices, error) {
	return s.list, nil
}
func (s stubEAS) Wipe(context.Context, easadmin.Caller, string, string, string) error { return nil }
func (s stubEAS) DomainWipe(context.Context, easadmin.Caller, string) (bool, error) {
	return false, nil
}
func (s stubEAS) SetDomainWipe(context.Context, easadmin.Caller, string, bool) error { return nil }

func TestDeviceTextEscaped(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.server.UseEAS(stubEAS{easadmin.Devices{List: []easadmin.Device{{ID: "ABC123", Type: `<img src=x onerror=alert(1)>`, Last: time.Now()}}}})
	_, body := h.get("/ngadmin/comptes/camille.bernard@exemple.test/appareils")
	if strings.Contains(body, "<img src=x") || !strings.Contains(body, "&lt;img src=x onerror=alert(1)&gt;") {
		t.Error("le type d'appareil doit être échappé")
	}
}

// A consultation refused before EAS is even asked — a delegate who cannot read the account — still
// leaves a « refuse » line in the audit journal (VM C58: such a refusal left no trace before).
func TestDeviceConsultationRefusalAudited(t *testing.T) {
	h := newHarness(t)
	h.withEAS()
	h.signIn("domaine@filiale.test")                                 // delegate of filiale.test only
	res, _ := h.get("/ngadmin/comptes/admin@exemple.test/appareils") // outside the delegate's domain
	if res.StatusCode != http.StatusNotFound {                       // as an account that is not there; the audit still says « refuse »
		t.Fatalf("une consultation hors droits répond comme un compte absent : %d", res.StatusCode)
	}
	found := false
	for _, ln := range strings.Split(strings.TrimSpace(h.auditLines()), "\n") {
		if strings.Contains(ln, `"action":"account.devices.view"`) && strings.Contains(ln, `"resultat":"refuse"`) {
			found = true
		}
	}
	if !found {
		t.Errorf("la consultation refusée doit laisser une ligne refuse au journal :\n%s", h.auditLines())
	}
}
