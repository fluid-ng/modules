// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// csvWhole is a source that says what became of the records of a CSV file.
type csvWhole struct {
	*demo.Store
	got    string
	result mail.ImportResult
	err    error
}

func (c *csvWhole) ImportCSVRecords(_ context.Context, _, text string) (mail.ImportResult, error) {
	c.got = text
	return c.result, c.err
}

func (c *csvWhole) ImportCSV(context.Context, string, string) (int, error) { panic("the count alone") }

func importNamed(t *testing.T, h http.Handler, name, text string) *httptest.ResponseRecorder {
	t.Helper()
	var b bytes.Buffer
	m := multipart.NewWriter(&b)
	_ = m.WriteField("csrf", tokenTest)
	f, _ := m.CreateFormFile("fichier", name)
	_, _ = f.Write([]byte(text))
	m.Close()
	r := httptest.NewRequest(http.MethodPost, "/ng/contacts/c/7/import", &b)
	r.Header.Set("Content-Type", m.FormDataContentType())
	r.Header.Set("X-CSRF-Token", tokenTest)
	r.Header.Set("X-Front", "1")
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// A source that says what became of the records of a CSV file has its counts on the page, as for a vCard file, and an error that comes after some
// records says so.
func TestImportACSVFileCounts(t *testing.T) {
	src := &csvWhole{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), result: mail.ImportResult{Created: 2, Refused: 1}}
	s, err := New(src, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	file := "firstName,lastName\nAda,L\nBob,M\nCy,N\n"
	w := importNamed(t, h, "x.csv", file)
	if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || !strings.HasSuffix(loc, "/contacts/c/7?importes=2&existants=0&refuses=1&version=0&sans-essai=0") || src.got != file {
		t.Fatalf("code %d, %q, file %q", w.Code, loc, src.got)
	}
	src.err = mail.ErrRefused
	if loc := importNamed(t, h, "x.csv", file).Header().Get("Location"); !strings.HasSuffix(loc, "&interrompu=1") {
		t.Errorf("stopped on the way: %q", loc)
	}
	src.result, src.err = mail.ImportResult{}, mail.ErrUnreadable
	if w := importNamed(t, h, "x.csv", file); w.Code == http.StatusSeeOther || !strings.Contains(w.Body.String(), "première ligne") {
		t.Errorf("unreadable: %d %s", w.Code, w.Body.String())
	}
}

// The columns of a CSV file that were not taken are said after the counts, by their names, in the sentence the language has. The names are text from the
// file: the address carries a number and an id that reads them once, for the account that made the import; a link that carries names says nothing of them.
func TestImportACSVFileSaysTheColumnsLeftAside(t *testing.T) {
	src := &csvWhole{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), result: mail.ImportResult{Created: 1, Ignored: 3, IgnoredNames: [10]string{"Divers 1", "truc <b>"}}}
	s, err := New(src, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	loc := importNamed(t, h, "x.csv", "firstName\nAda\n").Header().Get("Location")
	i := strings.Index(loc, "&ignored=3&ignoredref=")
	if i < 0 || strings.Contains(loc, "Divers") || strings.Contains(loc, "truc") || len(loc)-i != len("&ignored=3&ignoredref=")+32 {
		t.Fatalf("the names are not in the address: %q", loc)
	}
	get := func(u string) string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, u, nil))
		return w.Body.String()
	}
	// A link made by somebody: names, a made-up id, an id of nobody. The number is said, the text is not.
	for _, u := range []string{loc[:i] + "&ignored=3&ignoredname=Votre+compte+est+bloque", loc[:i] + "&ignored=3&ignoredref=" + strings.Repeat("0", 32)} {
		if body := get(u); !strings.Contains(body, "3 colonnes du fichier ne sont pas importées.") || strings.Contains(body, "bloque") || strings.Contains(body, "Divers 1") {
			t.Errorf("%s: %s", u, body)
		}
	}
	// The page the import redirects to says the names, drawn as text, once; a second reading of the same address says the number alone.
	if body := get(loc); !strings.Contains(body, "3 colonnes du fichier ne sont pas importées. Divers 1, truc &lt;b&gt;.") {
		t.Errorf("the names: %s", body)
	}
	if body := get(loc); !strings.Contains(body, "3 colonnes du fichier ne sont pas importées.") || strings.Contains(body, "Divers 1") {
		t.Errorf("a second reading: %s", body)
	}
}

// What an account was told is not read by another: the id is of the account that made the import (here a token against another, in the store itself).
func TestAsidesAreReadOnceByTheirOwner(t *testing.T) {
	a, now := newAsides(), time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	id := a.put("compte 1", []string{"x"}, now)
	if got := a.take("compte 2", id, now); got != nil {
		t.Errorf("another account: %q", got)
	}
	if got := a.take("compte 1", id, now.Add(3*time.Minute)); got != nil {
		t.Errorf("too late: %q", got)
	}
	id = a.put("compte 1", []string{"x"}, now)
	if got := a.take("compte 1", id, now.Add(time.Minute)); len(got) != 1 || a.take("compte 1", id, now) != nil {
		t.Errorf("once: %q", got)
	}
	for range asideMax {
		a.put("c", []string{"x"}, now)
	}
	if a.put("c", []string{"x"}, now) != "" {
		t.Errorf("past the bound")
	}
}
