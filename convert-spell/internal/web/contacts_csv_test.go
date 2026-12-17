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
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// importContacts sends a file to an address book's import, as the browser sends it.
func importContacts(t *testing.T, h http.Handler, addressBook, name, typeMIME string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	var b bytes.Buffer
	m := multipart.NewWriter(&b)
	_ = m.WriteField("csrf", tokenTest)
	head := textproto.MIMEHeader{}
	head.Set("Content-Disposition", `form-data; name="fichier"; filename="`+name+`"`)
	head.Set("Content-Type", typeMIME)
	f, _ := m.CreatePart(head)
	_, _ = f.Write(body)
	m.Close()
	r := httptest.NewRequest(http.MethodPost, "/ng/contacts/c/"+addressBook+"/import", &b)
	r.Header.Set("Content-Type", m.FormDataContentType())
	r.Header.Set("X-CSRF-Token", tokenTest)
	r.Header.Set("X-Front", "1")
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// « Exporter » offers vCard, then the server's CSV formats in Classic's order and names; each
// downloads the address book under its name. A format the server lacks is refused.
func TestExportCSV(t *testing.T) {
	_, h := serverAccount(t)
	_, page := get(t, h, "/ng/contacts/c/7", nil)
	if !strings.Contains(page, `data-palette="exporter" data-id="7"`) {
		t.Error("pas de bouton Exporter")
	}
	_, body := get(t, h, "/ng/palette?mode=exporter&dossier=7", nil)
	order := []string{"Exporter Contacts", "/ng/contacts/c/7/export.vcf", "vCard (.vcf)", "/ng/contacts/c/7/export.csv?format=zimbra-csv", "CSV : Contacts du compte",
		"CSV : Contacts Yahoo!", "CSV : Contacts Outlook 2000", "CSV : Contacts Outlook 2003", "CSV : Contacts Outlook", "CSV : Contacts Thunderbird", "CSV : Contacts Windows Live"}
	at := 0
	for _, o := range order {
		i := strings.Index(body[at:], o)
		if i < 0 {
			t.Fatalf("%q manque ou n'est pas à sa place : %.1500s", o, body)
		}
		at += i + len(o)
	}
	if _, body = get(t, h, "/ng/palette?mode=exporter&dossier=7&q=outlook", nil); strings.Contains(body, "vCard") || strings.Count(body, "CSV : Contacts <mark>Outlook</mark>") != 3 {
		t.Errorf("filtre : %.800s", body)
	}
	res, csv := get(t, h, "/ng/contacts/c/7/export.csv?format=outlook-2003-csv", nil)
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "text/csv; charset=utf-8" || res.Header.Get("Content-Disposition") != `attachment; filename=Contacts.csv` ||
		!strings.Contains(csv, "claire.martin@exemple.fr") {
		t.Errorf("%d %v %.200q", res.StatusCode, res.Header, csv)
	}
	if res, _ = get(t, h, "/ng/contacts/c/7/export.csv", nil); res.StatusCode != http.StatusOK {
		t.Errorf("format par défaut : %d", res.StatusCode)
	}
	if res, _ = get(t, h, "/ng/contacts/c/7/export.csv?format=autre-csv", nil); res.StatusCode != http.StatusBadRequest {
		t.Errorf("format inconnu : %d", res.StatusCode)
	}
	for _, id := range []string{mail.AddressBookDirectory, mail.AddressBookTrash, "999"} {
		if res, _ = get(t, h, "/ng/contacts/c/"+id+"/export.csv?format=zimbra-csv", nil); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s : %d", id, res.StatusCode)
		}
		if res, _ = get(t, h, "/ng/palette?mode=exporter&dossier="+id, nil); res.StatusCode != http.StatusNotFound {
			t.Errorf("palette %s : %d", id, res.StatusCode)
		}
	}
}

// A .csv is imported by the server, in Outlook's columns and Windows' encoding here; what it
// cannot read, and a file that is neither vCard nor CSV, are refused with a word.
func TestImportCSV(t *testing.T) {
	account, h := serverAccount(t)
	outlook := []byte("First Name,Last Name,E-mail Address\r\nH\xe9l\xe8ne,Dubois,helene@exemple.fr\r\n,,\r\nLo\xefc,Le Goff,loic@exemple.fr\r\n")
	w := importContacts(t, h, "7", "outlook.csv", "application/vnd.ms-excel", outlook)
	if w.Code != http.StatusSeeOther || !strings.HasSuffix(w.Header().Get("Location"), "/ng/contacts/c/7?importes=2") {
		t.Fatalf("code %d, %q", w.Code, w.Header().Get("Location"))
	}
	if l, _ := account.ListContacts(t.Context(), "7", "dubois", 0, 10); len(l) != 1 || l[0].Label() != "Hélène Dubois" || l[0].Email() != "helene@exemple.fr" {
		t.Errorf("%+v", l)
	}
	if _, body := get(t, h, "/ng/contacts/c/7?importes=2", nil); !strings.Contains(body, "2 contacts importés.") {
		t.Error("l'import doit dire ce qu'il a fait")
	}
	if _, body := get(t, h, "/ng/contacts/c/7?importes=0", nil); !strings.Contains(body, "Ce fichier ne contient aucun contact.") {
		t.Error("un fichier sans contact doit le dire")
	}
	if _, body := get(t, h, "/ng/contacts/c/7", nil); strings.Contains(body, "importé") || strings.Contains(body, "aucun contact") {
		t.Error("sans import, rien n'est annoncé")
	}
	for _, unreadable := range []string{"\r\n\r\n", "email,,nom\r\na@exemple.fr,x,A\r\n"} {
		if w = importContacts(t, h, "7", "vide.csv", "text/csv", []byte(unreadable)); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "sa première ligne doit nommer les colonnes") {
			t.Errorf("illisible %q : %d %.300s", unreadable, w.Code, w.Body.String())
		}
	}
	if w = importContacts(t, h, "7", "notes.txt", "text/plain", []byte("email,nom\na@exemple.fr,A\n")); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "ni carte vCard ni contacts au format CSV") {
		t.Errorf("ni vCard ni CSV : %d %.300s", w.Code, w.Body.String())
	}
	// A vCard named .csv stays a vCard.
	if w = importContacts(t, h, "7", "carte.csv", "text/csv", []byte("BEGIN:VCARD\r\nFN:Zo\xe9 Carte\r\nEND:VCARD\r\n")); w.Code != http.StatusSeeOther || !strings.HasSuffix(w.Header().Get("Location"), "?importes=1") {
		t.Errorf("vCard : %d %q", w.Code, w.Header().Get("Location"))
	}
	if l, _ := account.ListContacts(t.Context(), "7", "zoé", 0, 10); len(l) != 1 {
		t.Errorf("vCard en Windows-1252 : %+v", l)
	}
}

// failingCSV refuses an import for another reason than the file.
type failingCSV struct{ *demo.Store }

func (failingCSV) ImportCSV(context.Context, string, string) (int, error) { return 0, mail.ErrRefused }

func TestImportCSVRefused(t *testing.T) {
	s, err := New(failingCSV{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	if w := importContacts(t, h, "7", "a.csv", "text/csv", []byte("email\na@exemple.fr\n")); w.Code != http.StatusForbidden {
		t.Errorf("droit refusé : %d", w.Code)
	}
}

func TestIsCSV(t *testing.T) {
	for _, c := range []struct {
		name, typ string
		want      bool
	}{{"a.CSV", "", true}, {"a", "text/csv; charset=utf-8", true}, {"a", "application/vnd.ms-excel", true}, {"a.txt", "text/plain", false}, {"a.vcf", "text/vcard", false}} {
		if isCSV(c.name, c.typ) != c.want {
			t.Errorf("%+v", c)
		}
	}
}
