// SPDX-License-Identifier: AGPL-3.0-or-later

// Package soapcore is the gateway's core over mailboxd's SOAP API. It is the only place that knows
// Zimbra: the application password and the MTA authentication port (7073), the search language,
// the folder tree and the message parts. The tools see core shapes only.
//
// A mailbox is opened with a Zimbra token that Login obtained on 7073 with the grant's application
// password. The token opens the whole account: the perimeter lives in the tools, which add it to
// every search and check every result again. soapcore adds it to the query it writes, and refuses
// to write one without it.
//
// The client sends the SOAP requests of a closed list, and refuses any other before it writes
// anything to the network: it reads, and does nothing else with the session an application password
// opens. The list and the client of mailboxd are held in package wire, the only way this package has
// to mailboxd: a request off the list cannot be named here (wire.Client.Read), and nothing else of
// zimbra.Client is in reach. The core is given a client of the lists (Config.Mail), never the client
// of mailboxd under it. Beside them, the parts of a message come from the content servlet
// (wire.Client.Download), a GET whose path and parameters the client writes itself. One function
// alone, Retire, sends two requests more (wire.Client.SendRetiring): the account's list of
// application passwords and the revocation of one, for the door to remove the application password
// of a grant it kills.
package soapcore

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/soapcore/wire"
	"github.com/fluid-ng/modules/front/internal/httpsec"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

// ErrNotAllowed says the client was asked a request that is not on its list: nothing was sent.
var ErrNotAllowed = wire.ErrNotAllowed

// ErrSession says mailboxd refused the token. The door forgets the token and logs in again, once.
var ErrSession = core.ErrSession

// ErrLoginRefused says 7073 refused the application password or its account: the password
// revoked, the account's second factor turned off, an account that cannot be used. An account that
// cannot be used ends the grant, whatever step refuses it; the user then creates new tokens.
var ErrLoginRefused = core.ErrLoginRefused

// ErrWrongAccount says a token opened another account than the grant's: never expected, so the
// door raises an alarm.
var ErrWrongAccount = core.ErrWrongAccount

// Config is how the gateway reaches mailboxd.
type Config struct {
	// Mail is the client of the lists over the front's way to mailboxd (wire.New), for every call but
	// the login.
	Mail *wire.Client
	// AuthURL is the MTA authentication port, https://127.0.0.1:7073 by default. It must be on
	// the loopback: the application password never leaves the machine.
	AuthURL string
	// AuthTLS trusts 7073's certificate. Nil: the system's authorities.
	AuthTLS *tls.Config
	// Timeout bounds one login. Zero: 15 seconds.
	Timeout time.Duration
	// Log is the process log: it is told, once per zone, of an account's time zone that the gateway
	// does not know, whose dates then go in UTC. Nil: not told.
	Log *slog.Logger
}

// Core opens mailboxes.
type Core struct {
	mail     *wire.Client // the only way to mailboxd
	authURL  string
	authHTTP *http.Client
	log      *slog.Logger

	zonesMu sync.Mutex
	zones   map[string]bool // the unknown zones already told, maxZones at most, and one more

	slotsMu sync.Mutex
	slots   map[string]*slots // the places of the header reads, by account with a call reading
}

// maxZones bounds the unknown zones told: an account chooses its own, and could choose many.
// maxZoneName bounds the name written: it is the account's text.
const (
	maxZones    = 32
	maxZoneName = 64
)

// New checks the configuration and builds a core.
func New(cfg Config) (*Core, error) {
	if cfg.Mail == nil {
		return nil, errors.New("soapcore: no client for mailboxd")
	}
	authURL := cfg.AuthURL
	if authURL == "" {
		authURL = "https://127.0.0.1:7073"
	}
	u, err := url.Parse(authURL)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" ||
		u.Fragment != "" || !loopback(u.Hostname()) {
		return nil, fmt.Errorf("soapcore: the authentication address must be https on the loopback, without a path: %q", authURL)
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	tc := cfg.AuthTLS
	if tc == nil {
		tc = &tls.Config{MinVersion: tls.VersionTLS12}
	} else {
		tc = tc.Clone()
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil // a proxy from the environment must never see an application password
	t.TLSClientConfig = tc
	return &Core{
		mail:    cfg.Mail,
		log:     cfg.Log,
		zones:   map[string]bool{},
		slots:   map[string]*slots{},
		authURL: strings.TrimRight(authURL, "/"),
		authHTTP: &http.Client{Timeout: timeout, Transport: zimbra.WithHost(t, tc.ServerName),
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// maxToken bounds a Zimbra token: they weigh a few hundred bytes.
const maxToken = 4096

// Login sends AuthRequest to 7073 with an application password and returns the Zimbra token. The
// request is written by hand into a buffer that is cleared once sent, and password is cleared too:
// the plain application password lives no longer than the call. Copies the HTTP and TLS layers
// make on their way are out of reach; they are not kept either.
//
// A token that still asks for a second factor is refused: only a full token reaches the tools,
// and a provisional one never does.
func (c *Core) Login(ctx context.Context, address string, password []byte) (string, error) {
	defer clear(password)
	if address == "" || len(address) > 254 || !utf8.ValidString(address) || len(password) == 0 || len(password) > 256 {
		return "", ErrLoginRefused
	}
	body := make([]byte, 0, 512)
	body = append(body, `{"Header":{"context":{"_jsns":"urn:zimbra","userAgent":{"name":"fluid-ng gateway"}}},`...)
	body = append(body, `"Body":{"AuthRequest":{"_jsns":"urn:zimbraAccount","account":{"by":"name","_content":`...)
	body = appendJSONString(body, []byte(address))
	body = append(body, `},"password":{"_content":`...)
	body = appendJSONString(body, password)
	body = append(body, `}}}}`...)
	defer clear(body)
	return c.authenticate(ctx, body, "AuthRequest", "AuthRequest", "AuthResponse")
}

// LoginSecret sends McpAuthRequest to 7073 with the secret of an MCP access, and returns the Zimbra
// token, which lasts five minutes. The secret is what the access holds instead of an application
// password: it opens no other door of Zimbra, and the account needs neither a second factor nor a
// class of service that offers application passwords. name is the name it was made under; secret
// is cleared, as the password of Login is.
func (c *Core) LoginSecret(ctx context.Context, address, name string, secret []byte) (string, error) {
	defer clear(secret)
	if address == "" || len(address) > 254 || !utf8.ValidString(address) || name == "" || len(name) > 256 ||
		!utf8.ValidString(name) || len(secret) == 0 || len(secret) > 256 {
		return "", ErrLoginRefused
	}
	body := make([]byte, 0, 512)
	body = append(body, `{"Header":{"context":{"_jsns":"urn:zimbra","userAgent":{"name":"fluid-ng gateway"}}},`...)
	body = append(body, `"Body":{"McpAuthRequest":{"_jsns":"urn:zimbraAccount","account":`...)
	body = appendJSONString(body, []byte(address))
	body = append(body, `,"name":`...)
	body = appendJSONString(body, []byte(name))
	body = append(body, `,"secret":`...)
	body = appendJSONString(body, secret)
	body = append(body, `}}}`...)
	defer clear(body)
	return c.authenticate(ctx, body, "McpAuthRequest", "McpAuthRequest", "McpAuthResponse")
}

// authenticate posts the body of an authentication request to 7073 and reads the token of its
// answer: the request is named by its path and the answer by its element. Every fault of the
// account refuses the login.
func (c *Core) authenticate(ctx context.Context, body []byte, path, label, response string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.authURL+"/service/admin/soap/"+path, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	if ip := mail.ClientIP(ctx); ip != "" {
		req.Header.Set("X-Forwarded-For", ip)
	}
	res, err := httpsec.Do(c.authHTTP, req)
	if err != nil {
		return "", unavailable(ctx, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return "", unavailable(ctx, err)
	}
	var rep struct {
		Body map[string]json.RawMessage
	}
	if err := json.Unmarshal(raw, &rep); err != nil {
		return "", fmt.Errorf("%w: %s: HTTP %d, unreadable answer", core.ErrUnavailable, label, res.StatusCode)
	}
	if f, ok := rep.Body["Fault"]; ok {
		var fault struct {
			Detail struct{ Error struct{ Code string } }
		}
		if err := json.Unmarshal(f, &fault); err != nil {
			return "", fmt.Errorf("%w: %s: HTTP %d, unreadable answer", core.ErrUnavailable, label, res.StatusCode)
		}
		code := fault.Detail.Error.Code
		// Every fault of the account refuses the login, maintenance included: without an admin
		// account the gateway cannot tell an ordinary maintenance, a mailbox being moved, from
		// another state, and it closes by default.
		if strings.HasPrefix(code, "account.") {
			return "", fmt.Errorf("%w (%s)", ErrLoginRefused, code)
		}
		return "", fmt.Errorf("%w: %s: %s", core.ErrUnavailable, label, code)
	}
	r, ok := rep.Body[response]
	if !ok {
		return "", fmt.Errorf("%w: %s: no answer", core.ErrUnavailable, label)
	}
	var a struct {
		AuthToken             json.RawMessage `json:"authToken"`
		TwoFactorAuthRequired json.RawMessage `json:"twoFactorAuthRequired"`
	}
	if err := json.Unmarshal(r, &a); err != nil {
		return "", fmt.Errorf("%w: %s: no answer", core.ErrUnavailable, label)
	}
	if a.TwoFactorAuthRequired != nil && textOf(a.TwoFactorAuthRequired) != "false" {
		return "", fmt.Errorf("%w: a second factor is still asked", ErrLoginRefused)
	}
	token, ok := oneText(a.AuthToken)
	if !ok || !tokenShape(token) {
		return "", fmt.Errorf("%w: %s: no token, or of an unexpected shape", core.ErrUnavailable, label)
	}
	return token, nil
}

// textOf reads an element's text in Zimbra's JSON, whichever form it takes: a value, an object
// with _content, or a list of them (the first). Anything else is "".
func textOf(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	for range 3 {
		switch x := v.(type) {
		case string:
			return x
		case bool:
			return fmt.Sprint(x)
		case map[string]any:
			v = x["_content"]
		case []any:
			if len(x) == 0 {
				return ""
			}
			v = x[0]
		default:
			return ""
		}
	}
	return ""
}

// oneText reads a text that must be there once: a string, an object with _content, or a list of
// exactly one.
func oneText(raw json.RawMessage) (string, bool) {
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		if len(list) != 1 {
			return "", false
		}
		raw = list[0]
	}
	var obj struct {
		Content *string `json:"_content"`
	}
	if json.Unmarshal(raw, &obj) == nil && obj.Content != nil {
		return *obj.Content, true
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, true
	}
	return "", false
}

// tokenShape: printable ASCII without spaces, bounded. The token goes back into a header and a
// cookie.
func tokenShape(t string) bool {
	if t == "" || len(t) > maxToken {
		return false
	}
	for i := 0; i < len(t); i++ {
		if t[i] <= ' ' || t[i] >= 0x7f || t[i] == ';' || t[i] == ',' || t[i] == '"' || t[i] == '\\' {
			return false
		}
	}
	return true
}

// appendJSONString writes s as a JSON string, without going through a string: the password stays
// in buffers that are cleared.
func appendJSONString(b, s []byte) []byte {
	const hex = "0123456789abcdef"
	b = append(b, '"')
	for _, c := range s {
		switch {
		case c == '"' || c == '\\':
			b = append(b, '\\', c)
		case c < 0x20 || c == 0x7f:
			b = append(b, '\\', 'u', '0', '0', hex[c>>4], hex[c&0xf])
		default:
			b = append(b, c)
		}
	}
	return append(b, '"')
}

// Logout ends a Zimbra token, when the door forgets it. A token already refused is already ended.
func (c *Core) Logout(ctx context.Context, token string) error {
	err := c.mail.Read(ctx, token, wire.EndSession, map[string]any{"logoff": true}, nil)
	if errors.Is(err, mail.ErrSession) {
		return nil
	}
	return translate(ctx, err)
}

// Open opens the mailbox a token gives, and checks it is the grant's account. It reads the
// account's time zone, and the date of its last password change, as GetInfo writes it.
func (c *Core) Open(ctx context.Context, token, accountID string) (*Mailbox, error) {
	var rep struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Prefs struct {
			Attrs map[string]json.RawMessage `json:"_attrs"`
		} `json:"prefs"`
		Attrs struct {
			Attrs map[string]json.RawMessage `json:"_attrs"`
		} `json:"attrs"`
	}
	err := c.mail.Read(ctx, token, wire.GetInfo, map[string]any{"sections": "prefs,attrs", "rights": ""}, &rep)
	if err != nil {
		return nil, translate(ctx, err)
	}
	if rep.ID == "" || rep.ID != accountID {
		return nil, ErrWrongAccount
	}
	loc := time.UTC
	if id := single(rep.Prefs.Attrs["zimbraPrefTimeZoneId"]); id != "" {
		if l, err := accountZone(id); err == nil {
			loc = l
		} else {
			c.unknownZone(id)
		}
	}
	return &Mailbox{core: c, token: token, account: core.Account{ID: rep.ID, Address: rep.Name}, loc: loc,
		passwordChanged: single(rep.Attrs.Attrs["zimbraPasswordModifiedTime"])}, nil
}

// accountZone loads an account's time zone by its name. Local names the machine's zone, not the
// account's: it is unknown, as a name the zone database lacks.
func accountZone(id string) (*time.Location, error) {
	if id == "Local" {
		return nil, errors.New("soapcore: the machine's time zone")
	}
	return time.LoadLocation(id)
}

// unknownZone tells the process log that the dates of an account in this zone go in UTC: once per
// zone, for maxZones zones, then once that the next ones are no longer told.
func (c *Core) unknownZone(id string) {
	if c.log == nil {
		return
	}
	c.zonesMu.Lock()
	defer c.zonesMu.Unlock()
	if c.zones[id] || len(c.zones) > maxZones {
		return
	}
	c.zones[id] = true
	if len(c.zones) > maxZones {
		c.log.Warn("soapcore: more unknown time zones, no longer told", "told", maxZones)
		return
	}
	// The name comes from JSON, valid UTF-8; cut, it is made so again.
	name := id
	if len(name) > maxZoneName {
		name = strings.ToValidUTF8(name[:maxZoneName], "") + "…"
	}
	c.log.Warn("soapcore: unknown time zone, its accounts' dates in UTC", "zone", name)
}

// single reads an attribute that Zimbra writes as a string, or as a list when it has several values.
func single(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var l []string
	if json.Unmarshal(raw, &l) == nil && len(l) > 0 {
		return l[0]
	}
	return ""
}

// ErrStillListed says the account's list still has an application password after its revocation.
var ErrStillListed = errors.New("soapcore: the application password is still in the account's list")

// Retirement is what Retire found of an application password: Created is its dc in the account's
// list, and the revocation is the removal.
type Retirement = core.Retirement

// Retire removes one of the account's application passwords by its name, with a token of the
// account, then reads the list again. It sends the account's list, the revocation, and the list
// again, and nothing else. A name the list does not have is not revoked: there is nothing to
// retire. A name still listed after the revocation is ErrStillListed; a list refused to the session
// after it is not an error, the revocation having been accepted: Unverified. The door calls it for a grant
// it kills, with that grant's own name and the session its application password just opened.
func (c *Core) Retire(ctx context.Context, token, name string) (Retirement, error) {
	list := func() (map[string]time.Time, error) {
		var rep struct {
			List json.RawMessage `json:"appSpecificPasswords"`
		}
		if err := c.mail.SendRetiring(ctx, token, wire.GetAppPasswords, nil, &rep); err != nil {
			return nil, translate(ctx, err)
		}
		return appPasswords(rep.List)
	}
	var r Retirement
	before, err := list()
	if err != nil {
		return r, err
	}
	if r.Created, r.Listed = before[name]; !r.Listed {
		return r, nil
	}
	if err := c.mail.SendRetiring(ctx, token, wire.RevokeAppPassword, map[string]any{"appName": name}, nil); err != nil {
		return r, translate(ctx, err)
	}
	after, err := list()
	if errors.Is(err, ErrSession) {
		r.Unverified = true
		return r, nil
	}
	if err != nil {
		return r, err
	}
	if _, still := after[name]; still {
		return r, ErrStillListed
	}
	return r, nil
}

// appPasswords reads the account's list of application passwords, by name: one element, or a list
// of one, as Zimbra writes either. A creation date is in milliseconds, a number or its text; one
// that cannot be read is zero.
func appPasswords(raw json.RawMessage) (map[string]time.Time, error) {
	type list struct {
		Data []struct {
			Name    string          `json:"appName"`
			Created json.RawMessage `json:"created"`
		} `json:"passwordData"`
	}
	var one list
	switch {
	case len(raw) > 0 && raw[0] == '[':
		var l []list
		if err := json.Unmarshal(raw, &l); err != nil {
			return nil, fmt.Errorf("soapcore: the list of application passwords: %w", err)
		}
		if len(l) > 0 {
			one = l[0]
		}
	case len(raw) > 0:
		if err := json.Unmarshal(raw, &one); err != nil {
			return nil, fmt.Errorf("soapcore: the list of application passwords: %w", err)
		}
	}
	out := make(map[string]time.Time, len(one.Data))
	for _, d := range one.Data {
		var created time.Time
		if ms, err := strconv.ParseInt(strings.Trim(string(d.Created), `"`), 10, 64); err == nil && ms > 0 {
			created = time.UnixMilli(ms).UTC()
		}
		out[d.Name] = created
	}
	return out, nil
}

// translate turns the client's errors into the core's. The tools answer an item that does not
// exist and an item they may not see in the same way: Zimbra's PERM_DENIED is not found too.
func translate(ctx context.Context, err error) error {
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return fmt.Errorf("%w: %w", core.ErrUnavailable, ctx.Err())
	case errors.Is(err, mail.ErrNotFound), errors.Is(err, mail.ErrRefused):
		return core.ErrNotFound
	case errors.Is(err, mail.ErrSession):
		return ErrSession
	case errors.Is(err, mail.ErrUnreached), errors.Is(err, zimbra.ErrFirewall):
		return fmt.Errorf("%w: %w", core.ErrUnavailable, err)
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return fmt.Errorf("%w: %w", core.ErrUnavailable, err)
	}
	return err
}

func unavailable(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%w: %w", core.ErrUnavailable, ctx.Err())
	}
	return fmt.Errorf("%w: %w", core.ErrUnavailable, err)
}

// Mailbox is one account's mailbox, opened with a token.
type Mailbox struct {
	core            *Core
	token           string
	account         core.Account
	loc             *time.Location
	passwordChanged string
	lost            atomic.Bool
}

// Account is the account the token opened.
func (m *Mailbox) Account() core.Account { return m.account }

// Location is the account's time zone, UTC when it has none Go knows.
func (m *Mailbox) Location() *time.Location { return m.loc }

// PasswordChanged is the date of the account's last password change, zimbraPasswordModifiedTime,
// as GetInfo wrote it when the mailbox opened: never read as a date, compared as it is. "": GetInfo
// gave none.
func (m *Mailbox) PasswordChanged() string { return m.passwordChanged }

// SessionLost says mailboxd refused the token during a call: the tools answered « unavailable »,
// and the door must forget the token.
func (m *Mailbox) SessionLost() bool { return m.lost.Load() }

func (m *Mailbox) call(ctx context.Context, r wire.Request, body map[string]any, out any) error {
	err := m.core.mail.Read(ctx, m.token, r, body, out)
	if errors.Is(err, ErrNotAllowed) {
		return err
	}
	err = translate(ctx, err)
	if errors.Is(err, ErrSession) {
		m.lost.Store(true)
	}
	return err
}

var _ core.Mailbox = (*Mailbox)(nil)
