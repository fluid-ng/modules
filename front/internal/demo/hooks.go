// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/blocks"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The plugin hooks of the demo: what the core's relay will give (API 1.0, § 5), played as the contract says it and no further. Two plugins, as
// an administrator would have registered them:
//
//   - kanban: « Create a task » on a message, and a panel of the tasks. Its answers follow § 6.1: without the user's consent, a text and a link
//     that leads to the OAuth page; then a form with the subject of the message; then, once the form is sent, the card and a link to it.
//   - notes: a panel that is open alone.
//   - assistant: a panel with a question; its answer is a chat that goes on in deltas, as a stream does (API 1.0, § 5.2). A question that says
//     « cut », « forbid », « hang », « slow » or « propose » plays a stream that is cut, a delta that completes what is not taken, a stream that
//     says nothing, one that keeps alive and answers late, and one that proposes a reply.
//
// What goes out is judged by blocks.Stream, as the relay of the core judges it: a demo whose answers the validator would refuse would show a
// rendering that does not exist.

// AccountID is the account of the demo for the hooks: the calls name it, and the core refuses another.
const AccountID = "A1"

// hookDemo is a point a demo plugin offers.
type hookDemo struct {
	plugin, name, point, title string
}

var hooksDemo = []hookDemo{
	{"kanban", "create-task", mail.HookMessageAction, "Create a task"},
	{"kanban", "board", mail.HookPanel, "Kanban"},
	{"notes", "notes", mail.HookPanel, "Notes"},
	{"assistant", "ask", mail.HookPanel, "Assistant"},
}

// card is a task of the demo's kanban.
type card struct {
	title, board, due, message string
}

// Hooks gives the points the account is offered; ErrNotFound for a message that is not in the account. A type of object the demo has no point
// for has none, and is not refused.
func (s *Store) Hooks(_ context.Context, objType, id string) ([]mail.Hook, error) {
	if objType == "" && id != "" {
		return nil, mail.ErrNotFound
	}
	if objType != "" {
		if objType != mail.HookTypeEmail {
			return nil, nil
		}
		if id != "" { // a type with no object: what the type is offered, whichever message
			s.mu.Lock()
			_, ok := s.findMessage(id)
			s.mu.Unlock()
			if !ok {
				return nil, mail.ErrNotFound
			}
		}
	}
	var out []mail.Hook
	for _, h := range hooksDemo {
		if objType == "" && h.point != mail.HookPanel {
			continue
		}
		out = append(out, mail.Hook{Plugin: h.plugin, Hook: h.name, Point: h.point, Title: h.title})
	}
	return out, nil
}

// ConsentKanban says the user has consented to the kanban, which they do on its page, outside the webmail: the demo plays it as done after the
// first call (the user is back from the page).
func (s *Store) ConsentKanban() {
	s.mu.Lock()
	s.kanbanConsent = true
	s.mu.Unlock()
}

// Cards gives the tasks the kanban holds, in the order they were made.
func (s *Store) Cards() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.cards))
	for i, c := range s.cards {
		out[i] = c.title + "|" + c.board + "|" + c.due + "|" + c.message
	}
	return out
}

func failure(status int, code string) error { return &mail.HookFailure{Status: status, Code: code} }

// SetHookPause sets how long the demo's stream waits between two events: a pause that makes a text grow before the eyes. Tests set it to nothing.
func (s *Store) SetHookPause(d time.Duration) {
	s.mu.Lock()
	s.hookPause, s.hookPauseSet = d, true
	s.mu.Unlock()
}

// step is one event of an answer, after a wait; or an end by a failure; or a stream that says nothing more.
type step struct {
	ev   mail.HookEvent
	wait time.Duration
	err  error
	hang bool
}

func blockStep(b blocks.Block) step { return step{ev: mail.HookEvent{Block: &b}} }

func deltaStep(id, text string, wait time.Duration) step {
	return step{ev: mail.HookEvent{DeltaID: id, DeltaText: text}, wait: wait}
}

// demoStream is the answer of a demo plugin: its events, judged one by one by blocks.Stream before they go out, as the relay of the core judges them.
type demoStream struct {
	steps  []step
	i      int
	judge  *blocks.Stream
	failed error
}

func (d *demoStream) Close() error { return nil }

func (d *demoStream) Next(ctx context.Context) (mail.HookEvent, error) {
	if d.failed != nil {
		return mail.HookEvent{}, d.failed
	}
	if d.i >= len(d.steps) {
		return mail.HookEvent{}, io.EOF
	}
	st := d.steps[d.i]
	d.i++
	if st.hang {
		<-ctx.Done()
		return mail.HookEvent{}, ctx.Err()
	}
	if st.wait > 0 {
		select {
		case <-time.After(st.wait):
		case <-ctx.Done():
			return mail.HookEvent{}, ctx.Err()
		}
	}
	if st.err != nil {
		d.failed = st.err
		return mail.HookEvent{}, st.err
	}
	var err error
	switch {
	case st.ev.Alive:
	case st.ev.Block != nil:
		var raw []byte
		if raw, err = json.Marshal(st.ev.Block); err == nil {
			_, err = d.judge.Block(raw)
		}
	default:
		var raw []byte
		if raw, err = json.Marshal(map[string]string{"id": st.ev.DeltaID, "text": st.ev.DeltaText}); err == nil {
			_, _, err = d.judge.Delta(raw)
		}
	}
	if err != nil {
		d.failed = failure(502, mail.HookBadBlocks)
		return mail.HookEvent{}, d.failed
	}
	return st.ev, nil
}

// InvokeHook plays the relay and the plugin: it refuses what the relay refuses, then gives what the plugin answers.
func (s *Store) InvokeHook(_ context.Context, c mail.HookCall) (mail.HookStream, error) {
	i := slices.IndexFunc(hooksDemo, func(h hookDemo) bool { return h.plugin == c.Plugin && h.name == c.Hook })
	if i < 0 {
		return nil, failure(404, mail.HookUnknown)
	}
	if c.AccountID != "" && c.AccountID != AccountID { // the source says the account that holds the message when the client does not
		return nil, failure(403, mail.HookNoAccount)
	}
	if (c.Type == "") != (c.ID == "") || c.Type != "" && c.Type != mail.HookTypeEmail || len(c.Form) > 0 && c.Action == "" {
		return nil, failure(400, mail.HookBadRequest) // type and id come together, and a form comes with its action
	}
	h := hooksDemo[i]
	s.mu.Lock()
	defer s.mu.Unlock()
	var msg mail.Message
	if c.ID != "" {
		var ok bool
		if msg, ok = s.findMessage(c.ID); !ok {
			return nil, failure(400, mail.HookBadRequest)
		}
	}
	if h.point == mail.HookMessageAction && c.ID == "" {
		return nil, failure(400, mail.HookBadRequest) // a message action is called on a message
	}
	var out []blocks.Block
	var steps []step
	switch c.Plugin + "/" + c.Hook {
	case "kanban/create-task":
		out = s.createTask(c, msg)
	case "kanban/board":
		out = s.board() // « /refresh » is the button of the panel: the cards again, as the plugin keeps them
	case "notes/notes":
		out = []blocks.Block{{Type: blocks.Heading, Text: "Notes"}, {Type: blocks.Text, Text: "Nothing here yet. This panel is open on its own."}}
	case "assistant/ask":
		steps = s.assistant(c)
	}
	for _, b := range out {
		steps = append(steps, blockStep(b))
	}
	return &demoStream{steps: steps, judge: blocks.NewStream()}, nil
}

// assistant is the assistant's panel: a form, then an answer that goes on in deltas. The question says what the stream does.
func (s *Store) assistant(c mail.HookCall) []step {
	if c.Action != "/ask" {
		return []step{blockStep(blocks.Block{Type: blocks.Form, Action: "/ask", Submit: "Ask", Fields: []blocks.Field{
			{Name: "q", Label: "Question", Kind: "text", Required: true}}})}
	}
	q := strings.TrimSpace(c.Form["q"])
	pause := s.hookPause
	if !s.hookPauseSet {
		pause = 120 * time.Millisecond // a text that grows before the eyes
	}
	chat := func(text string) step {
		return blockStep(blocks.Block{Type: blocks.Chat, Role: "assistant", ID: "answer", Text: text})
	}
	low := strings.ToLower(q)
	switch {
	case q == "":
		return []step{blockStep(blocks.Block{Type: blocks.Text, Text: "Ask something."})}
	case strings.Contains(low, "hang"):
		return []step{chat("Let me think"), {hang: true}}
	case strings.Contains(low, "slow"):
		return []step{{ev: mail.HookEvent{Alive: true}, wait: pause}, {ev: mail.HookEvent{Alive: true}, wait: pause}, {ev: mail.HookEvent{Alive: true}, wait: pause},
			chat("Here it is, at last."), blockStep(blocks.Block{Type: blocks.Text, Text: "Done."})}
	case strings.Contains(low, "propose"):
		return []step{chat("A reply you may send:"), blockStep(blocks.Block{Type: blocks.Proposal, Text: "Hello,\n\nThanks, that is noted."})}
	case strings.Contains(low, "forbid"):
		return []step{chat("Look: "), deltaStep("answer", "<", pause), deltaStep("answer", "b>bold</b>", pause), deltaStep("answer", " never shown", pause)}
	case strings.Contains(low, "cut"):
		return []step{chat("You asked"), deltaStep("answer", " about it,", pause), {err: failure(502, mail.HookUnavailable), wait: pause}}
	}
	out := []step{chat("You asked: “" + mdEscape(q) + "”.")}
	for _, w := range []string{" Let me", " put it", " this way:", " **it", " depends**,", " and", " here", " is", " why."} {
		out = append(out, deltaStep("answer", w, pause))
	}
	return append(out, blockStep(blocks.Block{Type: blocks.URL, URL: "https://assistant.example.com/log/1", Label: "The log"}))
}

// createTask is the kanban's « Create a task » (§ 6.1): the link to its consent page, the form, then the card.
func (s *Store) createTask(c mail.HookCall, msg mail.Message) []blocks.Block {
	if !s.kanbanConsent {
		s.kanbanConsent = true // the user comes back from the page of the kanban: the next call is a consented one
		return []blocks.Block{
			{Type: blocks.Text, Text: "Link Kanban to your mailbox to create tasks from your messages."},
			{Type: blocks.URL, URL: "https://kanban.example.com/oauth/start", Label: "Link Kanban"},
		}
	}
	if c.Action == "/create" {
		title := c.Form["title"]
		if title == "" || len([]rune(title)) > blocks.MaxLabel {
			return []blocks.Block{{Type: blocks.Text, Text: "The task needs a title."}, s.taskForm(msg.Subject)}
		}
		s.cards = append(s.cards, card{title: title, board: c.Form["board"], due: c.Form["due"], message: c.ID})
		return []blocks.Block{
			{Type: blocks.Text, Text: "Task created."},
			{Type: blocks.URL, URL: "https://kanban.example.com/cards/" + strconv.Itoa(len(s.cards)), Label: "Open the card"},
		}
	}
	return []blocks.Block{s.taskForm(msg.Subject)}
}

func (s *Store) taskForm(subject string) blocks.Block {
	if subject == "" {
		subject = "New task"
	}
	return blocks.Block{Type: blocks.Form, Action: "/create", Submit: "Create", Fields: []blocks.Field{
		{Name: "title", Label: "Title", Kind: "text", Value: subject, Required: true},
		{Name: "board", Label: "Board", Kind: "select", Options: []blocks.Option{{Value: "inbox", Label: "Inbox"}, {Value: "projects", Label: "Projects"}}},
		{Name: "due", Label: "Due date", Kind: "text"},
	}}
}

// board is the kanban's panel: the cards, each with a link to the message it was made from.
func (s *Store) board() []blocks.Block {
	if !s.kanbanConsent {
		return []blocks.Block{{Type: blocks.Text, Text: "Link Kanban to your mailbox: use “Create a task” on a message."}}
	}
	if len(s.cards) == 0 {
		return []blocks.Block{{Type: blocks.Text, Text: "No task yet."}}
	}
	var items []blocks.Block
	for n, c := range s.cards {
		items = append(items, blocks.Block{Type: blocks.Text, Text: fmt.Sprintf("**%d.** %s", n+1, mdEscape(c.title))})
		if c.message != "" {
			items = append(items, blocks.Block{Type: blocks.Link, Target: c.message, Label: "The message"})
		}
	}
	return []blocks.Block{{Type: blocks.List, Items: items}, {Type: blocks.Button, Label: "Refresh", Action: "/refresh"}}
}

// mdEscape keeps a title from being read as Markdown.
func mdEscape(s string) string {
	var b []rune
	for _, r := range s {
		if r < 0x80 && r != ' ' && !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			b = append(b, '\\')
		}
		b = append(b, r)
	}
	return string(b)
}

// ResolveMessages says where the messages are, among those asked.
func (s *Store) ResolveMessages(_ context.Context, ids []string) (map[string]mail.MessageRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]mail.MessageRef{}
	for _, id := range ids {
		for _, c := range s.convs {
			if i := slices.IndexFunc(c.Messages, func(m mail.Message) bool { return m.ID == id }); i >= 0 {
				out[id] = mail.MessageRef{FolderID: c.Messages[i].FolderID, ConvID: c.ID, ID: id}
				break
			}
		}
	}
	return out, nil
}
