// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// archiveServer is the demo at the tasks' noon, with its import limit set by the test.
func archiveServer(t *testing.T, store func(*demo.Store) mail.Store, limit int64) (*demo.Store, http.Handler) {
	t.Helper()
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	account := demo.New(now)
	var st mail.Store = account
	if store != nil {
		st = store(account)
	}
	s, err := New(st, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return now }
	if limit > 0 {
		s.importMax = limit
	}
	return account, s.Handler()
}

// entriesOf reads an archive's entry names.
func entriesOf(t *testing.T, body []byte) []string {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("pas une archive gzip : %v", err)
	}
	tr := tar.NewReader(gz)
	var out []string
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, h.Name)
	}
}

func tgzOf(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	names := make([]string, 0, len(entries))
	for n := range entries {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		_ = tw.WriteHeader(&tar.Header{Name: n, Mode: 0o644, Size: int64(len(entries[n])), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(entries[n]))
	}
	_ = tw.Close()
	_ = gz.Close()
	return b.Bytes()
}

// postArchive sends an archive as the section's script does: its own body, the options in the
// address, the token in a header.
func postArchive(t *testing.T, h http.Handler, options url.Values, body []byte, headers map[string]string) (*http.Response, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/ng/reglages/archive/importer?"+options.Encode(), bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/x-compressed-tar")
	r.Header.Set("X-CSRF-Token", tokenTest)
	r.Header.Set("HX-Request", "true")
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	for k, v := range headers {
		if v == "" {
			r.Header.Del(k)
		} else {
			r.Header.Set(k, v)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Result(), w.Body.String()
}

var allKinds = url.Values{"types": mail.ArchiveKinds}

func withKinds(v url.Values, kinds ...string) url.Values {
	out := url.Values{}
	for k, l := range v {
		out[k] = slices.Clone(l)
	}
	if kinds == nil {
		kinds = mail.ArchiveKinds
	}
	out["types"] = kinds
	return out
}

// The section, as Classic's Importer/Exporter: the folders of every kind, the data types, the period
// and the search under « Paramètres avancés », the import's limit and its duplicates.
func TestArchiveSection(t *testing.T) {
	_, h := archiveServer(t, nil, 0)
	_, page := get(t, h, "/ng/reglages/archive", nil)
	for _, want := range []string{`href="/ng/reglages/archive" aria-current="page"`, "<span>Importer/Exporter</span>",
		`<form class="carte" id="exporter" method="get" action="/ng/reglages/archive/exporter">`,
		`<option value="" selected>Tout le compte</option>`, `>Boîte de réception</option>`, `>Contacts</option>`, `>Fichiers</option>`,
		`name="types" value="message,conversation" checked> Courrier`, `name="types" value="document" checked> Fichiers`,
		`name="du" value=""`, `name="requete"`, `name="sans-meta" value="1">`,
		`id="importer" method="post" action="/ng/reglages/archive/importer"`, `data-max="2147483648"`, `jusqu’à 2,0 Go`,
		`name="doublons" value="" checked`, `name="doublons" value="reset"`, `id="import-confirmer-bloc" hidden`} {
		if !strings.Contains(page, want) {
			t.Errorf("absent : %s", want)
		}
	}
	if strings.Contains(page, ">Corbeille</option>") {
		t.Error("la corbeille ne s’exporte pas d’ici")
	}
	// A class of service that forbids the export, and asks for a period: the form says so.
	account, h := archiveServer(t, nil, 0)
	account.LimitExport(30, false)
	if _, page := get(t, h, "/ng/reglages/archive", nil); !strings.Contains(page, "limite un export à 30 jours") || !strings.Contains(page, `<details class="archive-avance" open>`) {
		t.Error("limite de la classe de service")
	}
	account.LimitExport(0, true)
	if _, page := get(t, h, "/ng/reglages/archive", nil); strings.Contains(page, `id="exporter"`) || !strings.Contains(page, `id="importer"`) {
		t.Error("export interdit : le formulaire reste")
	}
	if res, page := get(t, h, "/ng/reglages/archive/exporter?"+allKinds.Encode(), nil); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(page, "ne permet pas d’exporter") {
		t.Errorf("export interdit : %d", res.StatusCode)
	}
	// Neither: the section says so, and an import sent anyway is refused.
	account.ForbidImport()
	if _, page := get(t, h, "/ng/reglages/archive", nil); strings.Contains(page, `id="importer"`) || !strings.Contains(page, "ne permet ni d’exporter ni d’importer") {
		t.Error("ni export ni import : la section ne le dit pas")
	}
	if res, body := postArchive(t, h, allKinds, tgzOf(t, map[string]string{"a.eml": "x"}), nil); res.StatusCode != http.StatusForbidden || !strings.Contains(body, "ne permet pas d’importer") {
		t.Errorf("import interdit : %d %q", res.StatusCode, body)
	}
}

func TestExportArchive(t *testing.T) {
	_, h := archiveServer(t, nil, 0)
	res, body := get(t, h, "/ng/reglages/archive/exporter?"+allKinds.Encode(), nil)
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "application/x-compressed-tar" ||
		res.Header.Get("Content-Disposition") != `attachment; filename=compte-2026-11-04.tgz` {
		t.Fatalf("export : %d %v", res.StatusCode, res.Header)
	}
	names := entriesOf(t, []byte(body))
	has := func(prefix, suffix string) bool {
		return slices.ContainsFunc(names, func(n string) bool { return strings.HasPrefix(n, prefix) && strings.HasSuffix(n, suffix) })
	}
	if !has("Inbox/", ".eml") || !has("Contacts/", ".vcf") || !has("", "agenda.ics") || has("Trash/", "") {
		t.Fatalf("entrées : %v", names)
	}
	// One kind, one folder: the contacts of the address book alone, named after it.
	q := withKinds(url.Values{"dossier": {mail.AddressBookContacts}}, "contact")
	res, body = get(t, h, "/ng/reglages/archive/exporter?"+q.Encode(), nil)
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Disposition") != `attachment; filename=Contacts-2026-11-04.tgz` {
		t.Fatalf("carnet : %d %v", res.StatusCode, res.Header)
	}
	if names := entriesOf(t, []byte(body)); len(names) != 1 || names[0] != "Contacts/contacts.vcf" {
		t.Errorf("carnet : %v", names)
	}
	// A period, in the account's days: the mail of those days only.
	all := len(slices.DeleteFunc(slices.Clone(names), func(n string) bool { return !strings.HasSuffix(n, ".eml") }))
	q = withKinds(url.Values{"du": {"2026-11-04"}, "au": {"2026-11-04"}}, "message,conversation")
	res, body = get(t, h, "/ng/reglages/archive/exporter?"+q.Encode(), nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("période : %d %.300s", res.StatusCode, body)
	}
	if today := entriesOf(t, []byte(body)); len(today) == 0 || len(today) >= all && all > 0 {
		t.Errorf("période : %d messages sur %d", len(today), all)
	}
	// Refused, with the form as typed.
	for _, c := range []struct {
		q    url.Values
		says string
	}{
		{url.Values{"requete": {"facture"}}, "Cochez au moins un type"},
		{withKinds(url.Values{"dossier": {"999999"}}), "Ce dossier n’existe plus"},
		{withKinds(url.Values{"du": {"04/11/2026"}}), "premier jour au format"},
		{withKinds(url.Values{"du": {"2026-11-05"}, "au": {"2026-11-04"}}), "vient avant le premier"},
		{withKinds(url.Values{"requete": {"aucunmotdecegenre"}}), "Rien à exporter avec ces choix."},
	} {
		res, page := get(t, h, "/ng/reglages/archive/exporter?"+c.q.Encode(), nil)
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(page, `class="erreur" role="alert"`) || !strings.Contains(page, c.says) ||
			!strings.Contains(page, `<details class="archive-avance" open>`) || !strings.Contains(page, `value="`+c.q.Get("requete")+`"`) {
			t.Errorf("%v : %d %.200s", c.q, res.StatusCode, page)
		}
	}
	_, page := get(t, h, "/ng/reglages/archive/exporter?"+url.Values{"requete": {"x"}, "types": {"contact"}, "dossier": {"7"}}.Encode(), nil)
	export, _, _ := strings.Cut(page, `id="importer"`)
	if !strings.Contains(export, `<option value="7" selected>`) || !strings.Contains(export, `value="contact" checked`) || strings.Contains(export, `value="task" checked`) {
		t.Error("le formulaire ne garde pas ses choix")
	}
}

// A class of service that limits exports (zimbraExportMaxDays): both days, and no more than the
// limit, the last one included, as the server counts.
func TestExportArchiveMaxDays(t *testing.T) {
	account, h := archiveServer(t, nil, 0)
	account.LimitExport(30, false)
	for q, ok := range map[string]bool{"": false, "du=2026-10-01": false, "au=2026-10-30": false,
		"du=2026-10-01&au=2026-10-30": true, "du=2026-10-01&au=2026-10-31": false} {
		res, page := get(t, h, "/ng/reglages/archive/exporter?"+allKinds.Encode()+"&"+q, nil)
		if got := res.StatusCode != http.StatusUnprocessableEntity; got != ok || !ok && !strings.Contains(page, "limite un export à 30 jours") {
			t.Errorf("%q : %d", q, res.StatusCode)
		}
	}
}

// What the demo server receives, and what it answers.
type archiveStore struct {
	*demo.Store
	got      *mail.ArchiveImport
	read     *int
	warnings []mail.ImportWarning
	err      error
}

func (a archiveStore) ImportArchive(ctx context.Context, i mail.ArchiveImport, archive io.Reader) ([]mail.ImportWarning, error) {
	*a.got = i
	body, _ := io.ReadAll(archive)
	*a.read = len(body)
	if a.err != nil || a.warnings != nil {
		return a.warnings, a.err
	}
	return a.Store.ImportArchive(ctx, i, bytes.NewReader(body))
}

func TestImportArchive(t *testing.T) {
	account, h := archiveServer(t, nil, 0)
	before, _ := account.Search(t.Context(), "", 1<<20)
	contacts := len(contactsOf(t, account, mail.AddressBookContacts))
	archive := tgzOf(t, map[string]string{
		"Inbox/1.eml":         "From: Léa Martin <lea@ailleurs.invalid>\r\nSubject: =?utf-8?q?Re=C3=A7u?=\r\nMessage-ID: <a1@ailleurs.invalid>\r\nDate: Mon, 02 Nov 2026 10:00:00 +0100\r\n\r\nBonjour,\r\n\r\nÀ bientôt.\r\n",
		"Inbox/1.eml.meta":    "{}",
		"Contacts/c.vcf":      "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:Paul Ailleurs\r\nEMAIL:paul@ailleurs.invalid\r\nEND:VCARD\r\n",
		"Contacts/vide.vcf":   "rien",
		"Briefcase/note.txt":  "une note",
		"__MACOSX/._note.txt": "x",
	})
	res, body := postArchive(t, h, allKinds, archive, nil)
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("import : %d %s", res.StatusCode, body)
	}
	var a importAnswer
	if err := json.Unmarshal([]byte(body), &a); err != nil || a.Message != "Import terminé, avec un avertissement :" ||
		len(a.Warnings) != 1 || a.Warnings[0] != "Contacts/vide.vcf : aucune fiche de contact lisible" {
		t.Fatalf("réponse : %s", body)
	}
	after, _ := account.Search(t.Context(), "", 1<<20)
	if len(after) != len(before)+1 || after[0].Subject != "Reçu" || after[0].FolderID != mail.FolderInbox {
		t.Errorf("message : %d → %d %+v", len(before), len(after), after[0])
	}
	if n := len(contactsOf(t, account, mail.AddressBookContacts)); n != contacts+1 {
		t.Errorf("contacts : %d → %d", contacts, n)
	}
	// Again: the message already there is skipped (« Ignorer »).
	if res, body := postArchive(t, h, allKinds, archive, nil); res.StatusCode != http.StatusOK {
		t.Fatalf("second import : %d %s", res.StatusCode, body)
	}
	if again, _ := account.Search(t.Context(), "", 1<<20); len(again) != len(after) {
		t.Errorf("doublon importé : %d → %d", len(after), len(again))
	}
}

// What the front checks before the server reads a byte, and what it passes on.
func TestImportArchiveChecks(t *testing.T) {
	var got mail.ArchiveImport
	var read int
	var answer []mail.ImportWarning
	var failure error
	_, h := archiveServer(t, func(s *demo.Store) mail.Store {
		return archiveStore{Store: s, got: &got, read: &read, warnings: answer, err: failure}
	}, 1000)
	archive := tgzOf(t, map[string]string{"Inbox/1.eml": "Subject: x\r\n\r\ny"})
	// Passed on as it is: the folder, the chosen types, the duplicates, its length.
	res, body := postArchive(t, h, url.Values{"dossier": {"7"}, "types": {"contact", "task"}, "doublons": {"modify"}}, archive, nil)
	if res.StatusCode != http.StatusOK || got.Folder != "7" || !slices.Equal(got.Types, []string{"contact", "task"}) ||
		got.Duplicates != mail.DuplicatesModify || got.Size != int64(len(archive)) || read != len(archive) {
		t.Fatalf("transmis : %d %s %+v %d", res.StatusCode, body, got, read)
	}
	// All the types are none, so that the server also takes folders and tags.
	if postArchive(t, h, withKinds(url.Values{}), archive, nil); got.Types != nil {
		t.Errorf("tous les types : %v", got.Types)
	}
	big := append(slices.Clone(archive), make([]byte, 1000)...)
	for _, c := range []struct {
		name    string
		q       url.Values
		body    []byte
		headers map[string]string
		code    int
		says    string
	}{
		{"sans jeton", url.Values{}, archive, map[string]string{"X-CSRF-Token": ""}, http.StatusForbidden, "CSRF"},
		{"formulaire", url.Values{}, archive, map[string]string{"Content-Type": "multipart/form-data; boundary=x"}, http.StatusUnsupportedMediaType, "avec JavaScript"},
		{"trop gros", url.Values{}, big, nil, http.StatusRequestEntityTooLarge, "dépasse 0 Ko, la limite"},
		{"vide", url.Values{}, nil, nil, http.StatusLengthRequired, "doit être connue"},
		{"pas gzip", url.Values{}, []byte("PK\x03\x04 un zip"), nil, http.StatusUnprocessableEntity, "n’est pas une archive .tgz"},
		{"dossier", url.Values{"dossier": {"999999"}}, archive, nil, http.StatusUnprocessableEntity, "n’existe plus"},
		{"aucun type", url.Values{"types": {"inconnu"}}, archive, nil, http.StatusUnprocessableEntity, "au moins un type"},
		{"doublons", url.Values{"doublons": {"tout"}}, archive, nil, http.StatusUnprocessableEntity, "déjà présents"},
		{"réinitialiser", url.Values{"doublons": {"reset"}}, archive, nil, http.StatusUnprocessableEntity, "confirme la réinitialisation"},
	} {
		got, read = mail.ArchiveImport{}, -1
		q := c.q
		if q.Get("types") == "" {
			q = withKinds(q)
		}
		res, body := postArchive(t, h, q, c.body, c.headers)
		if res.StatusCode != c.code || !strings.Contains(body, c.says) || read != -1 {
			t.Errorf("%s : %d %q, lu %d", c.name, res.StatusCode, body, read)
		}
	}
	if res, _ := postArchive(t, h, withKinds(url.Values{"doublons": {"reset"}, "confirmer": {"1"}}), archive, nil); res.StatusCode != http.StatusOK || got.Duplicates != mail.DuplicatesReset {
		t.Errorf("réinitialiser confirmé : %d %+v", res.StatusCode, got)
	}
}

// What the server says comes back in French, counted beyond fifty; its refusals are said too.
func TestImportArchiveAnswers(t *testing.T) {
	var many []mail.ImportWarning
	for i := range 52 {
		many = append(many, mail.ImportWarning{Code: "formatter.MISSING_META", Path: "Inbox/" + strconv.Itoa(i) + ".eml"})
	}
	many = append(many, mail.ImportWarning{Code: "service.FAILURE", Message: "system failure: disk"})
	a := answerOfImport(french, many)
	if a.Message != "Import terminé, avec 53 avertissements :" || len(a.Warnings) != 51 || a.Warnings[0] != "Inbox/0.eml : la description de l’élément manque dans l’archive" ||
		a.Warnings[50] != "… et 3 autres, dans le journal du serveur." {
		t.Errorf("%s %d %q", a.Message, len(a.Warnings), a.Warnings[50])
	}
	if w := importWarningText(french, many[52]); w != "system failure: disk" {
		t.Errorf("message du serveur : %q", w)
	}
	if a := answerOfImport(french, nil); a.Message != "Import terminé." || a.Warnings == nil || a.Stopped {
		t.Errorf("sans avertissement : %+v", a)
	}
	// The quota stops the import: said first, the rest listed.
	stopped := answerOfImport(french, []mail.ImportWarning{{Code: "formatter.MISSING_META", Path: "a.eml"}, {Code: mail.CodeQuota, Message: "mailbox exceeded quota"}})
	if !stopped.Stopped || !strings.HasPrefix(stopped.Message, "Import interrompu : le compte a atteint son quota.") || stopped.Warnings[1] != "le compte a atteint son quota" {
		t.Errorf("quota : %+v", stopped)
	}
	archive := tgzOf(t, map[string]string{"a.eml": "x"})
	for err, says := range map[error]string{mail.ErrUnreadable: "n’a pas pu lire cette archive", mail.ErrSession: "session a expiré",
		errors.New("zimbra : import : HTTP 500"): "Une partie a pu l’être"} {
		var got mail.ArchiveImport
		var read int
		_, h := archiveServer(t, func(s *demo.Store) mail.Store { return archiveStore{Store: s, got: &got, read: &read, err: err} }, 0)
		if res, body := postArchive(t, h, allKinds, archive, nil); res.StatusCode < 400 || !strings.Contains(body, says) {
			t.Errorf("%v : %d %q", err, res.StatusCode, body)
		}
	}
}

func contactsOf(t *testing.T, s *demo.Store, book string) []mail.Contact {
	t.Helper()
	l, err := s.ListContacts(t.Context(), book, "", 0, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// The answer of an import and the refusals of an export read in English too.
func TestArchiveInEnglish(t *testing.T) {
	a := answerOfImport(english, []mail.ImportWarning{{Code: "formatter.MISSING_META", Path: "a.eml"}, {Code: mail.CodeQuota}})
	if !strings.HasPrefix(a.Message, "Import stopped: the account has reached its quota.") {
		t.Errorf("%q", a.Message)
	}
	if got := importWarningText(english, mail.ImportWarning{Code: "formatter.MISSING_META", Path: "a.eml"}); got != "a.eml: the description of the item is missing from the archive" {
		t.Errorf("%q", got)
	}
	_, why := exportOfForm(english, url.Values{"types": {}}, mail.ArchiveRights{}, nil, time.UTC)
	if why != "Tick at least one type of data." {
		t.Errorf("%q", why)
	}
}
