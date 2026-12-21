// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/fluid-ng/modules/front/internal/httpsec"
)

// Core is the client of the core's socket of the console: the administrators' login, the proof again, the end of a
// session, whose it is, and the state of the server. The core asks the browser's address on every path (X-Real-IP).
type Core struct {
	hc *http.Client
}

// NewCore dials the core's socket of the console at path, whose server must run as uid (uid < 0: not checked).
func NewCore(path string, uid int) *Core { return &Core{hc: unixClient(path, 30*time.Second, uid)} }

func newCoreWith(hc *http.Client) *Core { return &Core{hc: hc} }

// Token is a token of the console the core gives, with its end; Codes is the recovery codes of a second factor just set
// up, to show once.
type Token struct {
	Token   string   `json:"token"`
	Expires string   `json:"expires"`
	Codes   []string `json:"codes"`
}

// Step is the answer of a login that asks a code: the step the code comes back to.
type Step struct {
	Step string `json:"step"`
}

// Enrolment is the start of a second factor's set-up: the otpauth address to show, and the step the first code
// comes back to.
type Enrolment struct {
	URI  string `json:"uri"`
	Step string `json:"step"`
}

// Identity is whose a token is.
type Identity struct {
	Account string `json:"account"`
	Domain  string `json:"domain"`
	Address string `json:"address"`
	TokenID string `json:"token_id"`
	Expires string `json:"expires"`
}

func (c *Core) do(ctx context.Context, ip, token, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://zcsng-core"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("X-Real-IP", ip)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := httpsec.Do(c.hc, req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil || len(data) > maxAnswer {
		return ErrBadAnswer
	}
	switch resp.StatusCode {
	case http.StatusOK:
		if out == nil {
			return nil
		}
		if err := json.Unmarshal(data, out); err != nil {
			return ErrBadAnswer
		}
		return nil
	case http.StatusNoContent:
		return nil
	}
	return refusalOf(resp.StatusCode, data)
}

// loginAnswer is what /auth/login says: a step when a code is asked, a token when not.
type loginAnswer struct {
	Step    string `json:"step"`
	Token   string `json:"token"`
	Expires string `json:"expires"`
}

// Login checks an administrator's password. With a second factor asked, it gives the step the code comes back to
// (Token empty); otherwise a token.
func (c *Core) Login(ctx context.Context, ip, address, password string) (Step, Token, error) {
	var a loginAnswer
	err := c.do(ctx, ip, "", http.MethodPost, "/auth/login", map[string]string{"address": address, "password": password}, &a)
	if err != nil {
		return Step{}, Token{}, err
	}
	return Step{Step: a.Step}, Token{Token: a.Token, Expires: a.Expires}, nil
}

// Code gives the code of a step: a token.
func (c *Core) Code(ctx context.Context, ip, step, code string) (Token, error) {
	var t Token
	return t, c.do(ctx, ip, "", http.MethodPost, "/auth/code", map[string]string{"step": step, "code": code}, &t)
}

// BeginTOTP starts the set-up of the second factor of an administrator who must have one and has none: the password
// is read again, and the secret made.
func (c *Core) BeginTOTP(ctx context.Context, ip, address, password string) (Enrolment, error) {
	var e Enrolment
	return e, c.do(ctx, ip, "", http.MethodPost, "/auth/totp/begin", map[string]string{"address": address, "password": password}, &e)
}

// FinishTOTP gives the first code of the application: a token, and the recovery codes to show once.
func (c *Core) FinishTOTP(ctx context.Context, ip, step, code string) (Token, error) {
	var t Token
	return t, c.do(ctx, ip, "", http.MethodPost, "/auth/totp/finish", map[string]string{"step": step, "code": code}, &t)
}

// Reauth proves the administrator again, the password and a code in one go: a new token, and the former ends.
func (c *Core) Reauth(ctx context.Context, ip, token, password, code string) (Token, error) {
	var t Token
	return t, c.do(ctx, ip, token, http.MethodPost, "/auth/reauth", map[string]string{"password": password, "code": code}, &t)
}

// Logout ends the token of the console.
func (c *Core) Logout(ctx context.Context, ip, token string) error {
	return c.do(ctx, ip, token, http.MethodPost, "/auth/logout", nil, nil)
}

// Whoami says whose a token is.
func (c *Core) Whoami(ctx context.Context, ip, token string) (Identity, error) {
	var id Identity
	return id, c.do(ctx, ip, token, http.MethodGet, "/auth/whoami", nil, &id)
}

// Status is the state of the server, as the core says it on /status.
type Status struct {
	Serving struct {
		OK     bool   `json:"ok"`
		Reason string `json:"reason"`
	} `json:"serving"`
	Servers []struct {
		Name  string  `json:"name"`
		Down  bool    `json:"down"`
		Since *string `json:"since"`
	} `json:"servers"`
	Queues    map[string]any `json:"queues"`
	StartedAt string         `json:"started_at"`
	Version   string         `json:"version"`
}

// Status reads the state of the server.
func (c *Core) Status(ctx context.Context, ip, token string) (Status, error) {
	var s Status
	return s, c.do(ctx, ip, token, http.MethodGet, "/status", nil, &s)
}

// UsageLine is what an account's mail takes, and the limit that holds.
type UsageLine struct {
	Account string `json:"account"`
	Used    int64  `json:"used"`   // octets
	Limit   int64  `json:"limit"`  // octets; 0 for none
	Source  string `json:"source"` // "account": its own limit; "server": the server's
}

// UsageList is a page of /usage: the lines, the server's limit, and the after of the next page (nil for the last).
type UsageList struct {
	Accounts []UsageLine `json:"accounts"`
	Server   int64       `json:"server"`
	Next     *string     `json:"next"`
}

// AlertEntry is an alert of an account in progress, as /alerts says it: a lock that holds, or an event of the last hour. kind
// is password_locked, address_locked or factor_blocked, and the list may grow: a kind the console does not know is shown as it comes.
// Prefixes is null for a delegate: the core gives the clients' prefixes to a global administrator only.
type AlertEntry struct {
	Domain   string   `json:"domain"`
	Account  string   `json:"account"`
	Address  string   `json:"address"`
	Kind     string   `json:"kind"`
	FirstAt  *string  `json:"first_at"`
	LastAt   *string  `json:"last_at"`
	Events   int      `json:"events"`
	Until    *string  `json:"until"`
	Prefixes []string `json:"prefixes"`
}

// AlertList is /alerts: at most 200 entries, the latest first; More says there are others, Partial that the read stopped early
// or a domain could not be read.
type AlertList struct {
	Alerts  []AlertEntry `json:"alerts"`
	More    bool         `json:"more"`
	Partial bool         `json:"partial"`
	ReadAt  string       `json:"read_at"`
}

// Alerts reads the alerts in progress of the domains the token administers (all of them for a global administrator), or of
// the one domain given.
func (c *Core) Alerts(ctx context.Context, ip, token, domain string) (AlertList, error) {
	path := "/alerts"
	if domain != "" {
		path += "?" + url.Values{"domain": {domain}}.Encode()
	}
	var out AlertList
	return out, c.do(ctx, ip, token, http.MethodGet, path, nil, &out)
}

// Usage reads what the mail of one account of a domain takes (account not empty), or a page of the domain's accounts,
// in the order of zcsng-admin's page of them, with the same after and limit (account empty).
func (c *Core) Usage(ctx context.Context, ip, token, domain, account, after string, limit int) (UsageList, error) {
	q := url.Values{"domain": {domain}}
	if account != "" {
		q.Set("account", account)
	} else {
		for k, v := range page(after, limit) {
			q[k] = v
		}
	}
	var out UsageList
	return out, c.do(ctx, ip, token, http.MethodGet, "/usage?"+q.Encode(), nil, &out)
}
