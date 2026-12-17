// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The server's CSV formats, Classic's export address, and the import: the text uploaded, then
// ImportContacts into the address book, without a format, whose answer says how many it read.
func TestContactsCSV(t *testing.T) {
	var asked map[string]any
	var exported, uploaded string
	f := &falseZimbra{t: t, responses: map[string]func(map[string]any) any{
		"GetAvailableCsvFormats": fixed(map[string]any{"csv": []any{map[string]any{"name": "outlook-2003-csv"}, map[string]any{"name": ""}, map[string]any{"name": "zimbra-csv"}}}),
		"ImportContacts": func(body map[string]any) any {
			asked = body
			return map[string]any{"cn": []any{map[string]any{"ids": "301,302", "n": 2}}}
		},
	}}
	mux := http.NewServeMux()
	mux.Handle("/service/soap/", f)
	mux.HandleFunc("/service/home/~/", func(w http.ResponseWriter, r *http.Request) {
		exported = r.URL.RawQuery
		w.Header().Set("Content-Type", "text/csv")
		_, _ = io.WriteString(w, "\"email\"\n")
	})
	mux.HandleFunc("/service/upload", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		uploaded = r.Header.Get("Content-Type") + " " + string(b)
		_, _ = io.WriteString(w, `200,'null',[{"aid":"up:1"}]`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	s := New(NewClient(srv.URL))

	formats, err := s.FormatsCSV(ctxSession)
	if err != nil || !slices.Equal(formats, []string{"outlook-2003-csv", "zimbra-csv"}) {
		t.Errorf("formats : %v, %v", formats, err)
	}
	if q := f.last("GetAvailableCsvFormats"); q.Body["_jsns"] != "urn:zimbraAccount" {
		t.Errorf("espace : %v", q.Body)
	}
	p, err := s.ExportAddressBookCSV(ctxSession, "7", "outlook-2003-csv")
	if err != nil {
		t.Fatal(err)
	}
	p.Body.Close()
	if exported != "auth=co&fmt=csv&csvfmt=outlook-2003-csv&charset=UTF-8&id=7" {
		t.Errorf("export : %q", exported)
	}
	n, err := s.ImportCSV(ctxSession, "258", "email,firstName\nanne@exemple.fr,Anne\n")
	if err != nil || n != 2 {
		t.Errorf("import : %d, %v", n, err)
	}
	if uploaded != "text/csv email,firstName\nanne@exemple.fr,Anne\n" || asked["l"] != "258" || asked["ct"] != "csv" || asked["content"].(map[string]any)["aid"] != "up:1" {
		t.Errorf("dépôt %q, demande %v", uploaded, asked)
	}
	if _, named := asked["csvfmt"]; named {
		t.Error("le format est deviné par le serveur, comme pour Classic")
	}
	f.responses["ImportContacts"] = fixed(namedFault{"mail.UNABLE_TO_IMPORT_CONTACTS", "no column name definitions"})
	if _, err = s.ImportCSV(ctxSession, "7", ""); !errors.Is(err, mail.ErrUnreadable) {
		t.Errorf("fichier illisible : %v", err)
	}
	f.responses["ImportContacts"] = fixed(newFault("service.FAILURE"))
	if _, err = s.ImportCSV(ctxSession, "7", ""); err == nil || errors.Is(err, mail.ErrUnreadable) {
		t.Errorf("autre refus : %v", err)
	}
	f.responses["ImportContacts"] = fixed(map[string]any{})
	if n, err = s.ImportCSV(ctxSession, "7", ""); err != nil || n != 0 {
		t.Errorf("réponse vide : %d, %v", n, err)
	}
	f.responses["GetAvailableCsvFormats"] = fixed(newFault("service.FAILURE"))
	if _, err = s.FormatsCSV(ctxSession); err == nil {
		t.Error("le refus du serveur se perd")
	}
}
