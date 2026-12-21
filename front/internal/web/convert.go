// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fluid-ng/modules/front/internal/httpsec"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/office"
)

// The preview of office documents, before Document Server: fluid-ng-convert turns them into PDF on
// this server, behind a local socket (POST /pdf, X-Filename, the raw bytes). Document Server keeps
// what it converts; fluid-ng-convert does not, so the front keeps a PDF a moment, for the viewer's
// two requests: it asks first, then its frame loads.
//
// The attachment goes to fluid-ng-convert as it comes from Zimbra; the front holds only the PDF, up
// to maxConvertOutput for each conversion in flight. Conversions in flight are bounded, for the
// whole front (-convert-max) and for each account, before the attachment is read: past the bound,
// the viewer is told to try again in a moment.
const (
	maxConvertInput   = 50 << 20 // what fluid-ng-convert takes: above, it answers 413
	maxConvertOutput  = 64 << 20 // a PDF bigger than that is not shown
	convertTimeout    = 3 * time.Minute
	previewKept       = 2 * time.Minute
	previewsBytes     = 96 << 20 // all the PDFs kept, for the whole front
	convertPerAccount = 2        // conversions in flight for one account
	convertBusyRetry  = "5"      // seconds, when the front converts all it may
)

// DefaultConvertMax is the number of conversions in flight for the whole front, by default: with
// the PDFs kept, about 500 Mo at most.
const DefaultConvertMax = 6

// convertTypes are the extensions fluid-ng-convert turns into PDF. A PDF needs no conversion: the
// viewer shows it as it is.
var convertTypes = []string{"doc", "docx", "xls", "xlsx", "ppt", "pptx", "odt", "ods", "odp"}

func convertible(name string) bool {
	return slices.Contains(convertTypes, strings.ToLower(strings.TrimPrefix(path.Ext(name), ".")))
}

// UseConvert sends the preview of office documents to fluid-ng-convert, by its socket, when the front
// has no Document Server: with one, Document Server keeps the preview. At most max conversions are
// in flight at once.
func (s *Server) UseConvert(socket string, max int) error {
	if max < 1 || max > 64 {
		return fmt.Errorf("simultaneous conversions: from 1 to 64, not %d", max)
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	s.convert = &http.Client{
		Timeout: convertTimeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", socket)
			},
			// The body is streamed, so a request cannot be sent again on a connection found
			// closed: one connection for each conversion.
			DisableKeepAlives: true, DisableCompression: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	s.previews = &previewCache{items: map[string]previewItem{}}
	s.converting = &convertSlots{max: max, accounts: map[string]int{}}
	return nil
}

// previewOffice says whether an attachment of that name opens in the viewer as a PDF: through
// fluid-ng-convert when the front has it, else through Document Server. With fluid-ng-convert, a type
// it does not take has no preview, even with Document Server: Document Server may not convert.
func (s *Server) previewOffice(name string) bool {
	if s.convert != nil {
		return convertible(name)
	}
	return s.office != nil && office.Convertible(name)
}

// convertFailure is what the viewer says when fluid-ng-convert does not give the PDF: the code it
// answered stays, the words are the front's.
type convertFailure struct {
	code       int
	retryAfter string
	why        string // for the log, when it is not fluid-ng-convert's answer
}

func (e *convertFailure) Error() string {
	if e.why != "" {
		return e.why
	}
	return fmt.Sprintf("fluid-ng-convert: code %d", e.code)
}

var convertMessages = map[int]string{
	http.StatusRequestEntityTooLarge: i18n.Mark("This document is too big for a preview: download it."),
	http.StatusUnsupportedMediaType:  i18n.Mark("This document has no preview: its content is not that of an office document. Download it."),
	http.StatusServiceUnavailable:    i18n.Mark("Preview unavailable for now: try again in a moment."),
	http.StatusGatewayTimeout:        i18n.Mark("The preview took too long: try again, or download the document."),
}

// previewConverted shows an office attachment as the PDF fluid-ng-convert makes of it.
func (s *Server) previewConverted(w http.ResponseWriter, r *http.Request) {
	if s.convert == nil {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	msg, part := r.PathValue("msg"), r.PathValue("part")
	a, err := s.attachmentOf(ctx, msg, part)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if a.Part == "" || !convertible(a.Name) {
		http.NotFound(w, r)
		return
	}
	me, err := s.store.Identity(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	// The account is part of the key: a PDF kept never goes to another account.
	key := me.Account + "\x00" + msg + "\x00" + part
	pdf, ok := s.previews.get(key, s.now())
	if !ok {
		if pdf, err = s.convertAttachment(r, me.Account, msg, part, a); err != nil {
			s.convertFailed(w, r, err, msg, part)
			return
		}
		s.previews.put(key, pdf, s.now())
	}
	s.serveAttachment(w, r, &mail.AttachmentBlob{Name: strings.TrimSuffix(a.Name, path.Ext(a.Name)) + ".pdf", Type: "application/pdf",
		Body: io.NopCloser(bytes.NewReader(pdf))})
}

// convertAttachment asks fluid-ng-convert for the PDF of the attachment, sent as it comes from
// Zimbra, under fluid-ng-convert's bound. It takes a place among the conversions in flight before it
// reads anything. The name fluid-ng-convert gets is a neutral one with the attachment's extension, the
// only part it reads: the sender's name never goes into a header.
func (s *Server) convertAttachment(r *http.Request, account, msg, part string, a mail.Attachment) ([]byte, error) {
	if !s.converting.take(account) {
		return nil, &convertFailure{code: http.StatusServiceUnavailable, retryAfter: convertBusyRetry,
			why: "the front is already converting all it can, for this account or for all"}
	}
	defer s.converting.give(account)
	ctx := r.Context()
	blob, err := s.store.AttachmentBlob(ctx, msg, part)
	if err != nil {
		return nil, err
	}
	defer blob.Body.Close()
	doc := &cappedBody{r: blob.Body}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://fluid-ng-convert/pdf", doc)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Filename", "document."+strings.ToLower(strings.TrimPrefix(path.Ext(a.Name), ".")))
	res, err := httpsec.Do(s.convert, req)
	if doc.over.Load() {
		if err == nil {
			res.Body.Close()
		}
		return nil, &convertFailure{code: http.StatusRequestEntityTooLarge}
	}
	if err != nil {
		if e := doc.failed(); e != nil {
			return nil, e // the attachment did not come whole from Zimbra
		}
		// No answer: the service is stopped, or its socket elsewhere. It may come back.
		s.log.Warn("fluid-ng-convert unreachable", "err", err)
		return nil, &convertFailure{code: http.StatusServiceUnavailable}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		f := &convertFailure{code: res.StatusCode}
		if n, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && n > 0 && n <= 3600 {
			f.retryAfter = strconv.Itoa(n)
		}
		return nil, f
	}
	pdf, err := io.ReadAll(io.LimitReader(res.Body, maxConvertOutput+1))
	if err != nil {
		return nil, err
	}
	if len(pdf) > maxConvertOutput || !bytes.HasPrefix(pdf, []byte(pdfMagic)) {
		return nil, errors.New("fluid-ng-convert: the answer is not a readable PDF")
	}
	return pdf, nil
}

// convertFailed answers a failed preview in words the viewer shows, with the code that tells it
// apart: 503 and 504 as fluid-ng-convert gave them, 409 for a document it found too big or of another type (a GET has no
// content to be too large: RFC 9110, 15.5.10), 502 for the rest.
func (s *Server) convertFailed(w http.ResponseWriter, r *http.Request, err error, msg, part string) {
	s.log.Warn("preview: conversion", "msg", msg, "part", part, "err", err)
	code, text := http.StatusBadGateway, i18n.Mark("The preview of this document could not be prepared.")
	var f *convertFailure
	if errors.As(err, &f) {
		if m, ok := convertMessages[f.code]; ok {
			code, text = f.code, m
			// 413 and 415 speak of the content of a request (RFC 9110, 15.5.14 and 15.5.16): for fluid-ng-convert the document
			// is that content, for the browser's GET it is not. A document that has no preview, too big or of another type, is a
			// valid answer of the module, and the state of the resource the GET names: 409 (15.5.10), as the text preview of a
			// part that is no text.
			if code == http.StatusRequestEntityTooLarge || code == http.StatusUnsupportedMediaType {
				code = http.StatusConflict
			}
		}
		if f.retryAfter != "" && code == http.StatusServiceUnavailable {
			w.Header().Set("Retry-After", f.retryAfter)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, i18n.From(r.Context()).T(text), code)
}

// cappedBody passes the attachment to fluid-ng-convert, and stops it past fluid-ng-convert's bound: the
// request then fails, and over says why. The transport reads it in its own goroutine, which may
// still run when Do returns.
type cappedBody struct {
	r    io.Reader
	n    int64
	over atomic.Bool
	mu   sync.Mutex
	err  error // a read from Zimbra that failed
}

var errTooBig = errors.New("attachment bigger than what fluid-ng-convert takes")

func (c *cappedBody) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if c.n += int64(n); c.n > maxConvertInput {
		c.over.Store(true)
		return 0, errTooBig
	}
	if err != nil && err != io.EOF {
		c.mu.Lock()
		c.err = err
		c.mu.Unlock()
	}
	return n, err
}

func (c *cappedBody) failed() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// convertSlots counts the conversions in flight: for the whole front, and for each account, so
// that one account does not take them all.
type convertSlots struct {
	mu       sync.Mutex
	max      int
	total    int
	accounts map[string]int
}

func (c *convertSlots) take(account string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.total >= c.max || c.accounts[account] >= convertPerAccount {
		return false
	}
	c.total++
	c.accounts[account]++
	return true
}

func (c *convertSlots) give(account string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.total--
	if c.accounts[account]--; c.accounts[account] <= 0 {
		delete(c.accounts, account)
	}
}

// previewCache keeps the PDFs fluid-ng-convert made, a moment, within a bound for the whole front.
type previewCache struct {
	mu    sync.Mutex
	items map[string]previewItem
	bytes int
}

type previewItem struct {
	pdf []byte
	at  time.Time
}

func (c *previewCache) get(key string, now time.Time) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expire(now)
	it, ok := c.items[key]
	return it.pdf, ok
}

// put keeps a PDF, the oldest ones leaving to make room: even the biggest one fluid-ng-convert may
// give, so that the frame's request never converts it a second time.
func (c *previewCache) put(key string, pdf []byte, now time.Time) {
	if len(pdf) > previewsBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expire(now)
	if old, ok := c.items[key]; ok {
		c.bytes -= len(old.pdf)
		delete(c.items, key)
	}
	for c.bytes+len(pdf) > previewsBytes {
		oldest := ""
		for k, it := range c.items {
			if oldest == "" || it.at.Before(c.items[oldest].at) {
				oldest = k
			}
		}
		c.bytes -= len(c.items[oldest].pdf)
		delete(c.items, oldest)
	}
	c.items[key] = previewItem{pdf: pdf, at: now}
	c.bytes += len(pdf)
}

func (c *previewCache) expire(now time.Time) {
	for k, it := range c.items {
		if now.Sub(it.at) >= previewKept {
			c.bytes -= len(it.pdf)
			delete(c.items, k)
		}
	}
}
