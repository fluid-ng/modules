// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// What the contract test needs from this package. It lives in package web_test: it runs the
// gateway's handler, whose package imports this one through the model's text.

// GatewayCopies are the names copied from the gateway, under the names the gateway gives them.
var GatewayCopies = map[string]string{
	"PathGrants": gatewayPathGrants, "PathRevoke": gatewayPathRevoke, "CodeSessionRefused": gatewaySessionRefused,
	"StateLive": grantLive, "StateExpired": grantExpired, "StateDead": grantDead,
	"DeadRefused": deadRefused, "DeadOtherAccount": deadOtherAccount, "DeadBeforeActivation": deadBeforeActivation,
	"AppPasswordPrefix": mcpPrefix, "PathCreate": gatewayPathCreate,
	"CodeInvalid": refusedInvalid, "CodeUnavailable": refusedUnavailable, "CodeBusy": refusedBusy,
	"CodeCodeRefused": refusedCode, "CodeProvisionalExpired": refusedProvisionalExpired,
	"CodePasswordExpired": refusedPasswordExpired, "CodeDoorClosed": refusedDoorClosed, "CodeNameTaken": refusedNameTaken,
	"CodeFolderNotFound": refusedFolderNotFound, "CodeFolderOutside": refusedFolderOutside,
	"CodePerimeterEmpty": refusedPerimeterEmpty, "CodeLabelNotFound": refusedLabelNotFound,
	"CodeLabelUnsearchable": refusedLabelUnsearchable, "CodeTooManyAppPasswords": refusedTooManyAppPasswords,
	"ScopeSearch": scopeSearch, "ScopeRead": scopeRead,
	"PathRenew": gatewayPathRenew, "CodeGrantNotFound": refusedGrantNotFound, "CodeNotLive": refusedNotLive,
	"PathLink": gatewayPathLink, "CodeLinkNotFound": refusedLinkNotFound, "PathActivation": gatewayPathActivation,
}

// GatewayBounds are the bounds of a creation copied from the gateway.
var GatewayBounds = map[string]int{"MaxName": grantMaxName, "MaxDays": grantMaxDays, "Days": grantDays,
	"MaxWindow": grantMaxWindow, "MaxAsked": gatewayMaxAsked, "MaxCode": gatewayMaxCode, "MaxLink": gatewayMaxLink}

// ConnectMessage is what the page says of a refusal of a creation, by the gateway's code.
func ConnectMessage(code string) string {
	switch code {
	case refusedDoorClosed:
		return french.T(connectDoorClosed)
	case refusedCode:
		return french.T(wrongCode)
	}
	return french.T(connectRefusals[code])
}

// RenewMessage is what the page says of a refusal of a renewal, by the gateway's code.
func RenewMessage(code string) string {
	switch {
	case code == refusedCode:
		return french.T(wrongCode)
	case renewAgain[code] != "":
		return french.T(renewAgain[code])
	case renewEnded[code] != "":
		return french.T(renewEnded[code])
	}
	return french.T(renewFailed)
}

// ConnectPartial is what the page says of a creation the gateway says failed.
func ConnectPartial(name string) string { return connectPartial(french, name) }

// GatewayReasons are the reasons a revocation may give.
var GatewayReasons = []string{reasonRequested, reasonAppPasswordGone, reasonExpired, reasonDead}

// LeftoverGrace is the grace of the gateway's application passwords that no grant holds.
const LeftoverGrace = leftoverGrace

// GatewaySession is the Zimbra session of the account c@exemple.fr that the webmail presents.
const GatewaySession = gwSession

// ContractServer is the webmail on the account c@exemple.fr, with the second factor, at now, the
// gateway behind socket.
type ContractServer struct {
	h  http.Handler
	st *withSession
}

func NewContractServer(t *testing.T, socket string, now time.Time, apps []mail.AppPassword) *ContractServer {
	t.Helper()
	st := &withSession{Store: demo.New(now)}
	if err := st.Store.WriteTimezone(context.Background(), "UTC"); err != nil {
		t.Fatal(err)
	}
	st.security.state = mail.TwoFactor{Available: true, Enabled: true, AppPasswords: true}
	st.security.apps = apps
	s, err := New(st, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return now }
	s.UseGateway(socket)
	return &ContractServer{h: s.Handler(), st: st}
}

// Get reads a page of the account.
func (c *ContractServer) Get(t *testing.T, target string) (*http.Response, string) {
	t.Helper()
	return submit(t, c.h, http.MethodGet, target, sessionCookies(), nil, nil)
}

// GetWith reads a page of the account with these headers.
func (c *ContractServer) GetWith(t *testing.T, target string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	return submit(t, c.h, http.MethodGet, target, sessionCookies(), nil, headers)
}

// Post sends a form of the account, with its CSRF token; fromPage: as htmx does.
func (c *ContractServer) Post(t *testing.T, target string, form url.Values, fromPage bool) (*http.Response, string) {
	t.Helper()
	form.Set("csrf", tokenCSRFTest)
	var headers map[string]string
	if fromPage {
		headers = map[string]string{"HX-Request": "true"}
	}
	return submit(t, c.h, http.MethodPost, target, sessionCookies(), form, headers)
}

// hiddenField is a hidden field of a page, as the templates write it.
var hiddenField = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)

// Connect connects an application as a browser does: the form with the password, then the hidden
// fields of the page of the code with the code, and the provisional token of the first answer. It
// answers the second answer.
func (c *ContractServer) Connect(t *testing.T, form url.Values, password, code string) (*http.Response, string) {
	t.Helper()
	first := url.Values{}
	for k, v := range form {
		first[k] = slices.Clone(v)
	}
	return c.twoSteps(t, "/ng/reglages/securite/applications-connectees/nouvelle", "/ng/reglages/securite/applications-connectees/code",
		first, password, code)
}

// Renew renews the grant id for days, as a browser does, in the same two steps.
func (c *ContractServer) Renew(t *testing.T, id, days, password, code string) (*http.Response, string) {
	t.Helper()
	return c.twoSteps(t, "/ng/reglages/securite/applications-connectees/renouveler",
		"/ng/reglages/securite/applications-connectees/renouveler/code", url.Values{"id": {id}, "jours": {days}}, password, code)
}

// twoSteps sends the form with the password to the first path, then the hidden fields of the page
// of the code with the code to the second, and the provisional token of the first answer.
func (c *ContractServer) twoSteps(t *testing.T, firstPath, secondPath string, first url.Values, password, code string) (*http.Response, string) {
	t.Helper()
	first.Set("csrf", tokenCSRFTest)
	first.Set("motdepasse", password)
	res, body := submit(t, c.h, http.MethodPost, firstPath, sessionCookies(), first, nil)
	early := cookieNamed(res, cookieGrantSecond)
	if res.StatusCode != http.StatusOK || early == nil {
		t.Fatalf("password: %d", res.StatusCode)
	}
	second := url.Values{}
	for _, m := range hiddenField.FindAllStringSubmatch(body, -1) {
		second.Add(m[1], html.UnescapeString(m[2]))
	}
	second.Set("code", code)
	cookies := sessionCookies()
	cookies[cookieGrantSecond] = early.Value
	return submit(t, c.h, http.MethodPost, secondPath, cookies, second, nil)
}

// RevokedApps are the application passwords revoked in the account, in order.
func (c *ContractServer) RevokedApps() []string {
	c.st.mu.Lock()
	defer c.st.mu.Unlock()
	return slices.Clone(c.st.security.revokedApps)
}
