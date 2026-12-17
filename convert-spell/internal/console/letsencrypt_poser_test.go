// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"html"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
)

const (
	leWindow  = lePage + "/fenetre"
	leRestart = lePage + "/redemarrer"
	leReload  = lePage + "/recharger"
	leSelf    = lePage + "/autosigne"
)

// postLE sends a form of the page, with a fresh token.
func (h *harness) postLE(path string, form url.Values) (*http.Response, string) {
	h.t.Helper()
	c := url.Values{}
	for k, v := range form {
		c[k] = slices.Clone(v)
	}
	c.Set("csrf", h.csrf(lePage))
	return h.post(path, c)
}

// between: the part of body from the first from to the next to, or "".
func between(body, from, to string) string {
	i := strings.Index(body, from)
	if i < 0 {
		return ""
	}
	j := strings.Index(body[i:], to)
	if j < 0 {
		return ""
	}
	return body[i : i+j]
}

// carriedBy: the fields a second confirmation carries, besides its own.
func carriedBy(body string) url.Values {
	out := url.Values{}
	for _, m := range hiddenField.FindAllStringSubmatch(body, -1) {
		if m[1] != "csrf" && m[1] != "confirmer" {
			out.Add(m[1], html.UnescapeString(m[2]))
		}
	}
	return out
}

// The forms of the actions stand outside the part the page reads again, which shows the window
// and the restart waiting; the window is the agent's, the self-signed 365 days and 2048 bits.
func TestLetsEncryptActionForms(t *testing.T) {
	a := &stubACME{state: acmeadmin.State{Window: acmeadmin.Window{Hour: 5, Hours: 2}}}
	h := leHarness(t, a)
	_, body := h.get(lePage)
	suivi := strings.Index(body, `<div id="suivi"`)
	for _, id := range []string{"fenetre", "redemarrer", "recharger", "autosigne"} {
		if i := strings.Index(body, `id="`+id+`"`); i < 0 || i > suivi {
			t.Errorf("formulaire %s : %d, suivi à %d", id, i, suivi)
		}
	}
	if i := strings.Index(body, "<h2>Redémarrages</h2>"); i < suivi {
		t.Error("les redémarrages hors du suivi")
	}
	win := between(body, `id="fenetre"`, "</form>")
	auto := between(body, `id="autosigne"`, "</form>")
	for _, want := range []string{`action="` + leWindow + `"`, `<option value="5" selected>05:00</option>`, `<option value="2" selected>2 h</option>`,
		`<option value="23" >23:00</option>`, `<option value="4" >4 h</option>`} {
		if !strings.Contains(body, want) || (strings.HasPrefix(want, "<option") && !strings.Contains(win, want)) {
			t.Errorf("fenêtre : manque %q", want)
		}
	}
	if strings.Contains(win, `value="24"`) || strings.Contains(win, `value="5" >5 h`) || strings.Contains(win, `value="0" >0 h`) {
		t.Error("fenêtre : bornes")
	}
	for _, want := range []string{`name="jours" min="1" max="3650" value="365"`, `<option value="2048" selected>2048 bits</option>`,
		`<textarea name="noms"`, `<option value="4096" >4096 bits</option>`} {
		if !strings.Contains(auto, want) {
			t.Errorf("auto-signé : manque %q", want)
		}
	}
	for _, path := range []string{leRestart, leReload, leSelf} {
		if !strings.Contains(body, `action="`+path+`"`) {
			t.Errorf("manque %s", path)
		}
	}
	// Without the agent's state, the window of the agent's default.
	a.stErr = &acmeadmin.Error{Status: http.StatusInternalServerError, Reason: acmeadmin.ReasonState}
	if _, body := h.get(lePage); !strings.Contains(between(body, `id="fenetre"`, "</form>"), `<option value="3" selected>03:00</option>`) {
		t.Error("fenêtre par défaut")
	}
}

// The window: what the console refuses, it refuses in the card, before the agent and the audit;
// then the second confirmation, the audit with the window asked, the agent; its refusals in the
// card, a right and a session as a whole.
func TestLetsEncryptWindow(t *testing.T) {
	a := &stubACME{command: leCommand}
	h := leHarness(t, a)
	h.later(confirmWindow + time.Minute)
	for _, tc := range []struct {
		form url.Values
		want string
	}{
		{url.Values{"heure": {"x"}, "duree": {"1"}}, "sont des nombres d&#39;heures"},
		{url.Values{"heure": {"3"}}, "sont des nombres d&#39;heures"},
		{url.Values{"heure": {"24"}, "duree": {"1"}}, "La fenêtre commence de 0 à 23 h et dure de 1 à 4 h."},
		{url.Values{"heure": {"-1"}, "duree": {"1"}}, "La fenêtre commence de 0 à 23 h"},
		{url.Values{"heure": {"3"}, "duree": {"5"}}, "La fenêtre commence de 0 à 23 h"},
		{url.Values{"heure": {"3"}, "duree": {"0"}}, "La fenêtre commence de 0 à 23 h"},
	} {
		res, body := h.postLE(leWindow, tc.form)
		if res.StatusCode != http.StatusBadRequest || !strings.Contains(between(body, `id="fenetre"`, "</form>"), tc.want) ||
			strings.Contains(body, "Confirmer votre identité") {
			t.Errorf("%v : %d, %q manque", tc.form, res.StatusCode, tc.want)
		}
	}
	if len(a.windows) != 0 || len(h.auditOf(acmeadmin.ActionWindow)) != 0 {
		t.Fatal("refusée, et demandée ou journalisée")
	}
	// The value refused stays in the form.
	if _, body := h.postLE(leWindow, url.Values{"heure": {"22"}, "duree": {"5"}}); !strings.Contains(between(body, `id="fenetre"`, "</form>"),
		`<option value="22" selected>22:00</option>`) {
		t.Error("fenêtre refusée : la saisie perdue")
	}

	form := url.Values{"heure": {"22"}, "duree": {"2"}}
	res, body := h.postLE(leWindow, form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") ||
		!strings.Contains(body, "Changer la fenêtre des redémarrages de LDAP et de mailboxd sur "+mainServer+" : chaque jour de 22:00 à 00:00, "+
			"à l&#39;heure du serveur. Ils y redémarrent ensemble") {
		t.Fatalf("confirmation : %d %s", res.StatusCode, body)
	}
	carried := carriedBy(body)
	if !reflect.DeepEqual(carried, form) || len(a.windows) != 0 {
		t.Fatalf("champs portés : %v", carried)
	}
	res, _ = h.postLE(leWindow, confirmWith(carried, "x-essai", demo.Code))
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != lePage {
		t.Fatalf("fenêtre : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if !slices.Equal(a.windows, []acmeadmin.Window{{Hour: 22, Hours: 2}}) || a.tokens[len(a.tokens)-1] == "" {
		t.Fatalf("demandes : %+v", a.windows)
	}
	in, out := h.phases(acmeadmin.ActionWindow)
	if !reflect.DeepEqual(in.Before, map[string]any{"heure": "22", "duree": "2"}) || in.Target == nil || in.Target.Name != mainServer ||
		in.Target.Type != "server" || out.Result != "ok" || !reflect.DeepEqual(out.After, map[string]any{"commande": leCommand}) {
		t.Errorf("audit : %+v\n%+v", in, out)
	}
	if _, body := h.get(lePage); !strings.Contains(body, "Fenêtre des redémarrages : chaque jour de 22:00 à 00:00, à l&#39;heure du serveur.") {
		t.Error("message de fin")
	}

	// The agent's refusals: in the card, journaled; a right and a session as a whole.
	h.later(0)
	a.winErr = &acmeadmin.Error{Status: http.StatusConflict, Reason: acmeadmin.ReasonBusy, Message: "occupé <b>ici</b>"}
	res, body = h.postLE(leWindow, form)
	if card := between(body, `id="fenetre"`, "</form>"); res.StatusCode != http.StatusConflict || !strings.Contains(card, "Une autre action") ||
		!strings.Contains(body, "occupé &lt;b&gt;ici") || !strings.Contains(card, `<option value="22" selected>`) {
		t.Errorf("occupé : %d", res.StatusCode)
	}
	if lines := h.auditOf(acmeadmin.ActionWindow); len(lines) != 4 || lines[3].Result != "refuse" || lines[3].Code != "acme.occupe" {
		t.Errorf("audit du refus : %+v", lines)
	}
	a.winErr = &acmeadmin.Error{Status: http.StatusForbidden, Reason: acmeadmin.ReasonRight, Right: "installCertificate"}
	if res, body := h.postLE(leWindow, form); res.StatusCode != http.StatusForbidden || !strings.Contains(body, "le droit installCertificate") ||
		strings.Contains(body, `id="fenetre"`) {
		t.Errorf("droit : %d", res.StatusCode)
	}
	a.winErr = &acmeadmin.Error{Status: http.StatusUnauthorized, Reason: acmeadmin.ReasonSession}
	if res, _ := h.postLE(leWindow, form); res.StatusCode != http.StatusSeeOther || !strings.Contains(res.Header.Get("Location"), "/ngadmin/connexion") {
		t.Errorf("session : %d", res.StatusCode)
	}
}

// « Maintenant » and « Recharger »: the second confirmation says what each cuts, carries nothing;
// the audit, the agent with an empty request, the message that fits each.
func TestLetsEncryptRestartReload(t *testing.T) {
	a := &stubACME{command: leCommand}
	h := leHarness(t, a)
	for i, tc := range []struct {
		path, action, confirm, done string
	}{
		{leRestart, acmeadmin.ActionRestart, "Redémarrer LDAP, puis mailboxd, sur " + mainServer + " maintenant, hors de la fenêtre. " +
			"Le service est coupé une minute environ : le webmail, les clients de messagerie qui passent par mailboxd, et cette console.",
			"Redémarrage de LDAP et de mailboxd lancé. La console ne répond plus pendant une minute environ : rechargez ensuite cette " +
				"page, qui en dira la fin."},
		{leReload, acmeadmin.ActionReload, "Recharger le proxy et le MTA sur " + mainServer + " : zmproxyctl reload, puis postfix reload, " +
			"par l&#39;agent, sans coupure.", "Rechargement du proxy et du MTA lancé. La dernière opération, plus bas, dit où il en est."},
	} {
		// Each later than the code of the one before.
		h.later(time.Duration(i+1) * (confirmWindow + time.Minute))
		res, body := h.postLE(tc.path, url.Values{})
		if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || !strings.Contains(body, tc.confirm) {
			t.Fatalf("%s, confirmation : %d %s", tc.action, res.StatusCode, body)
		}
		carried := carriedBy(body)
		if len(carried) != 0 || len(a.puts) != 0 {
			t.Fatalf("%s : %v portés, %d demandes", tc.action, carried, len(a.puts))
		}
		res, _ = h.postLE(tc.path, confirmWith(carried, "x-essai", demo.Code))
		if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != lePage {
			t.Fatalf("%s : %d", tc.action, res.StatusCode)
		}
		if len(a.puts) != 1 || !reflect.DeepEqual(a.puts[0], stubPut{Action: tc.action}) {
			t.Fatalf("%s, demandes : %+v", tc.action, a.puts)
		}
		in, out := h.phases(tc.action)
		if len(in.Before) != 0 || in.Target == nil || in.Target.Name != mainServer || out.Result != "ok" ||
			!reflect.DeepEqual(out.After, map[string]any{"commande": leCommand}) {
			t.Errorf("%s, audit : %+v\n%+v", tc.action, in, out)
		}
		if _, body := h.get(lePage); !strings.Contains(body, tc.done) {
			t.Errorf("%s : message de fin", tc.action)
		}
		a.puts = nil
	}
	// The agent's refusals stay in the card of the action.
	h.later(0)
	a.putErr = &acmeadmin.Error{Status: http.StatusConflict, Reason: acmeadmin.ReasonBusy, Message: "occupé"}
	for _, tc := range []struct{ path, id, other string }{
		{leRestart, `id="redemarrer"`, `id="recharger"`}, {leReload, `id="recharger"`, `id="redemarrer"`},
	} {
		res, body := h.postLE(tc.path, url.Values{})
		if res.StatusCode != http.StatusConflict || !strings.Contains(between(body, tc.id, "</form>"), "Une autre action") ||
			strings.Contains(between(body, tc.other, "</form>"), "Une autre action") {
			t.Errorf("%s, occupé : %d", tc.path, res.StatusCode)
		}
	}
	if lines := h.auditOf(acmeadmin.ActionRestart); len(lines) != 4 || lines[3].Result != "refuse" {
		t.Errorf("audit du refus : %+v", lines)
	}
	a.putErr = &acmeadmin.Error{Status: http.StatusForbidden, Reason: acmeadmin.ReasonRight, Right: "installCertificate"}
	if res, body := h.postLE(leReload, url.Values{}); res.StatusCode != http.StatusForbidden || strings.Contains(body, `id="recharger"`) {
		t.Errorf("droit : %d", res.StatusCode)
	}
	// The agent gone: nothing asked, nothing journaled.
	a.putErr, a.absent = nil, true
	asked := len(a.puts)
	for _, path := range []string{leRestart, leReload, leSelf, leWindow} {
		form := url.Values{"heure": {"3"}, "duree": {"1"}}
		if res, body := h.postLE(path, form); res.StatusCode != http.StatusOK || !strings.Contains(body, "ne tourne pas sur ce serveur") {
			t.Errorf("%s, absent : %d", path, res.StatusCode)
		}
	}
	if len(a.puts) != asked || len(a.windows) != 0 || len(h.auditOf(acmeadmin.ActionSelf)) != 0 {
		t.Error("absent : demandé ou journalisé")
	}
}

// The self-signed certificate: what the console refuses, before the agent; the names lowered, the
// server's first, each once, carried one a value; the defaults; the audit and the agent.
func TestLetsEncryptSelfSigned(t *testing.T) {
	a := &stubACME{command: leCommand}
	h := leHarness(t, a)
	h.later(confirmWindow + time.Minute)
	var hundred []string
	for i := range acmeadmin.MaxNames {
		hundred = append(hundred, "n"+strconv.Itoa(i)+".exemple.test")
	}
	var long []string
	for i := range 30 {
		long = append(long, strings.Repeat("l", 150)+strconv.Itoa(i)+".exemple.test")
	}
	for _, tc := range []struct {
		form url.Values
		want string
	}{
		{url.Values{"jours": {"0"}}, "La durée d&#39;un auto-signé va de 1 à 3650 jours."},
		{url.Values{"jours": {"3651"}}, "va de 1 à 3650 jours"},
		{url.Values{"jours": {"un an"}}, "va de 1 à 3650 jours"},
		{url.Values{"taille": {"1024"}}, "La taille de la clé est de 2048, 3072 ou 4096 bits."},
		{url.Values{"taille": {"deux"}}, "2048, 3072 ou 4096 bits"},
		{url.Values{"noms": {"wébmail.exemple.test"}}, "les noms accentués s&#39;écrivent sous leur forme xn--"},
		{url.Values{"noms": {strings.Join(hundred, "\n")}}, "Au plus 100 noms, celui du serveur compris"},
		{url.Values{"noms": {strings.Join(long, "\n")}}, "Trop de noms pour une demande à l&#39;agent"},
	} {
		res, body := h.postLE(leSelf, tc.form)
		if card := between(body, "<h2>Certificat auto-signé</h2>", `<div id="suivi"`); res.StatusCode != http.StatusBadRequest ||
			!strings.Contains(card, tc.want) || strings.Contains(body, "Confirmer votre identité") {
			t.Errorf("%.80v : %d, %q manque", tc.form, res.StatusCode, tc.want)
		}
	}
	if len(a.puts) != 0 || len(h.auditOf(acmeadmin.ActionSelf)) != 0 {
		t.Fatal("refusé, et demandé ou journalisé")
	}
	// What was typed stays in the form.
	if _, body := h.postLE(leSelf, url.Values{"noms": {"Webmail.exemple.test"}, "jours": {"30"}, "taille": {"1024"}}); !strings.Contains(
		between(body, `id="autosigne"`, "</form>"), `<textarea name="noms" rows="3" spellcheck="false" autocapitalize="none">Webmail.exemple.test</textarea>`) ||
		!strings.Contains(body, `max="3650" value="30"`) {
		t.Error("saisie perdue")
	}
	// The server's name (99 others) fits.
	if res, _ := h.postLE(leSelf, url.Values{"noms": {strings.Join(append(hundred[:99], strings.ToUpper(mainServer)), "\n")}}); res.StatusCode != http.StatusOK {
		t.Errorf("99 noms et le serveur : %d", res.StatusCode)
	}

	form := url.Values{"noms": {"Webmail.exemple.test, " + strings.ToUpper(mainServer) + "\nwebmail.exemple.test."}, "jours": {"30"}, "taille": {"3072"}}
	res, body := h.postLE(leSelf, form)
	names := []string{mainServer, "webmail.exemple.test"}
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") ||
		!strings.Contains(body, "Poser sur "+mainServer+" un certificat auto-signé, signé par l&#39;autorité de Zimbra, pour 30 jours, clé RSA "+
			"de 3072 bits, noms (2) : "+mainServer+", webmail.exemple.test. Il remplace le certificat en service") {
		t.Fatalf("confirmation : %d %s", res.StatusCode, body)
	}
	carried := carriedBy(body)
	if !reflect.DeepEqual(carried, url.Values{"noms": names, "jours": {"30"}, "taille": {"3072"}}) || len(a.puts) != 0 {
		t.Fatalf("champs portés : %v", carried)
	}
	res, _ = h.postLE(leSelf, confirmWith(carried, "x-essai", demo.Code))
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != lePage {
		t.Fatalf("auto-signé : %d", res.StatusCode)
	}
	want := stubPut{acmeadmin.ActionSelf, acmeadmin.PutRequest{Names: names, Days: 30, KeyBits: 3072}}
	if len(a.puts) != 1 || !reflect.DeepEqual(a.puts[0], want) {
		t.Fatalf("demandes : %+v", a.puts)
	}
	in, out := h.phases(acmeadmin.ActionSelf)
	if !reflect.DeepEqual(in.Before, map[string]any{"noms": []any{mainServer, "webmail.exemple.test"}, "jours": "30", "taille": "3072"}) ||
		in.Target == nil || in.Target.Name != mainServer || out.Result != "ok" || !reflect.DeepEqual(out.After, map[string]any{"commande": leCommand}) {
		t.Errorf("audit : %+v\n%+v", in, out)
	}
	if _, body := h.get(lePage); !strings.Contains(body, "Certificat auto-signé lancé. La dernière opération, plus bas, dit où il en est.") {
		t.Error("message de fin")
	}
	// The defaults, when nothing is typed: the server alone, 365 days, 2048 bits.
	h.later(0)
	a.puts = nil
	if res, _ := h.postLE(leSelf, url.Values{}); res.StatusCode != http.StatusSeeOther || len(a.puts) != 1 ||
		!reflect.DeepEqual(a.puts[0], stubPut{acmeadmin.ActionSelf, acmeadmin.PutRequest{Names: []string{mainServer}, Days: 365, KeyBits: 2048}}) {
		t.Errorf("par défaut : %d %+v", res.StatusCode, a.puts)
	}
	// The agent's refusal of a name stays in the card, with what was typed.
	a.putErr = &acmeadmin.Error{Status: http.StatusBadRequest, Reason: acmeadmin.ReasonRequest, Message: "« x.exemple.test » est refusé"}
	res, body = h.postLE(leSelf, url.Values{"noms": {"x.exemple.test"}})
	if card := between(body, "<h2>Certificat auto-signé</h2>", `<div id="suivi"`); res.StatusCode != http.StatusBadRequest ||
		!strings.Contains(card, "« x.exemple.test » est refusé") || !strings.Contains(card, ">x.exemple.test</textarea>") {
		t.Errorf("refus de l'agent : %d %s", res.StatusCode, card)
	}
}

// The page follows an operation every 2 s, but not a restart: while mailboxd restarts, it says so,
// and asks to be read again by hand.
func TestLetsEncryptRestarting(t *testing.T) {
	a := &stubACME{state: acmeadmin.State{Window: acmeadmin.Window{Hour: 3, Hours: 1},
		Operation: &acmeadmin.Operation{Command: leCommand, Action: acmeadmin.ActionRestart, Started: time.Now(), Step: "redemarrage"}}}
	h := leHarness(t, a)
	_, body := h.get(lePage)
	if strings.Contains(body, "hx-trigger") || strings.Contains(body, "toutes les 2 s") ||
		!strings.Contains(body, "LDAP et mailboxd redémarrent : la console ne répond plus pendant une minute environ.") {
		t.Errorf("redémarrage en cours : %s", body)
	}
	for _, action := range []string{acmeadmin.ActionReload, acmeadmin.ActionSelf} {
		a.state.Operation.Action = action
		if _, body := h.get(lePage); !strings.Contains(body, `hx-trigger="every 2s"`) || strings.Contains(body, "LDAP et mailboxd redémarrent") {
			t.Errorf("%s : pas suivi", action)
		}
	}
	a.state.Operation.Action, a.state.Operation.Ended, a.state.Operation.Result = acmeadmin.ActionRestart, time.Now(), "ok"
	if _, body := h.get(lePage); strings.Contains(body, "hx-trigger") || strings.Contains(body, "LDAP et mailboxd redémarrent") {
		t.Error("redémarrage fini")
	}
}

// The demo, from the window to « Maintenant »: the self-signed deploys and its restart waits, the
// page follows it; « Maintenant » is not followed, and ends the wait.
func TestLetsEncryptDemoPut(t *testing.T) {
	h := newHarness(t).inFrench()
	h.server.HostedOn(mainServer)
	d := h.withACME()
	var clock atomic.Int64
	clock.Store(time.Now().UnixNano())
	d.SetClock(func() time.Time { return time.Unix(0, clock.Load()) })
	h.signIn("admin@exemple.test")
	if res, _ := h.postLE(leWindow, url.Values{"heure": {"1"}, "duree": {"3"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("fenêtre : %d", res.StatusCode)
	}
	_, body := h.get(lePage)
	if !strings.Contains(body, "chaque jour de 01:00 à 04:00") || !strings.Contains(body, "de 03:00 pour 1 h à 01:00 pour 3 h") ||
		!strings.Contains(between(body, `id="fenetre"`, "</form>"), `<option value="1" selected>01:00</option>`) {
		t.Errorf("fenêtre : %s", body)
	}
	if res, _ := h.postLE(leSelf, url.Values{"noms": {"webmail.exemple.test"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("auto-signé : %d", res.StatusCode)
	}
	if _, body = h.get(lePage); !strings.Contains(body, `hx-trigger="every 2s"`) {
		t.Errorf("auto-signé : pas suivi")
	}
	clock.Add(int64(30 * time.Second))
	_, body = h.get(lePage)
	if strings.Contains(body, "hx-trigger") || !strings.Contains(body, "LDAP et mailboxd attendent la fenêtre") ||
		!strings.Contains(body, "<dt>En attente</dt><dd>le redémarrage de LDAP et de mailboxd") {
		t.Errorf("auto-signé fini : %s", body)
	}
	if res, _ := h.postLE(leRestart, url.Values{}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("maintenant : %d", res.StatusCode)
	}
	_, body = h.get(lePage)
	if strings.Contains(body, "hx-trigger") || !strings.Contains(body, "LDAP et mailboxd redémarrent") {
		t.Errorf("maintenant : %s", body)
	}
	clock.Add(int64(30 * time.Second))
	_, body = h.get(lePage)
	if !strings.Contains(body, "<dt>En attente</dt><dd>aucun redémarrage</dd>") || strings.Contains(body, "LDAP et mailboxd redémarrent") ||
		!strings.Contains(body, "ils servent le certificat déployé") {
		t.Errorf("redémarré : %s", body)
	}
}
