// SPDX-License-Identifier: AGPL-3.0-or-later

package spell

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// Speller is what the handler needs from a Checker.
type Speller interface {
	Resolve(name string) (string, bool)
	Check(ctx context.Context, dict string, words []string) ([]Misspelling, error)
}

// Handler answers on /aspell.php like Zimbra's script, so that zimbraSpellCheckURL can point to it
// without any change in mailboxd or Classic.
//
// The form (application/x-www-form-urlencoded or multipart/form-data, in the query string too):
//
//	text           the text to check
//	dictionary     dictionary name (en_EN by default, as in aspell.php)
//	ignore         words to ignore, separated by blanks or commas
//	ignoreAllCaps  "on" to skip words in capitals
//
// The answer, text/plain in UTF-8: one line per misspelled word, "word:sugg1,sugg2", and an
// empty body if all is well. Without text, the test form of aspell.php. On failure, a 500 with a
// one-line message, which mailboxd turns into a SOAP fault.
type Handler struct {
	Speller        Speller
	Allowed        []netip.Prefix // callers allowed; the loopback addresses if empty
	MaxBody        int64          // bytes
	MaxWords       int            // words checked per request; beyond, the rest is left out
	MaxWordLen     int            // longer words are not checked (bytes)
	MaxSuggestions int
	Timeout        time.Duration // per request
	Concurrency    int           // requests checked at once; others wait within Timeout
	Log            *slog.Logger

	slots chan struct{}
}

// failure is the body of a 500. mailboxd puts it in its fault, which Classic may show.
const failure = "Unable to check spelling. See the spell checker log for details"

// NewHandler fills the zero fields with defaults.
func NewHandler(h Handler) *Handler {
	if h.MaxBody <= 0 {
		h.MaxBody = 1 << 20
	}
	if h.MaxWords <= 0 {
		h.MaxWords = 20000
	}
	if h.MaxWordLen <= 0 {
		h.MaxWordLen = 128
	}
	if h.MaxSuggestions <= 0 {
		h.MaxSuggestions = 10
	}
	if h.Timeout <= 0 {
		h.Timeout = 10 * time.Second
	}
	if h.Concurrency <= 0 {
		h.Concurrency = 8
	}
	if len(h.Allowed) == 0 {
		h.Allowed = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}
	}
	if h.Log == nil {
		h.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	h.slots = make(chan struct{}, h.Concurrency)
	return &h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !h.allowed(r.RemoteAddr) {
		h.Log.Warn("caller refused", "address", r.RemoteAddr)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	switch r.URL.Path {
	case "/aspell.php":
	case "/healthz": // the installer's check (fluid-ng-spell -health); mailboxd never asks for it
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=UTF-8")
		io.WriteString(w, "ok\n")
		return
	default:
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, h.MaxBody)
	var err error
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		err = r.ParseMultipartForm(h.MaxBody)
	} else {
		err = r.ParseForm()
	}
	if err != nil {
		if _, tooBig := errors.AsType[*http.MaxBytesError](err); tooBig {
			h.Log.Warn("request too large", "limit", h.MaxBody)
			http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "unreadable form", http.StatusBadRequest)
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}

	text := r.FormValue("text")
	if text == "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; form-action 'self'")
		io.WriteString(w, testForm)
		return
	}
	name := r.FormValue("dictionary")
	if name == "" {
		name = "en_EN"
	}
	dict, ok := h.Speller.Resolve(name)
	if !ok {
		h.Log.Warn("unknown dictionary", "dictionary", truncate(name, 64))
		h.fail(w)
		return
	}
	words := Words(text, IgnoreList(r.FormValue("ignore")), r.FormValue("ignoreAllCaps") == "on")
	words = h.bound(words)

	ctx, cancel := context.WithTimeout(r.Context(), h.Timeout)
	defer cancel()
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	case <-ctx.Done():
		h.Log.Warn("spell checker busy", "concurrent", h.Concurrency)
		h.fail(w)
		return
	}
	start := time.Now()
	sent, written := ForEngine(words)
	bad, err := h.Speller.Check(ctx, dict, sent)
	if err != nil {
		h.Log.Warn("check failed", "dictionary", dict, "words", len(words), "err", err)
		h.fail(w)
		return
	}
	bad = AsWritten(bad, written)
	// Counts only: the text is mail being written.
	h.Log.Info("check", "dictionary", dict, "words", len(words), "misspelled", len(bad),
		"ms", time.Since(start).Milliseconds())

	w.Header().Set("Content-Type", "text/plain; charset=UTF-8")
	io.WriteString(w, h.format(bad))
}

// bound drops words that are too long and keeps at most MaxWords.
func (h *Handler) bound(words []string) []string {
	kept := words[:0]
	for _, w := range words {
		if len(w) <= h.MaxWordLen {
			kept = append(kept, w)
		}
	}
	if len(kept) > h.MaxWords {
		h.Log.Warn("too many words: the rest is not checked", "words", len(kept), "limit", h.MaxWords)
		kept = kept[:h.MaxWords]
	}
	return kept
}

// format writes "word:s1,s2" lines. A word is written once even if the engine reports it twice,
// and nothing that would break the format (line break, colon in the word, comma in a suggestion)
// goes through.
func (h *Handler) format(bad []Misspelling) string {
	var b strings.Builder
	seen := make(map[string]bool)
	for _, m := range bad {
		if m.Word == "" || seen[m.Word] || strings.ContainsAny(m.Word, ":\r\n") {
			continue
		}
		seen[m.Word] = true
		b.WriteString(m.Word)
		b.WriteByte(':')
		n := 0
		for _, s := range m.Suggestions {
			if n == h.MaxSuggestions {
				break
			}
			if s == "" || strings.ContainsAny(s, ",\r\n") {
				continue
			}
			if n > 0 {
				b.WriteByte(',')
			}
			b.WriteString(s)
			n++
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func (h *Handler) fail(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain; charset=UTF-8")
	w.WriteHeader(http.StatusInternalServerError)
	io.WriteString(w, failure)
}

func (h *Handler) allowed(remote string) bool {
	ap, err := netip.ParseAddrPort(remote)
	if err != nil {
		return false
	}
	addr := ap.Addr().Unmap()
	for _, p := range h.Allowed {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// testForm is the page aspell.php shows without text, kept for checks by hand.
const testForm = `<!doctype html>
<html>
 <head>
  <meta charset="utf-8">
  <title>Spell Checker</title>
 </head>
 <body>
<form action="aspell.php" method="post" enctype="multipart/form-data">
    <p>Type in some words to spell check:</p>
    <textarea name="text" rows="10" cols="80"></textarea>
    <p>Dictionary: <input type="text" name="dictionary" size="8"></p>
    <p>Ignore: <input type="text" name="ignore" size="40"></p>
    <p><label><input type="checkbox" name="ignoreAllCaps" value="on"> IgnoreAllCaps</label></p>
    <p><input type="submit"></p>
</form>
 </body>
</html>
`
