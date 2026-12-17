// SPDX-License-Identifier: AGPL-3.0-or-later

package spell

import (
	"bytes"
	"context"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

type stubSpeller struct {
	dicts map[string]bool
	bad   map[string][]string
	err   error
	asked []string // words of the last Check
	dict  string
}

func (s *stubSpeller) Resolve(name string) (string, bool) {
	if s.dicts[name] {
		return name, true
	}
	if i := strings.IndexByte(name, '_'); i > 0 && s.dicts[name[:i]] {
		return name[:i], true
	}
	return "", false
}

func (s *stubSpeller) Check(_ context.Context, dict string, words []string) ([]Misspelling, error) {
	s.dict, s.asked = dict, append([]string(nil), words...)
	if s.err != nil {
		return nil, s.err
	}
	var out []Misspelling
	for _, w := range words {
		if sugs, ok := s.bad[w]; ok {
			out = append(out, Misspelling{w, sugs})
		}
	}
	return out, nil
}

func newStub() *stubSpeller {
	return &stubSpeller{
		dicts: map[string]bool{"fr": true, "en": true},
		bad:   map[string][]string{"mond": {"monde", "mont"}, "xyz": nil},
	}
}

// mailboxdForm builds the request the way CheckSpelling.java does (zm-mailbox,
// service/mail/CheckSpelling.java): form fields dictionary, text, ignore (joined with commas) and
// ignoreAllCaps=on, encoded in UTF-8.
func mailboxdForm(dict, text string, ignore []string, allCaps bool) *http.Request {
	v := url.Values{}
	if dict != "" {
		v.Set("dictionary", dict)
	}
	v.Set("text", text)
	if len(ignore) > 0 {
		v.Set("ignore", strings.Join(ignore, ","))
	}
	if allCaps {
		v.Set("ignoreAllCaps", "on")
	}
	r := httptest.NewRequest(http.MethodPost, "/aspell.php", strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	r.RemoteAddr = "127.0.0.1:41000"
	return r
}

// parseLikeMailboxd reads the answer as CheckSpelling.java does: line by line, trimmed, split at
// the first colon, which must not be the first character.
func parseLikeMailboxd(body string) map[string]string {
	out := map[string]string{}
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		if i := strings.IndexByte(line, ':'); i > 0 {
			out[line[:i]] = line[i+1:]
		}
	}
	return out
}

func TestHandlerAnswersLikeAspellPHP(t *testing.T) {
	s := newStub()
	h := NewHandler(Handler{Speller: s})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, mailboxdForm("fr_FR", "Bonjour le mond, xyz et le mond", []string{"blog"}, true))

	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/plain; charset=UTF-8" {
		t.Errorf("Content-Type %q: without the charset, mailboxd reads ISO-8859-1", ct)
	}
	if got, want := w.Body.String(), "mond:monde,mont\nxyz:\n"; got != want {
		t.Errorf("body %q, want %q", got, want)
	}
	if want := map[string]string{"mond": "monde,mont", "xyz": ""}; !reflect.DeepEqual(parseLikeMailboxd(w.Body.String()), want) {
		t.Errorf("mailboxd would read %v", parseLikeMailboxd(w.Body.String()))
	}
	if s.dict != "fr" {
		t.Errorf("dictionary %q, want fr (from fr_FR)", s.dict)
	}
}

func TestHandlerNothingMisspelled(t *testing.T) {
	h := NewHandler(Handler{Speller: newStub()})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, mailboxdForm("fr", "Bonjour le monde", nil, false))
	if w.Code != http.StatusOK || w.Body.Len() != 0 {
		t.Errorf("status %d, body %q; want 200 and an empty body", w.Code, w.Body)
	}
}

func TestHandlerPassesIgnoredWordsAndCaps(t *testing.T) {
	s := newStub()
	h := NewHandler(Handler{Speller: s})
	h.ServeHTTP(httptest.NewRecorder(), mailboxdForm("fr", "blog Zimbra ONU mond", []string{"blog", "Zimbra"}, true))
	if want := []string{"mond"}; !reflect.DeepEqual(s.asked, want) {
		t.Errorf("checked %q, want %q", s.asked, want)
	}
}

func TestHandlerDefaultDictionary(t *testing.T) {
	s := newStub()
	h := NewHandler(Handler{Speller: s})
	h.ServeHTTP(httptest.NewRecorder(), mailboxdForm("", "mond", nil, false))
	if s.dict != "en" {
		t.Errorf("dictionary %q, want en (en_EN, the default of aspell.php)", s.dict)
	}
}

func TestHandlerFailures(t *testing.T) {
	cases := []struct {
		name string
		s    *stubSpeller
		dict string
	}{
		{"unknown dictionary", newStub(), "de_DE"},
		{"engine error", &stubSpeller{dicts: map[string]bool{"fr": true}, err: errors.New("boom")}, "fr"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := NewHandler(Handler{Speller: c.s})
			w := httptest.NewRecorder()
			h.ServeHTTP(w, mailboxdForm(c.dict, "mond", nil, false))
			if w.Code != http.StatusInternalServerError || w.Body.String() != failure {
				t.Errorf("status %d, body %q", w.Code, w.Body)
			}
		})
	}
}

func TestHandlerTestFormWithoutText(t *testing.T) {
	h := NewHandler(Handler{Speller: newStub()})
	r := httptest.NewRequest(http.MethodGet, "/aspell.php", nil)
	r.RemoteAddr = "127.0.0.1:1"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `name="ignoreAllCaps"`) {
		t.Errorf("status %d, body %q", w.Code, w.Body)
	}
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Error("test form without CSP")
	}
}

func TestHandlerMultipartLikeTheTestForm(t *testing.T) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	mw.WriteField("text", "le mond")
	mw.WriteField("dictionary", "fr")
	mw.Close()
	r := httptest.NewRequest(http.MethodPost, "/aspell.php", &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.RemoteAddr = "127.0.0.1:1"
	w := httptest.NewRecorder()
	NewHandler(Handler{Speller: newStub()}).ServeHTTP(w, r)
	if w.Body.String() != "mond:monde,mont\n" {
		t.Errorf("status %d, body %q", w.Code, w.Body)
	}
}

func TestHandlerRefusesOtherCallers(t *testing.T) {
	r := mailboxdForm("fr", "mond", nil, false)
	r.RemoteAddr = "192.0.2.10:5000"
	w := httptest.NewRecorder()
	NewHandler(Handler{Speller: newStub()}).ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("status %d from a remote caller, want 403", w.Code)
	}

	r = mailboxdForm("fr", "mond", nil, false)
	r.RemoteAddr = "192.0.2.10:5000"
	w = httptest.NewRecorder()
	NewHandler(Handler{Speller: newStub(), Allowed: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}}).ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Errorf("status %d from an allowed network, want 200", w.Code)
	}

	r = mailboxdForm("fr", "mond", nil, false)
	r.RemoteAddr = "[::ffff:127.0.0.1]:5000"
	w = httptest.NewRecorder()
	NewHandler(Handler{Speller: newStub()}).ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Errorf("status %d from loopback written as IPv4-mapped, want 200", w.Code)
	}
}

func TestHandlerBounds(t *testing.T) {
	h := NewHandler(Handler{Speller: newStub(), MaxBody: 64})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, mailboxdForm("fr", strings.Repeat("mond ", 50), nil, false))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status %d for a large body, want 413", w.Code)
	}

	s := newStub()
	h = NewHandler(Handler{Speller: s, MaxWords: 2, MaxWordLen: 10})
	h.ServeHTTP(httptest.NewRecorder(), mailboxdForm("fr", "un "+strings.Repeat("a", 11)+" deux trois", nil, false))
	if want := []string{"un", "deux"}; !reflect.DeepEqual(s.asked, want) {
		t.Errorf("checked %q, want %q", s.asked, want)
	}

	r := mailboxdForm("fr", "mond", nil, false)
	r.Method = http.MethodPut
	w = httptest.NewRecorder()
	NewHandler(Handler{Speller: newStub()}).ServeHTTP(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("status %d for PUT, want 405", w.Code)
	}
}

func TestHandlerFormatGuards(t *testing.T) {
	h := NewHandler(Handler{MaxSuggestions: 3})
	got := h.format([]Misspelling{
		{"mond", []string{"monde", "a,b", "", "mont", "mon", "mono"}},
		{"mond", []string{"again"}},
		{"bad:word", []string{"x"}},
		{"line\nbreak", nil},
		{"", nil},
	})
	if want := "mond:monde,mont,mon\n"; got != want {
		t.Errorf("format = %q, want %q", got, want)
	}
}

func TestHandlerHealthAndUnknownPath(t *testing.T) {
	h := NewHandler(Handler{Speller: newStub()})
	for path, code := range map[string]int{"/healthz": 200, "/sante": 404, "/index.php": 404, "/aspell.php/../x": 404} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.URL.Path = path
		r.RemoteAddr = "127.0.0.1:1"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code {
			t.Errorf("%s: status %d, want %d", path, w.Code, code)
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/healthz", nil)
	r.RemoteAddr = "127.0.0.1:1"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET" {
		t.Errorf("POST /healthz: status %d, Allow %q", w.Code, w.Header().Get("Allow"))
	}
}

func TestHandlerTypographicApostrophe(t *testing.T) {
	s := newStub()
	s.bad["l'étté"] = []string{"l'été"}
	h := NewHandler(Handler{Speller: s})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, mailboxdForm("fr", "aujourd’hui et l’étté", nil, false))
	if want := []string{"aujourd'hui", "et", "l'étté"}; !reflect.DeepEqual(s.asked, want) {
		t.Errorf("engine got %q, want %q", s.asked, want)
	}
	if got, want := w.Body.String(), "l’étté:l’été\n"; got != want {
		t.Errorf("body %q, want %q: Classic looks for the word as written", got, want)
	}
}
