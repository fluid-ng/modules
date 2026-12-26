// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// postICS sends a file to a calendar's import, as the agenda's hidden form does.
func postICS(t *testing.T, h http.Handler, calendar, content string, csrf bool) *httptest.ResponseRecorder {
	t.Helper()
	var b bytes.Buffer
	m := multipart.NewWriter(&b)
	if csrf {
		_ = m.WriteField("csrf", tokenTest)
	}
	f, _ := m.CreateFormFile("fichier", "x.ics")
	_, _ = f.Write([]byte(content))
	m.Close()
	r := httptest.NewRequest(http.MethodPost, "/ng/agenda/a/"+calendar+"/import", &b)
	r.Header.Set("Content-Type", m.FormDataContentType())
	if csrf {
		r.Header.Set("X-CSRF-Token", tokenTest)
		r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

const icsTwoOfThree = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\n" +
	"BEGIN:VEVENT\r\nUID:a@ailleurs\r\nSUMMARY:Comité\\, budget\r\nDTSTART;TZID=Europe/Paris:20261110T140000\r\nDTEND;TZID=Europe/Paris:20261110T153000\r\nLOCATION:Salle\r\n  Monet\r\nEND:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nUID:b@ailleurs\r\nSUMMARY:Séminaire\r\nDTSTART;VALUE=DATE:20261112\r\nDTEND;VALUE=DATE:20261114\r\nEND:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nUID:c@ailleurs\r\nDTSTART:20261113T090000Z\r\nEND:VEVENT\r\n" +
	"END:VCALENDAR\r\n"

// Classic's export and import of a calendar (ZmImportExportController): an own calendar offers
// both; the file comes under its name; the import says what it took, and a second one doubles
// nothing.
func TestCalendarICS(t *testing.T) {
	account, h := serverAccount(t)
	_, body := get(t, h, "/ng/palette?mode=dossier&dossier=10", nil)
	if !strings.Contains(body, `href="/ng/agenda/a/10/export.ics"`) || !strings.Contains(body, `data-action="agenda-importer" data-id="10"`) {
		t.Fatalf("actions :\n%s", body)
	}
	if _, body = get(t, h, "/ng/agenda", nil); !strings.Contains(body, `<form id="import-ics" method="post" enctype="multipart/form-data" hidden><input type="hidden" name="csrf" value="`) {
		t.Error("pas de formulaire d'import")
	}
	res, body := get(t, h, "/ng/agenda/a/258/export.ics", nil)
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/calendar") ||
		res.Header.Get("Content-Disposition") != `attachment; filename*=utf-8''%C3%89quipe.ics` || !strings.Contains(body, "BEGIN:VCALENDAR") {
		t.Errorf("export : %d %v %.300q", res.StatusCode, res.Header, body)
	}
	if res, _ = get(t, h, "/ng/agenda/a/2/export.ics", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("un dossier de courrier exporté : %d", res.StatusCode)
	}
	if _, body = get(t, h, "/ng/palette?mode=dossier&dossier=2", nil); strings.Contains(body, "Exporter (.ics)") {
		t.Error("la boîte de réception n'est pas un agenda")
	}
	if err := account.CreateCalendar(t.Context(), "Ancien", "rose"); err != nil {
		t.Fatal(err)
	}
	cals, _ := account.Calendars(t.Context())
	old := cals[len(cals)-1]
	if err := account.ActFolder(t.Context(), old.ID, mail.FolderTrash); err != nil || old.Name != "Ancien" {
		t.Fatal(old, err)
	}
	if res, _ = get(t, h, "/ng/agenda/a/"+old.ID+"/export.ics", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("un agenda dans la corbeille exporté : %d", res.StatusCode)
	}

	events := func() []mail.Event {
		l, _ := account.Events(t.Context(), []mail.Folder{{ID: "258"}}, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
		return l
	}
	before := len(events())
	w := postICS(t, h, "258", icsTwoOfThree, true)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/ng/agenda?importes=2&sur=3&existants=0&refuses=1" {
		t.Fatalf("import : %d %q", w.Code, w.Header().Get("Location"))
	}
	var comite, seminaire *mail.Event
	for _, e := range events() {
		switch e.Title {
		case "Comité, budget":
			comite = &e
		case "Séminaire":
			seminaire = &e
		}
	}
	if comite == nil || !comite.Start.Equal(time.Date(2026, 11, 10, 13, 0, 0, 0, time.UTC)) || comite.Location != "Salle Monet" {
		t.Errorf("comité : %+v", comite)
	}
	if seminaire == nil || !seminaire.WholeDay {
		t.Errorf("séminaire : %+v", seminaire)
	}
	if w = postICS(t, h, "258", icsTwoOfThree, true); w.Code != http.StatusSeeOther || len(events()) != before+2 {
		t.Errorf("second import : %d, %d événements au lieu de %d", w.Code, len(events()), before+2)
	}
	if _, body = get(t, h, "/ng/agenda?importes=2&sur=3", nil); !strings.Contains(body, `<p class="confirme bandeau-haut" role="status">2 événements importés sur 3 : le serveur a laissé les autres de côté.</p>`) {
		t.Error("l'import doit dire ce qu'il a fait")
	}
	// Events the account already had are said apart from those the server refused.
	if _, body = get(t, h, "/ng/agenda?importes=2&sur=5&existants=2&refuses=1", nil); !strings.Contains(body, `<p class="confirme bandeau-haut" role="status">2 événements importés sur 5 : 2 déjà au compte, 1 non importé.</p>`) {
		t.Error("l'import doit dire ce qu'il a déjà")
	}

	if w = postICS(t, h, "258", "BEGIN:VCARD\r\nFN:Anne\r\nEND:VCARD\r\n", true); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "pas un agenda") {
		t.Errorf("une carte vCard : %d %q", w.Code, w.Body.String())
	}
	if w = postICS(t, h, "258", "BEGIN:VCALENDAR\r\n"+strings.Repeat("X", maxImport), true); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "trop volumineux") {
		t.Errorf("trop gros : %d", w.Code)
	}
	if w = postICS(t, h, "258", icsTwoOfThree, false); w.Code != http.StatusForbidden {
		t.Errorf("sans jeton : %d", w.Code)
	}
	if w = postICS(t, h, "2", icsTwoOfThree, true); w.Code != http.StatusNotFound {
		t.Errorf("dans la boîte de réception : %d", w.Code)
	}
}

func TestCalendarOwn(t *testing.T) {
	own := mail.Folder{ID: "258", View: "appointment"}
	if !calendarOwn(own) {
		t.Error("un agenda à soi")
	}
	for _, f := range []mail.Folder{{View: "contact"}, {View: "appointment", Trash: true}, {View: "appointment", Share: true}, {View: "appointment", Link: true}, {View: "appointment", IsTag: true}} {
		if calendarOwn(f) {
			t.Errorf("%+v", f)
		}
	}
}

func TestImportDone(t *testing.T) {
	for _, c := range []struct {
		res  mail.CalendarImport
		want string
	}{{mail.CalendarImport{}, "Ce fichier ne contient aucun événement."}, {mail.CalendarImport{Total: 1, Taken: 1}, "1 événement importé."},
		{mail.CalendarImport{Total: 3, Taken: 3}, "3 événements importés."},
		{mail.CalendarImport{Total: 2, Taken: 1, Refused: 1}, "1 événement importé sur 2 : le serveur a laissé les autres de côté."},
		{mail.CalendarImport{Total: 3, Taken: 0, Existing: 3}, "0 événement importé sur 3 : 3 déjà au compte."},
		{mail.CalendarImport{Total: 5, Taken: 2, Existing: 2, Refused: 1}, "2 événements importés sur 5 : 2 déjà au compte, 1 non importé."}} {
		if got := importDone(french, c.res); got != c.want {
			t.Errorf("%+v : %q", c.res, got)
		}
	}
}

// The page of an error says that what was asked for may have been deleted or moved only when it is not found: a refusal with its reason
// says the reason alone.
func TestErrorPageFooter(t *testing.T) {
	_, h := serverAccount(t)
	res, body := get(t, h, "/ng/agenda/a/inconnu/export.ics", nil)
	if res.StatusCode != http.StatusNotFound || !strings.Contains(body, "Il a peut-être été supprimé ou déplacé depuis.") {
		t.Errorf("a calendar that is not there: %d %.300q", res.StatusCode, body)
	}
	w := postICS(t, h, "258", "not a calendar", true)
	if w.Code != http.StatusUnprocessableEntity || strings.Contains(w.Body.String(), "supprimé ou déplacé") || !strings.Contains(w.Body.String(), "Ce fichier n’est pas un agenda") {
		t.Errorf("a refusal with its reason: %d %.400q", w.Code, w.Body.String())
	}
}
