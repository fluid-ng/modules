// SPDX-License-Identifier: AGPL-3.0-or-later

package fakecore

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
)

func TestUUID(t *testing.T) {
	for _, id := range []string{"2", "257", "-900", "999999", "0"} {
		u := UUID(id)
		if len(u) != 36 || strings.ToLower(u) != u {
			t.Errorf("%s: %s", id, u)
		}
		if back, ok := FromUUID(u); !ok || back != id {
			t.Errorf("%s: %s back to %q %v", id, u, back, ok)
		}
	}
	if UUID("257") == UUID("-257") {
		t.Error("a conversation of its own takes a message's identifier")
	}
	for _, u := range []string{"0b6c2a1e-0000-4000-8000-00000000000a", "00000000-0000-4000-8000-00000000025x", "257", ""} {
		if back, ok := FromUUID(u); ok {
			t.Errorf("%s read back as %s", u, back)
		}
	}
}

const goAcct = "0b6c2a1e-0000-4000-8000-00000000000a"

// goDo sends one request to the socket and reads its JSON answer.
func goDo(t *testing.T, s *GoSocket, method, path, token, body string) (int, map[string]any) {
	t.Helper()
	r := httptest.NewRequest(method, "http://core"+path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

// goAPI sends one method call of the mail and returns its answer: its name and its arguments.
func goAPI(t *testing.T, s *GoSocket, token, name string, args map[string]any) (string, map[string]any) {
	t.Helper()
	a := goCalls(t, s, token, []string{"urn:ietf:params:jmap:mail"}, []any{[]any{name, args, "c"}})[0]
	return a.name, a.args
}

// answer is a method's answer: its name and its arguments.
type answer struct {
	name string
	args map[string]any
}

// goCalls sends the calls in one request naming core and the capabilities caps, and returns their
// answers.
func goCalls(t *testing.T, s *GoSocket, token string, caps []string, calls []any) []answer {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"using": append([]string{"urn:ietf:params:jmap:core"}, caps...),
		"methodCalls": calls})
	code, out := goDo(t, s, http.MethodPost, "/jmap/api", token, string(raw))
	rs, _ := out["methodResponses"].([]any)
	if code != http.StatusOK || len(rs) != len(calls) {
		t.Fatalf("%v: %d %v", calls, code, out)
	}
	var got []answer
	for _, r := range rs {
		r := r.([]any)
		got = append(got, answer{r[0].(string), r[1].(map[string]any)})
	}
	return got
}

func strs(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

// The socket shows an account's own mail as the Go core does: its mail folders, not its mounted
// shares nor its other folders; it answers the account of the token alone, and the trap shows
// every message.
func TestGoSocket(t *testing.T) {
	c := New()
	c.AddAccount(goAcct, "a@example.test")
	seed := Seed(c, goAcct, "a@example.test", now)
	s := c.GoSocket()
	s.Secret("a@example.test", "secret-de-synthese")

	if code, out := goDo(t, s, http.MethodPost, "/gateway/auth", "", `{"address":"a@example.test","secret":"autre"}`); code != 401 ||
		out["error"] != "invalid" {
		t.Fatalf("a wrong secret: %d %v", code, out)
	}
	code, out := goDo(t, s, http.MethodPost, "/gateway/auth", "", `{"address":"a@example.test","secret":"secret-de-synthese"}`)
	token, _ := out["token"].(string)
	if code != 200 || token == "" || s.Logins() != 1 {
		t.Fatalf("login: %d %v", code, out)
	}
	if code, out := goDo(t, s, http.MethodGet, "/jmap/session", token, ""); code != 200 || out["username"] != "a@example.test" ||
		out["accounts"].(map[string]any)[goAcct] == nil {
		t.Fatalf("session: %d %v", code, out)
	}

	_, boxes := goAPI(t, s, token, "Mailbox/get", map[string]any{"accountId": goAcct, "ids": nil})
	var ids, names []string
	for _, m := range boxes["list"].([]any) {
		ids = append(ids, m.(map[string]any)["id"].(string))
		names = append(names, m.(map[string]any)["name"].(string))
	}
	if !slices.Contains(ids, UUID(InboxID)) || !slices.Contains(ids, UUID(seed.Acme)) {
		t.Errorf("mail folders missing: %v", names)
	}
	for _, id := range []string{ContactsID, CalendarID, seed.Shared, seed.SharedSub} {
		if slices.Contains(ids, UUID(id)) {
			t.Errorf("folder %s shown: %v", id, names)
		}
	}

	all := len(c.accounts[goAcct].messages)
	query := func(filter any) []string {
		t.Helper()
		name, res := goAPI(t, s, token, "Email/query", map[string]any{"accountId": goAcct, "filter": filter})
		if name != "Email/query" {
			t.Fatalf("%v: %s %v", filter, name, res)
		}
		return strs(res["ids"])
	}
	if got := query(nil); len(got) != all-2 || slices.Contains(got, UUID(seed.InShared)) {
		t.Errorf("%d messages of %d, the share's included: %v", len(got), all, got)
	}
	if got := query(map[string]any{"inMailbox": UUID(JunkID)}); !slices.Equal(got, []string{UUID(seed.Junk)}) {
		t.Errorf("Junk: %v", got)
	}
	notJunk := map[string]any{"operator": "NOT", "conditions": []any{map[string]any{"inMailbox": UUID(JunkID)}}}
	if got := query(notJunk); len(got) != all-3 || slices.Contains(got, UUID(seed.Junk)) {
		t.Errorf("not Junk: %v", got)
	}
	if got := query(map[string]any{"hasKeyword": "64"}); !slices.Equal(got, []string{UUID(seed.Tagged)}) {
		t.Errorf("label: %v", got)
	}
	get := func(id string) (list, notFound []any) {
		t.Helper()
		_, res := goAPI(t, s, token, "Email/get", map[string]any{"accountId": goAcct, "ids": []string{id},
			"properties": []string{"id", "mailboxIds", "subject"}})
		return res["list"].([]any), res["notFound"].([]any)
	}
	if list, missing := get(UUID(seed.InShared)); len(list) != 0 || len(missing) != 1 {
		t.Errorf("the share's message read: %v", list)
	}

	c.SetTrap(true)
	if got := query(map[string]any{"inMailbox": UUID(JunkID)}); len(got) != all {
		t.Errorf("trapped: %d of %d", len(got), all)
	}
	if list, _ := get(UUID(seed.InShared)); len(list) != 1 {
		t.Errorf("trapped: the share's message not given")
	}
	c.SetTrap(false)

	for _, bad := range []struct {
		args map[string]any
		kind string
	}{
		{map[string]any{"accountId": "0b6c2a1e-0000-4000-8000-00000000000b"}, "accountNotFound"},
		{map[string]any{"accountId": goAcct, "filter": map[string]any{"inThread": "x"}}, "unsupportedFilter"},
	} {
		if name, res := goAPI(t, s, token, "Email/query", bad.args); name != "error" || res["type"] != bad.kind {
			t.Errorf("%v: %s %v", bad.args, name, res)
		}
	}
	if name, res := goAPI(t, s, token, "Email/set", map[string]any{"accountId": goAcct}); name != "error" || res["type"] != "unknownMethod" {
		t.Errorf("Email/set: %s %v", name, res)
	}

	if code, _ := goDo(t, s, http.MethodPost, "/gateway/logout", token, ""); code != http.StatusNoContent || s.Live() != 0 {
		t.Fatalf("logout: %d", code)
	}
	if code, out := goDo(t, s, http.MethodGet, "/jmap/session", token, ""); code != 401 || out["error"] != "token" {
		t.Fatalf("an ended token: %d %v", code, out)
	}
}

// The socket reads threads, contacts and the directory as the Go core does: a method only when the
// request names its capability; a thread's messages oldest first; the cards of the token's account
// alone, a /get by a back-reference to its /query; the directory, 100 entries at most at once.
func TestGoSocketReader(t *testing.T) {
	c := New()
	c.AddAccount(goAcct, "a@example.test")
	other := "0b6c2a1e-0000-4000-8000-00000000000b"
	c.AddAccount(other, "b@example.test")
	day := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	reply := c.AddMessage(goAcct, core.Message{Header: core.Header{Folder: SentID, Thread: "500",
		Date: day.Add(time.Hour)}})
	first := c.AddMessage(goAcct, core.Message{Header: core.Header{Folder: InboxID, Thread: "500", Date: day}})
	jeanne := c.AddCard(goAcct, map[string]any{"name": map[string]any{"full": "Jeanne Dupont"},
		"notes": map[string]any{"n": map[string]any{"note": "mot-de-la-note"}}})
	c.AddCard(goAcct, map[string]any{"name": map[string]any{"full": "Bruno Martin"}})
	c.AddCard(other, map[string]any{"name": map[string]any{"full": "Jeanne de B"}})
	for i := range 120 {
		c.AddEntry(core.Entry{Kind: core.EntryIndividual, Name: "Compte " + string(rune('a'+i%26)),
			Address: "x@example.test"})
	}
	s := c.GoSocket()
	s.Secret("a@example.test", "secret-de-synthese")
	login := `{"address":"a@example.test","secret":"secret-de-synthese"}`
	_, out := goDo(t, s, http.MethodPost, "/gateway/auth", "", login)
	token := out["token"].(string)

	contacts := []string{"urn:ietf:params:jmap:contacts"}
	query := []any{"ContactCard/query", map[string]any{"accountId": goAcct,
		"filter": map[string]any{"name": "jeanne"}}, "q"}
	if got := goCalls(t, s, token, []string{"urn:ietf:params:jmap:mail"}, []any{query}); got[0].name != "error" ||
		got[0].args["type"] != "unknownMethod" {
		t.Errorf("the contacts not named: %+v", got)
	}
	get := []any{"ContactCard/get", map[string]any{"accountId": goAcct, "properties": []string{"id", "name"},
		"#ids": map[string]any{"resultOf": "q", "name": "ContactCard/query", "path": "/ids"}}, "g"}
	got := goCalls(t, s, token, contacts, []any{query, get})
	if ids := strs(got[0].args["ids"]); !slices.Equal(ids, []string{UUID(jeanne)}) {
		t.Errorf("query %v", ids)
	}
	list := got[1].args["list"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["id"] != UUID(jeanne) || list[0].(map[string]any)["notes"] != nil {
		t.Errorf("get %v", list)
	}
	// The core's text searches the notes: gocore never sends it, and this proves why.
	note := []any{"ContactCard/query", map[string]any{"accountId": goAcct,
		"filter": map[string]any{"text": "mot-de-la"}}, "q"}
	if ids := strs(goCalls(t, s, token, contacts, []any{note})[0].args["ids"]); len(ids) != 1 {
		t.Errorf("text: %v", ids)
	}
	books := goCalls(t, s, token, contacts, []any{[]any{"AddressBook/get", map[string]any{"accountId": goAcct}, "b"}})
	if l := books[0].args["list"].([]any); len(l) != 1 || l[0].(map[string]any)["id"] != UUID(ContactsID) {
		t.Errorf("books %v", l)
	}

	name, th := goAPI(t, s, token, "Thread/get", map[string]any{"accountId": goAcct,
		"ids": []string{UUID("500"), UUID("501")}})
	l := th["list"].([]any)
	if name != "Thread/get" || len(l) != 1 || !slices.Equal(strs(l[0].(map[string]any)["emailIds"]),
		[]string{UUID(first), UUID(reply)}) || !slices.Equal(strs(th["notFound"]), []string{UUID("501")}) {
		t.Errorf("thread %v", th)
	}

	principals := []string{"urn:ietf:params:jmap:principals"}
	pq := goCalls(t, s, token, principals, []any{[]any{"Principal/query", map[string]any{"accountId": goAcct,
		"limit": 500}, "p"}})[0].args
	if ids := strs(pq["ids"]); len(ids) != 100 || pq["limit"] != float64(100) {
		t.Errorf("principals: %d, limit %v", len(ids), pq["limit"])
	}
	pg := goCalls(t, s, token, principals, []any{[]any{"Principal/get", map[string]any{"accountId": goAcct,
		"ids": []string{strs(pq["ids"])[0]}, "properties": []string{"id", "type", "email"}}, "g"}})[0].args
	p := pg["list"].([]any)[0].(map[string]any)
	if p["type"] != core.EntryIndividual || p["email"] != "x@example.test" || p["name"] != nil {
		t.Errorf("principal %v", p)
	}
}
