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

// wholeFile is a source that imports a whole vCard file at once, and says what became of its cards.
type wholeFile struct {
	*demo.Store
	got    string
	result mail.ImportResult
	err    error
}

func (w *wholeFile) ImportVCards(_ context.Context, _, text string) (mail.ImportResult, error) {
	w.got = text
	return w.result, w.err
}

func (w *wholeFile) ImportVCard(context.Context, string, string) error { panic("card by card") }

func importFile(t *testing.T, h http.Handler, text string) *httptest.ResponseRecorder {
	t.Helper()
	var b bytes.Buffer
	m := multipart.NewWriter(&b)
	_ = m.WriteField("csrf", tokenTest)
	f, _ := m.CreateFormFile("fichier", "x.vcf")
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

// A source that imports the file whole is given the file once, not card by card, and the page says what became of the cards: made,
// already there, refused; and, when the import stopped on an error, that it did, with what it had done.
func TestImportAWholeVCardFile(t *testing.T) {
	src := &wholeFile{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), result: mail.ImportResult{Created: 2, Existing: 3, Refused: 1}}
	s, err := New(src, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	file := "BEGIN:VCARD\r\nFN:A\r\nEND:VCARD\r\nBEGIN:VCARD\r\nFN:B\r\nEND:VCARD\r\n"
	w := importFile(t, h, file)
	if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || !strings.HasSuffix(loc, "/contacts/c/7?importes=2&existants=3&refuses=1&version=0&sans-essai=0") || src.got != file {
		t.Fatalf("code %d, %q, file %q", w.Code, loc, src.got)
	}
	_, body := get(t, h, "/ng/contacts/c/7?importes=2&existants=3&refuses=1", nil)
	for _, want := range []string{"2 contacts importés.", "3 fiches sont déjà dans le compte.", "1 fiche n’a pas pu être importée."} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %q", want)
		}
	}
	if _, body = get(t, h, "/ng/contacts/c/7?importes=0&version=3", nil); strings.Contains(body, "ne contient aucun contact") || !strings.Contains(body, "3 fiches dans une version de vCard non lue : exportez le fichier en 3.0 ou 4.0.") {
		t.Error("des fiches en 2.1 : la cause doit être dite")
	}
	if _, body = get(t, h, "/ng/contacts/c/7?importes=4&sans-essai=50", nil); !strings.Contains(body, "50 fiches n’ont pas été essayées : trop de fiches ont été refusées une à une.") {
		t.Error("des fiches sans essai : la cause doit être dite")
	}
	if _, body = get(t, h, "/ng/contacts/c/7?importes=0&existants=2&refuses=0", nil); strings.Contains(body, "ne contient aucun contact") || !strings.Contains(body, "2 fiches sont déjà dans le compte.") {
		t.Error("un fichier dont tout est déjà là ne dit pas qu'il est vide")
	}
	// Cards left untried, with no error: their number is said, and the import is not said to have stopped.
	src.result = mail.ImportResult{Created: 4, Untried: 50}
	if w = importFile(t, h, file); !strings.HasSuffix(w.Header().Get("Location"), "importes=4&existants=0&refuses=0&version=0&sans-essai=50") {
		t.Errorf("sans essai : %d %q", w.Code, w.Header().Get("Location"))
	}
	if _, body = get(t, h, "/ng/contacts/c/7?importes=4&sans-essai=50", nil); strings.Contains(body, "L’import s’est arrêté sur une erreur.") {
		t.Error("des fiches sans essai ne sont pas une erreur")
	}
	src.result = mail.ImportResult{Created: 2, Existing: 3, Refused: 1}
	// Stopped on an error after two cards: said, with what was done; before any: the error itself.
	src.err = mail.ErrTooLarge
	if w = importFile(t, h, file); !strings.HasSuffix(w.Header().Get("Location"), "&interrompu=1") {
		t.Errorf("interrompu: %d %q", w.Code, w.Header().Get("Location"))
	}
	if _, body = get(t, h, "/ng/contacts/c/7?importes=2&interrompu=1", nil); !strings.Contains(body, "L’import s’est arrêté sur une erreur.") {
		t.Error("l'arrêt n'est pas dit")
	}
	src.result = mail.ImportResult{}
	if w = importFile(t, h, file); w.Code < 400 {
		t.Errorf("une erreur avant toute carte : %d", w.Code)
	}
}
