// SPDX-License-Identifier: AGPL-3.0-or-later

package fakecore

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
)

// UUID is an identifier of this core in the form the Go core gives its own, a uuid: the same
// number in the last group, so that a test reads it back (FromUUID). A conversation of its own, a
// negative identifier, has 1 for its first digit. id is a number of twelve digits at most.
func UUID(id string) string {
	first := "00000000"
	if n, ok := strings.CutPrefix(id, "-"); ok {
		first, id = "10000000", n
	}
	if id == "" || len(id) > 12 || strings.Trim(id, "0123456789") != "" {
		panic("fakecore: not a number of this core: " + id)
	}
	return first + "-0000-4000-8000-" + strings.Repeat("0", 12-len(id)) + id
}

// FromUUID is the identifier UUID made u from; false for a uuid it did not make.
func FromUUID(u string) (string, bool) {
	head, num, ok := strings.Cut(u, "-0000-4000-8000-")
	if !ok || len(num) != 12 || strings.Trim(num, "0123456789") != "" {
		return "", false
	}
	n := strings.TrimLeft(num, "0")
	if n == "" {
		n = "0"
	}
	switch head {
	case "00000000":
		return n, true
	case "10000000":
		return "-" + n, true
	}
	return "", false
}

// GoSocket plays the Go core's socket for the gateway over this core's mailboxes: the login by a
// gateway secret, its end, and the JMAP that gocore reads (the session, Mailbox/get, Email/query,
// Email/get, Thread/get; AddressBook/get, ContactCard/query and /get; Principal/query and /get), a
// method answered only when the request names its capability. Folders, messages, threads, cards
// and the directory's entries carry their identifiers in the uuid form (UUID); an account keeps the
// identifier it was added with, which must be a uuid for gocore to take it.
//
// A mounted share is someone else's account there: neither its folders nor its messages show, and
// neither does a folder of contacts or appointments. A trapped core (SetTrap) answers its queries
// as Search does then, ignoring the mailboxes and the labels a filter names, and shows every
// message, mounted shares' included: the trapped core of trial A30, on the Go core's side.
type GoSocket struct {
	c *Core

	mu      sync.Mutex
	secrets map[string]string // the gateway secret of each address
	tokens  map[string]string // the account of each live token
	n       int
	logins  int
}

// GoSocket returns a socket for the gateway over c, which knows no secret yet.
func (c *Core) GoSocket() *GoSocket {
	return &GoSocket{c: c, secrets: map[string]string{}, tokens: map[string]string{}}
}

// Secret gives the account of that address a gateway secret: the one /gateway/auth takes.
func (s *GoSocket) Secret(address, secret string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.secrets[address] = secret
}

// Logins counts the tokens /gateway/auth gave.
func (s *GoSocket) Logins() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logins
}

// Live counts the tokens not ended.
func (s *GoSocket) Live() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.tokens)
}

func goRefuse(w http.ResponseWriter, status int, kind string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": kind})
}

func goAnswer(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *GoSocket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/gateway/auth" {
		s.auth(w, r)
		return
	}
	s.mu.Lock()
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	account, live := s.tokens[token]
	if live && r.URL.Path == "/gateway/logout" {
		delete(s.tokens, token)
	}
	s.mu.Unlock()
	if !live {
		goRefuse(w, http.StatusUnauthorized, "token")
		return
	}
	switch r.URL.Path {
	case "/gateway/logout":
		w.WriteHeader(http.StatusNoContent)
	case "/jmap/session":
		s.c.mu.Lock()
		address := s.c.box(account).account.Address
		s.c.mu.Unlock()
		goAnswer(w, map[string]any{"accounts": map[string]any{account: map[string]any{"name": address, "isPersonal": true}},
			"username": address})
	case "/jmap/api":
		s.api(w, r, account)
	default:
		goRefuse(w, http.StatusNotFound, "not-found")
	}
}

func (s *GoSocket) auth(w http.ResponseWriter, r *http.Request) {
	var q struct{ Address, Secret string }
	if json.NewDecoder(r.Body).Decode(&q) != nil {
		goRefuse(w, http.StatusUnauthorized, "invalid")
		return
	}
	s.c.mu.Lock()
	account := ""
	for id, b := range s.c.accounts {
		if b.account.Address == q.Address {
			account = id
		}
	}
	s.c.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if secret, ok := s.secrets[q.Address]; !ok || account == "" || secret != q.Secret {
		goRefuse(w, http.StatusUnauthorized, "invalid")
		return
	}
	s.n++
	s.logins++
	token := "gt-" + strconv.Itoa(s.n)
	s.tokens[token] = account
	goAnswer(w, map[string]string{"token": token})
}

// call is one method call or its answer: [name, arguments, call id].
type call [3]json.RawMessage

func (s *GoSocket) api(w http.ResponseWriter, r *http.Request, account string) {
	var req struct {
		Using       []string `json:"using"`
		MethodCalls []call   `json:"methodCalls"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		goRefuse(w, http.StatusBadRequest, "urn:ietf:params:jmap:error:notRequest")
		return
	}
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	results := map[string]any{} // by call id, for the back-references
	var out []any
	for _, c := range req.MethodCalls {
		var name, id string
		var args map[string]json.RawMessage
		if json.Unmarshal(c[0], &name) != nil || json.Unmarshal(c[2], &id) != nil || json.Unmarshal(c[1], &args) != nil {
			goRefuse(w, http.StatusBadRequest, "urn:ietf:params:jmap:error:notRequest")
			return
		}
		var acct string
		_ = json.Unmarshal(args["accountId"], &acct)
		var res any
		var kind string
		switch {
		case !slices.Contains(req.Using, capabilityOf(name)):
			// A method whose capability the request does not name (RFC 8620, 3.6.2).
			kind = "unknownMethod"
		case acct != account:
			kind = "accountNotFound"
		case name == "Mailbox/get":
			res = s.mailboxes(account)
		case name == "Email/query":
			res, kind = s.query(account, args)
		case name == "Email/get":
			res, kind = s.emails(account, args, results)
		case name == "Thread/get":
			res, kind = s.threads(account, args)
		case name == "AddressBook/get":
			res, kind = s.addressBooks(account, args)
		case name == "ContactCard/query":
			res, kind = s.cardQuery(account, args)
		case name == "ContactCard/get":
			res, kind = s.cardGet(account, args, results)
		case name == "Principal/query":
			res, kind = s.principalQuery(account, args)
		case name == "Principal/get":
			res, kind = s.principalGet(account, args, results)
		default:
			kind = "unknownMethod"
		}
		if kind != "" {
			out = append(out, []any{"error", map[string]string{"type": kind}, id})
			continue
		}
		results[id] = res
		out = append(out, []any{name, res, id})
	}
	goAnswer(w, map[string]any{"methodResponses": out, "sessionState": "s"})
}

// shown says whether the socket shows a folder: mail, not mounted.
func shown(f *core.Folder) bool { return f.Mail && !f.Mounted }

func (s *GoSocket) mailboxes(account string) map[string]any {
	b := s.c.box(account)
	list := []any{}
	for _, f := range b.folders {
		if !shown(f) {
			continue
		}
		var parent, role any
		if f.Parent != "" {
			parent = UUID(f.Parent)
		}
		if f.Role != core.RoleNone {
			role = string(f.Role)
		}
		n := 0
		for _, m := range b.messages {
			if slices.Contains(folders(m), f.ID) {
				n++
			}
		}
		list = append(list, map[string]any{"id": UUID(f.ID), "name": f.Name, "parentId": parent, "role": role,
			"totalEmails": n})
	}
	return map[string]any{"accountId": account, "state": "s", "list": list, "notFound": []string{}}
}

// visible lists the messages a query or a read may reach: those of the folders shown, or all of
// them when the core is trapped.
func (s *GoSocket) visible(b *box) []core.Message {
	var out []core.Message
	for _, m := range b.messages {
		if s.c.trap || shown(b.byID[m.Folder]) {
			out = append(out, m)
		}
	}
	return out
}

func keywords(m core.Message) map[string]bool {
	k := map[string]bool{}
	if !m.Unread {
		k["$seen"] = true
	}
	if m.Flagged {
		k["$flagged"] = true
	}
	for _, id := range m.TagIDs {
		k[id] = true
	}
	return k
}

// errFilter is a filter the socket does not read: unsupportedFilter.
var errFilter = fmt.Errorf("fakecore: unsupported filter")

// match applies a JMAP filter (RFC 8621, 4.4.1) to m. A trapped core takes every condition on the
// mailboxes, and on a keyword that is a label, as met where it lets a message in: as not met under
// a NOT (neg).
func (s *GoSocket) match(m core.Message, raw json.RawMessage, neg bool) (bool, error) {
	var f map[string]json.RawMessage
	if err := json.Unmarshal(raw, &f); err != nil {
		return false, errFilter
	}
	if op, ok := f["operator"]; ok {
		var name string
		var conds []json.RawMessage
		if json.Unmarshal(op, &name) != nil || json.Unmarshal(f["conditions"], &conds) != nil || len(f) != 2 {
			return false, errFilter
		}
		met := 0
		for _, c := range conds {
			ok, err := s.match(m, c, neg != (name == "NOT"))
			if err != nil {
				return false, err
			}
			if ok {
				met++
			}
		}
		switch name {
		case "AND":
			return met == len(conds), nil
		case "OR":
			return met > 0, nil
		case "NOT":
			return met == 0, nil
		}
		return false, errFilter
	}
	contains := func(hay, needle string) bool { return strings.Contains(strings.ToLower(hay), strings.ToLower(needle)) }
	addr := func(as []core.Address, needle string) bool {
		return slices.ContainsFunc(as, func(a core.Address) bool { return contains(a.Name, needle) || contains(a.Address, needle) })
	}
	kw := keywords(m)
	for k, v := range f {
		var str string
		var strs []string
		var flag bool
		var met bool
		switch k {
		case "inMailbox":
			if json.Unmarshal(v, &str) != nil {
				return false, errFilter
			}
			met = slices.ContainsFunc(folders(m), func(f string) bool { return UUID(f) == str })
			if s.c.trap {
				met = !neg
			}
		case "inMailboxOtherThan":
			if json.Unmarshal(v, &strs) != nil {
				return false, errFilter
			}
			met = slices.ContainsFunc(folders(m), func(f string) bool { return !slices.Contains(strs, UUID(f)) })
			if s.c.trap {
				met = !neg
			}
		case "text", "from", "to", "cc", "subject":
			if json.Unmarshal(v, &str) != nil {
				return false, errFilter
			}
			switch k {
			case "text":
				all := append(append([]core.Address{m.From}, m.To...), m.Cc...)
				met = contains(m.Subject, str) || contains(m.Text, str) || contains(m.HTML, str) || addr(all, str)
			case "from":
				met = addr([]core.Address{m.From}, str)
			case "to":
				met = addr(m.To, str)
			case "cc":
				met = addr(m.Cc, str)
			case "subject":
				met = contains(m.Subject, str)
			}
		case "after", "before":
			if json.Unmarshal(v, &str) != nil {
				return false, errFilter
			}
			t, err := time.Parse(time.RFC3339, str)
			if err != nil || !strings.HasSuffix(str, "Z") {
				return false, errFilter
			}
			met = !m.Date.Before(t)
			if k == "before" {
				met = m.Date.Before(t)
			}
		case "hasAttachment":
			if json.Unmarshal(v, &flag) != nil {
				return false, errFilter
			}
			met = m.HasAttachment == flag
		case "hasKeyword", "notKeyword":
			if json.Unmarshal(v, &str) != nil {
				return false, errFilter
			}
			met = kw[str] == (k == "hasKeyword")
			if s.c.trap && !strings.HasPrefix(str, "$") {
				met = !neg
			}
		default:
			return false, errFilter
		}
		if !met {
			return false, nil
		}
	}
	return true, nil
}

func (s *GoSocket) query(account string, args map[string]json.RawMessage) (any, string) {
	var position, limit int
	if p, ok := args["position"]; ok && (json.Unmarshal(p, &position) != nil || position < 0) {
		return nil, "invalidArguments"
	}
	limit = -1
	if l, ok := args["limit"]; ok && (json.Unmarshal(l, &limit) != nil || limit < 0) {
		return nil, "invalidArguments"
	}
	b := s.c.box(account)
	var hits []core.Message
	for _, m := range s.visible(b) {
		ok := true
		if raw, there := args["filter"]; there && string(raw) != "null" {
			var err error
			if ok, err = s.match(m, raw, false); err != nil {
				return nil, "unsupportedFilter"
			}
		}
		if ok {
			hits = append(hits, m)
		}
	}
	slices.SortStableFunc(hits, func(x, y core.Message) int {
		if c := y.Date.Compare(x.Date); c != 0 {
			return c
		}
		return strings.Compare(x.ID, y.ID)
	})
	ids := []string{}
	for i := position; i < len(hits) && (limit < 0 || len(ids) < limit); i++ {
		ids = append(ids, UUID(hits[i].ID))
	}
	return map[string]any{"accountId": account, "queryState": "q", "canCalculateChanges": false, "position": position,
		"total": len(hits), "ids": ids}, ""
}

func goAddresses(as []core.Address) []any {
	out := []any{}
	for _, a := range as {
		var name any
		if a.Name != "" {
			name = a.Name
		}
		out = append(out, map[string]any{"name": name, "email": a.Address})
	}
	return out
}

// cut bounds a body value to n bytes, on a character's edge (maxBodyValueBytes).
func cut(v string, n int) (string, bool) {
	if n <= 0 || len(v) <= n {
		return v, false
	}
	for n > 0 && !utf8.RuneStart(v[n]) {
		n--
	}
	return v[:n], true
}

func (s *GoSocket) emails(account string, args map[string]json.RawMessage, results map[string]any) (any, string) {
	var ids []string
	if ref, ok := args["#ids"]; ok {
		var r struct{ ResultOf, Name, Path string }
		if json.Unmarshal(ref, &r) != nil || r.Name != "Email/query" || r.Path != "/ids" {
			return nil, "invalidResultReference"
		}
		q, ok := results[r.ResultOf].(map[string]any)
		if !ok {
			return nil, "invalidResultReference"
		}
		ids = q["ids"].([]string)
	} else if json.Unmarshal(args["ids"], &ids) != nil {
		return nil, "invalidArguments"
	}
	var props []string
	var fetchText, fetchHTML bool
	var most int
	if json.Unmarshal(args["properties"], &props) != nil {
		return nil, "invalidArguments"
	}
	_ = json.Unmarshal(args["fetchTextBodyValues"], &fetchText)
	_ = json.Unmarshal(args["fetchHTMLBodyValues"], &fetchHTML)
	_ = json.Unmarshal(args["maxBodyValueBytes"], &most)
	byID := map[string]core.Message{}
	for _, m := range s.visible(s.c.box(account)) {
		byID[UUID(m.ID)] = m
	}
	list, notFound := []any{}, []string{}
	for _, id := range ids {
		m, ok := byID[id]
		if !ok {
			notFound = append(notFound, id)
			continue
		}
		type part struct{ id, typ, value string }
		var text, html []part
		if m.Text != "" {
			text = append(text, part{"1", "text/plain", m.Text})
		}
		if m.HTML != "" {
			html = append(html, part{"2", "text/html", m.HTML})
		}
		textBody, htmlBody := text, html
		if len(textBody) == 0 {
			textBody = html
		}
		if len(htmlBody) == 0 {
			htmlBody = text
		}
		values := map[string]any{}
		parts := func(ps []part, fetch bool) []any {
			out := []any{}
			for _, p := range ps {
				out = append(out, map[string]any{"partId": p.id, "type": p.typ})
				if fetch {
					v, truncated := cut(p.value, most)
					values[p.id] = map[string]any{"value": v, "isTruncated": truncated}
				}
			}
			return out
		}
		boxes := map[string]bool{}
		for _, f := range folders(m) {
			boxes[UUID(f)] = true
		}
		all := map[string]any{"id": UUID(m.ID), "threadId": UUID(m.Thread), "mailboxIds": boxes,
			"from": goAddresses([]core.Address{m.From}), "to": goAddresses(m.To), "cc": goAddresses(m.Cc),
			"subject": m.Subject, "receivedAt": m.Date.UTC().Format(time.RFC3339), "keywords": keywords(m),
			"hasAttachment": m.HasAttachment, "textBody": parts(textBody, fetchText), "htmlBody": parts(htmlBody, fetchHTML),
			"bodyValues": values}
		e := map[string]any{}
		for _, p := range props {
			v, ok := all[p]
			if !ok {
				return nil, "invalidArguments"
			}
			e[p] = v
		}
		list = append(list, e)
	}
	return map[string]any{"accountId": account, "state": "s", "list": list, "notFound": notFound}, ""
}
