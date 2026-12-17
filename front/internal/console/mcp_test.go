// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"context"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
	"github.com/fluid-ng/modules/front/internal/gateway/wire"
	"github.com/fluid-ng/modules/front/internal/gwadmin"
)

const mcpAccount = "camille.bernard@exemple.test"

// withGateway gives the harness the demonstration gateway, as -demo does.
func (h *harness) withGateway() *gwadmin.Demo {
	d := gwadmin.NewDemo(time.Now, func(address string) string {
		a, err := h.spy.Account(admin.WithToken(context.Background(), h.sessionToken()), address)
		if err != nil { // a delegated administrator does not read it: as the console does, the address stands for it
			return address
		}
		return a.ID
	})
	h.server.UseGateway(d)
	return d
}

func (h *harness) mcpForm(path string, extra url.Values) url.Values {
	f := url.Values{"csrf": {h.csrf(path)}}
	for k, v := range extra {
		f[k] = v
	}
	return f
}

// lastFlash reads the message a gesture left for the next page.
func (h *harness) lastFlash(t *testing.T) string {
	t.Helper()
	_, body := h.get("/ngadmin/mcp")
	return html.UnescapeString(body)
}

func (h *harness) list(d *gwadmin.Demo) wire.ListAnswer {
	h.t.Helper()
	l, err := d.List(context.Background(), gwadmin.Caller{Token: h.sessionToken()})
	if err != nil {
		h.t.Fatal(err)
	}
	return l
}

func TestMCPOnlyWithTheGateway(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	if _, body := h.get("/ngadmin/"); strings.Contains(body, `href="/ngadmin/mcp"`) {
		t.Error("menu entry without the gateway")
	}
	for _, p := range []string{"/ngadmin/mcp", "/ngadmin/comptes/" + mcpAccount + "/mcp"} {
		if res, _ := h.get(p); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s without the gateway: %d", p, res.StatusCode)
		}
	}
	h.withGateway()
	if _, body := h.get("/ngadmin/domaines"); !strings.Contains(body, `href="/ngadmin/mcp"`) {
		t.Error("menu entry missing")
	}
	if _, body := h.get("/ngadmin/comptes/" + mcpAccount); !strings.Contains(body, `href="/ngadmin/comptes/`+mcpAccount+`/mcp"`) {
		t.Error("link on the account's page missing")
	}
}

// The door is for global administrators: a delegated one sees neither the entry nor the pages, and nothing reaches the gateway.
func TestMCPRefusesADelegatedAdministrator(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	d := h.withGateway()
	if _, body := h.get("/ngadmin/domaines"); strings.Contains(body, `href="/ngadmin/mcp"`) {
		t.Error("menu entry for a delegated administrator")
	}
	for _, p := range []string{"/ngadmin/mcp", "/ngadmin/comptes/" + mcpAccount + "/mcp"} {
		if res, _ := h.get(p); res.StatusCode != http.StatusForbidden {
			t.Errorf("%s: %d", p, res.StatusCode)
		}
	}
	res, _ := h.post("/ngadmin/mcp/domains/exemple.test/close", url.Values{"csrf": {h.csrf("/ngadmin/domaines")}, "expected": {"2"}})
	if res.StatusCode != http.StatusForbidden || len(h.list(d).Door.Domains) != 1 {
		t.Errorf("close by a delegated administrator: %d", res.StatusCode)
	}
}

func TestMCPPage(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.withGateway()
	res, body := h.get("/ngadmin/mcp")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	for _, want := range []string{"exemple.test", "Fermer le domaine (au moins 2 accès retirés)", `name="expected" value="2"`, "Ouvrir un domaine", "90 jours"} {
		if !strings.Contains(body, want) {
			t.Errorf("page: %q missing", want)
		}
	}
	if !strings.Contains(h.auditLines(), `"action":"mcp.read"`) {
		t.Error("the reading is not in the log")
	}
}

// Opening a domain gives access to mail: the second confirmation, then the gesture, with its two lines in the log.
func TestMCPOpenADomain(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	d := h.withGateway()
	h.later(confirmWindow + time.Minute)
	form := h.mcpForm("/ngadmin/mcp", url.Values{"domain": {"filiale.test"}, "shares": {"yes"}, "duration": {"60"}})
	res, body := h.post("/ngadmin/mcp/domains", form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Ouvrir le MCP aux comptes de filiale.test") {
		t.Fatalf("no confirmation: %d", res.StatusCode)
	}
	if len(h.list(d).Door.Domains) != 1 {
		t.Fatal("opened before the confirmation")
	}
	form.Set("confirmer", "1")
	form.Set("motdepasse", "x-essai")
	form.Set("code", demo.Code)
	if res, _ = h.post("/ngadmin/mcp/domains", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("confirmed: %d", res.StatusCode)
	}
	doms := h.list(d).Door.Domains
	if len(doms) != 2 || doms[0].Name != "exemple.test" && doms[1].Name != "filiale.test" {
		t.Fatalf("domains %v", doms)
	}
	for _, dom := range doms {
		if dom.Name == "filiale.test" && (!dom.Shares || dom.MaxDays != 60) {
			t.Errorf("policy %+v", dom)
		}
	}
	lines := h.auditLines()
	for _, want := range []string{`"phase":"intention"`, `"action":"mcp.domain.open"`, `"max_days":60`} {
		if !strings.Contains(lines, want) {
			t.Errorf("log: %s missing", want)
		}
	}
	// A duration that is not one of the four, and a domain that does not exist: refused, nothing opened.
	bad := h.mcpForm("/ngadmin/mcp", url.Values{"domain": {"exemple.test"}, "duration": {"0"}})
	if res, _ = h.post("/ngadmin/mcp/domains", bad); res.StatusCode != http.StatusBadRequest {
		t.Errorf("no end: %d", res.StatusCode)
	}
	bad = h.mcpForm("/ngadmin/mcp", url.Values{"domain": {"inconnu.example"}, "duration": {"30"}})
	if res, _ = h.post("/ngadmin/mcp/domains", bad); res.StatusCode != http.StatusNotFound || len(h.list(d).Door.Domains) != 2 {
		t.Errorf("unknown domain: %d", res.StatusCode)
	}
}

// Widening a ceiling asks the second confirmation; lowering it does not; withdrawing the shares announces how many accesses it removes.
func TestMCPPolicy(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	d := h.withGateway()
	post := func(extra url.Values) (*http.Response, string) {
		return h.post("/ngadmin/mcp/domains/exemple.test/policy", h.mcpForm("/ngadmin/mcp", extra))
	}
	// 90 days -> 30: nothing to confirm.
	if res, _ := post(url.Values{"duration": {"30"}}); res.StatusCode != http.StatusSeeOther || h.list(d).Door.Domains[0].MaxDays != 30 {
		t.Fatalf("lowering: %d", res.StatusCode)
	}
	// 30 -> 365: confirmed first.
	h.later(confirmWindow + time.Minute)
	res, body := post(url.Values{"duration": {"365"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Élargir les plafonds du MCP de exemple.test") || h.list(d).Door.Domains[0].MaxDays != 30 {
		t.Fatalf("widening: %d", res.StatusCode)
	}
	res, _ = post(url.Values{"duration": {"365"}, "confirmer": {"1"}, "motdepasse": {"x-essai"}, "code": {demo.Code}})
	if res.StatusCode != http.StatusSeeOther || h.list(d).Door.Domains[0].MaxDays != 365 {
		t.Fatalf("confirmed widening: %d", res.StatusCode)
	}
	// Unchanged.
	if res, _ := post(url.Values{"duration": {"365"}}); res.StatusCode != http.StatusSeeOther || !strings.Contains(h.lastFlash(t), "Rien à changer") {
		t.Errorf("nothing to change: %d", res.StatusCode)
	}
	// Shares on (confirmed), then off: the page's count must be the true one.
	post(url.Values{"duration": {"365"}, "shares": {"yes"}, "confirmer": {"1"}, "motdepasse": {"x-essai"}, "code": {demo.Code}})
	if !h.list(d).Door.Domains[0].Shares {
		t.Fatal("shares not on")
	}
	if res, _ := post(url.Values{"duration": {"365"}, "expected": {"5"}}); res.StatusCode != http.StatusConflict {
		t.Fatalf("a count that is not the true one: %d", res.StatusCode)
	}
	if res, _ := post(url.Values{"duration": {"365"}, "expected": {"0"}}); res.StatusCode != http.StatusSeeOther || h.list(d).Door.Domains[0].Shares {
		t.Fatalf("shares withdrawn: %d", res.StatusCode)
	}
	if !strings.Contains(h.auditLines(), `"action":"mcp.domain.policy"`) {
		t.Error("log")
	}
}

// Closing a domain removes its accesses, and says how many beforehand; the number must still be true when it is done.
func TestMCPCloseADomain(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	d := h.withGateway()
	path := "/ngadmin/mcp/domains/exemple.test/close"
	if res, _ := h.post(path, h.mcpForm("/ngadmin/mcp", url.Values{"expected": {"1"}})); res.StatusCode != http.StatusConflict || len(h.list(d).Grants) != 2 {
		t.Fatalf("a wrong count: %d", res.StatusCode)
	}
	if res, _ := h.post(path, h.mcpForm("/ngadmin/mcp", url.Values{"expected": {"2"}})); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("close: %d", res.StatusCode)
	}
	l := h.list(d)
	if len(l.Grants) != 0 || len(l.Door.Domains) != 0 {
		t.Fatalf("left: %+v", l)
	}
	if !strings.Contains(h.lastFlash(t), "2 accès retirés") {
		t.Error("the message does not say how many")
	}
	if lines := h.auditLines(); !strings.Contains(lines, `"action":"mcp.domain.close"`) || !strings.Contains(lines, `"accesses_removed":2`) {
		t.Errorf("log: %s", lines)
	}
}

func TestMCPAccount(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	d := h.withGateway()
	base := "/ngadmin/comptes/" + mcpAccount + "/mcp"
	res, body := h.get(base)
	body = html.UnescapeString(body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	for _, want := range []string{"Assistant de recherche", "Résumé du matin", "activé par l'utilisateur", "Fermer le compte (2 accès retirés)", "Retirer les 2 accès du compte"} {
		if !strings.Contains(body, want) {
			t.Errorf("page: %q missing", want)
		}
	}
	if !strings.Contains(html.UnescapeString(body), "mot de passe d'application « MCP — … » reste") {
		t.Error("the page does not say the application password stays")
	}
	// One access.
	id := h.list(d).Grants[0].ID
	if res, _ := h.post(base+"/access/revoke", h.mcpForm(base, url.Values{"access": {id}})); res.StatusCode != http.StatusSeeOther || len(h.list(d).Grants) != 1 {
		t.Fatalf("revoke one: %d", res.StatusCode)
	}
	if res, _ := h.post(base+"/access/revoke", h.mcpForm(base, url.Values{"access": {id}})); res.StatusCode != http.StatusNotFound {
		t.Fatalf("an access already gone: %d", res.StatusCode)
	}
	// All, with the count the page gave.
	if res, _ := h.post(base+"/access/revoke", h.mcpForm(base, url.Values{"expected": {"4"}})); res.StatusCode != http.StatusConflict || len(h.list(d).Grants) != 1 {
		t.Fatalf("a wrong count: %d", res.StatusCode)
	}
	if res, _ := h.post(base+"/access/revoke", h.mcpForm(base, url.Values{"expected": {"1"}})); res.StatusCode != http.StatusSeeOther || len(h.list(d).Grants) != 0 {
		t.Fatalf("revoke all: %d", res.StatusCode)
	}
	// Close, then reopen: reopening does not activate.
	if res, _ := h.post(base+"/close", h.mcpForm(base, nil)); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("close: %d", res.StatusCode)
	}
	if l := h.list(d); len(l.Door.Closure) != 1 || len(l.Door.Active) != 0 {
		t.Fatalf("door: %+v", l.Door)
	}
	if _, body = h.get(base); !strings.Contains(body, "Rouvrir le compte") {
		t.Error("no reopen button on a closed account")
	}
	if res, _ := h.post(base+"/reopen", h.mcpForm(base, nil)); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("reopen: %d", res.StatusCode)
	}
	if l := h.list(d); len(l.Door.Closure) != 0 || len(l.Door.Active) != 0 {
		t.Fatalf("door: %+v", l.Door)
	}
	if !strings.Contains(h.lastFlash(t), "ne s'active pas") {
		t.Error("reopening must say it does not activate")
	}
	for _, a := range []string{"mcp.access.revoke", "mcp.account.close", "mcp.account.reopen"} {
		if !strings.Contains(h.auditLines(), `"action":"`+a+`"`) {
			t.Errorf("log: %s missing", a)
		}
	}
}

// The pages are English keys, translated: the request's language decides, and English is the language of a request that names none,
// as in the rest of the console.
func TestMCPLanguages(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.withGateway()
	get := func(lang string) string {
		req, _ := http.NewRequest(http.MethodGet, h.srv.URL+"/ngadmin/mcp", nil)
		if lang != "" {
			req.Header.Set("Accept-Language", lang)
		}
		res, err := h.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return string(b)
	}
	if body := get("en-US,en;q=0.9"); !strings.Contains(body, "Close the domain (at least 2 accesses removed)") || !strings.Contains(body, "Open a domain") || strings.Contains(body, "Ouvrir un domaine") {
		t.Error("English requested, not served")
	}
	if body := get("fr-FR,fr;q=0.9"); !strings.Contains(body, "Ouvrir un domaine") {
		t.Error("French requested, not served")
	}
	noOtherwise(t)
	if body := get(""); !strings.Contains(body, "Open a domain") || strings.Contains(body, "Ouvrir un domaine") {
		t.Error("no preference: English, as the rest of the console")
	}
	if body := get("de"); !strings.Contains(body, "Open a domain") {
		t.Error("a language we do not have: English")
	}
}

// The two numbers a gesture changes are on the page, before it, whatever the confirmation does: the accesses a higher ceiling gives
// their days back (the second confirmation is skipped within five minutes of a code), and the ones withdrawing the shares removes.
func TestMCPPageSaysWhatAGestureChanges(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	d := h.withGateway()
	_, body := h.get("/ngadmin/mcp")
	if strings.Contains(body, "bornés ou échus") || strings.Contains(body, "borné ou échu") {
		t.Error("an access held by the ceiling is announced when there is none")
	}
	d.Hold(h.list(d).Grants[0].ID, time.Now().Add(time.Hour))
	_, body = h.get("/ngadmin/mcp")
	if !strings.Contains(html.UnescapeString(body), "1 accès est aujourd'hui borné ou échu par le plafond") {
		t.Error("the page does not say how many accesses a higher ceiling gives back")
	}
	// Within the window of a code, widening needs no second confirmation: the number is on the page all the same.
	if res, _ := h.post("/ngadmin/mcp/domains/exemple.test/policy", h.mcpForm("/ngadmin/mcp", url.Values{"duration": {"365"}})); res.StatusCode != http.StatusSeeOther {
		t.Errorf("widening in the window: %d", res.StatusCode)
	}
}

// The form that opens a domain offers one year by default, as the command line, the gateway's default policy and the plan do.
func TestMCPOpenFormDefaultsToOneYear(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.withGateway()
	_, body := h.get("/ngadmin/mcp")
	i := strings.Index(body, `id="open"`)
	if i < 0 {
		t.Fatal("no form to open a domain")
	}
	form := body[i:]
	if !strings.Contains(form, `<option value="365" selected>`) || strings.Count(form[:strings.Index(form, "</select>")], "selected") != 1 {
		t.Errorf("the form does not preselect one year, and only it: %s", form[:strings.Index(form, "</select>")])
	}
}

// A ceiling the command line set outside the menu (180 days) is shown as it is, and is accepted back while only the shares change:
// the browser sends what is selected, and it must not be the first of the menu.
func TestMCPPolicyOutsideTheMenu(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	d := h.withGateway()
	days, shares := 180, false
	if _, err := d.Door(context.Background(), gwadmin.Caller{Token: h.sessionToken()}, gwadmin.VerbPolicy,
		wire.DoorBody{Domain: "exemple.test", MaxDays: &days, Shares: &shares}); err != nil {
		t.Fatal(err)
	}
	_, body := h.get("/ngadmin/mcp")
	if !strings.Contains(body, `<option value="180" selected>180 jours</option>`) {
		t.Fatalf("the ceiling in place is not the selected one: %s", body)
	}
	// Only the shares change: the form sends 180 back. Taking shares in widens, so it is confirmed first.
	h.later(confirmWindow + time.Minute)
	post := func(extra url.Values) (*http.Response, string) {
		return h.post("/ngadmin/mcp/domains/exemple.test/policy", h.mcpForm("/ngadmin/mcp", extra))
	}
	if res, _ := post(url.Values{"duration": {"180"}, "shares": {"yes"}, "confirmer": {"1"}, "motdepasse": {"x-essai"}, "code": {demo.Code}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("the ceiling in place sent back: %d", res.StatusCode)
	}
	if dom := h.list(d).Door.Domains[0]; dom.MaxDays != 180 || !dom.Shares {
		t.Errorf("the domain: %+v", dom)
	}
	// Any other number outside the menu is refused.
	if res, _ := post(url.Values{"duration": {"181"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("181: %d", res.StatusCode)
	}
	if res, _ := post(url.Values{"duration": {"abc"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("abc: %d", res.StatusCode)
	}
}
