// SPDX-License-Identifier: AGPL-3.0-or-later

package httpauth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestA401CarriesAChallengeAndNothingElseDoes(t *testing.T) {
	h := Challenge("webmail", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/own":
			w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
			w.WriteHeader(http.StatusUnauthorized)
		case "/implicit":
			w.Write([]byte("ok"))
		default:
			http.Error(w, "no", http.StatusUnauthorized)
		}
	}))
	for path, want := range map[string]string{"/": `Session realm="webmail"`, "/own": `Basic realm="x"`, "/implicit": ""} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if got := rec.Header().Get("WWW-Authenticate"); got != want {
			t.Errorf("%s: WWW-Authenticate = %q, want %q", path, got, want)
		}
	}
}

func TestTheWrapperKeepsFlushing(t *testing.T) {
	rec := httptest.NewRecorder()
	Challenge("x", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("a"))
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("flush through the wrapper: %v", err)
		}
	})).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if !rec.Flushed {
		t.Error("not flushed")
	}
}
