// SPDX-License-Identifier: AGPL-3.0-or-later

package modules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// MaxBody bounds a request's body on the modules' socket.
const MaxBody = 1 << 20

// maxTicket bounds a ticket as a module presents it: 43 characters are drawn.
const maxTicket = 64

// Call is a call the API judged: its mandate, its module, its consent, its peer, and the scope its
// route was judged for ("" for a route without one).
type Call struct {
	Mandate Mandate
	Module  *Module
	Consent *Consent
	Peer    Peer
	Scope   Scope
}

// APIConfig is what the API needs.
type APIConfig struct {
	Tickets *Tickets
	Judge   *Judge
	Alert   func(code, detail string)
	Log     *slog.Logger
	// Audit receives a line for each call the judge refuses, with its route's scope; the routes
	// write their own. Nil: none.
	Audit Recorder
}

// API is the handler of modules.sock. Every request is a module's, let in by Guard: it bears
// « Authorization: Ticket <ticket> », the mandate comes from the ticket alone, and the ticket must
// be its module's (its uid). Then the route is found, and the call judged for the route's scope
// (Judge.Check). A refusal is application/problem+json, with a code of the contract.
type API struct {
	cfg APIConfig
	mux *http.ServeMux
	// admit counts a call the judge refused in the caps, as the routes count theirs; Catalog.Routes
	// sets it. Nil: an API without the catalogue counts nothing.
	admit func(Mandate) *tools.Problem
}

// NewAPI builds the API without routes: Handle adds them.
func NewAPI(cfg APIConfig) (*API, error) {
	if cfg.Tickets == nil || cfg.Judge == nil || cfg.Alert == nil || cfg.Log == nil {
		return nil, errors.New("modules: Tickets, Judge, Alert and Log are required")
	}
	return &API{cfg: cfg, mux: http.NewServeMux()}, nil
}

type callKey struct{}

// Handle adds a route, a pattern as http.ServeMux takes it, with its method ("GET /v1/me"): its
// calls are judged for scope before h runs.
func (a *API) Handle(pattern string, scope Scope, h func(http.ResponseWriter, *http.Request, *Call)) {
	a.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		c, _ := r.Context().Value(callKey{}).(*Call)
		if c == nil { // only ServeHTTP reaches here, with the mandate
			Fail(w, tools.NewProblem(tools.CodeUnauthenticated, ""))
			return
		}
		mod, consent, p := a.cfg.Judge.Check(c.Mandate, scope)
		if p != nil {
			// Counted too: past the caps, a route out of the module's scopes is refused for them,
			// and calling it without end costs the module its minute.
			if a.admit != nil {
				if q := a.admit(c.Mandate); q != nil {
					p = q
				}
			}
			a.refused(c.Mandate, scope, p)
			Fail(w, p)
			return
		}
		c.Module, c.Consent, c.Scope = mod, consent, scope
		h(w, r, c)
	})
}

// ServeHTTP answers one request.
func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	peer, ok := PeerFrom(r.Context())
	if !ok {
		a.cfg.Log.Error("modules: a request without its peer: the socket is not guarded")
		Fail(w, tools.NewProblem(tools.CodeUnauthenticated, ""))
		return
	}
	ticket, ok := ticketOf(r.Header)
	if !ok {
		Fail(w, tools.NewProblem(tools.CodeUnauthenticated, ""))
		return
	}
	m, err := a.cfg.Tickets.Use(ticket, peer.UID)
	switch {
	case errors.Is(err, ErrExpired):
		Fail(w, tools.NewProblem(tools.CodeTicketExpired, ""))
		return
	case errors.Is(err, ErrOtherModule):
		a.cfg.Alert(AlertTicket, fmt.Sprintf("a ticket of the module %s (uid %d) presented by uid %d, pid %d: "+
			"it no longer serves", m.Module, m.UID, peer.UID, peer.PID))
		Fail(w, tools.NewProblem(tools.CodeUnauthenticated, ""))
		return
	case err != nil:
		Fail(w, tools.NewProblem(tools.CodeUnauthenticated, ""))
		return
	}
	// A path to clean would be redirected by the mux: it is no route either.
	if _, pattern := a.mux.Handler(r); pattern == "" || path.Clean(r.URL.Path) != r.URL.Path {
		Fail(w, tools.NewProblem(tools.CodeNotFound, ""))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxBody)
	// The call ends when its ticket dies: a consent withdrawn cuts it at once.
	ctx, done := a.cfg.Tickets.Begin(r.Context(), m)
	defer done()
	a.mux.ServeHTTP(w, r.WithContext(context.WithValue(ctx, callKey{}, &Call{Mandate: m, Peer: peer})))
}

// refused writes the line of a call the judge refused: the route's scope and the code, as a
// route writes its own (module.call).
func (a *API) refused(m Mandate, scope Scope, p *tools.Problem) {
	if a.cfg.Audit == nil {
		return
	}
	e := audit.Event{Action: audit.ActionModuleCall, Account: &audit.Account{ID: m.Account, Address: m.Address},
		Target: moduleTarget(m.Module), Scope: string(scope), Result: audit.ResultRefused, Code: p.Code}
	if p.Code == tools.CodeUnavailable {
		e.Result = audit.ResultError
	}
	if err := a.cfg.Audit.Record(e); err != nil {
		a.cfg.Log.Error("modules: a refusal's line not written to the audit log", "module", m.Module,
			"error", err.Error())
	}
}

// ticketOf reads the one ticket a request bears.
func ticketOf(h http.Header) (string, bool) {
	v := h.Values("Authorization")
	if len(v) != 1 {
		return "", false
	}
	scheme, ticket, ok := strings.Cut(v[0], " ")
	if !ok || !strings.EqualFold(scheme, "Ticket") || ticket == "" || len(ticket) > maxTicket {
		return "", false
	}
	for _, c := range []byte(ticket) {
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '-' || c == '_') {
			return "", false
		}
	}
	return ticket, true
}

// Fail writes a refusal: application/problem+json, with Retry-After when the problem has one.
func Fail(w http.ResponseWriter, p *tools.Problem) {
	w.Header().Set("Content-Type", "application/problem+json")
	if p.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(p.RetryAfter))
	}
	w.WriteHeader(p.Status)
	json.NewEncoder(w).Encode(p)
}
