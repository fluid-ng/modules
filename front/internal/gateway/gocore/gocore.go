// SPDX-License-Identifier: AGPL-3.0-or-later

// Package gocore is the gateway's way to the Go core: the socket the core gives the gateway, where it
// serves the gateway's paths and a JMAP narrowed to methods that read, on the one account of each
// token. It gives the door what soapcore gives it on Zimbra: a login with a gateway secret, the
// mailbox its token opens, the token's end and the secret's retirement. It sends no method that
// writes, and the socket would refuse one.
//
// The core's identifiers are JMAP's (uuids): they never reach a client, the tools seal them first.
// A mailbox shared with the account is another account, which the socket refuses: Folders gives no
// mounted folder, and a search never reaches another account's mail.
package gocore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/httpsec"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Config is how the gateway reaches the core.
type Config struct {
	// Socket is the absolute path of the core's socket for the gateway (ZCSNG_GATEWAY_SOCKET on the
	// core's side).
	Socket string
	// Timeout bounds one request. Zero: 15 seconds.
	Timeout time.Duration
	// Log is the process log. Nil: nothing is told.
	Log *slog.Logger
}

// Core opens mailboxes on the core.
type Core struct {
	http *http.Client
	log  *slog.Logger
}

// origin is the address the requests name: the socket is the way, the host is not read.
const origin = "http://core"

// The bounds of an answer: a token and its date, an error type, a JMAP session, a JMAP answer.
const (
	maxSmall  = 64 << 10
	maxAnswer = 16 << 20
	maxToken  = 4096
)

// New checks the configuration and builds a core.
func New(cfg Config) (*Core, error) {
	if !filepath.IsAbs(cfg.Socket) || filepath.Clean(cfg.Socket) != cfg.Socket {
		return nil, fmt.Errorf("gocore: the core's socket is an absolute path: %q", cfg.Socket)
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	socket := cfg.Socket
	t := &http.Transport{
		Proxy: nil, // nothing of a token or a secret goes anywhere but the socket
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
		MaxIdleConns:        16,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     90 * time.Second,
	}
	return &Core{log: cfg.Log, http: &http.Client{Timeout: timeout, Transport: t,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// refusal is the core's answer to a request it refused: its status and its type ({"error": type}).
type refusal struct {
	path   string
	status int
	kind   string
}

func (r *refusal) Error() string {
	if r.kind == "" {
		return fmt.Sprintf("gocore: %s: HTTP %d", r.path, r.status)
	}
	return fmt.Sprintf("gocore: %s: HTTP %d, %s", r.path, r.status, r.kind)
}

// client is the address the core writes in its log for a request: the client's, as the gateway
// attached it to the context, or "::" when it has none. The core asks it on every request and
// uses it for its log only.
func client(ctx context.Context) string {
	if ip := mail.ClientIP(ctx); ip != "" {
		return ip
	}
	return "::"
}

// do sends one request to the socket: body, when not nil, is JSON; token goes in Bearer when not
// "". It returns the answer of a 2xx, at most `most` bytes; any other status is a *refusal, its type
// read from the body. A failure to reach the core, or a deadline, is core.ErrUnavailable.
func (c *Core) do(ctx context.Context, verb, path, token string, body []byte, most int64) ([]byte, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, verb, origin+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Real-IP", client(ctx))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := httpsec.Do(c.http, req)
	if err != nil {
		return nil, unavailable(ctx, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, most+1))
	if err != nil {
		return nil, unavailable(ctx, err)
	}
	if res.StatusCode/100 != 2 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		kind := e.Error
		if len(kind) > 32 || !printable(kind) {
			kind = ""
		}
		return nil, &refusal{path: path, status: res.StatusCode, kind: kind}
	}
	if int64(len(raw)) > most {
		return nil, fmt.Errorf("%w: %s: an answer of more than %d bytes", core.ErrUnavailable, path, most)
	}
	return raw, nil
}

func unavailable(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%w: %w", core.ErrUnavailable, ctx.Err())
	}
	return fmt.Errorf("%w: %w", core.ErrUnavailable, err)
}

// printable says whether s is printable ASCII without a space: a string, or bytes, which are read
// where they are, never copied into a string that could not be cleared.
func printable[S ~string | ~[]byte](s S) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// Login refuses at once: an application password opens nothing on the core's socket. A gateway
// on the core holds gateway secrets (LoginSecret). password is cleared.
func (c *Core) Login(_ context.Context, _ string, password []byte) (string, error) {
	clear(password)
	return "", fmt.Errorf("%w: the core's socket takes no application password", core.ErrLoginRefused)
}

// LoginSecret opens the account of that address with one of its gateway secrets (/gateway/auth)
// and returns the gateway token, which lasts five minutes. The core finds the secret by its hash:
// name is not sent. secret is cleared, and so is the body that carried it.
//
// The core answers « invalid » to everything wrong, and then the account's state: « disabled »
// refuses the login (ErrLoginRefused), as an account that cannot be used does on Zimbra;
// « unavailable » and « busy » are ErrUnavailable.
func (c *Core) LoginSecret(ctx context.Context, address, _ string, secret []byte) (string, error) {
	defer clear(secret)
	if address == "" || len(address) > 254 || !utf8.ValidString(address) || len(secret) == 0 || len(secret) > 256 ||
		!printable(secret) || bytes.ContainsAny(secret, `"\`) {
		return "", core.ErrLoginRefused
	}
	addr, err := json.Marshal(address)
	if err != nil {
		return "", core.ErrLoginRefused
	}
	body := make([]byte, 0, 64+len(addr)+len(secret))
	body = append(body, `{"address":`...)
	body = append(body, addr...)
	body = append(body, `,"secret":"`...)
	body = append(body, secret...)
	body = append(body, `"}`...)
	defer clear(body)
	raw, err := c.do(ctx, http.MethodPost, "/gateway/auth", "", body, maxSmall)
	var r *refusal
	if errors.As(err, &r) {
		switch r.kind {
		case "invalid", "disabled":
			return "", fmt.Errorf("%w (%s)", core.ErrLoginRefused, r.kind)
		case "unavailable", "busy":
			return "", fmt.Errorf("%w: %w", core.ErrUnavailable, err)
		}
		return "", err
	}
	if err != nil {
		return "", err
	}
	var a struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &a); err != nil || !tokenShape(a.Token) {
		return "", fmt.Errorf("%w: /gateway/auth: no token, or of an unexpected shape", core.ErrUnavailable)
	}
	return a.Token, nil
}

// tokenShape is a token the core gives: printable, without what would end a header's value.
func tokenShape(t string) bool {
	return t != "" && len(t) <= maxToken && printable(t) && !strings.ContainsAny(t, `;,"\`)
}

// Logout ends a gateway token (/gateway/logout), when the door forgets it. A token the core no
// longer knows is already ended.
func (c *Core) Logout(ctx context.Context, token string) error {
	_, err := c.do(ctx, http.MethodPost, "/gateway/logout", token, nil, maxSmall)
	var r *refusal
	if errors.As(err, &r) && r.status == http.StatusUnauthorized {
		return nil
	}
	return err
}

// Retire removes the gateway secret the token comes from, with its tokens, this one included
// (/gateway/retire). The core says neither whether the secret was there nor when it was made:
// the retirement is Listed, without a date. A token the core no longer knows is ErrSession; a
// token that comes from no secret is the core's refusal « scope ». name is not sent: the token
// names the secret.
func (c *Core) Retire(ctx context.Context, token, _ string) (core.Retirement, error) {
	_, err := c.do(ctx, http.MethodPost, "/gateway/retire", token, nil, maxSmall)
	var r *refusal
	if errors.As(err, &r) && r.status == http.StatusUnauthorized {
		return core.Retirement{}, core.ErrSession
	}
	if err != nil {
		return core.Retirement{}, err
	}
	return core.Retirement{Listed: true}, nil
}

// The core's refusals of a new secret that the command tells apart, beside core.ErrLoginRefused and
// core.ErrUnavailable.
var (
	// ErrCode: the account has a second factor, and its code is missing or wrong.
	ErrCode = errors.New("gocore: the account asks its code")
	// ErrBlocked: too many wrong codes, the account's second factor is blocked for a while.
	ErrBlocked = errors.New("gocore: the account's code is blocked for a while")
	// ErrEnrol: the account must set its second factor up before anything else.
	ErrEnrol = errors.New("gocore: the account must set its second factor up first")
	// ErrNameTaken: the account has an application password or a gateway secret of that name.
	ErrNameTaken = errors.New("gocore: the account has a secret of that name already")
	// ErrName: a name the core does not take for a secret.
	ErrName = errors.New("gocore: the core does not take that name for a secret")
)

// maxSecret bounds a secret's value, as LoginSecret takes it.
const maxSecret = 256

// NewSecret makes a gateway secret of that name in the account of that address, with the account's
// password, and its code when it has a second factor (/gateway/secrets), and gives its value, once.
// The core checks the password as at any login, its locks included, and asks the code of an
// account that has a second factor: ErrCode when it is missing or wrong.
//
// password and code are cleared, and so are the body that carried them and the answer that carried
// the value: the value is read from the answer's bytes, never made a string, and only the caller
// holds it then. An answer in another layout than the core's ({"secret":"…"}) gives no secret.
func (c *Core) NewSecret(ctx context.Context, address, name string, password, code []byte) ([]byte, error) {
	defer clear(password)
	defer clear(code)
	if address == "" || len(address) > 254 || !utf8.ValidString(address) || !utf8.Valid(password) || !utf8.Valid(code) {
		return nil, core.ErrLoginRefused
	}
	addr, err := json.Marshal(address)
	if err != nil {
		return nil, core.ErrLoginRefused
	}
	named, err := json.Marshal(name)
	if err != nil || !utf8.ValidString(name) {
		return nil, ErrName
	}
	body := make([]byte, 0, 64+len(addr)+len(named)+2*len(password)+len(code))
	body = append(body, `{"address":`...)
	body = append(body, addr...)
	body = append(body, `,"name":`...)
	body = append(body, named...)
	body = append(body, `,"password":`...)
	body = appendString(body, password)
	if len(code) > 0 {
		body = append(body, `,"code":`...)
		body = appendString(body, code)
	}
	body = append(body, '}')
	defer clear(body)
	raw, err := c.do(ctx, http.MethodPost, "/gateway/secrets", "", body, maxSmall)
	defer clear(raw)
	var r *refusal
	if errors.As(err, &r) {
		switch r.kind {
		case "invalid", "disabled":
			return nil, fmt.Errorf("%w (%s)", core.ErrLoginRefused, r.kind)
		case "code":
			return nil, ErrCode
		case "blocked":
			return nil, ErrBlocked
		case "enrol":
			return nil, ErrEnrol
		case "taken":
			return nil, ErrNameTaken
		case "name":
			return nil, ErrName
		case "unavailable", "busy":
			return nil, fmt.Errorf("%w: %w", core.ErrUnavailable, err)
		}
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	v, ok := bytes.CutPrefix(bytes.TrimSuffix(raw, []byte("\n")), []byte(`{"secret":"`))
	if ok {
		v, ok = bytes.CutSuffix(v, []byte(`"}`))
	}
	if !ok || len(v) == 0 || len(v) > maxSecret || !printable(v) || bytes.ContainsAny(v, `"\`) {
		// The secret may have been made all the same: nobody has its value, and it opens nothing.
		return nil, fmt.Errorf("%w: /gateway/secrets: no secret, or of an unexpected shape", core.ErrUnavailable)
	}
	return bytes.Clone(v), nil
}

// appendString appends s to dst as a JSON string, s being valid UTF-8: the quotation mark, the
// reverse solidus and the controls escaped, the rest as it is. No copy of s is made but in dst.
func appendString(dst, s []byte) []byte {
	const hex = "0123456789abcdef"
	dst = append(dst, '"')
	for _, b := range s {
		switch {
		case b == '"' || b == '\\':
			dst = append(dst, '\\', b)
		case b < 0x20 || b == 0x7f:
			dst = append(dst, '\\', 'u', '0', '0', hex[b>>4], hex[b&15])
		default:
			dst = append(dst, b)
		}
	}
	return append(dst, '"')
}

// session is what Open reads of the JMAP session.
type session struct {
	Accounts map[string]struct {
		Name string `json:"name"`
	} `json:"accounts"`
	Username string `json:"username"`
}

// readSession reads the JMAP session the token opens, and its one account: the socket shows no
// other. A token the core refuses is ErrSession; a session of no account, or of more than one,
// ErrWrongAccount.
func (c *Core) readSession(ctx context.Context, token string) (id, username string, err error) {
	raw, err := c.do(ctx, http.MethodGet, "/jmap/session", token, nil, maxSmall)
	var r *refusal
	if errors.As(err, &r) && r.status == http.StatusUnauthorized {
		return "", "", core.ErrSession
	}
	if err != nil {
		return "", "", err
	}
	var s session
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", "", fmt.Errorf("%w: /jmap/session: unreadable answer", core.ErrUnavailable)
	}
	if len(s.Accounts) != 1 {
		return "", "", core.ErrWrongAccount
	}
	for k := range s.Accounts {
		id = k
	}
	if !validID(id) {
		return "", "", core.ErrWrongAccount
	}
	return id, s.Username, nil
}

// Account is the account the token opens: its identifier and its address, as the session names
// them. The issuer learns there which account a secret it just made opens.
func (c *Core) Account(ctx context.Context, token string) (id, address string, err error) {
	return c.readSession(ctx, token)
}

// Open reads the JMAP session the token opens, and checks it is the grant's account, and that
// one alone: the socket shows no other. A token the core refuses is ErrSession.
func (c *Core) Open(ctx context.Context, token, accountID string) (*Mailbox, error) {
	id, username, err := c.readSession(ctx, token)
	if err != nil {
		return nil, err
	}
	if id != accountID {
		return nil, core.ErrWrongAccount
	}
	return &Mailbox{core: c, token: token, account: core.Account{ID: accountID, Address: username}}, nil
}

// Mailbox is one account's mailbox, opened with a gateway token.
type Mailbox struct {
	core    *Core
	token   string
	account core.Account
	lost    atomic.Bool
}

// Account is the account the token opened.
func (m *Mailbox) Account() core.Account { return m.account }

// Location is UTC: the session does not give the account's time zone.
func (m *Mailbox) Location() *time.Location { return time.UTC }

// SessionLost says the core refused the token during a call.
func (m *Mailbox) SessionLost() bool { return m.lost.Load() }

// PasswordChanged is "": the core ends the gateway's secrets and tokens itself when the password
// changes, and the grant seals no date.
func (m *Mailbox) PasswordChanged() string { return "" }
