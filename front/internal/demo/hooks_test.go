// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/blocks"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func hooksStore() *Store {
	s := New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	s.SetHookPause(0)
	return s
}

// invoke calls a point and reads its stream to the end: its blocks, and the error that ended it.
func invoke(s *Store, c mail.HookCall) ([]blocks.Block, error) {
	st, err := s.InvokeHook(context.Background(), c)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	var out []blocks.Block
	for {
		ev, err := st.Next(context.Background())
		switch {
		case err == io.EOF:
			return out, nil
		case err != nil:
			return out, err
		case ev.Block != nil:
			out = append(out, *ev.Block.(*blocks.Block))
		}
	}
}

func types(l []blocks.Block) []string {
	var t []string
	for _, b := range l {
		t = append(t, b.Type)
	}
	return t
}

func failureCode(err error) (int, string) {
	var f *mail.HookFailure
	if errors.As(err, &f) {
		return f.Status, f.Code
	}
	return 0, ""
}

// The points are those the account is offered: on a message, its actions and its panels; alone, the panels only; and a message that is not the
// account's is not one.
func TestDemoHooksOffered(t *testing.T) {
	s, ctx := hooksStore(), context.Background()
	on, err := s.Hooks(ctx, "Email", "31")
	if err != nil || len(on) != 4 {
		t.Fatalf("%v %v", on, err)
	}
	var pts []string
	for _, h := range on {
		pts = append(pts, h.Plugin+"/"+h.Hook+":"+h.Point)
	}
	if !slices.Contains(pts, "kanban/create-task:message.action") || !slices.Contains(pts, "notes/notes:panel") {
		t.Errorf("%v", pts)
	}
	alone, _ := s.Hooks(ctx, "", "")
	for _, h := range alone {
		if h.Point != mail.HookPanel {
			t.Errorf("alone, a panel only: %+v", h)
		}
	}
	if len(alone) != 3 {
		t.Errorf("%v", alone)
	}
	if _, err := s.Hooks(ctx, "Email", "nope"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a message that is not there: %v", err)
	}
	if l, err := s.Hooks(ctx, "Email", ""); err != nil || len(l) <= len(alone) {
		t.Errorf("a type without an id is what the type is offered, whichever message: %v %v", l, err)
	}
	if _, err := s.Hooks(ctx, "", "31"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("an id without a type: %v", err)
	}
	if l, err := s.Hooks(ctx, "Thread", "t1"); err != nil || len(l) != 0 {
		t.Errorf("a type the demo has no point for has none, and is not refused: %v %v", l, err)
	}
}

// The relay refuses what the contract says: a point that is not offered, another account, a message action with no message, a message that is not
// there.
func TestDemoHooksRefuse(t *testing.T) {
	s := hooksStore()
	for name, c := range map[string]struct {
		call   mail.HookCall
		status int
		code   string
	}{
		"a plugin that is not":  {mail.HookCall{Plugin: "evil", Hook: "x", AccountID: AccountID}, 404, mail.HookUnknown},
		"a hook that is not":    {mail.HookCall{Plugin: "kanban", Hook: "x", AccountID: AccountID}, 404, mail.HookUnknown},
		"another account":       {mail.HookCall{Plugin: "kanban", Hook: "create-task", AccountID: "A2", Type: "Email", ID: "31"}, 403, mail.HookNoAccount},
		"no message":            {mail.HookCall{Plugin: "kanban", Hook: "create-task", AccountID: AccountID}, 400, mail.HookBadRequest},
		"an id without a type":  {mail.HookCall{Plugin: "kanban", Hook: "board", AccountID: AccountID, ID: "31"}, 400, mail.HookBadRequest},
		"a type that is not":    {mail.HookCall{Plugin: "kanban", Hook: "board", AccountID: AccountID, Type: "Thread", ID: "t"}, 400, mail.HookBadRequest},
		"a form without action": {mail.HookCall{Plugin: "kanban", Hook: "create-task", AccountID: AccountID, Type: "Email", ID: "31", Form: map[string]string{"title": "x"}}, 400, mail.HookBadRequest},
		"a message not there":   {mail.HookCall{Plugin: "kanban", Hook: "create-task", AccountID: AccountID, Type: "Email", ID: "nope"}, 400, mail.HookBadRequest},
	} {
		_, err := invoke(s, c.call)
		if st, code := failureCode(err); st != c.status || code != c.code {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The kanban of § 6.1: a link to its page without the user's consent, then the form with the subject of the message, then the card.
func TestDemoKanbanTask(t *testing.T) {
	s, ctx := hooksStore(), context.Background()
	call := mail.HookCall{Plugin: "kanban", Hook: "create-task", AccountID: AccountID, Type: "Email", ID: "31"}
	first, err := invoke(s, call)
	if err != nil || !slices.Equal(types(first), []string{"text", "url"}) || first[1].URL != "https://kanban.example.com/oauth/start" {
		t.Fatalf("%+v %v", first, err)
	}
	form, err := invoke(s, call)
	if err != nil || !slices.Equal(types(form), []string{"form"}) {
		t.Fatalf("%+v %v", form, err)
	}
	m, _ := s.Message(ctx, "31")
	f := form[0]
	if f.Action != "/create" || f.Fields[0].Name != "title" || f.Fields[0].Value != m.Subject || m.Subject == "" {
		t.Errorf("the form is the subject's: %+v", f)
	}
	// Without a title, the form again.
	call.Action, call.Form = "/create", map[string]string{"title": "", "board": "inbox"}
	if again, err := invoke(s, call); err != nil || !slices.Equal(types(again), []string{"text", "form"}) || len(s.Cards()) != 0 {
		t.Errorf("%+v %v", again, err)
	}
	call.Form = map[string]string{"title": "Pay the invoice", "board": "projects", "due": "2026-12-31"}
	done, err := invoke(s, call)
	if err != nil || !slices.Equal(types(done), []string{"text", "url"}) || done[1].URL != "https://kanban.example.com/cards/1" {
		t.Fatalf("%+v %v", done, err)
	}
	if got := s.Cards(); len(got) != 1 || got[0] != "Pay the invoice|projects|2026-12-31|31" {
		t.Errorf("%v", got)
	}
	// The panel lists it, with a link to the message.
	panel, err := invoke(s, mail.HookCall{Plugin: "kanban", Hook: "board", AccountID: AccountID, Type: "Email", ID: "31"})
	if err != nil || panel[0].Type != blocks.List || panel[0].Items[1].Type != blocks.Link || panel[0].Items[1].Target != "31" ||
		panel[1].Type != blocks.Button || panel[1].Action != "/refresh" {
		t.Errorf("%+v %v", panel, err)
	}
	refs, _ := s.ResolveMessages(ctx, []string{"31", "nope"})
	if len(refs) != 1 || refs["31"].ID != "31" || refs["31"].FolderID == "" {
		t.Errorf("only the messages that are there: %+v", refs)
	}
	// A title that looks like Markdown is text in the panel.
	call.Form = map[string]string{"title": "[x](https://evil.example/) *a*"}
	if _, err := invoke(s, call); err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(s, mail.HookCall{Plugin: "kanban", Hook: "board", AccountID: AccountID}); err != nil {
		t.Errorf("a title that is Markdown does not make the panel refused: %v", err)
	}
}

// events reads a stream to its end: what it gave, and what ended it.
func events(t *testing.T, s *Store, c mail.HookCall) ([]mail.HookEvent, error) {
	t.Helper()
	st, err := s.InvokeHook(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var out []mail.HookEvent
	for {
		ev, err := st.Next(context.Background())
		if err != nil {
			if err == io.EOF {
				err = nil
			}
			return out, err
		}
		out = append(out, ev)
	}
}

func ask(q string) mail.HookCall {
	return mail.HookCall{Plugin: "assistant", Hook: "ask", Action: "/ask", Form: map[string]string{"q": q}}
}

// The assistant answers as a stream does: a chat, then the deltas that go on with it, then a link; the whole text is what the validator takes.
func TestDemoAssistantStreams(t *testing.T) {
	s := hooksStore()
	form, err := invoke(s, mail.HookCall{Plugin: "assistant", Hook: "ask"})
	if err != nil || len(form) != 1 || form[0].Type != blocks.Form || form[0].Action != "/ask" {
		t.Fatalf("%+v %v", form, err)
	}
	evs, err := events(t, s, ask("why?"))
	if err != nil || len(evs) != 11 || evs[0].Block == nil || evs[0].Block.(*blocks.Block).ID != "answer" || evs[1].DeltaID != "answer" || evs[10].Block.(*blocks.Block).Type != blocks.URL {
		t.Fatalf("%d events, %v", len(evs), err)
	}
	whole := evs[0].Block.(*blocks.Block).Text
	for _, ev := range evs[1:10] {
		whole += ev.DeltaText
	}
	if whole != "You asked: “why\\?”. Let me put it this way: **it depends**, and here is why." {
		t.Errorf("%q", whole)
	}
	if evs, _ := events(t, s, ask("")); len(evs) != 1 || evs[0].Block.(*blocks.Block).Type != blocks.Text {
		t.Errorf("no question: %+v", evs)
	}
}

// A stream the relay would cut is cut: a delta that completes what is not taken does not go out, and nothing follows it; a plugin that fails
// mid-way ends the stream by its code.
func TestDemoAssistantFailures(t *testing.T) {
	s := hooksStore()
	evs, err := events(t, s, ask("forbid me"))
	if st, code := failureCode(err); st != 502 || code != mail.HookBadBlocks || len(evs) != 2 {
		t.Errorf("the delta that completes raw HTML: %d events, %v", len(evs), err)
	}
	evs, err = events(t, s, ask("please cut"))
	if st, code := failureCode(err); st != 502 || code != mail.HookUnavailable || len(evs) != 2 {
		t.Errorf("a plugin that fails mid-way: %d events, %v", len(evs), err)
	}
	evs, err = events(t, s, ask("propose"))
	if err != nil || len(evs) != 2 || evs[1].Block.(*blocks.Block).Type != blocks.Proposal || evs[1].Block.(*blocks.Block).Text != "Hello,\n\nThanks, that is noted." {
		t.Errorf("a proposal: %+v %v", evs, err)
	}
	s.SetHookPause(time.Millisecond)
	evs, err = events(t, s, ask("slow"))
	if err != nil || len(evs) != 5 || !evs[0].Alive || !evs[2].Alive || evs[3].Block == nil {
		t.Errorf("keep-alive first: %+v %v", evs, err)
	}
	// A plugin that says nothing more waits for the caller to go away.
	st, _ := s.InvokeHook(context.Background(), ask("hang"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := st.Next(ctx); err != nil { // the chat
		t.Fatal(err)
	}
	if _, err := st.Next(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a stream that says nothing: %v", err)
	}
}

// The JSON of a hook event is what it was when the block was typed: the change of the field's type, which keeps the checker of blocks out of
// the directory side of the console, does not change what is marshalled.
func TestHookEventJSONIsUnchanged(t *testing.T) {
	b := blocks.Block{Type: blocks.Text, ID: "x", Text: "hi"}
	raw, err := json.Marshal(mail.HookEvent{Block: &b})
	if err != nil {
		t.Fatal(err)
	}
	var want, got map[string]any
	if err := json.Unmarshal([]byte(`{"Block":{"type":"text","id":"x","text":"hi"},"DeltaID":"","DeltaText":"","Alive":false}`), &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("a hook event marshals as %s", raw)
	}
}
