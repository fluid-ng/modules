// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
)

// fakeHooks plays the relay of the plugin points as the contract says (docs/api-plugins-1.0.md § 5.2; HookCall and HookList of the core's openapi):
// it refuses as the real one will, by RFC 9457 problems with a `code`, and answers the call as the test says.
type fakeHooks struct {
	Lists      map[string][]map[string]any // the points by "<account>|<type>"
	ListStatus int                         // when set, the list answers this status
	Known      map[string]bool             // "plugin/hook" the core has registered
	Calls      []map[string]any            // the bodies of the calls it took
	Answer     func(w http.ResponseWriter, body map[string]any)
}

func problem(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	m := map[string]any{"type": "about:blank", "status": status, "detail": "the detail of the core, which no page says"}
	if code != "" {
		m["code"] = code
	}
	json.NewEncoder(w).Encode(m)
}

// listed says that the session lists the account.
func (f *fakeCore) listed(acct string) bool {
	if acct == "A1" {
		return true
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.Shared[acct]
	return ok
}

func (f *fakeCore) hooksRoute(w http.ResponseWriter, r *http.Request, body map[string]any) {
	if r.Header.Get("Authorization") != "Bearer tok-a" {
		w.Header().Set("WWW-Authenticate", "Bearer")
		problem(w, http.StatusUnauthorized, "")
		return
	}
	h := f.Hooks
	if r.URL.Path == hooksPath {
		if r.Method != http.MethodGet {
			problem(w, http.StatusMethodNotAllowed, "")
			return
		}
		q := r.URL.Query()
		if q.Get("accountId") == "" || q.Get("type") != "" && q.Get("type") != "Email" {
			problem(w, http.StatusBadRequest, "bad_request")
			return
		}
		if !f.listed(q.Get("accountId")) {
			problem(w, http.StatusForbidden, "account_not_listed")
			return
		}
		if h.ListStatus != 0 {
			problem(w, h.ListStatus, "")
			return
		}
		list := h.Lists[q.Get("accountId")+"|"+q.Get("type")]
		if list == nil {
			list = []map[string]any{}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"hooks": list})
		return
	}
	if r.Method != http.MethodPost {
		problem(w, http.StatusMethodNotAllowed, "")
		return
	}
	name := strings.TrimPrefix(r.URL.Path, hooksPath+"/")
	// A member the core does not know is refused, not passed on (HookCall: additionalProperties false).
	ctx, _ := body["context"].(map[string]any)
	for k := range body {
		if !slices.Contains([]string{"context", "action", "form", "blocks"}, k) {
			problem(w, http.StatusBadRequest, "bad_request")
			return
		}
	}
	acct, _ := ctx["accountId"].(string)
	_, hasType := ctx["type"]
	_, hasID := ctx["id"]
	_, hasForm := body["form"]
	_, hasAction := body["action"]
	for k := range ctx {
		if !slices.Contains([]string{"accountId", "type", "id"}, k) {
			problem(w, http.StatusBadRequest, "bad_request")
			return
		}
	}
	if ctx == nil || acct == "" || body["blocks"] != "1.0" || hasType != hasID || hasForm && !hasAction ||
		hasType && ctx["type"] != "Email" || !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		problem(w, http.StatusBadRequest, "bad_request")
		return
	}
	if !f.listed(acct) {
		problem(w, http.StatusForbidden, "account_not_listed")
		return
	}
	if !h.Known[name] {
		problem(w, http.StatusNotFound, "unknown_hook")
		return
	}
	f.mu.Lock()
	h.Calls = append(h.Calls, body)
	f.mu.Unlock()
	if h.Answer != nil {
		h.Answer(w, body)
		return
	}
	sse(w, ": open\n\n", "event: block\ndata: {\"type\":\"text\",\"text\":\"hello\"}\n\n", "event: end\ndata: {}\n\n")
}

// sse writes server-sent events, flushed one by one.
func sse(w http.ResponseWriter, parts ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	for _, p := range parts {
		w.Write([]byte(p))
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
	}
}
