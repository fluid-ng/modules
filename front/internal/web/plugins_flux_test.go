// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/blocks"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func ask(q string) url.Values {
	return url.Values{"action": {"/ask"}, "f_q": {q}}
}

func eventNames(fs []frame) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Event)
	}
	return out
}

func count(fs []frame, event string) int {
	n := 0
	for _, f := range fs {
		if f.Event == event {
			n++
		}
	}
	return n
}

// An answer in a stream is told as it comes: the start of the panel, the chat, the texts that go on (each drawn from the text so far), the link, the end.
func TestPluginStreamsATextThatGrows(t *testing.T) {
	s, h := hooksServerOf(t, demoStore())
	s.hookTimes.throttle = 0
	res, raw := postScript(t, h, "/ng/plugins/assistant/ask", ask("why?"))
	fs := frames(t, raw)
	if res.StatusCode != 200 || res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("%d %v", res.StatusCode, res.Header)
	}
	if got := eventNames(fs); got[0] != "debut" || got[1] != "bloc" || got[len(got)-1] != "fin" || count(fs, "texte") != 9 || count(fs, "bloc") != 2 || count(fs, "probleme") != 0 {
		t.Fatalf("%v", got)
	}
	// Each step is the text so far: the chat grows, never shrinks, and ends whole.
	prev := 0
	for _, f := range fs {
		if f.Event == "texte" {
			h := f.Data["html"].(string)
			if len(h) < prev || f.Data["id"] != "answer" {
				t.Errorf("the text shrinks or is another: %v", f.Data)
			}
			prev = len(h)
		}
	}
	body := assemble(t, fs)
	if !strings.Contains(body, "You asked: “why?”. Let me put it this way: <strong>it depends</strong>, and here is why.") || !strings.Contains(body, `href="https://assistant.example.com/log/1"`) ||
		!strings.Contains(body, `data-bloc-id="answer"`) {
		t.Errorf("%s", body)
	}
	// Joined: deltas that come faster than the throttle are drawn once; the last word is never held back.
	s.hookTimes.throttle = time.Hour
	_, raw = postScript(t, h, "/ng/plugins/assistant/ask", ask("why?"))
	fs = frames(t, raw)
	if n := count(fs, "texte"); n < 1 || n > 3 {
		t.Errorf("%d drawings", n)
	}
	if body = assemble(t, fs); !strings.Contains(body, "and here is why.</p>") {
		t.Errorf("the last word: %s", body)
	}
}

// A stream that fails is told by a problem in the front's words, after what had come; a delta that completes what is not taken does not go out.
func TestPluginStreamProblems(t *testing.T) {
	s, h := hooksServerOf(t, demoStore())
	s.hookTimes.throttle = 0
	_, raw := postScript(t, h, "/ng/plugins/assistant/ask", ask("please cut"))
	fs := frames(t, raw)
	if got := eventNames(fs); got[len(got)-1] != "probleme" || count(fs, "fin") != 0 || count(fs, "texte") != 1 {
		t.Errorf("%v", got)
	}
	if body := assemble(t, fs); !strings.Contains(body, "You asked about it,") || !strings.Contains(body, "Le plugin n’est pas disponible.") || strings.Contains(body, "plugin_unavailable") {
		t.Errorf("%s", body)
	}
	_, raw = postScript(t, h, "/ng/plugins/assistant/ask", ask("forbid"))
	for _, bad := range []string{"<b>", "&lt;b&gt;", "bold", "never shown"} {
		if strings.Contains(raw, bad) {
			t.Errorf("%q went out: %s", bad, raw)
		}
	}
	fs = frames(t, raw)
	if got := eventNames(fs); got[len(got)-1] != "probleme" || count(fs, "fin") != 0 || !strings.Contains(assemble(t, fs), "Ce plugin a répondu d’une façon que le webmail ne lit pas.") {
		t.Errorf("%v", got)
	}
}

// The first octet comes in 12 s, a keep-alive comment included, and the answer ends in 125 s: a plugin that keeps the stream alive and answers late is
// heard, one that says nothing is not, and a slow one is cut at the end (the delays are scaled).
func TestPluginDelays(t *testing.T) {
	// Keep-alive comments only, longer than the first delay in all, then a block: it goes through.
	src := &rogue{Store: demoStore(), gap: 60 * time.Millisecond, events: append([]mail.HookEvent{{Alive: true}, {Alive: true}, {Alive: true}}, blocksOf(blocks.Block{Type: blocks.Text, Text: "late but here"})...)}
	s, h := hooksServerOf(t, src)
	s.hookTimes = hookTimes{first: 150 * time.Millisecond, total: 5 * time.Second, throttle: 0, ping: time.Hour}
	_, raw := postScript(t, h, "/ng/plugins/kanban/board", email31)
	fs := frames(t, raw)
	if got := eventNames(fs); got[len(got)-1] != "fin" || !strings.Contains(assemble(t, fs), "late but here") {
		t.Errorf("a plugin that keeps alive: %v", got)
	}
	// Nothing at all for the first delay: a problem.
	src = &rogue{Store: demoStore(), gap: 400 * time.Millisecond, events: blocksOf(blocks.Block{Type: blocks.Text, Text: "too late"})}
	s, h = hooksServerOf(t, src)
	s.hookTimes = hookTimes{first: 100 * time.Millisecond, total: 5 * time.Second, throttle: 0, ping: time.Hour}
	_, raw = postScript(t, h, "/ng/plugins/kanban/board", email31)
	fs = frames(t, raw)
	if got := eventNames(fs); got[len(got)-1] != "probleme" || strings.Contains(raw, "too late") || !strings.Contains(assemble(t, fs), "Le plugin n’a pas répondu à temps.") {
		t.Errorf("a plugin that says nothing: %v", got)
	}
	// An answer that goes on past the total: cut, with what came kept.
	src = &rogue{Store: demoStore(), events: blocksOf(blocks.Block{Type: blocks.Text, Text: "first"}), hang: true}
	s, h = hooksServerOf(t, src)
	s.hookTimes = hookTimes{first: time.Second, total: 200 * time.Millisecond, throttle: 0, ping: time.Hour}
	_, raw = postScript(t, h, "/ng/plugins/kanban/board", email31)
	fs = frames(t, raw)
	if got := eventNames(fs); got[len(got)-1] != "probleme" || !strings.Contains(assemble(t, fs), "first") || !strings.Contains(assemble(t, fs), "Le plugin n’a pas répondu à temps.") {
		t.Errorf("an answer past its total: %v", got)
	}
	if src.closedCount() != 1 {
		t.Errorf("the stream of the core is closed: %d", src.closedCount())
	}
	// The page's own stream says it is alive, by a comment.
	src = &rogue{Store: demoStore(), gap: 250 * time.Millisecond, events: blocksOf(blocks.Block{Type: blocks.Text, Text: "x"})}
	s, h = hooksServerOf(t, src)
	s.hookTimes = hookTimes{first: 5 * time.Second, total: 5 * time.Second, throttle: 0, ping: 50 * time.Millisecond}
	_, raw = postScript(t, h, "/ng/plugins/kanban/board", email31)
	if strings.Count(raw, ": ping\n") < 2 {
		t.Errorf("no comment of keep-alive: %q", raw)
	}
}

// A user who goes away ends the call: the stream of the core is closed.
func TestPluginGoingAway(t *testing.T) {
	src := &rogue{Store: demoStore(), events: blocksOf(blocks.Block{Type: blocks.Text, Text: "so far"}), hang: true}
	_, h := hooksServerOf(t, src)
	ctx, cancel := ctxWithCancel()
	r := httptest.NewRequest(http.MethodPost, "/ng/plugins/kanban/board", strings.NewReader(email31.Encode())).WithContext(ctx)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-CSRF-Token", tokenTest)
	r.Header.Set("HX-Request", "true")
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { h.ServeHTTP(w, r); close(done) }()
	time.Sleep(100 * time.Millisecond)
	if src.closedCount() != 0 {
		t.Fatal("closed while the user waits")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the call goes on after the user went away")
	}
	if src.closedCount() != 1 {
		t.Errorf("the stream of the core is closed: %d", src.closedCount())
	}
	if strings.Contains(w.Body.String(), "probleme") {
		t.Errorf("no problem is told to who went away: %s", w.Body.String())
	}
}

// A session holds two answers open at once, the front sixty-four: a third is told 429 at once, and gives back what it held.
func TestPluginOpenStreams(t *testing.T) {
	src := &rogue{Store: demoStore(), events: blocksOf(blocks.Block{Type: blocks.Text, Text: "x"}), hang: true}
	_, h := hooksServerOf(t, src)
	ctx, cancel := ctxWithCancel()
	var gone []chan struct{}
	for range maxHookStreams {
		r := httptest.NewRequest(http.MethodPost, "/ng/plugins/kanban/board", strings.NewReader(email31.Encode())).WithContext(ctx)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("X-CSRF-Token", tokenTest)
		r.Header.Set("HX-Request", "true")
		r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
		done := make(chan struct{})
		gone = append(gone, done)
		go func() { h.ServeHTTP(httptest.NewRecorder(), r); close(done) }()
	}
	time.Sleep(150 * time.Millisecond)
	if res, _ := postScript(t, h, "/ng/plugins/kanban/board", email31); res.StatusCode != http.StatusTooManyRequests || res.Header.Get("Retry-After") == "" {
		t.Errorf("a third: %d", res.StatusCode)
	}
	cancel()
	for _, d := range gone {
		<-d
	}
	src.setHang(false)
	if res, _ := postScript(t, h, "/ng/plugins/kanban/board", email31); res.StatusCode != 200 {
		t.Errorf("what was held is given back: %d", res.StatusCode)
	}
}

// 200 blocks in all: the 201st is a problem, and nothing after it goes out.
func TestPluginBounds(t *testing.T) {
	var bs []blocks.Block
	for range blocks.MaxBlocks + 5 {
		bs = append(bs, blocks.Block{Type: blocks.Badge, Text: "b"})
	}
	_, h := hooksServerOf(t, &rogue{Store: demoStore(), events: blocksOf(bs...)})
	_, raw := postScript(t, h, "/ng/plugins/kanban/board", email31)
	fs := frames(t, raw)
	if count(fs, "bloc") != blocks.MaxBlocks || fs[len(fs)-1].Event != "probleme" || count(fs, "fin") != 0 {
		t.Errorf("%d blocks, last %s", count(fs, "bloc"), fs[len(fs)-1].Event)
	}
	// A delta of a text that was not sent, or past the text's bound: the problem, and no more.
	_, h = hooksServerOf(t, &rogue{Store: demoStore(), events: []mail.HookEvent{{DeltaID: "zz", DeltaText: "a"}, {Block: &blocks.Block{Type: blocks.Text, Text: "after"}}}})
	_, raw = postScript(t, h, "/ng/plugins/kanban/board", email31)
	if strings.Contains(raw, "after") || frames(t, raw)[len(frames(t, raw))-1].Event != "probleme" {
		t.Errorf("a delta of nothing: %s", raw)
	}
}

// Each datum is one line of JSON: a line break, a carriage return or U+2028 in the HTML is an escape in it, and no event is cut by what a plugin wrote.
func TestPluginEventsAreOneLine(t *testing.T) {
	text := "un\n\ndeux\ttrois\u2028quatre `a\nb`\n\n> cité\n> encore"
	_, h := hooksServerOf(t, &rogue{Store: demoStore(), events: blocksOf(blocks.Block{Type: blocks.Text, ID: "t", Text: text}, blocks.Block{Type: blocks.Heading, Text: "a\u2028b"})})
	_, raw := postScript(t, h, "/ng/plugins/kanban/board", email31)
	for _, l := range strings.Split(raw, "\n") {
		if l != "" && !strings.HasPrefix(l, "event: ") && !strings.HasPrefix(l, "data: ") && !strings.HasPrefix(l, ":") {
			t.Fatalf("a line that is no field: %q", l)
		}
	}
	if strings.Contains(raw, "\r") || strings.Contains(raw, "\u2028") {
		t.Errorf("a break in a datum: %q", raw)
	}
	fs := frames(t, raw)
	for _, f := range fs {
		if f.Lines != 1 && f.Event != "fin" {
			t.Errorf("%s: %d data lines", f.Event, f.Lines)
		}
	}
	if got := eventNames(fs); len(got) != 4 || got[2] != "bloc" || !strings.Contains(assemble(t, fs), "deux\ttrois") {
		t.Errorf("%v", got)
	}
}

// The id of a block is never an attribute id of the page: it may be « lecture » or « redaction-zone », which htmx aims at, and a text that sits
// in a list goes on by its id too.
func TestPluginTextIDsAreData(t *testing.T) {
	s, h := hooksServerOf(t, &rogue{Store: demoStore(), events: []mail.HookEvent{
		{Block: &blocks.Block{Type: blocks.Chat, Role: "assistant", ID: "lecture", Text: "one"}},
		{Block: &blocks.Block{Type: blocks.List, Items: []blocks.Block{{Type: blocks.Text, ID: "redaction-zone", Text: "two"}}}},
		{DeltaID: "lecture", DeltaText: " and more"},
		{DeltaID: "redaction-zone", DeltaText: " nested"},
	}})
	s.hookTimes.throttle = 0
	_, raw := postScript(t, h, "/ng/plugins/kanban/board", email31)
	fs := frames(t, raw)
	body := assemble(t, fs)
	for _, bad := range []string{` id="lecture"`, ` id="redaction-zone"`, `id=lecture`} {
		if strings.Contains(body, bad) || strings.Contains(raw, bad) {
			t.Errorf("%q is an id of the page", bad)
		}
	}
	if count(fs, "texte") != 2 || !strings.Contains(body, `data-bloc-id="lecture"`) || !strings.Contains(body, "one and more") || !strings.Contains(body, "two nested") {
		t.Errorf("%s", body)
	}
}

func ctxWithCancel() (context.Context, context.CancelFunc) {
	return context.WithCancel(context.Background())
}
