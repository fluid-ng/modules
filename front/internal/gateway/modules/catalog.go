// SPDX-License-Identifier: AGPL-3.0-or-later

package modules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/mcp"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/slots"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// Box is a mailbox of the Go core as a module's tools read it: its mail, its threads, its contacts
// and its domain's directory.
type Box interface {
	core.Mailbox
	core.Reader
	Location() *time.Location
	// SessionLost says the core refused the token during a call.
	SessionLost() bool
}

// Core opens a mailbox with a gateway token. A token the core refuses is core.ErrSession, one of
// another account core.ErrWrongAccount.
type Core interface {
	Open(ctx context.Context, token, account string) (Box, error)
}

// opener is a core whose Open gives its own type of mailbox, as gocore's does.
type opener[B Box] interface {
	Open(ctx context.Context, token, account string) (B, error)
}

// CoreOf is such a core as a Core: CoreOf[*gocore.Mailbox](c).
func CoreOf[B Box](c opener[B]) Core { return coreOf[B]{c} }

type coreOf[B Box] struct{ c opener[B] }

// Open gives no mailbox with an error: a nil B would be a Box that is not nil.
func (o coreOf[B]) Open(ctx context.Context, token, account string) (Box, error) {
	b, err := o.c.Open(ctx, token, account)
	if err != nil {
		return nil, err
	}
	return b, nil
}

// CatalogConfig is what the catalogue needs.
type CatalogConfig struct {
	Tickets *Tickets
	Core    Core
	IDs     *opaque.Sealer
	Extract tools.Extractor
	// Slots are the places towards the core, shared with the MCP door.
	Slots *slots.Slots
	Audit Recorder
	Alert func(code, detail string)
	Log   *slog.Logger
	// Proposals keeps what the modules propose, for the webmail's routes to give (Front).
	Proposals *Proposals
	// Version is the gateway's, as the MCP server gives it (PathMCP). Empty: "dev".
	Version string
	// Now is the clock. Nil: time.Now.
	Now func() time.Time
}

// Catalog is the API a module reads with: who it acts for, what this server does, and the tools
// of tools.ModuleCatalog, each under its route and by MCP, run under the mandate of the call's
// ticket. Every call of a route or of a tool is counted in the caps and written in the audit log,
// refused ones included.
type Catalog struct {
	cfg  CatalogConfig
	caps *caps
	mcp  *mcp.Server
}

// NewCatalog builds the catalogue. Routes adds its routes to the API.
func NewCatalog(cfg CatalogConfig) (*Catalog, error) {
	if cfg.Tickets == nil || cfg.Core == nil || cfg.IDs == nil || cfg.Extract == nil || cfg.Slots == nil ||
		cfg.Audit == nil || cfg.Alert == nil || cfg.Log == nil || cfg.Proposals == nil {
		return nil, errors.New("modules: Tickets, Core, IDs, Extract, Slots, Audit, Alert, Log and Proposals " +
			"are required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	c := &Catalog{cfg: cfg, caps: newCaps()}
	srv, err := c.newMCP()
	if err != nil {
		return nil, err
	}
	c.mcp = srv
	return c, nil
}

// The operations without a tool, as the audit log names them.
const (
	opMe           = "me"
	opCapabilities = "capabilities"
	opCalendar     = "calendar"
)

// Routes adds the catalogue's routes to the API. The agenda's are judged for their scope, then
// answer capability_missing: the Go core does not serve one to the gateway yet. A proposal is
// kept for the webmail (proposals.go). The tools are served by MCP too (mcp.go). A call the judge
// refuses is counted in the catalogue's caps.
func (c *Catalog) Routes(a *API) {
	a.admit = func(m Mandate) *tools.Problem { return c.caps.admit(m.Module, m.Account, c.cfg.Now()) }
	a.Handle("GET /v1/me", "", c.local(opMe, c.me))
	a.Handle("GET /v1/capabilities", "", c.local(opCapabilities, func(*Call) any { return capabilitiesNow }))
	a.Handle("POST /v1/mail/search", ScopeMailSearch, c.body(tools.NameSearch))
	a.Handle("GET /v1/mail/folders", ScopeMailSearch, c.bare(tools.NameFolders))
	a.Handle("GET /v1/mail/messages/{id}", ScopeMailRead, c.byID(tools.NameRead, "max_chars"))
	a.Handle("GET /v1/mail/threads/{id}", ScopeMailRead, c.byID(tools.NameThread, ""))
	a.Handle("POST /v1/contacts/search", ScopeContactsRead, c.body(tools.NameContactsSearch))
	a.Handle("GET /v1/contacts/{id}", ScopeContactsRead, c.byID(tools.NameContactsRead, ""))
	a.Handle("POST /v1/directory/search", ScopeDirectorySearch, c.body(tools.NameDirectorySearch))
	missing := c.local(opCalendar, nil)
	a.Handle("GET /v1/calendar/events", ScopeCalendarRead, missing)
	a.Handle("GET /v1/calendar/events/{id}", ScopeCalendarRead, missing)
	a.Handle("POST /v1/calendar/freebusy", ScopeCalendarFreeBusy, missing)
	a.Handle("POST /v1/proposals", ScopeUserConfirm, c.propose)
	a.Handle("POST "+PathMCP, "", c.serveMCP)
}

// capabilities is what this server does for an account: what /v1/capabilities and /v1/me give.
type capabilities struct {
	Mail      string `json:"mail"`
	Contacts  string `json:"contacts"`
	Directory string `json:"directory"`
	Calendar  bool   `json:"calendar"`
}

var capabilitiesNow = capabilities{Mail: "read", Contacts: "read", Directory: "read"}

// meAnswer is /v1/me. The core does not give the account's locale nor its time zone on its socket
// for the gateway yet: both are "", as the contract says.
type meAnswer struct {
	Account      string       `json:"account"`
	Address      string       `json:"address"`
	Locale       string       `json:"locale"`
	Timezone     string       `json:"timezone"`
	Scopes       []Scope      `json:"scopes"`
	Mode         string       `json:"mode"`
	Purpose      Purpose      `json:"purpose"`
	Item         string       `json:"item,omitempty"`
	Expires      time.Time    `json:"expires"`
	Capabilities capabilities `json:"capabilities"`
}

// me answers who the module acts for, under which scopes, now.
func (c *Catalog) me(call *Call) any {
	m := call.Mandate
	out := meAnswer{Account: c.cfg.IDs.Seal(opaque.Account, m.Account, m.Account), Address: m.Address,
		Scopes: c.scopes(call), Mode: "ticket", Purpose: m.Purpose, Expires: m.Expires.UTC(),
		Capabilities: capabilitiesNow}
	if m.Item != "" {
		out.Item = c.cfg.IDs.Seal(opaque.Message, m.Account, m.Item)
	}
	return out
}

// scopes are those in force for the call: the module's approved, the account's consented, and the
// ticket's, in the manifest's order.
func (c *Catalog) scopes(call *Call) []Scope {
	return intersect(call.Module.Granted(), call.Consent.Scopes, call.Mandate.Scopes)
}

// local answers a route that reads nothing of the core: counted in the caps, written in the audit
// log. A nil answer is capability_missing.
func (c *Catalog) local(op string, answer func(*Call) any) func(http.ResponseWriter, *http.Request, *Call) {
	return func(w http.ResponseWriter, r *http.Request, call *Call) {
		start := c.cfg.Now()
		var (
			v any
			p *tools.Problem
		)
		p = c.caps.admit(call.Mandate.Module, call.Mandate.Account, start)
		if p == nil && r.URL.RawQuery != "" {
			p = tools.NewProblem(tools.CodeInvalidRequest, "no query is taken here")
		}
		if p == nil && answer == nil {
			p = tools.NewProblem(tools.CodeCapabilityMissing, "")
		}
		if p == nil {
			v = answer(call)
		}
		line := c.line(call, start, p)
		line.Tool, line.Scope = op, string(call.Scope) // a route without a tool: its operation, its scope
		c.reply(w, line, v, p)
	}
}

// bare runs a tool that takes no argument.
func (c *Catalog) bare(name string) func(http.ResponseWriter, *http.Request, *Call) {
	return func(w http.ResponseWriter, r *http.Request, call *Call) {
		if r.URL.RawQuery != "" {
			c.refuse(w, call, name, tools.NewProblem(tools.CodeInvalidRequest, "no query is taken here"))
			return
		}
		c.serve(r.Context(), w, call, name, json.RawMessage(`{}`))
	}
}

// byID runs a tool on the identifier of the path, with one optional integer of the query, query.
func (c *Catalog) byID(name, query string) func(http.ResponseWriter, *http.Request, *Call) {
	return func(w http.ResponseWriter, r *http.Request, call *Call) {
		args := map[string]any{"id": r.PathValue("id")}
		q := r.URL.Query()
		for k, v := range q {
			n, err := strconv.Atoi(v[0])
			if k != query || len(v) != 1 || err != nil || strconv.Itoa(n) != v[0] {
				p := tools.NewProblem(tools.CodeInvalidRequest, "the query does not match the route")
				c.refuse(w, call, name, p)
				return
			}
			args[k] = n
		}
		b, _ := json.Marshal(args)
		c.serve(r.Context(), w, call, name, b)
	}
}

// body runs a tool on the JSON object of the request's body.
func (c *Catalog) body(name string) func(http.ResponseWriter, *http.Request, *Call) {
	return func(w http.ResponseWriter, r *http.Request, call *Call) {
		if r.URL.RawQuery != "" {
			c.refuse(w, call, name, tools.NewProblem(tools.CodeInvalidRequest, "no query is taken here"))
			return
		}
		if t, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || t != "application/json" {
			c.refuse(w, call, name, tools.NewProblem(tools.CodeInvalidRequest, "the body is application/json"))
			return
		}
		b, err := io.ReadAll(r.Body)
		var tooLarge *http.MaxBytesError
		switch {
		case errors.As(err, &tooLarge):
			c.refuse(w, call, name, tools.NewProblem(tools.CodePayloadTooLarge, ""))
			return
		case err != nil:
			c.refuse(w, call, name, tools.NewProblem(tools.CodeInvalidRequest, "the body could not be read"))
			return
		}
		c.serve(r.Context(), w, call, name, b)
	}
}

// serve runs a tool and answers with its result.
func (c *Catalog) serve(ctx context.Context, w http.ResponseWriter, call *Call, name string, args json.RawMessage) {
	out, line, p := c.called(ctx, call, name, args)
	c.reply(w, line, out.Value, p)
}

// refuse answers a request refused before its tool runs, and writes its line. It is counted in the
// caps too: past them, it is refused for them.
func (c *Catalog) refuse(w http.ResponseWriter, call *Call, name string, p *tools.Problem) {
	now := c.cfg.Now()
	if q := c.caps.admit(call.Mandate.Module, call.Mandate.Account, now); q != nil {
		p = q
	}
	c.reply(w, named(c.line(call, now, p), name), nil, p)
}

// Run runs one tool of the module's catalogue under the call's mandate, and writes its line in the
// audit log: the way /v1/mcp takes. A result whose line cannot be written is withheld.
func (c *Catalog) Run(ctx context.Context, call *Call, name string, args json.RawMessage) (tools.Outcome,
	*tools.Problem) {
	out, line, p := c.called(ctx, call, name, args)
	if !c.record(line) {
		return tools.Outcome{}, tools.NewProblem(tools.CodeUnavailable, "")
	}
	return out, p
}

// called runs a tool, and gives the line of the audit log that tells it.
func (c *Catalog) called(ctx context.Context, call *Call, name string, args json.RawMessage) (tools.Outcome,
	audit.Event, *tools.Problem) {
	start := c.cfg.Now()
	out, size, p := c.run(ctx, call, name, args)
	line := named(c.line(call, start, p), name)
	if p == nil {
		line.Items, line.Fields, line.Bytes = out.Items, out.Fields, size
	}
	return out, line, p
}

// named gives a line its tool and the tool's scope: a name the module made up is not written.
func named(line audit.Event, name string) audit.Event {
	if t, ok := tools.LookupModule(name); ok {
		line.Tool, line.Scope = t.Name, string(t.Scope)
	}
	return line
}

// run is the call. It is counted in the module's and the account's caps first, refused calls
// included. A tool outside the scopes in force is then refused before anything is opened, as
// tools.ModuleCall answers it. Then a place among the module's calls under way, a place towards
// the core shared with the door, the session's token, the mailbox, and the tool. A call that finds
// no place is refused at once: it does not wait. It returns the size of the result: its JSON, as
// the module receives it.
func (c *Catalog) run(ctx context.Context, call *Call, name string, args json.RawMessage) (tools.Outcome, int64,
	*tools.Problem) {
	m := call.Mandate
	if p := c.caps.admit(m.Module, m.Account, c.cfg.Now()); p != nil {
		return tools.Outcome{}, 0, p
	}
	scopes := toolScopes(c.scopes(call))
	if t, ok := tools.LookupModule(name); !ok || !slices.Contains(scopes, t.Scope) {
		out, p := tools.ModuleCall(ctx, &tools.Env{Scopes: scopes}, name, args)
		return out, 0, p
	}
	ctx, cancel := context.WithTimeout(ctx, callTime)
	defer cancel()
	box, leave, p := c.open(ctx, m)
	if p != nil {
		return tools.Outcome{}, 0, p
	}
	defer leave()
	out, p := tools.ModuleCall(ctx, c.env(call, box, scopes), name, args)
	switch {
	case p != nil && p.Code == tools.CodeUnavailable && box.SessionLost():
		return tools.Outcome{}, 0, tools.NewProblem(tools.CodeUnauthenticated, "")
	case p != nil:
		return out, 0, p
	}
	b, _ := json.Marshal(out.Value) // a value the server cannot write either: it answers an error
	size := int64(len(b))
	if c.caps.spent(m.Module, m.Account, size, c.cfg.Now()) {
		c.cfg.Log.Warn("modules: daily byte cap reached", "module", m.Module, "cap", userBytesPerDay)
		c.cfg.Alert(AlertDailyCap, fmt.Sprintf("the module %s reached its daily cap for an account: %d bytes",
			m.Module, userBytesPerDay))
	}
	return out, size, nil
}

// open takes the places a call to the core needs, then opens the mailbox with the session's token:
// a place among the module's calls under way, and a place towards the core shared with the door. A
// call that finds no place is refused at once: it does not wait. leave gives the places back.
func (c *Catalog) open(ctx context.Context, m Mandate) (_ Box, leave func(), _ *tools.Problem) {
	if !c.caps.enter(m.Module) {
		return nil, nil, limited(tools.CodeRateLimited, time.Second)
	}
	if !c.cfg.Slots.Enter(m.Account) {
		c.caps.leave(m.Module)
		return nil, nil, limited(tools.CodeRateLimited, time.Second)
	}
	leave = func() {
		c.cfg.Slots.Leave(m.Account)
		c.caps.leave(m.Module)
	}
	token, err := c.cfg.Tickets.Token(m)
	if err != nil {
		leave()
		return nil, nil, tools.NewProblem(tools.CodeUnauthenticated, "")
	}
	box, err := c.cfg.Core.Open(ctx, token, m.Account)
	switch {
	case errors.Is(err, core.ErrSession) || errors.Is(err, core.ErrWrongAccount):
		// The session's token is dead: the webmail gives a new one at its next refresh.
		leave()
		return nil, nil, tools.NewProblem(tools.CodeUnauthenticated, "")
	case err != nil:
		leave()
		return nil, nil, tools.NewProblem(tools.CodeUnavailable, "")
	}
	return box, leave, nil
}

// env is what the tools act with: the mailbox the session's token opened, the scopes in force,
// the consent's perimeter, and the ticket's item.
func (c *Catalog) env(call *Call, box Box, scopes []tools.Scope) *tools.Env {
	m := call.Mandate
	return &tools.Env{
		Mailbox: box, Scopes: scopes, Perimeter: call.Consent.Perimeter, IDs: c.cfg.IDs,
		Extract: c.extractWithin(m.Module), Now: c.cfg.Now, Location: box.Location(), Item: m.Item,
		Alarm: func(reason string) {
			c.cfg.Log.Error("modules: alarm", "alarm", reason, "module", m.Module)
			c.cfg.Alert(reason, "module "+m.Module)
		},
	}
}

// extractWithin reads a mail body within readTime, and logs a reading stopped there.
func (c *Catalog) extractWithin(module string) tools.Extractor {
	return func(ctx context.Context, msg core.Message, budget int) tools.Body {
		x, cancel := context.WithTimeout(ctx, readTime)
		defer cancel()
		body := c.cfg.Extract(x, msg, budget)
		if x.Err() != nil && ctx.Err() == nil {
			c.cfg.Log.Warn("modules: mail body reading stopped at its deadline", "module", module,
				"deadline", readTime.String())
		}
		return body
	}
}

// toolScopes are the scopes of the tools among a module's.
func toolScopes(scopes []Scope) []tools.Scope {
	out := []tools.Scope{}
	for _, s := range scopes {
		switch s {
		case ScopeMailSearch:
			out = append(out, tools.ScopeSearch)
		case ScopeMailRead:
			out = append(out, tools.ScopeRead)
		case ScopeContactsRead:
			out = append(out, tools.ScopeContacts)
		case ScopeDirectorySearch:
			out = append(out, tools.ScopeDirectory)
		}
	}
	return out
}

// line is a call's line of the audit log: the module, the account, and the result. It holds no
// value the module sent nor any the core gave.
func (c *Catalog) line(call *Call, start time.Time, p *tools.Problem) audit.Event {
	m := call.Mandate
	e := audit.Event{Action: audit.ActionModuleCall, Account: &audit.Account{ID: m.Account, Address: m.Address},
		Target: moduleTarget(m.Module), DurationMS: c.cfg.Now().Sub(start).Milliseconds()}
	switch {
	case p == nil:
		e.Result = audit.ResultOK
	case p.Code == tools.CodeUnavailable:
		e.Result, e.Code = audit.ResultError, p.Code
	default:
		e.Result, e.Code = audit.ResultRefused, p.Code
	}
	return e
}

// reply writes the line, then the answer. A result whose line cannot be written is withheld.
func (c *Catalog) reply(w http.ResponseWriter, line audit.Event, v any, p *tools.Problem) {
	if !c.record(line) {
		Fail(w, tools.NewProblem(tools.CodeUnavailable, ""))
		return
	}
	if p != nil {
		Fail(w, p)
		return
	}
	answer(w, v)
}

// moduleTarget is a module as the audit log names it.
func moduleTarget(id string) *audit.Target { return &audit.Target{Type: "module", Name: id} }

// record writes a call's line, and says so in the process log when it cannot.
func (c *Catalog) record(line audit.Event) bool {
	if err := c.cfg.Audit.Record(line); err != nil {
		c.cfg.Log.Error("modules: a call's line not written to the audit log: its result is withheld",
			"module", line.Target.Name, "error", err.Error())
		return false
	}
	return true
}
