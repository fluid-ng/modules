// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/office"
)

// textBlob gives the demo's text attachment (message 1, part 3) the bytes of the test.
type textBlob struct {
	*demo.Store
	body []byte
}

func (s *textBlob) AttachmentBlob(ctx context.Context, msg, part string) (*mail.AttachmentBlob, error) {
	if msg == "1" && part == "3" {
		return &mail.AttachmentBlob{Name: "disponibilites-jeudi.csv", Type: "text/csv", Body: io.NopCloser(bytes.NewReader(s.body))}, nil
	}
	return s.Store.AttachmentBlob(ctx, msg, part)
}

const csvText = "/ng/d/2/m/1/msg/1/pj/3/texte"

// A text attachment opens in the viewer as text, without a converter: the link, then the text as it
// is, never HTML, for that attachment alone.
func TestTextAttachment(t *testing.T) {
	h := server(t)
	_, page := get(t, h, "/ng/d/2/m/1", nil)
	if !strings.Contains(page, `href="`+csvText+`" target="_blank" rel="noopener" data-visionneuse="texte" data-telecharger="/ng/d/2/m/1/msg/1/pj/3?telecharger=1" data-ext="CSV"><span class="pj-nom">disponibilites-jeudi.csv</span>`) {
		t.Errorf("le .csv s'ouvre dans la visionneuse, en texte : %.300q", page)
	}
	res, body := get(t, h, csvText, nil)
	h2 := res.Header
	if res.StatusCode != http.StatusOK || h2.Get("Content-Type") != "text/plain; charset=utf-8" || h2.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(h2.Get("Content-Security-Policy"), "sandbox") || !strings.Contains(h2.Get("Content-Security-Policy"), "frame-ancestors 'self'") ||
		h2.Get("X-Apercu-Coupe") != "" || !strings.HasPrefix(body, "Exploitation;Créneau;Remplaçant\n") {
		t.Fatalf("texte : code %d, %v, %.80q", res.StatusCode, h2, body)
	}
	// Not an attachment that is not text, nor a part that is not there.
	for _, u := range []string{"/ng/d/2/m/1/msg/1/pj/2/texte", "/ng/d/2/m/1/msg/1/pj/9/texte", "/ng/d/2/m/2/msg/2/pj/2/texte"} {
		if res, _ := get(t, h, u, nil); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s : code %d", u, res.StatusCode)
		}
	}
	// Opened from another site, or as an image: refused before anything is read.
	for _, hd := range []map[string]string{{"Sec-Fetch-Site": "cross-site"}, {"Sec-Fetch-Dest": "image"}} {
		if res, _ := get(t, h, csvText, hd); res.StatusCode != http.StatusForbidden {
			t.Errorf("%v : code %d", hd, res.StatusCode)
		}
	}
}

// The text is read as an imported CSV is: a byte order mark, UTF-8, else Windows-1252; what holds a
// NUL is not text. Past 256 Ko it is cut, on a whole character, and said.
func TestTextAttachmentEncodings(t *testing.T) {
	accents := strings.Repeat("é", maxTextPreview/2)
	for _, c := range []struct {
		what string
		body []byte
		code int
		want string
		cut  bool
	}{
		{"UTF-8", []byte("Créneau;Remplaçant\n"), http.StatusOK, "Créneau;Remplaçant\n", false},
		{"marque UTF-8", []byte("\xEF\xBB\xBFCréneau"), http.StatusOK, "Créneau", false},
		{"UTF-16", []byte("\xFF\xFEC\x00r\x00\xE9\x00"), http.StatusOK, "Cré", false},
		{"Windows-1252", []byte("Cr\xE9neau;Rempla\xE7ant \x80"), http.StatusOK, "Créneau;Remplaçant €", false},
		{"vide", nil, http.StatusOK, "", false},
		{"pas du texte", []byte("PK\x03\x04\x00\x00"), http.StatusUnsupportedMediaType, "Cette pièce n’a pas d’aperçu : ce n’est pas du texte.\n", false},
		{"256 Ko tout juste", []byte(strings.Repeat("a", maxTextPreview)), http.StatusOK, strings.Repeat("a", maxTextPreview), false},
		{"coupé dans un caractère", []byte("a" + accents), http.StatusOK, "a" + accents[:len(accents)-2], true},
		{"Windows-1252 coupé", bytes.Repeat([]byte{0xE9}, maxTextPreview+10), http.StatusOK, strings.Repeat("é", maxTextPreview), true},
	} {
		h := serverWith(t, &textBlob{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), body: c.body})
		res, body := get(t, h, csvText, nil)
		if res.StatusCode != c.code || body != c.want || (res.Header.Get("X-Apercu-Coupe") == "1") != c.cut ||
			!strings.HasPrefix(res.Header.Get("Content-Type"), "text/plain; charset=utf-8") {
			t.Errorf("%s : code %d, coupé %q, %.60q", c.what, res.StatusCode, res.Header.Get("X-Apercu-Coupe"), body)
		}
	}
}

// Text needs no converter: with Document Server, a .csv still shows as text.
func TestTextAttachmentBeforeDocumentServer(t *testing.T) {
	o, err := office.New(office.Config{PublicURL: "https://docs.exemple.test", FrontURL: "http://front.test/ng", Secret: testOfficeSecret,
		SealKey: []byte("fedcba9876543210fedcba9876543210")})
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.UseOffice(o, nil, "")
	_, page := get(t, s.Handler(), "/ng/d/2/m/1", nil)
	if !strings.Contains(page, `href="`+csvText+`"`) || strings.Contains(page, "/msg/1/pj/3/apercu") || !strings.Contains(page, "/msg/1/pj/2/apercu") {
		t.Errorf("avec Document Server : le .csv en texte, le .xlsx par lui")
	}
}
