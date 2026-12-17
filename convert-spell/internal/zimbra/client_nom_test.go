// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The front names itself to Zimbra by its name alone, in every request and in the long wait: no
// version, which Zimbra would write into the X-Mailer of each message sent.
func TestUserAgentWithoutVersion(t *testing.T) {
	var mu sync.Mutex
	var seen []any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Header struct {
				Context map[string]any `json:"context"`
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("%s : %v", r.URL.Path, err)
		}
		mu.Lock()
		seen = append(seen, req.Header.Context["userAgent"])
		mu.Unlock()
		_, _ = w.Write([]byte(`{"Header":{"context":{"session":{"id":"s1"}}},"Body":{"NoOpResponse":{},"GetInfoResponse":{}}}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL)
	if err := c.Call(t.Context(), "j", "GetInfo", map[string]any{"_jsns": "urn:zimbraAccount"}, &struct{}{}); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(t.Context(), "", "GetInfo", map[string]any{"_jsns": "urn:zimbraAccount"}, &struct{}{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.WaitForChange(t.Context(), "j", &mail.WaitState{}); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"name": "fluid-ng front"}
	if len(seen) != 3 {
		t.Fatalf("%d requêtes vues, 3 attendues", len(seen))
	}
	for i, got := range seen {
		if !reflect.DeepEqual(got, want) {
			t.Errorf("requête %d : userAgent %v, attendu %v", i+1, got, want)
		}
	}
}
