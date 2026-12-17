// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// taskWithFiles is a task's invitation with its files, as GetMsg gives it: the notes, the
// iCalendar part, and two attachments.
func taskWithFiles() map[string]func(map[string]any) any {
	comp := map[string]any{"name": "Rapport", "status": "NEED", "percentComplete": "0", "allDay": true, "e": []any{map[string]any{"d": "20261105"}}}
	h := cardTask(comp)
	h["GetMsg"] = fixed(map[string]any{"m": []any{map[string]any{"id": "500-499", "inv": []any{map[string]any{"comp": []any{comp}}},
		"mp": []any{map[string]any{"ct": "multipart/mixed", "part": "TEXT", "mp": []any{
			map[string]any{"ct": "multipart/alternative", "part": "1", "mp": []any{
				map[string]any{"ct": "text/plain", "part": "1.1", "content": "Notes"},
				map[string]any{"ct": "text/calendar", "part": "1.2"}}},
			map[string]any{"ct": "application/pdf", "part": "2", "cd": "attachment", "filename": "plan.pdf", "s": 2048},
			map[string]any{"ct": "text/plain", "part": "3", "cd": "attachment", "filename": "chiffres.txt", "s": 10}}}}}}})
	return h
}

// attachSent is the attach a write sent, and whether it sent one.
func attachSent(t *testing.T, f *falseZimbra, op string) (string, bool) {
	t.Helper()
	a, sent := f.last(op).Body["m"].(map[string]any)["attach"]
	if !sent {
		return "", false
	}
	return mustJSON(t, a), true
}

func TestTaskReadsAttachments(t *testing.T) {
	s, _ := mount(t, taskWithFiles())
	x, err := s.Task(ctxSession, "500-499")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range x.Attachments {
		got = append(got, a.Part+" "+a.Name+" "+a.Type)
	}
	if want := []string{"2 plan.pdf application/pdf", "3 chiffres.txt text/plain"}; !slices.Equal(got, want) || x.Description != "Notes" {
		t.Errorf("%q %q", got, x.Description)
	}
}

// Created with files, as Classic sends them: the uploads in aid, a mail's parts in mp, by the
// mail; with none, no attach at all.
func TestCreateTaskAttaches(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "CreateTask": fixed(map[string]any{"invId": "500-499"})})
	x := mail.Task{ListID: "15", Title: "Valider la facture", Status: mail.StatusToDo, Priority: mail.PriorityNormal,
		Files: []string{"u1", "u2"}, Reuse: []mail.Reuse{{Msg: "712", Part: "2"}, {Msg: "712", Part: "3"}}, ReuseSet: true}
	if _, err := s.CreateTask(ctxSession, x); err != nil {
		t.Fatal(err)
	}
	if got, _ := attachSent(t, f, "CreateTask"); got != `{"aid":"u1,u2","mp":[{"mid":"712","part":"2"},{"mid":"712","part":"3"}]}` {
		t.Errorf("%s", got)
	}
	x.Files, x.Reuse = nil, []mail.Reuse{{Msg: "712", Part: "2"}}
	if _, err := s.CreateTask(ctxSession, x); err != nil {
		t.Fatal(err)
	}
	if got, _ := attachSent(t, f, "CreateTask"); got != `{"mp":[{"mid":"712","part":"2"}]}` {
		t.Errorf("une pièce du mail seule : %s", got)
	}
	x.Reuse = nil
	if _, err := s.CreateTask(ctxSession, x); err != nil {
		t.Fatal(err)
	}
	if got, sent := attachSent(t, f, "CreateTask"); sent {
		t.Errorf("rien à joindre : %s", got)
	}
}

// ModifyTask rebuilds the message from the request: without the form's choice, the task keeps its
// files, cited by its invitation; with it, those left ticked, the uploads and a mail's parts.
func TestEditTaskAttachments(t *testing.T) {
	for _, c := range []struct {
		files []string
		reuse []mail.Reuse
		set   bool
		want  string
	}{
		{nil, nil, false, `{"mp":[{"mid":"500-499","part":"2"},{"mid":"500-499","part":"3"}]}`},
		{nil, []mail.Reuse{{Part: "2"}, {Part: "3"}}, true, `{"mp":[{"mid":"500-499","part":"2"},{"mid":"500-499","part":"3"}]}`},
		{nil, []mail.Reuse{{Part: "3"}}, true, `{"mp":[{"mid":"500-499","part":"3"}]}`},
		{[]string{"u1"}, []mail.Reuse{{Part: "2"}, {Msg: "712", Part: "2"}}, true, `{"aid":"u1","mp":[{"mid":"500-499","part":"2"},{"mid":"712","part":"2"}]}`},
		{[]string{"u1"}, nil, true, `{"aid":"u1"}`},
		{nil, nil, true, ""},
	} {
		s, f := mount(t, taskWithFiles())
		x, err := s.Task(ctxSession, "500-499")
		if err != nil {
			t.Fatal(err)
		}
		x.Title = "Rapport annuel"
		x.Files, x.Reuse, x.ReuseSet = c.files, c.reuse, c.set
		if _, err := s.EditTask(ctxSession, *x); err != nil {
			t.Fatal(err)
		}
		// With nothing, no attach at all: not even a null.
		if got, sent := attachSent(t, f, "ModifyTask"); sent != (c.want != "") || got != c.want {
			t.Errorf("%v %v %v : %v %s", c.files, c.reuse, c.set, sent, got)
		}
	}
}

// Checked or reopened from the list, a task keeps its files; one without files gets no attach.
func TestCompleteTaskKeepsAttachments(t *testing.T) {
	s, f := mount(t, taskWithFiles())
	for _, done := range []bool{true, false} {
		if _, err := s.CompleteTask(ctxSession, "500-499", done); err != nil {
			t.Fatal(err)
		}
		if got, _ := attachSent(t, f, "ModifyTask"); got != `{"mp":[{"mid":"500-499","part":"2"},{"mid":"500-499","part":"3"}]}` {
			t.Errorf("%v : %s", done, got)
		}
	}
	s, f = mount(t, cardTask(map[string]any{"name": "Rapport", "status": "NEED"}))
	if _, err := s.CompleteTask(ctxSession, "500-499", true); err != nil {
		t.Fatal(err)
	}
	if got, sent := attachSent(t, f, "ModifyTask"); sent {
		t.Errorf("sans pièce : %s", got)
	}
}

// A task's file is downloaded from its invitation, as an event's; in a share, its identifier
// carries the owner's account.
func TestTaskAttachment(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query().Get("id")+"/"+r.URL.Query().Get("part"))
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", `attachment; filename="plan.pdf"`)
		_, _ = w.Write([]byte("%PDF"))
	}))
	defer srv.Close()
	s := New(NewClient(srv.URL))
	for _, id := range []string{"500-499", "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee:500-499"} {
		p, err := s.TaskAttachment(ctxSession, id, "2")
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := io.ReadAll(p.Body); string(b) != "%PDF" || p.Name != "plan.pdf" {
			t.Errorf("%+v", p)
		}
		_ = p.Body.Close()
	}
	if want := []string{"500-499/2", "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee:500-499/2"}; !slices.Equal(queries, want) {
		t.Errorf("%q", queries)
	}
}
