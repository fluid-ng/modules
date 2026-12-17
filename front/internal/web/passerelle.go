// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/fluid-ng/modules/front/internal/httpsec"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The applications connected to the mailbox: fluid-ng-gateway holds the grants that let an
// application read the user's mail, and answers the webmail on a local socket, front.sock, for the
// user whose Zimbra session the webmail presents. Each request is a POST of one JSON object, which
// the gateway reads strictly; each answer is a JSON object, a refusal being {"error": code}.
//
// What travels on that socket is copied here rather than imported: the webmail does not build the
// gateway. A test (passerelle_contrat_test.go) puts these copies in front of the gateway's handler.

// The gateway's requests.
const (
	gatewayPathGrants = "/v1/grants"        // the door for the session's account, and its grants
	gatewayPathRevoke = "/v1/grants/revoke" // removes one grant of the session's account
	gatewayPathCreate = "/v1/grants/create" // a new grant for the session's account, with the user's code
	gatewayPathRenew  = "/v1/grants/renew"  // a later end for a live grant of the session's account, with the user's code
	gatewayPathLink   = "/v1/links/open"    // the message of a link of the tools, in the session's account
	// gatewayPathActivation activates MCP for the session's account, or deactivates it.
	gatewayPathActivation = "/v1/activation"
)

// gatewaySessionRefused is the refusal of a session mailboxd no longer accepts.
const gatewaySessionRefused = "session_refused"

// The refusals of a creation or a renewal, as the gateway names them.
const (
	refusedInvalid             = "invalid"
	refusedUnavailable         = "unavailable"
	refusedBusy                = "busy"                // another act runs for the account, or a « MCP — <name> » just made may be one
	refusedCode                = "code_refused"        // mailboxd refused the code
	refusedProvisionalExpired  = "provisional_expired" // the password again
	refusedPasswordExpired     = "password_expired"
	refusedPasswordRefused     = "password_refused" // the password sent with the request was refused
	refusedNoSecondFactor      = "no_second_factor" // the account has none, and this gateway asks for one
	refusedCodeNeeded          = "code_needed"      // the account has a second factor, and the request carried no code
	refusedTwoFactorSetup      = "two_factor_setup" // the account must set up its second factor first
	refusedDoorClosed          = "door_closed"
	refusedNameTaken           = "name_taken"
	refusedFolderNotFound      = "folder_not_found"
	refusedFolderOutside       = "folder_outside" // trash, junk, a share, a folder without mail
	refusedPerimeterEmpty      = "perimeter_empty"
	refusedOverCeiling         = "lifetime_over_ceiling" // the end goes past the longest duration the domain allows
	refusedLabelNotFound       = "label_not_found"
	refusedLabelUnsearchable   = "label_unsearchable"
	refusedTooManyAppPasswords = "too_many_app_passwords"
	refusedGrantNotFound       = "grant_not_found" // the account has no grant of that identifier
	refusedNotLive             = "not_live"        // the grant is dead or past its end
	refusedLinkNotFound        = "link_not_found"  // the identifier opens no message of the session's account
)

// The scopes a grant may hold.
const (
	scopeSearch = "mail.search" // search; headers only
	scopeRead   = "mail.read"   // read a message, as plain text
)

// The bounds of a grant, as the gateway checks them.
const (
	grantMaxName    = 64      // characters
	grantMaxDays    = 365     // its lifetime
	grantDays       = 90      // the lifetime proposed
	grantMaxWindow  = 36500   // days, a sliding window
	gatewayMaxAsked = 8 << 10 // bytes, a request
	gatewayMaxCode  = 32      // bytes, a code of the second factor
	gatewayMaxLink  = 384     // bytes, the identifier of a link, its prefix included
)

// The states of a grant, and why a dead one is.
const (
	grantLive    = "live"
	grantExpired = "expired" // past its end
	grantDead    = "dead"    // it never serves again

	deadRefused          = "refused"           // the authentication port refused the application password or its account
	deadOtherAccount     = "other_account"     // the application password opened another account
	deadBeforeActivation = "before_activation" // out of the account's current activation of MCP
)

// The reasons a revocation gives, which the gateway writes in its audit log.
const (
	reasonRequested       = "requested"         // the user asked
	reasonAppPasswordGone = "app_password_gone" // the grant's application password is no longer in the account
	reasonExpired         = "expired"
	reasonDead            = "dead"
)

// mcpPrefix starts the name of every application password the gateway creates in an account.
const mcpPrefix = "MCP — "

// leftoverGrace spares an application password of the gateway's that no grant holds, for that long
// after its creation: the gateway writes the grant just after the password, and a creation may be
// between the two. The gateway's own cleanup waits as long.
const leftoverGrace = 10 * time.Minute

const (
	maxGatewayAnswer = 1 << 20
	maxGatewayCode   = 64 // what the log keeps of a refusal's code
)

// gatewayTimeout bounds a request, above the gateway's own bound on mailboxd (15 s). A variable for
// the tests only.
var gatewayTimeout = 30 * time.Second

// gatewayCommon is what every request carries: the user's current Zimbra session, and the
// browser's address, which the gateway passes on to mailboxd. The session is never written here.
type gatewayCommon struct {
	Session string `json:"session"`
	Client  string `json:"client"`
}

type gatewayRevokeRequest struct {
	gatewayCommon
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// gatewayCreateRequest is a new grant, as the user asked for it: the provisional token Zimbra gave
// for the user's password, the code the user typed, and the form. The folders are paths, the label
// a name: the gateway turns them into identifiers. None of it is ever written here.
type gatewayCreateRequest struct {
	gatewayCommon
	Early string `json:"early"`
	// Password is what an account without a second factor sends in place of Early: the gateway makes
	// the whole login itself. Never both; never written here.
	Password    string   `json:"password,omitempty"`
	Code        string   `json:"code"`
	Name        string   `json:"name"`
	Scopes      []string `json:"scopes"`
	Folders     []string `json:"folders"`
	Exclude     []string `json:"exclude"`
	Label       string   `json:"label"`
	Since       string   `json:"since"`        // YYYY-MM-DD; "": none
	WindowDays  int      `json:"window_days"`  // 0: none
	Days        int      `json:"days"`         // 1 to grantMaxDays
	AllowedFrom string   `json:"allowed_from"` // "": anywhere
}

// gatewayCreated is the grant written, and its token, which the gateway hands over once.
type gatewayCreated struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	AppPassword string    `json:"app_password"`
	Credential  string    `json:"credential"`
	Expires     time.Time `json:"expires"`
	Token       string    `json:"token"`
}

// gatewayRenewRequest moves the end of a grant to days from now, with the provisional token and the
// code, as for a creation. Nothing else of the grant changes, its token included. None of it is
// ever written here.
type gatewayRenewRequest struct {
	gatewayCommon
	Early    string `json:"early"`
	Password string `json:"password,omitempty"` // as for a creation
	Code     string `json:"code"`
	ID       string `json:"id"`
	Days     int    `json:"days"` // 1 to grantMaxDays
}

// gatewayRenewed is the grant renewed, and its new end.
type gatewayRenewed struct {
	ID      string    `json:"id"`
	Expires time.Time `json:"expires"`
}

type gatewayLinkRequest struct {
	gatewayCommon
	ID string `json:"id"`
}

// gatewayLinked is the identifier, in the session's account, of the message a link names.
type gatewayLinked struct {
	Message string `json:"message"`
}

// gatewayGrant is a grant as the gateway lists it.
type gatewayGrant struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	AppPassword string     `json:"app_password"` // the name of its credential in the account, whichever the kind
	Credential  string     `json:"credential"`   // credentialMCP or credentialAppPassword
	Created     time.Time  `json:"created"`
	Expires     time.Time  `json:"expires"`
	LastUsed    *time.Time `json:"last_used,omitempty"`
	LastFrom    string     `json:"last_from,omitempty"`
	State       string     `json:"state"`
	Dead        string     `json:"dead,omitempty"`
}

// gatewayGrants is the door and the grants of the session's account. Complete false: a grant may
// be missing, and nothing may be judged from what the list does not hold. Allowed: the account may
// activate MCP, its domain open and the administrator not having closed it; Active: its user has
// activated it. The door is open when both hold.
type gatewayGrants struct {
	Door     bool           `json:"door"`
	Allowed  bool           `json:"allowed"`
	Active   bool           `json:"active"`
	MaxDays  int            `json:"max_days"` // the longest grant the domain allows, in days; 0: not told
	Complete bool           `json:"complete"`
	Grants   []gatewayGrant `json:"grants"`
	// Credential is the kind the new grants hold: credentialMCP asks no second factor, anything else
	// (a gateway of an earlier format says nothing) asks the class of service's.
	Credential string `json:"credential"`
}

// gatewayActivationRequest activates MCP for the session's account (true), or deactivates it.
type gatewayActivationRequest struct {
	gatewayCommon
	Active bool `json:"active"`
}

// gatewayActivation is MCP as the request left it for the account. A deactivation revokes every
// grant of the account, and names their application passwords, which the webmail revokes in the
// account: the gateway has no right over the account.
type gatewayActivation struct {
	Active       bool     `json:"active"`
	AppPasswords []string `json:"app_passwords"`
	Secrets      []string `json:"secrets"` // the names of the MCP secrets, revoked by their own request
}

// gatewayRevoked says whether the grant was removed, and the name of its application password,
// which the webmail revokes in the account: the gateway has no right over the account.
type gatewayRevoked struct {
	Removed     bool   `json:"removed"`
	AppPassword string `json:"app_password"` // the name of its credential, whichever the kind
	Credential  string `json:"credential"`   // credentialMCP or credentialAppPassword
}

// The two kinds of credential the gateway names.
const (
	credentialMCP         = "mcp"
	credentialAppPassword = "app_password"
)

// errGateway is a gateway that did not give a usable answer: not reached, a refusal, an answer
// that cannot be read.
var errGateway = errors.New("gateway: no usable answer")

// errGatewayTooLarge is a request above what the gateway reads: it is not sent.
var errGatewayTooLarge = fmt.Errorf("%w: request too large", errGateway)

// gatewayRefusal is an answer of the gateway that refuses, with its code, cut to maxGatewayCode.
// appPasswords: a deactivation stopped half way names those of the grants it revoked before the
// stop, the only refusal that carries more than its code.
type gatewayRefusal struct {
	path         string
	status       int
	code         string
	appPasswords []string
	secrets      []string // as appPasswords, the MCP secrets
}

func (e *gatewayRefusal) Error() string {
	return fmt.Sprintf("%v: %s %d %q", errGateway, e.path, e.status, e.code)
}

func (e *gatewayRefusal) Unwrap() error { return errGateway }

// refusedAppPasswords are the application passwords a refusal of the gateway names, and the MCP
// secrets: those of the grants a deactivation stopped half way revoked.
func refusedAppPasswords(err error) (apps, secrets []string) {
	var refused *gatewayRefusal
	if errors.As(err, &refused) {
		return refused.appPasswords, refused.secrets
	}
	return nil, nil
}

// refusalCode is the code of a refusal of the gateway, or "" for any other failure.
func refusalCode(err error) string {
	var refused *gatewayRefusal
	if errors.As(err, &refused) {
		return refused.code
	}
	return ""
}

// UseGateway shows, in the security settings, the applications connected to the mailbox, from
// fluid-ng-gateway by its socket front.sock.
func (s *Server) UseGateway(socket string) {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	s.gateway = &http.Client{
		Timeout: gatewayTimeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", socket)
			},
			DisableKeepAlives: true, DisableCompression: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// ceilingOr is the longest lifetime a form offers: the ceiling the gateway told, grantMaxDays when it told none.
func ceilingOr(max int) int {
	if max < 1 || max > grantMaxDays {
		return grantMaxDays
	}
	return max
}

// grantCeiling is the longest lifetime the form offers, in days: the ceiling of the account's domain
// when the gateway tells it, grantMaxDays otherwise. The gateway refuses what goes past it, whatever
// the form says.
func (s *Server) grantCeiling(r *http.Request) int {
	grants, err := s.gatewayGrantsOf(r)
	if err != nil {
		return 0
	}
	return grants.MaxDays
}

// gatewayGrantsOf reads the door and the grants of the session's account.
func (s *Server) gatewayGrantsOf(r *http.Request) (gatewayGrants, error) {
	var out gatewayGrants
	common, err := s.gatewayCommon(r)
	if err != nil {
		return out, err
	}
	err = s.askGateway(r.Context(), gatewayPathGrants, common, &out)
	return out, err
}

// gatewayRevoke removes a grant of the session's account.
func (s *Server) gatewayRevoke(r *http.Request, id, reason string) (gatewayRevoked, error) {
	var out gatewayRevoked
	common, err := s.gatewayCommon(r)
	if err != nil {
		return out, err
	}
	err = s.askGateway(r.Context(), gatewayPathRevoke, gatewayRevokeRequest{gatewayCommon: common, ID: id, Reason: reason}, &out)
	return out, err
}

// gatewayCreate asks for a new grant of the session's account.
func (s *Server) gatewayCreate(r *http.Request, q gatewayCreateRequest) (gatewayCreated, error) {
	var out gatewayCreated
	common, err := s.gatewayCommon(r)
	if err != nil {
		return out, err
	}
	q.gatewayCommon = common
	err = s.askGateway(r.Context(), gatewayPathCreate, q, &out)
	return out, err
}

// gatewayRenew asks for a later end of a grant of the session's account.
func (s *Server) gatewayRenew(r *http.Request, q gatewayRenewRequest) (gatewayRenewed, error) {
	var out gatewayRenewed
	common, err := s.gatewayCommon(r)
	if err != nil {
		return out, err
	}
	q.gatewayCommon = common
	err = s.askGateway(r.Context(), gatewayPathRenew, q, &out)
	return out, err
}

// gatewayActivate activates MCP for the session's account (on), or deactivates it.
func (s *Server) gatewayActivate(r *http.Request, on bool) (gatewayActivation, error) {
	var out gatewayActivation
	common, err := s.gatewayCommon(r)
	if err != nil {
		return out, err
	}
	err = s.askGateway(r.Context(), gatewayPathActivation, gatewayActivationRequest{gatewayCommon: common, Active: on}, &out)
	return out, err
}

// gatewayLink asks for the message a link of the tools names, in the session's account.
func (s *Server) gatewayLink(r *http.Request, id string) (gatewayLinked, error) {
	var out gatewayLinked
	common, err := s.gatewayCommon(r)
	if err != nil {
		return out, err
	}
	err = s.askGateway(r.Context(), gatewayPathLink, gatewayLinkRequest{gatewayCommon: common, ID: id}, &out)
	return out, err
}

// gatewayCommon is the session and the browser's address. Without the address, the gateway is not
// asked: it requires one, and the front cannot make it up.
func (s *Server) gatewayCommon(r *http.Request) (gatewayCommon, error) {
	addr := s.clientAddr(r)
	if !addr.IsValid() {
		return gatewayCommon{}, fmt.Errorf("%w: the browser's address is unknown (declare the proxy with -proxy)", errGateway)
	}
	return gatewayCommon{Session: mail.Token(r.Context()), Client: addr.String()}, nil
}

// askGateway sends one request. A session the gateway reports refused by mailboxd is
// mail.ErrSession, as from Zimbra; any other failure is errGateway.
func (s *Server) askGateway(ctx context.Context, path string, request, out any) error {
	body, err := json.Marshal(request)
	if err != nil {
		return fmt.Errorf("%w: %v", errGateway, err)
	}
	if len(body) > gatewayMaxAsked {
		return errGatewayTooLarge
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://gateway"+path, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%w: %v", errGateway, err)
	}
	res, err := httpsec.Do(s.gateway, req) // the gateway reads the body as JSON, whatever the request's type
	if err != nil {
		return fmt.Errorf("%w: %v", errGateway, err)
	}
	defer res.Body.Close()
	dec := json.NewDecoder(io.LimitReader(res.Body, maxGatewayAnswer))
	if res.StatusCode != http.StatusOK {
		var refusal struct {
			Error        string   `json:"error"`
			AppPasswords []string `json:"app_passwords"`
			Secrets      []string `json:"secrets"`
		}
		_ = dec.Decode(&refusal)
		if res.StatusCode == http.StatusUnauthorized && refusal.Error == gatewaySessionRefused {
			return mail.ErrSession
		}
		code := refusal.Error
		if len(code) > maxGatewayCode {
			code = code[:maxGatewayCode]
		}
		return &gatewayRefusal{path: path, status: res.StatusCode, code: code, appPasswords: refusal.AppPasswords, secrets: refusal.Secrets}
	}
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("%w: %s: unreadable answer: %v", errGateway, path, err)
	}
	return nil
}
