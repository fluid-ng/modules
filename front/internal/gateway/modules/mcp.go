// SPDX-License-Identifier: AGPL-3.0-or-later

package modules

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/mcp"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// PathMCP is where a module speaks MCP, on its socket.
const PathMCP = "/v1/mcp"

// newMCP builds the MCP server of the modules' socket: the door's, at PathMCP, serving the
// modules' catalogue. Its requests come through the API, which judged the ticket: the session is
// the call's, and no bearer token is read. The refusal of Origin and the bound of 1 MiB stay.
func (c *Catalog) newMCP() (*mcp.Server, error) {
	return mcp.New(mcp.Config{Path: PathMCP, Modules: true, Version: c.cfg.Version, Authenticate: c.session})
}

// serveMCP answers a module's MCP request. Its route is judged for no scope, as /v1/me is:
// tools/list gives the tools of the scopes in force, and a tools/call runs as a route's tool does,
// with Run, counted in the caps and written in the audit log. As at the door, the other methods
// read nothing of the core, and are neither counted nor written. A call its ticket cuts, at its
// end or by a withdrawal, is answered, as a route's is.
func (c *Catalog) serveMCP(w http.ResponseWriter, r *http.Request, _ *Call) { c.mcp.ServeHTTP(w, r) }

// errNoCall is a request that reached the MCP server without the call the API judged: none does.
var errNoCall = errors.New("modules: an MCP request without its call")

// session is the MCP session of a request: the call the API judged, from the request's context.
func (c *Catalog) session(r *http.Request) (mcp.Session, error) {
	call, _ := r.Context().Value(callKey{}).(*Call)
	if call == nil || call.Module == nil || call.Consent == nil {
		return nil, errNoCall
	}
	return &mcpSession{c: c, call: call}, nil
}

// mcpSession serves mcp.Session for one request, under the mandate of its ticket.
type mcpSession struct {
	c    *Catalog
	call *Call
}

// Scopes are those of the tools among the scopes in force: the module's approved, the account's
// consented, and the ticket's.
func (s *mcpSession) Scopes() []tools.Scope { return toolScopes(s.c.scopes(s.call)) }

// Call runs a tool as a route's tool runs.
func (s *mcpSession) Call(ctx context.Context, name string, args json.RawMessage) (tools.Outcome,
	*tools.Problem) {
	return s.c.Run(ctx, s.call, name, args)
}

// Expires is the end of the ticket.
func (s *mcpSession) Expires() time.Time { return s.call.Mandate.Expires }

// Close drops nothing: the call of the ticket ends with the request, in API.ServeHTTP.
func (s *mcpSession) Close() {}
