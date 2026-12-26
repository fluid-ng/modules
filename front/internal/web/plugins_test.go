// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/html"

	"github.com/fluid-ng/modules/front/internal/blocks"
	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func hooksServerOf(t *testing.T, store mail.Store) (*Server, http.Handler) {
	t.Helper()
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	s, err := New(store, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return now }
	return s, s.Handler()
}

func hooksServer(t *testing.T, store mail.Store) http.Handler {
	t.Helper()
	_, h := hooksServerOf(t, store)
	return h
}

func demoStore() *demo.Store {
	s := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	s.SetHookPause(0)
	return s
}

// frame is an event of the stream the page gives the browser.
type frame struct {
	Event string
	Data  map[string]any
	Lines int // how many data lines it had
}

// frames reads a stream of events as the browser does (WHATWG HTML § 9.2.6): lines end by CR, LF or CRLF, a comment is nothing, a blank line ends the
// event.
func frames(t *testing.T, body string) []frame {
	t.Helper()
	var out []frame
	var cur frame
	var data []string
	for _, l := range regexp.MustCompile(`\r\n|\r|\n`).Split(body, -1) {
		switch {
		case l == "":
			if cur.Event != "" || len(data) > 0 {
				cur.Lines = len(data)
				if err := json.Unmarshal([]byte(strings.Join(data, "\n")), &cur.Data); err != nil {
					t.Fatalf("data is not JSON: %q: %v", data, err)
				}
				out = append(out, cur)
			}
			cur, data = frame{}, nil
		case strings.HasPrefix(l, ":"):
		case strings.HasPrefix(l, "event: "):
			cur.Event = strings.TrimPrefix(l, "event: ")
		case strings.HasPrefix(l, "data: "):
			data = append(data, strings.TrimPrefix(l, "data: "))
		default:
			t.Fatalf("a line that is no field: %q", l)
		}
	}
	return out
}

// assemble does what plugins.js does with the events: the start, the blocks after it, the texts replaced by their block's id (a data attribute),
// the problem at the end. It gives the panel's HTML.
func assemble(t *testing.T, fs []frame) string {
	t.Helper()
	var start string
	var blocks []string
	var problem string
	for _, f := range fs {
		h, _ := f.Data["html"].(string)
		switch f.Event {
		case "debut":
			start = h
		case "bloc":
			blocks = append(blocks, h)
		case "texte":
			id, _ := f.Data["id"].(string)
			re := regexp.MustCompile(`(?s)(data-bloc-id="` + regexp.QuoteMeta(id) + `"[^>]*>)(.*?)(</div>)`)
			for i, b := range blocks {
				if re.MatchString(b) {
					blocks[i] = re.ReplaceAllString(b, "${1}"+strings.ReplaceAll(h, "$", "$$")+"${3}")
				}
			}
		case "probleme":
			problem = h
		}
	}
	return start + strings.Join(blocks, "") + problem
}

// callHook is what the page's script sends when a point is used; it gives the stream's events, and the panel they make.
func callHook(t *testing.T, h http.Handler, plugin, hook string, form url.Values) (*http.Response, string) {
	t.Helper()
	res, body := postScript(t, h, "/ng/plugins/"+plugin+"/"+hook, form)
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		return res, body
	}
	return res, assemble(t, frames(t, body))
}

// rogue is a source whose plugin answers what it likes: the page does not trust it, as it does not trust the core's relay.
type rogue struct {
	*demo.Store
	events []mail.HookEvent // what the stream gives, then EOF (or err)
	err    error            // a failure before any answer
	endErr error            // what ends the stream
	gap    time.Duration    // a wait before each event
	hang   bool             // the stream says nothing after its events, until the caller goes
	mu     sync.Mutex
	calls  []mail.HookCall
	closed int
}

func blocksOf(bs ...blocks.Block) []mail.HookEvent {
	var out []mail.HookEvent
	for i := range bs {
		out = append(out, mail.HookEvent{Block: &bs[i]})
	}
	return out
}

type rogueStream struct {
	r *rogue
	i int
}

func (s *rogueStream) Next(ctx context.Context) (mail.HookEvent, error) {
	if s.r.gap > 0 {
		select {
		case <-time.After(s.r.gap):
		case <-ctx.Done():
			return mail.HookEvent{}, ctx.Err()
		}
	}
	if s.i < len(s.r.events) {
		s.i++
		return s.r.events[s.i-1], nil
	}
	if s.r.hanging() {
		<-ctx.Done()
		return mail.HookEvent{}, ctx.Err()
	}
	if s.r.endErr != nil {
		return mail.HookEvent{}, s.r.endErr
	}
	return mail.HookEvent{}, io.EOF
}

func (s *rogueStream) Close() error {
	s.r.mu.Lock()
	s.r.closed++
	s.r.mu.Unlock()
	return nil
}

func (r *rogue) InvokeHook(_ context.Context, c mail.HookCall) (mail.HookStream, error) {
	r.mu.Lock()
	r.calls = append(r.calls, c)
	r.mu.Unlock()
	if r.err != nil {
		return nil, r.err
	}
	return &rogueStream{r: r}, nil
}

func (r *rogue) hanging() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hang
}

func (r *rogue) setHang(v bool) {
	r.mu.Lock()
	r.hang = v
	r.mu.Unlock()
}

func (r *rogue) closedCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closed
}

func (r *rogue) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

var email31 = url.Values{"type": {"Email"}, "id": {"31"}}

func with(base url.Values, kv ...string) url.Values {
	out := url.Values{}
	for k, v := range base {
		out[k] = v
	}
	for i := 0; i+1 < len(kv); i += 2 {
		out.Set(kv[i], kv[i+1])
	}
	return out
}

// The page offers the plugins where the source has them: a button in the rail, the panel, and the slot of the menu of a message, which
// lists the points when it opens; a source without them shows none of it.
func TestPluginPlaces(t *testing.T) {
	res, page := get(t, hooksServer(t, demoStore()), "/ng/d/2/m/3", nil)
	if res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
	for _, want := range []string{`id="plugin-panneau"`, `hx-get="/ng/plugins/panneaux"`, `data-plugin-menu hx-get="/ng/plugins/menu?type=Email&amp;id=3`, `/static/plugins.js`} {
		if !strings.Contains(page, want) {
			t.Errorf("manque %q", want)
		}
	}
	bare := hooksServer(t, struct{ mail.Store }{demoStore()})
	_, page = get(t, bare, "/ng/d/2/m/3", nil)
	if strings.Contains(page, "plugin-panneau") || strings.Contains(page, "data-plugin-menu") || strings.Contains(page, "plugins/panneaux") {
		t.Errorf("une source sans plugin n'en montre pas")
	}
	if res, _ := get(t, bare, "/ng/plugins/menu?type=Email&id=31", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("sans plugin : %d", res.StatusCode)
	}
}

func TestPluginMenu(t *testing.T) {
	h := hooksServer(t, demoStore())
	res, body := get(t, h, "/ng/plugins/menu?type=Email&id=31", nil)
	if res.StatusCode != 200 || !strings.Contains(body, ">Create a task<") || !strings.Contains(body, `data-plugin="kanban" data-hook="create-task" data-type="Email" data-id="31"`) ||
		!strings.Contains(body, ">Notes<") || !strings.Contains(body, ">Assistant<") || strings.Contains(body, "hx-vals") {
		t.Errorf("%d %s", res.StatusCode, body)
	}
	if _, body = get(t, h, "/ng/plugins/menu?type=Email&id=nope", nil); !strings.Contains(body, "Ce message n’est pas dans votre compte.") {
		t.Errorf("un message qui n'y est pas : %s", body)
	}
	for _, q := range []string{"type=Email&id=a%20b", "type=Email", "id=31", "type=Thread&id=31", "type=&id="} {
		if res, _ = get(t, h, "/ng/plugins/menu?"+q, nil); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s : %d", q, res.StatusCode)
		}
	}
	_, body = get(t, h, "/ng/plugins/panneaux", nil)
	if !strings.Contains(body, ">Kanban<") || !strings.Contains(body, ">Notes<") || strings.Contains(body, "Create a task") || strings.Contains(body, `data-type=`) {
		t.Errorf("seuls les panneaux, sans message : %s", body)
	}
}

// A kanban, from a message: a link to its page, then the form with the subject, then the card, then the panel with a link to the message.
func TestPluginKanban(t *testing.T) {
	h := hooksServer(t, demoStore())
	res, body := callHook(t, h, "kanban", "create-task", with(email31, "titre", "Create a task"))
	if res.StatusCode != 200 || !strings.Contains(body, `<a class="bloc-url" href="https://kanban.example.com/oauth/start" target="_blank" rel="noopener noreferrer">Link Kanban</a>`) ||
		!strings.Contains(body, `>kanban.example.com<`) {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	_, body = callHook(t, h, "kanban", "create-task", email31)
	if !strings.Contains(body, `name="f_title"`) || !strings.Contains(body, `data-plugin-form data-plugin-action="/create"`) || !strings.Contains(body, `<option value="inbox"`) {
		t.Fatalf("le formulaire : %s", body)
	}
	_, body = callHook(t, h, "kanban", "create-task", with(email31, "action", "/create", "f_title", "Payer la facture", "f_board", "projects"))
	if !strings.Contains(body, "Task created.") || !strings.Contains(body, `href="https://kanban.example.com/cards/1"`) {
		t.Fatalf("la carte : %s", body)
	}
	_, body = callHook(t, h, "kanban", "board", email31)
	if !strings.Contains(body, "Payer la facture") || !strings.Contains(body, `<a class="bloc-lien" href="/ng/d/2/m/`) || !strings.Contains(body, `data-plugin-action="/refresh"`) {
		t.Errorf("le panneau : %s", body)
	}
}

// hostile is what a plugin may write to hurt: HTML, a script, a link outside in the Markdown, a link to a message that is not there, a javascript:
// address, a user name in an address, a tone that is a class, a title that is HTML.
var hostile = []blocks.Block{
	{Type: blocks.Heading, Text: `<img src=x onerror=alert(1)>`},
	{Type: blocks.Text, Text: "[dehors](https://evil.example/) [absent](nope) [là](31) https://bare.example/ a@b.example"},
	{Type: blocks.Link, Target: "nope", Label: `<b>absent</b>`},
	{Type: blocks.Link, Target: "31", Label: "présent"},
	{Type: blocks.URL, URL: "javascript:alert(1)", Label: `<i>piège</i>`},
	{Type: blocks.URL, URL: "https://banque.example@pirate.example/", Label: "banque"},
	{Type: blocks.URL, URL: "https://bücher.example:8443/x", Label: "ok"},
	{Type: blocks.Badge, Text: `<u>b</u>`, Tone: `"><script>`},
	{Type: blocks.Table, Columns: []string{"<c>"}, Rows: [][]string{{`<td onclick=1>`}}},
	{Type: blocks.Form, Action: "/x", Submit: `<s>`, Fields: []blocks.Field{{Name: "a", Label: `<l>`, Kind: "text", Value: `"><script>alert(1)</script>`}}},
}

var hostileBad = []string{"<script", "<img", "<b>", "<i>", "<u>", "<td onclick", "<l>", "<s>", `href="javascript`, `href="https://evil.example`, `href="nope`, "pirate.example",
	`href="https://bare.example`, `href="mailto`, `bloc-ton-&#34;`, `bloc-ton-"`}

// The page does not take what the validator does not: each block above that the API 1.0 refuses is a problem of the stream, and nothing of it goes out.
func TestPluginHostileIsRefused(t *testing.T) {
	for i, b := range hostile {
		_, h := hooksServerOf(t, &rogue{Store: demoStore(), events: blocksOf(b)})
		_, raw := postScript(t, h, "/ng/plugins/kanban/board", email31)
		fs := frames(t, raw)
		last := fs[len(fs)-1].Event
		refused := b.Type == blocks.URL && b.URL != "https://bücher.example:8443/x" || b.Type == blocks.Badge || i == 1
		if refused != (last == "probleme") {
			t.Errorf("block %d (%s): ends by %s", i, b.Type, last)
		}
		if refused {
			for _, bad := range []string{"evil.example", "pirate.example", "javascript", "<script"} {
				if strings.Contains(raw, bad) {
					t.Errorf("block %d: %q went out: %s", i, bad, raw)
				}
			}
		}
	}
}

// What a plugin writes is drawn as text and as nothing else, even if what it wrote got here: the page draws each block from its tree and its
// templates, and the validator is a second guard, not the only one. Here the blocks are drawn without it.
func TestPluginHostileIsDrawnAsText(t *testing.T) {
	s, _ := hooksServerOf(t, demoStore())
	links := &linkCache{s: s, ctx: context.Background(), refs: map[string]mail.MessageRef{}, asked: map[string]bool{}}
	links.resolve(messageIDs(hostile))
	var all strings.Builder
	for _, b := range hostile {
		var one strings.Builder
		if err := s.tpl.For(languageOf("", "fr")).ExecuteTemplate(&one, "bloc", blocde("31", s.viewOf(b, links))); err != nil {
			t.Fatal(err)
		}
		all.WriteString(one.String())
	}
	body := all.String()
	for _, bad := range hostileBad {
		if strings.Contains(body, bad) {
			t.Errorf("%q dans la page :\n%s", bad, body)
		}
	}
	for _, want := range []string{`&lt;img`, `dehors absent <a href="/ng/d/2/m/3/msg/31">là</a>`, `class="bloc-lien-absent"`, `xn--bcher-kva.example:8443`, `href="https://xn--bcher-kva.example:8443/x"`} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %q :\n%s", want, body)
		}
	}
}

// A block the validator takes is drawn as it comes: the same hostile text, in the blocks the API 1.0 allows.
func TestPluginHostileThatIsTaken(t *testing.T) {
	src := &rogue{Store: demoStore(), events: blocksOf(hostile[0], hostile[2], hostile[3], hostile[6], hostile[8], hostile[9])}
	h := hooksServer(t, src)
	res, body := callHook(t, h, "kanban", "board", with(email31, "titre", `<script>t</script>`))
	if res.StatusCode != 200 || strings.Contains(body, "Ce plugin a répondu") {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	for _, bad := range hostileBad {
		if strings.Contains(body, bad) {
			t.Errorf("%q dans la page :\n%s", bad, body)
		}
	}
	if !strings.Contains(body, `class="bloc-lien-absent"`) || !strings.Contains(body, `href="/ng/d/2/m/3/msg/31"`) || !strings.Contains(body, `href="https://xn--bcher-kva.example:8443/x"`) {
		t.Errorf("%s", body)
	}
}

// The page says why in its own words, by the code of the failure, never by what the core or the plugin wrote; it says so as a problem of the stream.
func TestPluginFailures(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{&mail.HookFailure{Status: 404, Code: mail.HookUnknown}, "Ce plugin n’est pas offert à votre compte."},
		{&mail.HookFailure{Status: 400, Code: mail.HookBadRequest}, "Le plugin n’a pas pu prendre cette demande."},
		{&mail.HookFailure{Status: 403, Code: mail.HookNoAccount}, "Ce compte n’est pas l’un de ceux de votre session."},
		{&mail.HookFailure{Status: 504, Code: mail.HookTimeout}, "Le plugin n’a pas répondu à temps."},
		{&mail.HookFailure{Status: 429, Code: mail.HookBusy, RetryAfter: 30 * time.Second}, "Trop d’appels aux plugins"},
		{&mail.HookFailure{Status: 502, Code: mail.HookBadBlocks}, "Ce plugin a répondu d’une façon que le webmail ne lit pas."},
		{&mail.HookFailure{Status: 502, Code: "x_detail_secret"}, "Le plugin n’est pas disponible."},
		{mail.ErrNotOffered, "Les plugins ne sont pas offerts sur ce message."},
		{io.ErrUnexpectedEOF, "Le plugin n’est pas disponible."},
	} {
		for _, where := range []string{"before", "after"} {
			src := &rogue{Store: demoStore()}
			if where == "before" {
				src.err = c.err
			} else {
				src.events, src.endErr = blocksOf(blocks.Block{Type: blocks.Text, Text: "so far"}), c.err
			}
			h := hooksServer(t, src)
			_, raw := postScript(t, h, "/ng/plugins/kanban/board", email31)
			fs := frames(t, raw)
			body := assemble(t, fs)
			if last := fs[len(fs)-1]; last.Event != "probleme" || !strings.Contains(body, c.want) || strings.Contains(body, "detail_secret") || strings.Contains(body, "unexpected") {
				t.Errorf("%v %s: %s", c.err, where, body)
			}
			if where == "after" && !strings.Contains(body, "so far") {
				t.Errorf("the text that came is kept: %s", body)
			}
			if where == "before" && src.closedCount() != 0 {
				t.Errorf("no stream was made")
			}
		}
	}
}

// What the page sends to the core's relay is what the user did, bounded: the fields by their names, the object and the action; the session of the
// webmail is the source's, never in the call.
func TestPluginCallIsWhatTheUserDid(t *testing.T) {
	src := &rogue{Store: demoStore(), events: blocksOf(blocks.Block{Type: blocks.Text, Text: "ok"})}
	h := hooksServer(t, src)
	for _, bad := range []url.Values{
		with(email31, "action", "/créer"),
		with(email31, "action", "go", "f_B", "x"),
		with(email31, "f_a", strings.Repeat("é", 4001)),
		with(email31, "f_a", "x"),          // a form without its action
		{"type": {"Email"}},                // a type without an id
		{"id": {"31"}},                     // an id without a type
		{"type": {"Thread"}, "id": {"t1"}}, // a type that is not Email
		{"type": {"Email"}, "id": {"a b"}}, // an id that is not one
		with(email31, "action", strings.Repeat("a", 257)),
	} {
		if res, _ := postScript(t, h, "/ng/plugins/kanban/board", bad); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%v: %d", bad, res.StatusCode)
		}
	}
	if res, _ := postScript(t, h, "/ng/plugins/bad%20name/board", email31); res.StatusCode != http.StatusNotFound {
		t.Errorf("a name that is not one: %d", res.StatusCode)
	}
	callHook(t, h, "kanban", "board", with(email31, "action", "go", "f_a", "x", "csrf", "y", "autre", "z", "f_b_2", strings.Repeat("é", 4000)))
	callHook(t, h, "kanban", "board", url.Values{})
	if src.callCount() != 2 {
		t.Fatalf("two calls only are well formed: %+v", src.calls)
	}
	c := src.calls[0]
	if c.Plugin != "kanban" || c.Hook != "board" || c.Type != "Email" || c.ID != "31" || c.Action != "go" || len(c.Form) != 2 || c.Form["a"] != "x" || len([]rune(c.Form["b_2"])) != 4000 {
		t.Errorf("%+v", c)
	}
	if c := src.calls[1]; c.Type != "" || c.ID != "" {
		t.Errorf("a panel alone has no object: %+v", c)
	}
}

func TestPluginCallRefusals(t *testing.T) {
	h := hooksServer(t, demoStore())
	r := httptest.NewRequest(http.MethodPost, "/ng/plugins/kanban/board", strings.NewReader("type=Email&id=31"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("sans jeton : %d", w.Code)
	}
	if res, _ := callHook(t, h, "kanban", "bad.name", url.Values{}); res.StatusCode != http.StatusNotFound {
		t.Errorf("un nom qui n'en est pas un : %d", res.StatusCode)
	}
	_, body := callHook(t, h, "kanban", "nope", email31)
	if !strings.Contains(body, "Ce plugin n’est pas offert à votre compte.") {
		t.Errorf("un point inconnu : %s", body)
	}
}

// A session makes 30 calls a minute: the 31st is not sent to the core, and is told so by the status.
func TestPluginRate(t *testing.T) {
	src := &rogue{Store: demoStore(), events: blocksOf(blocks.Block{Type: blocks.Text, Text: "ok"})}
	h := hooksServer(t, src)
	for i := range 40 {
		res, _ := callHook(t, h, "kanban", "board", email31)
		if limited := res.StatusCode == http.StatusTooManyRequests; limited != (i >= hookRate) || limited && res.Header.Get("Retry-After") == "" {
			t.Fatalf("call %d: %d", i+1, res.StatusCode)
		}
	}
	if src.callCount() != hookRate {
		t.Errorf("%d calls reached the core", src.callCount())
	}
}

// A reply a plugin proposes opens the composer with the text above the quotation, in the body of a POST (never in the address); the user sends it.
func TestPluginProposal(t *testing.T) {
	h := hooksServer(t, &rogue{Store: demoStore(), events: blocksOf(blocks.Block{Type: blocks.Proposal, Text: "Bonjour,\nMerci, c'est noté."})})
	_, body := callHook(t, h, "kanban", "board", email31)
	if !strings.Contains(body, `hx-post="/ng/nouveau"`) || !strings.Contains(body, `name="reponse" value="1"`) || !strings.Contains(body, `name="m" value="31"`) || !strings.Contains(body, "Répondre avec ce texte") {
		t.Fatalf("la proposition : %s", body)
	}
	if _, body = callHook(t, h, "kanban", "board", url.Values{}); strings.Contains(body, `name="reponse"`) {
		t.Errorf("sans message, pas de réponse à envoyer : %s", body)
	}
	res, compose := postScript(t, h, "/ng/nouveau", url.Values{"reponse": {"1"}, "m": {"31"}, "texte": {"Bonjour,\n\nMerci, c'est noté <b>."}})
	if res.StatusCode != 200 || !strings.Contains(compose, "Bonjour,") || !strings.Contains(compose, "Merci, c&#39;est noté &lt;b&gt;.") || strings.Contains(compose, "<b>.") {
		t.Errorf("%d %s", res.StatusCode, compose)
	}
	if res, _ = postScript(t, h, "/ng/nouveau", url.Values{"reponse": {"1"}, "m": {"31"}, "texte": {" \n"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("un texte vide : %d", res.StatusCode)
	}
	if res, _ = postScript(t, h, "/ng/nouveau", url.Values{"reponse": {"1"}, "m": {"a b"}, "texte": {"x"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("un message qui n'en est pas un : %d", res.StatusCode)
	}
}

// What a plugin wrote (a title, an action) reaches the next click as what it is and no more: html/template escapes the attribute, nothing is JSON,
// and a quotation mark or a backslash in it adds no key and loses no character.
func TestPluginValuesAreTheirOwn(t *testing.T) {
	titles := []string{`a","email":"32`, `say "hi"`, `back\slash`, `</script><b>`, `é & <`}
	for _, title := range titles {
		src := &titled{Store: demoStore(), title: title, events: blocksOf(
			blocks.Block{Type: blocks.Button, Label: "go", Action: `x","email":"32`},
			blocks.Block{Type: blocks.Button, Label: "go", Action: `a\b"c`},
			blocks.Block{Type: blocks.Form, Action: `y","email":"33`, Submit: "ok", Fields: []blocks.Field{{Name: "a", Label: "A", Kind: "text"}}},
		)}
		h := hooksServer(t, src)
		_, menu := get(t, h, "/ng/plugins/menu?type=Email&id=31", nil)
		_, panels := get(t, h, "/ng/plugins/panneaux", nil)
		_, body := callHook(t, h, "kanban", "board", with(email31, "titre", title))
		for name, page := range map[string]string{"menu": menu, "panels": panels, "body": body} {
			if strings.Contains(page, "hx-vals") {
				t.Errorf("%s %q: JSON in an attribute", name, title)
			}
		}
		call := dataOf(t, menu, "data-plugin-call")
		if len(call) != 1 || call[0]["data-titre"] != title || call[0]["data-id"] != "31" || call[0]["data-type"] != "Email" {
			t.Errorf("menu %q: %v", title, call)
		}
		if call = dataOf(t, panels, "data-plugin-call"); len(call) != 1 || call[0]["data-titre"] != title || call[0]["data-id"] != "" {
			t.Errorf("panels %q: %v", title, call)
		}
		at := dataOf(t, body, "data-plugin-blocs")
		if len(at) != 1 || at[0]["data-titre"] != title || at[0]["data-id"] != "31" || at[0]["data-plugin"] != "kanban" || at[0]["data-hook"] != "board" {
			t.Errorf("body %q: %v", title, at)
		}
		var actions []string
		for _, m := range dataOf(t, body, "data-plugin-action") {
			actions = append(actions, m["data-plugin-action"])
		}
		if len(actions) != 3 || actions[0] != `x","email":"32` || actions[1] != `a\b"c` || actions[2] != `y","email":"33` {
			t.Errorf("%q: the actions are the plugin's, whole: %q", title, actions)
		}
	}
}

// dataOf reads, as the browser does, the data attributes of every element that has the one asked.
func dataOf(t *testing.T, page, has string) []map[string]string {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]string
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			m := map[string]string{}
			found := false
			for _, a := range n.Attr {
				if strings.HasPrefix(a.Key, "data-") {
					m[a.Key] = a.Val
				}
				found = found || a.Key == has
			}
			if found {
				out = append(out, m)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return out
}

// titled is a source whose plugin registers the titles it likes.
type titled struct {
	*demo.Store
	title  string
	events []mail.HookEvent
}

func (s *titled) Hooks(context.Context, string, string) ([]mail.Hook, error) {
	return []mail.Hook{{Plugin: "kanban", Hook: "board", Point: mail.HookPanel, Title: s.title}}, nil
}

func (s *titled) InvokeHook(ctx context.Context, c mail.HookCall) (mail.HookStream, error) {
	return (&rogue{Store: s.Store, events: s.events}).InvokeHook(ctx, c)
}
