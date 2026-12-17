// SPDX-License-Identifier: AGPL-3.0-or-later

package frontapi

// What the webmail asks on front.sock, for the user whose session it holds: the door and the grants
// of the user's account, the revocation of one of them, with the user's code a new grant or a later
// end for a live one, and the message a link of the tools names.
//
// Every request is a POST of one JSON object, read strictly: an unknown field, anything after the
// object, or a body over maxBody is refused. Every answer is a JSON object; a refusal is
// {"error": code}, with one of the Code* the webmail translates.
//
// Whose grants. A request carries the user's current Zimbra session, as the webmail holds it, and
// the browser's address. The gateway asks mailboxd whose session it is (GetInfo, the browser's
// address passed on to mailboxd as for the tool calls) and acts on that account's grants alone,
// found by the account's identifier: nothing in a request names an account. The session is never
// written: not in the process log, not in the audit log, not in an answer; an error that would
// quote it has it masked.
//
// A session an administrator opened as the user (« log in as ») is not told apart: it lists and
// revokes the user's grants as the user would. This is a choice: closing carries no risk. Creating
// a grant asks for more than a session, a login with the password and a fresh code of the second
// factor, which such a session does not give.
//
// Creating and renewing. The webmail makes the first step of a login: it sends the user's password
// to mailboxd, which answers a provisional token, the account having the second factor; the
// password then never comes here. Or it sends the password and the code with the request, and the
// gateway makes the whole login itself (reauthPassword): the only way for an account without a
// second factor, whose first step opens a session that never passes for the proof, and the way that
// shows the password was typed for this act. The gateway makes the second step itself: the provisional token and the code the
// user typed, never asking to trust a device, the browser's address passed on to mailboxd, whose
// lockout counts the wrong codes; a wrong code is code_refused, and nothing more. The session born of
// it must be the current session's account, by GetInfo on both: otherwise nothing is written, and an
// alert says so. It writes the grant, or moves its end, then is ended, whatever happened. The
// provisional token, the code and both sessions are never written: not in a log, not in the audit
// log, not in an error. Each act writes its intention to the audit log before the code is sent, and
// its result after; nothing is done when the intention cannot be written. One act at a time per
// account: a second one, while the first runs, is busy.
//
// Activating. The user activates MCP for the account in the webmail's preferences: the door opens
// for the account once its domain is open and the administrator has not closed it, and a grant may
// then be made, with the password and a code, as above. Activating gives no grant, and asks the
// session alone. It is an act that opens: its intention is written to the audit log first, and
// nothing is done when it cannot be. Deactivating revokes every grant of the account, whatever its
// state or its domain, and a later activation gives none back. It closes: it is done whatever the
// audit log, then written there, a line for the deactivation and one per grant revoked. Its answer
// names the application passwords of the grants revoked, for the webmail to revoke them in the
// account, with the user's session. Stopped half way, it answers unavailable, and names those of
// the grants it revoked before the stop all the same: the only refusal that carries more than its
// code. Neither waits for an act that runs: the store's lock orders them. A grant a creation writes
// after a deactivation is refused by the closed door; once the user activated MCP again, it enters
// the new activation: it is the user's own request, with the password and a code, and written to
// the audit log.
//
// Opening a link. Each message the tools give carries a link, tools.LinkPrefix and the message's
// opaque identifier, sealed with the installation's key for the message's account. The webmail
// cannot open it: it asks here, and the gateway opens it for the account of the session, and for
// that account alone, then answers the message's identifier in the account. An identifier of
// another account, of another installation, forged or cut, answers link_not_found, the same for
// all, and nothing more: the webmail shows the message to the session that may read it anyway. It
// writes nothing: neither the identifier nor the message is logged.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/issue"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The webmail's requests.
const (
	PathGrants = "/v1/grants"        // the door for the session's account, and the account's grants
	PathRevoke = "/v1/grants/revoke" // removes one grant of the session's account
	PathCreate = "/v1/grants/create" // a new grant for the session's account, with the user's code
	PathRenew  = "/v1/grants/renew"  // a later end for a live grant of the session's account, with the user's code
	PathLink   = "/v1/links/open"    // the message of a link of the tools, in the session's account
	// PathActivation activates MCP for the session's account, or deactivates it.
	PathActivation = "/v1/activation"
)

// MaxLink bounds the identifier a link carries: the longest opaque identifier of a message.
var MaxLink = opaque.MaxLen(opaque.Message)

// The codes of a refusal.
const (
	CodeInvalid        = "invalid"         // 400, or 405 for another method than POST
	CodeSessionRefused = "session_refused" // 401: mailboxd refused the session
	CodeNotFound       = "not_found"       // 404: no such request
	CodeUnavailable    = "unavailable"     // 503: mailboxd, the door or the grants could not be read

	// Creating and renewing.
	CodeBusy                = "busy"                   // 409: another act runs for the account, or may: try again later
	CodeCodeRefused         = "code_refused"           // 403: mailboxd refused the code
	CodeProvisionalExpired  = "provisional_expired"    // 403: the provisional token no longer serves: the password again
	CodePasswordExpired     = "password_expired"       // 403: the password must be changed first
	CodePasswordRefused     = "password_refused"       // 403: mailboxd refused the password given with the request
	CodeNoSecondFactor      = "no_second_factor"       // 403: the account has no second factor, which this gateway asks for
	CodeCodeNeeded          = "code_needed"            // 403: the account has a second factor, and the request carried no code
	CodeTwoFactorSetup      = "two_factor_setup"       // 403: the account must set up its second factor first
	CodeDoorClosed          = "door_closed"            // 403: the door is closed for the account
	CodeNameTaken           = "name_taken"             // 409: the account has a grant of this name
	CodeLifetimeOverCeiling = "lifetime_over_ceiling"  // 422: the end goes past the ceiling of the account's domain
	CodeSharesForbidden     = "shares_forbidden"       // 403: the account's domain does not offer the shares
	CodeFolderNotFound      = "folder_not_found"       // 422: no folder of that path, or several
	CodeFolderOutside       = "folder_outside"         // 422: the folder is in no perimeter (trash, junk, a share…)
	CodePerimeterEmpty      = "perimeter_empty"        // 422: the perimeter leaves no folder of mail
	CodeLabelNotFound       = "label_not_found"        // 422: no label of that name (case counts)
	CodeLabelUnsearchable   = "label_unsearchable"     // 422: a name a search of Zimbra cannot carry
	CodeTooManyAppPasswords = "too_many_app_passwords" // 422: the class of service allows no more
	CodeGrantNotFound       = "grant_not_found"        // 404: the account has no grant of that identifier
	CodeNotLive             = "not_live"               // 409: the grant is dead or past its end

	// Opening a link.
	CodeLinkNotFound = "link_not_found" // 404: the identifier opens no message of the session's account
)

// refusals are the refusals of an act as its result line writes them, and its HTTP status.
var refusals = map[string]struct {
	status int
	text   string
}{
	CodeInvalid:             {http.StatusBadRequest, "invalid request"},
	CodeBusy:                {http.StatusConflict, `"MCP — <name>" fresh, without a grant: another request may be writing it`},
	CodeCodeRefused:         {http.StatusForbidden, "code refused"},
	CodeProvisionalExpired:  {http.StatusForbidden, "provisional token expired: the password must be given again"},
	CodePasswordExpired:     {http.StatusForbidden, "the password must be changed first"},
	CodePasswordRefused:     {http.StatusForbidden, "password refused"},
	CodeCodeNeeded:          {http.StatusForbidden, "the account asks for a code of its second factor"},
	CodeTwoFactorSetup:      {http.StatusForbidden, "the account must set up its second factor first"},
	CodeNoSecondFactor:      {http.StatusForbidden, "the account has no two-factor authentication: no token without it"},
	CodeDoorClosed:          {http.StatusForbidden, "door closed"},
	CodeNameTaken:           {http.StatusConflict, "name already taken"},
	CodeLifetimeOverCeiling: {http.StatusUnprocessableEntity, "beyond the domain's ceiling"},
	CodeSharesForbidden:     {http.StatusForbidden, "the domain does not offer shares"},
	CodeFolderNotFound:      {http.StatusUnprocessableEntity, "folder not found, or several"},
	CodeFolderOutside:       {http.StatusUnprocessableEntity, "folder outside any perimeter"},
	CodePerimeterEmpty:      {http.StatusUnprocessableEntity, "empty perimeter"},
	CodeLabelNotFound:       {http.StatusUnprocessableEntity, "label not found"},
	CodeLabelUnsearchable:   {http.StatusUnprocessableEntity, "label with a name a search cannot carry"},
	CodeTooManyAppPasswords: {http.StatusUnprocessableEntity, "no more application passwords allowed"},
	CodeGrantNotFound:       {http.StatusNotFound, "no grant of the account under this identifier"},
	CodeNotLive:             {http.StatusConflict, "grant dead or expired"},
	CodeUnavailable:         {http.StatusServiceUnavailable, "mailboxd or the state directory did not answer"},
}

// The states of a grant in the list.
const (
	StateLive    = "live"
	StateExpired = "expired" // past its end date
	StateDead    = "dead"    // it never serves again: its application password was refused, or it is of an earlier activation
)

// Why a grant is dead, as the list names it. The cause the door wrote is never given as it is.
const (
	DeadRefused      = "refused"       // the authentication port refused the application password or its account
	DeadOtherAccount = "other_account" // the application password opened another account
	DeadOther        = "other"
	// The grant is out of the account's current activation: made before it, by the gateway 0.1
	// among others, or revoked and its file put back. Its user makes a new one.
	DeadBeforeActivation = "before_activation"
)

// AlertOtherAccount is the alert of a revocation or a renewal the webmail asked, on a user's session,
// for a grant of another account: nothing is touched, and the webmail is answered as for a grant
// that does not exist.
const AlertOtherAccount = "front_other_account"

// AlertReauthOtherAccount is the alert of a second step that opened another account than the
// current session's: nothing is written, and the webmail is answered invalid.
const AlertReauthOtherAccount = "front_reauth_other_account"

// AlertNotProvisional is the alert of a token presented as provisional that is not one: it opens a
// session, or mailboxd's second step answered it back. No grant is written, and the webmail is
// answered provisional_expired, which asks the password again.
const AlertNotProvisional = "front_not_provisional"

// reasons are the reasons the webmail may give for a revocation, and how the audit log writes
// them: the user asked, or the page removes at the visit a grant that can no longer serve.
var reasons = map[string]string{
	"requested":         "requested",
	"app_password_gone": "application password gone",
	"expired":           "expired",
	"dead":              "dead",
}

// states are the states as the audit log writes them.
var states = map[string]string{StateLive: "live", StateExpired: "expired", StateDead: "dead"}

// deadCauses are the causes of death as the audit log writes them.
var deadCauses = map[string]string{
	DeadRefused:          "the authentication port refused its application password or its account",
	DeadOtherAccount:     "its application password opened another account",
	DeadOther:            "marked dead by the gateway",
	DeadBeforeActivation: "outside the account's current activation",
}

// seenText is the state of a grant as the audit log writes it, with the cause of its death.
func seenText(st, dead string) string {
	if dead != "" {
		return states[st] + " (" + deadCauses[dead] + ")"
	}
	return states[st]
}

const (
	maxBody     = 8 << 10
	maxSession  = 2048
	maxCode     = 32
	maxPassword = 1024
	maxLogged   = 300
	day         = 24 * time.Hour
	// maxDays bounds a lifetime in days: compared before it is turned into a duration, which a
	// large number would overflow.
	maxDays = int(grant.MaxLifetime / day)
)

// pending stands for the account while a request's terms are checked, before its session is known.
const (
	pendingAccount = "pending"
	pendingAddress = "pending@pending.invalid"
)

// infoTime bounds the GetInfo that names the session's account. A variable for the tests only.
var infoTime = 15 * time.Second

// Caller sends a SOAP request to mailboxd on a Zimbra session: zimbra.Client. Its transport passes
// on the browser's address that the context holds (mail.WithClientIP).
type Caller interface {
	Call(ctx context.Context, token, name string, body, out any) error
}

// Store is what the requests need of the grants: grant.Store.
type Store interface {
	DoorFor(account string) (grant.Door, error)
	List() ([]*grant.Grant, []error, error)
	RevokeOf(id, account string) (*grant.Grant, error)
	Renew(id, account string, life grant.Lifetime) (*grant.Grant, error)
	Activate(id, address string) error
	Deactivate(id string, why grant.Revocation) (grant.Closure, error)
}

// Issuer writes a grant on a session of its account, as the command mcp grant does: issue.Issuer.
type Issuer interface {
	Free(address, account, name string) error
	Account(ctx context.Context, session string) (id, address string, err error)
	// UsesSecret says whether the grants it writes hold an MCP secret, which asks no second factor.
	UsesSecret() bool
	Issue(ctx context.Context, session string, r *issue.Request, deliver func(grant.Token, *grant.Grant) error) (*grant.Grant, error)
}

// Login makes the second step of a login, and ends the session it opened: zimbra.Store.
type Login interface {
	Login(ctx context.Context, account, password string, device mail.Device) (string, error)
	LoginCode(ctx context.Context, account, provisional, code string, trust bool) (string, mail.Device, error)
	Logout(ctx context.Context, token string) error
}

// Opener opens a message's opaque identifier for an account: opaque.Sealer.
type Opener interface {
	Open(kind opaque.Kind, account, id string) (string, error)
}

// Recorder writes a line of the audit log: audit.Log.
type Recorder interface {
	Record(e audit.Event) error
}

// API is what Handler needs.
type API struct {
	Mail  Caller
	Store Store
	// Forget ends the Zimbra token the door keeps for a grant just revoked.
	Forget func(id string)
	// Issuer writes the grants the webmail creates; Login makes the second step of the user's login.
	Issuer Issuer
	Login  Login
	// IDs opens the identifiers of the tools' links, with the key the tools seal them with.
	IDs   Opener
	Audit Recorder
	// Log is the process log: what goes wrong, never a session.
	Log *slog.Logger
	// Now is the clock of the grants' states. Nil: time.Now.
	Now func() time.Time
}

// Handler serves the webmail's requests. It panics when a part is missing: a programming error.
func Handler(a API) http.Handler {
	if a.Mail == nil || a.Store == nil || a.Forget == nil || a.Issuer == nil || a.Login == nil || a.IDs == nil || a.Audit == nil ||
		a.Log == nil {
		panic("frontapi: Mail, Store, Forget, Issuer, Login, IDs, Audit and Log are required")
	}
	if a.Now == nil {
		a.Now = time.Now
	}
	return &api{API: a, busy: map[string]bool{}}
}

type api struct {
	API
	mu   sync.Mutex
	busy map[string]bool // the accounts an act runs for
}

// common is what every request carries.
type common struct {
	Session string `json:"session"` // the user's current Zimbra session
	Client  string `json:"client"`  // the browser's address
}

type grantsRequest struct{ common }

type revokeRequest struct {
	common
	ID     string `json:"id"`
	Reason string `json:"reason"` // one of reasons
}

// second is what an act that writes a grant carries beyond the session: the provisional token
// mailboxd gave the webmail for the user's password, and the code the user typed. Neither is ever
// written. Nothing in it asks to trust a device, and the strict reading refuses a field that would.
//
// Either Early and Code (the webmail made the first step of the login), or Password and, when the
// account has a second factor, Code (the gateway makes the whole login itself, which is the only way
// for an account without a second factor: its first step opens a session, which never passes for
// the proof). Never both: a request that carries the two is refused.
type second struct {
	Early    string `json:"early"`
	Password string `json:"password"`
	Code     string `json:"code"`
}

// shaped says whether the provisional token may be one, the password a password, and the code a code.
func (s second) shaped() bool {
	if s.Password != "" {
		if s.Early != "" || len(s.Password) > maxPassword {
			return false
		}
		return s.Code == "" || codeShaped(s.Code)
	}
	return sessionShaped(s.Early) && codeShaped(s.Code)
}

func codeShaped(code string) bool {
	if code == "" || len(code) > maxCode {
		return false
	}
	for i := 0; i < len(code); i++ {
		if c := code[i]; !('0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z') {
			return false
		}
	}
	return true
}

// createRequest is a new grant, as the user asks for it. The folders are paths (Inbox/Projets) and
// the label a name: the account turns them into identifiers.
type createRequest struct {
	common
	second
	Name        string   `json:"name"`
	Scopes      []string `json:"scopes"`
	Folders     []string `json:"folders"`
	Exclude     []string `json:"exclude"`
	Label       string   `json:"label"`
	Since       string   `json:"since"`        // YYYY-MM-DD; "": none
	WindowDays  int      `json:"window_days"`  // 0: none
	Days        int      `json:"days"`         // 1 to grant.MaxLifetime
	AllowedFrom string   `json:"allowed_from"` // the one network the token is accepted from; "": anywhere
}

// request is the grant asked, checked as the store will check it, for an account not known yet.
func (q *createRequest) request() (*issue.Request, bool) {
	if q.Days < 1 || q.Days > maxDays || q.WindowDays < 0 || q.WindowDays > issue.MaxWindowDays {
		return nil, false
	}
	r := &issue.Request{Label: q.Label, Lifetime: time.Duration(q.Days) * day}
	r.Terms = grant.Terms{Account: pendingAccount, Address: pendingAddress, Name: q.Name, Caps: grant.DefaultCaps,
		AllowedFrom: q.AllowedFrom}
	for _, s := range q.Scopes {
		r.Terms.Scopes = append(r.Terms.Scopes, tools.Scope(s))
	}
	if q.Since != "" {
		since, err := time.ParseInLocation("2006-01-02", q.Since, time.UTC)
		if err != nil {
			return nil, false
		}
		r.Terms.Perimeter.Since = since
	}
	r.Terms.Perimeter.Window = time.Duration(q.WindowDays) * day
	for _, l := range []struct {
		in  []string
		out *[]string
	}{{q.Folders, &r.Folders}, {q.Exclude, &r.Exclude}} {
		for _, path := range l.in {
			if path = strings.Trim(path, "/"); path == "" {
				return nil, false
			}
			*l.out = append(*l.out, path)
		}
	}
	if r.Terms.Validate() != nil {
		return nil, false
	}
	return r, true
}

// activationRequest activates MCP for the session's account (true), or deactivates it (false). The
// field is required.
type activationRequest struct {
	common
	Active *bool `json:"active"`
}

// linkRequest is a link of the tools, as the user followed it: the message's opaque identifier.
type linkRequest struct {
	common
	ID string `json:"id"`
}

// shaped says whether the identifier may be a message's, before the session is asked about.
func (q *linkRequest) shaped() bool {
	return strings.HasPrefix(q.ID, string(opaque.Message)+"_") && len(q.ID) <= MaxLink
}

type renewRequest struct {
	common
	second
	ID   string `json:"id"`
	Days int    `json:"days"` // the new end, in days from now: 1 to grant.MaxLifetime
}

func (q *renewRequest) lifetime() (time.Duration, bool) {
	if q.Days < 1 || q.Days > maxDays {
		return 0, false
	}
	return time.Duration(q.Days) * day, true
}

// owner is the account of a session, as mailboxd named it, and the browser's address.
type owner struct {
	id, address, ip string
}

func (a *api) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case PathGrants:
		var q grantsRequest
		if u, ok := a.begin(w, r, &q, &q.common, func() bool { return true }); ok {
			a.grants(w, u)
		}
	case PathRevoke:
		var q revokeRequest
		valid := func() bool { return grant.ValidID(q.ID) && reasons[q.Reason] != "" }
		if u, ok := a.begin(w, r, &q, &q.common, valid); ok {
			a.revoke(w, u, q)
		}
	case PathCreate:
		var q createRequest
		var asked *issue.Request
		valid := func() bool {
			var ok bool
			asked, ok = q.request()
			return ok && q.second.shaped()
		}
		if u, ok := a.begin(w, r, &q, &q.common, valid); ok && a.claim(w, u) {
			defer a.release(u)
			a.create(r.Context(), w, u, &q, asked)
		}
	case PathRenew:
		var q renewRequest
		valid := func() bool {
			_, ok := q.lifetime()
			return ok && grant.ValidID(q.ID) && q.second.shaped()
		}
		if u, ok := a.begin(w, r, &q, &q.common, valid); ok && a.claim(w, u) {
			defer a.release(u)
			a.renew(r.Context(), w, u, &q)
		}
	case PathLink:
		var q linkRequest
		if u, ok := a.begin(w, r, &q, &q.common, q.shaped); ok {
			a.link(w, u, q)
		}
	case PathActivation:
		var q activationRequest
		if u, ok := a.begin(w, r, &q, &q.common, func() bool { return q.Active != nil }); ok {
			if *q.Active {
				a.activate(w, u)
			} else {
				a.deactivate(w, u)
			}
		}
	default:
		refuse(w, http.StatusNotFound, CodeNotFound)
	}
}

// begin reads the request into q and checks it, then asks mailboxd whose session it carries. It
// answers the refusal itself.
func (a *api) begin(w http.ResponseWriter, r *http.Request, q any, c *common, valid func() bool) (owner, bool) {
	if r.Method != http.MethodPost {
		refuse(w, http.StatusMethodNotAllowed, CodeInvalid)
		return owner{}, false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(q); err != nil {
		refuse(w, http.StatusBadRequest, CodeInvalid)
		return owner{}, false
	}
	if _, err := dec.Token(); err != io.EOF {
		refuse(w, http.StatusBadRequest, CodeInvalid)
		return owner{}, false
	}
	ip, ok := clientIP(c.Client)
	if !ok || !sessionShaped(c.Session) || !valid() {
		refuse(w, http.StatusBadRequest, CodeInvalid)
		return owner{}, false
	}
	return a.whose(r.Context(), w, c.Session, ip)
}

// sessionShaped says whether s may be a Zimbra session: visible ASCII, bounded.
func sessionShaped(s string) bool {
	if s == "" || len(s) > maxSession {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

// clientIP reads the browser's address: an IP address without a zone.
func clientIP(s string) (string, bool) {
	a, err := netip.ParseAddr(s)
	if err != nil || a.Zone() != "" {
		return "", false
	}
	return a.Unmap().String(), true
}

// whose asks mailboxd the account of the session.
func (a *api) whose(ctx context.Context, w http.ResponseWriter, session, ip string) (owner, bool) {
	ctx, cancel := context.WithTimeout(mail.WithClientIP(ctx, ip), infoTime)
	defer cancel()
	var info struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	err := a.Mail.Call(ctx, session, "GetInfo", map[string]any{"_jsns": "urn:zimbraAccount", "sections": "mbox"}, &info)
	switch {
	case errors.Is(err, mail.ErrSession):
		a.Log.Info("front: session refused by mailboxd", "from", ip)
		refuse(w, http.StatusUnauthorized, CodeSessionRefused)
		return owner{}, false
	case err != nil:
		a.Log.Warn("front: GetInfo failed", "from", ip, "error", masked(err, session))
		refuse(w, http.StatusServiceUnavailable, CodeUnavailable)
		return owner{}, false
	}
	address, err := grant.NormalizeAddress(info.Name)
	if err != nil || info.ID == "" {
		a.Log.Warn("front: GetInfo named no account", "from", ip)
		refuse(w, http.StatusServiceUnavailable, CodeUnavailable)
		return owner{}, false
	}
	return owner{id: info.ID, address: address, ip: ip}, true
}

// The two kinds of credential a grant holds in the account, as the socket names them to the webmail,
// which removes it from the account with the user's session: an MCP secret (RevokeMcpSecret), or an
// application password (RevokeAppSpecificPassword).
const (
	CredentialMCP         = "mcp"
	CredentialAppPassword = "app_password"
)

// credentialOf is the kind of credential the grant holds.
func credentialOf(g *grant.Grant) string {
	if g.UsesSecret() {
		return CredentialMCP
	}
	return CredentialAppPassword
}

// grantView is a grant as the webmail lists it.
type grantView struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	AppPassword string     `json:"app_password"` // the name of its credential in the account, whichever the kind
	Credential  string     `json:"credential"`   // CredentialMCP or CredentialAppPassword
	Created     time.Time  `json:"created"`
	Expires     time.Time  `json:"expires"`
	LastUsed    *time.Time `json:"last_used,omitempty"`
	LastFrom    string     `json:"last_from,omitempty"`
	State       string     `json:"state"`
	Dead        string     `json:"dead,omitempty"` // why, when it is dead
}

type grantsAnswer struct {
	Door bool `json:"door"` // the door is open for the account: a grant may be made
	// Allowed says the account may activate MCP: its domain is open, and the administrator has not
	// closed it. Active says its user has activated MCP. The door is open when both hold.
	Allowed bool `json:"allowed"`
	Active  bool `json:"active"`
	// MaxDays is the longest grant, in days, the domain of the account allows: 0 when the door does not
	// open the domain. The webmail bounds its form with it; the gateway refuses what goes past it.
	MaxDays int `json:"max_days"`
	// Complete says every grant was read. When it is false, a grant of the account may be missing
	// from the list: the webmail must not judge from it what the account holds without a grant.
	Complete bool        `json:"complete"`
	Grants   []grantView `json:"grants"`
	// Credential is the kind the grants made here hold: CredentialMCP asks no second factor of the
	// account, CredentialAppPassword asks the class of service's.
	Credential string `json:"credential"`
}

// grants answers the door for the account, and its grants, by creation. Nothing is written.
func (a *api) grants(w http.ResponseWriter, u owner) {
	all, problems, err := a.Store.List()
	if err != nil {
		a.Log.Error("front: the grants cannot be read", "error", logged(err))
		refuse(w, http.StatusServiceUnavailable, CodeUnavailable)
		return
	}
	// The door read after the files: a grant just made is listed in the door before its file is
	// written, and is never taken for one of a previous activation.
	door, err := a.Store.DoorFor(u.id)
	if err != nil {
		a.Log.Error("front: the door cannot be read", "error", logged(err))
		refuse(w, http.StatusServiceUnavailable, CodeUnavailable)
		return
	}
	if len(problems) > 0 {
		a.Log.Warn("front: grants that cannot be read: the list is incomplete", "unreadable", len(problems))
	}
	now := a.Now()
	out := grantsAnswer{Door: door.OpensFor(u.id, u.address), Allowed: door.Admits(u.id, u.address), Active: active(door, u.id),
		MaxDays: door.CeilingFor(u.address), Complete: len(problems) == 0, Grants: []grantView{}, Credential: CredentialAppPassword}
	if a.Issuer.UsesSecret() {
		out.Credential = CredentialMCP
	}
	for _, g := range all {
		if g.Account == u.id {
			out.Grants = append(out.Grants, view(g, now, door))
		}
	}
	answer(w, http.StatusOK, out)
}

// active says whether the door, read for the account of that identifier, holds its activation.
func active(door grant.Door, id string) bool {
	return slices.ContainsFunc(door.Active, func(a grant.Activation) bool { return a.ID == id })
}

// view is a grant as the list gives it, at now, under door.
func view(g *grant.Grant, now time.Time, door grant.Door) grantView {
	v := grantView{ID: g.ID, Name: g.Name, AppPassword: g.AppPasswordName(), Credential: credentialOf(g), Created: g.Created,
		Expires: door.End(g), LastFrom: g.LastFrom}
	v.State, v.Dead = judged(g, now, door)
	if !g.LastUsed.IsZero() {
		last := g.LastUsed
		v.LastUsed = &last
	}
	return v
}

// judged is a grant's state at now under door, and why it is dead, when it is. A grant out of its
// account's current activation is dead: it never serves again, whatever its end date.
func judged(g *grant.Grant, now time.Time, door grant.Door) (string, string) {
	switch st := state(g, now, door.End(g)); {
	case st == StateDead:
		switch g.Dead {
		case grant.DeadRefused:
			return st, DeadRefused
		case grant.DeadOtherAccount:
			return st, DeadOtherAccount
		}
		return st, DeadOther
	case !door.MadeDuring(g.Account, g.ID):
		return StateDead, DeadBeforeActivation
	default:
		return st, ""
	}
}

// state is a grant's state at now, as its file says, with end as its end: its end date, or, under
// the door, the nearer bound of its domain's ceiling (grant.Door.End). A dead grant is dead whatever
// its end.
func state(g *grant.Grant, now, end time.Time) string {
	switch {
	case g.Dead != "":
		return StateDead
	case !now.Before(end):
		return StateExpired
	}
	return StateLive
}

type revokeAnswer struct {
	Removed bool `json:"removed"`
	// AppPassword is the name of the removed grant's credential, for the webmail to revoke it in the
	// account, with the user's session: the gateway has no right over the account. Credential says
	// which kind it is, and so which request removes it.
	AppPassword string `json:"app_password,omitempty"`
	Credential  string `json:"credential,omitempty"`
}

// revoke removes a grant of the session's account, and ends the Zimbra token the door keeps for it.
// A grant that does not exist, already removed or of another account, gets the same answer:
// nothing removed. A revocation closes: it is done whatever the audit log, then written there.
//
// The state the audit log gives is the one the gateway saw before: the door is read before the
// revocation, which takes the grant out of its activation. The webmail names a grant it listed, read
// whole: never one being made.
func (a *api) revoke(w http.ResponseWriter, u owner, q revokeRequest) {
	door, derr := a.Store.DoorFor(u.id)
	g, err := a.Store.RevokeOf(q.ID, u.id)
	switch {
	case errors.Is(err, grant.ErrNotFound):
		a.Log.Info("front: no grant to revoke", "grant", q.ID)
		answer(w, http.StatusOK, revokeAnswer{})
		return
	case errors.Is(err, grant.ErrOtherAccount):
		a.Log.Warn("front: alarm", "alarm", AlertOtherAccount, "grant", q.ID)
		if err := a.Audit.Record(audit.Event{Action: audit.ActionAlert, Channel: audit.ChannelWebmail, IP: u.ip,
			Account: &audit.Account{ID: u.id, Address: u.address}, Grant: &audit.Grant{ID: q.ID}, Code: AlertOtherAccount,
			Detail: "the webmail asked, on this account's session, for the removal of a grant of another account; " +
				"nothing is removed"}); err != nil {
			a.Log.Error("front: alert not written to the audit log", "alert", AlertOtherAccount, "error", logged(err))
		}
		answer(w, http.StatusOK, revokeAnswer{})
		return
	case err != nil:
		a.Log.Error("front: the grant cannot be revoked", "grant", q.ID, "error", logged(err))
		refuse(w, http.StatusServiceUnavailable, CodeUnavailable)
		return
	}
	a.Forget(g.ID)
	seen := "unknown, the door could not be read"
	if derr == nil {
		seen = seenText(judged(g, a.Now(), door))
	}
	if err := a.Audit.Record(audit.Event{Action: audit.ActionRevoke, Channel: audit.ChannelWebmail, IP: u.ip,
		Account: &audit.Account{ID: u.id, Address: u.address}, Grant: &audit.Grant{ID: g.ID, Name: g.Name},
		Result: audit.ResultOK, Detail: "removed from the webmail; reason given: " + reasons[q.Reason] +
			"; state seen by the gateway: " + seen}); err != nil {
		a.Log.Error("front: revocation not written to the audit log; the grant is removed", "grant", g.ID,
			"error", logged(err))
	}
	a.Log.Info("front: grant revoked", "grant", g.ID)
	answer(w, http.StatusOK, revokeAnswer{Removed: true, AppPassword: g.AppPasswordName(), Credential: credentialOf(g)})
}

// activationAnswer is MCP as an activation or a deactivation left it for the account.
type activationAnswer struct {
	Active bool `json:"active"`
	// AppPasswords are the names of the application passwords of the grants a deactivation revoked,
	// and Secrets the names of their MCP secrets, for the webmail to revoke them in the account, with
	// the user's session: the gateway has no right over the account. Empty for an activation.
	AppPasswords []string `json:"app_passwords"`
	Secrets      []string `json:"secrets"`
}

// deactivationStopped is the refusal of a deactivation stopped half way: unavailable, and the
// application passwords of the grants it revoked before the stop.
type deactivationStopped struct {
	Error        string   `json:"error"`
	AppPasswords []string `json:"app_passwords"`
	Secrets      []string `json:"secrets"`
}

// activate activates MCP for the session's account, at the address it has now: refused while its
// domain is closed, or the administrator has closed the account (door_closed). An account active
// already keeps its activation and its grants; its address alone changes, after a rename.
func (a *api) activate(w http.ResponseWriter, u owner) {
	t, ok := a.intend(w, u, audit.Event{Action: audit.ActionDoor, Detail: "MCP activation from the webmail"})
	if !ok {
		return
	}
	before, berr := a.Store.DoorFor(u.id)
	switch err := a.Store.Activate(u.id, u.address); {
	case errors.Is(err, grant.ErrDoorClosed):
		t.refuse(w, CodeDoorClosed)
	case err != nil:
		a.Log.Error("front: MCP cannot be activated", "error", logged(err))
		t.refuse(w, CodeUnavailable)
	default:
		detail := "MCP activated"
		switch {
		case berr != nil:
			detail = "MCP activated; its state before could not be read"
		case active(before, u.id):
			detail = "MCP already activated; the current activation and its grants stay"
		}
		t.end(audit.Event{Result: audit.ResultOK, Detail: detail})
		a.Log.Info("front: MCP activated")
		answer(w, http.StatusOK, activationAnswer{Active: true, AppPasswords: []string{}, Secrets: []string{}})
	}
}

// deactivate deactivates MCP for the session's account and revokes every grant of the account,
// whatever its state and its domain: closing must always stay possible. The door forgets their
// Zimbra tokens. A deactivation stopped half way may have revoked grants already: they are
// forgotten and written to the audit log all the same, and its refusal names their application
// passwords, which a deactivation asked again would no longer name.
func (a *api) deactivate(w http.ResponseWriter, u owner) {
	c, err := a.Store.Deactivate(u.id, grant.RevokedDeactivated)
	for _, g := range c.Revoked {
		a.Forget(g.ID)
	}
	line := audit.Event{Action: audit.ActionDoor, Result: audit.ResultOK, Code: string(grant.RevokedDeactivated)}
	switch {
	case err != nil:
		line.Result, line.Code = audit.ResultError, CodeUnavailable
		line.Detail = fmt.Sprintf("MCP deactivation from the webmail, stopped: %d grant(s) removed before the stop", len(c.Revoked))
	case len(c.Deactivated) == 0:
		line.Detail = fmt.Sprintf("MCP deactivation from the webmail: it was not activated; %d grant(s) removed", len(c.Revoked))
	default:
		line.Detail = fmt.Sprintf("MCP deactivated from the webmail; %d grant(s) removed", len(c.Revoked))
	}
	if len(c.Problems) > 0 {
		line.Detail += fmt.Sprintf("; %d unreadable grant file(s) in the store, left in place: none serves", len(c.Problems))
		a.Log.Warn("front: grants that cannot be read, left by the deactivation", "unreadable", len(c.Problems))
	}
	lines := []audit.Event{line}
	names, secrets := []string{}, []string{}
	for _, g := range c.Revoked {
		lines = append(lines, audit.Event{Action: audit.ActionRevoke, Account: &audit.Account{ID: g.Account, Address: g.Address},
			Grant: &audit.Grant{ID: g.ID, Name: g.Name}, Result: audit.ResultOK, Code: string(grant.RevokedDeactivated),
			Detail: "removed from the webmail, MCP deactivated; " + credentialLabel(g) + "\"" + g.AppPasswordName() +
				"\" given back to the webmail, which removes it from the account"})
		if g.UsesSecret() {
			secrets = append(secrets, g.AppPasswordName())
		} else {
			names = append(names, g.AppPasswordName())
		}
	}
	for _, e := range lines {
		e.Channel, e.IP = audit.ChannelWebmail, u.ip
		if e.Account == nil {
			e.Account = &audit.Account{ID: u.id, Address: u.address}
		}
		if err := a.Audit.Record(e); err != nil {
			a.Log.Error("front: deactivation not written to the audit log; it is done", "action", e.Action, "error", logged(err))
		}
	}
	if err != nil {
		a.Log.Error("front: MCP cannot be deactivated", "revoked", len(c.Revoked), "error", logged(err))
		answer(w, http.StatusServiceUnavailable, deactivationStopped{Error: CodeUnavailable, AppPasswords: names, Secrets: secrets})
		return
	}
	a.Log.Info("front: MCP deactivated", "revoked", len(c.Revoked))
	answer(w, http.StatusOK, activationAnswer{Active: false, AppPasswords: names, Secrets: secrets})
}

// claim marks an act running for the account, or answers busy when one already runs: a second
// creation of the same name would take the first one's application password for a leftover and
// revoke it.
func (a *api) claim(w http.ResponseWriter, u owner) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy[u.id] {
		refuse(w, http.StatusConflict, CodeBusy)
		return false
	}
	a.busy[u.id] = true
	return true
}

func (a *api) release(u owner) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.busy, u.id)
}

// act is an act that opens: its intention is written to the audit log before anything is done, its
// result after, with the same identifier.
type act struct {
	a     *api
	e     audit.Event
	start time.Time
}

// intend writes the intention line of an act the webmail asks for. When it cannot be written,
// nothing is done, and the webmail is answered unavailable.
func (a *api) intend(w http.ResponseWriter, u owner, e audit.Event) (*act, bool) {
	e.ID, e.Phase, e.Channel, e.IP = audit.NewID(), audit.PhaseIntention, audit.ChannelWebmail, u.ip
	e.Account = &audit.Account{ID: u.id, Address: u.address}
	if err := a.Audit.Record(e); err != nil {
		a.Log.Error("front: intention not written to the audit log; nothing is done", "action", e.Action, "error", logged(err))
		refuse(w, http.StatusServiceUnavailable, CodeUnavailable)
		return nil, false
	}
	return &act{a: a, e: e, start: time.Now()}, true
}

// end writes the result line: r holds what the act learned and its result. The grant it did not
// learn is the intention's.
func (t *act) end(r audit.Event) {
	r.ID, r.Phase, r.Action, r.Channel, r.IP, r.Account = t.e.ID, audit.PhaseResult, t.e.Action, t.e.Channel, t.e.IP, t.e.Account
	if r.Grant == nil {
		r.Grant = t.e.Grant
	}
	r.DurationMS = time.Since(t.start).Milliseconds()
	if err := t.a.Audit.Record(r); err != nil {
		t.a.Log.Error("front: result not written to the audit log", "action", t.e.Action, "result", r.Result,
			"code", r.Code, "error", logged(err))
	}
}

// refuse ends the act with a refusal, and answers it, unless the answer is written already.
func (t *act) refuse(w http.ResponseWriter, code string) {
	result := audit.ResultRefused
	if code == CodeUnavailable {
		result = audit.ResultError
	}
	t.end(audit.Event{Result: result, Code: code, Detail: refusals[code].text})
	if w != nil {
		refuse(w, refusals[code].status, code)
	}
}

// secret is what a request that writes a grant must never write: the user's session, the
// provisional token and the code. The session born of the second step joins it.
type secret struct {
	sessions []string
	code     string
	password string
}

// masked is an error as the log may keep it: each session or token it quotes, and the code, masked.
func (s *secret) masked(err error) string {
	text := err.Error()
	if s.password != "" && strings.Contains(text, s.password) {
		// Tested first, on the text as it came: a session or a code replaced before could have made it appear or
		// vanish. Replacing the password in place would show it by the places it leaves, for a short one: nothing
		// of the text is kept.
		return "an error that quoted the password: not logged"
	}
	for _, x := range s.sessions {
		if x != "" {
			text = strings.ReplaceAll(text, x, "[session]")
		}
	}
	if s.code != "" {
		text = strings.ReplaceAll(text, s.code, "[code]")
	}
	return logged(errors.New(text))
}

// reauth makes the second step of the user's login, never asking to trust a device, and checks the
// session it opens is the current session's account. It answers the refusal itself, and ends the
// act. done ends the session: the caller defers it, whatever happens after.
//
// The provisional token comes from the browser, through the webmail: it must be the token of a
// first step, which opens no session. mailboxd's AuthRequest answers a token that already opens a
// session with that same session, without looking at the code: a session, the user's or one an
// administrator opened as the user, would pass for a second step, and a grant would be written
// without the password or a code. Three checks keep it out, each resting on something the others
// do not. GetInfo, which mailboxd refuses a provisional token (ErrSession) and answers a session,
// must refuse it: a session is refused there, with an alert, before the code is sent. Login's second
// step reads the usage mailboxd wrote in the token, under its signature, and takes only a first
// step's. A second step that answers the token it was given back is refused all the same.
func (a *api) reauth(ctx context.Context, w http.ResponseWriter, t *act, u owner, q second, s *secret) (string, func(), bool) {
	if q.Password != "" {
		return a.reauthPassword(ctx, w, t, u, q, s)
	}
	switch _, _, err := a.Issuer.Account(ctx, q.Early); {
	case err == nil:
		a.notProvisional(w, t, u, "the provisional token presented opens a session: no second step, nothing is written")
		return "", nil, false
	case !errors.Is(err, mail.ErrSession):
		a.Log.Warn("front: the provisional token could not be checked", "from", u.ip, "error", s.masked(err))
		t.refuse(w, CodeUnavailable)
		return "", nil, false
	}
	born, _, err := a.Login.LoginCode(ctx, u.address, q.Early, q.Code, false)
	// A password to change comes with a token that opens no session and serves only to change it
	// (zimbra.Store): it is dropped, never written.
	var reset *mail.PasswordReset
	switch {
	case errors.Is(err, mail.ErrCredentials):
		a.Log.Info("front: code refused by mailboxd", "from", u.ip)
		t.refuse(w, CodeCodeRefused)
		return "", nil, false
	case errors.Is(err, mail.ErrSession):
		// By mailboxd, or by Login before any call: a token not given for this step.
		a.Log.Info("front: provisional token refused", "from", u.ip)
		t.refuse(w, CodeProvisionalExpired)
		return "", nil, false
	case errors.Is(err, mail.ErrPasswordExpired) || errors.As(err, &reset):
		a.Log.Info("front: the password must be changed", "from", u.ip)
		t.refuse(w, CodePasswordExpired)
		return "", nil, false
	case err != nil:
		a.Log.Warn("front: second step failed", "from", u.ip, "error", s.masked(err))
		t.refuse(w, CodeUnavailable)
		return "", nil, false
	case born == q.Early:
		// Not a session the second step opened: it is not ended here.
		a.notProvisional(w, t, u, "the second step gave back the provisional token presented: nothing is written")
		return "", nil, false
	}
	return a.ownSession(ctx, w, t, u, born, s)
}

// reauthPassword makes the whole login itself, with the password and the code the user typed for
// this act: a session that was open before never serves. An account with no second factor is given
// a session by the password alone, which only a gateway whose grants hold an MCP secret accepts; an
// account with one gets the code step at once. The device is never trusted, the browser's address
// is passed on to mailboxd, whose lockout counts a wrong password or code.
func (a *api) reauthPassword(ctx context.Context, w http.ResponseWriter, t *act, u owner, q second, s *secret) (string, func(), bool) {
	born, err := a.Login.Login(ctx, u.address, q.Password, mail.Device{})
	var factor *mail.SecondFactor
	var reset *mail.PasswordReset
	switch {
	case err == nil:
		s.sessions = append(s.sessions, born)
		if !a.Issuer.UsesSecret() {
			// A password application needs the class of service's second factor: the account has none.
			a.logout(ctx, born, s)
			t.refuse(w, CodeNoSecondFactor)
			return "", nil, false
		}
		return a.ownSession(ctx, w, t, u, born, s)
	case errors.As(err, &factor):
		if q.Code == "" {
			a.Log.Info("front: the account asks for a code and none came", "from", u.ip)
			t.refuse(w, CodeCodeNeeded)
			return "", nil, false
		}
		born, _, err = a.Login.LoginCode(ctx, u.address, factor.Token, q.Code, false)
		switch {
		case errors.Is(err, mail.ErrCredentials):
			a.Log.Info("front: code refused by mailboxd", "from", u.ip)
			t.refuse(w, CodeCodeRefused)
			return "", nil, false
		case errors.Is(err, mail.ErrPasswordExpired) || errors.As(err, &reset):
			a.Log.Info("front: the password must be changed", "from", u.ip)
			t.refuse(w, CodePasswordExpired)
			return "", nil, false
		case err != nil:
			a.Log.Warn("front: second step failed", "from", u.ip, "error", s.masked(err))
			t.refuse(w, CodeUnavailable)
			return "", nil, false
		}
		s.sessions = append(s.sessions, born)
		return a.ownSession(ctx, w, t, u, born, s)
	case errors.Is(err, mail.ErrCredentials):
		a.Log.Info("front: password refused by mailboxd", "from", u.ip)
		t.refuse(w, CodePasswordRefused)
		return "", nil, false
	case errors.Is(err, mail.ErrTwoFactorSetup):
		a.Log.Info("front: the account must set up its second factor", "from", u.ip)
		t.refuse(w, CodeTwoFactorSetup)
		return "", nil, false
	case errors.Is(err, mail.ErrPasswordExpired) || errors.As(err, &reset):
		a.Log.Info("front: the password must be changed", "from", u.ip)
		t.refuse(w, CodePasswordExpired)
		return "", nil, false
	default:
		a.Log.Warn("front: login failed", "from", u.ip, "error", s.masked(err))
		t.refuse(w, CodeUnavailable)
		return "", nil, false
	}
}

// ownSession checks that the session a step opened is the current session's account, and ends it
// when the caller's done is called.
func (a *api) ownSession(ctx context.Context, w http.ResponseWriter, t *act, u owner, born string, s *secret) (string, func(), bool) {
	if len(s.sessions) == 0 || s.sessions[len(s.sessions)-1] != born {
		s.sessions = append(s.sessions, born)
	}
	done := func() { a.logout(ctx, born, s) }
	id, _, err := a.Issuer.Account(ctx, born)
	switch {
	case err != nil:
		a.Log.Warn("front: GetInfo of the second step failed", "from", u.ip, "error", s.masked(err))
		t.refuse(w, CodeUnavailable)
		return "", done, false
	case id != u.id:
		a.Log.Warn("front: alarm", "alarm", AlertReauthOtherAccount, "from", u.ip)
		if err := a.Audit.Record(audit.Event{Action: audit.ActionAlert, Channel: audit.ChannelWebmail, IP: u.ip,
			Account: &audit.Account{ID: u.id, Address: u.address}, Code: AlertReauthOtherAccount,
			Detail: "the second step of the login opened another account than the webmail's session; nothing is written"}); err != nil {
			a.Log.Error("front: alert not written to the audit log", "alert", AlertReauthOtherAccount, "error", logged(err))
		}
		t.refuse(w, CodeInvalid)
		return "", done, false
	}
	return born, done, true
}

// notProvisional refuses a token presented as provisional that is not one: an alert, then
// provisional_expired, so that the webmail asks the password again.
func (a *api) notProvisional(w http.ResponseWriter, t *act, u owner, detail string) {
	a.Log.Warn("front: alarm", "alarm", AlertNotProvisional, "from", u.ip)
	if err := a.Audit.Record(audit.Event{Action: audit.ActionAlert, Channel: audit.ChannelWebmail, IP: u.ip,
		Account: &audit.Account{ID: u.id, Address: u.address}, Code: AlertNotProvisional, Detail: detail}); err != nil {
		a.Log.Error("front: alert not written to the audit log", "alert", AlertNotProvisional, "error", logged(err))
	}
	t.refuse(w, CodeProvisionalExpired)
}

// logout ends a session the second step opened, in a call of its own that the request's end does
// not cut.
func (a *api) logout(ctx context.Context, session string, s *secret) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), issue.CleanupTime)
	defer cancel()
	if err := a.Login.Logout(ctx, session); err != nil {
		a.Log.Warn("front: the session of the second step could not be ended", "error", s.masked(err))
	}
}

// credentialLabel names the kind of an MCP secret, for a line of the audit log; an application password, the older kind, is not named.
func credentialLabel(g *grant.Grant) string {
	if g.UsesSecret() {
		return "the MCP secret "
	}
	return ""
}

// codeOf is the code of what refused a grant.
func codeOf(err error) string {
	switch {
	case errors.Is(err, grant.ErrDoorClosed):
		return CodeDoorClosed
	case errors.Is(err, grant.ErrNameTaken):
		return CodeNameTaken
	case errors.Is(err, grant.ErrOverCeiling):
		return CodeLifetimeOverCeiling
	case errors.Is(err, grant.ErrSharesForbidden):
		return CodeSharesForbidden
	case errors.Is(err, issue.ErrFolderNotFound):
		return CodeFolderNotFound
	case errors.Is(err, issue.ErrFolderOutside):
		return CodeFolderOutside
	case errors.Is(err, issue.ErrPerimeterEmpty):
		return CodePerimeterEmpty
	case errors.Is(err, issue.ErrLabelNotFound):
		return CodeLabelNotFound
	case errors.Is(err, core.ErrLabelNotSearchable):
		return CodeLabelUnsearchable
	case errors.Is(err, mail.ErrTooManyAppPasswords):
		return CodeTooManyAppPasswords
	case errors.Is(err, grant.ErrInvalid):
		return CodeInvalid
	case errors.Is(err, issue.ErrBusy):
		return CodeBusy
	}
	return CodeUnavailable
}

type createAnswer struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	AppPassword string    `json:"app_password"` // the name of its credential in the account
	Credential  string    `json:"credential"`   // CredentialMCP or CredentialAppPassword
	Expires     time.Time `json:"expires"`
	// Token is shown to the user once. It is not kept, here or anywhere.
	Token string `json:"token"`
}

// create writes a new grant for the session's account, as mcp grant does, once the user's code has
// opened a session of that account: the door and the name are checked before the code is sent, and
// the token is the answer. A token that cannot be handed to the webmail removes its grant.
func (a *api) create(ctx context.Context, w http.ResponseWriter, u owner, q *createRequest, r *issue.Request) {
	ctx = mail.WithClientIP(ctx, u.ip)
	s := &secret{sessions: []string{q.Session, q.Early}, code: q.Code, password: q.Password}
	r.Terms.Account, r.Terms.Address = u.id, u.address
	t, ok := a.intend(w, u, audit.Event{Action: audit.ActionGrant, Grant: &audit.Grant{Name: r.Terms.Name}, Detail: r.Asked()})
	if !ok {
		return
	}
	if err := a.Issuer.Free(u.address, u.id, r.Terms.Name); err != nil {
		code := codeOf(err)
		if code == CodeUnavailable {
			a.Log.Warn("front: the grant cannot be checked", "error", logged(err))
		}
		t.refuse(w, code)
		return
	}
	session, done, ok := a.reauth(ctx, w, t, u, q.second, s)
	if done != nil {
		defer done()
	}
	if !ok {
		return
	}
	var given string // the grant whose token the answer carries
	g, err := a.Issuer.Issue(ctx, session, r, func(tok grant.Token, g *grant.Grant) error {
		given = g.ID
		answer(w, http.StatusOK, createAnswer{ID: g.ID, Name: g.Name, AppPassword: g.AppPasswordName(), Credential: credentialOf(g), Expires: g.Expires,
			Token: tok.Reveal()})
		return http.NewResponseController(w).Flush()
	})
	switch {
	case err != nil && given != "":
		// The answer could not be handed over: Issue removed the grant, or says it could not.
		a.Log.Error("front: the token could not be handed to the webmail", "grant", given, "error", s.masked(err))
		detail := "the token could not be handed to the webmail; the grant is removed"
		if a.held(given) {
			detail = "the token could not be handed to the webmail, and the grant could not be removed: mcp revoke --id " + given
		}
		t.end(audit.Event{Result: audit.ResultError, Code: CodeUnavailable, Grant: &audit.Grant{ID: given, Name: r.Terms.Name},
			Detail: detail})
	case err != nil:
		code := codeOf(err)
		if code == CodeUnavailable {
			a.Log.Warn("front: the grant cannot be written", "error", s.masked(err))
		}
		t.refuse(w, code)
	default:
		t.end(audit.Event{Result: audit.ResultOK, Grant: &audit.Grant{ID: g.ID, Name: g.Name}, Detail: issue.Granted(g)})
		a.Log.Info("front: grant created", "grant", g.ID)
	}
}

// held says whether the store still holds a grant: what cannot be read is held.
func (a *api) held(id string) bool {
	all, _, err := a.Store.List()
	if err != nil {
		return true
	}
	for _, g := range all {
		if g.ID == id {
			return true
		}
	}
	return false
}

type renewAnswer struct {
	ID      string    `json:"id"`
	Expires time.Time `json:"expires"`
}

// renew moves the end of a live grant of the session's account, once the user's code has opened a
// session of that account; nothing else of the grant changes, its token included. The grant's
// state and its door are checked before the code is sent, and again by the store, under its lock.
// A grant of another account is answered as one that does not exist, with an alert.
func (a *api) renew(ctx context.Context, w http.ResponseWriter, u owner, q *renewRequest) {
	ctx = mail.WithClientIP(ctx, u.ip)
	s := &secret{sessions: []string{q.Session, q.Early}, code: q.Code, password: q.Password}
	life, _ := q.lifetime()
	all, _, err := a.Store.List()
	if err != nil {
		a.Log.Error("front: the grants cannot be read", "error", logged(err))
		refuse(w, http.StatusServiceUnavailable, CodeUnavailable)
		return
	}
	var g *grant.Grant
	for _, o := range all {
		if o.ID == q.ID {
			g = o
		}
	}
	switch {
	case g == nil:
		a.Log.Info("front: no grant to renew", "grant", q.ID)
		refuse(w, http.StatusNotFound, CodeGrantNotFound)
		return
	case g.Account != u.id:
		a.otherAccount(u, q.ID, "the renewal")
		refuse(w, http.StatusNotFound, CodeGrantNotFound)
		return
	}
	t, ok := a.intend(w, u, audit.Event{Action: audit.ActionRenew, Grant: &audit.Grant{ID: g.ID, Name: g.Name},
		Detail: fmt.Sprintf("%d day(s); end until then %s", q.Days, g.Expires.UTC().Format(issue.DateFormat))})
	if !ok {
		return
	}
	if state(g, a.Now(), g.Expires) != StateLive {
		t.refuse(w, CodeNotLive)
		return
	}
	door, err := a.Store.DoorFor(g.Account)
	if err != nil {
		a.Log.Error("front: the door cannot be read", "error", logged(err))
		t.refuse(w, CodeUnavailable)
		return
	}
	if !door.OpensFor(g.Account, g.Address) {
		t.refuse(w, CodeDoorClosed)
		return
	}
	if !door.MadeDuring(g.Account, g.ID) || !a.Now().Before(door.End(g)) { // the door read after the file
		t.refuse(w, CodeNotLive)
		return
	}
	now := a.Now().UTC().Truncate(time.Second)
	renewed := *g
	renewed.Expires, renewed.PeriodStart, renewed.Zone = now.Add(life), now, ""
	if err := door.Allows(&renewed); err != nil {
		t.refuse(w, codeOf(err))
		return
	}
	_, done, ok := a.reauth(ctx, w, t, u, q.second, s)
	if done != nil {
		defer done()
	}
	if !ok {
		return
	}
	g, err = a.Store.Renew(g.ID, u.id, grant.Span(life))
	switch {
	case errors.Is(err, grant.ErrNotFound) || errors.Is(err, grant.ErrOtherAccount):
		t.refuse(w, CodeGrantNotFound)
	case errors.Is(err, grant.ErrNotLive):
		t.refuse(w, CodeNotLive)
	case errors.Is(err, grant.ErrDoorClosed):
		t.refuse(w, CodeDoorClosed)
	case errors.Is(err, grant.ErrOverCeiling) || errors.Is(err, grant.ErrSharesForbidden):
		t.refuse(w, codeOf(err))
	case err != nil:
		a.Log.Error("front: the grant cannot be renewed", "grant", q.ID, "error", logged(err))
		t.refuse(w, CodeUnavailable)
	default:
		t.end(audit.Event{Result: audit.ResultOK, Detail: "end " + g.Expires.UTC().Format(issue.DateFormat)})
		a.Log.Info("front: grant renewed", "grant", g.ID)
		answer(w, http.StatusOK, renewAnswer{ID: g.ID, Expires: g.Expires})
	}
}

// otherAccount raises the alert of an act the webmail asked, on a user's session, on a grant of
// another account: nothing is touched.
func (a *api) otherAccount(u owner, id, what string) {
	a.Log.Warn("front: alarm", "alarm", AlertOtherAccount, "grant", id)
	if err := a.Audit.Record(audit.Event{Action: audit.ActionAlert, Channel: audit.ChannelWebmail, IP: u.ip,
		Account: &audit.Account{ID: u.id, Address: u.address}, Grant: &audit.Grant{ID: id}, Code: AlertOtherAccount,
		Detail: "the webmail asked, on this account's session, for " + what + " of a grant of another account; " +
			"nothing is touched"}); err != nil {
		a.Log.Error("front: alert not written to the audit log", "alert", AlertOtherAccount, "error", logged(err))
	}
}

// answer writes v as the answer.
func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func refuse(w http.ResponseWriter, status int, code string) {
	answer(w, status, map[string]string{"error": code})
}

// masked is an error as the log may keep it, with the session masked wherever it is quoted.
func masked(err error, session string) string {
	return logged(errors.New(strings.ReplaceAll(err.Error(), session, "[session]")))
}

// logged is an error as the log may keep it: valid UTF-8, bounded.
func logged(err error) string {
	s := strings.ToValidUTF8(err.Error(), "?")
	if len(s) > maxLogged {
		s = strings.ToValidUTF8(s[:maxLogged], "") + "…"
	}
	return s
}

// linkAnswer is the message a link names: its identifier in the account.
type linkAnswer struct {
	Message string `json:"message"`
}

// link opens the identifier of a link for the session's account. Nothing is written, and the
// identifier is not logged: a link that does not open is only counted.
func (a *api) link(w http.ResponseWriter, u owner, q linkRequest) {
	id, err := a.IDs.Open(opaque.Message, u.id, q.ID)
	if err != nil {
		a.Log.Info("front: a link that opens no message of the account", "from", u.ip)
		refuse(w, http.StatusNotFound, CodeLinkNotFound)
		return
	}
	answer(w, http.StatusOK, linkAnswer{Message: id})
}
