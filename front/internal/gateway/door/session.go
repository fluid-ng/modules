// SPDX-License-Identifier: AGPL-3.0-or-later

package door

import (
	"context"
	"encoding/json"
	"net/netip"
	"slices"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// session is one authenticated request: the grant Check returned, and the token that unseals its
// application password. Both go when the request ends.
type session struct {
	door  *Door
	grant *grant.Grant
	tok   grant.Token
	from  netip.Addr
}

func (s *session) Scopes() []tools.Scope { return s.grant.Scopes }

func (s *session) Expires() time.Time { return s.grant.Expires }

// Close clears the token's secret.
func (s *session) Close() { s.tok.Clear() }

// Call runs one tool on the grant's mailbox, and writes its line in the audit log. A result whose
// line cannot be written is withheld: the client gets « unavailable ».
func (s *session) Call(ctx context.Context, name string, args json.RawMessage) (tools.Outcome, *tools.Problem) {
	start := s.door.now()
	out, size, p := s.run(ctx, name, args)
	if err := s.record(name, out, size, p, start); err != nil {
		s.door.log.Error("mcp: audit line not written, the result is withheld", "grant", s.grant.ID, "error", logged(err))
		return tools.Outcome{}, tools.NewProblem(tools.CodeUnavailable, "")
	}
	return out, p
}

// run is the call. It is counted in the grant's caps first, refused calls included. A tool
// outside the grant is then refused before any login, with the answer tools.Call gives. A call
// finds a place among those under way towards mailboxd, or is refused at once: it does not wait. A
// call whose Zimbra session mailboxd ended is played again once, with a new login, within the same
// deadline. It returns the size of the result given: its JSON, as the model receives it.
func (s *session) run(ctx context.Context, name string, args json.RawMessage) (tools.Outcome, int64, *tools.Problem) {
	if p := s.door.admit(s.grant); p != nil {
		s.door.log.Info("mcp: call over the caps", "grant", s.grant.ID, "code", p.Code)
		return tools.Outcome{}, 0, p
	}
	if t, ok := tools.Lookup(name); !ok || !slices.Contains(s.grant.Scopes, t.Scope) {
		out, p := tools.Call(ctx, &tools.Env{Scopes: s.grant.Scopes}, name, args)
		return out, 0, p
	}
	if !s.door.enter(s.grant.Account) {
		s.door.log.Info("mcp: too many calls under way", "grant", s.grant.ID)
		return tools.Outcome{}, 0, limited(tools.CodeRateLimited, time.Second)
	}
	defer s.door.leave(s.grant.Account)
	ctx, cancel := context.WithTimeout(ctx, callTime)
	defer cancel()
	out, p := s.call(ctx, name, args)
	if p != nil {
		return out, 0, p
	}
	b, _ := json.Marshal(out.Value) // a value the server cannot write either: it answers an error
	size := int64(len(b))
	s.door.spent(s.grant, size, s.from)
	return out, size, nil
}

// call runs a tool the grant has, and plays it again once when mailboxd ended its session.
func (s *session) call(ctx context.Context, name string, args json.RawMessage) (tools.Outcome, *tools.Problem) {
	// mailboxd learns the client's address, as it does from the webmail, for its own logs and
	// limits. A loopback address tells it nothing.
	if s.from.IsValid() && !s.from.IsLoopback() {
		ctx = mail.WithClientIP(ctx, s.from.String())
	}
	for again := false; ; again = true {
		e, p := s.door.acquire(ctx, s.grant, s.tok)
		if p != nil {
			return tools.Outcome{}, p
		}
		out, p := tools.Call(ctx, s.env(e), name, args)
		// The call failed because mailboxd ended the session; another call on the same token may
		// have seen it first, and a call that succeeded is kept.
		lost := p != nil && p.Code == tools.CodeUnavailable && e.mailbox.SessionLost()
		s.door.release(e)
		if !lost || again || ctx.Err() != nil {
			return out, p
		}
		s.door.log.Info("mcp: Zimbra session ended by mailboxd, logging in again", "grant", s.grant.ID)
	}
}

// env is what tools.Call acts with: the grant's terms, read from its file for this request, and
// the mailbox its token opened.
func (s *session) env(e *entry) *tools.Env {
	g, d := s.grant, s.door
	return &tools.Env{
		Mailbox: e.mailbox, Scopes: g.Scopes, Perimeter: g.Perimeter, IDs: d.ids, Extract: d.extractWithin(g.ID),
		Now: d.now, Location: e.mailbox.Location(),
		Alarm: func(reason string) {
			d.log.Error("mcp: alarm", "alarm", reason, "grant", g.ID)
			d.alert(reason, ipText(s.from), g, "")
		},
	}
}
