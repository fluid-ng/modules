// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// An invitation with its files, as GetMsg gives it: the description, the iCalendar part, and the
// attachments, one of them nested.
func cardWithFiles() func(map[string]any) any {
	return fixed(map[string]any{"m": []any{map[string]any{"id": "500-499", "inv": []any{map[string]any{"comp": []any{seriesClassic()}}},
		"mp": []any{map[string]any{"ct": "multipart/mixed", "part": "TEXT", "mp": []any{
			map[string]any{"ct": "multipart/alternative", "part": "1", "mp": []any{
				map[string]any{"ct": "text/plain", "part": "1.1", "content": "Ordre du jour"},
				map[string]any{"ct": "text/calendar", "part": "1.2"}}},
			map[string]any{"ct": "application/pdf", "part": "2", "cd": "attachment", "filename": "plan.pdf", "s": 2048},
			map[string]any{"ct": "multipart/mixed", "part": "3", "mp": []any{
				map[string]any{"ct": "Image/PNG", "part": "3.1", "cd": "attachment", "filename": "salle.png", "s": 10}}}}}}}}})
}

func TestEventReadsAttachments(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "GetMsg": cardWithFiles()})
	e, err := s.Event(ctxSession, "500-499", "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range e.Attachments {
		got = append(got, a.Part+" "+a.Name+" "+a.Type)
	}
	if want := []string{"2 plan.pdf application/pdf", "3.1 salle.png image/png"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	// The invitation read: the series', or the one the date names, whose folder the record says.
	if e.Read != "500-499" {
		t.Errorf("lu : %q", e.Read)
	}
	other := "7b9f2f7b-69bf-4b03-8744-3d6df5e84e26:258-257"
	if d, err := s.Event(ctxSession, "500-499", "20261109T080000Z|"+other); err != nil || d.ID != "500-499" || d.Read != other {
		t.Errorf("la date nommant son invitation : %v %+v", err, d)
	}
}

// Created with files, as Classic sends them: the uploads in aid, a mail's parts in mp; with none,
// no attach at all.
func TestCreateEventAttaches(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "CreateAppointment": fixed(map[string]any{})})
	paris, _ := time.LoadLocation("Europe/Paris")
	e := mail.Event{Title: "Comité", CalendarID: "10", Start: time.Date(2026, 11, 5, 10, 0, 0, 0, paris), End: time.Date(2026, 11, 5, 11, 0, 0, 0, paris),
		Files: []string{"u1", "u2"}, Reuse: []mail.Reuse{{Msg: "712", Part: "2"}}, ReuseSet: true}
	if err := s.CreateEvent(ctxSession, e); err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(t, f.last("CreateAppointment").Body["m"].(map[string]any)["attach"]); got != `{"aid":"u1,u2","mp":[{"mid":"712","part":"2"}]}` {
		t.Errorf("%s", got)
	}
	e.Files, e.Reuse = nil, nil
	if err := s.CreateEvent(ctxSession, e); err != nil {
		t.Fatal(err)
	}
	if m := f.last("CreateAppointment").Body["m"].(map[string]any); m["attach"] != nil {
		t.Errorf("rien à joindre : %v", m["attach"])
	}
}

// Edited from the form, the record keeps the files left ticked, its own cited by its invitation,
// and adds the uploads; with none ticked, it has none left.
func TestEditChosenAttachments(t *testing.T) {
	for _, c := range []struct {
		files []string
		reuse []mail.Reuse
		want  string
	}{
		{nil, []mail.Reuse{{Part: "3.1"}}, `{"mp":[{"mid":"500-499","part":"3.1"}]}`},
		{[]string{"u1"}, []mail.Reuse{{Part: "2"}, {Msg: "712", Part: "2"}}, `{"aid":"u1","mp":[{"mid":"500-499","part":"2"},{"mid":"712","part":"2"}]}`},
		{[]string{"u1"}, nil, `{"aid":"u1"}`},
		{nil, nil, ""},
	} {
		s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "ModifyAppointment": fixed(map[string]any{}), "GetMsg": cardWithFiles()})
		e, err := s.Event(ctxSession, "500-499", "")
		if err != nil {
			t.Fatal(err)
		}
		e.Files, e.Reuse, e.ReuseSet = c.files, c.reuse, true
		if err := s.EditEvent(ctxSession, *e); err != nil {
			t.Fatal(err)
		}
		// With nothing, no attach at all: not even a null.
		got, sent := f.last("ModifyAppointment").Body["m"].(map[string]any)["attach"]
		if sent != (c.want != "") || sent && mustJSON(t, got) != c.want {
			t.Errorf("%v %v : %v %v", c.files, c.reuse, sent, got)
		}
	}
}

// A date modified in a series has its own invitation, and its files are downloaded from it.
func TestEventAttachmentOfException(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query().Get("id")+"/"+r.URL.Query().Get("part"))
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", `attachment; filename="plan.pdf"`)
		_, _ = w.Write([]byte("%PDF"))
	}))
	defer srv.Close()
	s := New(NewClient(srv.URL))
	for _, occurrence := range []string{"", "20261109T090000Z", "20261111T090000Z|502-501"} {
		p, err := s.EventAttachment(ctxSession, "500-499", occurrence, "2")
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := io.ReadAll(p.Body); string(b) != "%PDF" || p.Name != "plan.pdf" {
			t.Errorf("%+v", p)
		}
		_ = p.Body.Close()
	}
	if want := []string{"500-499/2", "500-499/2", "502-501/2"}; !slices.Equal(queries, want) {
		t.Errorf("%q", queries)
	}
}

// An optional participant goes as Classic writes one: role OPT; the others stay REQ.
func TestCreateEventOptional(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "CreateAppointment": fixed(map[string]any{})})
	paris, _ := time.LoadLocation("Europe/Paris")
	e := mail.Event{Title: "Revue", CalendarID: "10", Start: time.Date(2026, 11, 5, 10, 0, 0, 0, paris), End: time.Date(2026, 11, 5, 11, 0, 0, 0, paris),
		Participants: []mail.Participant{{Email: "anne@exemple.test"}, {Email: "bob@exemple.test", Optional: true}}}
	if err := s.CreateEvent(ctxSession, e); err != nil {
		t.Fatal(err)
	}
	comp := f.last("CreateAppointment").Body["m"].(map[string]any)["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
	at := comp["at"].([]any)
	if at[0].(map[string]any)["role"] != "REQ" || at[1].(map[string]any)["role"] != "OPT" || at[1].(map[string]any)["a"] != "bob@exemple.test" {
		t.Errorf("%v", at)
	}
}
