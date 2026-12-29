// SPDX-License-Identifier: AGPL-3.0-or-later

// Package acmeadmin is the console's client of the Let's Encrypt agent, fluid-ng-admin-acme
// (internal/acme, docs/admin/certificats.md, § 3.7). The agent serves it in HTTP on console.sock,
// open to the console's group only, never published by nginx.
//
// The agent judges every request: the console passes the acting administrator's Zimbra token
// (X-Admin-Token), and the agent asks Zimbra whose it is, then checks its rights on the server by
// CheckRight. The console holds no right of its own here, and the agent no token of its own.
//
// The types are the console's own: importing internal/acme would put the ACME client in the
// console's binary. A test reads the agent's answers through internal/acme's types, so that the
// names of the fields do not drift apart.
package acmeadmin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/dialect"
	"github.com/fluid-ng/modules/front/internal/httpsec"
	"github.com/fluid-ng/modules/front/internal/mailcheck"
)

// Paths of the agent's interface.
const (
	StatePath    = "/state"
	EventsPath   = "/events"
	AccountPath  = "/account"
	ControlsPath = "/checks"
	TryPath      = "/try"
	ObtainPath   = "/obtain"
	RenewPath    = "/renew"
)

// TokenHeader carries the administrator's token, as for fluid-ng-eas.
const TokenHeader = "X-Admin-Token"

// Caller is the acting administrator: their Zimbra token, which the agent checks. The agent names
// the administrator by what Zimbra says of the token, never by a name the console sends.
type Caller struct {
	Token string
}

// Reasons the agent gives with a refusal (§ 3.7), and two of the console's own.
const (
	ReasonSession     = "session"      // no token, or Zimbra refuses it: sign in again
	ReasonRight       = "right"        // a right is missing, named
	ReasonZimbra      = "zimbra"       // the rights could not be checked
	ReasonRequest     = "request"      // not a request the agent takes
	ReasonBusy        = "busy"         // another action is under way
	ReasonTerms       = "terms"        // the terms accepted are no longer those of the moment
	ReasonNoAccount   = "account"      // no account for the environment
	ReasonNames       = "names"        // the server's name does not pass the rule
	ReasonPrevious    = "previous"     // not a previous set the gestures keep
	ReasonRoute       = "route"        // the local probe of the server's name fails
	ReasonSummary     = "summary"      // the summary is not in the agent
	ReasonLimit       = "limit"        // the limit of § 6.4
	ReasonGestures    = "actions"      // a gesture failed
	ReasonACME        = "acme"         // the directory does not answer, or refuses
	ReasonChain       = "chain"        // the certificate or its chain is not what was asked
	ReasonCheck       = "verification" // ports still serve the old certificate
	ReasonChallenges  = "challenges"   // the challenge server is full
	ReasonState       = "state"        // the agent's state could not be read or written
	ReasonJournal     = "journal"      // the agent's journal no longer writes: it stops
	ReasonStop        = "stop"         // the agent stopped during the action: the step under way is cut
	ReasonMode        = "mode"         // the mode cannot be set: no record, a drift, or a withdrawal
	ReasonRead        = "read"         // the agent's journal could not be read
	ReasonUnreachable = "unreachable"  // nothing answers on the socket
	ReasonAnswer      = "answer"       // an answer the console cannot read
)

const (
	// maxMessage: the characters of the agent's message the console shows.
	maxMessage = 512
	// maxShown: the bytes of a detail, a name or an error the console shows; the agent's journal
	// cuts a detail there already.
	maxShown = 2048
	// requestTimeout: a reading is a GetInfo and a CheckRight to the local mailboxd, then a file.
	requestTimeout = 15 * time.Second
	// accountTimeout and controlsTimeout: the agent's bounds (§ 6.1, § 6.3), and the check of the
	// rights before them, 10 s at most (§ 7).
	accountTimeout  = 2*time.Minute + requestTimeout
	controlsTimeout = 5*time.Minute + requestTimeout
	// maxRequest: the agent reads at most 4 KiB of a request (§ 3.7).
	maxRequest = 4 << 10
	// CommandHeader gives back the agent's id of the request, which its journal's lines carry.
	CommandHeader = "X-Commande"
	// maxAnswer bounds what is read of an answer: 50 lines of the journal stay well under it.
	maxAnswer = 1 << 20
	// agentHost: the address is a placeholder, the transport dials the socket.
	agentHost = "http://fluid-ng-admin-acme"
)

var knownReasons = map[string]bool{
	ReasonSession: true, ReasonRight: true, ReasonZimbra: true, ReasonRequest: true, ReasonBusy: true,
	ReasonTerms: true, ReasonNoAccount: true, ReasonNames: true, ReasonPrevious: true, ReasonRoute: true,
	ReasonSummary: true, ReasonLimit: true, ReasonGestures: true, ReasonACME: true, ReasonChain: true,
	ReasonCheck: true, ReasonChallenges: true, ReasonState: true, ReasonJournal: true, ReasonRead: true,
	ReasonMode: true,
}

// Error is a refusal or a failure of the agent. Status is its HTTP status, 0 when it did not
// answer. Right is the right the agent names with a refusal for want of it. Message is the agent's,
// in French, for the administrator: clipped, printable, and escaped by the templates.
type Error struct {
	Status  int
	Reason  string
	Right   string
	Message string
	// Terms: with ReasonTerms, the terms of the moment, an https address; "" when the agent gave
	// none the console takes.
	Terms string
}

func (e *Error) Error() string {
	if e.Status == 0 {
		return "fluid-ng-admin-acme: " + e.Reason
	}
	return fmt.Sprintf("fluid-ng-admin-acme: HTTP %d, %s", e.Status, e.Reason)
}

// Refused tells a refusal (the request was judged, and said no) from a failure.
func (e *Error) Refused() bool {
	switch e.Status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusConflict:
		return true
	}
	return false
}

// ReasonOf returns the reason of an agent's error, or "".
func ReasonOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Reason
	}
	return ""
}

// RightOf returns the right an agent's refusal names, or "".
func RightOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Right
	}
	return ""
}

// MessageOf returns the agent's message, or "".
func MessageOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Message
	}
	return ""
}

// rightName keeps a right's name as the agent gives it, letters, digits and dots, or nothing: it is
// shown.
func rightName(s string) string {
	if len(s) == 0 || len(s) > 128 {
		return ""
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.') {
			return ""
		}
	}
	return s
}

// clip keeps at most n bytes of printable text, cut on a character.
func clip(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	if len(s) > n {
		s = strings.ToValidUTF8(s[:n], "")
	}
	return s
}

// message keeps the agent's message, at most maxMessage runes, marked when cut.
func message(s string) string {
	s = clip(s, 4*maxMessage)
	if r := []rune(s); len(r) > maxMessage {
		return string(r[:maxMessage]) + " […]"
	}
	return s
}

// --- What the agent says ---

// Window is the window of the restarts of LDAP and mailboxd (§ 6.10).
type Window struct {
	Hour  int `json:"hour" former:"heure"`
	Hours int `json:"hours" former:"duree"`
}

// Restart is the restart of LDAP and mailboxd that waits for the window.
type Restart struct {
	Since   time.Time `json:"since" former:"depuis"`
	Expires time.Time `json:"expires" former:"expire"`
	Cert    string    `json:"certificate,omitempty" former:"certificat"`
	Tried   time.Time `json:"tried,omitzero" former:"essaye"`
	Forced  bool      `json:"forced,omitempty" former:"force"`
	Missed  time.Time `json:"missed,omitzero" former:"manquee"`
}

// Rollback is what a failed deployment put back.
type Rollback struct {
	To          string `json:"to" former:"vers" vocab:"to"`
	Fingerprint string `json:"fingerprint,omitempty" former:"empreinte"`
	OK          bool   `json:"ok"`
}

// Checked is one port, after a gesture.
type Checked struct {
	Port        int       `json:"port"`
	Fingerprint string    `json:"fingerprint,omitempty" former:"empreinte"`
	NotAfter    time.Time `json:"not_after,omitzero" former:"fin"`
	Error       string    `json:"error,omitempty" former:"erreur"`
	OK          bool      `json:"ok"`
	Skipped     bool      `json:"skipped,omitempty" former:"ecarte"`
}

// Operation is the last action the agent ran in the background.
type Operation struct {
	Command  string    `json:"command" former:"commande"`
	Action   string    `json:"action"`
	Env      string    `json:"environment,omitempty" former:"environnement" vocab:"env"`
	Names    []string  `json:"names,omitempty" former:"noms"`
	Started  time.Time `json:"started" former:"debut"`
	Step     string    `json:"step" former:"etape" vocab:"step"`
	Ended    time.Time `json:"ended,omitzero" former:"fin"`
	Result   string    `json:"result,omitempty" former:"resultat" vocab:"result"`
	Reason   string    `json:"reason,omitempty" former:"raison" vocab:"reason"`
	Message  string    `json:"message,omitempty"`
	Cert     string    `json:"certificate,omitempty" former:"certificat"`
	Previous string    `json:"previous,omitempty" former:"precedent"`
	Rollback *Rollback `json:"rollback,omitempty" former:"retour"`
	Ports    []Checked `json:"ports,omitempty"`
}

// State is GET /etat. Renewal is the record of the agent's last certificate, nil without one.
type State struct {
	Window    Window     `json:"window" former:"fenetre"`
	Restart   *Restart   `json:"restart,omitempty" former:"redemarrage"`
	Renewal   *Renewal   `json:"renewal,omitempty" former:"renouvellement"`
	Operation *Operation `json:"operation,omitempty"`
}

// Admin is an administrator as Zimbra named them to the agent.
type Admin struct {
	Name string `json:"nom"`
	ID   string `json:"id"`
}

// Event is one line of the agent's journal (§ 7).
type Event struct {
	T          time.Time `json:"t"`
	ID         string    `json:"id"`
	Prev       string    `json:"prec"`
	Command    string    `json:"commande,omitempty"`
	Admin      *Admin    `json:"admin,omitempty"`
	Action     string    `json:"action"`
	Step       string    `json:"etape,omitempty"`
	Env        string    `json:"environnement,omitempty"`
	Names      []string  `json:"noms,omitempty"`
	Cert       string    `json:"certificat,omitempty"`
	Result     string    `json:"resultat,omitempty"`
	Code       string    `json:"code,omitempty"`
	Detail     string    `json:"detail,omitempty"`
	DurationMS int64     `json:"duree_ms,omitempty"`
}

// Events is GET /evenements: the last lines of the journal, the latest first, and how many lines
// read were not lines of the journal.
type Events struct {
	List   []Event `json:"events" former:"evenements"`
	Unread int     `json:"unreadable" former:"illisibles"`
}

// Service is the agent as the console sees it.
type Service interface {
	// Available tells whether the agent's socket is there to be asked.
	Available() bool
	State(ctx context.Context, c Caller) (State, error)
	Events(ctx context.Context, c Caller) (Events, error)
	// Account reads the account of env; an account not registered yet comes with the terms of the
	// moment, which the agent reads in the directory.
	Account(ctx context.Context, c Caller, env string) (Account, error)
	// Register registers the account of env, on the terms the administrator accepted. It returns
	// the agent's id of the request.
	Register(ctx context.Context, c Caller, r Registration) (Account, string, error)
	// Controls runs the controls before an order, and returns their summary and the agent's id of
	// the request.
	Controls(ctx context.Context, c Caller, r ControlsRequest) (Summary, string, error)
	// Order starts the dry run, "Obtenir" or "Renouveler" (action) on a summary of the controls. The
	// agent answers at once, with the operation it runs in the background, and its id of the request.
	Order(ctx context.Context, c Caller, action string, r OrderRequest) (Operation, string, error)
	// SetWindow sets the window of the restarts, and returns it as the agent kept it, with its id of
	// the request.
	SetWindow(ctx context.Context, c Caller, w Window) (Window, string, error)
	// Put starts the restart now, the reload, a self-signed certificate or the withdrawal (action).
	// The agent answers at once, with the operation it runs in the background, and its id of the
	// request.
	Put(ctx context.Context, c Caller, action string, r PutRequest) (Operation, string, error)
	// Certificates reads, by the gesture state, what a withdrawal would put in service.
	Certificates(ctx context.Context, c Caller) (Certificates, error)
	// SetMode sets the mode of the agent's certificate, and returns its record as the agent kept it,
	// with its id of the request.
	SetMode(ctx context.Context, c Caller, mode string) (Renewal, string, error)
	// MailChecks checks in DNS what the mail of a domain needs (mail.go).
	MailChecks(ctx context.Context, c Caller, domain string, key mailcheck.Record) (mailcheck.Report, error)
	// MakeDKIM makes the DKIM key of a domain that has none, and returns its public side.
	MakeDKIM(ctx context.Context, c Caller, domain string) (DKIMKey, string, error)
}

// --- The client of the socket ---

// Client speaks to the agent over console.sock.
type Client struct {
	socket string
	http   *http.Client
	// The bound of each kind of request, in its context: a reading, the account, the controls, the
	// reading of the certificates by a gesture.
	read, account, controls, certificates time.Duration
}

// New makes a client of the socket at path. Never through an HTTP proxy of the environment. Each
// request is bounded by its own context, the controls taking minutes where a reading takes seconds.
func New(path string) *Client {
	return &Client{socket: path, http: &http.Client{Transport: &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		},
		MaxIdleConns: 2, IdleConnTimeout: time.Minute,
	}}, read: requestTimeout, account: accountTimeout, controls: controlsTimeout, certificates: certificatesTimeout}
}

// Available: the socket exists. The agent may still not answer: the page says so.
func (c *Client) Available() bool {
	st, err := os.Stat(c.socket)
	return err == nil && st.Mode()&os.ModeSocket != 0
}

func (c *Client) State(ctx context.Context, caller Caller) (State, error) {
	var st State
	if _, err := c.do(ctx, c.read, http.MethodGet, StatePath, caller, nil, &st); err != nil {
		return State{}, err
	}
	if op := st.Operation; op != nil {
		op.shown()
	}
	if r := st.Renewal; r != nil {
		r.shown()
	}
	return st, nil
}

// shown keeps of an operation what the console shows: printable and bounded.
func (op *Operation) shown() {
	op.Message = message(op.Message)
	for i, n := range op.Names {
		op.Names[i] = clip(n, maxShown)
	}
	for i := range op.Ports {
		op.Ports[i].Error = clip(op.Ports[i].Error, maxShown)
	}
}

func (c *Client) Events(ctx context.Context, caller Caller) (Events, error) {
	var ev Events
	if _, err := c.do(ctx, c.read, http.MethodGet, EventsPath, caller, nil, &ev); err != nil {
		return Events{}, err
	}
	for i := range ev.List {
		e := &ev.List[i]
		e.Detail = clip(e.Detail, maxShown)
		for j, n := range e.Names {
			e.Names[j] = clip(n, maxShown)
		}
		if e.Admin != nil {
			e.Admin.Name = clip(e.Admin.Name, 256)
		}
	}
	return ev, nil
}

// do sends one request, bounded by limit, with in as its JSON body when not nil; 200 is its
// success. It returns the agent's id of the request (X-Commande), "" when the agent gave none it
// takes. The token goes in a header, never in the address; neither it nor the answer's body is ever
// put in an error, only the agent's message.
func (c *Client) do(ctx context.Context, limit time.Duration, method, path string, caller Caller, in, out any) (string, error) {
	return c.exchange(ctx, limit, http.StatusOK, method, path, caller, in, out)
}

// exchange is do, with want the one status of a success: 202 for an order, that the agent runs in
// the background.
func (c *Client) exchange(ctx context.Context, limit time.Duration, want int, method, path string, caller Caller, in, out any) (string, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return "", err
		}
		if len(b) > maxRequest {
			return "", &Error{Reason: ReasonRequest, Message: fmt.Sprintf(
				"the request is %d bytes, and the agent reads only %d: fewer names, or shorter names", len(b), maxRequest)}
		}
		body = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, agentHost+path, body)
	if err != nil {
		return "", err
	}
	req.Header.Set(TokenHeader, caller.Token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := httpsec.Do(c.http, req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", &Error{Reason: ReasonUnreachable}
	}
	defer res.Body.Close()
	command := res.Header.Get(CommandHeader)
	if !commandID.MatchString(command) {
		command = ""
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	if err != nil && ctx.Err() != nil {
		return command, ctx.Err()
	}
	if err != nil || len(raw) > maxAnswer {
		return command, &Error{Status: res.StatusCode, Reason: ReasonAnswer}
	}
	if res.StatusCode == want {
		if dialect.Unmarshal(raw, out, dialect.Both, false) != nil {
			return command, &Error{Status: res.StatusCode, Reason: ReasonAnswer}
		}
		return command, nil
	}
	var refusal struct {
		Reason  string `json:"reason" former:"raison" vocab:"reason"`
		Right   string `json:"right" former:"droit"`
		Message string `json:"message"`
		Terms   string `json:"terms" former:"conditions"`
	}
	if dialect.Unmarshal(raw, &refusal, dialect.Both, false) != nil || !knownReasons[refusal.Reason] {
		return command, &Error{Status: res.StatusCode, Reason: ReasonAnswer}
	}
	e := &Error{Status: res.StatusCode, Reason: refusal.Reason, Message: message(refusal.Message)}
	switch refusal.Reason {
	case ReasonRight:
		e.Right = rightName(refusal.Right)
	case ReasonTerms:
		e.Terms = TermsURL(refusal.Terms)
	}
	return command, e
}

// commandID: the agent's ids, 9 random bytes in hexadecimal.
var commandID = regexp.MustCompile(`^[0-9a-f]{18}$`)

// TermsURL keeps an address of terms the console may show as a link: https, with a host, printable,
// 2048 bytes at most. Anything else is "".
func TermsURL(s string) string {
	if len(s) > maxShown || clip(s, maxShown) != s || strings.ContainsAny(s, " \"'<>\\`") {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Opaque != "" {
		return ""
	}
	return s
}
