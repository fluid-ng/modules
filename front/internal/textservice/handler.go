// SPDX-License-Identifier: AGPL-3.0-or-later

// Package textservice is the handler of the text extraction service (cmd/fluid-ng-text): one mail in, the text a reader sees out
// (internal/modeltext), on the wire of internal/textproto. It reads a request only as far as its bounds, judges it before it takes
// a place of extraction, and never logs a content.
package textservice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/modeltext"
	"github.com/fluid-ng/modules/front/internal/textproto"
)

// Handler serves ExtractPath and HealthPath.
type Handler struct {
	// Extract reads a mail; modeltext.Extract when nil. A test puts its own in.
	Extract func(ctx context.Context, m modeltext.Mail, budget int) modeltext.Result
	// Places is how many extractions run at once (at least 1). QueueWait is how long a request waits for a place before it
	// is answered 503: the queue is short on purpose, a caller that is slower than the service must not drown it.
	Places    int
	QueueWait time.Duration
	// Reading is how many requests are held in memory at once, from the first byte of their body to their answer: the ones that
	// read, the ones that wait for a place and the ones that run (twice Places when 0; never fewer than Places). Each holds, at the
	// worst, its body, the decoder's copy of it and its two texts. A request that finds them all taken is answered 503 busy
	// without its body being read: this, and not Places, bounds the memory of the service.
	Reading int
	// Timeout bounds an extraction: past it, the request is answered 422 (code timeout, no Retry-After: the same mail would take
	// as long again, RFC 9110 § 15.5.21), and its place is given back when the extraction ends, so that the memory held by the
	// extractions stays bounded by Places.
	Timeout time.Duration
	// Down, when it ends, is the service stopping: the requests that wait and the extractions that run are answered 503 with the
	// code unavailable, and a new request is too. A caller that left (its own context ended) is not answered, status 499 in the
	// journal. Background when nil.
	Down context.Context
	// MaxBody is the largest request in bytes; textproto.MaxBody when 0. A test lowers it.
	MaxBody int64
	Log     *slog.Logger

	slots   chan struct{}
	readers chan struct{}
}

// New prepares the places of h. It is the only way to build one.
func New(h Handler) *Handler {
	if h.Extract == nil {
		h.Extract = modeltext.Extract
	}
	if h.Places < 1 {
		h.Places = 1
	}
	if h.QueueWait <= 0 {
		h.QueueWait = time.Second
	}
	if h.Timeout <= 0 {
		h.Timeout = 30 * time.Second
	}
	if h.Reading <= 0 {
		h.Reading = 2 * h.Places
	} else if h.Reading < h.Places {
		h.Reading = h.Places
	}
	if h.Down == nil {
		h.Down = context.Background()
	}
	if h.MaxBody <= 0 {
		h.MaxBody = textproto.MaxBody
	}
	if h.Log == nil {
		h.Log = slog.New(slog.DiscardHandler)
	}
	h.slots = make(chan struct{}, h.Places)
	h.readers = make(chan struct{}, h.Reading)
	return &h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case textproto.HealthPath:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			problem(w, http.StatusMethodNotAllowed, textproto.CodeMethodNotAllowed, "GET only", "Allow", "GET, HEAD")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"ok"}`+"\n")
	case textproto.ExtractPath:
		h.extract(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (h *Handler) extract(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	status, size := http.StatusOK, 0
	defer func() {
		h.Log.Info("extract", "status", status, "bytes", size, "ms", time.Since(start).Milliseconds())
	}()
	fail := func(st int, code, detail string, kv ...string) {
		status = st
		problem(w, st, code, detail, kv...)
	}
	if r.Method != http.MethodPost {
		fail(http.StatusMethodNotAllowed, textproto.CodeMethodNotAllowed, "POST only", "Allow", "POST")
		return
	}
	if mt, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); !strings.EqualFold(strings.TrimSpace(mt), "application/json") {
		fail(http.StatusUnsupportedMediaType, textproto.CodeUnsupportedMedia, "application/json expected")
		return
	}
	if h.Down.Err() != nil {
		fail(http.StatusServiceUnavailable, textproto.CodeUnavailable, "the service is stopping")
		return
	}
	// A place in memory, before any byte of the body is read: with none, the request is answered at once, unread.
	select {
	case h.readers <- struct{}{}:
		defer func() { <-h.readers }()
	default:
		fail(http.StatusServiceUnavailable, textproto.CodeBusy, "too many requests are being read", "Retry-After", "1")
		return
	}
	// The body, read to its bound and no further: a longer one is answered 413 without being read to its end.
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, h.MaxBody))
	size = len(raw)
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			fail(http.StatusRequestEntityTooLarge, textproto.CodeTooLarge, "the request is over "+strconv.FormatInt(h.MaxBody, 10)+" bytes")
		} else {
			fail(http.StatusBadRequest, textproto.CodeBadRequest, "the request could not be read")
		}
		return
	}
	// encoding/json turns invalid UTF-8, and a lone surrogate written as an escape, into U+FFFD: the text read would not be the
	// text sent. Both are refused, on the raw body.
	if !utf8.Valid(raw) {
		fail(http.StatusBadRequest, textproto.CodeBadRequest, "the request is not valid UTF-8")
		return
	}
	if loneSurrogate(raw) {
		fail(http.StatusBadRequest, textproto.CodeBadRequest, "the request holds a lone surrogate")
		return
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var req textproto.ExtractRequest
	if err := dec.Decode(&req); err != nil {
		fail(http.StatusBadRequest, textproto.CodeBadRequest, "the request is not the JSON of a mail to read")
		return
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) { // data after the object
		fail(http.StatusBadRequest, textproto.CodeBadRequest, "data after the JSON object")
		return
	}
	if req.Budget < 1 || req.Budget > textproto.MaxBudget {
		fail(http.StatusBadRequest, textproto.CodeBadRequest, "budget: from 1 to "+strconv.Itoa(textproto.MaxBudget))
		return
	}
	// The place of extraction is taken only now, once the body is read and judged: a slow or hostile sender holds no place.
	wait := time.NewTimer(h.QueueWait)
	defer wait.Stop()
	select {
	case h.slots <- struct{}{}:
	case <-wait.C:
		fail(http.StatusServiceUnavailable, textproto.CodeBusy, "every place is taken", "Retry-After", "1")
		return
	case <-r.Context().Done():
		status = 499 // the caller left; nothing is written to it
		return
	case <-h.Down.Done():
		fail(http.StatusServiceUnavailable, textproto.CodeUnavailable, "the service is stopping")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), h.Timeout)
	defer cancel()
	defer context.AfterFunc(h.Down, cancel)() // the service stopping ends the extraction too
	done := make(chan modeltext.Result, 1)
	panicked := make(chan any, 1)
	go func() {
		defer func() { <-h.slots }() // given back when the extraction ends, not when the request does
		defer func() {
			// A panic of the extractor, on a hostile mail, must not stop the service for every other mail: it is caught here, where
			// net/http cannot, and handed to the request if it still waits.
			if p := recover(); p != nil {
				h.Log.Error("extractor panicked", "type", fmt.Sprintf("%T", p), "stack", truncate(debug.Stack(), 2048))
				panicked <- p
			}
		}()
		done <- h.Extract(ctx, modeltext.Mail{HTML: req.HTML, Text: req.Text, Filtered: req.Filtered, HTMLCut: req.HTMLCut, TextCut: req.TextCut}, req.Budget)
	}()
	select {
	case p := <-panicked:
		status = http.StatusInternalServerError
		// net/http ends this connection only, and logs nothing: the value of the panic, which may hold a piece of the mail, stays out
		// of the journal of the server as it stays out of ours (only its type is written, above).
		_ = p
		panic(http.ErrAbortHandler)
	case res := <-done:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(textproto.ExtractResponse{
			Text: res.Text, Truncated: res.Truncated, Hidden: res.Hidden, Invisible: res.Invisible, Misleading: res.Misleading,
			Deceptive: res.Deceptive, StylesUnevaluated: res.StylesUnevaluated, PlainDiffers: res.PlainDiffers, Folded: res.Folded})
	case <-ctx.Done():
		switch {
		case r.Context().Err() != nil:
			status = 499
			return
		case h.Down.Err() != nil:
			fail(http.StatusServiceUnavailable, textproto.CodeUnavailable, "the service is stopping")
			return
		}
		fail(http.StatusUnprocessableEntity, textproto.CodeTimeout, "this mail took too long to read")
	}
}

// truncate keeps the first n bytes of b, as text.
func truncate(b []byte, n int) string {
	if len(b) > n {
		b = b[:n]
	}
	return string(b)
}

// problem writes an RFC 9457 body. kv are headers, in pairs.
func problem(w http.ResponseWriter, status int, code, detail string, kv ...string) {
	for i := 0; i+1 < len(kv); i += 2 {
		w.Header().Set(kv[i], kv[i+1])
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(textproto.Problem{Type: "about:blank", Title: http.StatusText(status), Status: status, Detail: detail, Code: code})
}

// loneSurrogate says whether the JSON text writes a UTF-16 surrogate escape (\uD800 to \uDFFF) that is not half of a pair: a high
// one not followed by a low one, or a low one not preceded by a high one.
func loneSurrogate(b []byte) bool {
	hex4 := func(i int) (uint16, bool) {
		if i+6 > len(b) || b[i] != '\\' || b[i+1] != 'u' {
			return 0, false
		}
		var v uint16
		for _, c := range b[i+2 : i+6] {
			switch {
			case c >= '0' && c <= '9':
				c -= '0'
			case c >= 'a' && c <= 'f':
				c = c - 'a' + 10
			case c >= 'A' && c <= 'F':
				c = c - 'A' + 10
			default:
				return 0, false
			}
			v = v<<4 | uint16(c)
		}
		return v, true
	}
	for i := 0; i < len(b); i++ {
		if b[i] != '\\' {
			continue
		}
		if i+1 < len(b) && b[i+1] != 'u' { // another escape: skip its second byte (so that \\u is not read as \u)
			i++
			continue
		}
		v, ok := hex4(i)
		if !ok {
			continue
		}
		switch {
		case v >= 0xD800 && v <= 0xDBFF:
			if lo, ok := hex4(i + 6); !ok || lo < 0xDC00 || lo > 0xDFFF {
				return true
			}
			i += 11 // both halves
		case v >= 0xDC00 && v <= 0xDFFF:
			return true
		default:
			i += 5
		}
	}
	return false
}
