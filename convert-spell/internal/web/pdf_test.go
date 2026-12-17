// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// fakePDF gives, for every attachment, HTML that its sender called a PDF.
type fakePDF struct{ *demo.Store }

func (fakePDF) AttachmentBlob(context.Context, string, string) (*mail.AttachmentBlob, error) {
	return &mail.AttachmentBlob{Name: "facture.pdf", Type: "application/pdf",
		Body: io.NopCloser(strings.NewReader(`<html><script>alert(document.domain)</script></html>`))}, nil
}

// Only what really begins with %PDF- shows as a PDF, in the interface's origin and without a
// sandbox; anything else called a PDF goes out as a download, sandboxed, whatever its type says.
func TestOnlyARealPDFShowsInline(t *testing.T) {
	s, err := New(demo.New(time.Now()), "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	serve := func(typ, body string) *http.Response {
		w := httptest.NewRecorder()
		s.serveAttachment(w, httptest.NewRequest(http.MethodGet, "/", nil),
			&mail.AttachmentBlob{Name: "facture.pdf", Type: typ, Body: io.NopCloser(strings.NewReader(body))})
		res := w.Result()
		if got, _ := io.ReadAll(res.Body); string(got) != body {
			t.Errorf("%q: the body changed: %q", body, got)
		}
		return res
	}
	for _, typ := range []string{"application/pdf", "Application/PDF; name=facture.pdf"} {
		res := serve(typ, "%PDF-1.7\n%âãÏÓ\n1 0 obj<<>>endobj\n")
		h := res.Header
		if h.Get("Content-Type") != "application/pdf" || !strings.HasPrefix(h.Get("Content-Disposition"), "inline") ||
			h.Get("X-Content-Type-Options") != "nosniff" || strings.Contains(h.Get("Content-Security-Policy"), "sandbox") {
			t.Errorf("%s, a real PDF: %v", typ, h)
		}
	}
	for _, body := range []string{`<html><script>alert(1)</script></html>`, "%PD", "", " %PDF-1.7", "%pdf-1.7", "%PDF<html>"} {
		h := serve("application/pdf", body).Header
		if h.Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(h.Get("Content-Disposition"), "attachment") ||
			h.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(h.Get("Content-Security-Policy"), "sandbox") {
			t.Errorf("%q, called a PDF: %v", body, h)
		}
	}
	// Through the route of a mail's attachment.
	_, h, _ := tasksAtTime(t, func(d *demo.Store) mail.Store { return fakePDF{d} })
	res, body := get(t, h, "/ng/d/2/m/2/msg/2/pj/2", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "alert(document.domain)") || !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment") || res.Header.Get("Content-Type") != "application/octet-stream" {
		t.Errorf("route: %d %v", res.StatusCode, res.Header)
	}
}

// The CSRF cookie is Lax, so that a link from another site does not replace it under the open
// tabs; the session's is Lax too. Both are HttpOnly.
func TestCookiesSameSite(t *testing.T) {
	h, _ := serverSession(t)
	res, _ := get(t, h, "/ng/connexion", nil)
	if c := cookie(res, cookieCSRF); c == nil || c.SameSite != http.SameSiteLaxMode || !c.HttpOnly {
		t.Errorf("csrf: %+v", c)
	}
	res, _ = submit(t, h, http.MethodPost, "/ng/connexion", map[string]string{cookieCSRF: tokenCSRFTest},
		url.Values{"csrf": {tokenCSRFTest}, "compte": {"camille.bernard@exemple.fr"}, "motdepasse": {"bon mot de passe"}}, nil)
	for _, name := range []string{cookieSession, cookieCSRF} {
		if c := cookie(res, name); c == nil || c.SameSite != http.SameSiteLaxMode || !c.HttpOnly {
			t.Errorf("%s after login: %+v", name, c)
		}
	}
}
