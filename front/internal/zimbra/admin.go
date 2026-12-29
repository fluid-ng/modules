// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/httpsec"
)

// The administration API answers only on mailboxd's administration port (zimbraAdminPort, 7071 by
// default, allowed.ports of AdminServlet), under /service/admin/soap/. That servlet also serves the
// account namespace (GetInfo, EndSession), which the console uses too.
const (
	adminSOAPPath = "/service/admin/soap/"
	nsAdmin       = "urn:zimbraAdmin"
	adminAgent    = "fluid-ng-admin"
	adminVersion  = "0.1"
)

// AdminClient calls the administration API of a Zimbra server.
type AdminClient struct {
	Base string // https://127.0.0.1:7071, without a path
	HTTP *http.Client
}

// systemRoots is the trust pool NewAdminClient starts from before adding caFile: the system's
// authorities, so mailboxd's certificate is trusted whether a public authority issued it (Let's
// Encrypt, by its system-known chain) or Zimbra's own ca.pem signed it. It is a variable so a test
// can inject a pool; on error, or when there is none, an empty pool, so caFile alone still answers.
var systemRoots = func() *x509.CertPool {
	if pool, err := x509.SystemCertPool(); err == nil && pool != nil {
		return pool
	}
	return x509.NewCertPool()
}

// NewAdminClient prepares a client. serverName is the name the certificate must carry when the
// address is 127.0.0.1; caFile, when set, adds an authority to trust on top of the system's
// (Zimbra's own ca.pem, usually). The console thus reaches mailboxd whether its certificate is
// signed by that authority or by a public one, and keeps reaching it when the certificate changes
// between the two — a public certificate renewed back to the self-signed one, or the reverse. The
// trade-off is that trust is no longer reserved to Zimbra's own authority; the server's name stays
// pinned by ServerName in every case.
func NewAdminClient(base, serverName, caFile string) (*AdminClient, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: serverName}
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, err
		}
		pool := systemRoots()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%s: no readable certificate", caFile)
		}
		cfg.RootCAs = pool
	}
	tr.TLSClientConfig = cfg
	return &AdminClient{Base: strings.TrimRight(base, "/"),
		HTTP: &http.Client{Timeout: 30 * time.Second, Transport: adminOrigin{WithHost(tr, serverName)}}}, nil
}

// WithHost makes every request name the server in its Host header, which is the name sent in SNI
// when a program reaches Zimbra at 127.0.0.1. Jetty checks the two against each other whenever the
// certificate carries several names or a wildcard, and answers 400 ("Host does not match SNI") when
// Host stays the address. Host keeps the port of the address aimed at, as RFC 9112 asks (name:7071).
// An empty name leaves the transport as it is.
func WithHost(next http.RoundTripper, name string) http.RoundTripper {
	if name == "" {
		return next
	}
	return hostName{next, name}
}

type hostName struct {
	next http.RoundTripper
	name string
}

func (t hostName) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Host = t.name
	if p := req.URL.Port(); p != "" {
		req.Host = net.JoinHostPort(t.name, p)
	}
	return t.next.RoundTrip(req)
}

// adminOrigin tells Zimbra whose request it is, as originTransport does for the front. Zimbra
// trusts the header when the console connects from 127.0.0.1 (RemoteIP.TrustedIPs.isLocalhost);
// from elsewhere, the console's address must be in zimbraMailTrustedIP.
type adminOrigin struct{ next http.RoundTripper }

func (t adminOrigin) RoundTrip(req *http.Request) (*http.Response, error) {
	ip := admin.ClientIP(req.Context())
	if ip == "" {
		return t.next.RoundTrip(req)
	}
	req = req.Clone(req.Context())
	req.Header.Set("X-Forwarded-For", ip)
	return t.next.RoundTrip(req)
}

// Call sends one request in the given namespace. Without a token, the request is anonymous
// (AuthRequest). The audit identifier rides in the user agent, which Zimbra writes in its logs.
func (c *AdminClient) Call(ctx context.Context, token, ns, name string, body map[string]any, out any) error {
	return c.CallOn(ctx, token, ns, name, "", body, out)
}

// CallOn sends a request that the mailboxd the console talks to hands to another server, by its id
// (targetServer in the context: ZimbraSoapContext proxies it). Requests that act on « the local
// server », such as GetAllVolumes, thus reach the server they are about. "" sends it as Call does.
func (c *AdminClient) CallOn(ctx context.Context, token, ns, name, target string, body map[string]any, out any) error {
	if body == nil {
		body = map[string]any{}
	}
	body["_jsns"] = ns
	version := adminVersion
	if id := admin.RequestID(ctx); id != "" {
		version += ";req=" + id
	}
	scope := map[string]any{"_jsns": "urn:zimbra", "userAgent": map[string]any{"name": adminAgent, "version": version}}
	if token != "" {
		scope["authToken"] = content{token}
	}
	if target != "" {
		scope["targetServer"] = content{target}
	}
	b, err := json.Marshal(map[string]any{"Header": map[string]any{"context": scope}, "Body": map[string]any{name + "Request": body}})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Base+adminSOAPPath+name+"Request", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	res, err := httpsec.Do(c.HTTP, req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return err
	}
	var rep struct {
		Body map[string]json.RawMessage
	}
	if err := json.Unmarshal(raw, &rep); err != nil {
		return fmt.Errorf("zimbra: unreadable response to %sRequest (HTTP %d): %w", name, res.StatusCode, err)
	}
	if f, ok := rep.Body["Fault"]; ok {
		var fault struct {
			Reason struct{ Text string }
			Detail struct{ Error struct{ Code string } }
		}
		_ = json.Unmarshal(f, &fault)
		return adminFault(fault.Detail.Error.Code, fault.Reason.Text)
	}
	r, ok := rep.Body[name+"Response"]
	if !ok {
		return fmt.Errorf("zimbra: %sResponse missing (HTTP %d)", name, res.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(r, out)
}

// adminFault names the faults the console tells apart. The codes are those of
// AccountServiceException and ServiceException in zm-mailbox.
func adminFault(code, reason string) error {
	switch code {
	case "service.AUTH_REQUIRED", "service.AUTH_EXPIRED", "account.AUTH_FAILED":
		return fmt.Errorf("%w: %w", admin.ErrSession, &Fault{Code: code, Reason: reason})
	case "service.PERM_DENIED":
		return &admin.Refused{Reason: reason}
	case "account.NO_SUCH_ACCOUNT", "account.NO_SUCH_DOMAIN", "account.NO_SUCH_COS", "account.NO_SUCH_ALIAS",
		"account.NO_SUCH_GRANT", "account.NO_SUCH_DISTRIBUTION_LIST", "account.NO_SUCH_MEMBER", "account.NO_SUCH_SERVER",
		"account.NO_SUCH_CALENDAR_RESOURCE":
		return fmt.Errorf("%w (%s)", admin.ErrNotFound, code)
	case "account.ACCOUNT_EXISTS", "account.ALIAS_EXISTS", "account.DOMAIN_EXISTS", "account.COS_EXISTS",
		"account.DISTRIBUTION_LIST_EXISTS":
		return fmt.Errorf("%w (%s)", admin.ErrExists, code)
	case "account.INVALID_PASSWORD", "account.PASSWORD_RECENTLY_USED", "account.INVALID_ATTR_VALUE",
		"account.INVALID_ATTR_NAME", "account.TOO_MANY_ACCOUNTS", "account.DOMAIN_NOT_EMPTY", "service.INVALID_REQUEST",
		"account.NO_SUCH_RIGHT":
		return &admin.Invalid{Code: code, Reason: reason}
	}
	return &Fault{Code: code, Reason: reason}
}

// AdminStore implements admin.Directory over the administration API.
type AdminStore struct{ c *AdminClient }

// NewAdminStore returns a directory that queries Zimbra through this client.
func NewAdminStore(c *AdminClient) *AdminStore { return &AdminStore{c: c} }

func (s *AdminStore) call(ctx context.Context, name string, body map[string]any, out any) error {
	return s.c.Call(ctx, admin.Token(ctx), nsAdmin, name, body, out)
}

// --- Sign-in (service/admin/Auth.java) ---

type adminAuthAnswer struct {
	AuthToken json.RawMessage `json:"authToken"`
	TwoFactor json.RawMessage `json:"twoFactorAuthRequired"`
}

// Login checks the password. The token that comes with twoFactorAuthRequired opens no session.
func (s *AdminStore) Login(ctx context.Context, account, password string) (string, error) {
	var a adminAuthAnswer
	err := s.c.Call(ctx, "", nsAdmin, "Auth", map[string]any{
		"account": map[string]any{"by": "name", "_content": account}, "password": content{password}}, &a)
	if err != nil {
		return "", loginFault(err)
	}
	token := text(a.AuthToken)
	if token == "" {
		return "", errors.New("zimbra: AuthResponse without a token")
	}
	if text(a.TwoFactor) == "true" {
		return "", &admin.SecondFactor{Token: token}
	}
	return token, nil
}

// LoginCode ends a sign-in with the code. verifyAccount has the server check that the provisional
// token belongs to this account.
func (s *AdminStore) LoginCode(ctx context.Context, account, provisional, code string) (string, error) {
	var a adminAuthAnswer
	err := s.c.Call(ctx, "", nsAdmin, "Auth", map[string]any{
		"account":       map[string]any{"by": "name", "_content": account},
		"authToken":     map[string]any{"_content": provisional, "verifyAccount": true},
		"twoFactorCode": content{code}}, &a)
	if err != nil {
		var f *Fault
		if errors.As(err, &f) && f.Code == "account.AUTH_FAILED" {
			return "", admin.ErrCredentials // a wrong code, or a token that no longer serves
		}
		return "", loginFault(err)
	}
	token := text(a.AuthToken)
	if token == "" || text(a.TwoFactor) == "true" {
		return "", errors.New("zimbra: AuthResponse without a final token")
	}
	return token, nil
}

// loginFault: at sign-in, an expired session means nothing, a refusal means « not an admin
// account », and both are told to the person as wrong credentials.
func loginFault(err error) error {
	var f *Fault
	var r *admin.Refused
	switch {
	case errors.As(err, &f) && (f.Code == "account.AUTH_FAILED" || f.Code == "account.TWO_FACTOR_AUTH_FAILED"):
		return admin.ErrCredentials
	case errors.As(err, &f) && f.Code == "account.CHANGE_PASSWORD":
		return admin.ErrPasswordExpired
	case errors.As(err, &f) && f.Code == "account.TWO_FACTOR_SETUP_REQUIRED":
		return admin.ErrTwoFactorSetup
	case errors.As(err, &r):
		return admin.ErrCredentials
	}
	return err
}

// Logout invalidates the token on the server (EndSessionRequest with logoff). An already expired
// token is not an error.
func (s *AdminStore) Logout(ctx context.Context, token string) error {
	err := s.c.Call(ctx, token, nsAccount, "EndSession", map[string]any{"logoff": true}, nil)
	if errors.Is(err, admin.ErrSession) {
		return nil
	}
	return err
}

// Whoami asks the server who holds the token (GetInfoRequest). zimbraIsAdminAccount and
// zimbraIsDelegatedAdminAccount are « accountInfo » attributes: GetInfo returns them to the account
// itself, without any admin right, in its attrs section. zimbraPrefLocale is a preference: GetInfo
// returns it in its prefs section only, with the effective value (the account's, or its class's).
// zimbraIsSystemAccount is neither: a delegated admin may not be allowed to read it, and then System
// stays false. Such an account has no second factor anyway
// (AccountUtil.isTwoFactorAccount), so the console refuses it before getting here.
func (s *AdminStore) Whoami(ctx context.Context) (admin.Identity, error) {
	var info struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Attrs struct {
			Attrs map[string]json.RawMessage `json:"_attrs"`
		} `json:"attrs"`
		Prefs struct {
			Attrs map[string]json.RawMessage `json:"_attrs"`
		} `json:"prefs"`
	}
	if err := s.c.Call(ctx, admin.Token(ctx), nsAccount, "GetInfo", map[string]any{"sections": "attrs,prefs"}, &info); err != nil {
		return admin.Identity{}, err
	}
	if info.ID == "" || info.Name == "" {
		return admin.Identity{}, errors.New("zimbra: GetInfoResponse without an identity")
	}
	id := admin.Identity{ID: info.ID, Name: info.Name,
		Global:    strings.EqualFold(text(info.Attrs.Attrs["zimbraIsAdminAccount"]), "TRUE"),
		Delegated: strings.EqualFold(text(info.Attrs.Attrs["zimbraIsDelegatedAdminAccount"]), "TRUE"),
		Locale:    text(info.Prefs.Attrs["zimbraPrefLocale"])}
	var acc struct {
		Account one[adminObject] `json:"account"`
	}
	if err := s.call(ctx, "GetAccount", map[string]any{"account": map[string]any{"by": "id", "_content": info.ID},
		"attrs": "zimbraIsSystemAccount", "applyCos": false}, &acc); err == nil {
		// An attribute the administrator may not read comes back without an error, marked pd and without a value:
		// that is not « read, and false ».
		id.System = acc.Account.v.attrs().Bool("zimbraIsSystemAccount")
		id.SystemRead = !slices.Contains(acc.Account.v.denied(), "zimbraIsSystemAccount")
	}
	return id, nil
}

// ErrNotGlobalAdmin: the token is not the administration token of a global administrator.
var ErrNotGlobalAdmin = errors.New("zimbra: the token is not a global administrator's administration token")

// answeredNo tells an answer of the server that says no to the token (an expired session, a permission denied, any fault the
// server gave) from a failure to ask: the transport, the TLS, an answer that cannot be read. The first is a refusal of the token;
// the second says nothing of it.
func answeredNo(err error) bool {
	var refused *admin.Refused
	var invalid *admin.Invalid
	var fault *Fault
	return errors.Is(err, admin.ErrSession) || errors.Is(err, admin.ErrNotFound) || errors.As(err, &refused) ||
		errors.As(err, &invalid) || errors.As(err, &fault)
}

// ProveGlobalAdmin proves, with the token alone, that it is a global administrator's administration token, in two calls
// that must both succeed. First GetInfo, in the account namespace: the identity, and zimbraIsAdminAccount = TRUE (a
// delegated administrator has only zimbraIsDelegatedAdminAccount and is refused here). That call does not tell an
// administration token from a webmail session's, which GetInfo answers the same; so then GetAccount, in the
// administration namespace, on that identity: the webmail session of a global administrator is refused there, and the
// answer must confirm zimbraIsAdminAccount. A refusal of either, or an answer that does not confirm, is
// ErrNotGlobalAdmin; any fault the server gives is a refusal of the token, and only a failure to reach it (the transport, the TLS, an answer that
// cannot be read) is its own error, which the caller does not take for one.
func (s *AdminStore) ProveGlobalAdmin(ctx context.Context) (admin.Identity, error) {
	var info struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Attrs struct {
			Attrs map[string]json.RawMessage `json:"_attrs"`
		} `json:"attrs"`
	}
	if err := s.c.Call(ctx, admin.Token(ctx), nsAccount, "GetInfo", map[string]any{"sections": "attrs"}, &info); err != nil {
		if answeredNo(err) {
			return admin.Identity{}, ErrNotGlobalAdmin
		}
		return admin.Identity{}, err
	}
	if info.ID == "" || info.Name == "" {
		return admin.Identity{}, errors.New("zimbra: GetInfoResponse without an identity")
	}
	if !strings.EqualFold(text(info.Attrs.Attrs["zimbraIsAdminAccount"]), "TRUE") {
		return admin.Identity{}, ErrNotGlobalAdmin
	}
	var acc struct {
		Account one[adminObject] `json:"account"`
	}
	err := s.call(ctx, "GetAccount", map[string]any{"account": map[string]any{"by": "id", "_content": info.ID},
		"attrs": "zimbraIsAdminAccount", "applyCos": false}, &acc)
	switch {
	case err != nil && answeredNo(err):
		return admin.Identity{}, ErrNotGlobalAdmin
	case err != nil:
		return admin.Identity{}, err
	case !acc.Account.v.attrs().Bool("zimbraIsAdminAccount"):
		return admin.Identity{}, ErrNotGlobalAdmin
	}
	return admin.Identity{ID: info.ID, Name: info.Name, Global: true}, nil
}

// ErrNoSuchAccount: the administration port knows no account by that name, alias or identifier.
var ErrNoSuchAccount = errors.New("zimbra: no such account")

// AccountByKey reads an account with the token of the context, by one of its addresses (its name or an alias) or by its
// identifier: GetAccountRequest, which answers the account whichever address named it, with its identifier and its primary
// name. What the gateway's administration socket uses where the command line uses zmprov, which the service cannot run. No
// account is ErrNoSuchAccount; an answer that is not the account asked for is an error, never a guess.
func (s *AdminStore) AccountByKey(ctx context.Context, key string) (id, name string, err error) {
	by := "id" // a key without "@" is an identifier, as the command line reads it
	if strings.Contains(key, "@") {
		by = "name"
	}
	var acc struct {
		Account one[adminObject] `json:"account"`
	}
	err = s.call(ctx, "GetAccount", map[string]any{"account": map[string]any{"by": by, "_content": key},
		"attrs": "zimbraId", "applyCos": false}, &acc)
	switch {
	case errors.Is(err, admin.ErrNotFound):
		return "", "", ErrNoSuchAccount
	case err != nil:
		return "", "", err
	}
	a := acc.Account.v
	if a.ID == "" || a.Name == "" {
		return "", "", errors.New("zimbra: GetAccountResponse without an identity")
	}
	if by == "id" && a.ID != key {
		return "", "", fmt.Errorf("zimbra: GetAccountResponse gives the account %s", a.ID)
	}
	return a.ID, a.Name, nil
}

// --- Rights ---

// Rights asks the server what the signed-in administrator may do on a target
// (GetEffectiveRightsRequest, without a grantee: the authenticated account).
func (s *AdminStore) Rights(ctx context.Context, targetType, target string) (admin.Rights, error) {
	return s.effectiveRights(ctx, map[string]any{"target": grantTarget(targetType, target), "expandAllAttrs": "setAttrs"})
}

// EffectiveRightsOf asks the same for another administrator. The server checks checkRightUsr.
func (s *AdminStore) EffectiveRightsOf(ctx context.Context, account, targetType, target string) (admin.Rights, error) {
	return s.effectiveRights(ctx, map[string]any{"target": grantTarget(targetType, target), "expandAllAttrs": "setAttrs",
		"grantee": map[string]any{"type": admin.GranteeAccount, "by": "name", "_content": account}})
}

func (s *AdminStore) effectiveRights(ctx context.Context, body map[string]any) (admin.Rights, error) {
	var rep struct {
		Target one[struct {
			Right    []struct{ N string } `json:"right"`
			SetAttrs one[struct {
				All flag                 `json:"all"`
				A   []struct{ N string } `json:"a"`
			}] `json:"setAttrs"`
			GetAttrs one[struct {
				All flag                 `json:"all"`
				A   []struct{ N string } `json:"a"`
			}] `json:"getAttrs"`
		}] `json:"target"`
	}
	if err := s.call(ctx, "GetEffectiveRights", body, &rep); err != nil {
		return admin.Rights{}, err
	}
	r := admin.Rights{Known: true, Presets: map[string]bool{}, Set: map[string]bool{}, Get: map[string]bool{}}
	for _, x := range rep.Target.v.Right {
		r.Presets[x.N] = true
	}
	r.SetAll = bool(rep.Target.v.SetAttrs.v.All)
	for _, a := range rep.Target.v.SetAttrs.v.A {
		r.Set[a.N] = true
	}
	r.GetAll = bool(rep.Target.v.GetAttrs.v.All)
	for _, a := range rep.Target.v.GetAttrs.v.A {
		r.Get[a.N] = true
	}
	return r, nil
}

// Reach reads GetAllEffectiveRightsResponse: per target type, the rights on every target of the type
// (« all »), on those of some domains (« inDomains ») and on named entries (« entries »). A right on one
// server is enough for the menu: the page then lists what the server shows.
func (s *AdminStore) Reach(ctx context.Context) (admin.Reach, error) {
	type info struct {
		Right    []struct{ N string } `json:"right"`
		GetAttrs one[struct {
			All flag                 `json:"all"`
			A   []struct{ N string } `json:"a"`
		}] `json:"getAttrs"`
	}
	type part struct {
		Rights one[info] `json:"rights"`
	}
	var rep struct {
		Target []struct {
			Type      string    `json:"type"`
			All       one[info] `json:"all"`
			InDomains []part    `json:"inDomains"`
			Entries   []part    `json:"entries"`
		} `json:"target"`
	}
	if err := s.call(ctx, "GetAllEffectiveRights", map[string]any{}, &rep); err != nil {
		return admin.Reach{}, err
	}
	r := admin.Reach{Known: true}
	for _, t := range rep.Target {
		infos := []info{t.All.v}
		for _, p := range append(t.InDomains, t.Entries...) {
			infos = append(infos, p.Rights.v)
		}
		for _, in := range infos {
			switch t.Type {
			case admin.TargetServer:
				for _, x := range in.Right {
					switch x.N {
					case "listServer":
						r.ListServer = true
					case "getServiceStatus":
						r.ServiceStatus = true
					case "manageMailQueue":
						r.MailQueue = true
					}
				}
			case "config":
				if in.GetAttrs.v.All || len(in.GetAttrs.v.A) > 0 {
					r.ReadConfig = true
				}
			}
		}
	}
	return r, nil
}

// --- Grants (service/admin/GetGrants.java, GrantRight.java, RevokeRight.java) ---

// grantTarget is the target element: by name, except the global grant, which has no identity.
func grantTarget(targetType, target string) map[string]any {
	t := map[string]any{"type": targetType}
	if targetType != admin.TargetGlobal {
		t["by"] = "name"
		t["_content"] = target
	}
	return t
}

// Grants lists the grants on one target. The server checks viewGrants on it.
func (s *AdminStore) Grants(ctx context.Context, targetType, target string) ([]admin.Grant, error) {
	return s.grants(ctx, map[string]any{"target": grantTarget(targetType, target)})
}

// GranteeGrants lists the grants a grantee holds, whatever their target. With groups (all="1"),
// also those of the groups the grantee belongs to. The server checks viewGrants on each target.
func (s *AdminStore) GranteeGrants(ctx context.Context, granteeType, grantee string, groups bool) ([]admin.Grant, error) {
	all := "0"
	if groups {
		all = "1"
	}
	return s.grants(ctx, map[string]any{"grantee": map[string]any{"type": granteeType, "by": "name", "_content": grantee, "all": all}})
}

// grants reads the response of GetGrants: each grant names its own target.
func (s *AdminStore) grants(ctx context.Context, body map[string]any) ([]admin.Grant, error) {
	type entry struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	var rep struct {
		Grant []struct {
			Target  one[entry] `json:"target"`
			Grantee one[entry] `json:"grantee"`
			Right   one[struct {
				Deny        flag            `json:"deny"`
				CanDelegate flag            `json:"canDelegate"`
				SubDomain   flag            `json:"subDomain"`
				Content     json.RawMessage `json:"_content"`
			}] `json:"right"`
		} `json:"grant"`
	}
	if err := s.call(ctx, "GetGrants", body, &rep); err != nil {
		return nil, err
	}
	out := make([]admin.Grant, 0, len(rep.Grant))
	for _, g := range rep.Grant {
		target := g.Target.v.Name
		if g.Target.v.Type == admin.TargetGlobal {
			target = ""
		}
		grantee := g.Grantee.v.Name
		if grantee == "" && g.Grantee.v.Type == admin.GranteeEmail {
			grantee = g.Grantee.v.ID // an address has no name: the server gives it as the identifier
		}
		out = append(out, admin.Grant{TargetType: g.Target.v.Type, Target: target,
			GranteeType: g.Grantee.v.Type, Grantee: grantee, GranteeID: g.Grantee.v.ID,
			Right: text(g.Right.v.Content), Deny: bool(g.Right.v.Deny), CanDelegate: bool(g.Right.v.CanDelegate),
			SubDomain: bool(g.Right.v.SubDomain)})
	}
	// The response comes in no set order, from one reading to the next: sorted, two readings of the
	// same grants are the same list.
	admin.SortGrants(out)
	return out, nil
}

// grantBody is the request of GrantRight and RevokeRight. The modifiers go only when set: the
// server matches a grant to revoke with them.
func grantBody(g admin.Grant) map[string]any {
	right := map[string]any{"_content": g.Right}
	if g.Deny {
		right["deny"] = "1"
	}
	if g.CanDelegate {
		right["canDelegate"] = "1"
	}
	if g.SubDomain {
		right["subDomain"] = "1"
	}
	grantee := map[string]any{"type": g.GranteeType, "by": "name", "_content": g.Grantee}
	if g.GranteeType == admin.GranteeAll || g.GranteeType == admin.GranteePublic {
		// No name: the server takes its own fixed id for them (RightCommand.grantRight).
		grantee = map[string]any{"type": g.GranteeType}
	}
	return map[string]any{
		"target":  grantTarget(g.TargetType, g.Target),
		"grantee": grantee,
		"right":   right,
	}
}

// GrantRight grants a right. The server checks that the administrator may grant it, and, for an
// admin right, that the grantee is a delegated administrator or an admin group; a user right such
// as ownDistList, without canDelegate, goes to any account or group (RightCommand.validateGrant).
func (s *AdminStore) GrantRight(ctx context.Context, g admin.Grant) error {
	return s.call(ctx, "GrantRight", grantBody(g), nil)
}

// RevokeRight revokes a grant; account.NO_SUCH_GRANT when there is none.
func (s *AdminStore) RevokeRight(ctx context.Context, g admin.Grant) error {
	return s.call(ctx, "RevokeRight", grantBody(g), nil)
}

// RightCatalog reads GetAllRightsResponse (RightCommand.rightToXML): one element per right the
// server declares that can be granted on the target type, with its description in the language of
// the administrator's session when the server has one. Every administrator may ask.
func (s *AdminStore) RightCatalog(ctx context.Context, targetType string) ([]admin.RightInfo, error) {
	var rep struct {
		Right []struct {
			Name       string          `json:"name"`
			Type       string          `json:"type"`
			TargetType string          `json:"targetType"`
			Desc       json.RawMessage `json:"desc"`
		} `json:"right"`
	}
	if err := s.call(ctx, "GetAllRights", map[string]any{"targetType": targetType, "rightClass": "ADMIN"}, &rep); err != nil {
		return nil, err
	}
	out := make([]admin.RightInfo, 0, len(rep.Right))
	for _, r := range rep.Right {
		if r.Name == "" {
			continue
		}
		out = append(out, admin.RightInfo{Name: r.Name, Type: r.Type, TargetType: r.TargetType,
			Desc: strings.Join(strings.Fields(text(r.Desc)), " ")})
	}
	slices.SortFunc(out, func(a, b admin.RightInfo) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// --- Domains ---

func (s *AdminStore) Domains(ctx context.Context) ([]admin.Domain, error) {
	var rep struct {
		Domain []adminObject `json:"domain"`
	}
	if err := s.call(ctx, "GetAllDomains", nil, &rep); err != nil {
		return nil, err
	}
	out := make([]admin.Domain, 0, len(rep.Domain))
	for _, d := range rep.Domain {
		out = append(out, admin.Domain{ID: d.ID, Name: d.Name, Attrs: d.attrs()})
	}
	return out, nil
}

func (s *AdminStore) Domain(ctx context.Context, name string) (*admin.Domain, error) {
	return s.getDomain(ctx, "name", name)
}

// getDomain reads the domain with its own values only, without the global configuration.
func (s *AdminStore) getDomain(ctx context.Context, by, key string) (*admin.Domain, error) {
	var rep struct {
		Domain one[adminObject] `json:"domain"`
	}
	if err := s.call(ctx, "GetDomain", map[string]any{"domain": map[string]any{"by": by, "_content": key}, "applyConfig": false}, &rep); err != nil {
		return nil, err
	}
	return domainOf(rep.Domain.v)
}

func (s *AdminStore) CreateDomain(ctx context.Context, name string, attrs admin.Attrs) (*admin.Domain, error) {
	var rep struct {
		Domain one[adminObject] `json:"domain"`
	}
	if err := s.call(ctx, "CreateDomain", map[string]any{"name": name, "a": attrList(attrs)}, &rep); err != nil {
		return nil, err
	}
	return domainOf(rep.Domain.v)
}

// ModifyDomain sends the changes, then reads the domain again, by its id: ModifyDomainResponse
// carries the values of the global configuration as well (GetDomain.encodeDomain). The change has
// gone through: if this reading fails, the domain comes back with its id and name and no
// attributes, which the console reads as unknown, and without error.
func (s *AdminStore) ModifyDomain(ctx context.Context, id string, attrs admin.Attrs) (*admin.Domain, error) {
	var rep struct {
		Domain one[adminObject] `json:"domain"`
	}
	if err := s.call(ctx, "ModifyDomain", map[string]any{"id": id, "a": attrList(attrs)}, &rep); err != nil {
		return nil, err
	}
	d, err := domainOf(rep.Domain.v)
	if err != nil {
		return nil, err
	}
	if own, err := s.getDomain(ctx, "id", d.ID); err == nil {
		return own, nil
	}
	return &admin.Domain{ID: d.ID, Name: d.Name}, nil
}

func (s *AdminStore) DeleteDomain(ctx context.Context, id string) error {
	return s.call(ctx, "DeleteDomain", map[string]any{"id": id}, nil)
}

func domainOf(o adminObject) (*admin.Domain, error) {
	if o.ID == "" {
		return nil, errors.New("zimbra: domain without an identifier in the response")
	}
	return &admin.Domain{ID: o.ID, Name: o.Name, Attrs: o.attrs(), Denied: o.denied()}, nil
}

// --- Accounts ---

// accountListAttrs are what the list shows: asking only for them keeps the answer small.
const accountListAttrs = "displayName,zimbraAccountStatus,zimbraMailQuota,zimbraCOSId,zimbraIsAdminAccount," +
	"zimbraIsDelegatedAdminAccount,zimbraIsSystemAccount,zimbraLastLogonTimestamp"

// Accounts searches a domain (SearchDirectoryRequest), or, with no domain, the whole directory: only
// the entries the caller's token may list come back. The query is an LDAP filter in Zimbra's
// administration API: the text typed by the administrator is escaped, never pasted.
func (s *AdminStore) Accounts(ctx context.Context, domain, query string, offset, limit int) (admin.AccountPage, error) {
	return s.search(ctx, "accounts", domain, query, offset, limit)
}

// search is Accounts for the kinds of entry types says (SearchDirectory's own words): accounts, and calendar resources.
func (s *AdminStore) search(ctx context.Context, types, domain, query string, offset, limit int) (admin.AccountPage, error) {
	body := map[string]any{"types": types, "offset": offset, "limit": limit,
		"sortBy": "name", "sortAscending": true, "applyCos": false, "attrs": accountListAttrs}
	if domain != "" { // without a domain, the search covers every domain the caller may list
		body["domain"] = domain
	}
	if q := strings.TrimSpace(query); q != "" {
		body["query"] = nameFilter(q)
	}
	var rep struct {
		Account     []adminObject   `json:"account"`
		Resource    []adminObject   `json:"calresource"`
		More        flag            `json:"more"`
		SearchTotal json.RawMessage `json:"searchTotal"`
	}
	if err := s.call(ctx, "SearchDirectory", body, &rep); err != nil {
		return admin.AccountPage{}, err
	}
	p := admin.AccountPage{More: bool(rep.More)}
	p.Total, _ = strconv.Atoi(text(rep.SearchTotal))
	for _, a := range append(rep.Account, rep.Resource...) {
		p.Accounts = append(p.Accounts, admin.Account{ID: a.ID, Name: a.Name, Attrs: a.attrs()})
	}
	return p, nil
}

// nameFilter is the filter Classic builds for a search by name (ZaSearch.getSearchByNameQuery),
// with the address fields added.
func nameFilter(q string) string {
	e := ldapEscape(q)
	var b strings.Builder
	b.WriteString("(|")
	for _, a := range []string{"uid", "cn", "sn", "givenName", "displayName", "zimbraMailDeliveryAddress", "zimbraMailAlias"} {
		b.WriteString("(" + a + "=*" + e + "*)")
	}
	b.WriteString(")")
	return b.String()
}

// ldapEscape escapes a value for an LDAP filter (RFC 4515).
func ldapEscape(v string) string {
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		switch c := v[i]; c {
		case '\\', '*', '(', ')', 0:
			fmt.Fprintf(&b, "\\%02x", c)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func (s *AdminStore) Account(ctx context.Context, name string) (*admin.Account, error) {
	return s.getAccount(ctx, "name", name)
}

// getAccount reads the account with its own values only, without its class of service.
func (s *AdminStore) getAccount(ctx context.Context, by, key string) (*admin.Account, error) {
	var rep struct {
		Account one[adminObject] `json:"account"`
	}
	if err := s.call(ctx, "GetAccount", map[string]any{"account": map[string]any{"by": by, "_content": key}, "applyCos": false}, &rep); err != nil {
		return nil, err
	}
	return accountOf(rep.Account.v)
}

// ownAccount reads again, by its id, the account a change has returned. The answers to
// CreateAccount and ModifyAccount carry the values of its class of service as well
// (ToXML.encodeAccount): an attribute given back to the class would read there as still set. The
// change has gone through: if this reading fails, the account comes back with its id and name and
// no attributes, which the console reads as unknown, and without error.
func (s *AdminStore) ownAccount(ctx context.Context, o adminObject) (*admin.Account, error) {
	a, err := accountOf(o)
	if err != nil {
		return nil, err
	}
	if own, err := s.getAccount(ctx, "id", a.ID); err == nil {
		return own, nil
	}
	return &admin.Account{ID: a.ID, Name: a.Name}, nil
}

func (s *AdminStore) CreateAccount(ctx context.Context, name, password string, attrs admin.Attrs) (*admin.Account, error) {
	body := map[string]any{"name": name, "a": attrList(attrs)}
	if password != "" {
		body["password"] = content{password}
	}
	var rep struct {
		Account one[adminObject] `json:"account"`
	}
	if err := s.call(ctx, "CreateAccount", body, &rep); err != nil {
		return nil, err
	}
	return s.ownAccount(ctx, rep.Account.v)
}

func (s *AdminStore) ModifyAccount(ctx context.Context, id string, attrs admin.Attrs) (*admin.Account, error) {
	var rep struct {
		Account one[adminObject] `json:"account"`
	}
	if err := s.call(ctx, "ModifyAccount", map[string]any{"id": id, "a": attrList(attrs)}, &rep); err != nil {
		return nil, err
	}
	return s.ownAccount(ctx, rep.Account.v)
}

// SetPassword sets a password (SetPasswordRequest). The server applies the password policy of
// the account's class of service and answers with an error when it fails.
func (s *AdminStore) SetPassword(ctx context.Context, id, password string) error {
	return s.call(ctx, "SetPassword", map[string]any{"id": id, "newPassword": content{password}}, nil)
}

func (s *AdminStore) AddAlias(ctx context.Context, id, alias string) error {
	return s.call(ctx, "AddAccountAlias", map[string]any{"id": id, "alias": alias}, nil)
}

// RemoveAlias removes an alias of an account; with no id, an alias whose target is gone
// (RemoveAccountAlias.java removes it all the same).
func (s *AdminStore) RemoveAlias(ctx context.Context, id, alias string) error {
	body := map[string]any{"alias": alias}
	if id != "" {
		body["id"] = id
	}
	return s.call(ctx, "RemoveAccountAlias", body, nil)
}

func (s *AdminStore) DeleteAccount(ctx context.Context, id string) error {
	return s.call(ctx, "DeleteAccount", map[string]any{"id": id}, nil)
}

// ClearTwoFactorAuth: the request takes the account as an element, by id, as GetAccount does; no
// lazyDelete, which only a class of service reads.
func (s *AdminStore) ClearTwoFactorAuth(ctx context.Context, id string) error {
	return s.call(ctx, "ClearTwoFactorAuthData", map[string]any{"account": map[string]any{"by": "id", "_content": id}}, nil)
}

func (s *AdminStore) RenameAccount(ctx context.Context, id, newName string) (*admin.Account, error) {
	var rep struct {
		Account one[adminObject] `json:"account"`
	}
	if err := s.call(ctx, "RenameAccount", map[string]any{"id": id, "newName": newName}, &rep); err != nil {
		return nil, err
	}
	return accountOf(rep.Account.v)
}

// domainEntryAttrs: what the summary of a domain to empty says of each entry.
const domainEntryAttrs = "zimbraIsSystemAccount,zimbraIsAdminAccount,zimbraIsDelegatedAdminAccount,zimbraMailHost," +
	"zimbraMailAlias,zimbraAliasTargetId"

// DomainEntries lists every entry of a domain in one search: maxResults bounds what the server
// gathers, and it refuses beyond (account.TOO_MANY_SEARCH_RESULTS).
func (s *AdminStore) DomainEntries(ctx context.Context, domain string, limit int) ([]admin.Entry, error) {
	body := map[string]any{"domain": domain, "types": "accounts,resources,distributionlists,dynamicgroups,aliases",
		"maxResults": limit, "limit": limit, "offset": 0, "sortBy": "name", "sortAscending": true, "applyCos": false,
		"attrs": domainEntryAttrs}
	var rep struct {
		Account  []adminObject `json:"account"`
		Resource []adminObject `json:"calresource"`
		Group    []adminObject `json:"dl"`
		Alias    []struct {
			adminObject
			TargetName string `json:"targetName"`
			TargetType string `json:"type"`
		} `json:"alias"`
		More flag `json:"more"`
	}
	if err := s.call(ctx, "SearchDirectory", body, &rep); err != nil {
		if f := (*Fault)(nil); errors.As(err, &f) && f.Code == "account.TOO_MANY_SEARCH_RESULTS" {
			return nil, admin.ErrTooMany
		}
		return nil, err
	}
	if rep.More {
		return nil, admin.ErrTooMany
	}
	var out []admin.Entry
	for _, l := range []struct {
		kind string
		objs []adminObject
	}{{admin.EntryAccount, rep.Account}, {admin.EntryResource, rep.Resource}, {admin.EntryGroup, rep.Group}} {
		for _, o := range l.objs {
			out = append(out, admin.Entry{Kind: l.kind, ID: o.ID, Name: o.Name, Attrs: o.attrs()})
		}
	}
	for _, o := range rep.Alias {
		a := o.attrs()
		out = append(out, admin.Entry{Kind: admin.EntryAlias, ID: o.ID, Name: o.Name, Attrs: a,
			TargetName: o.TargetName, TargetType: o.TargetType, TargetID: a.Get("zimbraAliasTargetId")})
	}
	return out, nil
}

func (s *AdminStore) DeleteResource(ctx context.Context, id string) error {
	return s.call(ctx, "DeleteCalendarResource", map[string]any{"id": id}, nil)
}

func (s *AdminStore) DeleteGroup(ctx context.Context, id string) error {
	return s.call(ctx, "DeleteDistributionList", map[string]any{"id": id}, nil)
}

func (s *AdminStore) RemoveGroupAlias(ctx context.Context, id, alias string) error {
	return s.call(ctx, "RemoveDistributionListAlias", map[string]any{"id": id, "alias": alias}, nil)
}

func accountOf(o adminObject) (*admin.Account, error) {
	if o.ID == "" {
		return nil, errors.New("zimbra: account without an identifier in the response")
	}
	return &admin.Account{ID: o.ID, Name: o.Name, Attrs: o.attrs()}, nil
}

// --- Classes of service ---

func (s *AdminStore) AllCOS(ctx context.Context) ([]admin.COS, error) {
	var rep struct {
		COS []adminObject `json:"cos"`
	}
	if err := s.call(ctx, "GetAllCos", nil, &rep); err != nil {
		return nil, err
	}
	out := make([]admin.COS, 0, len(rep.COS))
	for _, c := range rep.COS {
		out = append(out, admin.COS{ID: c.ID, Name: c.Name, Attrs: c.attrs()})
	}
	return out, nil
}

func (s *AdminStore) COS(ctx context.Context, name string) (*admin.COS, error) {
	var rep struct {
		COS one[adminObject] `json:"cos"`
	}
	if err := s.call(ctx, "GetCos", map[string]any{"cos": map[string]any{"by": "name", "_content": name}}, &rep); err != nil {
		return nil, err
	}
	return cosOf(rep.COS.v)
}

// ModifyCOS: ModifyCos reads its id as an element (ModifyCos.java: request.getElement(E_ID).getText()),
// where ModifyAccount, ModifyDomain and ModifyServer read an attribute; in JSON, an attribute is not
// taken for an element, and the request fails with « missing required element: id ».
func (s *AdminStore) ModifyCOS(ctx context.Context, id string, attrs admin.Attrs) (*admin.COS, error) {
	var rep struct {
		COS one[adminObject] `json:"cos"`
	}
	if err := s.call(ctx, "ModifyCos", map[string]any{"id": content{id}, "a": attrList(attrs)}, &rep); err != nil {
		return nil, err
	}
	return cosOf(rep.COS.v)
}

// CopyCOS creates a class of service from another (CopyCosRequest: name, then the source). The name
// is an element, as ModifyCos's id is (CopyCos.java: request.getElement(E_NAME).getText()).
func (s *AdminStore) CopyCOS(ctx context.Context, source, name string) (*admin.COS, error) {
	var rep struct {
		COS one[adminObject] `json:"cos"`
	}
	if err := s.call(ctx, "CopyCos", map[string]any{"name": content{name}, "cos": map[string]any{"by": "name", "_content": source}}, &rep); err != nil {
		return nil, err
	}
	return cosOf(rep.COS.v)
}

// RenameCOS: RenameCosRequest takes its id and its new name as elements, as ModifyCos does.
func (s *AdminStore) RenameCOS(ctx context.Context, id, newName string) (*admin.COS, error) {
	var rep struct {
		COS one[adminObject] `json:"cos"`
	}
	if err := s.call(ctx, "RenameCos", map[string]any{"id": content{id}, "newName": content{newName}}, &rep); err != nil {
		return nil, err
	}
	return cosOf(rep.COS.v)
}

// DeleteCOS: DeleteCosRequest takes its id as an element.
func (s *AdminStore) DeleteCOS(ctx context.Context, id string) error {
	return s.call(ctx, "DeleteCos", map[string]any{"id": content{id}}, nil)
}

// COSHolders counts the accounts and resources whose zimbraCOSId is the class (SearchDirectory, the
// id escaped for the filter, limit+1 entries to know there are more), and reads the domains: the
// default class for internal and external users, and zimbraDomainCOSMaxAccounts, whose values are
// "<class id>:<count>".
func (s *AdminStore) COSHolders(ctx context.Context, id string, limit int) (admin.COSHolders, error) {
	body := map[string]any{"types": "accounts,resources", "offset": 0, "limit": limit + 1, "applyCos": false,
		"query": "(zimbraCOSId=" + ldapEscape(id) + ")", "attrs": "zimbraCOSId"}
	var rep struct {
		Account  []adminObject `json:"account"`
		Resource []adminObject `json:"calresource"`
		More     flag          `json:"more"`
	}
	if err := s.call(ctx, "SearchDirectory", body, &rep); err != nil {
		return admin.COSHolders{}, err
	}
	h := admin.COSHolders{Accounts: len(rep.Account) + len(rep.Resource)}
	if h.Accounts > limit || bool(rep.More) {
		h.More, h.Accounts = true, min(h.Accounts, limit)
	}
	domains, err := s.Domains(ctx)
	if err != nil {
		return admin.COSHolders{}, err
	}
	for _, d := range domains {
		held := d.Attrs.Get("zimbraDomainDefaultCOSId") == id || d.Attrs.Get("zimbraDomainDefaultExternalUserCOSId") == id
		for _, q := range d.Attrs.All("zimbraDomainCOSMaxAccounts") {
			if strings.HasPrefix(q, id+":") {
				held = true
			}
		}
		if held {
			h.Domains = append(h.Domains, d.Name)
		}
	}
	slices.Sort(h.Domains)
	return h, nil
}

func cosOf(o adminObject) (*admin.COS, error) {
	if o.ID == "" {
		return nil, errors.New("zimbra: class of service without an identifier in the response")
	}
	return &admin.COS{ID: o.ID, Name: o.Name, Attrs: o.attrs()}, nil
}

// --- JSON shapes ---

// adminObject is a domain, an account or a COS as the administration API returns it: name, id,
// and attributes as a list of {n, _content}, one entry per value.
type adminObject struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	A    []struct {
		N       string          `json:"n"`
		Content json.RawMessage `json:"_content"`
		PD      flag            `json:"pd"`
	} `json:"a"`
}

// secretAttrs: the attributes that sign, decrypt or authenticate (zimbra-attrs.xml): the key that signs
// every token, the private keys of the certificate authority and of the certificates, the
// preauthentication key, bind passwords, recovery codes, and the DKIM key of a domain. The console never needs them: they are
// dropped as they are read, never kept, shown nor written.
var secretAttrs = map[string]bool{}

func init() {
	for _, n := range []string{"zimbraAuthTokenKey", "zimbraSslCaKey", "zimbraCertAuthorityKeySelfSigned", "zimbraSSLPrivateKey",
		"zimbraPreAuthKey", "zimbraTwoFactorAuthTrustedDeviceTokenKey", "zimbraDocumentEditingJwtSecret", "zimbraChatJwtSecret",
		"zimbraExternalAccountProvisioningKey", "zimbraXMPPServerDialbackKey", "zimbraGCMAuthorizationKey",
		"zimbraAPNSCertificatePassword", "zimbraMobileConfigSigningKey", "zimbraCommunityAPIClientSecret",
		"zimbraGalLdapBindPassword", "zimbraAuthLdapSearchBindPassword", "zimbraGalSyncLdapBindPassword",
		"zimbraSMIMELdapBindPassword", "zimbraAutoProvLdapAdminBindPassword", "zimbraShareNotificationMtaAuthPassword",
		"zimbraDataSourceSmtpAuthPassword", "zimbraResetPasswordRecoveryCode", "zimbraPasswordHistory", "zimbraAuthTokens",
		"DKIMKey"} {
		secretAttrs[strings.ToLower(n)] = true
	}
}

// attrs reads the attributes. One the administrator may not read comes with pd and no value
// (ToXML.encodeAttr): it is left out, not read as empty; denied names it. A secret is left out too.
func (o adminObject) attrs() admin.Attrs {
	a := admin.Attrs{}
	for _, x := range o.A {
		if bool(x.PD) || secretAttrs[strings.ToLower(x.N)] {
			continue
		}
		a[x.N] = append(a[x.N], text(x.Content))
	}
	return a
}

// denied names the attributes the server did not show.
func (o adminObject) denied() []string {
	var out []string
	for _, x := range o.A {
		if bool(x.PD) && !slices.Contains(out, x.N) {
			out = append(out, x.N)
		}
	}
	return out
}

// attrList writes attributes in the request form. An empty value unsets the attribute.
func attrList(a admin.Attrs) []map[string]string {
	out := []map[string]string{}
	for n, vs := range a {
		if len(vs) == 0 {
			vs = []string{""}
		}
		for _, v := range vs {
			out = append(out, map[string]string{"n": n, "_content": v})
		}
	}
	return out
}

// one accepts an element written either as an object or as a list of one: Zimbra's JSON uses
// one or the other depending on how the handler added it.
type one[T any] struct{ v T }

func (o *one[T]) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '[' {
		var l []T
		if err := json.Unmarshal(b, &l); err != nil {
			return err
		}
		if len(l) > 0 {
			o.v = l[0]
		}
		return nil
	}
	return json.Unmarshal(b, &o.v)
}

// text reads a value written as a string, a number, a boolean, {"_content": …}, or a list of these.
func text(b json.RawMessage) string {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" {
		return ""
	}
	switch b[0] {
	case '"':
		var s string
		_ = json.Unmarshal(b, &s)
		return s
	case '{':
		var c struct {
			Content json.RawMessage `json:"_content"`
		}
		_ = json.Unmarshal(b, &c)
		return text(c.Content)
	case '[':
		var l []json.RawMessage
		_ = json.Unmarshal(b, &l)
		if len(l) > 0 {
			return text(l[0])
		}
		return ""
	}
	return string(b)
}
