// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Classic's export address, and the import: the file uploaded, then ImportAppointments into the
// calendar, whose answer says how many events the file held and how many were taken.
func TestCalendarICS(t *testing.T) {
	var asked map[string]any
	var exported, uploaded string
	f := &falseZimbra{t: t, responses: map[string]func(map[string]any) any{
		"ImportAppointments": func(body map[string]any) any {
			asked = body
			return map[string]any{"appt": []any{map[string]any{"ids": "301-300,303-302", "n": 3}}}
		},
	}}
	mux := http.NewServeMux()
	mux.Handle("/service/soap/", f)
	mux.HandleFunc("/service/home/~/", func(w http.ResponseWriter, r *http.Request) {
		exported = r.URL.RawQuery
		w.Header().Set("Content-Type", "text/calendar")
		_, _ = io.WriteString(w, "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n")
	})
	mux.HandleFunc("/service/upload", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		uploaded = r.Header.Get("Content-Type") + " " + string(b)
		_, _ = io.WriteString(w, `200,'null',[{"aid":"up:1"}]`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	s := New(NewClient(srv.URL))

	p, err := s.ExportCalendar(ctxSession, "258")
	if err != nil {
		t.Fatal(err)
	}
	p.Body.Close()
	if exported != "auth=co&fmt=ics&icalAttach=inline&id=258" {
		t.Errorf("export : %q", exported)
	}
	taken, total, err := s.ImportCalendar(ctxSession, "258", []byte("BEGIN:VCALENDAR"))
	if err != nil || taken != 2 || total != 3 {
		t.Errorf("import : %d sur %d, %v", taken, total, err)
	}
	if uploaded != "text/calendar BEGIN:VCALENDAR" || asked["l"] != "258" || asked["ct"] != "ics" || asked["content"].(map[string]any)["aid"] != "up:1" {
		t.Errorf("dépôt %q, demande %v", uploaded, asked)
	}
	f.responses["ImportAppointments"] = fixed(map[string]any{"appt": []any{map[string]any{"n": 1}}})
	if taken, total, err = s.ImportCalendar(ctxSession, "258", nil); err != nil || taken != 0 || total != 1 {
		t.Errorf("rien pris : %d sur %d, %v", taken, total, err)
	}
	f.responses["ImportAppointments"] = fixed(map[string]any{})
	if taken, total, err = s.ImportCalendar(ctxSession, "258", nil); err != nil || taken != 0 || total != 0 {
		t.Errorf("réponse vide : %d sur %d, %v", taken, total, err)
	}
}
