// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/office"
)

// attachedDocs is an account whose message attached as part 2 of message 9 carries a text file (2.6)
// and a Word document (2.7): parts that keep their numbers in message 9, where they are read.
type attachedDocs struct{ *demo.Store }

func (a attachedDocs) AttachedMessage(ctx context.Context, msg, part string) (*mail.Message, error) {
	m, err := a.Store.AttachedMessage(ctx, msg, part)
	if err == nil && part == "2" {
		m.Attachments = append(slices.Clone(m.Attachments),
			mail.Attachment{Name: "notes.txt", Type: "text/plain", Part: "2.6"},
			mail.Attachment{Name: "devis.docx", Part: "2.7"})
	}
	return m, err
}

func (a attachedDocs) AttachmentBlob(ctx context.Context, msg, part string) (*mail.AttachmentBlob, error) {
	switch part {
	case "2.6":
		return &mail.AttachmentBlob{Name: "notes.txt", Type: "text/plain", Body: io.NopCloser(strings.NewReader("Notes du comité"))}, nil
	case "2.7":
		return &mail.AttachmentBlob{Name: "devis.docx", Type: "application/octet-stream", Body: io.NopCloser(strings.NewReader("PK-devis"))}, nil
	}
	return a.Store.AttachmentBlob(ctx, msg, part)
}

// The text preview and the office preview of a file held by an attached message, as of one of the
// message itself; a part that no message holds has none.
func TestPreviewOfAttachedMessagePart(t *testing.T) {
	f := newFalseConvert(t)
	_, h, _ := serverConvert(t, f.socket, func(s *demo.Store) mail.Store {
		return attachedDocs{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}
	})
	res, body := get(t, h, "/ng/d/2/m/9/msg/9/pj/2.6/texte", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Notes du comité") {
		t.Errorf("texte : %d %.80q", res.StatusCode, body)
	}
	res, body = get(t, h, "/ng/d/2/m/9/msg/9/pj/2.7/apercu", nil)
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(body, "%PDF-") {
		t.Errorf("bureautique : %d %.80q", res.StatusCode, body)
	}
	for _, u := range []string{"/ng/d/2/m/9/msg/9/pj/2.8/texte", "/ng/d/2/m/9/msg/9/pj/2.8/apercu", "/ng/d/2/m/9/msg/9/pj/2.7/texte", "/ng/d/2/m/9/msg/9/pj/2.6/apercu"} {
		if res, _ := get(t, h, u, nil); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s : %d", u, res.StatusCode)
		}
	}
}

// Without fluid-ng-convert, Document Server previews a Word file held by an attached message, and
// what it fetches from the front is that file, read at its part of the carrying message.
func TestPreviewOfAttachedMessagePartDocumentServer(t *testing.T) {
	var h http.Handler
	var fetched string
	ds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ConvertService.ashx":
			var c struct {
				URL, Key, Token string
				FileType        string `json:"filetype"`
			}
			if err := json.NewDecoder(r.Body).Decode(&c); err != nil || c.FileType != "docx" || c.Token == "" || c.Key == "" {
				http.Error(w, "requête de conversion incomplète", http.StatusBadRequest)
				return
			}
			fetch := httptest.NewRequest(http.MethodGet, strings.TrimPrefix(c.URL, "http://front.test"), nil)
			fetch.Header.Set("Authorization", "Bearer "+signLikeDocumentServer(t, testOfficeSecret, map[string]any{"payload": map[string]string{"url": c.URL}}))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, fetch)
			fetched = rec.Body.String()
			_, _ = io.WriteString(w, `{"endConvert":true,"percent":100,"fileUrl":"http://`+r.Host+`/cache/files/apercu.pdf"}`)
		case "/cache/files/apercu.pdf":
			_, _ = io.WriteString(w, "%PDF-1.4 joint")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ds.Close)
	o, err := office.New(office.Config{PublicURL: ds.URL, FrontURL: "http://front.test/ng", Secret: testOfficeSecret, SealKey: []byte("fedcba9876543210fedcba9876543210")})
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(attachedDocs{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.UseOffice(o, nil, "")
	h = s.Handler()
	res, body := get(t, h, "/ng/d/2/m/9/msg/9/pj/2.7/apercu", nil)
	if res.StatusCode != http.StatusOK || body != "%PDF-1.4 joint" {
		t.Fatalf("aperçu : %d %q", res.StatusCode, body)
	}
	if fetched != "PK-devis" {
		t.Errorf("Document Server a lu : %q", fetched)
	}
	if res, _ := get(t, h, "/ng/d/2/m/9/msg/9/pj/2.8/apercu", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("pièce absente : %d", res.StatusCode)
	}
}
