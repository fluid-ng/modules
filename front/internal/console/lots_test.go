// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
)

func (s *spy) DeleteAccount(ctx context.Context, id string) error {
	s.mu.Lock()
	hook := s.deleteHook
	s.mu.Unlock()
	if hook != nil {
		if err := hook(id); err != nil {
			return err
		}
	}
	return s.Directory.DeleteAccount(ctx, id)
}

func (s *spy) AddAlias(ctx context.Context, id, alias string) error {
	s.mu.Lock()
	err := s.aliasErr
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.Directory.AddAlias(ctx, id, alias)
}

var lotPath = regexp.MustCompile(`^/ngadmin/lots/[0-9a-f]+$`)

// prepare posts accounts to delete, as « Supprimer la sélection » does, and returns the lot's page.
func (h *harness) prepare(domain string, accounts ...string) string {
	h.t.Helper()
	res, _ := h.post("/ngadmin/lots", url.Values{"csrf": {h.csrf("/ngadmin/domaines/" + domain)}, "domaine": {domain},
		"compte": accounts})
	if loc := res.Header.Get("Location"); res.StatusCode != http.StatusSeeOther || !lotPath.MatchString(loc) {
		h.t.Fatalf("lot non préparé : %d %q", res.StatusCode, loc)
		return ""
	} else {
		return loc
	}
}

// launch confirms a lot with what is retyped, the password and the code when withCode.
func (h *harness) launch(lot string, typed url.Values, withCode bool) (*http.Response, string) {
	h.t.Helper()
	f := url.Values{"csrf": {h.csrf(lot)}}
	for k, v := range typed {
		f[k] = v
	}
	if withCode {
		f.Set("confirmer", "1")
		f.Set("motdepasse", "x-essai")
		f.Set("code", demo.Code)
	}
	return h.post(lot+"/lancer", f)
}

// finished waits for the lots that run, then reads the lot's page.
func (h *harness) finished(lot string) string {
	h.t.Helper()
	h.server.lotsRunning.Wait()
	res, body := h.get(lot)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Terminé") {
		h.t.Fatalf("lot non terminé : %d", res.StatusCode)
	}
	return body
}

func (h *harness) gone(account string) bool {
	res, _ := h.get("/ngadmin/comptes/" + account)
	return res.StatusCode == http.StatusNotFound
}

func (h *harness) adminCtx() context.Context {
	return admin.WithToken(context.Background(), h.sessionToken())
}

func TestDeleteAccountsLot(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	_, body := h.get("/ngadmin/domaines/exemple.test")
	for _, want := range []string{`name="compte" value="camille.bernard@exemple.test" form="selection"`, `id="selection"`,
		`value="admin@exemple.test" form="selection" aria-label="Choisir admin@exemple.test" disabled`,
		`value="zcs-ng-exporter@exemple.test" form="selection" aria-label="Choisir zcs-ng-exporter@exemple.test" disabled`} {
		if !strings.Contains(body, want) {
			t.Errorf("liste : %s absent", want)
		}
	}
	lot := h.prepare("exemple.test", "camille.bernard@exemple.test", "Louis.Moreau@exemple.test ", "admin@exemple.test",
		"zcs-ng-exporter@exemple.test", "personne@exemple.test", "camille.bernard@exemple.test")
	_, body = h.get(lot)
	for _, want := range []string{"2 comptes à supprimer", "camille.bernard@exemple.test", "louis.moreau@exemple.test",
		"votre propre compte", "compte technique", "introuvable", "Retapez le nombre de comptes à supprimer, 2"} {
		if !strings.Contains(body, want) {
			t.Errorf("récapitulatif : %q absent", want)
		}
	}
	// A wrong number: nothing asked, nothing deleted.
	if res, body := h.launch(lot, url.Values{"nombre": {"3"}}, false); res.StatusCode != http.StatusBadRequest ||
		!strings.Contains(body, "rien n&#39;a été supprimé") {
		t.Fatalf("mauvais nombre : %d", res.StatusCode)
	}
	// The code of the sign-in does not open the window.
	if res, body := h.launch(lot, url.Values{"nombre": {"2"}}, false); res.StatusCode != http.StatusOK ||
		!strings.Contains(body, `name="motdepasse"`) || !strings.Contains(body, `name="nombre" value="2"`) {
		t.Fatalf("suppression sans mot de passe ni code juste après la connexion : %d", res.StatusCode)
	}
	if strings.Contains(h.auditLines(), `"action":"account.delete"`) {
		t.Fatal("une intention écrite avant la confirmation")
	}
	if res, _ := h.launch(lot, url.Values{"nombre": {"2"}}, true); res.StatusCode != http.StatusSeeOther ||
		res.Header.Get("Location") != lot {
		t.Fatalf("lot confirmé : %d", res.StatusCode)
	}
	body = h.finished(lot)
	if strings.Count(body, `<span class="etiquette fait">supprimé</span>`) != 2 || !strings.Contains(body, "2 supprimés.") {
		t.Error("la page de fin ne dit pas les deux comptes supprimés")
	}
	if !h.gone("camille.bernard@exemple.test") || !h.gone("louis.moreau@exemple.test") || h.gone("admin@exemple.test") ||
		h.gone("zcs-ng-exporter@exemple.test") {
		t.Error("supprimés : pas ceux du lot")
	}
	id := strings.TrimPrefix(lot, "/ngadmin/lots/")
	lines := h.auditLines()
	if n := strings.Count(lines, `"lot":"`+id+`","action":"account.delete"`); n != 4 {
		t.Errorf("journal : %d lignes account.delete du lot, 4 attendues (intention et résultat de chaque compte)", n)
	}

	// Within 15 minutes of that code, another lot does not ask it again.
	lot = h.prepare("exemple.test", "ines.david@exemple.test")
	if res, _ := h.launch(lot, url.Values{"nombre": {"1"}}, false); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("second lot dans la fenêtre : %d", res.StatusCode)
	}
	h.finished(lot)
	// The window does not lengthen: 16 minutes after the code, asked again.
	h.server.now = func() time.Time { return time.Now().Add(16 * time.Minute) }
	lot = h.prepare("exemple.test", "gabriel.robert@exemple.test")
	if res, body := h.launch(lot, url.Values{"nombre": {"1"}}, false); res.StatusCode != http.StatusOK ||
		!strings.Contains(body, `name="motdepasse"`) {
		t.Fatalf("après 15 minutes, pas de mot de passe demandé : %d", res.StatusCode)
	}
}

// A failure does not stop the lot; an entry gone in the meantime is said so.
func TestLotGoesOnAfterAFailure(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	first := h.prepare("exemple.test", "camille.bernard@exemple.test", "louis.moreau@exemple.test", "ines.david@exemple.test")
	other := h.prepare("exemple.test", "ines.david@exemple.test")
	if res, _ := h.launch(other, url.Values{"nombre": {"1"}}, true); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("lot : %d", res.StatusCode)
	}
	h.finished(other)
	a, err := h.spy.Account(h.adminCtx(), "camille.bernard@exemple.test")
	if err != nil {
		t.Fatal(err)
	}
	h.spy.mu.Lock()
	h.spy.deleteHook = func(id string) error {
		if id == a.ID {
			return &admin.Refused{Reason: "permission denied: need right: deleteAccount"}
		}
		return nil
	}
	h.spy.mu.Unlock()
	if res, _ := h.launch(first, url.Values{"nombre": {"3"}}, false); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("lot : %d", res.StatusCode)
	}
	body := h.finished(first)
	for _, want := range []string{"1 supprimé, 1 refusé, 1 introuvable.", "need right: deleteAccount",
		"Introuvable : supprimé entre-temps ?"} {
		if !strings.Contains(body, want) {
			t.Errorf("page de fin : %q absent", want)
		}
	}
	if h.gone("camille.bernard@exemple.test") || !h.gone("louis.moreau@exemple.test") {
		t.Error("le refus du premier a arrêté le lot, ou l'a supprimé")
	}
	if !strings.Contains(h.auditLines(), `"resultat":"refuse","code":"service.PERM_DENIED"`) {
		t.Error("journal : le refus n'est pas écrit")
	}
}

func TestStopLot(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	lot := h.prepare("exemple.test", "camille.bernard@exemple.test", "louis.moreau@exemple.test")
	// The first deletion waits until the lot is stopped.
	entered, release := make(chan struct{}, 1), make(chan struct{})
	var first sync.Once
	h.spy.mu.Lock()
	h.spy.deleteHook = func(string) error {
		first.Do(func() {
			entered <- struct{}{}
			<-release
		})
		return nil
	}
	h.spy.mu.Unlock()
	if res, _ := h.launch(lot, url.Values{"nombre": {"2"}}, true); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("lot : %d", res.StatusCode)
	}
	<-entered
	res, body := h.get(lot)
	if res.Header.Get("Refresh") == "" || !strings.Contains(body, `hx-trigger="every 2s"`) || !strings.Contains(body, "/arreter") {
		t.Error("un lot en cours : ni rechargement, ni bouton pour l'arrêter")
	}
	if res, _ := h.post(lot+"/arreter", url.Values{"csrf": {h.csrf(lot)}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("arrêter : %d", res.StatusCode)
	}
	close(release)
	body = h.finished(lot)
	if !strings.Contains(body, "1 supprimé, 1 non tenté.") || !strings.Contains(body, "Lot arrêté par admin@exemple.test.") {
		t.Errorf("la page ne dit pas l'arrêt : %s", body[strings.Index(body, `id="lot"`):])
	}
	if !strings.Contains(h.auditLines(), `"action":"batch.stop"`) {
		t.Error("journal : arrêt absent")
	}
}

// One lot at a time per session, even when two tabs launch theirs at once: both pass the first check, then the
// password and the code; only one starts.
func TestOneLotAtATime(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	names := []string{"alice.morel", "anna.fontaine"}
	lots := []string{h.prepare("exemple.test", names[0]+"@exemple.test"), h.prepare("exemple.test", names[1]+"@exemple.test")}
	tok := h.csrf(lots[0])
	// Both launches wait for each other in the confirmation, past the first check; the deletion waits until the end,
	// so that the lot that starts is still running when the other is marked.
	arrived, both, release := make(chan struct{}, 2), make(chan struct{}), make(chan struct{})
	go func() {
		<-arrived
		<-arrived
		close(both)
	}()
	h.spy.mu.Lock()
	h.spy.loginHook = func() {
		arrived <- struct{}{}
		<-both
	}
	h.spy.deleteHook = func(string) error {
		<-release
		return nil
	}
	h.spy.mu.Unlock()
	codes := make([]int, len(lots))
	var wg sync.WaitGroup
	for i, lot := range lots {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f := url.Values{"csrf": {tok}, "nombre": {"1"}, "confirmer": {"1"}, "motdepasse": {"x-essai"}, "code": {demo.Code}}
			req, err := http.NewRequest(http.MethodPost, h.srv.URL+lot+"/lancer", strings.NewReader(f.Encode()))
			if err != nil {
				return
			}
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Sec-Fetch-Site", "same-origin")
			if res, err := h.client.Do(req); err == nil {
				res.Body.Close()
				codes[i] = res.StatusCode
			}
		}()
	}
	wg.Wait()
	close(release)
	h.server.lotsRunning.Wait()
	started, busy := 0, 0
	for _, c := range codes {
		switch c {
		case http.StatusSeeOther:
			started++
		case http.StatusConflict:
			busy++
		}
	}
	if started != 1 || busy != 1 {
		t.Fatalf("lancements simultanés : %v ; un lot devait partir, l'autre être refusé (409)", codes)
	}
	deleted := 0
	for _, n := range names {
		if h.gone(n + "@exemple.test") {
			deleted++
		}
	}
	if deleted != 1 {
		t.Errorf("%d comptes supprimés, 1 attendu", deleted)
	}
}

// A lot is its session's: another session of the same administrator does not see it.
func TestLotOfItsSession(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	lot := h.prepare("exemple.test", "camille.bernard@exemple.test")
	jar, _ := cookiejar.New(nil)
	other := *h
	other.client = &http.Client{Jar: jar, CheckRedirect: h.client.CheckRedirect}
	other.signIn("admin@exemple.test")
	if res, _ := other.get(lot); res.StatusCode != http.StatusNotFound {
		t.Errorf("le lot d'une autre session : %d", res.StatusCode)
	}
	if res, _ := other.post(lot+"/lancer", url.Values{"csrf": {other.csrf("/ngadmin/domaines")}, "nombre": {"1"}}); res.StatusCode != http.StatusNotFound {
		t.Errorf("lancer le lot d'une autre session : %d", res.StatusCode)
	}
}

func TestDeleteDomainLot(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	ctx := h.adminCtx()
	if _, err := h.spy.CreateDomain(ctx, "client.test", admin.Attrs{}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"a@client.test", "b@client.test"} {
		if _, err := h.spy.CreateAccount(ctx, n, "x-essai-long-1", admin.Attrs{"displayName": {n}}); err != nil {
			t.Fatal(err)
		}
	}
	a, _ := h.spy.Account(ctx, "a@client.test")
	c, _ := h.spy.Account(ctx, "camille.bernard@exemple.test")
	for _, x := range [][2]string{{a.ID, "alias-a@client.test"}, {c.ID, "camille@client.test"}} {
		if err := h.spy.Directory.AddAlias(ctx, x[0], x[1]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.spy.Directory.CreateGroup(ctx, "liste@client.test", admin.Attrs{}); err != nil {
		t.Fatal(err)
	}
	_, body := h.get("/ngadmin/domaines/client.test")
	if !strings.Contains(body, `action="/ngadmin/domaines/client.test/supprimer"`) {
		t.Fatal("pas de carte « Supprimer le domaine » pour l'administrateur global")
	}
	res, _ := h.post("/ngadmin/domaines/client.test/supprimer", url.Values{"csrf": {h.csrf("/ngadmin/domaines/client.test")}})
	lot := res.Header.Get("Location")
	if res.StatusCode != http.StatusSeeOther || !lotPath.MatchString(lot) {
		t.Fatalf("lot du domaine : %d", res.StatusCode)
	}
	_, body = h.get(lot)
	for _, want := range []string{"2 comptes</strong> et leurs boîtes", "1 liste de distribution", "1 alias, qui partent avec",
		"1 alias qui vise un autre domaine", "camille@client.test", "vise camille.bernard@exemple.test",
		"Retapez le nom du domaine, client.test"} {
		if !strings.Contains(body, want) {
			t.Errorf("récapitulatif : %q absent", want)
		}
	}
	if res, _ := h.launch(lot, url.Values{"nom": {"client.tst"}}, true); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("mauvais nom : %d", res.StatusCode)
	}
	if res, _ := h.launch(lot, url.Values{"nom": {" Client.Test "}}, true); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("lot confirmé : %d", res.StatusCode)
	}
	body = h.finished(lot)
	if !strings.Contains(body, "5 supprimés.") {
		t.Error("page de fin : 5 entrées supprimées attendues (un alias, une liste, deux comptes, le domaine)")
	}
	if res, _ := h.get("/ngadmin/domaines/client.test"); res.StatusCode != http.StatusNotFound {
		t.Errorf("le domaine est encore là : %d", res.StatusCode)
	}
	if c, _ := h.spy.Account(ctx, "camille.bernard@exemple.test"); c == nil || strings.Contains(strings.Join(c.Aliases(), " "), "client.test") {
		t.Error("le compte de l'autre domaine a perdu plus que son alias, ou le garde")
	}
	lines := h.auditLines()
	id := strings.TrimPrefix(lot, "/ngadmin/lots/")
	for _, action := range []string{"alias.remove", "list.delete", "account.delete", "domain.delete"} {
		if !strings.Contains(lines, `"lot":"`+id+`","action":"`+action+`"`) {
			t.Errorf("journal : %s du lot absent", action)
		}
	}
	if i, j := strings.Index(lines, `"action":"account.delete"`), strings.Index(lines, `"action":"domain.delete"`); i < 0 || j < i {
		t.Error("journal : le domaine avant ses comptes")
	}
}

// The domain is not asked when an entry stayed; the summary refuses a domain that holds one's own
// account or a system account.
func TestDeleteDomainRefusals(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	res, body := h.post("/ngadmin/domaines/exemple.test/supprimer", url.Values{"csrf": {h.csrf("/ngadmin/domaines/exemple.test")}})
	if res.StatusCode != http.StatusConflict || !strings.Contains(body, "votre propre compte, admin@exemple.test") ||
		!strings.Contains(body, "un compte technique qui sert tout le serveur, zcs-ng-exporter@exemple.test") {
		t.Fatalf("domaine qui tient son propre compte : %d", res.StatusCode)
	}
	ctx := h.adminCtx()
	if _, err := h.spy.CreateDomain(ctx, "client.test", admin.Attrs{}); err != nil {
		t.Fatal(err)
	}
	a, err := h.spy.CreateAccount(ctx, "a@client.test", "x-essai-long-1", admin.Attrs{})
	if err != nil {
		t.Fatal(err)
	}
	h.spy.mu.Lock()
	h.spy.deleteHook = func(id string) error {
		if id == a.ID {
			return &admin.Refused{Reason: "permission denied: need right: deleteAccount"}
		}
		return nil
	}
	h.spy.mu.Unlock()
	res, _ = h.post("/ngadmin/domaines/client.test/supprimer", url.Values{"csrf": {h.csrf("/ngadmin/domaines/client.test")}})
	lot := res.Header.Get("Location")
	if res, _ := h.launch(lot, url.Values{"nom": {"client.test"}}, true); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("lot : %d", res.StatusCode)
	}
	body = h.finished(lot)
	if !strings.Contains(body, "Une entrée n&#39;a pas été supprimée : le serveur refuserait le domaine.") {
		t.Error("le domaine n'est pas dit « non tenté »")
	}
	if res, _ := h.get("/ngadmin/domaines/client.test"); res.StatusCode != http.StatusOK {
		t.Errorf("domaine supprimé malgré un compte resté : %d", res.StatusCode)
	}
	if strings.Contains(h.auditLines(), `"action":"domain.delete"`) {
		t.Error("journal : le domaine demandé alors qu'un compte restait")
	}
}

func TestDeleteNotOfferedToTheDelegate(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	_, body := h.get("/ngadmin/domaines/filiale.test")
	if strings.Contains(body, "/supprimer") {
		t.Error("carte « Supprimer le domaine » sans deleteDomain")
	}
	// Asked all the same: their own account is in the domain.
	res, body := h.post("/ngadmin/domaines/filiale.test/supprimer", url.Values{"csrf": {h.csrf("/ngadmin/domaines/filiale.test")}})
	if res.StatusCode != http.StatusConflict || !strings.Contains(body, "votre propre compte, domaine@filiale.test") {
		t.Errorf("domaine du délégué : %d", res.StatusCode)
	}
}

func TestRenameAccount(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	ctx := h.adminCtx()
	c, _ := h.spy.Account(ctx, "camille.bernard@exemple.test")
	page := "/ngadmin/comptes/camille.bernard@exemple.test"
	_, body := h.get(page)
	if !strings.Contains(body, page+`/renommer"`) || !strings.Contains(body, `name="id" value="`+c.ID+`"`) ||
		!strings.Contains(body, `name="garder" checked`) {
		t.Fatal("carte « Renommer » absente ou incomplète")
	}
	rename := func(account, id, to string, keep bool) (*http.Response, string) {
		f := url.Values{"csrf": {h.csrf("/ngadmin/comptes/" + account)}, "id": {id}, "adresse": {to}}
		if keep {
			f.Set("garder", "on")
		}
		return h.post("/ngadmin/comptes/"+account+"/renommer", f)
	}
	if res, _ := rename("camille.bernard@exemple.test", "autre", "camille.b@exemple.test", true); res.StatusCode != http.StatusConflict {
		t.Errorf("identifiant d'un autre compte : %d", res.StatusCode)
	}
	if res, _ := rename("camille.bernard@exemple.test", c.ID, "camille.b@inconnu.test", true); res.StatusCode != http.StatusNotFound {
		t.Errorf("domaine inconnu : %d", res.StatusCode)
	}
	res, _ := rename("camille.bernard@exemple.test", c.ID, " Camille.B@exemple.test", true)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ngadmin/comptes/camille.b@exemple.test" {
		t.Fatalf("renommer : %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if n, _ := h.spy.Account(ctx, "camille.b@exemple.test"); n == nil || n.ID != c.ID ||
		!strings.Contains(strings.Join(n.Aliases(), " "), "camille.bernard@exemple.test") {
		t.Error("renommé sans l'ancienne adresse en alias")
	}
	lines := h.auditLines()
	if !strings.Contains(lines, `"action":"account.rename"`) || !strings.Contains(lines, `"apres":{"adresse":"camille.b@exemple.test"}`) ||
		!strings.Contains(lines, `"action":"account.alias.add"`) {
		t.Error("journal : renommage ou alias absent")
	}
	// Without the alias: the old address goes.
	l, _ := h.spy.Account(ctx, "lea.mercier@exemple.test")
	if res, _ := rename("lea.mercier@exemple.test", l.ID, "lea@exemple.test", false); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("renommer sans alias : %d", res.StatusCode)
	}
	if n, _ := h.spy.Account(ctx, "lea@exemple.test"); n == nil || len(n.Aliases()) != 0 {
		t.Error("un alias ajouté sans qu'on le demande")
	}
	// The alias refused after the rename: the page says both.
	i, _ := h.spy.Account(ctx, "ines.david@exemple.test")
	h.spy.mu.Lock()
	h.spy.aliasErr = &admin.Refused{Reason: "permission denied: need right: createAlias"}
	h.spy.mu.Unlock()
	res, body = rename("ines.david@exemple.test", i.ID, "ines@exemple.test", true)
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body, "Compte renommé en ines@exemple.test, mais l&#39;ancienne adresse n&#39;est pas devenue un alias") {
		t.Errorf("alias refusé après le renommage : %d", res.StatusCode)
	}
	// One's own account: refused, nothing asked of the server.
	me, _ := h.spy.Account(ctx, "admin@exemple.test")
	if res, _ := rename("admin@exemple.test", me.ID, "chef@exemple.test", true); res.StatusCode != http.StatusConflict {
		t.Errorf("son propre compte : %d", res.StatusCode)
	}
	if _, body := h.get("/ngadmin/comptes/admin@exemple.test"); strings.Contains(body, "/renommer") || strings.Contains(body, "Supprimer ce compte") {
		t.Error("renommer ou supprimer offert sur son propre compte")
	}
	// An administrator's account, the code of the sign-in older than 5 minutes: asked again.
	h.server.now = func() time.Time { return time.Now().Add(6 * time.Minute) }
	ad, _ := h.spy.Account(ctx, "assistance@exemple.test")
	if res, body := rename("assistance@exemple.test", ad.ID, "aide@exemple.test", true); res.StatusCode != http.StatusOK ||
		!strings.Contains(body, `name="motdepasse"`) {
		t.Errorf("compte d'administrateur renommé sans seconde confirmation : %d", res.StatusCode)
	}
}
