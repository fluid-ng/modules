// SPDX-License-Identifier: AGPL-3.0-or-later

// Package gwadmin is the console's client of the gateway's administration socket (internal/gateway/adminapi): the MCP door of
// the domains and the accounts, and the grants' files. The gateway serves it on a Unix socket of its own, open to the console's
// group only, never published by nginx.
//
// The console judges the administrator, the gateway executes: each request carries a signed order of the console
// (X-Admin-Order, internal/gateway/order) for this gesture and this body, a few seconds, once. The administrator's Zimbra token
// is never sent: the gateway has no use for it, and refuses a request that carries one.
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
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/order"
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
	CodeOrderRefused  = "order_refused" // the gateway does not accept the order: its key is not the console's, or the order is old
	CodeNoKey         = "no_key"        // the gateway holds no key of the console yet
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

// Caller is the acting administrator: the one the console proved at sign-in (Admin, which the order names), and their Zimbra token,
// which stays in the console.
type Caller struct {
	Token string
	Admin order.Admin
	// OnOrder is told each order before it is sent: the gesture it is for and its identifier, which the gateway writes to its own
	// audit lines. An error stops the order: the console does not act without a trace of it.
	OnOrder func(act, jti string) error
}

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
	signer *order.Signer
	scope  Scope
	retry  time.Duration // the wait before a refused order is made again
}

// requestTimeout: a gesture closes an account, which may revoke every grant of a domain, then writes the audit log.
const requestTimeout = 2*time.Minute + 15*time.Second

// maxAnswer bounds what is read of an answer: a door and its grants are some hundreds of kilobytes at most.
const maxAnswer = 8 << 20

// New makes a client of the socket at path, which signs its orders with signer. Never through an HTTP proxy of the environment.
func New(path string, signer *order.Signer) *Client {
	return &Client{socket: path, signer: signer, retry: 1100 * time.Millisecond, http: &http.Client{Timeout: requestTimeout, Transport: &http.Transport{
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

// full asks the gateway for the whole list: the door and every grant, none of their secrets. A delegated administrator is shown
// what it may see of it, never the list itself; the console keeps it to judge by.
func (c *Client) full(ctx context.Context, caller Caller) (wire.ListAnswer, error) {
	var out wire.ListAnswer
	err := c.do(ctx, "list", "/v1/list", caller, struct{}{}, &out)
	return out, err
}

// delegateReach prepares the judgment of a delegated administrator on a copy of the list, which the narrowing of the answer must
// not change under it. A console that has no way to read rights says the scope is down.
func (c *Client) delegateReach(ctx context.Context, caller Caller, l wire.ListAnswer) (*reach, error) {
	if c.scope == nil {
		return nil, scopeDown()
	}
	var cp wire.ListAnswer
	b, err := json.Marshal(l)
	if err != nil || json.Unmarshal(b, &cp) != nil {
		return nil, &Error{Code: ReasonAnswer}
	}
	return c.reach(ctx, caller.Token, &cp), nil
}

func (c *Client) List(ctx context.Context, caller Caller) (wire.ListAnswer, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout) // the readings that judge are bounded as the gesture is
	defer cancel()
	out, err := c.full(ctx, caller)
	if err != nil || !caller.Admin.Delegated {
		return out, err
	}
	r, err := c.delegateReach(ctx, caller, out)
	if err != nil {
		return wire.ListAnswer{}, err
	}
	if e := r.narrowList(&out); e != nil {
		return wire.ListAnswer{}, e
	}
	return out, nil
}

func (c *Client) Door(ctx context.Context, caller Caller, verb string, b wire.DoorBody) (wire.DoorAnswer, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout) // the readings that judge are bounded as the gesture is
	defer cancel()
	switch verb {
	case VerbOpen, VerbPolicy, VerbClose:
	default:
		return wire.DoorAnswer{}, &Error{Code: CodeBadRequest}
	}
	b.Domain, b.Account, b.Directory = strings.ToLower(b.Domain), strings.ToLower(b.Account), nil
	var r *reach
	var ids []string // the accounts a closure of the domain takes again
	// A body that is not one domain or one account is the gateway's to refuse, and judges nothing.
	if (b.Domain == "") != (b.Account == "") {
		if caller.Admin.ID == "" {
			return wire.DoorAnswer{}, &Error{Code: CodeNotGlobal}
		}
		var l wire.ListAnswer
		if caller.Admin.Delegated || (b.Domain != "" && verb == VerbClose) {
			var err error
			if l, err = c.full(ctx, caller); err != nil {
				return wire.DoorAnswer{}, err
			}
		}
		if caller.Admin.Delegated {
			var err error
			if r, err = c.delegateReach(ctx, caller, l); err != nil {
				return wire.DoorAnswer{}, err
			}
			var e *Error
			if e, b.Directory = r.authorizeDoor(verb, b.Domain, b.Account); e != nil {
				return wire.DoorAnswer{}, e
			}
		} else if err := c.globalDirectory(ctx, caller, b.Account, &b.Directory); err != nil {
			return wire.DoorAnswer{}, err
		}
		if b.Domain != "" && verb == VerbClose {
			ids = movedIDs(&l, b.Domain)
		}
	}
	var out wire.DoorAnswer
	var err error
	if verb == VerbClose && b.Domain != "" && b.Account == "" {
		out, err = c.closeDomain(ctx, caller, b.Domain, &ids, r)
	} else {
		err = c.do(ctx, "door."+verb, "/v1/door/"+verb, caller, b, &out)
	}
	if r == nil {
		return out, err
	}
	if err != nil {
		return wire.DoorAnswer{}, narrowError(err)
	}
	if e := r.narrowDoorAnswer(&out); e != nil {
		return wire.DoorAnswer{}, e
	}
	return out, nil
}

func (c *Client) Revoke(ctx context.Context, caller Caller, b wire.RevokeBody) (wire.RevokeAnswer, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout) // the readings that judge are bounded as the gesture is
	defer cancel()
	b.Account, b.Directory = strings.ToLower(b.Account), nil
	var r *reach
	if (b.ID == "") != (b.Account == "") {
		switch {
		case caller.Admin.ID == "":
			return wire.RevokeAnswer{}, &Error{Code: CodeNotGlobal}
		case caller.Admin.Delegated:
			l, err := c.full(ctx, caller)
			if err != nil {
				return wire.RevokeAnswer{}, err
			}
			if r, err = c.delegateReach(ctx, caller, l); err != nil {
				return wire.RevokeAnswer{}, err
			}
			var e *Error
			if e, b.Directory = r.authorizeRevoke(b); e != nil {
				return wire.RevokeAnswer{}, e
			}
		case b.Account != "":
			if c.scope == nil {
				return wire.RevokeAnswer{}, scopeDown()
			}
			if id, name, err := c.scope.Lookup(ctx, caller.Token, b.Account); err == nil {
				b.Directory = map[string]wire.DirEntry{b.Account: {ID: id, Name: name}}
			}
		}
	}
	var out wire.RevokeAnswer
	err := c.do(ctx, "revoke", "/v1/revoke", caller, b, &out)
	if r == nil {
		return out, err
	}
	if err != nil {
		if e := narrowError(err); CodeOf(e) == CodeNoGrant {
			return wire.RevokeAnswer{}, unknown()
		} else {
			return wire.RevokeAnswer{}, e
		}
	}
	out.Unreadable, out.Left = "", nil
	return out, nil
}

// globalDirectory reads, with the administrator's own token, the account an account gesture of a global administrator names. An
// account that cannot be read is not in the directory: the gateway says it was not read.
func (c *Client) globalDirectory(ctx context.Context, caller Caller, account string, dir *map[string]wire.DirEntry) error {
	if account == "" {
		return nil
	}
	if c.scope == nil {
		return scopeDown()
	}
	if id, name, err := c.scope.Lookup(ctx, caller.Token, account); err == nil {
		*dir = map[string]wire.DirEntry{account: {ID: id, Name: name}}
	}
	return nil
}

// What a closure's follow-up orders are cut by, and how long their readings may last. Variables for the tests only.
var (
	maxBatch      = wire.MaxDirectory       // accounts in the directory of one order
	maxBatchBytes = wire.MaxRequest - 8<<10 // bytes of one order's body, a margin left for the rest of the request
	readTime      = 90 * time.Second        // all the readings of a closure's accounts together
	// maxGlobalSearch is the accounts a global administrator's search of the domain reads, within searchTime: a domain larger than
	// that, or a search that does not end in time, is read account by account instead, in readTime, which a closure asked again may
	// not finish. The two times together may pass requestTimeout, which bounds a whole gesture: the closure is done by then, and what
	// is left is told.
	maxGlobalSearch = 100000
	searchTime      = 60 * time.Second
)

// closeDomain closes a domain, and takes again the accounts renamed into it. The closure is never held back by them: the first order
// closes the domain at once, with nothing read; the console then reads those accounts (a global administrator's, with its own token;
// a delegate's come from the search that judged it) and orders them in follow-up orders, each within what a request may hold. An
// account that is in no order, because it cannot be read, or because the time of the readings or a follow-up failed, is told as
// not read, by its number (Remaining): the domain is closed, and the closure asked again takes the rest.
func (c *Client) closeDomain(ctx context.Context, caller Caller, domain string, ids *[]string, r *reach) (wire.DoorAnswer, error) {
	var out wire.DoorAnswer
	body := wire.DoorBody{Domain: domain}
	err := c.do(ctx, "door.close", "/v1/door/close", caller, body, &out)
	switch {
	case err == nil:
	case CodeOf(err) == CodeNotOpen && r == nil && len(*ids) > 0:
		// Closed by an earlier closure that did not finish: the accounts it left are taken again.
		out, err = wire.DoorAnswer{Early: []wire.WireNote{}, Late: []wire.WireNote{}, Revoked: []wire.WireRevoked{}}, nil
	default:
		return out, err
	}
	left := slices.Clone(*ids)
	done := map[string]bool{}
	var inDomain map[string]string
	if r == nil && c.scope != nil && len(left) > 0 {
		sctx, cancel := context.WithTimeout(ctx, searchTime) // its own time: the search does not take that of the readings below
		defer cancel()
		// One search of the accounts the domain has today, read to the end, tells which of the candidates are in it: the others are
		// elsewhere, and are settled. A closure asked again then always moves forward, whatever the number of candidates; reading them
		// one by one, in order, could stop each time at the same place.
		// The accounts and the calendar resources: a resource has a password and may be signed in to, so it may hold an access.
		if got, complete, err := c.scope.Everyone(sctx, caller.Token, domain, maxGlobalSearch); err == nil && complete {
			inDomain = got
			rest := left[:0:0]
			for _, id := range left {
				if _, in := got[id]; in {
					rest = append(rest, id)
				} else {
					done[id] = true
				}
			}
			left = rest
		}
	}
	readCtx, stop := context.WithTimeout(ctx, readTime)
	defer stop()
	for len(left) > 0 && readCtx.Err() == nil {
		dir := map[string]wire.DirEntry{}
		size := 0
		for len(left) > 0 && len(dir) < maxBatch && readCtx.Err() == nil {
			e, ok := c.moved(readCtx, caller, r, inDomain, left[0])
			n := 2*len(left[0]) + len(e.ID) + len(e.Name) + 40
			if !ok {
				left = left[1:] // not read: it stays in none of the orders
				continue
			}
			if len(dir) > 0 && size+n > maxBatchBytes {
				break
			}
			dir[left[0]], size, left = e, size+n, left[1:]
		}
		if len(dir) == 0 {
			continue
		}
		var m wire.DoorAnswer
		if err := c.do(ctx, "door.moved", "/v1/door/moved", caller, wire.DoorBody{Domain: domain, Directory: dir}, &m); err != nil {
			break // the domain is closed: what remains is told
		}
		for id := range dir {
			done[id] = true
		}
		out.Revoked = append(out.Revoked, m.Revoked...)
		for _, n := range m.Early {
			if n.Kind != "not_read" {
				out.Early = append(out.Early, n)
			}
		}
		out.AuditErr = out.AuditErr || m.AuditErr
		if m.Door != nil {
			out.Door = m.Door
		}
	}
	if len(*ids) > 0 {
		early := out.Early[:0:0]
		for _, n := range out.Early {
			if n.Kind != "not_read" || !done[n.ID] {
				early = append(early, n)
			}
		}
		out.Early = early
		out.Remaining = len(*ids) - len(done)
		if out.Remaining == 0 {
			out.Unread = ""
		}
	}
	return out, nil
}

// moved reads the account the closure of a domain takes again: for a global administrator, from the search of the domain, or with its
// own token when that search could not be read to the end; for a delegate, from the search that judged it, and an account that is
// not in it is outside its reach.
func (c *Client) moved(ctx context.Context, caller Caller, r *reach, inDomain map[string]string, id string) (wire.DirEntry, bool) {
	if r != nil {
		name, in := r.names[id]
		if !in {
			name = wire.OutsideName
		}
		return wire.DirEntry{ID: id, Name: name}, true
	}
	if name, in := inDomain[id]; in {
		return wire.DirEntry{ID: id, Name: name}, true
	}
	if c.scope == nil {
		return wire.DirEntry{}, false
	}
	aid, name, err := c.scope.Lookup(ctx, caller.Token, id)
	return wire.DirEntry{ID: aid, Name: name}, err == nil
}

// do sends one gesture, on the order the console signs for this body. The order goes in a header, never in the address; neither
// it nor the answer's body is ever put in an error. A refusal carries the gateway's code and its fields.
//
// The judgment of a delegated administrator is the caller's (judge.go): what reaches here has been judged.
func (c *Client) do(ctx context.Context, act, path string, caller Caller, body, out any) error {
	if caller.Admin.ID == "" {
		return &Error{Code: CodeNotGlobal}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	err = c.once(ctx, act, path, caller, raw, out)
	// The gateway reads the console's key again when it meets one it does not know, once a second at the most: an order made the
	// instant the console started may be refused for that alone. It is made again, once, with a new order: a refused one did nothing.
	if CodeOf(err) == CodeOrderRefused {
		select {
		case <-time.After(c.retry):
		case <-ctx.Done():
			return ctx.Err()
		}
		err = c.once(ctx, act, path, caller, raw, out)
	}
	return err
}

func (c *Client) once(ctx context.Context, act, path string, caller Caller, raw []byte, out any) error {
	compact, jti, err := c.signer.Sign(act, raw, caller.Admin)
	if err != nil {
		return err
	}
	if caller.OnOrder != nil {
		if err := caller.OnOrder(act, jti); err != nil {
			return &Error{Status: http.StatusServiceUnavailable, Code: CodeAudit}
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://fluid-ng-gateway"+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set(wire.OrderHeader, compact)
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
