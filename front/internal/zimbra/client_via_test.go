// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// TestNewClientVia: the calls and the reads of messages go through the same transport, the reads
// without the calls' timeout, and neither follows a redirection that check refuses.
func TestNewClientVia(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/service/soap/NoOpRequest":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"Body":{"NoOpResponse":{}}}`)
		case "/service/content/get":
			w.Header().Set("Content-Type", "text/plain")
			io.WriteString(w, "Subject: x\r\n\r\n")
		default:
			http.Redirect(w, r, "/ailleurs", http.StatusFound)
		}
	}))
	defer srv.Close()
	var through atomic.Int32
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		through.Add(1)
		return http.DefaultTransport.RoundTrip(r)
	})
	c := NewClientVia(srv.URL+"/", rt, func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse })
	if c.Base != srv.URL || c.HTTP.Timeout != 30*time.Second || c.Stream == nil || c.Stream.Timeout != 0 {
		t.Fatalf("%q %v %+v", c.Base, c.HTTP.Timeout, c.Stream)
	}
	ctx := context.Background()
	if err := c.Call(ctx, "", "NoOp", map[string]any{}, nil); err != nil {
		t.Fatal(err)
	}
	blob, err := c.RawSource(ctx, "tok", "257")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(blob.Body)
	blob.Body.Close()
	if string(body) != "Subject: x\r\n\r\n" || through.Load() != 2 {
		t.Fatalf("%q, %d requests through rt", body, through.Load())
	}
	if _, err := c.Download(ctx, "tok", "257", "2"); err == nil || through.Load() != 3 {
		t.Fatalf("a redirection followed: %v, %d requests", err, through.Load())
	}
}
