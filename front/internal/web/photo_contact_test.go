// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The record's photo, as Classic's: shown on the record, served only as a PNG, JPEG or GIF told by
// its bytes; added, changed or removed from the record.
func TestContactPhoto(t *testing.T) {
	account, h := serverAccount(t)
	ctx := t.Context()
	_, body := get(t, h, "/ng/contacts/c/7/f/c1", nil)
	for _, want := range []string{`<img class="av av-grand av-photo" src="/ng/contacts/c/7/f/c1/photo" alt="">`,
		`data-photo-choisir>Changer la photo</button>`, `<input type="file" accept="image/png,image/jpeg,image/gif" data-photo-contact="/ng/contacts/c/7/f/c1/photo" hidden`,
		`hx-post="/ng/contacts/c/7/f/c1/photo/retirer" hx-target="#lecture">Retirer la photo</button>`} {
		if !strings.Contains(body, want) {
			t.Errorf("fiche avec photo : manque %s", want)
		}
	}
	if _, body = get(t, h, "/ng/contacts/c/7/f/c2", nil); strings.Contains(body, "av-photo") || !strings.Contains(body, "Ajouter une photo") ||
		strings.Contains(body, "Retirer la photo") {
		t.Error("fiche sans photo")
	}
	if _, body = get(t, h, "/ng/contacts/c/7/f/g1", nil); strings.Contains(body, "data-photo-choisir") {
		t.Error("un groupe n'a pas de photo")
	}
	res, photo := get(t, h, "/ng/contacts/c/7/f/c1/photo", nil)
	hd := res.Header
	if res.StatusCode != http.StatusOK || hd.Get("Content-Type") != "image/png" || hd.Get("X-Content-Type-Options") != "nosniff" ||
		hd.Get("Content-Security-Policy") != "default-src 'none'; sandbox" || hd.Get("Cache-Control") != "private, no-store" || !strings.HasPrefix(photo, "\x89PNG") {
		t.Errorf("photo servie : %d %v", res.StatusCode, hd)
	}
	if res, _ = get(t, h, "/ng/contacts/c/7/f/c2/photo", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("sans photo : %d", res.StatusCode)
	}

	send := func(id, content string) (*http.Response, string) {
		t.Helper()
		return uploadTest(t, h, "/ng/contacts/c/7/f/"+id+"/photo", content, "HX-Request", "true")
	}
	jpeg := "\xff\xd8\xff\xe0\x00\x10JFIF\x00" + strings.Repeat("x", 600)
	res, body = send("c2", jpeg)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `src="/ng/contacts/c/7/f/c2/photo"`) {
		t.Fatalf("JPEG : %d %.300s", res.StatusCode, body)
	}
	if res, photo = get(t, h, "/ng/contacts/c/7/f/c2/photo", nil); res.Header.Get("Content-Type") != "image/jpeg" || photo != jpeg {
		t.Errorf("JPEG relu : %q %d", res.Header.Get("Content-Type"), len(photo))
	}
	if res, _ = send("c2", "GIF89a"+strings.Repeat("\x00", 20)); res.StatusCode != http.StatusOK {
		t.Errorf("GIF : %d", res.StatusCode)
	}
	for name, content := range map[string]string{
		"SVG":            `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`,
		"HTML":           "<!DOCTYPE html><script>alert(1)</script>",
		"texte":          "bonjour",
		"vide":           "",
		"WebP, non pris": "RIFF\x24\x00\x00\x00WEBPVP8 ",
	} {
		if res, body = send("c3", content); res.StatusCode != http.StatusUnsupportedMediaType || !strings.Contains(body, "Une photo PNG, JPEG ou GIF.") {
			t.Errorf("%s : %d %q", name, res.StatusCode, body)
		}
	}
	if res, body = send("c3", "\x89PNG\r\n\x1a\n"+strings.Repeat("x", maxContactPhoto)); res.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(body, "10 Mo") {
		t.Errorf("trop grande : %d %q", res.StatusCode, body)
	}
	if c, _ := account.Contact(ctx, "7", "c3"); c.Photo != "" {
		t.Error("un refus a posé une photo")
	}
	if res, _ = send("g1", "\x89PNG\r\n\x1a\n"); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("groupe : %d", res.StatusCode)
	}
	if res, _ = uploadTest(t, h, "/ng/contacts/c/gal/f/accueil@exemple.fr/photo", "\x89PNG\r\n\x1a\n"); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("annuaire : %d", res.StatusCode)
	}
	r := httptest.NewRequest(http.MethodPost, "/ng/contacts/c/7/f/c3/photo", strings.NewReader("\x89PNG\r\n\x1a\n"))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("sans jeton : %d", w.Code)
	}

	// Kept when the record is edited, which does not carry it.
	if res, _ = sendForm(t, h, "/ng/contacts/c/7/f/c1", url.Values{"prenom": {"Claire"}, "nom": {"Martin"}, "email": {"claire.martin@exemple.fr"}}); res.StatusCode >= 400 {
		t.Fatalf("fiche modifiée : %d", res.StatusCode)
	}
	if c, _ := account.Contact(ctx, "7", "c1"); c.Photo == "" {
		t.Error("la modification a fait tomber la photo")
	}
	// Removed.
	if res, body = sendForm(t, h, "/ng/contacts/c/7/f/c1/photo/retirer", url.Values{}); res.StatusCode >= 400 && res.StatusCode != http.StatusSeeOther {
		t.Fatalf("retirée : %d", res.StatusCode)
	}
	if c, _ := account.Contact(ctx, "7", "c1"); c.Photo != "" {
		t.Error("photo retirée chez le serveur")
	}
	if res, _ = get(t, h, "/ng/contacts/c/7/f/c1/photo", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("photo retirée, servie : %d", res.StatusCode)
	}
	// Set elsewhere as an SVG, which the server takes for an image: never served.
	aid, err := account.Upload(ctx, "x.svg", "image/svg+xml", strings.NewReader(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`))
	if err != nil {
		t.Fatal(err)
	}
	if err := account.SetContactPhoto(ctx, "c4", aid); err != nil {
		t.Fatal(err)
	}
	res, photo = get(t, h, "/ng/contacts/c/7/f/c4/photo", nil)
	if res.StatusCode != http.StatusNotFound || strings.Contains(photo, "<svg") {
		t.Errorf("SVG servie : %d %q", res.StatusCode, photo)
	}
}

// photoCalls counts the photos asked of the server, and takes any upload, however large: the
// front's bound must be its own.
type photoCalls struct {
	*demo.Store
	asked *int
}

func (p photoCalls) ContactPhoto(ctx context.Context, id, part string) (*mail.AttachmentBlob, error) {
	*p.asked++
	return p.Store.ContactPhoto(ctx, id, part)
}

func (p photoCalls) Upload(ctx context.Context, name, typeMIME string, body io.Reader) (string, error) {
	if _, err := io.Copy(io.Discard, body); err != nil {
		return "", err
	}
	return p.Store.Upload(ctx, name, typeMIME, strings.NewReader("\x89PNG\r\n\x1a\n"))
}

func TestContactPhotoBounds(t *testing.T) {
	account := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	asked := 0
	h := serverWith(t, photoCalls{account, &asked})
	if res, _ := get(t, h, "/ng/contacts/c/7/f/c2/photo", nil); res.StatusCode != http.StatusNotFound || asked != 0 {
		t.Errorf("sans photo, rien demandé au serveur : %d, %d", res.StatusCode, asked)
	}
	if res, body := uploadTest(t, h, "/ng/contacts/c/7/f/c3/photo", "\x89PNG\r\n\x1a\n"+strings.Repeat("x", maxContactPhoto)); res.StatusCode != http.StatusRequestEntityTooLarge ||
		!strings.Contains(body, "10 Mo") {
		t.Errorf("borne du front : %d %q", res.StatusCode, body)
	}
	// The type said by the server does not count: the bytes do.
	ctx := t.Context()
	aid, err := account.Upload(ctx, "x.png", "text/html", strings.NewReader("\x89PNG\r\n\x1a\n"+strings.Repeat("\x00", 40)))
	if err != nil {
		t.Fatal(err)
	}
	if err := account.SetContactPhoto(ctx, "c4", aid); err != nil {
		t.Fatal(err)
	}
	if res, _ := get(t, h, "/ng/contacts/c/7/f/c4/photo", nil); res.Header.Get("Content-Type") != "image/png" {
		t.Errorf("type des octets : %q", res.Header.Get("Content-Type"))
	}
}

// contactCalls counts the records read.
type contactCalls struct {
	*demo.Store
	read *int
}

func (c contactCalls) Contact(ctx context.Context, addressBook, id string) (*mail.Contact, error) {
	*c.read++
	return c.Store.Contact(ctx, addressBook, id)
}

// A directory entry's photo (thumbnailPhoto), under the same rule as a record's: shown on its record,
// served only as a PNG, JPEG or GIF told by its bytes; nothing to change on it.
func TestDirectoryPhoto(t *testing.T) {
	account := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	read := 0
	h := serverWith(t, contactCalls{account, &read})
	_, body := get(t, h, "/ng/contacts/c/gal/f/accueil@exemple.fr", nil)
	if !strings.Contains(body, `<img class="av av-grand av-photo" src="/ng/contacts/c/gal/f/accueil@exemple.fr/photo" alt="">`) || strings.Contains(body, "data-photo-choisir") {
		t.Error("fiche de l'annuaire : la photo, sans rien pour la changer")
	}
	read = 0
	res, photo := get(t, h, "/ng/contacts/c/gal/f/accueil@exemple.fr/photo", nil)
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "image/png" || res.Header.Get("Content-Security-Policy") != "default-src 'none'; sandbox" ||
		!strings.HasPrefix(photo, "\x89PNG") || read != 0 {
		t.Errorf("photo de l'annuaire : %d %v, %d lectures de fiche", res.StatusCode, res.Header, read)
	}
	if res, _ = get(t, h, "/ng/contacts/c/gal/f/rh@exemple.fr/photo", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("sans photo : %d", res.StatusCode)
	}
	account.SetDirectoryPhoto("rh@exemple.fr", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
	if res, photo = get(t, h, "/ng/contacts/c/gal/f/rh@exemple.fr/photo", nil); res.StatusCode != http.StatusNotFound || strings.Contains(photo, "<svg") {
		t.Errorf("SVG de l'annuaire servie : %d", res.StatusCode)
	}
}
