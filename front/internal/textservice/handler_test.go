// SPDX-License-Identifier: AGPL-3.0-or-later

package textservice

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/modeltext"
	"github.com/fluid-ng/modules/front/internal/textproto"
)

func post(t *testing.T, h http.Handler, body string, ct string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, textproto.ExtractPath, strings.NewReader(body))
	if ct != "" {
		r.Header.Set("Content-Type", ct)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func problemOf(t *testing.T, w *httptest.ResponseRecorder) textproto.Problem {
	t.Helper()
	if ct := w.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("Content-Type %q, application/problem+json expected (status %d, body %q)", ct, w.Code, w.Body.String())
	}
	var p textproto.Problem
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Status != w.Code {
		t.Errorf("status %d in the body, %d on the wire", p.Status, w.Code)
	}
	return p
}

// The bound of a part is the bound of the extractor: one number, two places.
func TestBoundsAreTheExtractors(t *testing.T) {
	if textproto.MaxPart != modeltext.MaxInput {
		t.Fatalf("textproto.MaxPart %d, modeltext.MaxInput %d", textproto.MaxPart, modeltext.MaxInput)
	}
}

func TestExtractAnswers(t *testing.T) {
	h := New(Handler{})
	w := post(t, h, `{"html":"<p>Hello</p><p style=\"display:none\">TRAP</p>","text":"","budget":1000}`, "application/json")
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Content-Type"))
	}
	var got textproto.ExtractResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Text, "Hello") || strings.Contains(got.Text, "TRAP") || got.Hidden != 1 {
		t.Errorf("answer %+v", got)
	}
	// The charset parameter of the type is allowed.
	if w := post(t, h, `{"budget":10}`, "application/json; charset=utf-8"); w.Code != 200 {
		t.Errorf("charset : %d", w.Code)
	}
}

func TestExtractRefuses(t *testing.T) {
	h := New(Handler{})
	big := strings.Repeat("x", 5)
	max := textproto.MaxBudget
	for _, c := range []struct {
		name, body, ct string
		status         int
		code           string
	}{
		{"not JSON", `nope`, "application/json", 400, textproto.CodeBadRequest},
		{"empty", ``, "application/json", 400, textproto.CodeBadRequest},
		{"an unknown member", `{"budget":5,"extra":1}`, "application/json", 400, textproto.CodeBadRequest},
		{"data after the object", `{"budget":5} {"budget":5}`, "application/json", 400, textproto.CodeBadRequest},
		{"garbage after the object", `{"budget":5}x`, "application/json", 400, textproto.CodeBadRequest},
		{"a wrong type", `{"budget":"5"}`, "application/json", 400, textproto.CodeBadRequest},
		{"no budget", `{"text":"` + big + `"}`, "application/json", 400, textproto.CodeBadRequest},
		{"budget 0", `{"budget":0}`, "application/json", 400, textproto.CodeBadRequest},
		{"budget negative", `{"budget":-1}`, "application/json", 400, textproto.CodeBadRequest},
		{"budget one over", `{"budget":` + itoa(max+1) + `}`, "application/json", 400, textproto.CodeBadRequest},
		{"invalid UTF-8", "{\"text\":\"a\xffb\",\"budget\":5}", "application/json", 400, textproto.CodeBadRequest},
		{"a lone high surrogate", `{"text":"a\ud800b","budget":5}`, "application/json", 400, textproto.CodeBadRequest},
		{"a high surrogate before a letter", `{"text":"\ud83dx","budget":5}`, "application/json", 400, textproto.CodeBadRequest},
		{"a lone low surrogate", `{"text":"a\udc00b","budget":5}`, "application/json", 400, textproto.CodeBadRequest},
		{"a low surrogate first", `{"text":"\ude00\ud83d","budget":5}`, "application/json", 400, textproto.CodeBadRequest},
		{"another type", `{"budget":5}`, "text/plain", 415, textproto.CodeUnsupportedMedia},
		{"no type", `{"budget":5}`, "", 415, textproto.CodeUnsupportedMedia},
	} {
		w := post(t, h, c.body, c.ct)
		if w.Code != c.status {
			t.Errorf("%s : %d, %d expected (%s)", c.name, w.Code, c.status, w.Body.String())
			continue
		}
		if p := problemOf(t, w); p.Code != c.code {
			t.Errorf("%s : code %q, %q expected", c.name, p.Code, c.code)
		}
	}
	// A whole pair, and an escaped backslash before « u », are text and pass.
	for name, body := range map[string]string{
		"a whole pair":             `{"text":"\ud83d\ude00","budget":5}`,
		"an escaped backslash + u": `{"text":"\\ud800","budget":5}`,
		"a bound budget":           `{"budget":` + itoa(max) + `}`,
		"a BMP escape":             `{"text":"\u00e9\ud7ff\ue000","budget":5}`,
	} {
		if w := post(t, h, body, "application/json"); w.Code != 200 {
			t.Errorf("%s : %d (%s)", name, w.Code, w.Body.String())
		}
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestMethodsAndPaths(t *testing.T) {
	h := New(Handler{})
	for _, m := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(m, textproto.ExtractPath, nil))
		if w.Code != 405 || w.Header().Get("Allow") != "POST" || problemOf(t, w).Code != textproto.CodeMethodNotAllowed {
			t.Errorf("%s : %d %q", m, w.Code, w.Header().Get("Allow"))
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, textproto.HealthPath, nil))
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"status":"ok"}` {
		t.Errorf("health : %d %q", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, textproto.HealthPath, nil))
	if w.Code != 405 {
		t.Errorf("POST health : %d", w.Code)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/other", nil))
	if w.Code != 404 {
		t.Errorf("another path : %d", w.Code)
	}
}

// countingBody yields n bytes of padding after a prefix, and counts what is read of it.
type countingBody struct {
	prefix string
	n      int64
	read   int64
	off    int64
}

func (c *countingBody) Read(p []byte) (int, error) {
	if c.off >= c.n {
		return 0, io.EOF
	}
	k := 0
	for k < len(p) && c.off < c.n {
		if c.off < int64(len(c.prefix)) {
			p[k] = c.prefix[c.off]
		} else {
			p[k] = 'a'
		}
		k++
		c.off++
	}
	c.read += int64(k)
	return k, nil
}
func (c *countingBody) Close() error { return nil }

// 413: the bound is played to the byte, and a longer body is not read past it.
func TestBodyBound(t *testing.T) {
	const bound = 1000
	h := New(Handler{MaxBody: bound})
	padded := func(total int) string { // a valid request of exactly total bytes
		head, tail := `{"text":"`, `","budget":5}`
		return head + strings.Repeat("a", total-len(head)-len(tail)) + tail
	}
	if w := post(t, h, padded(bound), "application/json"); w.Code != 200 {
		t.Errorf("MaxBody bytes : %d %s", w.Code, w.Body.String())
	}
	if w := post(t, h, padded(bound+1), "application/json"); w.Code != 413 || problemOf(t, w).Code != textproto.CodeTooLarge {
		t.Errorf("MaxBody+1 bytes : %d", w.Code)
	}
	// A body of a gigabyte is not read: at most MaxBody+1 bytes (and what a read buffer takes past it) are.
	body := &countingBody{prefix: `{"text":"`, n: 1 << 30}
	r := httptest.NewRequest(http.MethodPost, textproto.ExtractPath, body)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 413 || body.read > bound+1+4096 {
		t.Errorf("a gigabyte : %d, %d bytes read", w.Code, body.read)
	}
	// The real bound: a part at MaxPart passes, and a request past MaxBody is refused.
	real := New(Handler{})
	ok := `{"html":"","text":"` + strings.Repeat("a", textproto.MaxPart) + `","budget":5}`
	if w := post(t, real, ok, "application/json"); w.Code != 200 {
		t.Errorf("a part at MaxPart : %d", w.Code)
	}
	over := &countingBody{prefix: `{"text":"`, n: textproto.MaxBody + 1<<20}
	r = httptest.NewRequest(http.MethodPost, textproto.ExtractPath, over)
	r.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	real.ServeHTTP(w, r)
	if w.Code != 413 || over.read > textproto.MaxBody+1+4096 {
		t.Errorf("past MaxBody : %d, %d bytes read", w.Code, over.read)
	}
}

// A request that waits for a place longer than the queue is answered 503 with Retry-After; its body was read and judged first, so
// a refused request holds no place; the place is given back when the extraction ends.
func TestPlacesAndQueue(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	h := New(Handler{Places: 1, QueueWait: 50 * time.Millisecond, Extract: func(ctx context.Context, m modeltext.Mail, b int) modeltext.Result {
		started <- struct{}{}
		<-release
		return modeltext.Result{Text: "x"}
	}})
	var wg sync.WaitGroup
	wg.Add(1)
	var first *httptest.ResponseRecorder
	go func() { defer wg.Done(); first = post(t, h, `{"text":"a","budget":5}`, "application/json") }()
	<-started
	w := post(t, h, `{"text":"b","budget":5}`, "application/json")
	if w.Code != 503 || w.Header().Get("Retry-After") != "1" || problemOf(t, w).Code != textproto.CodeBusy {
		t.Errorf("full : %d %q", w.Code, w.Header().Get("Retry-After"))
	}
	// A bad request is judged before it asks for a place: 400, not 503.
	if w := post(t, h, `{"budget":0}`, "application/json"); w.Code != 400 {
		t.Errorf("a bad request while full : %d", w.Code)
	}
	close(release)
	wg.Wait()
	if first.Code != 200 {
		t.Errorf("the first : %d", first.Code)
	}
	if w := post(t, h, `{"text":"c","budget":5}`, "application/json"); w.Code != 200 {
		t.Errorf("after the place is back : %d", w.Code)
	}
}

// The extraction that goes past its time is answered 422 with no Retry-After (the same mail would take as long again), and keeps
// its place until it ends: a request that comes while it is held is told busy, with Retry-After.
func TestExtractionTimeout(t *testing.T) {
	release := make(chan struct{})
	h := New(Handler{Places: 1, Timeout: 30 * time.Millisecond, QueueWait: 20 * time.Millisecond,
		Extract: func(ctx context.Context, m modeltext.Mail, b int) modeltext.Result {
			<-release
			return modeltext.Result{}
		}})
	w := post(t, h, `{"text":"a","budget":5}`, "application/json")
	if w.Code != 422 || w.Header().Get("Retry-After") != "" || problemOf(t, w).Code != textproto.CodeTimeout {
		t.Fatalf("%d %q %s", w.Code, w.Header().Get("Retry-After"), w.Body.String())
	}
	if w := post(t, h, `{"text":"a","budget":5}`, "application/json"); w.Code != 503 || w.Header().Get("Retry-After") != "1" ||
		problemOf(t, w).Code != textproto.CodeBusy {
		t.Errorf("the place is still held : %d", w.Code)
	}
	close(release)
	time.Sleep(50 * time.Millisecond)
}

// A caller that leaves is not answered, and its extraction is told (its context ends).
func TestCallerLeaves(t *testing.T) {
	told := make(chan struct{})
	h := New(Handler{Extract: func(ctx context.Context, m modeltext.Mail, b int) modeltext.Result {
		<-ctx.Done()
		close(told)
		return modeltext.Result{}
	}})
	ctx, cancel := context.WithCancel(context.Background())
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, textproto.ExtractPath, strings.NewReader(`{"text":"a","budget":5}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	h.ServeHTTP(w, r)
	select {
	case <-told:
	case <-time.After(2 * time.Second):
		t.Fatal("the extraction was not told that the caller left")
	}
	if w.Body.Len() != 0 {
		t.Errorf("an answer to a caller that left : %q", w.Body.String())
	}
}

// What the service returns over a real Unix socket is what modeltext.Extract returns in process, field for field, on the corpus
// of the extractor.
func TestServiceEqualsInProcess(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "t.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: New(Handler{Places: 4})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}, Timeout: 30 * time.Second}

	type item struct {
		name string
		mail modeltext.Mail
	}
	var items []item
	f, err := os.Open("../modeltext/testdata/hostile-model.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var m struct {
			ID   string `json:"id"`
			HTML string `json:"html"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		items = append(items, item{"hostile/" + m.ID, modeltext.Mail{HTML: m.HTML, Text: m.Text}})
	}
	files, _ := filepath.Glob("../modeltext/testdata/ordinary/*.html")
	for _, p := range files {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, item{"ordinary/" + filepath.Base(p), modeltext.Mail{HTML: string(b), Filtered: true}})
	}
	if len(items) < 600 {
		t.Fatalf("a corpus of %d mails", len(items))
	}
	for _, it := range items {
		req := textproto.ExtractRequest{HTML: it.mail.HTML, Text: it.mail.Text, Filtered: it.mail.Filtered, Budget: 4000}
		body, _ := json.Marshal(req)
		res, err := client.Post("http://unix"+textproto.ExtractPath, "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		var got textproto.ExtractResponse
		err = json.NewDecoder(res.Body).Decode(&got)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("%s : %d %v", it.name, res.StatusCode, err)
		}
		r := modeltext.Extract(context.Background(), it.mail, 4000)
		want := textproto.ExtractResponse{Text: r.Text, Truncated: r.Truncated, Hidden: r.Hidden, Invisible: r.Invisible,
			Misleading: r.Misleading, Deceptive: r.Deceptive, StylesUnevaluated: r.StylesUnevaluated, PlainDiffers: r.PlainDiffers, Folded: r.Folded}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s : the service says %+v, in process %+v", it.name, got, want)
		}
	}
}

// The request that is cut, filtered or given a budget says so to the extractor: the wire carries every member.
func TestWireReachesTheExtractor(t *testing.T) {
	var got modeltext.Mail
	var budget int
	h := New(Handler{Extract: func(ctx context.Context, m modeltext.Mail, b int) modeltext.Result {
		got, budget = m, b
		return modeltext.Result{Text: "ok"}
	}})
	w := post(t, h, `{"html":"<p>h</p>","text":"t","filtered":true,"htmlCut":true,"textCut":true,"budget":77}`, "application/json")
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if want := (modeltext.Mail{HTML: "<p>h</p>", Text: "t", Filtered: true, HTMLCut: true, TextCut: true}); got != want || budget != 77 {
		t.Errorf("the extractor got %+v, budget %d", got, budget)
	}
	// The members are told apart one by one.
	for _, c := range []struct {
		body string
		want modeltext.Mail
	}{
		{`{"filtered":true,"budget":1}`, modeltext.Mail{Filtered: true}},
		{`{"htmlCut":true,"budget":1}`, modeltext.Mail{HTMLCut: true}},
		{`{"textCut":true,"budget":1}`, modeltext.Mail{TextCut: true}},
	} {
		post(t, h, c.body, "application/json")
		if got != c.want {
			t.Errorf("%s : %+v", c.body, got)
		}
	}
}

// What the request holds in memory is bounded before its body is read: past Reading requests, the next is answered busy, unread.
func TestReadingBound(t *testing.T) {
	gate := make(chan struct{})
	h := New(Handler{Places: 1, Reading: 2, QueueWait: time.Minute, Extract: func(ctx context.Context, m modeltext.Mail, b int) modeltext.Result {
		<-gate
		return modeltext.Result{}
	}})
	var wg sync.WaitGroup
	for range 2 { // one runs, one waits for the place: both are held
		wg.Add(1)
		go func() { defer wg.Done(); post(t, h, `{"text":"a","budget":5}`, "application/json") }()
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(h.readers) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the two requests never took their place")
		}
		time.Sleep(time.Millisecond)
	}
	body := &countingBody{prefix: `{"text":"`, n: 8 << 20}
	r := httptest.NewRequest(http.MethodPost, textproto.ExtractPath, body)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 503 || w.Header().Get("Retry-After") != "1" || problemOf(t, w).Code != textproto.CodeBusy || body.read != 0 {
		t.Errorf("a third request : %d, %d bytes read", w.Code, body.read)
	}
	close(gate)
	wg.Wait()
	if len(h.readers) != 0 || len(h.slots) != 0 {
		t.Errorf("places not given back: %d reading, %d running", len(h.readers), len(h.slots))
	}
}

// The service stopping answers what waits, what runs and what comes, 503 unavailable; a caller that left is not answered.
func TestStopping(t *testing.T) {
	down, stop := context.WithCancel(context.Background())
	running := make(chan struct{}, 1)
	h := New(Handler{Places: 1, Down: down, QueueWait: time.Minute, Extract: func(ctx context.Context, m modeltext.Mail, b int) modeltext.Result {
		running <- struct{}{}
		<-ctx.Done() // the extractor gives back when its context ends
		return modeltext.Result{}
	}})
	var wg sync.WaitGroup
	answers := make([]*httptest.ResponseRecorder, 2)
	for i := range answers {
		wg.Add(1)
		go func() { defer wg.Done(); answers[i] = post(t, h, `{"text":"a","budget":5}`, "application/json") }()
		if i == 0 {
			<-running // the first runs, the second waits for the place
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(h.readers) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the second never waited")
		}
		time.Sleep(time.Millisecond)
	}
	stop()
	wg.Wait()
	for i, w := range answers {
		if w.Code != 503 || w.Header().Get("Retry-After") != "" || problemOf(t, w).Code != textproto.CodeUnavailable {
			t.Errorf("request %d (running or waiting) : %d %s", i, w.Code, w.Body.String())
		}
	}
	if w := post(t, h, `{"text":"a","budget":5}`, "application/json"); w.Code != 503 || problemOf(t, w).Code != textproto.CodeUnavailable {
		t.Errorf("a new request : %d", w.Code)
	}
}

// A panic of the extractor stops that request only: its place is given back, the next one is served, and the value of the panic,
// which may hold a piece of the mail, is in no journal: ours holds its type, net/http's nothing.
func TestPanicIsContained(t *testing.T) {
	var ours, theirs syncBuffer
	h := New(Handler{Places: 1, Log: slog.New(slog.NewTextHandler(&ours, nil)), Extract: func(ctx context.Context, m modeltext.Mail, b int) modeltext.Result {
		if m.Text == "boom" {
			panic("hostile mail")
		}
		return modeltext.Result{Text: "fine"}
	}})
	srv := httptest.NewUnstartedServer(h)
	srv.Config.ErrorLog = log.New(&theirs, "", 0)
	srv.Start()
	defer srv.Close()
	do := func(text string) (int, error) {
		res, err := http.Post(srv.URL+textproto.ExtractPath, "application/json", strings.NewReader(`{"text":"`+text+`","budget":5}`))
		if err != nil {
			return 0, err
		}
		res.Body.Close()
		return res.StatusCode, nil
	}
	if _, err := do("boom"); err == nil {
		t.Error("the panicking request was answered")
	}
	for range 3 {
		if code, err := do("fine"); err != nil || code != 200 {
			t.Fatalf("the request after the panic : %d %v", code, err)
		}
	}
	if len(h.slots) != 0 || len(h.readers) != 0 {
		t.Errorf("places not given back: %d running, %d reading", len(h.slots), len(h.readers))
	}
	if strings.Contains(ours.String(), "hostile mail") || strings.Contains(theirs.String(), "hostile mail") {
		t.Errorf("the value of the panic is in a journal:\n%s\n%s", ours.String(), theirs.String())
	}
	if !strings.Contains(ours.String(), "extractor panicked") || !strings.Contains(ours.String(), "type=string") {
		t.Errorf("the panic left no trace of its type in our journal: %s", ours.String())
	}
	// A panic after the request left is only journaled: nothing waits for it.
	gate := make(chan struct{})
	h2 := New(Handler{Places: 1, Timeout: 20 * time.Millisecond, Extract: func(ctx context.Context, m modeltext.Mail, b int) modeltext.Result {
		<-gate
		panic("late")
	}})
	if w := post(t, h2, `{"text":"a","budget":5}`, "application/json"); w.Code != 422 {
		t.Errorf("a late panic : %d", w.Code)
	}
	close(gate)
	time.Sleep(50 * time.Millisecond)
	if len(h2.slots) != 0 {
		t.Error("the place of a late panic is not back")
	}
}

// No goroutine stays after the requests: the ones that left, the ones that timed out, the ones refused.
func TestNoGoroutineLeft(t *testing.T) {
	before := runtime.NumGoroutine()
	h := New(Handler{Places: 2, Timeout: 20 * time.Millisecond, Extract: func(ctx context.Context, m modeltext.Mail, b int) modeltext.Result {
		if m.Text == "slow" {
			<-ctx.Done()
		}
		return modeltext.Result{}
	}})
	for range 20 {
		post(t, h, `{"text":"slow","budget":5}`, "application/json")
		post(t, h, `{"text":"quick","budget":5}`, "application/json")
		post(t, h, `{"budget":0}`, "application/json")
		ctx, cancel := context.WithCancel(context.Background())
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, textproto.ExtractPath, strings.NewReader(`{"text":"slow","budget":5}`))
		r.Header.Set("Content-Type", "application/json")
		go func() { time.Sleep(5 * time.Millisecond); cancel() }()
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before+2 { // the test's own timers may be a moment behind
		if time.Now().After(deadline) {
			t.Fatalf("%d goroutines before, %d after", before, runtime.NumGoroutine())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The members are matched as encoding/json matches them, whatever their case: a caller sends the exact names of the wire.
func TestMemberCaseIsLenient(t *testing.T) {
	h := New(Handler{})
	if w := post(t, h, `{"HTML":"<p>x</p>","Budget":50}`, "application/json"); w.Code != 200 {
		t.Errorf("%d", w.Code)
	}
}

// Two paths cost memory, and they are measured apart.
//
// The refused one: a mail that weighs more than the work bound of the extractor (modeltext, maxWork) is weighed on its source, then not
// parsed: its text is withheld. Whatever its shape, what is held is the body, the decoder's copy of it, the two texts and the weighing.
// Ten shapes at MaxPart say so (refused/<form>).
//
// The accepted one, which is the worst of all: a mail just under the bound is read into a whole tree, filtered, folded and extracted.
// A comment weighs a few units whatever its length, so a mail of MaxPart can hold at the bound the most it allows, and a comment to
// fill it (accepted/<form>). Each form is sized by search to its edge (the largest it can be and still be read: its witness word
// comes out and its styles are evaluated), then checked to be at the edge: one per cent more, and it is withheld. The sizes below are
// the edge of the weights of today: when the weights change, the test says that a form is no longer at its edge, and they are found
// again with FIND_EDGES=1.
//
//	go test -v -run 'TestWorstCaseMemory/accepted/<form>' ./internal/textservice/     one form per process, for a VmHWM of its own
//
// The peak of the heap above the quiet one, and the resident high-water mark (VmHWM, what MemoryMax counts), are logged for each.
// The core sizes its ceiling of simultaneous calls with the largest of the accepted forms, and the unit its MemoryMax from it and from
// -reading.
func TestWorstCaseMemory(t *testing.T) {
	if testing.Short() {
		t.Skip("takes seconds")
	}
	fill := func(unit string) string { // MaxPart bytes of unit, cut at a byte
		return strings.Repeat(unit, textproto.MaxPart/len(unit)+1)[:textproto.MaxPart]
	}
	const ctrl = "\x01\u2028" // twelve bytes encoded
	controls := strings.Repeat(ctrl, textproto.MaxPart/12)
	forms := []struct{ name, html, text string }{
		{"mixed", fill(`<div style='display:none'><p>hidden</p></div><p>visible <a href='https://a.example/x'>b.example</a></p>`), fill("plain text line ")},
		{"p-siblings", fill("<p>"), ""},
		{"b-siblings", fill("<b>x</b>"), ""},
		{"a-siblings", fill("<a href=x>"), ""},
		{"nesting-128", fill(strings.Repeat("<div>", 128) + strings.Repeat("</div>", 128)), ""},
		{"nesting-open", fill("<div>"), ""},
		{"stylesheet", "<style>" + fill("a{color:red;margin:0}")[:textproto.MaxPart-16] + "</style><p>x</p>", ""},
		{"attributes", fill("<p a=1 b=2 c=3 d=4 e=5 f=6 g=7 h=8 i=9 j=10>"), ""},
		{"controls", "", controls},
		{"html-and-controls", fill("<p>"), controls},
	}
	t.Run("refused", func(t *testing.T) {
		for _, f := range forms {
			t.Run(f.name, func(t *testing.T) { measure(t, f.name, f.html, f.text) })
		}
	})
	// The accepted forms: core(n) is the part that weighs, grown by n; the comment fills the rest.
	const witness = "WITNESSWORD"
	accepted := []struct {
		name  string
		edge  int // the largest n that is still read; 0: to be found with FIND_EDGES=1
		hi    int
		build func(n int) string
	}{
		{"p-elements", 19046, 40000, func(n int) string { return "<p>" + witness + "</p>" + strings.Repeat("<p>x</p>", n) }},
		{"visible-text", 1999588, 4 << 20, func(n int) string { return "<p>" + witness + " " + strings.Repeat("x", n) + "</p>" }},
		{"attribute-values", 1999589, 4 << 20, func(n int) string { return "<p title=" + strings.Repeat("x", n) + ">" + witness + "</p>" }},
		{"stylesheet", 8544, 1 << 20, func(n int) string {
			return "<style>" + strings.Repeat("a{color:red;margin:0}", n) + "</style><p>" + witness + "</p>"
		}},
		{"nesting-deep", 510, 40000, func(n int) string { return strings.Repeat("<div>", n) + witness + strings.Repeat("</div>", n) }},
	}
	read := func(src string) bool {
		r := modeltext.Extract(context.Background(), modeltext.Mail{HTML: src}, 4000)
		return strings.Contains(r.Text, witness) && !r.StylesUnevaluated
	}
	pad := func(core string) string { // a comment, which weighs a few units whatever its length, to MaxPart bytes
		const open, shut = "<!--", "-->"
		if len(core)+len(open)+len(shut) >= textproto.MaxPart {
			return core
		}
		return core + open + strings.Repeat("x", textproto.MaxPart-len(core)-len(open)-len(shut)) + shut
	}
	if os.Getenv("FIND_EDGES") == "1" {
		for _, f := range accepted {
			lo, hi := 1, f.hi
			for lo < hi { // the largest n that is read
				mid := (lo + hi + 1) / 2
				if read(f.build(mid)) {
					lo = mid
				} else {
					hi = mid - 1
				}
			}
			t.Logf("EDGE %s %d", f.name, lo)
		}
		return
	}
	t.Run("accepted", func(t *testing.T) {
		for _, f := range accepted {
			for _, withText := range []bool{false, true} {
				name := f.name
				text := ""
				if withText {
					name += "+controls"
					text = controls
				}
				t.Run(name, func(t *testing.T) {
					if f.edge == 0 {
						t.Fatal("no edge for this form: FIND_EDGES=1 go test -v -run TestWorstCaseMemory ./internal/textservice/")
					}
					core := f.build(f.edge)
					if len(core) >= textproto.MaxPart {
						t.Fatalf("the form at its edge is %d bytes, over MaxPart", len(core))
					}
					if !read(core) {
						t.Fatalf("%s at n=%d is no longer read: the weights moved, find the edge again", f.name, f.edge)
					}
					if over := f.edge + f.edge/100 + 1; read(f.build(over)) {
						t.Fatalf("%s at n=%d (1 %% more) is still read: it is not at the edge", f.name, over)
					}
					measure(t, name, pad(core), text)
				})
			}
		}
	})
}

// measure sends one request of the two parts over a real server and logs the peak of its heap and the resident high-water mark.
func measure(t *testing.T, name, htmlPart, textPart string) {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // a caller that sends HTML does not turn each « < » into six bytes: the bound is on the encoded weight
	if err := enc.Encode(textproto.ExtractRequest{HTML: htmlPart, Text: textPart, Budget: 4000}); err != nil {
		t.Fatal(err)
	}
	body := buf.Bytes()
	if len(body) > textproto.MaxBody {
		t.Fatalf("the form is %d bytes, past MaxBody", len(body))
	}
	h := New(Handler{Places: 1, Timeout: 10 * time.Minute})
	srv := httptest.NewServer(h)
	defer srv.Close()
	runtime.GC()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)
	stop := make(chan struct{})
	peak := make(chan uint64, 1)
	go func() {
		var top uint64
		for {
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			top = max(top, m.HeapInuse)
			select {
			case <-stop:
				peak <- top
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
	}()
	start := time.Now()
	res, err := http.Post(srv.URL+textproto.ExtractPath, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var got textproto.ExtractResponse
	_ = json.NewDecoder(res.Body).Decode(&got)
	res.Body.Close()
	close(stop)
	top := <-peak
	if res.StatusCode != 200 {
		t.Fatalf("status %d", res.StatusCode)
	}
	t.Logf("%s: request of %d bytes, answered in %s; heap above the quiet one at the peak: %d MiB (quiet %d MiB, peak %d MiB); %s; answer: stylesUnevaluated=%v hidden=%d",
		name, len(body), time.Since(start).Round(time.Millisecond), (top-min(top, base.HeapInuse))>>20, base.HeapInuse>>20, top>>20, vmHWM(),
		got.StylesUnevaluated, got.Hidden)
	if top > 8<<30 {
		t.Errorf("a heap of %d MiB for one request", top>>20)
	}
}

// vmHWM is the resident high-water mark of the process, from /proc (Linux), or "" elsewhere.
func vmHWM() string {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "VmHWM:") {
			return strings.Join(strings.Fields(l), " ")
		}
	}
	return ""
}

// syncBuffer is a journal that several goroutines write.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }
