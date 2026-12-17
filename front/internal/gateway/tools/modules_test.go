// SPDX-License-Identifier: AGPL-3.0-or-later

package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/perimeter"
)

// The scopes of every tool, the modules' among them.
var allScopes = []Scope{ScopeSearch, ScopeRead, ScopeContacts, ScopeDirectory}

func mcall(t testing.TB, env *Env, name, args string) (any, *Problem) {
	t.Helper()
	out, p := ModuleCall(context.Background(), env, name, json.RawMessage(args))
	if p != nil {
		return nil, p
	}
	b, err := json.Marshal(out.Value)
	if err != nil {
		t.Fatal(err)
	}
	return b, nil
}

// mget runs a module's tool that must succeed, and reads its answer into v.
func mget[V any](t testing.TB, env *Env, name, args string) V {
	t.Helper()
	b, p := mcall(t, env, name, args)
	if p != nil {
		t.Fatalf("%s %s: %s (%s)", name, args, p.Code, p.Detail)
	}
	var v V
	if err := json.Unmarshal(b.([]byte), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func mcode(t testing.TB, env *Env, name, args string) string {
	t.Helper()
	_, p := mcall(t, env, name, args)
	if p == nil {
		return ""
	}
	return p.Code
}

func idArg(id string) string { return `{"id":"` + id + `"}` }

type contactsOut struct {
	Items []contactItem `json:"items"`
	Next  string        `json:"next"`
}

type entriesOut struct {
	Items []entryItem `json:"items"`
	Next  string      `json:"next"`
}

// The MCP door's catalogue does not change: its listing, its lookup and its calls never see the
// modules' tools, whatever scopes a grant would hold. A module's catalogue has them.
func TestDoorCatalogueUnchanged(t *testing.T) {
	names := func(ts []Tool) (out []string) {
		for _, x := range ts {
			out = append(out, x.Name)
		}
		return out
	}
	if got := names(Catalog(allScopes)); !slices.Equal(got, []string{NameFolders, NameSearch, NameRead}) {
		t.Fatalf("the door's catalogue: %v", got)
	}
	want := []string{NameFolders, NameSearch, NameRead, NameThread, NameContactsSearch, NameContactsRead,
		NameDirectorySearch}
	if got := names(ModuleCatalog(allScopes)); !slices.Equal(got, want) {
		t.Fatalf("a module's catalogue: %v", got)
	}
	contacts := []string{NameContactsSearch, NameContactsRead}
	if got := names(ModuleCatalog([]Scope{ScopeContacts})); !slices.Equal(got, contacts) {
		t.Fatalf("contacts.read alone: %v", got)
	}
	f := newFixture(t, perimeter.Perimeter{}, allScopes...)
	for _, x := range moduleCatalogue {
		if _, ok := Lookup(x.Name); ok {
			t.Errorf("%s: the door looks it up", x.Name)
		}
		if _, ok := LookupModule(x.Name); !ok {
			t.Errorf("%s: a module does not", x.Name)
		}
		if _, p := call(t, f.env, x.Name, `{}`); p == nil || p.Code != CodeInvalidRequest ||
			p.Detail != "unknown tool" {
			t.Errorf("%s through the door: %+v", x.Name, p)
		}
	}
}

// A core without threads, contacts or directory (soapcore's): capability_missing, never another
// tool's answer.
func TestModuleToolsWithoutReader(t *testing.T) {
	f := newFixture(t, perimeter.Perimeter{}, allScopes...)
	for name, args := range map[string]string{NameThread: idArg("thr_x"), NameContactsSearch: `{}`,
		NameContactsRead: idArg("ctc_x"), NameDirectorySearch: `{"text":"a"}`} {
		if c := mcode(t, f.env, name, args); c != CodeCapabilityMissing {
			t.Errorf("%s: %q", name, c)
		}
	}
}

// A thread gives the messages the perimeter admits, oldest first, and never says how many it
// leaves out; one whose every message is outside, or another account's, is not found.
func TestModuleThread(t *testing.T) {
	f := newGoFixture(t, perimeter.Perimeter{}, allScopes...)
	sent := mget[messageItem](t, f.env, NameRead, idArg(f.seal(opaque.Message, f.seed.Sent)))
	if sent.Thread == "" {
		t.Fatal("witness: no thread")
	}
	th := mget[threadItem](t, f.env, NameThread, idArg(sent.Thread))
	ids := f.coreIDs(t, th.Items)
	if th.ID != sent.Thread || len(ids) != 2 || ids[1] != f.seed.Sent || slices.Contains(ids, f.seed.Trash) {
		t.Fatalf("thread %s: %v", th.ID, ids)
	}
	b, _ := mcall(t, f.env, NameThread, idArg(sent.Thread))
	for _, word := range []string{"more", "hidden", "total", "count"} {
		if strings.Contains(string(b.([]byte)), `"`+word) {
			t.Errorf("the answer says what it leaves out: %s", b)
		}
	}
	if c := mcode(t, f.env, NameThread, idArg(f.seal(opaque.Thread, "-"+f.seed.Junk))); c != CodeNotFound {
		t.Errorf("a thread wholly outside: %q", c)
	}
	ofB := f.envB.IDs.Seal(opaque.Thread, f.acctB, f.cid("-"+f.other.Ordinary))
	if c := mcode(t, f.env, NameThread, idArg(ofB)); c != CodeNotFound {
		t.Errorf("another account's thread: %q", c)
	}
	if c := mcode(t, f.env, NameThread, idArg(f.seal(opaque.Message, f.seed.Sent))); c != CodeNotFound {
		t.Errorf("a message's id as a thread's: %q", c)
	}
	conformsTo(t, NameThread, th, outputOf(t, NameThread).AnyOf[0])
}

// A ticket bound to a message bounds mail_read and mail_thread to that message and its thread; a
// search stays the consent's, and another of its results is not found, as outside the perimeter.
func TestItemBound(t *testing.T) {
	f := newGoFixture(t, perimeter.Perimeter{}, allScopes...)
	all := f.search(t, `{"limit":50}`)
	var ordinaryThread string
	for _, h := range all.Items {
		if h.ID == f.seal(opaque.Message, f.seed.Ordinary) {
			ordinaryThread = h.Thread
		}
	}
	if ordinaryThread == "" {
		t.Fatal("witness: Ordinary not found by a search")
	}
	f.env.Item = f.cid(f.seed.Sent)
	if got := f.search(t, `{"limit":50}`); len(got.Items) != len(all.Items) {
		t.Fatalf("the search under an item: %d results, %d without", len(got.Items), len(all.Items))
	}
	sent := mget[messageItem](t, f.env, NameRead, idArg(f.seal(opaque.Message, f.seed.Sent)))
	th := mget[threadItem](t, f.env, NameThread, idArg(sent.Thread))
	if len(th.Items) != 2 {
		t.Fatalf("the item's thread: %d messages", len(th.Items))
	}
	for _, h := range th.Items {
		mget[messageItem](t, f.env, NameRead, idArg(h.ID))
	}
	if c := mcode(t, f.env, NameRead, idArg(f.seal(opaque.Message, f.seed.Ordinary))); c != CodeNotFound {
		t.Errorf("a result outside the item's thread: %q", c)
	}
	if c := mcode(t, f.env, NameThread, idArg(ordinaryThread)); c != CodeNotFound {
		t.Errorf("another thread: %q", c)
	}
	f.env.Item = ""
	mget[messageItem](t, f.env, NameRead, idArg(f.seal(opaque.Message, f.seed.Ordinary)))
}

// Contacts: found by a name, an address, a phone or an organization, never by a note; read by
// their id; another account's not found; pages by an opaque cursor that serves no other search.
func TestModuleContacts(t *testing.T) {
	f := newGoFixture(t, perimeter.Perimeter{}, allScopes...)
	jd := f.core.AddCard(f.acctA, map[string]any{
		"name": map[string]any{"full": "Jeanne Dupont"},
		"emails": map[string]any{"e": map[string]any{"address": "jd@example.test",
			"contexts": map[string]any{"work": true}}},
		"phones": map[string]any{"p": map[string]any{"number": "+33 1 23 45 67 89",
			"features": map[string]any{"mobile": true}}},
		"organizations": map[string]any{"o": map[string]any{"name": "Fibre SA"}},
		"notes":         map[string]any{"n": map[string]any{"note": "mot-de-la-note"}},
	})
	for i := range 4 {
		f.core.AddCard(f.acctA, map[string]any{"name": map[string]any{"full": fmt.Sprintf("Carte %d", i)}})
	}
	// fakecore numbers each account's objects apart: B's card comes past A's five, which no card of A
	// bears.
	var ofB string
	for i := range 6 {
		ofB = f.core.AddCard(f.acctB, map[string]any{"name": map[string]any{"full": fmt.Sprintf("Carte de B %d", i)}})
	}

	for _, text := range []string{"dupont", "jd@example", "45 67", "fibre"} {
		got := mget[contactsOut](t, f.env, NameContactsSearch, `{"text":"`+text+`"}`)
		if len(got.Items) != 1 || got.Items[0].ID != f.seal(opaque.Contact, jd) {
			t.Fatalf("%q: %+v", text, got)
		}
	}
	if got := mget[contactsOut](t, f.env, NameContactsSearch, `{"text":"mot-de-la-note"}`); len(got.Items) != 0 {
		t.Fatalf("a note's word finds a card: %+v", got)
	}
	c := mget[contactItem](t, f.env, NameContactsRead, idArg(f.seal(opaque.Contact, jd)))
	if c.Name != "Jeanne Dupont" || len(c.Emails) != 1 || c.Emails[0].Value != "jd@example.test" ||
		!strings.Contains(c.Emails[0].Label, "work") || len(c.Phones) != 1 ||
		!strings.Contains(c.Phones[0].Label, "mobile") || !slices.Equal(c.Organizations, []string{"Fibre SA"}) ||
		c.Truncated {
		t.Fatalf("the card: %+v", c)
	}
	conformsTo(t, NameContactsRead, c, outputOf(t, NameContactsRead).AnyOf[0])

	// A3: another account's card, sealed for it, or for this account by the same key.
	for name, id := range map[string]string{"sealed for B": f.envB.IDs.Seal(opaque.Contact, f.acctB, f.cid(ofB)),
		"B's card sealed for A": f.seal(opaque.Contact, ofB), "a message's id": f.seal(opaque.Message, f.seed.Sent)} {
		if code := mcode(t, f.env, NameContactsRead, idArg(id)); code != CodeNotFound {
			t.Errorf("%s: %q", name, code)
		}
	}

	// Pages: five cards two by two, each once; the cursor serves this search alone.
	var seen []string
	page := mget[contactsOut](t, f.env, NameContactsSearch, `{"limit":2}`)
	conformsTo(t, NameContactsSearch, page, outputOf(t, NameContactsSearch).AnyOf[0])
	first := page.Next
	for {
		for _, x := range page.Items {
			seen = append(seen, x.ID)
		}
		if page.Next == "" {
			break
		}
		page = mget[contactsOut](t, f.env, NameContactsSearch, `{"limit":2,"cursor":"`+page.Next+`"}`)
	}
	if len(seen) != 5 || len(slices.Compact(slices.Sorted(slices.Values(seen)))) != 5 {
		t.Fatalf("pages: %v", seen)
	}
	for name, args := range map[string]string{
		NameContactsSearch:  `{"text":"carte","cursor":"` + first + `"}`,
		NameDirectorySearch: `{"cursor":"` + first + `"}`,
		NameSearch:          `{"cursor":"` + first + `"}`,
	} {
		if _, p := mcall(t, f.env, name, args); p == nil || p.Code != CodeInvalidRequest {
			t.Errorf("a contacts cursor in %s: %+v", name, p)
		}
	}
	if _, p := mcall(t, f.envB, NameContactsSearch, `{"cursor":"`+first+`"}`); p == nil ||
		p.Code != CodeInvalidRequest {
		t.Errorf("A's cursor for B: %+v", p)
	}

	// The text's bounds: 32 words, 200 characters, no control character.
	if code := mcode(t, f.env, NameContactsSearch, `{"text":"`+strings.Repeat("a ", 32)+`"}`); code != "" {
		t.Errorf("32 words: %q", code)
	}
	for _, args := range []string{`{"text":"` + strings.Repeat("a ", 33) + `"}`,
		`{"text":"` + strings.Repeat("a", 201) + `"}`,
		`{"text":"a\u0007b"}`, `{"limit":0}`, `{"limit":51}`, `{"cursor":"cur_x"}`} {
		if code := mcode(t, f.env, NameContactsSearch, args); code != CodeInvalidRequest {
			t.Errorf("%s: %q", args, code)
		}
	}
}

// The directory: its entries by name, address or description, with their kind; every entry without
// text; an opaque id of its own.
func TestModuleDirectory(t *testing.T) {
	f := newGoFixture(t, perimeter.Perimeter{}, allScopes...)
	for _, e := range []core.Entry{{Kind: core.EntryIndividual, Name: "Zoé Martin", Address: "zoe@example.test"},
		{Kind: core.EntryGroup, Name: "Achats", Address: "achats@example.test", Description: "la liste des achats"},
		{Kind: core.EntryLocation, Name: "Salle B"}} {
		f.core.AddEntry(e)
	}
	got := mget[entriesOut](t, f.env, NameDirectorySearch, `{"text":"achats"}`)
	if len(got.Items) != 1 || got.Items[0].Kind != core.EntryGroup || got.Items[0].Address != "achats@example.test" ||
		got.Items[0].Description != "la liste des achats" || !strings.HasPrefix(got.Items[0].ID, "dir_") {
		t.Fatalf("achats: %+v", got)
	}
	all := mget[entriesOut](t, f.env, NameDirectorySearch, `{}`)
	if len(all.Items) != 3 || all.Items[0].Name != "Achats" || all.Items[2].Name != "Zoé Martin" {
		t.Fatalf("every entry, by name: %+v", all)
	}
	conformsTo(t, NameDirectorySearch, all, outputOf(t, NameDirectorySearch).AnyOf[0])
	two := mget[entriesOut](t, f.env, NameDirectorySearch, `{"limit":2}`)
	if len(two.Items) != 2 || two.Next == "" {
		t.Fatalf("a page of two: %+v", two)
	}
	rest := mget[entriesOut](t, f.env, NameDirectorySearch, `{"limit":2,"cursor":"`+two.Next+`"}`)
	if len(rest.Items) != 1 || rest.Next != "" || rest.Items[0].Name != "Zoé Martin" {
		t.Fatalf("the next page: %+v", rest)
	}
}
