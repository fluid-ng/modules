package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/convert"
	"github.com/fluid-ng/modules/front/internal/fakeexec"
)

// tool writes an executable shell script and returns its path: see fakeexec.WriteFile (a fresh script is run at once).
func tool(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := fakeexec.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func testServerNamed(t *testing.T, socket string, max int64) *httptest.Server {
	t.Helper()
	so := tool(t, "soffice", "exit 0")
	pt := tool(t, "pdftotext", `printf 'TXT:'; cat "$4"`)
	conv := convert.New(convert.Tools{Soffice: so, PDFToText: pt}, convert.Options{MaxInput: max})
	if err := conv.CheckTools(); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "enabled")
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(routesFor(socket, conv, marker, slog.New(slog.NewTextHandler(io.Discard, nil))))
	t.Cleanup(s.Close)
	return s
}

func testServer(t *testing.T, max int64) *httptest.Server { return testServerNamed(t, "mbox", max) }

func post(t *testing.T, url, name string, body []byte) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", url, strings.NewReader(string(body)))
	if name != "" {
		req.Header.Set("X-Filename", name)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out)
}

var samplePDF = []byte("%PDF-1.4\nhello\n")

func TestHTTPStatuses(t *testing.T) {
	s := testServer(t, 1<<20)

	if code, _ := post(t, s.URL+"/text", "", samplePDF); code != http.StatusBadRequest {
		t.Errorf("no X-Filename: got %d, want 400", code)
	}
	if code, body := post(t, s.URL+"/text", "a.pdf", samplePDF); code != 200 || !strings.HasPrefix(body, "TXT:%PDF") {
		t.Errorf("text of pdf: got %d %q", code, body)
	}
	if code, _ := post(t, s.URL+"/text", "a.odt", samplePDF); code != http.StatusUnsupportedMediaType {
		t.Errorf("disguised: got %d, want 415", code)
	}
	if code, _ := post(t, s.URL+"/pdf", "a.pdf", samplePDF); code != 200 {
		t.Errorf("pdf passthrough: got %d, want 200", code)
	}
}

func TestFrontSocketIsPreviewOnly(t *testing.T) {
	s := testServerNamed(t, "front", 1<<20)
	// /pdf is served on the webmail socket...
	if code, _ := post(t, s.URL+"/pdf", "a.pdf", samplePDF); code != 200 {
		t.Errorf("front /pdf: got %d, want 200", code)
	}
	// ...but /text is not: the webmail has no business reading attachment text.
	if code, _ := post(t, s.URL+"/text", "a.pdf", samplePDF); code != http.StatusNotFound {
		t.Errorf("front /text: got %d, want 404", code)
	}
}

func TestHTTPTooLarge(t *testing.T) {
	s := testServer(t, 8)
	if code, _ := post(t, s.URL+"/text", "a.pdf", append(samplePDF, make([]byte, 100)...)); code != http.StatusRequestEntityTooLarge {
		t.Errorf("too large: got %d, want 413", code)
	}
}

func TestEtat(t *testing.T) {
	s := testServerNamed(t, "mbox", 1<<20)
	resp, err := http.Get(s.URL + "/etat")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var e struct {
		Format         int                        `json:"format"`
		Module         string                     `json:"module"`
		VerifieA       string                     `json:"verifie_a"`
		Installe       bool                       `json:"installe"`
		EnMarche       bool                       `json:"en_marche"`
		FileAttente    int                        `json:"file_attente"`
		DerniereErreur *struct{ Texte, A string } `json:"derniere_erreur"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&e); err != nil {
		t.Fatal(err)
	}
	if e.Format != 1 || e.Module != "fluid-ng-convert" || !e.Installe || !e.EnMarche || e.FileAttente != 0 || e.DerniereErreur != nil {
		t.Errorf("etat = %+v", e)
	}
	if !strings.HasSuffix(e.VerifieA, "Z") || len(e.VerifieA) != 20 {
		t.Errorf("verifie_a not ISO-8601 UTC seconds Z: %q", e.VerifieA)
	}
}

func TestEtatNotOnFront(t *testing.T) {
	s := testServerNamed(t, "front", 1<<20)
	resp, err := http.Get(s.URL + "/etat")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("front /etat: got %d, want 404", resp.StatusCode)
	}
}

func TestHealthEndpoint(t *testing.T) {
	s := testServer(t, 1<<20)
	resp, err := http.Get(s.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Errorf("healthz: got %d", resp.StatusCode)
	}
}
