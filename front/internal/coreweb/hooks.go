// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/blocks"
	"github.com/fluid-ng/modules/front/internal/httpsec"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The plugin points of the API 1.0 (docs/api-plugins-1.0.md § 5.2), by the socket of the core: the same paths as the public API, at the root of the
// socket, with the Bearer of the session of the webmail. The core relays: it signs its own token of invocation for the plugin, which never sees
// the session. Where the core does not serve these routes (the 404 of the list), the source says ErrNotOffered and no page draws a point.
const (
	hooksPath     = "/api/v1/hooks"
	hookBlocks    = "1.0"
	hooksCacheMax = 256 // how many lists: past it, the oldest go
	maxHookRetry  = 10 * time.Minute
	// A stream is bounded where it is read, before anything is decoded (the page judges it again, but a core that does not stop must not fill the
	// memory of the front): what blocks.Stream admits in data, and room for the names of the events, the line breaks and the keep-alive comments.
	maxHookStream = blocks.MaxInput + 128<<10
	maxHookLine   = blocks.MaxInput + 1024
	maxProblem    = 64 << 10 // an answer of the core that is a problem
)

// hooksCacheTTL is how long the list of points of an account is kept, the « not offered » answer included (a variable: the tests shorten it).
var hooksCacheTTL = time.Minute

var hookName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

var _ mail.Hooks = (*Store)(nil)

// hookList is the answer of GET /api/v1/hooks.
type hookList struct {
	Hooks []struct {
		Plugin string `json:"plugin"`
		Hook   string `json:"hook"`
		Point  string `json:"point"`
		Title  string `json:"title"`
	} `json:"hooks"`
}

// hookCache keeps the list of points by the session (never the account alone: the consent is the user's, and a shared mailbox has several users),
// the account and the type, for a short time. A refusal of « not offered » is kept as long, so that a core without the route is asked once a minute.
type hookCache struct {
	mu sync.Mutex
	m  map[[32]byte]hookEntry
}

type hookEntry struct {
	at       time.Time
	hooks    []mail.Hook
	notOffer bool
}

func hookKey(token, account, objType string) [32]byte {
	return sha256.Sum256([]byte(token + "\x00" + account + "\x00" + objType))
}

func (c *hookCache) get(key [32]byte) (hookEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	if !ok || time.Since(e.at) >= hooksCacheTTL {
		return hookEntry{}, false
	}
	return e, true
}

func (c *hookCache) put(key [32]byte, e hookEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[[32]byte]hookEntry{}
	}
	if len(c.m) >= hooksCacheMax {
		for k, v := range c.m {
			if time.Since(v.at) >= hooksCacheTTL {
				delete(c.m, k)
			}
		}
		if len(c.m) >= hooksCacheMax {
			clear(c.m)
		}
	}
	e.at = time.Now()
	c.m[key] = e
}

// hookAccount says the account a call is about: the account of the object (a shared mailbox's, when the front's identifier says one) or the token's
// own, and the identifier of the object in it. A shared account the session does not list is not found.
func (s *Store) hookAccount(ctx context.Context, id string) (core, raw string, err error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return "", "", err
	}
	acct, raw, err := j.accountOf(id)
	if err != nil {
		return "", "", err
	}
	return j.coreAccount(acct), raw, nil
}

// Hooks lists the points the core offers to the account, on an object or without (see mail.Hooks).
func (s *Store) Hooks(ctx context.Context, objType, id string) ([]mail.Hook, error) {
	if objType != "" && objType != mail.HookTypeEmail || objType == "" && id != "" {
		return nil, mail.ErrNotFound
	}
	core, raw, err := s.hookAccount(ctx, id)
	if err != nil {
		return nil, err
	}
	t, err := token(ctx)
	if err != nil {
		return nil, err
	}
	if id != "" {
		acct, _ := splitID(id)
		es, _, err := s.emails(ctx, acct, []string{raw}, []string{"threadId"})
		if err != nil {
			return nil, err
		}
		if len(es) == 0 {
			return nil, mail.ErrNotFound
		}
	}
	key := hookKey(t, core, objType)
	if e, ok := s.hooks.get(key); ok {
		if e.notOffer {
			return nil, mail.ErrNotOffered
		}
		return e.hooks, nil
	}
	q := url.Values{"accountId": {core}}
	if objType != "" {
		q.Set("type", objType)
	}
	var out hookList
	if err := s.c.call(ctx, http.MethodGet, hooksPath+"?"+q.Encode(), t, nil, &out); err != nil {
		var r *Refusal
		switch {
		case errors.As(err, &r) && r.Status == http.StatusUnauthorized:
			return nil, mail.ErrSession
		case errors.As(err, &r) && r.Status == http.StatusNotFound:
			s.hooks.put(key, hookEntry{notOffer: true})
			return nil, mail.ErrNotOffered
		}
		return nil, jmapError(err)
	}
	var list []mail.Hook
	for _, h := range out.Hooks {
		list = append(list, mail.Hook{Plugin: h.Plugin, Hook: h.Hook, Point: h.Point, Title: h.Title})
	}
	s.hooks.put(key, hookEntry{hooks: list})
	return list, nil
}

// hookCall is the body of POST /api/v1/hooks/{plugin}/{hook} (HookCall): the core refuses a member it does not know.
type hookCall struct {
	Context hookContext       `json:"context"`
	Action  string            `json:"action,omitempty"`
	Form    map[string]string `json:"form,omitempty"`
	Blocks  string            `json:"blocks"`
}

type hookContext struct {
	AccountID string `json:"accountId"`
	Type      string `json:"type,omitempty"`
	ID        string `json:"id,omitempty"`
}

// InvokeHook calls a point by the relay of the core and gives the stream of its answer. The webmail's session goes to the core and no further;
// what the page sent (the plugin and the hook, the object, the action and the form) is judged again here before it becomes an address and a body.
func (s *Store) InvokeHook(ctx context.Context, c mail.HookCall) (mail.HookStream, error) {
	bad := &mail.HookFailure{Status: http.StatusBadRequest, Code: mail.HookBadRequest}
	if !hookName.MatchString(c.Plugin) || !hookName.MatchString(c.Hook) || (c.Type == "") != (c.ID == "") ||
		c.Type != "" && c.Type != mail.HookTypeEmail || len(c.Form) > 0 && c.Action == "" || len(c.Form) > blocks.MaxFields {
		return nil, bad
	}
	if c.Action != "" && !blocks.ValidAction(c.Action) {
		return nil, bad
	}
	core, raw, err := s.hookAccount(ctx, c.ID)
	if err != nil {
		if errors.Is(err, mail.ErrNotFound) {
			return nil, &mail.HookFailure{Status: http.StatusForbidden, Code: mail.HookNoAccount} // an account the session does not list
		}
		return nil, err
	}
	if c.AccountID != "" && c.AccountID != core {
		return nil, &mail.HookFailure{Status: http.StatusForbidden, Code: mail.HookNoAccount}
	}
	t, err := token(ctx)
	if err != nil {
		return nil, err
	}
	body := hookCall{Context: hookContext{AccountID: core, Type: c.Type, ID: raw}, Action: c.Action, Form: c.Form, Blocks: hookBlocks}
	if c.ID == "" {
		body.Context.ID = ""
	}
	resp, err := s.c.stream(ctx, hooksPath+"/"+url.PathEscape(c.Plugin)+"/"+url.PathEscape(c.Hook), t, body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return nil, hookFailureOf(resp)
	}
	switch mt, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";"); strings.ToLower(strings.TrimSpace(mt)) {
	case "text/event-stream":
		return &sseStream{body: resp.Body, r: bufio.NewReaderSize(&limited{r: resp.Body, left: maxHookStream}, 32<<10)}, nil
	case "application/json":
		defer resp.Body.Close()
		return jsonStream(resp.Body)
	}
	resp.Body.Close()
	return nil, &mail.HookFailure{Status: http.StatusBadGateway, Code: mail.HookUnavailable}
}

// stream sends a request whose answer is read as it comes: the response, its body not read. The caller closes the body.
func (c *Client) stream(ctx context.Context, path, token string, in any) (*http.Response, error) {
	ip := mail.ClientIP(ctx)
	if ip == "" {
		return nil, ErrNoClientIP
	}
	b, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://core"+path, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Real-IP", ip)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream, application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := httpsec.Do(c.http, req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, i18n.Errorf("%w (%s)", mail.ErrUnreached, err.Error())
	}
	return resp, nil
}

// hookFailureOf reads a refusal of the relay (RFC 9457): the `code` member, which is the core's own, or, without a code the front knows, the status.
// The detail is never kept: the page speaks in its own words. A 401 is the session to do again.
func hookFailureOf(resp *http.Response) error {
	if resp.StatusCode == http.StatusUnauthorized {
		return mail.ErrSession
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxProblem))
	f := hookProblem(resp.StatusCode, data)
	if resp.StatusCode == http.StatusTooManyRequests {
		if n, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); err == nil && n > 0 {
			f.RetryAfter = min(time.Duration(n)*time.Second, maxHookRetry)
		}
	}
	return f
}

// hookProblem is the failure of a problem body at a status (the `status` the stream's problem carries, or the HTTP one).
func hookProblem(status int, data []byte) *mail.HookFailure {
	var p struct {
		Code   string `json:"code"`
		Status int    `json:"status"`
	}
	_ = json.Unmarshal(data, &p)
	if status == 0 {
		status = p.Status
	}
	f := &mail.HookFailure{Status: status}
	switch p.Code {
	case mail.HookUnknown, mail.HookBadRequest, mail.HookNoAccount, mail.HookUnavailable, mail.HookTimeout, mail.HookBusy, mail.HookBadBlocks:
		f.Code = p.Code
	default:
		switch status {
		case http.StatusBadRequest:
			f.Code = mail.HookBadRequest
		case http.StatusForbidden:
			f.Code = mail.HookNoAccount
		case http.StatusNotFound:
			f.Code = mail.HookUnknown
		case http.StatusTooManyRequests:
			f.Code = mail.HookBusy
		case http.StatusGatewayTimeout:
			f.Code = mail.HookTimeout
		default:
			f.Code = mail.HookUnavailable
		}
	}
	if f.Status == 0 {
		f.Status = map[string]int{mail.HookUnknown: 404, mail.HookBadRequest: 400, mail.HookBusy: 429, mail.HookTimeout: 504}[f.Code]
		if f.Status == 0 {
			f.Status = http.StatusBadGateway
		}
	}
	return f
}

// limited reads at most left octets of a body, and says it when there is more: a core that does not stop is not read to the end.
type limited struct {
	r    io.Reader
	left int
}

var errHookTooLong = errors.New("the answer of the relay is past its bounds")

func (l *limited) Read(p []byte) (int, error) {
	if l.left <= 0 {
		return 0, errHookTooLong
	}
	if len(p) > l.left {
		p = p[:l.left]
	}
	n, err := l.r.Read(p)
	l.left -= n
	return n, err
}

// sseStream reads the answer as server-sent events (WHATWG HTML § 9.2): block, text.delta, end and problem, and the comments of keep-alive. A
// comment is a sign of life (it counts as a first octet); a stream cut with no end, a line or a stream past its bound, and an event it does not
// know are an answer the page does not read.
type sseStream struct {
	body   io.Closer
	r      *bufio.Reader
	done   bool
	broken *mail.HookFailure
}

func (s *sseStream) Close() error { return s.body.Close() }

func (s *sseStream) fail(f *mail.HookFailure) (mail.HookEvent, error) {
	s.done, s.broken = true, f
	return mail.HookEvent{}, f
}

func (s *sseStream) line() (string, error) {
	var buf []byte
	for {
		part, err := s.r.ReadSlice('\n')
		buf = append(buf, part...)
		if len(buf) > maxHookLine {
			return "", errHookTooLong
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			return "", err
		}
		return strings.TrimRight(string(buf), "\r\n"), nil
	}
}

func (s *sseStream) Next(ctx context.Context) (mail.HookEvent, error) {
	if s.done {
		if s.broken != nil {
			return mail.HookEvent{}, s.broken
		}
		return mail.HookEvent{}, io.EOF
	}
	var event string
	var data []string
	for {
		l, err := s.line()
		if err != nil {
			if ctx.Err() != nil {
				return mail.HookEvent{}, ctx.Err()
			}
			// Cut with no end, or past its bound: the page is told by the code, and the stream is closed.
			code := mail.HookUnavailable
			if errors.Is(err, errHookTooLong) {
				code = mail.HookBadBlocks
			}
			return s.fail(&mail.HookFailure{Status: http.StatusBadGateway, Code: code})
		}
		switch {
		case l == "":
			if event == "" && len(data) == 0 {
				continue
			}
			return s.dispatch(event, strings.Join(data, "\n"))
		case strings.HasPrefix(l, ":"):
			if event == "" && len(data) == 0 {
				return mail.HookEvent{Alive: true}, nil
			}
		default:
			name, value, _ := strings.Cut(l, ":")
			value = strings.TrimPrefix(value, " ")
			switch name {
			case "event":
				event = value
			case "data":
				data = append(data, value)
			}
		}
	}
}

func (s *sseStream) dispatch(event, data string) (mail.HookEvent, error) {
	switch event {
	case "block":
		return mail.HookEvent{Block: json.RawMessage(data)}, nil
	case "text.delta":
		var d struct {
			ID   string `json:"id"`
			Text string `json:"text"`
		}
		if json.Unmarshal([]byte(data), &d) != nil {
			return s.fail(&mail.HookFailure{Status: http.StatusBadGateway, Code: mail.HookBadBlocks})
		}
		return mail.HookEvent{DeltaID: d.ID, DeltaText: d.Text}, nil
	case "end":
		s.done = true
		return mail.HookEvent{}, io.EOF
	case "problem":
		return s.fail(hookProblem(0, []byte(data)))
	}
	return s.fail(&mail.HookFailure{Status: http.StatusBadGateway, Code: mail.HookBadBlocks})
}

// jsonStream reads an answer in blocks given at once, a JSON array (blocks.Parse), as one block event each and an end.
func jsonStream(body io.Reader) (mail.HookStream, error) {
	raw, err := io.ReadAll(io.LimitReader(body, blocks.MaxInput+1))
	if err != nil || len(raw) > blocks.MaxInput {
		return nil, &mail.HookFailure{Status: http.StatusBadGateway, Code: mail.HookBadBlocks}
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil || list == nil {
		return nil, &mail.HookFailure{Status: http.StatusBadGateway, Code: mail.HookBadBlocks}
	}
	return &listStream{list: list}, nil
}

type listStream struct{ list []json.RawMessage }

func (l *listStream) Close() error { return nil }
func (l *listStream) Next(context.Context) (mail.HookEvent, error) {
	if len(l.list) == 0 {
		return mail.HookEvent{}, io.EOF
	}
	b := l.list[0]
	l.list = l.list[1:]
	return mail.HookEvent{Block: b}, nil
}

// ResolveMessages says where the messages a plugin's blocks link to are, by their JMAP identifier, in the account that holds the object the call is
// about (mail.HookObject: a shared mailbox's, or the user's own for a panel opened alone). A link to a message that is not there, or that is in
// another account, stays text. The identifiers are asked once each, in pieces of maxObjectsInGet (emails).
func (s *Store) ResolveMessages(ctx context.Context, ids []string) (map[string]mail.MessageRef, error) {
	acct, _ := splitID(mail.HookObject(ctx))
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, err
	}
	if acct != "" {
		if _, _, err := j.accountOf(joinID(acct, "x")); err != nil {
			return nil, err
		}
	}
	seen := map[string]bool{}
	var ask []string
	for _, id := range ids {
		if !seen[id] && blocks.ValidID(id) {
			seen[id] = true
			ask = append(ask, id)
		}
	}
	out := map[string]mail.MessageRef{}
	if len(ask) == 0 {
		return out, nil
	}
	es, m, err := s.emails(ctx, acct, ask, []string{"threadId", "mailboxIds"})
	if err != nil {
		return nil, err
	}
	for _, e := range es {
		out[e.ID] = mail.MessageRef{FolderID: firstFolder(m, acct, e.MailboxIDs, ""), ConvID: joinID(acct, e.ThreadID), ID: joinID(acct, e.ID)}
	}
	return out, nil
}
