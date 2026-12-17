// SPDX-License-Identifier: AGPL-3.0-or-later

package gocore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/fakecore"
)

// gocore reads a thread, the contacts and the directory: a module's tools take it as a Reader.
var _ core.Reader = (*Mailbox)(nil)

const (
	book  = "4d000000-0000-4000-8000-000000000001"
	card1 = "5e000000-0000-4000-8000-000000000001"
	card2 = "5e000000-0000-4000-8000-000000000002"
	card3 = "5e000000-0000-4000-8000-000000000003"
	prn1  = "6f000000-0000-4000-8000-000000000001"
	prn2  = "6f000000-0000-4000-8000-000000000002"
	prn3  = "6f000000-0000-4000-8000-000000000003"
)

// What a request names, as the fake core records it.
var (
	usingMail       = []string{capCore, capMail}
	usingContacts   = []string{capCore, capContacts}
	usingPrincipals = []string{capCore, capPrincipals}
)

// uuidN is the n-th identifier of a family, in the core's form.
func uuidN(head string, n int) string { return fmt.Sprintf("%s-0000-4000-8000-%012d", head, n) }

// TestThread: the thread's messages come oldest first, as the core lists them, each with all its
// folders for the tools to judge; one gone, one of another thread, one whose identifier is not the
// core's are left out, and a thread left empty is not found.
func TestThread(t *testing.T) {
	ids := []any{"not-a-uuid", msg1, msg2, msg1, msg3}
	two := emailOf(msg1, inbox, "2026-12-15T08:00:00Z", nil)
	two["mailboxIds"] = map[string]bool{inbox: true, trash: true}
	m, seen := open(t, api{
		"Thread/get": func(args map[string]any) (any, string) {
			if got, _ := args["ids"].([]any); len(got) != 1 || got[0] != thr {
				return map[string]any{"list": []any{}, "notFound": got}, ""
			}
			return map[string]any{"list": []any{map[string]any{"id": thr, "emailIds": ids}}, "notFound": []any{}}, ""
		},
		"Email/get": func(args map[string]any) (any, string) {
			other := emailOf(msg2, inbox, "2026-12-15T09:00:00Z", nil)
			other["threadId"] = "3c000000-0000-4000-8000-000000000002"
			return map[string]any{"list": []any{other, two}, "notFound": []any{msg3}}, ""
		},
	})
	ctx := context.Background()
	got, err := m.Thread(ctx, thr)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != thr || len(got.Messages) != 1 || got.Messages[0].ID != msg1 ||
		!reflect.DeepEqual(got.Messages[0].Folders, []string{inbox, trash}) {
		t.Errorf("thread %+v", got)
	}
	if len(*seen) != 2 {
		t.Fatalf("%d requests", len(*seen))
	}
	if a := (*seen)[1]; a["method"] != "Email/get" || !reflect.DeepEqual(a["ids"], []any{msg1, msg2, msg3}) ||
		!reflect.DeepEqual(a["using"], usingMail) {
		t.Errorf("asked %v", a)
	}
	// Each message left out: not found, as a thread the core does not give, and an identifier that
	// is not the core's, which is not sent.
	ids = []any{msg2, msg3}
	if _, err := m.Thread(ctx, thr); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("all left out: %v", err)
	}
	if _, err := m.Thread(ctx, "3c000000-0000-4000-8000-000000000009"); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
	n := len(*seen)
	if _, err := m.Thread(ctx, "-12"); !errors.Is(err, core.ErrNotFound) || len(*seen) != n {
		t.Errorf("not an identifier of the core: %v", err)
	}
}

// TestThreadNewest: of a long thread, the newest core.MaxThread messages are read, in one Email/get.
func TestThreadNewest(t *testing.T) {
	var all []any
	for i := range core.MaxThread + 50 {
		all = append(all, uuidN("2b000000", i+1))
	}
	m, seen := open(t, api{
		"Thread/get": func(map[string]any) (any, string) {
			return map[string]any{"list": []any{map[string]any{"id": thr, "emailIds": all}}}, ""
		},
		"Email/get": func(args map[string]any) (any, string) {
			var list []any
			for _, id := range args["ids"].([]any) {
				list = append(list, emailOf(id.(string), inbox, "2026-12-15T08:00:00Z", nil))
			}
			return map[string]any{"list": list}, ""
		},
	})
	got, err := m.Thread(context.Background(), thr)
	if err != nil {
		t.Fatal(err)
	}
	asked := (*seen)[1]["ids"].([]any)
	if len(asked) != core.MaxThread || asked[0] != all[50] || len(got.Messages) != core.MaxThread ||
		got.Messages[0].ID != all[50] || got.Messages[core.MaxThread-1].ID != all[len(all)-1] {
		t.Errorf("asked %d from %v, read %d", len(asked), asked[0], len(got.Messages))
	}
}

// TestAddressBooks: the account's address books, by an identifier of the core's, once each.
func TestAddressBooks(t *testing.T) {
	m, seen := open(t, api{"AddressBook/get": func(map[string]any) (any, string) {
		return map[string]any{"list": []any{map[string]any{"id": book, "name": "Contacts"},
			map[string]any{"id": "7", "name": "Bad"}, map[string]any{"id": book, "name": "Again"}}}, ""
	}})
	got, err := m.AddressBooks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []core.AddressBook{{ID: book, Name: "Contacts"}}) {
		t.Errorf("books %+v", got)
	}
	if a := (*seen)[0]; !reflect.DeepEqual(a["using"], usingContacts) || a["ids"] != nil {
		t.Errorf("asked %v", a)
	}
}

func card(id string, fields map[string]any) map[string]any {
	c := map[string]any{"id": id, "addressBookIds": map[string]any{book: true, "bad": true}}
	for k, v := range fields {
		c[k] = v
	}
	return c
}

// TestContacts: a search names the client's text in the names, the addresses, the phones and the
// organizations alone, never the core's text, which would search the notes too; a card is read
// in its bounded properties, the most preferred value first, a value of an odd type left out
// without the card, and the page has a cursor when the core has more.
func TestContacts(t *testing.T) {
	// Two bytes each, after five: the cut falls inside one.
	long := strings.Repeat("é", core.MaxContactText)
	var many = map[string]any{}
	for i := range core.MaxContactValues + 4 {
		many[fmt.Sprintf("e%02d", i)] = map[string]any{"address": fmt.Sprintf("a%02d@example.test", i)}
	}
	cards := []any{
		card(card2, map[string]any{
			"name": map[string]any{"components": []any{
				map[string]any{"kind": "given", "value": "Anna"}, map[string]any{"kind": "separator", "value": ", "},
				map[string]any{"kind": "surname", "value": long}}},
			"emails": many, "phones": "not a map", "organizations": map[string]any{"x": "not an object"},
		}),
		card(card1, map[string]any{
			"name": map[string]any{"full": "Jeanne Dupont", "components": []any{map[string]any{"value": "Jeanne"}}},
			"emails": map[string]any{
				"a": map[string]any{"address": "jd@example.test", "label": "perso"},
				"b": map[string]any{"address": "j.dupont@acme.test", "contexts": map[string]any{"work": true},
					"pref": 2},
				"c": map[string]any{"address": 5},
			},
			"phones": map[string]any{"p": map[string]any{"number": "+33 1 23",
				"features": map[string]any{"mobile": true},
				"contexts": map[string]any{"private": true, "work": false}}},
			"organizations": map[string]any{"o": map[string]any{"name": "Acme",
				"units": []any{map[string]any{"name": "R&D"}}}},
			"notes": map[string]any{"n": map[string]any{"note": "never read"}},
		}),
	}
	m, seen := open(t, api{
		"ContactCard/query": func(args map[string]any) (any, string) {
			return map[string]any{"ids": []any{card1, card2, card3}, "position": args["position"]}, ""
		},
		"ContactCard/get": func(map[string]any) (any, string) {
			return map[string]any{"list": cards, "notFound": []any{}}, ""
		},
	})
	ctx := context.Background()
	page, err := m.Contacts(ctx, core.ContactQuery{Text: "dupont", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if page.Next != "2" || len(page.Items) != 2 {
		t.Fatalf("page %+v", page)
	}
	want := core.Contact{ID: card1, Books: []string{book}, Name: "Jeanne Dupont",
		Emails: []core.Labelled{{Value: "j.dupont@acme.test", Label: "work"},
			{Value: "jd@example.test", Label: "perso"}},
		Phones: []core.Labelled{{Value: "+33 1 23", Label: "private mobile"}}, Organizations: []string{"Acme / R&D"}}
	if !reflect.DeepEqual(page.Items[0], want) {
		t.Errorf("card %+v", page.Items[0])
	}
	odd := page.Items[1]
	if odd.ID != card2 || !odd.Cut || len(odd.Name) > core.MaxContactText || !utf8.ValidString(odd.Name) ||
		!strings.HasPrefix(odd.Name, "Anna é") || len(odd.Emails) != core.MaxContactValues ||
		odd.Emails[0].Value != "a00@example.test" || odd.Phones != nil || odd.Organizations != nil {
		t.Errorf("odd card %+v", odd)
	}
	q, g := (*seen)[0], (*seen)[1]
	filter, _ := json.Marshal(q["filter"])
	wantFilter := `{"conditions":[{"name":"dupont"},{"email":"dupont"},{"phone":"dupont"},{"organization":"dupont"}],` +
		`"operator":"OR"}`
	if string(filter) != wantFilter || q["limit"] != float64(3) || q["position"] != float64(0) ||
		!reflect.DeepEqual(q["using"], usingContacts) {
		t.Errorf("query %v, filter %s", q, filter)
	}
	props := []any{"id", "addressBookIds", "name", "emails", "phones", "organizations"}
	if !reflect.DeepEqual(g["properties"], props) ||
		g["#ids"] == nil {
		t.Errorf("get %v", g)
	}
	// The cursor gives the position of the next page; no text, no filter.
	if _, err := m.Contacts(ctx, core.ContactQuery{Limit: 2, Cursor: page.Next}); err != nil {
		t.Fatal(err)
	}
	if q := (*seen)[2]; q["position"] != float64(2) || q["filter"] != nil {
		t.Errorf("next page %v", q)
	}
	// What gocore never sends.
	n := len(*seen)
	for _, bad := range []core.ContactQuery{
		{Limit: 0}, {Limit: maxCards + 1}, {Limit: 1, Text: "a\x00b"}, {Limit: 1, Text: strings.Repeat("a", 1025)},
		{Limit: 1, Cursor: "0"}, {Limit: 1, Cursor: "x"}, {Limit: 1, Cursor: "02"}, {Limit: 1, Cursor: "5000"},
		{Limit: 1, Cursor: "123456789"}, {Limit: 1, Cursor: "3/1700000000000"},
	} {
		if _, err := m.Contacts(ctx, bad); !errors.Is(err, errQuery) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if len(*seen) != n {
		t.Errorf("sent %d requests", len(*seen)-n)
	}
}

// TestContact: one card, read by an identifier of the core's; another, or none, is not found.
func TestContact(t *testing.T) {
	m, seen := open(t, api{"ContactCard/get": func(args map[string]any) (any, string) {
		switch args["ids"].([]any)[0] {
		case card1:
			c := card(card1, map[string]any{"name": map[string]any{"full": "Jeanne"}})
			return map[string]any{"list": []any{c}}, ""
		case card2:
			return map[string]any{"list": []any{card(card3, nil)}}, ""
		}
		return map[string]any{"list": []any{}, "notFound": args["ids"]}, ""
	}})
	ctx := context.Background()
	got, err := m.Contact(ctx, card1)
	if err != nil || got.ID != card1 || got.Name != "Jeanne" || !reflect.DeepEqual(got.Books, []string{book}) {
		t.Errorf("card %+v %v", got, err)
	}
	for _, id := range []string{card2, card3} {
		if _, err := m.Contact(ctx, id); !errors.Is(err, core.ErrNotFound) {
			t.Errorf("%s: %v", id, err)
		}
	}
	n := len(*seen)
	if _, err := m.Contact(ctx, "7"); !errors.Is(err, core.ErrNotFound) || len(*seen) != n {
		t.Errorf("not an identifier of the core: %v", err)
	}
	if a := (*seen)[0]; !reflect.DeepEqual(a["using"], usingContacts) {
		t.Errorf("asked %v", a)
	}
}

// TestDirectory: a search of the directory, by the core's text, in the order the core gives; an
// entry of a kind RFC 9670 has not is left out, and a text is cut.
func TestDirectory(t *testing.T) {
	m, seen := open(t, api{
		"Principal/query": func(args map[string]any) (any, string) {
			return map[string]any{"ids": []any{prn1, prn2, prn3}, "position": args["position"]}, ""
		},
		"Principal/get": func(map[string]any) (any, string) {
			return map[string]any{"list": []any{
				map[string]any{"id": prn2, "type": "other", "name": "Odd", "email": nil, "description": nil},
				map[string]any{"id": prn1, "type": "individual", "name": "Alice", "email": "alice@example.test",
					"description": nil},
				map[string]any{"id": prn3, "type": "group", "name": "Équipe", "email": "equipe@example.test",
					"description": strings.Repeat("d", core.MaxContactText+10)},
			}}, ""
		},
	})
	ctx := context.Background()
	page, err := m.Directory(ctx, core.DirectoryQuery{Text: "ali", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	want := []core.Entry{{ID: prn1, Kind: core.EntryIndividual, Name: "Alice", Address: "alice@example.test"}}
	if !reflect.DeepEqual(page.Items, want) || page.Next != "2" {
		t.Errorf("page %+v", page)
	}
	q := (*seen)[0]
	if f, _ := json.Marshal(q["filter"]); string(f) != `{"text":"ali"}` || q["limit"] != float64(3) ||
		!reflect.DeepEqual(q["using"], usingPrincipals) {
		t.Errorf("query %v", q)
	}
	page, err = m.Directory(ctx, core.DirectoryQuery{Limit: 3, Cursor: "2"})
	if err != nil || len(page.Items) != 2 || page.Next != "" || len(page.Items[1].Description) != core.MaxContactText {
		t.Errorf("all: %+v %v", page, err)
	}
	if q := (*seen)[2]; q["position"] != float64(2) || q["filter"] != nil {
		t.Errorf("query %v", q)
	}
	for _, bad := range []core.DirectoryQuery{{Limit: maxEntries + 1}, {Limit: 1, Cursor: "-1"}} {
		if _, err := m.Directory(ctx, bad); !errors.Is(err, errQuery) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

// TestReaderOnGoSocket: gocore on fakecore's socket, which answers a method only when the request
// names its capability, as the core does. A thread across folders comes whole, oldest first; a
// note's word finds no card, though the core's text would; another account's card is not found.
func TestReaderOnGoSocket(t *testing.T) {
	const (
		accA, accB = "0b6c2a1e-0000-4000-8000-00000000000a", "0b6c2a1e-0000-4000-8000-00000000000b"
		addrA      = "essai-a@example.test"
	)
	c := fakecore.New()
	c.AddAccount(accA, addrA)
	c.AddAccount(accB, "essai-b@example.test")
	day := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	later := c.AddMessage(accA, core.Message{Header: core.Header{Folder: fakecore.SentID, Thread: "500",
		Subject: "Re: devis", Date: day.Add(time.Hour)}})
	first := c.AddMessage(accA, core.Message{Header: core.Header{Folder: fakecore.InboxID, Thread: "500",
		Subject: "devis", Date: day}})
	c.AddMessage(accA, core.Message{Header: core.Header{Folder: fakecore.InboxID, Subject: "autre", Date: day}})
	dupont := c.AddCard(accA, map[string]any{"name": map[string]any{"full": "Jeanne Dupont"},
		"emails": map[string]any{"e": map[string]any{"address": "jd@example.test"}},
		"notes":  map[string]any{"n": map[string]any{"note": "mot-de-la-note"}}})
	c.AddCard(accA, map[string]any{"name": map[string]any{"full": "Bruno Martin"}})
	ofB := c.AddCard(accB, map[string]any{"name": map[string]any{"full": "Carte de B"}})
	for _, e := range []core.Entry{{Kind: core.EntryIndividual, Name: "Zoé", Address: "zoe@example.test"},
		{Kind: core.EntryGroup, Name: "Achats", Address: "achats@example.test", Description: "la liste"},
		{Kind: core.EntryLocation, Name: "Salle B"}} {
		c.AddEntry(e)
	}
	sock := c.GoSocket()
	sock.Secret(addrA, "secret-a-de-synthese")
	dir, err := os.MkdirTemp("", "gr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: sock, ReadHeaderTimeout: 5 * time.Second}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	gc, err := New(Config{Socket: filepath.Join(dir, "s"), Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tok, err := gc.LoginSecret(ctx, addrA, "", []byte("secret-a-de-synthese"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := gc.Open(ctx, tok, accA)
	if err != nil {
		t.Fatal(err)
	}

	th, err := m.Thread(ctx, fakecore.UUID("500"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range th.Messages {
		got = append(got, h.ID+" "+h.Folder)
	}
	if want := []string{fakecore.UUID(first) + " " + fakecore.UUID(fakecore.InboxID),
		fakecore.UUID(later) + " " + fakecore.UUID(fakecore.SentID)}; !slices.Equal(got, want) {
		t.Errorf("thread %q, want %q", got, want)
	}

	books, err := m.AddressBooks(ctx)
	if err != nil || !reflect.DeepEqual(books, []core.AddressBook{{ID: fakecore.UUID(fakecore.ContactsID),
		Name: fakecore.BookName}}) {
		t.Errorf("books %+v %v", books, err)
	}
	page, err := m.Contacts(ctx, core.ContactQuery{Text: "DUPONT", Limit: 10})
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != fakecore.UUID(dupont) ||
		page.Items[0].Emails[0].Value != "jd@example.test" {
		t.Errorf("dupont: %+v %v", page, err)
	}
	if page, err := m.Contacts(ctx, core.ContactQuery{Text: "mot-de-la-note", Limit: 10}); err != nil ||
		len(page.Items) != 0 {
		t.Errorf("a note's word: %+v %v", page, err)
	}
	page, err = m.Contacts(ctx, core.ContactQuery{Limit: 1})
	if err != nil || len(page.Items) != 1 || page.Items[0].Name != "Bruno Martin" || page.Next != "1" {
		t.Errorf("first page: %+v %v", page, err)
	}
	if _, err := m.Contact(ctx, fakecore.UUID(ofB)); !errors.Is(err, core.ErrNotFound) {
		t.Errorf("another account's card: %v", err)
	}

	dirPage, err := m.Directory(ctx, core.DirectoryQuery{Limit: 2})
	if err != nil || len(dirPage.Items) != 2 || dirPage.Items[0].Name != "Achats" ||
		dirPage.Items[0].Description != "la liste" || dirPage.Items[1].Kind != core.EntryLocation ||
		dirPage.Next != "2" {
		t.Errorf("directory: %+v %v", dirPage, err)
	}
	dirPage, err = m.Directory(ctx, core.DirectoryQuery{Text: "zoe@", Limit: 5})
	if err != nil || len(dirPage.Items) != 1 || dirPage.Items[0].Address != "zoe@example.test" {
		t.Errorf("zoe: %+v %v", dirPage, err)
	}
}
