// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The class of service, as GetInfo gives it: unset, both features are on.
func TestArchiveRights(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(map[string]any{"attrs": map[string]any{"_attrs": map[string]any{
		"zimbraFeatureImportFolderEnabled": "FALSE", "zimbraExportMaxDays": "30"}}})})
	r, err := s.ArchiveRights(ctxSession)
	if err != nil || !r.Export || r.Import || r.MaxDays != 30 {
		t.Fatalf("%+v %v", r, err)
	}
	if q := f.last("GetInfo"); q.Body["sections"] != "attrs" {
		t.Errorf("sections : %v", q.Body)
	}
}

// The whole tree, its system folders in French, each level by name; neither the trash nor the shares.
func TestArchiveFolders(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetFolder": fixed(map[string]any{"folder": []any{map[string]any{"id": "1", "name": "USER_ROOT",
		"folder": []any{
			map[string]any{"id": "2", "name": "Inbox", "view": "message", "folder": []any{map[string]any{"id": "300", "name": "Clients", "view": "message"}}},
			map[string]any{"id": "3", "name": "Trash", "folder": []any{map[string]any{"id": "301", "name": "Vieux"}}},
			map[string]any{"id": "7", "name": "Contacts", "view": "contact"},
			map[string]any{"id": "16", "name": "Briefcase", "view": "document"},
			map[string]any{"id": "302", "name": "archives 2025", "view": "message"},
		},
		"link": []any{map[string]any{"id": "400", "name": "Partagé", "owner": "anne@exemple.fr"}}}}})})
	l, err := s.ArchiveFolders(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range l {
		got = append(got, f.ID+"="+f.Name+"="+f.Path+"="+f.View)
	}
	want := []string{"302=archives 2025=/archives 2025=message", "16=Fichiers=/Briefcase=document", "7=Contacts=/Contacts=contact",
		"2=Boîte de réception=/Inbox=message", "300=Boîte de réception / Clients=/Inbox/Clients=message"}
	if !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

func TestExportArchiveZimbra(t *testing.T) {
	var asked url.Values
	var cookie string
	status := http.StatusOK
	mux := http.NewServeMux()
	mux.HandleFunc("/service/home/~/", func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Query()
		if c, err := r.Cookie("ZM_AUTH_TOKEN"); err == nil {
			cookie = c.Value
		}
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Type", "application/x-compressed-tar")
		w.Header().Set("Content-Disposition", `attachment; filename="bc1e.11-08-26.tgz"`)
		_, _ = io.WriteString(w, "\x1f\x8barchive")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	s := New(NewClient(srv.URL))
	loc, _ := time.LoadLocation("Europe/Paris")
	from := time.Date(2026, 10, 1, 0, 0, 0, 0, loc)
	p, err := s.ExportArchive(ctxSession, mail.ArchiveExport{Folder: "7", Types: []string{"contact", "task"}, From: from, To: from.AddDate(0, 1, 0), Query: "has:attachment", WithoutMeta: true})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(p.Body)
	p.Body.Close()
	want := url.Values{"auth": {"co"}, "fmt": {"tgz"}, "id": {"7"}, "types": {"contact,task"}, "start": {"1790805600000"}, "end": {"1793487600000"},
		"query": {"has:attachment"}, "meta": {"0"}}
	if asked.Encode() != want.Encode() || cookie != "jeton-de-test" || string(body) != "\x1f\x8barchive" || p.Name != "bc1e.11-08-26.tgz" {
		t.Errorf("%v %q %q %q", asked, cookie, body, p.Name)
	}
	// The whole account, every type: only the format.
	if p, err := s.ExportArchive(ctxSession, mail.ArchiveExport{}); err != nil || asked.Encode() != "auth=co&fmt=tgz" {
		t.Errorf("tout : %v %v", asked, err)
	} else {
		p.Body.Close()
	}
	for code, want := range map[int]error{http.StatusNoContent: mail.ErrNothingToExport, http.StatusUnauthorized: mail.ErrSession, http.StatusNotFound: mail.ErrNotFound} {
		status = code
		if _, err := s.ExportArchive(ctxSession, mail.ArchiveExport{}); !errors.Is(err, want) {
			t.Errorf("%d : %v", code, err)
		}
	}
	status = http.StatusInternalServerError
	if _, err := s.ExportArchive(ctxSession, mail.ArchiveExport{}); err == nil {
		t.Error("500 sans erreur")
	}
}

// The server's answer with a callback (Formatter.updateClient), as it writes it.
const importWarnPage = "<html>\n<head>\n</head>\n<body onload='onLoad()'>\n<script>\nfunction onLoad() {\n    window.parent.ngImport('warn',\n\t" +
	`{"Code":{"Value":"soap:Sender"},"Reason":{"Text":"item content missing meta information"},"Detail":{"Error":{"Code":"formatter.MISSING_META","Trace":"qtp1","a":[{"n":"path","t":"STR","_content":"Inbox/x.eml"}],"_jsns":"urn:zimbra"}},"_jsns":"urn:zimbraSoap"}` +
	",\n\t" + `{"Code":{"Value":"soap:Receiver"},"Reason":{"Text":"mailbox exceeded quota"},"Detail":{"Error":{"Code":"mail.QUOTA_EXCEEDED","Trace":"qtp1","_jsns":"urn:zimbra"}},"_jsns":"urn:zimbraSoap"}` +
	");\n}\n</script>\n</body>\n</html>\n"

func TestImportArchiveZimbra(t *testing.T) {
	var asked url.Values
	var method, kind, cookie string
	var length int64
	var received string
	answer := importWarnPage
	mux := http.NewServeMux()
	mux.HandleFunc("/service/home/~/", func(w http.ResponseWriter, r *http.Request) {
		asked, method, kind, length = r.URL.Query(), r.Method, r.Header.Get("Content-Type"), r.ContentLength
		if c, err := r.Cookie("ZM_AUTH_TOKEN"); err == nil {
			cookie = c.Value
		}
		b, _ := io.ReadAll(r.Body)
		received = string(b)
		w.Header().Set("Content-Type", `text/html; charset="utf-8"`)
		_, _ = io.WriteString(w, answer)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	s := New(NewClient(srv.URL))
	archive := "\x1f\x8b des octets"
	// A reader whose length Go cannot guess, as the browser's body: the length comes from the import.
	warnings, err := s.ImportArchive(ctxSession, mail.ArchiveImport{Folder: "258", Types: []string{"message,conversation"}, Duplicates: mail.DuplicatesReplace, Size: int64(len(archive))},
		io.MultiReader(strings.NewReader(archive)))
	if err != nil {
		t.Fatal(err)
	}
	want := url.Values{"auth": {"co"}, "fmt": {"tgz"}, "callback": {"ngImport"}, "charset": {"UTF-8"}, "id": {"258"}, "types": {"message,conversation"}, "resolve": {"replace"}}
	if asked.Encode() != want.Encode() || method != http.MethodPost || kind != "application/x-compressed-tar" || cookie != "jeton-de-test" ||
		length != int64(len(archive)) || received != archive {
		t.Errorf("requête : %v %s %s %q %d %q", asked, method, kind, cookie, length, received)
	}
	if len(warnings) != 2 || warnings[0] != (mail.ImportWarning{Code: "formatter.MISSING_META", Path: "Inbox/x.eml", Message: "item content missing meta information"}) ||
		warnings[1].Code != "mail.QUOTA_EXCEEDED" || warnings[1].Path != "" {
		t.Errorf("avertissements : %+v", warnings)
	}
	// « Ignorer » is no resolve at all; the whole account, every type: no identifier, no type.
	answer = importWarnPage[:strings.Index(importWarnPage, "('warn'")] + "('success');\n}\n</script>\n</body>\n</html>\n"
	if w, err := s.ImportArchive(ctxSession, mail.ArchiveImport{}, strings.NewReader(archive)); err != nil || len(w) != 0 || asked.Has("resolve") || asked.Has("id") || asked.Has("types") {
		t.Errorf("succès : %v %v %v", asked, w, err)
	}
	for page, want := range map[string]error{
		"<script>window.parent.ngImport('fail',\n\t" + `{"Reason":{"Text":"invalid file format"},"Detail":{"Error":{"Code":"formatter.INVALID_FORMAT","a":[{"n":"filename","_content":"archive.tgz"}]}}}` + ");</script>": mail.ErrUnreadable,
		"<script>window.parent.ngImport('fail',\n\t" + `{"Reason":{"Text":"no valid authtoken present"},"Detail":{"Error":{"Code":"service.AUTH_REQUIRED"}}}` + ");</script>":                                             mail.ErrSession,
	} {
		answer = page
		if _, err := s.ImportArchive(ctxSession, mail.ArchiveImport{}, strings.NewReader(archive)); !errors.Is(err, want) {
			t.Errorf("%.60s : %v", page, err)
		}
	}
	answer = "<script>window.parent.ngImport('fail',\n\t" + `{"Reason":{"Text":"no such folder"},"Detail":{"Error":{"Code":"mail.NO_SUCH_FOLDER_X"}}}` + ");</script>"
	var fault *Fault
	if _, err := s.ImportArchive(ctxSession, mail.ArchiveImport{}, strings.NewReader(archive)); !errors.As(err, &fault) || fault.Code != "mail.NO_SUCH_FOLDER_X" {
		t.Errorf("échec : %v", err)
	}
	// The quota, even as a failure: a stop, what came before kept.
	answer = "<script>window.parent.ngImport('fail',\n\t" + `{"Reason":{"Text":"mailbox exceeded quota"},"Detail":{"Error":{"Code":"mail.QUOTA_EXCEEDED"}}}` + ");</script>"
	if w, err := s.ImportArchive(ctxSession, mail.ArchiveImport{}, strings.NewReader(archive)); err != nil || len(w) != 1 || w[0].Code != mail.CodeQuota {
		t.Errorf("quota : %v %v", w, err)
	}
	for _, page := range []string{"<html><body></body></html>", "window.parent.ngImport('warn', {pas du json});", "window.parent.ngImport('autre');"} {
		answer = page
		if _, err := s.ImportArchive(ctxSession, mail.ArchiveImport{}, strings.NewReader(archive)); err == nil {
			t.Errorf("%q accepté", page)
		}
	}
}
