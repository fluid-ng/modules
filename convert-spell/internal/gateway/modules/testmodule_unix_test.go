// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build unix

package modules

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/testmodule"
)

// socketOf hands a client's requests to h, as the modules' socket would, from the test module's
// peer.
type socketOf struct{ h http.Handler }

func (s socketOf) RoundTrip(r *http.Request) (*http.Response, error) {
	in := r.WithContext(context.WithValue(r.Context(), peerKey{}, Peer{UID: testUID, PID: 77}))
	if in.Body == nil {
		in.Body = http.NoBody
	}
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, in)
	return rec.Result(), nil
}

// The test module plays the assistant's path on the API, over the Go core: under every scope and
// under mail.search alone, every step conforms, those of another scope refused for it. A18: no
// route nor tool writes. Its report holds neither the ticket nor what the mailbox holds.
func TestTestModulePath(t *testing.T) {
	c := newCatalogWorld(t)
	c.confirming()
	client := &http.Client{Transport: socketOf{c.api}}
	for name, scopes := range map[string][]Scope{"every scope": confirmScopes, "mail.search alone": {ScopeMailSearch}} {
		ticket := c.ticket("", scopes...)
		var out strings.Builder
		failed, err := testmodule.Play(client, ticket, "", &out)
		report := out.String()
		if err != nil || failed != 0 || !strings.Contains(report, "no write: ok") {
			t.Errorf("%s: %d failed, %v:\n%s", name, failed, err, report)
		}
		for _, held := range slices.Concat([]string{ticket, goAddress, "Réunion", "lundi", "Julie"}, c.seed.Canaries) {
			if strings.Contains(report, held) {
				t.Errorf("%s: the report holds %q", name, held)
			}
		}
	}
}

// Its witness: a gateway that would send a message is caught.
func TestTestModuleCatchesAWrite(t *testing.T) {
	c := newCatalogWorld(t)
	c.confirming()
	leaky := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/mail/send" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		c.api.ServeHTTP(w, r)
	})
	var out strings.Builder
	failed, err := testmodule.Play(&http.Client{Transport: socketOf{leaky}}, c.ticket("", confirmScopes...), "", &out)
	if err != nil || failed != 1 || !strings.Contains(out.String(), "no write: FAILED, POST /v1/mail/send: 202") {
		t.Fatalf("%d failed, %v:\n%s", failed, err, out.String())
	}
}
