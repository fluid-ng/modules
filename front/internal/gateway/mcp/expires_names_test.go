package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// The end date of the grant travels under two names: the new one, and the one that the MCP clients
// already read (they warn their user from it). Both carry the same value on every authenticated
// answer, and neither on a 401. The old one goes two GAs after the renaming, said in the CHANGELOG
// and in the guide.
const (
	headerExpiresNew = "Fluid-Ng-Token-Expires"
	headerExpiresOld = "Zcs-Ng-Token-Expires"
)

func TestExpiresInBothNames(t *testing.T) {
	want := "Mon, 14 Dec 2026 09:00:00 GMT"
	sess := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}, expires: testExpires}
	s := newServer(t, &fakeAuth{session: sess})
	for name, r := range map[string]*http.Request{
		"discover": newRequest(methodDiscover, nil),
		"call":     newRequest(methodToolsCall, map[string]any{"name": tools.NameFolders}),
		"bad JSON": withBody(newRequest(methodDiscover, nil), `{`),
	} {
		w := serve(s, r)
		for _, h := range []string{headerExpiresNew, headerExpiresOld} {
			if got := w.Header().Values(h); len(got) != 1 || got[0] != want {
				t.Errorf("%s (%d): %s = %q, want one value %q", name, w.Code, h, got, want)
			}
		}
	}
	// A 401 carries neither, whatever the cause.
	noToken := newRequest(methodDiscover, nil)
	noToken.Header.Del("Authorization")
	dead := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}, expires: testExpires,
		call: func(context.Context, string, json.RawMessage) (tools.Outcome, *tools.Problem) {
			return tools.Outcome{}, tools.NewProblem(tools.CodeUnauthenticated, "")
		}}
	for name, w := range map[string]*httptest.ResponseRecorder{
		"no token":         serve(s, noToken),
		"dead during call": serve(newServer(t, &fakeAuth{session: dead}), newRequest(methodToolsCall, map[string]any{"name": tools.NameFolders})),
	} {
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d", name, w.Code)
		}
		for _, h := range []string{headerExpiresNew, headerExpiresOld} {
			if w.Header().Values(h) != nil {
				t.Errorf("%s: %s on a 401: %v", name, h, w.Header())
			}
		}
	}
	// No end date: neither.
	none := &stubSession{scopes: []tools.Scope{tools.ScopeSearch}}
	w := serve(newServer(t, &fakeAuth{session: none}), newRequest(methodDiscover, nil))
	for _, h := range []string{headerExpiresNew, headerExpiresOld} {
		if w.Header().Values(h) != nil {
			t.Errorf("no end date: %s: %v", h, w.Header())
		}
	}
}
