// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/blocks"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The plugin hooks in the webmail (the plugin API 1.0, § 5): a plugin adds to the menu of a message an entry that calls it, and a side panel. The
// browser calls the webmail, which calls the core's relay with the user's session (the source does) and draws the blocks it gives back, as they come:
// the answer of a plugin may be a stream, a text that grows. The rendering is written once, here: the browser gets rendered HTML and the front's own
// sentences, never a block, never a word of the core or the plugin it did not have drawn as text. The plugin is never called from the page, and never
// given the session. Nothing is called without a gesture: the list of the points is read when the menu opens, a plugin when the user clicks.

const (
	// hookFirst is how long the webmail waits for the first octet of the relay, a keep-alive comment included: the core waits ten seconds for the plugin.
	hookFirst = 12 * time.Second
	// hookTotal is how long a whole answer may take: the core gives the plugin 120 seconds.
	hookTotal = 125 * time.Second
	// hookThrottle is the least between two renderings of a text that goes on: the deltas that come faster are joined.
	hookThrottle = 100 * time.Millisecond
	// hookPing is how often the page's stream says it is alive.
	hookPing = 15 * time.Second
	// maxHookStreams and maxAllHookStreams are the answers a session, and the whole front, hold open at once: a stream keeps a connection to the core
	// for up to 125 seconds, and the thirty calls a minute bound only how many start.
	maxHookStreams    = 2
	maxAllHookStreams = 64
	// hookRate is how many calls a session may make in a minute.
	hookRate = 30
	// maxHooks is how many points the menu shows, whatever the core lists.
	maxHooks = 20
	// maxHookTitle is the most characters of a title the menu draws.
	maxHookTitle = 60
)

// hookTimes are the delays of a call; the tests shorten them.
type hookTimes struct{ first, total, throttle, ping time.Duration }

var defaultHookTimes = hookTimes{hookFirst, hookTotal, hookThrottle, hookPing}

var hookName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`) // a client_id and a hook: segments of a path (the API 1.0)

// fieldName is the name of a field of a form (the API 1.0).
var fieldName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// hookLimiter counts the calls of a session in the last minute.
type hookLimiter struct {
	mu   sync.Mutex
	last map[string][]time.Time
}

func (l *hookLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.last == nil {
		l.last = map[string][]time.Time{}
	}
	kept := l.last[key][:0]
	for _, t := range l.last[key] {
		if now.Sub(t) < time.Minute {
			kept = append(kept, t)
		}
	}
	if len(kept) >= hookRate {
		l.last[key] = kept
		return false
	}
	l.last[key] = append(kept, now)
	if len(l.last) > 4096 { // sessions that went away
		for k, v := range l.last {
			if len(v) == 0 || now.Sub(v[len(v)-1]) >= time.Minute {
				delete(l.last, k)
			}
		}
	}
	return true
}

// hookEntry is a point as the menu draws it: what the page gives back when it is used, as data of the button (never as JSON, never as a name or a
// path the plugin chose).
type hookEntry struct {
	Plugin, Hook, Title, Point, Type, ID string
}

type hookMenu struct {
	Entries []hookEntry
	Notice  string // why there is none to offer, when the source says so
}

// hookTitle keeps a title short and on one line: it is the plugin's words, drawn as text.
func hookTitle(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxHookTitle {
		s = string(r[:maxHookTitle-1]) + "…"
	}
	return s
}

// hookContext reads the object a call is about: its type (Email, the one of the API 1.0) and its Id, both or neither.
func hookContext(typ, id string) bool {
	if typ == "" && id == "" {
		return true
	}
	return typ == mail.HookTypeEmail && blocks.ValidID(id)
}

// PluginPoints says which places the pages draw for the plugins, from what the source lists now for this account (the core keeps the answer a
// minute, so that a page is not drawn with a request each time): the button and the panel when a point is a panel that needs no message, the place in the menu
// of a message when a point is offered on a message. A source that lists none, or that serves none (a core without the route), draws nothing.
type PluginPoints struct{ Panel, Menu bool }

func (s *Server) pluginPoints(ctx context.Context) PluginPoints {
	var p PluginPoints
	if s.hooks == nil {
		return p
	}
	if es, err := s.hookEntries(ctx, "", ""); err == nil {
		for _, e := range es {
			p.Panel = p.Panel || e.Point == mail.HookPanel
		}
	}
	if es, err := s.hookEntries(ctx, mail.HookTypeEmail, ""); err == nil {
		p.Menu = len(es) > 0
	}
	return p
}

func (s *Server) hookEntries(ctx context.Context, typ, id string) ([]hookEntry, error) {
	hs, err := s.hooks.Hooks(ctx, typ, id)
	if err != nil {
		return nil, err
	}
	var out []hookEntry
	for _, h := range hs {
		if len(out) >= maxHooks {
			break
		}
		// A point the page does not know is not drawn: only the two of the API 1.0 are, and a later minor adds others.
		if (h.Point != mail.HookMessageAction && h.Point != mail.HookPanel) || !hookName.MatchString(h.Plugin) || !hookName.MatchString(h.Hook) {
			continue
		}
		if t := hookTitle(h.Title); t != "" {
			out = append(out, hookEntry{Plugin: h.Plugin, Hook: h.Hook, Title: t, Point: h.Point, Type: typ, ID: id})
		}
	}
	return out, nil
}

// pluginMenu gives the entries of the menu of a message: read when the menu opens, once.
func (s *Server) pluginMenu(w http.ResponseWriter, r *http.Request) {
	if s.hooks == nil {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	typ, id := q.Get("type"), q.Get("id")
	if typ == "" || !hookContext(typ, id) {
		http.Error(w, lang(r).T("This message is not one."), http.StatusBadRequest)
		return
	}
	menu := hookMenu{}
	entries, err := s.hookEntries(r.Context(), typ, id)
	switch {
	case errors.Is(err, mail.ErrNotOffered):
		menu.Notice = lang(r).T("Plugins are not offered on this message.")
	case errors.Is(err, mail.ErrNotFound):
		menu.Notice = lang(r).T("This message is not in your account.")
	case err != nil:
		s.log.Warn("plugin points", "err", err)
		menu.Notice = lang(r).T("The plugins could not be listed. Try again.")
	default:
		menu.Entries = entries
	}
	s.render(w, r, "plugin-menu", menu)
}

// pluginPanels opens the panel on the points that are panels and need no message.
func (s *Server) pluginPanels(w http.ResponseWriter, r *http.Request) {
	if s.hooks == nil {
		http.NotFound(w, r)
		return
	}
	entries, err := s.hookEntries(r.Context(), "", "")
	menu := hookMenu{Entries: entries}
	if err != nil {
		s.log.Warn("plugin panels", "err", err)
		menu = hookMenu{Notice: lang(r).T("The plugins could not be listed. Try again.")}
	}
	s.render(w, r, "plugin-panneaux", menu)
}

// hookBody is the start of a panel: the call it answers (the page sends it back with a button or a form), the title, and the place the blocks go.
type hookBody struct {
	Plugin, Hook, Type, ID, Title string
	Notice                        string
}

// A frame is what the browser is told: the start of the panel, a block (rendered), a text that went on (its inner HTML, by the id of its block), the
// end, or a problem in the front's own words.
type frameSink interface {
	start(html string) bool
	block(html string) bool
	text(id, html string) bool
	done() bool
	problem(html string) bool
	alive() bool
}

// sseSink writes the frames as server-sent events, each datum on one line of JSON (WHATWG HTML § 9.2.6): the browser reads them with fetch.
type sseSink struct {
	w    http.ResponseWriter
	rank int
}

func (k *sseSink) send(event string, v any) bool {
	data, err := json.Marshal(v)
	if err != nil {
		return false
	}
	if _, err := fmt.Fprintf(k.w, "event: %s\ndata: %s\n\n", event, data); err != nil {
		return false
	}
	return http.NewResponseController(k.w).Flush() == nil
}

func (k *sseSink) start(html string) bool { return k.send("debut", map[string]any{"html": html}) }
func (k *sseSink) block(html string) bool {
	k.rank++
	return k.send("bloc", map[string]any{"rang": k.rank, "html": html})
}
func (k *sseSink) text(id, html string) bool {
	return k.send("texte", map[string]any{"id": id, "html": html})
}
func (k *sseSink) done() bool            { return k.send("fin", map[string]any{}) }
func (k *sseSink) problem(h string) bool { return k.send("probleme", map[string]any{"html": h}) }
func (k *sseSink) alive() bool {
	if _, err := io.WriteString(k.w, ": ping\n\n"); err != nil {
		return false
	}
	return http.NewResponseController(k.w).Flush() == nil
}

// pluginCall calls a point and relays the answer, as it comes, to the browser.
func (s *Server) pluginCall(w http.ResponseWriter, r *http.Request) {
	if s.hooks == nil {
		http.NotFound(w, r)
		return
	}
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	plugin, hook := r.PathValue("plugin"), r.PathValue("hook")
	if !hookName.MatchString(plugin) || !hookName.MatchString(hook) {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, lang(r).T("This request is not understood."), http.StatusBadRequest)
		return
	}
	call := mail.HookCall{Plugin: plugin, Hook: hook, Type: r.PostFormValue("type"), ID: r.PostFormValue("id"), Action: r.PostFormValue("action")}
	if !hookContext(call.Type, call.ID) || call.Action != "" && !blocks.ValidAction(call.Action) {
		http.Error(w, lang(r).T("This request is not understood."), http.StatusBadRequest)
		return
	}
	// What the user typed: the fields of the form drawn, by their names, none past the bounds of the API.
	for k, v := range r.PostForm {
		if name, ok := strings.CutPrefix(k, "f_"); ok && len(v) > 0 {
			if !fieldName.MatchString(name) {
				http.Error(w, lang(r).T("This request is not understood."), http.StatusBadRequest)
				return
			}
			if call.Form == nil {
				call.Form = map[string]string{}
			}
			if len(call.Form) >= blocks.MaxFields || len([]rune(v[0])) > blocks.MaxMarkdown || strings.ContainsRune(v[0], 0) {
				http.Error(w, lang(r).T("This request is not understood."), http.StatusBadRequest)
				return
			}
			call.Form[name] = v[0]
		}
	}
	if len(call.Form) > 0 && call.Action == "" {
		http.Error(w, lang(r).T("This request is not understood."), http.StatusBadRequest) // a form comes with its action (§ 5.2)
		return
	}
	tok, _ := s.sessionToken(r) // a source without sessions (the demo) has one user: the key is empty
	if !s.hookRate.allow(tok, s.now()) {
		w.Header().Set("Retry-After", "60")
		http.Error(w, lang(r).T("Too many calls to plugins: wait a minute, then try again."), http.StatusTooManyRequests)
		return
	}
	key := s.accountKey(mail.Token(r.Context()))
	if !s.hookStreams.take(key) {
		w.Header().Set("Retry-After", "5")
		http.Error(w, lang(r).T("Too many calls to plugins: wait a minute, then try again."), http.StatusTooManyRequests)
		return
	}
	defer s.hookStreams.give(key)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	sink := &sseSink{w: w}
	s.relayHook(r, call, hookBody{Plugin: plugin, Hook: hook, Type: call.Type, ID: call.ID, Title: hookTitle(r.PostFormValue("titre"))}, sink)
}

// linkCache asks the account which of the messages a plugin links to are there: each Id once for the whole answer.
type linkCache struct {
	s     *Server
	ctx   context.Context
	refs  map[string]mail.MessageRef
	asked map[string]bool
}

func (c *linkCache) resolve(ids []string) {
	var ask []string
	for _, id := range ids {
		if !c.asked[id] {
			c.asked[id] = true
			ask = append(ask, id)
		}
	}
	if len(ask) == 0 {
		return
	}
	got, err := c.s.hooks.ResolveMessages(c.ctx, ask)
	if err != nil {
		c.s.log.Warn("links of a plugin", "err", err) // the links stay text
		return
	}
	for id, ref := range got {
		c.refs[id] = ref
	}
}

func (c *linkCache) href(id string) string {
	r, ok := c.refs[id]
	if !ok {
		return ""
	}
	return hrefOf(c.s.prefix, r)
}

// runText is a text or a chat of the answer, by its id, as it stands: what the next delta goes on with.
type runText struct {
	b     blocks.Block
	dirty bool
}

// relayHook calls the relay and tells the browser what comes. It judges every event again (blocks.Stream: the webmail does not trust its source
// either), draws each block once, and ends the answer by `fin` or by a problem in its own words; a user who goes away ends it at once, and the
// stream of the core is closed.
func (s *Server) relayHook(r *http.Request, call mail.HookCall, body hookBody, sink frameSink) {
	l := lang(r)
	ctx, cancel := context.WithTimeout(r.Context(), s.hookTimes.total)
	defer cancel()
	ctx = mail.WithHookObject(ctx, call.ID) // the messages the blocks link to are looked for in the account that holds this object
	render := func(name string, v any) string {
		var b bytes.Buffer
		if err := s.tpl.For(l).ExecuteTemplate(&b, name, v); err != nil {
			s.log.Error("rendu", "gabarit", name, "err", err)
		}
		return b.String()
	}
	problem := func(err error) {
		sink.problem(render("plugin-notice", s.hookNotice(r, err)))
	}
	if !sink.start(render("plugin-debut", body)) {
		return
	}
	// The first octet is waited for from the call itself, not from its return: a core that relays holds the answer back until the plugin has
	// opened it, and the call returns with the headers. The wait is the first octet of the answer, a keep-alive comment included.
	first := time.NewTimer(s.hookTimes.first)
	defer first.Stop()
	type opened struct {
		st  mail.HookStream
		err error
	}
	open := make(chan opened, 1)
	go func() {
		st, err := s.hooks.InvokeHook(ctx, call)
		open <- opened{st, err}
	}()
	var st mail.HookStream
	select {
	case o := <-open:
		if o.err != nil {
			problem(o.err)
			return
		}
		st = o.st
	case <-first.C:
		cancel()
		go func() {
			if o := <-open; o.st != nil {
				o.st.Close()
			}
		}()
		problem(&mail.HookFailure{Status: 504, Code: mail.HookTimeout})
		return
	case <-ctx.Done():
		go func() {
			if o := <-open; o.st != nil {
				o.st.Close()
			}
		}()
		if r.Context().Err() == nil {
			problem(&mail.HookFailure{Status: 504, Code: mail.HookTimeout})
		}
		return
	}
	defer st.Close()

	type result struct {
		ev  mail.HookEvent
		err error
	}
	events := make(chan result)
	go func() {
		for {
			ev, err := st.Next(ctx)
			select {
			case events <- result{ev, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	judge := blocks.NewStream()
	links := &linkCache{s: s, ctx: ctx, refs: map[string]mail.MessageRef{}, asked: map[string]bool{}}
	texts := map[string]*runText{}
	var remember func(b blocks.Block)
	remember = func(b blocks.Block) {
		if b.ID != "" && (b.Type == blocks.Text || b.Type == blocks.Chat) {
			texts[b.ID] = &runText{b: b}
		}
		for _, in := range b.Items {
			remember(in)
		}
	}
	// flush tells the browser the texts that went on, each drawn once from the text so far.
	flush := func() bool {
		for id, t := range texts {
			if !t.dirty {
				continue
			}
			t.dirty = false
			links.resolve(messageIDs([]blocks.Block{t.b}))
			if !sink.text(id, string(drawMarkdown(t.b.Text, links.href))) {
				return false
			}
		}
		return true
	}
	firstC := first.C // the first octet, a keep-alive comment included, not the first event
	ping := time.NewTicker(s.hookTimes.ping)
	defer ping.Stop()
	var later <-chan time.Time // when the texts that went on are told
	var told time.Time
	for {
		select {
		case <-firstC:
			problem(&mail.HookFailure{Status: 504, Code: mail.HookTimeout})
			return
		case <-ping.C:
			if !sink.alive() {
				return
			}
		case <-later:
			later, told = nil, time.Now()
			if !flush() {
				return
			}
		case <-ctx.Done():
			if r.Context().Err() == nil {
				problem(&mail.HookFailure{Status: 504, Code: mail.HookTimeout})
			}
			return
		case res := <-events:
			firstC = nil
			if res.err != nil {
				if r.Context().Err() != nil {
					return
				}
				flush()
				if errors.Is(res.err, io.EOF) {
					sink.done()
				} else {
					problem(res.err)
				}
				return
			}
			ev := res.ev
			switch {
			case ev.Alive:
			case ev.Block != nil:
				raw, err := json.Marshal(ev.Block)
				if err != nil {
					problem(&mail.HookFailure{Status: 502, Code: mail.HookBadBlocks})
					return
				}
				b, err := judge.Block(raw)
				if err != nil {
					problem(&mail.HookFailure{Status: 502, Code: mail.HookBadBlocks})
					return
				}
				if !flush() {
					return
				}
				remember(b)
				links.resolve(messageIDs([]blocks.Block{b}))
				if !sink.block(render("bloc", blocde(body.ID, s.viewOf(b, links)))) {
					return
				}
			default:
				raw, err := json.Marshal(map[string]string{"id": ev.DeltaID, "text": ev.DeltaText})
				if err != nil {
					problem(&mail.HookFailure{Status: 502, Code: mail.HookBadBlocks})
					return
				}
				id, whole, err := judge.Delta(raw)
				if err != nil {
					flush()
					problem(&mail.HookFailure{Status: 502, Code: mail.HookBadBlocks})
					return
				}
				t := texts[id]
				t.b.Text, t.dirty = whole, true
				// Joined: a text is drawn at most once in the throttle, and the last word is never held back.
				if wait := s.hookTimes.throttle - time.Since(told); wait > 0 {
					if later == nil {
						later = time.After(wait)
					}
				} else {
					told = time.Now()
					if !flush() {
						return
					}
				}
			}
		}
	}
}

// hookNotice says in the front's own words why a plugin gave nothing: by the code, never by the detail the core or the plugin wrote.
func (s *Server) hookNotice(r *http.Request, err error) string {
	l := lang(r)
	var f *mail.HookFailure
	switch {
	case errors.Is(err, mail.ErrSession):
		return l.T("Your session has ended: sign in again.")
	case errors.Is(err, mail.ErrNotOffered):
		return l.T("Plugins are not offered on this message.")
	case errors.Is(err, mail.ErrNotFound):
		return l.T("This message is not in your account.")
	case errors.As(err, &f):
		switch f.Code {
		case mail.HookUnknown:
			return l.T("This plugin is not offered to your account.")
		case mail.HookNoAccount:
			return l.T("This account is not one of your session's.")
		case mail.HookBadRequest:
			return l.T("The plugin could not take this request.")
		case mail.HookTimeout:
			return l.T("The plugin did not answer in time. Try again.")
		case mail.HookBusy:
			return l.T("Too many calls to plugins: wait a minute, then try again.")
		case mail.HookBadBlocks:
			return l.T("This plugin answered in a way the webmail does not read.")
		}
		return l.T("The plugin is not available. Try again later.")
	}
	s.log.Warn("plugin call", "err", err)
	return l.T("The plugin is not available. Try again later.")
}
