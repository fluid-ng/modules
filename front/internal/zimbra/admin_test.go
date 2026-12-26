// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// fakeAdmin answers the administration API with canned bodies, and keeps what it received. The
// expected request shapes come from the handlers of zm-mailbox 10.1.20 (service/admin/Auth.java,
// ModifyAccount, SearchDirectory…), not from this package's own assumptions.
type fakeAdmin struct {
	t       *testing.T
	answers map[string]string // request name → Body content (JSON)
	got     map[string]map[string]any
	headers map[string]http.Header
	scope   map[string]map[string]any
	// by, when set for a request, answers from its body: two calls of one request that must get
	// different answers (GetServer, applyConfig false then true).
	by map[string]func(body map[string]any) string
	// calls keeps every body received, in order, per request.
	calls map[string][]map[string]any
	// http answers the paths that are not SOAP: /service/upload, the certificate manager's handler.
	http map[string]http.HandlerFunc
}

func newFakeAdmin(t *testing.T, answers map[string]string) (*fakeAdmin, *AdminStore) {
	f := &fakeAdmin{t: t, answers: answers, got: map[string]map[string]any{}, headers: map[string]http.Header{},
		scope: map[string]map[string]any{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c, err := NewAdminClient(srv.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	return f, NewAdminStore(c)
}

func (f *fakeAdmin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h := f.http[r.URL.Path]; h != nil {
		h(w, r)
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/service/admin/soap/") {
		f.t.Errorf("chemin %s : l'API d'administration est sous /service/admin/soap/", r.URL.Path)
	}
	b, _ := io.ReadAll(r.Body)
	var env struct {
		Header struct {
			Context map[string]any `json:"context"`
		}
		Body map[string]map[string]any
	}
	if err := json.Unmarshal(b, &env); err != nil {
		f.t.Fatalf("requête illisible : %v", err)
	}
	for name, body := range env.Body {
		short := strings.TrimSuffix(name, "Request")
		f.got[short] = body
		f.headers[short] = r.Header.Clone()
		f.scope[short] = env.Header.Context
		if f.calls == nil {
			f.calls = map[string][]map[string]any{}
		}
		f.calls[short] = append(f.calls[short], body)
		answer, ok := f.answers[short]
		if fn := f.by[short]; fn != nil {
			answer, ok = fn(body), true
		}
		if !ok {
			f.t.Errorf("requête inattendue : %s", name)
			answer = `{}`
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(answer, "FAULT ") {
			code, reason, _ := strings.Cut(strings.TrimPrefix(answer, "FAULT "), " ")
			io.WriteString(w, `{"Body":{"Fault":{"Code":{"Value":"soap:Sender"},"Reason":{"Text":`+jsonString(reason)+`},"Detail":{"Error":{"Code":"`+code+`"}}}}}`)
			return
		}
		io.WriteString(w, `{"Header":{},"Body":{"`+short+`Response":`+answer+`}}`)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestAdminLoginTwoSteps(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"Auth": `{"authToken":[{"_content":"provisoire"}],"lifetime":300000,"twoFactorAuthRequired":{"_content":"true"}}`,
	})
	_, err := s.Login(context.Background(), "admin@exemple.test", "secret-de-test")
	var second *admin.SecondFactor
	if !errors.As(err, &second) || second.Token != "provisoire" {
		t.Fatalf("attendu un second facteur, eu %v", err)
	}
	body := f.got["Auth"]
	if body["_jsns"] != "urn:zimbraAdmin" {
		t.Errorf("espace %v, attendu urn:zimbraAdmin", body["_jsns"])
	}
	if acc, _ := body["account"].(map[string]any); acc["by"] != "name" || acc["_content"] != "admin@exemple.test" {
		t.Errorf("account = %v", body["account"])
	}
	if _, ok := f.scope["Auth"]["authToken"]; ok {
		t.Error("AuthRequest ne doit porter aucun jeton dans l'en-tête")
	}

	f.answers["Auth"] = `{"authToken":[{"_content":"definitif"}],"lifetime":43200000}`
	tok, err := s.LoginCode(context.Background(), "admin@exemple.test", "provisoire", "123456")
	if err != nil || tok != "definitif" {
		t.Fatalf("LoginCode = %q, %v", tok, err)
	}
	body = f.got["Auth"]
	at, _ := body["authToken"].(map[string]any)
	if at["_content"] != "provisoire" || at["verifyAccount"] != true {
		t.Errorf("authToken = %v : le jeton provisoire et verifyAccount sont attendus (Auth.validateAuthTokenWithNamedAccount)", at)
	}
	if code, _ := body["twoFactorCode"].(map[string]any); code["_content"] != "123456" {
		t.Errorf("twoFactorCode = %v", body["twoFactorCode"])
	}
}

func TestAdminLoginWithoutSecondFactorGivesToken(t *testing.T) {
	_, s := newFakeAdmin(t, map[string]string{"Auth": `{"authToken":[{"_content":"direct"}],"lifetime":43200000}`})
	tok, err := s.Login(context.Background(), "sans2fa@exemple.test", "x")
	if err != nil || tok != "direct" {
		t.Fatalf("Login = %q, %v", tok, err)
	}
}

func TestAdminLoginFaults(t *testing.T) {
	cases := map[string]error{
		"FAULT account.AUTH_FAILED authentication failed":         admin.ErrCredentials,
		"FAULT service.PERM_DENIED not an admin account":          admin.ErrCredentials,
		"FAULT account.TWO_FACTOR_SETUP_REQUIRED setup required":  admin.ErrTwoFactorSetup,
		"FAULT account.CHANGE_PASSWORD must change password":      admin.ErrPasswordExpired,
		"FAULT account.TWO_FACTOR_AUTH_FAILED invalid code given": admin.ErrCredentials,
	}
	for answer, want := range cases {
		_, s := newFakeAdmin(t, map[string]string{"Auth": answer})
		if _, err := s.Login(context.Background(), "a@b.test", "x"); !errors.Is(err, want) {
			t.Errorf("%s : %v, attendu %v", answer, err, want)
		}
	}
}

func TestAdminFaults(t *testing.T) {
	_, s := newFakeAdmin(t, map[string]string{
		"ModifyAccount":   "FAULT service.PERM_DENIED permission denied: cannot set attrs on account a@b.test",
		"SetPassword":     "FAULT account.INVALID_PASSWORD invalid password: too short",
		"GetAccount":      "FAULT account.NO_SUCH_ACCOUNT no such account: x@b.test",
		"AddAccountAlias": "FAULT account.ACCOUNT_EXISTS email address already exists: x@b.test",
		"GetAllDomains":   "FAULT service.AUTH_EXPIRED auth credentials have expired",
	})
	ctx := admin.WithToken(context.Background(), "jeton")
	var refused *admin.Refused
	if _, err := s.ModifyAccount(ctx, "id", admin.Attrs{"zimbraMailQuota": {"1"}}); !errors.As(err, &refused) || !strings.Contains(refused.Reason, "cannot set attrs") {
		t.Errorf("ModifyAccount : %v", err)
	}
	var invalid *admin.Invalid
	if err := s.SetPassword(ctx, "id", "x"); !errors.As(err, &invalid) || invalid.Code != "account.INVALID_PASSWORD" {
		t.Errorf("SetPassword : %v", err)
	}
	if _, err := s.Account(ctx, "x@b.test"); !errors.Is(err, admin.ErrNotFound) {
		t.Errorf("Account : %v", err)
	}
	if err := s.AddAlias(ctx, "id", "x@b.test"); !errors.Is(err, admin.ErrExists) {
		t.Errorf("AddAlias : %v", err)
	}
	if _, err := s.Domains(ctx); !errors.Is(err, admin.ErrSession) {
		t.Errorf("Domains : %v", err)
	}
}

func TestAdminModifyAccountShape(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"ModifyAccount": `{"account":[{"name":"a@b.test","id":"u1","a":[{"n":"zimbraMailQuota","_content":"1048576"},{"n":"zimbraMailAlias","_content":"x@b.test"},{"n":"zimbraMailAlias","_content":"y@b.test"}]}]}`,
		"GetAccount":    `{"account":[{"name":"a@b.test","id":"u1","a":[{"n":"zimbraMailQuota","_content":"1048576"},{"n":"zimbraMailAlias","_content":"x@b.test"},{"n":"zimbraMailAlias","_content":"y@b.test"}]}]}`,
	})
	ctx := admin.WithClientIP(admin.WithRequestID(admin.WithToken(context.Background(), "jeton"), "req42"), "203.0.113.7")
	a, err := s.ModifyAccount(ctx, "u1", admin.Attrs{"zimbraMailQuota": {"1048576"}, "description": nil})
	if err != nil {
		t.Fatal(err)
	}
	if a.Attrs.Get("zimbraMailQuota") != "1048576" || len(a.Attrs.All("zimbraMailAlias")) != 2 {
		t.Errorf("attributs lus : %v", a.Attrs)
	}
	body := f.got["ModifyAccount"]
	if body["id"] != "u1" {
		t.Errorf("id = %v", body["id"])
	}
	list, _ := body["a"].([]any)
	seen := map[string]string{}
	for _, x := range list {
		m := x.(map[string]any)
		seen[m["n"].(string)] = m["_content"].(string)
	}
	if seen["zimbraMailQuota"] != "1048576" || seen["description"] != "" || len(seen) != 2 {
		t.Errorf("a = %v : une valeur vide retire l'attribut (AdminService.getAttrs)", seen)
	}
	scope := f.scope["ModifyAccount"]
	if tok, _ := scope["authToken"].(map[string]any); tok["_content"] != "jeton" {
		t.Errorf("le jeton part dans context.authToken : %v", scope["authToken"])
	}
	if ua, _ := scope["userAgent"].(map[string]any); ua["name"] != "fluid-ng-admin" || !strings.HasSuffix(ua["version"].(string), ";req=req42") {
		t.Errorf("userAgent = %v : l'identifiant d'audit doit y figurer", scope["userAgent"])
	}
	if got := f.headers["ModifyAccount"].Get("X-Forwarded-For"); got != "203.0.113.7" {
		t.Errorf("X-Forwarded-For = %q", got)
	}
}

// DeleteAccount, RenameAccount and DeleteDomain take id and newName as attributes (soap/admin/message
// of zm-mailbox 10.1.21); their refusals come back as the console words them.
func TestAdminDeleteAndRenameShape(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"DeleteAccount": `{}`,
		"RenameAccount": `{"account":[{"name":"nouveau@c.test","id":"u1","a":[{"n":"zimbraMailDeliveryAddress","_content":"nouveau@c.test"}]}]}`,
		"DeleteDomain":  `{}`,
	})
	ctx := admin.WithToken(context.Background(), "jeton")
	if err := s.DeleteAccount(ctx, "u1"); err != nil || f.got["DeleteAccount"]["id"] != "u1" {
		t.Errorf("DeleteAccount : %v, corps %v", err, f.got["DeleteAccount"])
	}
	a, err := s.RenameAccount(ctx, "u1", "nouveau@c.test")
	if err != nil || a.ID != "u1" || a.Name != "nouveau@c.test" {
		t.Errorf("RenameAccount : %v, %v", a, err)
	}
	if b := f.got["RenameAccount"]; b["id"] != "u1" || b["newName"] != "nouveau@c.test" {
		t.Errorf("RenameAccount, corps %v", b)
	}
	if err := s.DeleteDomain(ctx, "d1"); err != nil || f.got["DeleteDomain"]["id"] != "d1" {
		t.Errorf("DeleteDomain : %v, corps %v", err, f.got["DeleteDomain"])
	}

	f.answers["DeleteAccount"] = "FAULT service.PERM_DENIED permission denied: need right: deleteAccount for account a@b.test"
	f.answers["RenameAccount"] = "FAULT account.ALIAS_EXISTS email address already exists: [x@c.test]"
	f.answers["DeleteDomain"] = "FAULT account.DOMAIN_NOT_EMPTY domain not empty: b.test (remaining entries: [uid=a,ou=people,dc=b,dc=test] ...)"
	var refused *admin.Refused
	if err := s.DeleteAccount(ctx, "u1"); !errors.As(err, &refused) {
		t.Errorf("DeleteAccount refusé : %v", err)
	}
	if _, err := s.RenameAccount(ctx, "u1", "nouveau@c.test"); !errors.Is(err, admin.ErrExists) {
		t.Errorf("RenameAccount, alias déjà pris : %v", err)
	}
	var invalid *admin.Invalid
	if err := s.DeleteDomain(ctx, "d1"); !errors.As(err, &invalid) || invalid.Code != "account.DOMAIN_NOT_EMPTY" || !strings.Contains(invalid.Reason, "remaining entries") {
		t.Errorf("DeleteDomain non vide : %v", err)
	}
}

// ClearTwoFactorAuthData takes the account as an element, by id (ClearTwoFactorAuthDataRequest of
// zm-soap: an AccountSelector); a refusal comes back as the console words them.
func TestAdminClearTwoFactorShape(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{"ClearTwoFactorAuthData": `{}`})
	ctx := admin.WithToken(context.Background(), "jeton")
	if err := s.ClearTwoFactorAuth(ctx, "u1"); err != nil {
		t.Fatal(err)
	}
	acc, _ := f.got["ClearTwoFactorAuthData"]["account"].(map[string]any)
	if b := f.got["ClearTwoFactorAuthData"]; acc["by"] != "id" || acc["_content"] != "u1" || b["_jsns"] != "urn:zimbraAdmin" || len(b) != 2 {
		t.Errorf("corps %v", f.got["ClearTwoFactorAuthData"])
	}
	f.answers["ClearTwoFactorAuthData"] = "FAULT service.PERM_DENIED permission denied: cannot set attrs on account a@b.test"
	var refused *admin.Refused
	if err := s.ClearTwoFactorAuth(ctx, "u1"); !errors.As(err, &refused) {
		t.Errorf("refus : %v", err)
	}
}

// What a domain to empty holds, in one search; the deletions of its entries.
func TestAdminDomainEntriesShape(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"SearchDirectory": `{"account":[{"name":"a@c.test","id":"u1","a":[{"n":"zimbraIsSystemAccount","_content":"FALSE"}]}],` +
			`"calresource":[{"name":"salle@c.test","id":"r1"}],"dl":[{"name":"liste@c.test","id":"g1","dynamic":true}],` +
			`"alias":[{"name":"x@c.test","id":"al1","targetName":"b@autre.test","type":"account",` +
			`"a":[{"n":"zimbraAliasTargetId","_content":"u2"}]},{"name":"orphelin@c.test","id":"al2","targetName":""}],` +
			`"more":false,"searchTotal":5}`,
		"DeleteCalendarResource":      `{}`,
		"DeleteDistributionList":      `{}`,
		"RemoveDistributionListAlias": `{}`,
		"RemoveAccountAlias":          `{}`,
	})
	ctx := admin.WithToken(context.Background(), "jeton")
	l, err := s.DomainEntries(ctx, "c.test", 10000)
	if err != nil || len(l) != 5 {
		t.Fatalf("DomainEntries : %v, %+v", err, l)
	}
	b := f.got["SearchDirectory"]
	if b["domain"] != "c.test" || b["types"] != "accounts,resources,distributionlists,dynamicgroups,aliases" ||
		b["maxResults"] != float64(10000) || b["limit"] != float64(10000) {
		t.Errorf("corps = %v", b)
	}
	kinds := map[string]admin.Entry{}
	for _, e := range l {
		kinds[e.Name] = e
	}
	if kinds["a@c.test"].Kind != admin.EntryAccount || kinds["salle@c.test"].Kind != admin.EntryResource ||
		kinds["liste@c.test"].Kind != admin.EntryGroup {
		t.Errorf("types : %+v", kinds)
	}
	if x := kinds["x@c.test"]; x.Kind != admin.EntryAlias || x.TargetName != "b@autre.test" || x.TargetType != "account" ||
		x.TargetID != "u2" {
		t.Errorf("alias : %+v", x)
	}
	if o := kinds["orphelin@c.test"]; o.TargetName != "" || o.TargetID != "" {
		t.Errorf("alias sans cible : %+v", o)
	}

	f.answers["SearchDirectory"] = "FAULT account.TOO_MANY_SEARCH_RESULTS too many search results returned"
	if _, err := s.DomainEntries(ctx, "c.test", 10000); !errors.Is(err, admin.ErrTooMany) {
		t.Errorf("trop d'entrées : %v", err)
	}
	f.answers["SearchDirectory"] = `{"account":[{"name":"a@c.test","id":"u1"}],"more":true}`
	if _, err := s.DomainEntries(ctx, "c.test", 1); !errors.Is(err, admin.ErrTooMany) {
		t.Errorf("plus que demandé : %v", err)
	}

	if err := s.DeleteResource(ctx, "r1"); err != nil || f.got["DeleteCalendarResource"]["id"] != "r1" {
		t.Errorf("DeleteResource : %v, corps %v", err, f.got["DeleteCalendarResource"])
	}
	if err := s.DeleteGroup(ctx, "g1"); err != nil || f.got["DeleteDistributionList"]["id"] != "g1" {
		t.Errorf("DeleteGroup : %v, corps %v", err, f.got["DeleteDistributionList"])
	}
	if err := s.RemoveGroupAlias(ctx, "g1", "y@c.test"); err != nil || f.got["RemoveDistributionListAlias"]["id"] != "g1" ||
		f.got["RemoveDistributionListAlias"]["alias"] != "y@c.test" {
		t.Errorf("RemoveGroupAlias : %v, corps %v", err, f.got["RemoveDistributionListAlias"])
	}
	// An alias whose target is gone: no id at all, as RemoveAccountAlias.java expects.
	if err := s.RemoveAlias(ctx, "", "orphelin@c.test"); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.got["RemoveAccountAlias"]["id"]; ok || f.got["RemoveAccountAlias"]["alias"] != "orphelin@c.test" {
		t.Errorf("RemoveAlias sans cible, corps %v", f.got["RemoveAccountAlias"])
	}
	f.answers["DeleteCalendarResource"] = "FAULT account.NO_SUCH_CALENDAR_RESOURCE no such calendar resource: r1"
	if err := s.DeleteResource(ctx, "r1"); !errors.Is(err, admin.ErrNotFound) {
		t.Errorf("ressource introuvable : %v", err)
	}
}

func TestAdminSearchEscapesQuery(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"SearchDirectory": `{"account":[{"name":"a@b.test","id":"u1","a":[{"n":"displayName","_content":"A"}]}],"more":true,"searchTotal":120,"num":1}`,
	})
	p, err := s.Accounts(admin.WithToken(context.Background(), "j"), "b.test", "a*)(uid=*", 50, 50)
	if err != nil {
		t.Fatal(err)
	}
	if p.Total != 120 || !p.More || len(p.Accounts) != 1 {
		t.Errorf("page = %+v", p)
	}
	q, _ := f.got["SearchDirectory"]["query"].(string)
	if strings.Contains(q, "a*)(uid=*") || !strings.Contains(q, `a\2a\29\28uid=\2a`) {
		t.Errorf("filtre non échappé : %s", q)
	}
	body := f.got["SearchDirectory"]
	if body["domain"] != "b.test" || body["types"] != "accounts" || body["offset"] != float64(50) {
		t.Errorf("corps = %v", body)
	}
}

func TestAdminWhoami(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		// As Zimbra answers: zimbraPrefLocale, a preference, comes in prefs only, never in attrs.
		"GetInfo": `{"id":"u9","name":"domaine@filiale.test","attrs":{"_attrs":{"zimbraIsDelegatedAdminAccount":"TRUE","displayName":"D"}},` +
			`"prefs":{"_attrs":{"zimbraPrefLocale":"fr","zimbraPrefTimeZoneId":"Europe/Paris"}}}`,
		"GetAccount": "FAULT service.PERM_DENIED permission denied: need right: getAccount",
	})
	who, err := s.Whoami(admin.WithToken(context.Background(), "j"))
	if err != nil {
		t.Fatal(err)
	}
	if who.ID != "u9" || who.Name != "domaine@filiale.test" || who.Global || !who.Delegated || who.System || who.Locale != "fr" {
		t.Errorf("identité = %+v", who)
	}
	if who.SystemRead {
		t.Errorf("GetAccount refusé : l'attribut n'est pas lu, %+v", who)
	}
	if f.got["GetInfo"]["sections"] != "attrs,prefs" {
		t.Errorf("GetInfo demande attrs et prefs : %v", f.got["GetInfo"]["sections"])
	}
	if f.got["GetInfo"]["_jsns"] != "urn:zimbraAccount" {
		t.Errorf("GetInfo est dans l'espace du compte : %v", f.got["GetInfo"]["_jsns"])
	}
}

// zimbraIsSystemAccount comes back from GetAccount in one of three ways, and only the first two say what the account is:
// absent from the answer (read, false), TRUE (read, true), or marked pd without a value (the administrator may not read it).
// A delegated administrator without the right gets the third, with no error: it must not pass for « read, and false ».
func TestAdminWhoamiSystemAttribute(t *testing.T) {
	info := `{"id":"u9","name":"domaine@filiale.test","attrs":{"_attrs":{"zimbraIsDelegatedAdminAccount":"TRUE"}},"prefs":{"_attrs":{}}}`
	for _, c := range []struct {
		name, answer       string
		system, systemRead bool
	}{
		{"refusé (pd)", `{"account":[{"name":"domaine@filiale.test","id":"u9","a":[{"n":"zimbraIsSystemAccount","pd":true}]}]}`, false, false},
		{"absent", `{"account":[{"name":"domaine@filiale.test","id":"u9","a":[]}]}`, false, true},
		{"TRUE", `{"account":[{"name":"domaine@filiale.test","id":"u9","a":[{"n":"zimbraIsSystemAccount","_content":"TRUE"}]}]}`, true, true},
	} {
		_, s := newFakeAdmin(t, map[string]string{"GetInfo": info, "GetAccount": c.answer})
		who, err := s.Whoami(admin.WithToken(context.Background(), "j"))
		if err != nil {
			t.Fatalf("%s : %v", c.name, err)
		}
		if who.System != c.system || who.SystemRead != c.systemRead {
			t.Errorf("%s : System %v, SystemRead %v, attendu %v et %v", c.name, who.System, who.SystemRead, c.system, c.systemRead)
		}
	}
}

func TestAdminRights(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"GetEffectiveRights": `{"grantee":{"id":"u9","name":"d@f.test"},"target":{"type":"account","id":"u1","name":"a@f.test",
			"right":[{"n":"setAccountPassword"},{"n":"addAccountAlias"}],"setAttrs":[{"a":[{"n":"displayName"},{"n":"zimbraMailQuota"}]}],"getAttrs":[{"all":true}]}}`,
	})
	rg, err := s.Rights(admin.WithToken(context.Background(), "j"), admin.TargetAccount, "a@f.test")
	if err != nil {
		t.Fatal(err)
	}
	if !rg.Known || !rg.Can("setAccountPassword") || rg.Can("deleteAccount") || !rg.CanSet("zimbraMailQuota") || rg.CanSet("zimbraIsAdminAccount") {
		t.Errorf("droits = %+v", rg)
	}
	target, _ := f.got["GetEffectiveRights"]["target"].(map[string]any)
	if target["type"] != "account" || target["by"] != "name" || target["_content"] != "a@f.test" {
		t.Errorf("target = %v", target)
	}
	// viewGrants is a getAttrs right on zimbraACE: read there, never among the preset rights.
	if !rg.ViewGrants() {
		t.Error("getAttrs all : les droits se lisent")
	}
	f.answers["GetEffectiveRights"] = `{"target":{"type":"domain","right":[{"n":"createAccount"}],"setAttrs":[{}],
		"getAttrs":[{"a":[{"n":"description"},{"n":"zimbraACE"}]}]}}`
	if rg, err = s.Rights(admin.WithToken(context.Background(), "j"), admin.TargetDomain, "f.test"); err != nil || !rg.ViewGrants() || rg.GetAll {
		t.Errorf("zimbraACE lisible : %+v, %v", rg, err)
	}
	f.answers["GetEffectiveRights"] = `{"target":{"type":"domain","right":[{"n":"createAccount"}],"getAttrs":[{"a":[{"n":"description"}]}]}}`
	if rg, err = s.Rights(admin.WithToken(context.Background(), "j"), admin.TargetDomain, "f.test"); err != nil || rg.ViewGrants() {
		t.Errorf("zimbraACE illisible : %+v, %v", rg, err)
	}
}

// GetAllEffectiveRights: per target type, the rights on every target (« all »), on those of some
// domains and on named entries. A right on one server is enough for the menu.
func TestAdminReach(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"GetAllEffectiveRights": `{"grantee":[{"id":"u9","name":"d@f.test"}],"target":[
			{"type":"domain","inDomains":[{"domain":[{"name":"f.test"}],"rights":[{"right":[{"n":"listDomain"}],"getAttrs":[{"all":true}]}]}]},
			{"type":"server","entries":[{"entry":[{"name":"mx1.f.test"}],"rights":[{"right":[{"n":"listServer"},{"n":"getServiceStatus"}]}]}]},
			{"type":"config","all":[{"right":[],"getAttrs":[{"a":[{"n":"zimbraMtaMaxMessageSize"}]}]}]}]}`,
	})
	r, err := s.Reach(admin.WithToken(context.Background(), "j"))
	if err != nil {
		t.Fatal(err)
	}
	if r != (admin.Reach{Known: true, ListServer: true, ServiceStatus: true, ReadConfig: true}) {
		t.Errorf("portée = %+v", r)
	}
	// The request names no grantee: the server answers for the signed-in account.
	if _, named := f.got["GetAllEffectiveRights"]["grantee"]; named {
		t.Errorf("requête = %v", f.got["GetAllEffectiveRights"])
	}
	// getAttrs on a domain is not the global configuration; manageMailQueue on every server is.
	f.answers["GetAllEffectiveRights"] = `{"target":[
		{"type":"domain","all":[{"getAttrs":[{"all":true}]}]},
		{"type":"server","all":[{"right":[{"n":"manageMailQueue"}]}]},
		{"type":"config"}]}`
	if r, err = s.Reach(admin.WithToken(context.Background(), "j")); err != nil || r != (admin.Reach{Known: true, MailQueue: true}) {
		t.Errorf("portée = %+v, %v", r, err)
	}
	f.answers["GetAllEffectiveRights"] = `{"target":[{"type":"config","all":[{"getAttrs":[{"all":"1"}]}]}]}`
	if r, err = s.Reach(admin.WithToken(context.Background(), "j")); err != nil || !r.ReadConfig || r.Servers() {
		t.Errorf("configuration entière : %+v, %v", r, err)
	}
}

// GetGrants: the response of RightCommand.Grants.toXML, in its JSON form, with a target, a grantee
// and the right with its modifiers, each written once. The server lists them in no set order: the
// list comes sorted, and the same grants read in another order are the same list.
func TestAdminGrants(t *testing.T) {
	domainGrants := []string{
		`{"target":[{"type":"domain","id":"d1","name":"f.test"}],"grantee":[{"type":"usr","id":"u9","name":"d@f.test"}],
		 "right":[{"deny":false,"canDelegate":false,"disinheritSubGroups":false,"subDomain":false,"_content":"domainAdminRights"}]}`,
		`{"target":[{"type":"domain","id":"d1","name":"f.test"}],"grantee":[{"type":"grp","id":"g1","name":"admins@f.test"}],
		 "right":[{"deny":"1","canDelegate":"0","_content":"setAccountPassword"}]}`,
		`{"target":[{"type":"domain","id":"d1","name":"f.test"}],"grantee":[{"type":"usr","id":"u8","name":"chef@f.test"}],
		 "right":[{"deny":false,"canDelegate":true,"_content":"createAccount"}]}`,
	}
	f, s := newFakeAdmin(t, map[string]string{"GetGrants": `{"grant":[` + strings.Join(domainGrants, ",") + `]}`})
	grants, err := s.Grants(admin.WithToken(context.Background(), "j"), admin.TargetDomain, "f.test")
	if err != nil {
		t.Fatal(err)
	}
	want := []admin.Grant{
		{TargetType: "domain", Target: "f.test", GranteeType: "grp", Grantee: "admins@f.test", GranteeID: "g1", Right: "setAccountPassword", Deny: true},
		{TargetType: "domain", Target: "f.test", GranteeType: "usr", Grantee: "chef@f.test", GranteeID: "u8", Right: "createAccount", CanDelegate: true},
		{TargetType: "domain", Target: "f.test", GranteeType: "usr", Grantee: "d@f.test", GranteeID: "u9", Right: "domainAdminRights"},
	}
	if len(grants) != len(want) {
		t.Fatalf("grants = %+v", grants)
	}
	for i := range want {
		if grants[i] != want[i] {
			t.Errorf("grant %d = %+v, attendu %+v", i, grants[i], want[i])
		}
	}
	target, _ := f.got["GetGrants"]["target"].(map[string]any)
	if target["type"] != "domain" || target["by"] != "name" || target["_content"] != "f.test" {
		t.Errorf("target = %v", target)
	}
	f.answers["GetGrants"] = `{"grant":[` + domainGrants[2] + "," + domainGrants[0] + "," + domainGrants[1] + `]}`
	if again, err := s.Grants(admin.WithToken(context.Background(), "j"), admin.TargetDomain, "f.test"); err != nil || !slices.Equal(again, grants) {
		t.Errorf("seconde lecture, dans un autre ordre = %+v, %v", again, err)
	}
	// The global grant has no identity: neither by nor name (TargetType.needsTargetIdentity).
	f.answers["GetGrants"] = `{}`
	if _, err := s.Grants(admin.WithToken(context.Background(), "j"), admin.TargetGlobal, ""); err != nil {
		t.Fatal(err)
	}
	if target, _ := f.got["GetGrants"]["target"].(map[string]any); len(target) != 1 || target["type"] != "global" {
		t.Errorf("target global = %v", target)
	}
}

// GrantRight and RevokeRight: target, grantee and right as GrantRightRequest binds them
// (EffectiveRightsTargetSelector, GranteeSelector, RightModifierInfo). A modifier is sent only when
// set: the server matches a grant to revoke with its modifiers.
func TestAdminGrantAndRevokeShape(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{"GrantRight": `{}`, "RevokeRight": `{}`})
	ctx := admin.WithToken(context.Background(), "j")
	g := admin.Grant{TargetType: admin.TargetDomain, Target: "f.test", GranteeType: admin.GranteeAccount, Grantee: "d@f.test",
		Right: "setAccountPassword", Deny: true}
	if err := s.GrantRight(ctx, g); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeRight(ctx, admin.Grant{TargetType: admin.TargetGlobal, GranteeType: admin.GranteeGroup,
		Grantee: "supervision@f.test", Right: "getServerStats", CanDelegate: true}); err != nil {
		t.Fatal(err)
	}
	delete(f.got["GrantRight"], "_jsns")
	b, _ := json.Marshal(f.got["GrantRight"])
	if got := string(b); got != `{"grantee":{"_content":"d@f.test","by":"name","type":"usr"},"right":{"_content":"setAccountPassword","deny":"1"},"target":{"_content":"f.test","by":"name","type":"domain"}}` {
		t.Errorf("GrantRight = %s", got)
	}
	delete(f.got["RevokeRight"], "_jsns")
	b, _ = json.Marshal(f.got["RevokeRight"])
	if got := string(b); got != `{"grantee":{"_content":"supervision@f.test","by":"name","type":"grp"},"right":{"_content":"getServerStats","canDelegate":"1"},"target":{"type":"global"}}` {
		t.Errorf("RevokeRight = %s", got)
	}
	if tok, _ := f.scope["GrantRight"]["authToken"].(map[string]any); tok["_content"] != "j" {
		t.Errorf("jeton de l'administrateur absent : %v", f.scope["GrantRight"])
	}
}

// The faults of RightCommand, sorted as the console shows them.
func TestAdminGrantFaults(t *testing.T) {
	ctx := admin.WithToken(context.Background(), "j")
	g := admin.Grant{TargetType: admin.TargetDomain, Target: "f.test", GranteeType: admin.GranteeAccount, Grantee: "d@f.test", Right: "x"}
	for answer, check := range map[string]func(error) bool{
		"FAULT service.PERM_DENIED insufficient right to grant 'createAccount' right": func(err error) bool {
			var r *admin.Refused
			return errors.As(err, &r) && strings.Contains(r.Reason, "insufficient right")
		},
		"FAULT account.NO_SUCH_RIGHT no such right: x": func(err error) bool {
			var i *admin.Invalid
			return errors.As(err, &i) && i.Code == "account.NO_SUCH_RIGHT"
		},
		"FAULT service.INVALID_REQUEST grantee for admin right … must be a delegated admin account": func(err error) bool {
			var i *admin.Invalid
			return errors.As(err, &i) && i.Code == "service.INVALID_REQUEST"
		},
		"FAULT account.NO_SUCH_GRANT no such grant: …": func(err error) bool { return errors.Is(err, admin.ErrNotFound) },
	} {
		_, s := newFakeAdmin(t, map[string]string{"GrantRight": answer})
		if err := s.GrantRight(ctx, g); !check(err) {
			t.Errorf("%s : %v", answer, err)
		}
	}
}

func TestLDAPEscape(t *testing.T) {
	if got := ldapEscape(`a*b(c)\d` + "\x00"); got != `a\2ab\28c\29\5cd\00` {
		t.Errorf("ldapEscape = %s", got)
	}
}

// ModifyCos reads its id, and CopyCos its name, as elements (ModifyCos.java and CopyCos.java:
// request.getElement(…).getText()): in JSON, {"_content": …}. An attribute fails on the server with
// « missing required element ». ModifyAccount reads an attribute, and keeps it.
func TestAdminCOSRequestsTakeElements(t *testing.T) {
	cos := `{"cos":[{"id":"c1","name":"essai","a":[{"n":"zimbraPasswordMinLength","_content":"8"}]}]}`
	f, s := newFakeAdmin(t, map[string]string{"ModifyCos": cos, "CopyCos": cos, "ModifyAccount": `{"account":[{"id":"a1","name":"x@f.test"}]}`,
		"GetAccount": `{"account":[{"id":"a1","name":"x@f.test"}]}`})
	ctx := admin.WithToken(context.Background(), "j")
	if _, err := s.ModifyCOS(ctx, "c1", admin.Attrs{"zimbraPasswordMinLength": {"8"}}); err != nil {
		t.Fatal(err)
	}
	if id, _ := f.got["ModifyCos"]["id"].(map[string]any); id["_content"] != "c1" {
		t.Errorf("ModifyCos id = %#v, attendu un élément", f.got["ModifyCos"]["id"])
	}
	if _, err := s.CopyCOS(ctx, "default", "essai"); err != nil {
		t.Fatal(err)
	}
	if name, _ := f.got["CopyCos"]["name"].(map[string]any); name["_content"] != "essai" {
		t.Errorf("CopyCos name = %#v, attendu un élément", f.got["CopyCos"]["name"])
	}
	if src, _ := f.got["CopyCos"]["cos"].(map[string]any); src["by"] != "name" || src["_content"] != "default" {
		t.Errorf("CopyCos cos = %#v", f.got["CopyCos"]["cos"])
	}
	if _, err := s.ModifyAccount(ctx, "a1", admin.Attrs{"description": {"x"}}); err != nil {
		t.Fatal(err)
	}
	if f.got["ModifyAccount"]["id"] != "a1" {
		t.Errorf("ModifyAccount id = %#v, attendu un attribut", f.got["ModifyAccount"]["id"])
	}
}

func TestAdminProveGlobalAdmin(t *testing.T) {
	ctx := admin.WithToken(context.Background(), "j")
	global := `{"id":"u1","name":"root@x.test","attrs":{"_attrs":{"zimbraIsAdminAccount":"TRUE"}}}`
	account := `{"account":[{"id":"u1","name":"root@x.test","a":[{"n":"zimbraIsAdminAccount","_content":"TRUE"}]}]}`
	for _, c := range []struct {
		name    string
		answers map[string]string
		want    error // nil: proved
	}{
		{"global administrator, administration token", map[string]string{"GetInfo": global, "GetAccount": account}, nil},
		{"webmail session of a global administrator: refused by the administration namespace",
			map[string]string{"GetInfo": global, "GetAccount": "FAULT service.AUTH_REQUIRED no valid authtoken"}, ErrNotGlobalAdmin},
		{"permission refused", map[string]string{"GetInfo": global, "GetAccount": "FAULT service.PERM_DENIED denied"}, ErrNotGlobalAdmin},
		{"delegated administrator", map[string]string{"GetInfo": `{"id":"u9","name":"d@x.test","attrs":{"_attrs":{"zimbraIsDelegatedAdminAccount":"TRUE"}}}`,
			"GetAccount": account}, ErrNotGlobalAdmin},
		{"ordinary user", map[string]string{"GetInfo": `{"id":"u2","name":"u@x.test","attrs":{"_attrs":{}}}`, "GetAccount": account}, ErrNotGlobalAdmin},
		{"second call does not confirm", map[string]string{"GetInfo": global,
			"GetAccount": `{"account":[{"id":"u1","name":"root@x.test","a":[]}]}`}, ErrNotGlobalAdmin},
		{"expired token", map[string]string{"GetInfo": "FAULT service.AUTH_EXPIRED expired"}, ErrNotGlobalAdmin},
		{"permission refused at GetInfo", map[string]string{"GetInfo": "FAULT service.PERM_DENIED denied"}, ErrNotGlobalAdmin},
		{"another fault at GetInfo", map[string]string{"GetInfo": "FAULT service.FAILURE something"}, ErrNotGlobalAdmin},
		{"no such account at GetAccount", map[string]string{"GetInfo": global, "GetAccount": "FAULT account.NO_SUCH_ACCOUNT gone"}, ErrNotGlobalAdmin},
		{"invalid at GetAccount", map[string]string{"GetInfo": global, "GetAccount": "FAULT account.INVALID_ATTR_NAME bad"}, ErrNotGlobalAdmin},
		{"another fault at GetAccount", map[string]string{"GetInfo": global, "GetAccount": "FAULT service.FAILURE something"}, ErrNotGlobalAdmin},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, s := newFakeAdmin(t, c.answers)
			who, err := s.ProveGlobalAdmin(ctx)
			switch {
			case c.want == nil && (err != nil || !who.Global || who.ID != "u1"):
				t.Fatalf("who %+v, err %v", who, err)
			case c.want != nil && !errors.Is(err, c.want):
				t.Fatalf("want %v, got %v", c.want, err)
			}
		})
	}
}

// AccountByKey, in the shapes a Zimbra 10.1.21 gives, as recorded: the account by
// name, by an alias of it (the primary name and the same identifier), by identifier; no such account, and a delegated
// administrator without the right, which does not tell an account that exists from one that does not.
func TestAdminAccountByKey(t *testing.T) {
	ctx := admin.WithToken(context.Background(), "j")
	const acc = `{"account":[{"name":"boite@x.test","id":"u-1","a":[{"n":"zimbraId","_content":"u-1"}]}]}`
	for _, c := range []struct {
		name, key, answer, by string
		id, primary           string
		want                  error
		fails                 bool
	}{
		{name: "by name", key: "boite@x.test", answer: acc, by: "name", id: "u-1", primary: "boite@x.test"},
		{name: "by an alias: the primary name", key: "alias@x.test", answer: acc, by: "name", id: "u-1", primary: "boite@x.test"},
		{name: "by identifier", key: "u-1", answer: acc, by: "id", id: "u-1", primary: "boite@x.test"},
		{name: "an identifier that is not the one asked", key: "u-2", answer: acc, by: "id", fails: true},
		{name: "no such account", key: "x@x.test", by: "name", answer: "FAULT account.NO_SUCH_ACCOUNT no such account: x@x.test", want: ErrNoSuchAccount},
		{name: "permission denied", key: "x@x.test", by: "name", answer: "FAULT service.PERM_DENIED permission denied: can not access account x@x.test", fails: true},
		{name: "no identity in the answer", key: "x@x.test", by: "name", answer: `{"account":[{"a":[]}]}`, fails: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, s := newFakeAdmin(t, map[string]string{"GetAccount": c.answer})
			id, name, err := s.AccountByKey(ctx, c.key)
			switch {
			case c.want != nil && !errors.Is(err, c.want):
				t.Fatalf("want %v, got %v", c.want, err)
			case c.fails && err == nil:
				t.Fatalf("no error: %q %q", id, name)
			case c.want == nil && !c.fails && (err != nil || id != c.id || name != c.primary):
				t.Fatalf("%q %q %v", id, name, err)
			}
			if got, _ := f.got["GetAccount"]["account"].(map[string]any); got["by"] != c.by {
				t.Errorf("asked by %v, want %s", got["by"], c.by)
			}
			if f.got["GetAccount"]["attrs"] != "zimbraId" || f.got["GetAccount"]["applyCos"] != false {
				t.Errorf("the request: %v", f.got["GetAccount"])
			}
		})
	}
}

// A search with no domain covers the whole directory, as far as the caller's token may list it: the
// request carries no domain, and what the administrator typed goes in the filter escaped, never as a
// filter of its own.
func TestAccountsWithoutADomainSearchTheWholeDirectory(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{"SearchDirectory": `{"account":[{"id":"a1","name":"x@f.test"}],"more":0,"searchTotal":1}`})
	ctx := admin.WithToken(context.Background(), "j")
	if _, err := s.Accounts(ctx, "", `a)(uid=*`, 0, 101); err != nil {
		t.Fatal(err)
	}
	got := f.got["SearchDirectory"]
	if _, has := got["domain"]; has {
		t.Errorf("a domain was sent: %#v", got["domain"])
	}
	if q, _ := got["query"].(string); !strings.Contains(q, `*a\29\28uid=\2a*`) || strings.Contains(q, "(uid=*)") {
		t.Errorf("query = %q", q)
	}
	if got["limit"] != float64(101) {
		t.Errorf("limit = %#v", got["limit"])
	}
	if _, err := s.Accounts(ctx, "f.test", "x", 0, 10); err != nil {
		t.Fatal(err)
	}
	if f.got["SearchDirectory"]["domain"] != "f.test" {
		t.Errorf("domain = %#v", f.got["SearchDirectory"]["domain"])
	}
}

// RenameCos and DeleteCos take the id as an element, as ModifyCos does; the holders of a class are
// the accounts and resources that name it by zimbraCOSId (the id escaped in the filter, one entry more
// than the limit to know there are more), and the domains that name it as their default class or in a
// quota of accounts by class.
func TestAdminCOSRenameDeleteAndHolders(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"RenameCos":       `{"cos":[{"id":"c1","name":"nouveau"}]}`,
		"DeleteCos":       `{}`,
		"SearchDirectory": `{"account":[{"id":"a1","name":"x@f.test"}],"calresource":[{"id":"r1","name":"salle@f.test"}],"more":0}`,
		"GetAllDomains": `{"domain":[{"id":"d1","name":"f.test","a":[{"n":"zimbraDomainDefaultCOSId","_content":"c1"}]},` +
			`{"id":"d2","name":"g.test","a":[{"n":"zimbraDomainCOSMaxAccounts","_content":"c1:5"}]},` +
			`{"id":"d3","name":"h.test","a":[{"n":"zimbraDomainDefaultCOSId","_content":"c10"}]}]}`,
	})
	ctx := admin.WithToken(context.Background(), "j")
	c, err := s.RenameCOS(ctx, "c1", "nouveau")
	if err != nil || c.Name != "nouveau" {
		t.Fatalf("%v %v", c, err)
	}
	if id, _ := f.got["RenameCos"]["id"].(map[string]any); id["_content"] != "c1" {
		t.Errorf("RenameCos id = %#v, attendu un élément", f.got["RenameCos"]["id"])
	}
	if n, _ := f.got["RenameCos"]["newName"].(map[string]any); n["_content"] != "nouveau" {
		t.Errorf("RenameCos newName = %#v, attendu un élément", f.got["RenameCos"]["newName"])
	}
	if err := s.DeleteCOS(ctx, "c1"); err != nil {
		t.Fatal(err)
	}
	if id, _ := f.got["DeleteCos"]["id"].(map[string]any); id["_content"] != "c1" {
		t.Errorf("DeleteCos id = %#v, attendu un élément", f.got["DeleteCos"]["id"])
	}
	h, err := s.COSHolders(ctx, "c1", 100)
	if err != nil || h.Accounts != 2 || h.More || len(h.Domains) != 2 || h.Domains[0] != "f.test" || h.Domains[1] != "g.test" {
		t.Errorf("%+v %v", h, err)
	}
	got := f.got["SearchDirectory"]
	if got["query"] != "(zimbraCOSId=c1)" || got["limit"] != float64(101) || got["types"] != "accounts,resources" {
		t.Errorf("SearchDirectory = %#v", got)
	}
	// One entry more than the limit says there are more, and the count stops at the limit.
	if h, _ = s.COSHolders(ctx, "c1", 1); !h.More || h.Accounts != 1 {
		t.Errorf("limite : %+v", h)
	}
	// The id is escaped in the filter.
	if _, err := s.COSHolders(ctx, `a)(uid=*`, 1); err != nil {
		t.Fatal(err)
	}
	if q, _ := f.got["SearchDirectory"]["query"].(string); q != `(zimbraCOSId=a\29\28uid=\2a)` {
		t.Errorf("query = %q", q)
	}
}

// The directory says what the server said: a refused reading of an account stays a refusal, where the console decides or writes on
// it (a sender added to a list, a batch). Only the pages that show an account read by its name answer 404 for it.
func TestAccountRefusalStaysARefusal(t *testing.T) {
	_, s := newFakeAdmin(t, map[string]string{"GetAccount": "FAULT service.PERM_DENIED permission denied: can not access account b@autre.test"})
	_, err := s.Account(admin.WithToken(context.Background(), "jeton"), "b@autre.test")
	var refused *admin.Refused
	if !errors.As(err, &refused) || errors.Is(err, admin.ErrNotFound) {
		t.Fatalf("refus de GetAccount : %v", err)
	}
}
