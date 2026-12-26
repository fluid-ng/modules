// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"context"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/url"
	"strconv"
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

// A delegated administrator has the door: the menu entry, the pages, and the gateway, which judges every gesture with its token. What it
// is shown is what the gateway rows say it may do (can): a domain it sees and cannot change shows no form.
func TestMCPForADelegatedAdministrator(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	h.withGateway()
	if _, body := h.get("/ngadmin/domaines"); !strings.Contains(body, `href="/ngadmin/mcp"`) {
		t.Error("no menu entry for a delegated administrator")
	}
	for _, p := range []string{"/ngadmin/mcp", "/ngadmin/comptes/hugo.lambert@filiale.test/mcp"} {
		if res, _ := h.get(p); res.StatusCode != http.StatusOK {
			t.Errorf("%s: %d", p, res.StatusCode)
		}
	}
	// the page of an account of another domain stays refused, as every account page of the console is
	if res, _ := h.get("/ngadmin/comptes/" + mcpAccount + "/mcp"); res.StatusCode == http.StatusOK {
		t.Errorf("the MCP page of an account outside the delegate's domain: %d", res.StatusCode)
	}
}

// The rows of a delegated administrator: what the gateway says (can) is what the page offers; a global administrator's rows offer all.
func TestMCPCounts(t *testing.T) {
	l := wire.ListAnswer{Door: &wire.WireDoor{Domains: []wire.WireDomain{
		{Name: "a.test", MaxDays: 30, Can: &wire.WireCan{Set: true, List: true}},
		{Name: "b.test", MaxDays: 30, Can: &wire.WireCan{Set: true}},
		{Name: "c.test", MaxDays: 30, Can: &wire.WireCan{}},
		{Name: "d.test", MaxDays: 30},
	}}}
	want := map[string][2]bool{"a.test": {true, true}, "b.test": {true, false}, "c.test": {false, false}, "d.test": {false, false}}
	for name, row := range mcpCounts(l, time.Now(), true) {
		if got := [2]bool{row.Edit, row.CanClose}; got != want[name] || !row.Delegate {
			t.Errorf("delegate, %s: edit/close %v, want %v", name, got, want[name])
		}
	}
	for name, row := range mcpCounts(l, time.Now(), false) {
		if !row.Edit || !row.CanClose || row.Delegate {
			t.Errorf("global, %s: %+v", name, row)
		}
	}
}

// What the gateway says to a delegate is said in the administrator's words, and the journal names the delegate.
func TestMCPGatewayCodesForADelegate(t *testing.T) {
	lg := french
	for code, want := range map[string]string{
		gwadmin.CodeUnknown:   "hors de vos droits",
		gwadmin.CodeForbidden: "ne permettent pas ce geste",
		gwadmin.CodeScopeDown: "n'a pas pu lire vos droits",
		gwadmin.CodeTooMany:   "Trop d'objets",
	} {
		_, p := gwProblem(lg, &gwadmin.Error{Status: 400, Code: code})
		if p == nil || !strings.Contains(p.Message, want) {
			t.Errorf("%s: %v", code, p)
		}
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
	if !strings.Contains(html.UnescapeString(body), "mot de passe d'application ou son secret MCP reste") {
		t.Error("the page does not say what stays in the account: an application password or an MCP secret")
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

// canGateway is the demonstration gateway as a delegate's gateway answers: each open domain carries what the delegate may do there.
type canGateway struct {
	*gwadmin.Demo
	can *wire.WireCan
}

func (g canGateway) List(ctx context.Context, c gwadmin.Caller) (wire.ListAnswer, error) {
	l, err := g.Demo.List(ctx, c)
	if l.Door != nil {
		door := *l.Door
		door.Domains = append([]wire.WireDomain(nil), door.Domains...)
		for i := range door.Domains {
			door.Domains[i].Can = g.can
		}
		l.Door = &door
	}
	return l, err
}

// A delegated administrator is offered what the gateway says it may do: the form of a domain it may only see is not on the page.
func TestMCPPageOffersWhatTheGatewayAccepts(t *testing.T) {
	policy, closing := `/mcp/domains/exemple.test/policy"`, `/mcp/domains/exemple.test/close"`
	for _, c := range []struct {
		name         string
		can          *wire.WireCan
		wantPolicy   bool
		wantClose    bool
		wantSentence string
	}{
		{"sees only", &wire.WireCan{}, false, false, "Vos droits vous laissent voir ce domaine, pas le modifier."},
		{"changes, may not list", &wire.WireCan{Set: true}, true, false, "demande le droit de le modifier et de lister ses comptes"},
		{"changes and lists", &wire.WireCan{Set: true, List: true}, true, true, ""},
		{"nothing said", nil, false, false, "Vos droits vous laissent voir ce domaine"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.signIn("domaine@filiale.test")
			d := h.withGateway()
			h.server.UseGateway(canGateway{Demo: d, can: c.can})
			_, body := h.get("/ngadmin/mcp")
			if got := strings.Contains(body, policy); got != c.wantPolicy {
				t.Errorf("the policy form: %v, want %v", got, c.wantPolicy)
			}
			if got := strings.Contains(body, closing); got != c.wantClose {
				t.Errorf("the closing form: %v, want %v", got, c.wantClose)
			}
			if c.wantSentence != "" && !strings.Contains(html.UnescapeString(body), c.wantSentence) {
				t.Errorf("the page does not say %q", c.wantSentence)
			}
		})
	}
}

// What stays in the account after a closure is what the accesses held: an application password, or, when an MCP secret is among them,
// their credentials: the message does not say « application password » of an access that had none.
func TestClosureMessageFollowsTheKindOfAccess(t *testing.T) {
	for _, c := range []struct {
		name         string
		secret       bool
		want, forbid string
	}{
		{"application passwords", false, "mots de passe d'application restent dans les comptes", "secrets MCP restent"},
		{"MCP secrets", true, "secrets MCP restent dans les comptes", "mots de passe d'application restent"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.signIn("admin@exemple.test")
			d := h.withGateway()
			if c.secret {
				d.AddSecret("hugo.lambert@exemple.test", "secret") // a grant that holds an MCP secret, in the domain
			}
			path := "/ngadmin/mcp/domains/exemple.test/close"
			expected := map[bool]string{false: "2", true: "3"}[c.secret]
			if res, _ := h.post(path, h.mcpForm("/ngadmin/mcp", url.Values{"expected": {expected}})); res.StatusCode != http.StatusSeeOther {
				t.Fatalf("closing: %d", res.StatusCode)
			}
			flash := h.lastFlash(t)
			if !strings.Contains(flash, c.want) || strings.Contains(flash, c.forbid) {
				t.Errorf("the message after the closure:\n%s", flash)
			}
		})
	}
}

// orderGateway is the demonstration gateway as the real client is toward the console: each order it sends is told to the caller
// before it goes (Caller.OnOrder), with an identifier, and a closure may say accounts remain.
type orderGateway struct {
	*gwadmin.Demo
	n         int
	remaining int
}

func (g *orderGateway) tell(c gwadmin.Caller, act string) error {
	g.n++
	if c.OnOrder == nil {
		return nil
	}
	return c.OnOrder(act, "jti-"+strconv.Itoa(g.n))
}

func (g *orderGateway) List(ctx context.Context, c gwadmin.Caller) (wire.ListAnswer, error) {
	if err := g.tell(c, "list"); err != nil {
		return wire.ListAnswer{}, err
	}
	return g.Demo.List(ctx, c)
}

func (g *orderGateway) Door(ctx context.Context, c gwadmin.Caller, verb string, b wire.DoorBody) (wire.DoorAnswer, error) {
	if err := g.tell(c, "door."+verb); err != nil {
		return wire.DoorAnswer{}, &gwadmin.Error{Status: http.StatusServiceUnavailable, Code: gwadmin.CodeAudit}
	}
	a, err := g.Demo.Door(ctx, c, verb, b)
	a.Remaining = g.remaining
	return a, err
}

// A gesture is three lines of the console's journal under one identifier: the intention, the order (the gesture it is for, and the
// identifier the gateway writes to its own lines), the result. A page that only reads writes no line of order.
func TestMCPGestureIsThreeLinesUnderOneIdentifier(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	g := &orderGateway{Demo: h.withGateway()}
	h.server.UseGateway(g)
	h.get("/ngadmin/mcp") // reads: the list is an order, and is not written
	if strings.Contains(h.auditLines(), `"phase":"ordre"`) {
		t.Fatalf("a page that lists writes a line of order:\n%s", h.auditLines())
	}
	path := "/ngadmin/mcp/domains/exemple.test/close"
	if res, _ := h.post(path, h.mcpForm("/ngadmin/mcp", url.Values{"expected": {"2"}})); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("close: %d", res.StatusCode)
	}
	var phases []string
	var id string
	for _, l := range strings.Split(strings.TrimSpace(h.auditLines()), "\n") {
		var e struct{ ID, Phase, Action, Detail string }
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			t.Fatal(err)
		}
		if e.Action != "mcp.domain.close" && e.Action != "mcp.order" {
			continue
		}
		if id == "" {
			id = e.ID
		}
		if e.ID != id {
			t.Errorf("another identifier: %s / %s", e.ID, id)
		}
		phases = append(phases, e.Phase)
		if e.Phase == "ordre" && !strings.HasPrefix(e.Detail, "door.close jti-") {
			t.Errorf("the line of the order: %q", e.Detail)
		}
	}
	if strings.Join(phases, ",") != "intention,ordre,resultat" {
		t.Errorf("the lines of the gesture: %v\n%s", phases, h.auditLines())
	}
}

// The closure says how many accounts it could not take again, in words, and the domain is closed all the same.
func TestMCPCloseSaysWhatRemains(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	g := &orderGateway{Demo: h.withGateway(), remaining: 3}
	h.server.UseGateway(g)
	if res, _ := h.post("/ngadmin/mcp/domains/exemple.test/close", h.mcpForm("/ngadmin/mcp", url.Values{"expected": {"2"}})); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("close: %d", res.StatusCode)
	}
	if msg := h.lastFlash(t); !strings.Contains(msg, "3 comptes qui ont pu être renommés") || !strings.Contains(msg, "Fermez de nouveau le domaine") {
		t.Errorf("the message does not say what remains: %s", msg)
	}
}
