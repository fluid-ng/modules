// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/blocks"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func hookWorld(t *testing.T) (*Store, *fakeCore, context.Context) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 5, 2)}
	f.Emails = []map[string]any{email("m1", "t1", "u-inbox", "2026-12-01T10:00:00Z"), email("m2", "t2", "u-inbox", "2026-12-02T10:00:00Z")}
	f.Hooks = &fakeHooks{
		Known: map[string]bool{"kanban/board": true, "kanban/create-task": true},
		Lists: map[string][]map[string]any{
			"A1|":      {{"plugin": "kanban", "hook": "board", "point": "panel", "title": "Kanban"}},
			"A1|Email": {{"plugin": "kanban", "hook": "board", "point": "panel", "title": "Kanban"}, {"plugin": "kanban", "hook": "create-task", "point": "message.action", "title": "Create a task"}},
		},
	}
	return s, f, ctx
}

func (f *fakeCore) pathsSeen(prefix string) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.Seen {
		if strings.HasPrefix(s.Path, prefix) {
			n++
		}
	}
	return n
}

func TestHooksListsThePointsOfTheAccountByTypeAndKeepsThemAMinute(t *testing.T) {
	s, f, ctx := hookWorld(t)
	got, err := s.Hooks(ctx, "", "")
	if err != nil || len(got) != 1 || got[0] != (mail.Hook{Plugin: "kanban", Hook: "board", Point: "panel", Title: "Kanban"}) {
		t.Fatalf("panels = %+v, %v", got, err)
	}
	if got, err = s.Hooks(ctx, mail.HookTypeEmail, ""); err != nil || len(got) != 2 {
		t.Fatalf("on Email, whichever message = %+v, %v", got, err)
	}
	if got, err = s.Hooks(ctx, mail.HookTypeEmail, "m1"); err != nil || len(got) != 2 {
		t.Fatalf("on a message = %+v, %v", got, err)
	}
	var seen seen
	for _, sn := range f.Seen {
		if sn.Path == hooksPath {
			seen = sn
		}
	}
	if seen.Method != "GET" || seen.Auth != "Bearer tok-a" || seen.IP != "192.0.2.7" {
		t.Errorf("the request = %+v", seen)
	}
	// Each (account, type) was asked once, however many times and for whichever message.
	if n := f.pathsSeen(hooksPath); n != 2 {
		t.Errorf("%d requests to the list, want 2 (no type, Email)", n)
	}
	// A message that is not in the account: not found, the list not asked for it.
	if _, err = s.Hooks(ctx, mail.HookTypeEmail, "nope"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("an absent message: %v", err)
	}
	// A type with no object is Email alone, and an object with no type is nothing.
	for _, c := range [][2]string{{"Thread", ""}, {"", "m1"}} {
		if _, err = s.Hooks(ctx, c[0], c[1]); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("%v: %v", c, err)
		}
	}
	// The list is read again after its minute.
	old := hooksCacheTTL
	hooksCacheTTL = time.Millisecond
	defer func() { hooksCacheTTL = old }()
	time.Sleep(5 * time.Millisecond)
	before := f.pathsSeen(hooksPath)
	if _, err = s.Hooks(ctx, "", ""); err != nil || f.pathsSeen(hooksPath) != before+1 {
		t.Errorf("after the delay: %v, %d requests", err, f.pathsSeen(hooksPath)-before)
	}
}

// The list is kept by the session and the account and the type, never by the account alone (n257): the consent is the user's, and a shared mailbox
// has several users.
func TestHooksCacheIsKeptByTheSession(t *testing.T) {
	var c hookCache
	k1, k2 := hookKey("tok-a", "A1", "Email"), hookKey("tok-b", "A1", "Email")
	if k1 == k2 || k1 == hookKey("tok-a", "S1", "Email") || k1 == hookKey("tok-a", "A1", "") {
		t.Fatal("the key must tell the session, the account and the type apart")
	}
	c.put(k1, hookEntry{hooks: []mail.Hook{{Plugin: "p"}}})
	if _, ok := c.get(k2); ok {
		t.Error("another session read this session's list")
	}
	if e, ok := c.get(k1); !ok || len(e.hooks) != 1 {
		t.Error("the list was lost")
	}
	for i := 0; i < 3*hooksCacheMax; i++ {
		c.put(hookKey(fmt.Sprint("t", i), "A1", ""), hookEntry{})
	}
	if len(c.m) > hooksCacheMax {
		t.Errorf("%d lists kept, past the bound", len(c.m))
	}
}

func TestHooksANotServedRouteIsNotOfferedAndAskedOnceAMinute(t *testing.T) {
	s, f, ctx := hookWorld(t)
	f.Hooks.ListStatus = http.StatusNotFound
	for i := 0; i < 3; i++ {
		if _, err := s.Hooks(ctx, mail.HookTypeEmail, ""); !errors.Is(err, mail.ErrNotOffered) {
			t.Fatalf("a 404: %v", err)
		}
	}
	if n := f.pathsSeen(hooksPath); n != 1 {
		t.Errorf("%d requests, the « not offered » is kept", n)
	}
}

func TestHooksASessionToDoAgainIsNotAbsence(t *testing.T) {
	s, f, ctx := hookWorld(t)
	f.Hooks.ListStatus = http.StatusUnauthorized
	if _, err := s.Hooks(ctx, "", ""); !errors.Is(err, mail.ErrSession) {
		t.Errorf("a 401 is the session: %v", err)
	}
	f.Hooks.ListStatus = http.StatusInternalServerError
	if _, err := s.Hooks(ctx, "", ""); err == nil || errors.Is(err, mail.ErrNotOffered) || errors.Is(err, mail.ErrSession) {
		t.Errorf("a failure of the core is neither: %v", err)
	}
	if n := f.pathsSeen(hooksPath); n != 2 {
		t.Errorf("a failure is not kept: %d requests", n)
	}
}

func TestHooksOfASharedMessageAreAskedInItsAccount(t *testing.T) {
	s, f, ctx := hookWorld(t)
	share(f)
	f.Shared["S1"].Mailboxes[0]["isSubscribed"] = true
	s.forget("tok-a") // the session is read again, with the share
	f.Hooks.Lists["S1|Email"] = []map[string]any{{"plugin": "kanban", "hook": "create-task", "point": "message.action", "title": "Create"}}
	got, err := s.Hooks(ctx, mail.HookTypeEmail, "S1:sm1")
	if err != nil || len(got) != 1 {
		t.Fatalf("%+v, %v", got, err)
	}
	asked := false
	for _, sn := range f.Seen {
		asked = asked || sn.Path == hooksPath
	}
	if !asked {
		t.Error("the list was not asked")
	}
	if _, err = s.Hooks(ctx, mail.HookTypeEmail, "S9:sm1"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("an account the session does not list: %v", err)
	}
}

func drain(t *testing.T, st mail.HookStream) (events []mail.HookEvent, end error) {
	t.Helper()
	defer st.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		ev, err := st.Next(ctx)
		if err != nil {
			return events, err
		}
		events = append(events, ev)
	}
}

func TestInvokeHookSendsWhatTheContractSaysAndReadsAStream(t *testing.T) {
	s, f, ctx := hookWorld(t)
	f.Hooks.Answer = func(w http.ResponseWriter, body map[string]any) {
		sse(w, ": open\n\n", "event: block\ndata: {\"type\":\"text\",\n", "data: \"id\":\"a\",\"text\":\"so \"}\n\n", ": still here\n\n",
			"event: text.delta\ndata: {\"id\":\"a\",\"text\":\"far\"}\n\n", "event: end\ndata: {}\n\n")
	}
	st, err := s.InvokeHook(ctx, mail.HookCall{Plugin: "kanban", Hook: "create-task", Type: "Email", ID: "m1", Action: "go", Form: map[string]string{"title": "x"}})
	if err != nil {
		t.Fatal(err)
	}
	evs, end := drain(t, st)
	if !errors.Is(end, io.EOF) || len(evs) != 4 || !evs[0].Alive || evs[1].Block == nil || !evs[2].Alive || evs[3].DeltaID != "a" || evs[3].DeltaText != "far" {
		t.Fatalf("events = %+v, end %v", evs, end)
	}
	// The block is judged by the page: a data of two lines is the one JSON of the event.
	if raw, _ := evs[1].Block.(interface{ MarshalJSON() ([]byte, error) }); raw == nil {
		t.Errorf("the block is not raw: %T", evs[1].Block)
	} else if b, _ := raw.MarshalJSON(); !strings.Contains(string(b), `"id":"a"`) {
		t.Errorf("block = %s", b)
	}
	call := f.Seen[len(f.Seen)-1]
	if call.Path != "/api/v1/hooks/kanban/create-task" || call.Method != "POST" || call.Auth != "Bearer tok-a" {
		t.Fatalf("call = %+v", call)
	}
	cx := call.Body["context"].(map[string]any)
	if len(call.Body) != 4 || call.Body["blocks"] != "1.0" || call.Body["action"] != "go" || cx["accountId"] != "A1" || cx["type"] != "Email" || cx["id"] != "m1" {
		t.Errorf("body = %v", call.Body)
	}
	// A panel opened alone has no object.
	if st, err = s.InvokeHook(ctx, mail.HookCall{Plugin: "kanban", Hook: "board"}); err != nil {
		t.Fatal(err)
	}
	drain(t, st)
	cx = f.Hooks.Calls[len(f.Hooks.Calls)-1]["context"].(map[string]any)
	if len(cx) != 1 || cx["accountId"] != "A1" {
		t.Errorf("context of a panel alone = %v", cx)
	}
}

func TestInvokeHookOfASharedMessageNamesItsAccountAndItsOwnId(t *testing.T) {
	s, f, ctx := hookWorld(t)
	share(f)
	f.Shared["S1"].Mailboxes[0]["isSubscribed"] = true
	s.forget("tok-a")
	st, err := s.InvokeHook(ctx, mail.HookCall{Plugin: "kanban", Hook: "create-task", Type: "Email", ID: "S1:sm1"})
	if err != nil {
		t.Fatal(err)
	}
	drain(t, st)
	cx := f.Hooks.Calls[0]["context"].(map[string]any)
	if cx["accountId"] != "S1" || cx["id"] != "sm1" {
		t.Errorf("context = %v", cx)
	}
	var fail *mail.HookFailure
	if _, err = s.InvokeHook(ctx, mail.HookCall{Plugin: "kanban", Hook: "board", Type: "Email", ID: "S9:x"}); !errors.As(err, &fail) || fail.Status != 403 || fail.Code != mail.HookNoAccount {
		t.Errorf("an account the session does not list: %v", err)
	}
	if _, err = s.InvokeHook(ctx, mail.HookCall{Plugin: "kanban", Hook: "board", AccountID: "S1"}); !errors.As(err, &fail) || fail.Code != mail.HookNoAccount {
		t.Errorf("an account that is not the object's: %v", err)
	}
}

// What the front sends is judged again before it is an address and a body (n258): nothing reaches the core for a name that is not a name.
func TestInvokeHookRefusesWhatIsNotAPointBeforeTheCore(t *testing.T) {
	s, f, ctx := hookWorld(t)
	long := strings.Repeat("a", 65)
	for _, c := range []mail.HookCall{
		{Plugin: "../account", Hook: "board"}, {Plugin: "kanban", Hook: "a/b"}, {Plugin: "kanban", Hook: "a?x=1"}, {Plugin: "kan ban", Hook: "board"},
		{Plugin: long, Hook: "board"}, {Plugin: "", Hook: "board"}, {Plugin: "kanban", Hook: "%2e%2e"},
		{Plugin: "kanban", Hook: "board", Type: "Email"}, {Plugin: "kanban", Hook: "board", ID: "m1"}, {Plugin: "kanban", Hook: "board", Type: "Thread", ID: "m1"},
		{Plugin: "kanban", Hook: "board", Form: map[string]string{"a": "b"}}, {Plugin: "kanban", Hook: "board", Action: "a\nb"}, {Plugin: "kanban", Hook: "board", Action: "é"},
	} {
		var fail *mail.HookFailure
		if _, err := s.InvokeHook(ctx, c); !errors.As(err, &fail) || fail.Code != mail.HookBadRequest || fail.Status != 400 {
			t.Errorf("%+v: %v", c, err)
		}
	}
	if n := f.pathsSeen(hooksPath); n != 0 {
		t.Errorf("%d requests reached the core", n)
	}
}

func TestInvokeHookFailuresAreReadByTheirCodeThenTheirStatus(t *testing.T) {
	for _, c := range []struct {
		status int
		code   string
		retry  string
		want   mail.HookFailure
	}{
		{404, "unknown_hook", "", mail.HookFailure{Status: 404, Code: mail.HookUnknown}},
		{404, "", "", mail.HookFailure{Status: 404, Code: mail.HookUnknown}},
		{400, "bad_request", "", mail.HookFailure{Status: 400, Code: mail.HookBadRequest}},
		{403, "", "", mail.HookFailure{Status: 403, Code: mail.HookNoAccount}},
		{403, "account_not_listed", "", mail.HookFailure{Status: 403, Code: mail.HookNoAccount}},
		{429, "rate_limited", "30", mail.HookFailure{Status: 429, Code: mail.HookBusy, RetryAfter: 30 * time.Second}},
		{429, "", "999999", mail.HookFailure{Status: 429, Code: mail.HookBusy, RetryAfter: maxHookRetry}},
		{502, "plugin_unavailable", "", mail.HookFailure{Status: 502, Code: mail.HookUnavailable}},
		{502, "invalid_blocks", "", mail.HookFailure{Status: 502, Code: mail.HookBadBlocks}},
		{502, "", "", mail.HookFailure{Status: 502, Code: mail.HookUnavailable}},
		{504, "plugin_timeout", "", mail.HookFailure{Status: 504, Code: mail.HookTimeout}},
		{504, "", "", mail.HookFailure{Status: 504, Code: mail.HookTimeout}},
		{500, "", "", mail.HookFailure{Status: 500, Code: mail.HookUnavailable}},
		{502, "a_code_nobody_knows", "", mail.HookFailure{Status: 502, Code: mail.HookUnavailable}},
	} {
		s, f, ctx := hookWorld(t)
		f.Hooks.Answer = func(w http.ResponseWriter, _ map[string]any) {
			if c.retry != "" {
				w.Header().Set("Retry-After", c.retry)
			}
			problem(w, c.status, c.code)
		}
		_, err := s.InvokeHook(ctx, mail.HookCall{Plugin: "kanban", Hook: "board"})
		var fail *mail.HookFailure
		if !errors.As(err, &fail) || *fail != c.want {
			t.Errorf("%d %q: %v, want %+v", c.status, c.code, err, c.want)
		}
		if err != nil && strings.Contains(err.Error(), "detail") {
			t.Errorf("the detail of the core is in the error: %v", err)
		}
	}
	// A 401 is the session to do again, and the route that the core does not know says the point is unknown.
	s, f, ctx := hookWorld(t)
	f.Hooks.Answer = func(w http.ResponseWriter, _ map[string]any) { problem(w, http.StatusUnauthorized, "") }
	if _, err := s.InvokeHook(ctx, mail.HookCall{Plugin: "kanban", Hook: "board"}); !errors.Is(err, mail.ErrSession) {
		t.Errorf("a 401: %v", err)
	}
	if _, err := s.InvokeHook(ctx, mail.HookCall{Plugin: "kanban", Hook: "nothing"}); err == nil {
		t.Error("an unknown point")
	}
}

func TestInvokeHookAnAnswerInBlocksAtOnce(t *testing.T) {
	s, f, ctx := hookWorld(t)
	f.Hooks.Answer = func(w http.ResponseWriter, _ map[string]any) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[{"type":"text","text":"a"},{"type":"text","text":"b"}]`))
	}
	st, err := s.InvokeHook(ctx, mail.HookCall{Plugin: "kanban", Hook: "board"})
	if err != nil {
		t.Fatal(err)
	}
	if evs, end := drain(t, st); !errors.Is(end, io.EOF) || len(evs) != 2 || evs[0].Block == nil {
		t.Errorf("%+v %v", evs, end)
	}
	for name, body := range map[string]string{"not an array": `{"type":"text"}`, "null": `null`, "past the bound": `["` + strings.Repeat("x", blocks.MaxInput) + `"]`} {
		f.Hooks.Answer = func(w http.ResponseWriter, _ map[string]any) {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(body))
		}
		var fail *mail.HookFailure
		if _, err := s.InvokeHook(ctx, mail.HookCall{Plugin: "kanban", Hook: "board"}); !errors.As(err, &fail) || fail.Code != mail.HookBadBlocks {
			t.Errorf("%s: %v", name, err)
		}
	}
	f.Hooks.Answer = func(w http.ResponseWriter, _ map[string]any) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("<p>hi</p>"))
	}
	var fail *mail.HookFailure
	if _, err := s.InvokeHook(ctx, mail.HookCall{Plugin: "kanban", Hook: "board"}); !errors.As(err, &fail) || fail.Code != mail.HookUnavailable {
		t.Errorf("another type: %v", err)
	}
}

// After the 200 of the opening an error arrives as a `problem` event (§ 5.2), with the same codes; a stream that is cut, or a line or a stream past
// its bound, or an event the contract does not have, is an answer the page does not read (n258): it is closed with a code, and the core is not read on.
func TestInvokeHookStreamEndsByItsProblem(t *testing.T) {
	big := strings.Repeat("x", maxHookLine+10)
	flood := strings.Repeat(": keep\n\n", (maxHookStream/len(": keep\n\n"))+10)
	for name, c := range map[string]struct {
		parts []string
		want  mail.HookFailure
	}{
		"a problem":                  {[]string{"event: problem\ndata: {\"status\":504,\"code\":\"plugin_timeout\",\"detail\":\"slow\"}\n\n"}, mail.HookFailure{Status: 504, Code: mail.HookTimeout}},
		"a problem with no status":   {[]string{"event: problem\ndata: {\"code\":\"plugin_unavailable\"}\n\n"}, mail.HookFailure{Status: 502, Code: mail.HookUnavailable}},
		"a problem, an unknown code": {[]string{"event: problem\ndata: {\"status\":502,\"code\":\"zzz\"}\n\n"}, mail.HookFailure{Status: 502, Code: mail.HookUnavailable}},
		"cut with no end":            {[]string{"event: block\ndata: {\"type\":\"text\",\"text\":\"a\"}\n\n"}, mail.HookFailure{Status: 502, Code: mail.HookUnavailable}},
		"an event it does not know":  {[]string{"event: error\ndata: {}\n\n"}, mail.HookFailure{Status: 502, Code: mail.HookBadBlocks}},
		"a delta that is not JSON":   {[]string{"event: text.delta\ndata: nope\n\n"}, mail.HookFailure{Status: 502, Code: mail.HookBadBlocks}},
		"a line past its bound":      {[]string{"event: block\ndata: " + big + "\n\n"}, mail.HookFailure{Status: 502, Code: mail.HookBadBlocks}},
		"a stream past its bound":    {[]string{flood}, mail.HookFailure{Status: 502, Code: mail.HookBadBlocks}},
	} {
		s, f, ctx := hookWorld(t)
		f.Hooks.Answer = func(w http.ResponseWriter, _ map[string]any) { sse(w, c.parts...) }
		st, err := s.InvokeHook(ctx, mail.HookCall{Plugin: "kanban", Hook: "board"})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		_, end := drain(t, st)
		var fail *mail.HookFailure
		if !errors.As(end, &fail) || *fail != c.want {
			t.Errorf("%s: %v, want %+v", name, end, c.want)
		}
		if _, again := st.Next(context.Background()); again == nil || errors.Is(again, io.EOF) {
			t.Errorf("%s: a closed stream goes on: %v", name, again)
		}
	}
}

// The relay's stream is closed when the user goes (the caller's context), and a stream that says nothing is not waited for past it.
func TestInvokeHookStreamEndsWhenTheCallerGoes(t *testing.T) {
	s, f, ctx := hookWorld(t)
	release := make(chan struct{})
	f.Hooks.Answer = func(w http.ResponseWriter, _ map[string]any) {
		sse(w, ": open\n\n")
		<-release
	}
	defer close(release)
	cctx, cancel := context.WithCancel(ctx)
	st, err := s.InvokeHook(cctx, mail.HookCall{Plugin: "kanban", Hook: "board"})
	if err != nil {
		t.Fatal(err)
	}
	if ev, err := st.Next(cctx); err != nil || !ev.Alive {
		t.Fatalf("%+v %v", ev, err)
	}
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	if _, err := st.Next(cctx); !errors.Is(err, context.Canceled) {
		t.Errorf("after the user went: %v", err)
	}
	st.Close()
}

// The messages a plugin links to are asked in pieces of maxObjectsInGet, each once, in the account of the object the call is about (n108, n260); a
// message that is not there, or that is in another account, is not given.
func TestResolveMessagesInPiecesInTheAccountOfTheCall(t *testing.T) {
	s, f, ctx := hookWorld(t)
	f.MaxGet = 500
	var ids []string
	for i := 0; i < 1200; i++ {
		ids = append(ids, fmt.Sprintf("x%d", i))
	}
	ids = append(ids, "m1", "m2", "m1", "bad id", "")
	f.Called = nil
	got, err := s.ResolveMessages(mail.WithHookObject(ctx, ""), ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["m1"].ID != "m1" || got["m1"].ConvID != "t1" || got["m1"].FolderID == "" || got["m2"].ID != "m2" {
		t.Errorf("refs = %+v", got)
	}
	if n := f.Called["Email/get"]; n != 3 {
		t.Errorf("%d Email/get for 1 202 identifiers at 500 each, want 3", n)
	}
	// In the shared account of the object.
	share(f)
	f.Shared["S1"].Mailboxes[0]["isSubscribed"] = true
	s.forget("tok-a")
	got, err = s.ResolveMessages(mail.WithHookObject(ctx, "S1:sm1"), []string{"sm1", "m1"})
	if err != nil || len(got) != 1 || got["sm1"].ID != "S1:sm1" || got["sm1"].ConvID != "S1:st1" {
		t.Errorf("a shared account's: %+v, %v", got, err)
	}
	if _, err = s.ResolveMessages(mail.WithHookObject(ctx, "S9:x"), []string{"m1"}); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("an account the session does not list: %v", err)
	}
}
