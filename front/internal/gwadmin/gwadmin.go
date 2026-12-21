// SPDX-License-Identifier: AGPL-3.0-or-later

// Package gwadmin is the console's client of the gateway's administration socket (internal/gateway/adminapi): the MCP door of
// the domains and the accounts, and the grants' files. The gateway serves it on a Unix socket of its own, open to the console's
// group only, never published by nginx.
//
// The gateway judges every request: the console passes the acting administrator's Zimbra token (X-Admin-Token), which the
// gateway proves to be a global administrator's before it reads anything else. The console holds no right of its own here,
// and the gateway no token of its own.
package gwadmin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/wire"
	"github.com/fluid-ng/modules/front/internal/httpsec"
)

// The verbs of a door gesture, the gateway's paths.
const (
	VerbOpen   = "open"
	VerbPolicy = "policy"
	VerbClose  = "close"
)

// Reasons of a failure, and the codes the gateway says (wire.Failure.Code) that the console tells apart.
const (
	ReasonUnreachable = "unreachable" // nothing answers on the socket
	ReasonAnswer      = "answer"      // an answer the console cannot read
	CodeNotGlobal     = "not_global_admin"
	CodeNoToken       = "no_token"
	CodeVerify        = "verify_unavailable" // the gateway could not ask mailboxd about the token
	CodeNotOpen       = "not_open"
	CodeAlreadyOpen   = "already_open"
	CodeNotRead       = "account_not_read"
	CodeNoGrant       = "no_grant"
	CodeAudit         = "audit"
	CodeTooLarge      = "door_too_large"
	CodeBadRequest    = "bad_request"
	// What a delegated administrator is told: an object outside its reach says the same as one that is not there.
	CodeUnknown   = "unknown"
	CodeForbidden = "forbidden"
	CodeScopeDown = "scope_unavailable" // the gateway could not read the administrator's rights
	CodeTooMany   = "too_large"         // more objects to judge than a request may
)

// Error is a refusal or a failure of the gateway. Status is its HTTP status, 0 when it did not answer. Code is what the gateway
// said, or a reason of the console's own; Fields are what the gateway said with it (what a closure had revoked before it stopped).
type Error struct {
	Status int
	Code   string
	Fields map[string]any
}

func (e *Error) Error() string {
	if e.Status == 0 {
		return "fluid-ng-gateway: " + e.Code
	}
	return fmt.Sprintf("fluid-ng-gateway: HTTP %d, %s", e.Status, e.Code)
}

// CodeOf returns the code of a gateway error, or "".
func CodeOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// Caller is the acting administrator: their Zimbra token, which the gateway proves.
type Caller struct{ Token string }

// Service is the gateway's administration socket as the console sees it.
type Service interface {
	// Available tells whether the socket is there to be asked: the console shows the page only then.
	Available() bool
	// Health asks the gateway, with no token, whether it serves the socket: nil means it does.
	Health(ctx context.Context) error
	List(ctx context.Context, c Caller) (wire.ListAnswer, error)
	Door(ctx context.Context, c Caller, verb string, b wire.DoorBody) (wire.DoorAnswer, error)
	Revoke(ctx context.Context, c Caller, b wire.RevokeBody) (wire.RevokeAnswer, error)
}

// Client speaks to the gateway over its Unix socket.
type Client struct {
	socket string
	http   *http.Client
}

// requestTimeout: a gesture closes an account, which may revoke every grant of a domain, then writes the audit log.
const requestTimeout = 2*time.Minute + 15*time.Second

// maxAnswer bounds what is read of an answer: a door and its grants are some hundreds of kilobytes at most.
const maxAnswer = 8 << 20

// New makes a client of the socket at path. Never through an HTTP proxy of the environment.
func New(path string) *Client {
	return &Client{socket: path, http: &http.Client{Timeout: requestTimeout, Transport: &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		},
		MaxIdleConns: 2, IdleConnTimeout: time.Minute, ResponseHeaderTimeout: requestTimeout,
	}}}
}

// Available: the socket exists. The gateway may still not answer: the page says so.
func (c *Client) Available() bool {
	st, err := os.Stat(c.socket)
	return err == nil && st.Mode()&os.ModeSocket != 0
}

// Health does a light GET /healthz on the socket, no token: nil when the gateway answered.
func (c *Client) Health(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://fluid-ng-gateway/healthz", nil)
	if err != nil {
		return err
	}
	res, err := httpsec.Do(c.http, req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &Error{Code: ReasonUnreachable}
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxAnswer))
	if res.StatusCode != http.StatusNoContent && res.StatusCode != http.StatusOK {
		return &Error{Status: res.StatusCode, Code: ReasonAnswer}
	}
	return nil
}

func (c *Client) List(ctx context.Context, caller Caller) (wire.ListAnswer, error) {
	var out wire.ListAnswer
	err := c.do(ctx, "/v1/list", caller, struct{}{}, &out)
	return out, err
}

func (c *Client) Door(ctx context.Context, caller Caller, verb string, b wire.DoorBody) (wire.DoorAnswer, error) {
	switch verb {
	case VerbOpen, VerbPolicy, VerbClose:
	default:
		return wire.DoorAnswer{}, &Error{Code: CodeBadRequest}
	}
	var out wire.DoorAnswer
	err := c.do(ctx, "/v1/door/"+verb, caller, b, &out)
	return out, err
}

func (c *Client) Revoke(ctx context.Context, caller Caller, b wire.RevokeBody) (wire.RevokeAnswer, error) {
	var out wire.RevokeAnswer
	err := c.do(ctx, "/v1/revoke", caller, b, &out)
	return out, err
}

// do sends one gesture. The token goes in a header, never in the address; neither it nor the answer's body is ever put in an
// error. A refusal carries the gateway's code and its fields.
func (c *Client) do(ctx context.Context, path string, caller Caller, body, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://fluid-ng-gateway"+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set(wire.TokenHeader, caller.Token)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	res, err := httpsec.Do(c.http, req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &Error{Code: ReasonUnreachable}
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	if err != nil || len(answer) > maxAnswer {
		return &Error{Status: res.StatusCode, Code: ReasonAnswer}
	}
	if res.StatusCode == http.StatusOK {
		if json.Unmarshal(answer, out) != nil {
			return &Error{Status: res.StatusCode, Code: ReasonAnswer}
		}
		return nil
	}
	var refusal struct {
		Error wire.Failure `json:"error"`
	}
	if json.Unmarshal(answer, &refusal) != nil || refusal.Error.Code == "" || len(refusal.Error.Code) > 64 {
		return &Error{Status: res.StatusCode, Code: ReasonAnswer}
	}
	return &Error{Status: res.StatusCode, Code: refusal.Error.Code, Fields: refusal.Error.Fields}
}
