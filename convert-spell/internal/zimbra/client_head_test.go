// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// TestRawSourceHead: the start of a source is asked uncompressed, an answer compressed all the same
// is refused, and RawSource keeps the transport's own gzip.
func TestRawSourceHead(t *testing.T) {
	const source = "Subject: x\r\n\r\nBonjour\r\n"
	var mu sync.Mutex
	asked := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("id")
		mu.Lock()
		asked[id] = r.Header.Get("Accept-Encoding")
		mu.Unlock()
		w.Header().Set("Content-Type", "text/plain")
		if id == "2" { // compressed whatever was asked
			w.Header().Set("Content-Encoding", "gzip")
			z := gzip.NewWriter(w)
			io.WriteString(z, source)
			z.Close()
			return
		}
		io.WriteString(w, source)
	}))
	defer srv.Close()
	rt := http.DefaultTransport.(*http.Transport).Clone()
	defer rt.CloseIdleConnections()
	c := NewClientVia(srv.URL, rt, nil)
	ctx := context.Background()

	blob, err := c.RawSourceHead(ctx, "jeton", "1")
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(blob.Body)
	blob.Body.Close()
	if err != nil || string(b) != source {
		t.Fatalf("%q %v", b, err)
	}
	if blob, err := c.RawSourceHead(ctx, "jeton", "2"); err == nil {
		blob.Body.Close()
		t.Error("a compressed answer read as the source")
	}
	blob, err = c.RawSource(ctx, "jeton", "3")
	if err != nil {
		t.Fatal(err)
	}
	blob.Body.Close()
	mu.Lock()
	defer mu.Unlock()
	if asked["1"] != "identity" || asked["2"] != "identity" {
		t.Errorf("the start of a source asked with Accept-Encoding %q and %q", asked["1"], asked["2"])
	}
	if asked["3"] != "gzip" {
		t.Errorf("RawSource asked with Accept-Encoding %q, not the transport's gzip", asked["3"])
	}
}
