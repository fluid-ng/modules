// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build unix

package modules

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// api is the world's API, with two routes: one under mail.read, one under contacts.read. Each
// answers the account and the module of its call.
func (w *world) api() *API {
	w.t.Helper()
	a, err := NewAPI(APIConfig{Tickets: w.tickets, Judge: w.judge, Alert: w.alert, Log: discard})
	if err != nil {
		w.t.Fatal(err)
	}
	served := func(rw http.ResponseWriter, r *http.Request, c *Call) {
		if _, err := io.ReadAll(r.Body); err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				Fail(rw, tools.NewProblem(tools.CodePayloadTooLarge, ""))
				return
			}
		}
		json.NewEncoder(rw).Encode(map[string]string{"account": c.Mandate.Account, "module": c.Module.Record.ID})
	}
	a.Handle("POST /v1/read", ScopeMailRead, served)
	a.Handle("GET /v1/contacts", ScopeContactsRead, served)
	return a
}

// call sends a request to the API as the peer of that uid would, with that Authorization.
func (w *world) call(a *API, uid uint32, method, path, auth string, body io.Reader) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, body)
	if auth != "" {
		r.Header.Set("Authorization", auth)
	}
	r = r.WithContext(context.WithValue(r.Context(), peerKey{}, Peer{UID: uid, PID: 77}))
	rec := httptest.NewRecorder()
	a.ServeHTTP(rec, r)
	return rec
}

// code reads the code of a refusal, and checks its form: application/problem+json, not cached.
func code(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if rec.Code == http.StatusOK {
		return ""
	}
	var p tools.Problem
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("content type %q", ct)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || p.Status != rec.Code {
		t.Fatalf("problem %q: %v", rec.Body, err)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("cached")
	}
	return p.Code
}

func TestAPIWitness(t *testing.T) {
	w := newWorld(t)
	a := w.api()
	rec := w.call(a, testUID, "POST", "/v1/read", "Ticket "+w.issue(ScopeMailRead), strings.NewReader("{}"))
	var got map[string]string
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got["account"] != testAccount ||
		got["module"] != testModule {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("cached")
	}
}

// A ticket past its end: ticket_expired; the same ticket a second before, served.
func TestAPIExpired(t *testing.T) {
	w := newWorld(t)
	a := w.api()
	ticket := "Ticket " + w.issue(ScopeMailRead)
	w.now = w.now.Add(2*time.Minute - time.Second)
	if c := code(t, w.call(a, testUID, "POST", "/v1/read", ticket, nil)); c != "" {
		t.Fatalf("witness, a second before: %s", c)
	}
	w.now = w.now.Add(time.Second)
	if c := code(t, w.call(a, testUID, "POST", "/v1/read", ticket, nil)); c != tools.CodeTicketExpired {
		t.Fatalf("at its end: %s", c)
	}
}

// A ticket presented by the uid of another module: refused, with an alert; and it no longer
// serves its own module.
func TestAPIOtherModule(t *testing.T) {
	w := newWorld(t)
	a := w.api()
	ticket := "Ticket " + w.issue(ScopeMailRead)
	if c := code(t, w.call(a, testUID, "POST", "/v1/read", ticket, nil)); c != "" {
		t.Fatalf("witness: %s", c)
	}
	if c := code(t, w.call(a, testUID+1, "POST", "/v1/read", ticket, nil)); c != tools.CodeUnauthenticated {
		t.Fatalf("another uid: %s", c)
	}
	if len(w.alerts) != 1 || !strings.HasPrefix(w.alerts[0], AlertTicket+": a ticket of the module "+testModule) ||
		!strings.Contains(w.alerts[0], "presented by uid 4243, pid 77") {
		t.Fatalf("alerts: %q", w.alerts)
	}
	if c := code(t, w.call(a, testUID, "POST", "/v1/read", ticket, nil)); c != tools.CodeUnauthenticated {
		t.Fatalf("its own module after: %s", c)
	}
}

// A scope of the manifest the account did not consent to: scope_not_granted.
func TestAPIScopeNotConsented(t *testing.T) {
	w := newWorld(t)
	a := w.api()
	ticket := "Ticket " + w.issue(ScopeMailRead, ScopeContactsRead)
	if c := code(t, w.call(a, testUID, "POST", "/v1/read", ticket, nil)); c != "" {
		t.Fatalf("witness: %s", c)
	}
	if c := code(t, w.call(a, testUID, "GET", "/v1/contacts", ticket, nil)); c != tools.CodeScopeNotGranted {
		t.Fatalf("contacts.read: %s", c)
	}
	w.remove(consentFile(testAccount))
	if c := code(t, w.call(a, testUID, "POST", "/v1/read", ticket, nil)); c != tools.CodeConsentRequired {
		t.Fatalf("consent removed: %s", c)
	}
}

// A scope withdrawn from the module's approval holds at the next call, under a ticket issued before
// it, without a vouching or a signal; approved again, the same ticket is served again. A module
// removed is refused at its next call.
func TestAPIScopeWithdrawn(t *testing.T) {
	w := newWorld(t)
	a := w.api()
	ticket := "Ticket " + w.issue(ScopeMailRead)
	if c := code(t, w.call(a, testUID, "POST", "/v1/read", ticket, nil)); c != "" {
		t.Fatalf("witness: %s", c)
	}
	w.activate(w.in.manifest, ScopeMailSearch)
	if c := code(t, w.call(a, testUID, "POST", "/v1/read", ticket, nil)); c != tools.CodeScopeNotGranted {
		t.Fatalf("withdrawn: %s", c)
	}
	w.activate(w.in.manifest, ScopeMailSearch, ScopeMailRead)
	if c := code(t, w.call(a, testUID, "POST", "/v1/read", ticket, nil)); c != "" {
		t.Fatalf("approved again: %s", c)
	}
	w.remove(recordFile(testModule))
	if c := code(t, w.call(a, testUID, "POST", "/v1/read", ticket, nil)); c != tools.CodeUnauthenticated {
		t.Fatalf("removed: %s", c)
	}
}

// What is not a ticket of a known route is refused, in the contract's codes.
func TestAPIRefusals(t *testing.T) {
	w := newWorld(t)
	a := w.api()
	ticket := w.issue(ScopeMailRead)
	cases := []struct {
		name, method, path, auth, code string
	}{
		{"no ticket", "POST", "/v1/read", "", tools.CodeUnauthenticated},
		{"a bearer", "POST", "/v1/read", "Bearer " + ticket, tools.CodeUnauthenticated},
		{"a ticket unknown", "POST", "/v1/read", "Ticket AAAA", tools.CodeUnauthenticated},
		{"a ticket with a space", "POST", "/v1/read", "Ticket " + ticket + " x", tools.CodeUnauthenticated},
		{"a ticket too long", "POST", "/v1/read", "Ticket " + strings.Repeat("A", 65), tools.CodeUnauthenticated},
		{"a ticket of other characters", "POST", "/v1/read", "Ticket " + ticket[:42] + "=", tools.CodeUnauthenticated},
		{"no such route", "GET", "/v1/nothing", "Ticket " + ticket, tools.CodeNotFound},
		{"another method", "GET", "/v1/read", "Ticket " + ticket, tools.CodeNotFound},
		{"a path to clean", "POST", "/v1//read", "Ticket " + ticket, tools.CodeNotFound},
		{"a path with a dot", "POST", "/v1/./read", "Ticket " + ticket, tools.CodeNotFound},
		{"lower case scheme", "POST", "/v1/read", "ticket " + ticket, ""},
	}
	for _, c := range cases {
		if got := code(t, w.call(a, testUID, c.method, c.path, c.auth, nil)); got != c.code {
			t.Errorf("%s: %q, want %q", c.name, got, c.code)
		}
	}
	// Two Authorization headers: refused, though one is right.
	r := httptest.NewRequest("POST", "/v1/read", nil)
	r.Header.Add("Authorization", "Ticket "+ticket)
	r.Header.Add("Authorization", "Ticket "+ticket)
	r = r.WithContext(context.WithValue(r.Context(), peerKey{}, Peer{UID: testUID}))
	rec := httptest.NewRecorder()
	a.ServeHTTP(rec, r)
	if got := code(t, rec); got != tools.CodeUnauthenticated {
		t.Errorf("two headers: %q", got)
	}
	// A request that did not come through Guard has no peer: refused.
	r = httptest.NewRequest("POST", "/v1/read", nil)
	r.Header.Set("Authorization", "Ticket "+ticket)
	rec = httptest.NewRecorder()
	a.ServeHTTP(rec, r)
	if got := code(t, rec); got != tools.CodeUnauthenticated {
		t.Errorf("no peer: %q", got)
	}
}

// A body past 1 MiB is cut where the route reads it.
func TestAPIBodyBound(t *testing.T) {
	w := newWorld(t)
	a := w.api()
	ticket := "Ticket " + w.issue(ScopeMailRead)
	whole := strings.NewReader(strings.Repeat(" ", MaxBody))
	if c := code(t, w.call(a, testUID, "POST", "/v1/read", ticket, whole)); c != "" {
		t.Fatalf("witness, 1 MiB: %s", c)
	}
	big := strings.NewReader(strings.Repeat(" ", MaxBody+1))
	if c := code(t, w.call(a, testUID, "POST", "/v1/read", ticket, big)); c != tools.CodePayloadTooLarge {
		t.Fatalf("one byte more: %s", c)
	}
}
