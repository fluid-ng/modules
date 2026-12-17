// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// From two attachments up, the message offers them all in one zip, named after its subject, each
// file under its name in the list and with its content.
func TestAttachmentsArchive(t *testing.T) {
	h := server(t)
	if _, page := get(t, h, "/ng/d/2/m/2", nil); !strings.Contains(page, `href="/ng/d/2/m/2/msg/2/pj.zip" download>`) ||
		!strings.Contains(page, "Tout télécharger (3 pièces jointes, en zip)") {
		t.Error("le lien manque pour trois pièces jointes")
	}
	if _, page := get(t, h, "/ng/d/2/m/6", nil); !strings.Contains(page, "photo-groupe.png") || strings.Contains(page, "pj.zip") {
		t.Error("une seule pièce jointe : pas d'archive")
	}
	res, body := get(t, h, "/ng/d/2/m/2/msg/2/pj.zip", nil)
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "application/zip" ||
		res.Header.Get("Content-Disposition") != `attachment; filename*=utf-8''Facture%20d%E2%80%99octobre%20%C3%A0%20valider.zip` ||
		res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Header.Get("Cache-Control") != "private, no-store" ||
		res.Header.Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
		t.Fatalf("en-têtes : %d %v", res.StatusCode, res.Header)
	}
	z, err := zip.NewReader(strings.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"facture-2026-1031.pdf": "%PDF", "detail-prestations.xlsx": "Pièce jointe de démonstration : detail-prestations.xlsx",
		"bon-de-livraison.png": "\x89PNG"}
	if len(z.File) != len(want) {
		t.Errorf("%d fichiers", len(z.File))
	}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, _ := io.ReadAll(r)
		if start, ok := want[f.Name]; !ok || !bytes.HasPrefix(content, []byte(start)) {
			t.Errorf("%s : %.40q", f.Name, content)
		}
		// Dated by the message, compressed.
		if !f.Modified.Equal(time.Date(2026, 11, 4, 9, 15, 0, 0, time.UTC)) || f.Method != zip.Deflate {
			t.Errorf("%s : %v, méthode %d", f.Name, f.Modified, f.Method)
		}
	}
	if res, _ := get(t, h, "/ng/d/2/m/5/msg/5/pj.zip", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("sans pièce jointe : %d", res.StatusCode)
	}
}

// failingPart is the demo, but one part cannot be read, or breaks off while it is read.
type failingPart struct {
	*demo.Store
	part   string
	broken bool
}

func (f failingPart) AttachmentBlob(ctx context.Context, msg, part string) (*mail.AttachmentBlob, error) {
	switch {
	case part == f.part && f.broken:
		return &mail.AttachmentBlob{Name: "coupé.txt", Type: "text/plain", Body: io.NopCloser(iotest.ErrReader(errors.New("coupé")))}, nil
	case part == f.part:
		return nil, errors.New("partie illisible")
	}
	return f.Store.AttachmentBlob(ctx, msg, part)
}

// A part that fails once the archive has started, or breaks off, cuts the answer short; the first
// one, before it, is still an error page.
func TestAttachmentsArchiveFails(t *testing.T) {
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		part           string
		broken, aborts bool
	}{{"3", false, true}, {"3", true, true}, {"2", false, false}} {
		part, aborts := c.part, c.aborts
		s, err := New(failingPart{demo.New(now), part, c.broken}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		func() {
			defer func() {
				if r := recover(); (r == http.ErrAbortHandler) != aborts {
					t.Errorf("partie %s : %v", part, r)
				}
			}()
			s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ng/d/2/m/2/msg/2/pj.zip", nil))
		}()
		if !aborts && (w.Code < 400 || w.Header().Get("Content-Type") == "application/zip") {
			t.Errorf("première partie : %d %s", w.Code, w.Header().Get("Content-Type"))
		}
	}
}

func TestArchiveNames(t *testing.T) {
	for subject, want := range map[string]string{"Facture : octobre / novembre": "Facture  octobre  novembre.zip", "": "pieces-jointes.zip",
		"...": "pieces-jointes.zip", "a\tb": "ab.zip", strings.Repeat("é", 120): strings.Repeat("é", 100) + ".zip"} {
		if got := archiveName(subject, "pieces-jointes"); got != want {
			t.Errorf("%q : %q", subject, got)
		}
	}
	for name, want := range map[string]string{"../../etc/passwd": ".._.._etc_passwd", "..": "piece-jointe", " . ": "piece-jointe", "a\x00b.txt": "ab.txt", "": "piece-jointe"} {
		if got := zipName(name); got != want {
			t.Errorf("%q : %q", name, got)
		}
	}
	taken := map[string]bool{}
	var got []string
	for _, n := range []string{"rapport.pdf", "Rapport.PDF", "rapport.pdf", ".bashrc", ".bashrc"} {
		got = append(got, freeName(taken, n))
	}
	if strings.Join(got, "|") != "rapport.pdf|Rapport (2).PDF|rapport (3).pdf|.bashrc|.bashrc (2)" {
		t.Errorf("doublons : %q", got)
	}
}

// Ticked files come in one zip, named after their folder: each under its name, its latest version
// and its date; a name given twice counts once. The list comes from the address: bounded, and every
// file read before a byte is written.
func TestFilesArchive(t *testing.T) {
	account, h := serverAccount(t)
	_, page := get(t, h, "/ng/fichiers/d/16", nil)
	for _, want := range []string{`<form id="zip-fichiers" method="get" action="/ng/fichiers/d/16/zip" hidden></form>`,
		`<input class="coche" type="checkbox" name="f" value="f1" form="zip-fichiers" aria-label="Sélectionner : Compte rendu de réunion.txt" data-coche>`,
		`<button class="ibtn" type="submit" form="zip-fichiers"`} {
		if !strings.Contains(page, want) {
			t.Errorf("page : %s absent", want)
		}
	}
	res, body := get(t, h, "/ng/fichiers/d/16/zip?f=f1&f=f3&f=f1", nil)
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "application/zip" ||
		res.Header.Get("Content-Disposition") != `attachment; filename=Fichiers.zip` ||
		res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Header.Get("Cache-Control") != "private, no-store" ||
		res.Header.Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
		t.Fatalf("en-têtes : %d %v", res.StatusCode, res.Header)
	}
	z, err := zip.NewReader(strings.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"Compte rendu de réunion.txt": "Version validée par l’équipe.\n", "Note de service.docx": strings.Repeat("note ", 900)}
	if len(z.File) != len(want) {
		t.Errorf("%d fichiers", len(z.File))
	}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, _ := io.ReadAll(r)
		if want[f.Name] != string(content) || f.Method != zip.Deflate {
			t.Errorf("%s : %.40q", f.Name, content)
		}
		// Dated as the file's latest version.
		id := map[string]string{"Compte rendu de réunion.txt": "f1", "Note de service.docx": "f3"}[f.Name]
		if rec, err := account.File(t.Context(), id); err != nil || f.Modified.Sub(rec.Modified).Abs() > 2*time.Second {
			t.Errorf("%s : daté %v, attendu %v", f.Name, f.Modified, rec.Modified)
		}
	}
	// maxArchiveFiles names are read (the first absent one stops it); one more is refused at once.
	many := "/ng/fichiers/d/16/zip?f=f1"
	for i := range maxArchiveFiles - 1 {
		many += "&f=x" + strconv.Itoa(i)
	}
	if res, _ := get(t, h, many, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("%d noms : code %d", maxArchiveFiles, res.StatusCode)
	}
	many += "&f=y"
	for _, u := range []string{"/ng/fichiers/d/16/zip", "/ng/fichiers/d/16/zip?f=", many} {
		if res, _ := get(t, h, u, nil); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%.60s : code %d", u, res.StatusCode)
		}
	}
	// A file that is not there: an error page, never half an archive.
	if res, _ := get(t, h, "/ng/fichiers/d/16/zip?f=f1&f=absent", nil); res.StatusCode != http.StatusNotFound || res.Header.Get("Content-Type") == "application/zip" {
		t.Errorf("fichier absent : %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	// Of another folder: named after the folder of the address, each file read with its rights.
	if res, _ := get(t, h, "/ng/fichiers/d/280/zip?f=f5", nil); res.StatusCode != http.StatusOK || !strings.Contains(res.Header.Get("Content-Disposition"), ".zip") {
		t.Errorf("autre dossier : %d %v", res.StatusCode, res.Header)
	}
	if res, _ := get(t, h, "/ng/fichiers/d/16/zip?f=f1", map[string]string{"Sec-Fetch-Site": "cross-site"}); res.StatusCode != http.StatusForbidden {
		t.Errorf("d'un autre site : %d", res.StatusCode)
	}
}
