// SPDX-License-Identifier: AGPL-3.0-or-later

package gocore

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
)

// The contacts and the directory, on the socket: AddressBook, ContactCard (RFC 9610) and Principal
// (RFC 9670), read only. The socket gives the account's own address books alone, never another's
// that shares with it.

// The bounds of a page of contacts or of the directory. maxCards cards of the core's largest
// (256 KiB) fit in the answer's bound (maxAnswer), unless JSON's escapes swell them: past it, the
// page is unavailable, never read in part. The core gives 100 principals at most at once, and
// gocore asks one more than the page to know there is a next one.
const (
	maxCards   = 50
	maxEntries = 50
	// maxFilterText is the most bytes of a text searched for: the core's.
	maxFilterText = 1024
)

// cardProperties are what gocore reads of a card: the bounded ones.
var cardProperties = []string{"id", "addressBookIds", "name", "emails", "phones", "organizations"}

// AddressBooks reads the account's address books (AddressBook/get). One whose identifier is not the
// core's is left out; a name is cut at core.MaxContactText bytes.
func (m *Mailbox) AddressBooks(ctx context.Context) ([]core.AddressBook, error) {
	call, err := method("AddressBook/get", "b", map[string]any{"accountId": m.account.ID, "ids": nil,
		"properties": []string{"id", "name"}})
	if err != nil {
		return nil, err
	}
	ans, err := m.call(ctx, call)
	if err != nil {
		return nil, err
	}
	var got struct {
		List []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"list"`
	}
	if err := json.Unmarshal(ans["b"], &got); err != nil {
		return nil, fmt.Errorf("%w: AddressBook/get: unreadable answer", core.ErrUnavailable)
	}
	out := []core.AddressBook{}
	seen := map[string]bool{}
	for _, b := range got.List {
		if !validID(b.ID) || seen[b.ID] {
			continue
		}
		seen[b.ID] = true
		name, _ := clip(b.Name)
		out = append(out, core.AddressBook{ID: b.ID, Name: name})
	}
	return out, nil
}

// searchText says whether gocore sends that text to the core: one it takes, of maxFilterText bytes
// at most and without NUL. The tools bound the client's text before.
func searchText(s string) bool {
	return len(s) <= maxFilterText && !strings.ContainsRune(s, 0)
}

// readOffset reads a cursor of the contacts or of the directory: the position of the next page.
func readOffset(c string) (int, bool) {
	if len(c) > 8 {
		return 0, false
	}
	o, err := strconv.Atoi(c)
	if err != nil || o <= 0 || o >= maxOffset || strconv.Itoa(o) != c {
		return 0, false
	}
	return o, true
}

// next is the cursor after a page at offset of limit items, when the core gave more (more).
func next(offset, limit int, more bool) string {
	if n := offset + limit; more && n < maxOffset {
		return strconv.Itoa(n)
	}
	return ""
}

// Contacts searches the account's cards (ContactCard/query, then ContactCard/get of its ids, in one
// request), in the order of their surnames, then their given names. Text is searched in the names,
// the addresses, the phones and the organizations alone, as core.ContactQuery says: the core's text
// condition would search the notes and the postal addresses too, which the tools do not give, and
// a search there would tell what they hold.
func (m *Mailbox) Contacts(ctx context.Context, q core.ContactQuery) (core.ContactPage, error) {
	if q.Limit <= 0 || q.Limit > maxCards || !searchText(q.Text) {
		return core.ContactPage{}, errQuery
	}
	offset := 0
	if q.Cursor != "" {
		o, ok := readOffset(q.Cursor)
		if !ok {
			return core.ContactPage{}, errQuery
		}
		offset = o
	}
	args := map[string]any{"accountId": m.account.ID, "position": offset, "limit": q.Limit + 1,
		"sort": []any{map[string]any{"property": "name/surname"}, map[string]any{"property": "name/given"}}}
	if q.Text != "" {
		var conds []any
		for _, field := range []string{"name", "email", "phone", "organization"} {
			conds = append(conds, map[string]any{field: q.Text})
		}
		args["filter"] = map[string]any{"operator": "OR", "conditions": conds}
	}
	query, err := method("ContactCard/query", "q", args)
	if err != nil {
		return core.ContactPage{}, err
	}
	get, err := method("ContactCard/get", "g", map[string]any{"accountId": m.account.ID,
		"#ids":       map[string]any{"resultOf": "q", "name": "ContactCard/query", "path": "/ids"},
		"properties": cardProperties})
	if err != nil {
		return core.ContactPage{}, err
	}
	ans, err := m.call(ctx, query, get)
	if err != nil {
		return core.ContactPage{}, err
	}
	var found struct {
		IDs []string `json:"ids"`
	}
	var got struct {
		List []json.RawMessage `json:"list"`
	}
	if json.Unmarshal(ans["q"], &found) != nil || json.Unmarshal(ans["g"], &got) != nil {
		return core.ContactPage{}, fmt.Errorf("%w: ContactCard/query: unreadable answer", core.ErrUnavailable)
	}
	more := len(found.IDs) > q.Limit
	if more {
		found.IDs = found.IDs[:q.Limit]
	}
	byID := map[string]core.Contact{}
	for _, raw := range got.List {
		if c, ok := readCard(raw); ok {
			byID[c.ID] = c
		}
	}
	page := core.ContactPage{Items: []core.Contact{}, Next: next(offset, q.Limit, more)}
	for _, id := range found.IDs {
		if c, ok := byID[id]; ok {
			// Gone between the query and the reading, or not a card gocore reads: not a hit.
			page.Items = append(page.Items, c)
		}
	}
	if err := ctx.Err(); err != nil {
		return core.ContactPage{}, fmt.Errorf("%w: %w", core.ErrUnavailable, err)
	}
	return page, nil
}

// Contact reads one card (ContactCard/get). A card the core does not give, or whose identifier is
// not the core's, is ErrNotFound.
func (m *Mailbox) Contact(ctx context.Context, id string) (core.Contact, error) {
	if !validID(id) {
		return core.Contact{}, core.ErrNotFound
	}
	call, err := method("ContactCard/get", "c", map[string]any{"accountId": m.account.ID, "ids": []string{id},
		"properties": cardProperties})
	if err != nil {
		return core.Contact{}, err
	}
	ans, err := m.call(ctx, call)
	if err != nil {
		return core.Contact{}, err
	}
	var got struct {
		List []json.RawMessage `json:"list"`
	}
	if err := json.Unmarshal(ans["c"], &got); err != nil {
		return core.Contact{}, fmt.Errorf("%w: ContactCard/get: unreadable answer", core.ErrUnavailable)
	}
	if len(got.List) != 1 {
		return core.Contact{}, core.ErrNotFound
	}
	c, ok := readCard(got.List[0])
	if !ok || c.ID != id {
		return core.Contact{}, core.ErrNotFound
	}
	if err := ctx.Err(); err != nil {
		return core.Contact{}, fmt.Errorf("%w: %w", core.ErrUnavailable, err)
	}
	return c, nil
}

// readCard reads a card as the core gives it, property by property: the core checks the types of a
// card's own properties, not those of the objects in its maps, which are the client's that wrote
// it. A value of an unexpected type is left out, never the card, nor the page: one card odd that
// way does not make the contacts unavailable. false when the card is not an object or its
// identifier is not the core's.
func readCard(raw json.RawMessage) (core.Contact, bool) {
	var card map[string]any
	if json.Unmarshal(raw, &card) != nil {
		return core.Contact{}, false
	}
	id, _ := card["id"].(string)
	if !validID(id) {
		return core.Contact{}, false
	}
	c := core.Contact{ID: id}
	cut := false
	for _, b := range sortedTrue(object(card["addressBookIds"])) {
		if validID(b) {
			c.Books = append(c.Books, b)
		}
	}
	c.Name, cut = clip(cardName(object(card["name"])))
	emails, cutEmails := labelled(object(card["emails"]), "address", nil)
	phones, cutPhones := labelled(object(card["phones"]), "number", []string{"features"})
	c.Emails, c.Phones = emails, phones
	cut = cut || cutEmails || cutPhones
	orgs := entries(object(card["organizations"]))
	for _, o := range orgs {
		name := text(o.v["name"])
		var units []string
		for _, u := range list(o.v["units"]) {
			if s := text(object(u)["name"]); s != "" {
				units = append(units, s)
			}
		}
		if len(units) > 0 {
			name = strings.Join(append([]string{name}, units...), " / ")
		}
		if name == "" {
			continue
		}
		if len(c.Organizations) == core.MaxContactValues {
			cut = true
			break
		}
		v, cutName := clip(name)
		c.Organizations = append(c.Organizations, v)
		cut = cut || cutName
	}
	c.Cut = cut
	return c, true
}

// cardName is a card's name (RFC 9553, 2.2.1): its full name, or else its components joined by a
// space, the separators aside.
func cardName(name map[string]any) string {
	if full := text(name["full"]); full != "" {
		return full
	}
	var parts []string
	for _, p := range list(name["components"]) {
		p := object(p)
		if s := text(p["value"]); s != "" && text(p["kind"]) != "separator" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " ")
}

// entry is one object of a card's map, by its id there.
type entry struct {
	k string
	v map[string]any
}

// entries are the objects of a card's map, the most preferred first (pref, from 1, the most; none
// is the least), then by their ids. A value that is not an object is left out.
func entries(m map[string]any) []entry {
	var out []entry
	for k, v := range m {
		if o := object(v); o != nil {
			out = append(out, entry{k, o})
		}
	}
	pref := func(e entry) float64 {
		if p, ok := e.v["pref"].(float64); ok && p >= 1 && p <= 100 {
			return p
		}
		return 101
	}
	slices.SortFunc(out, func(a, b entry) int {
		return cmp.Or(cmp.Compare(pref(a), pref(b)), strings.Compare(a.k, b.k))
	})
	return out
}

// labelled are the values of a card's map (its emails, its phones): value is the property that
// holds each, and each says what it is by its label, or else by its contexts and the sets named in
// sets ("features"). core.MaxContactValues at most; cut says one was left out or cut.
func labelled(m map[string]any, value string, sets []string) ([]core.Labelled, bool) {
	var out []core.Labelled
	cut := false
	for _, e := range entries(m) {
		v := text(e.v[value])
		if v == "" {
			continue
		}
		if len(out) == core.MaxContactValues {
			return out, true
		}
		label := text(e.v["label"])
		if label == "" {
			words := sortedTrue(object(e.v["contexts"]))
			for _, s := range sets {
				words = append(words, sortedTrue(object(e.v[s]))...)
			}
			label = strings.Join(words, " ")
		}
		var c1, c2 bool
		l := core.Labelled{}
		l.Value, c1 = clip(v)
		l.Label, c2 = clip(label)
		cut = cut || c1 || c2
		out = append(out, l)
	}
	return out, cut
}

// clip cuts a text at core.MaxContactText bytes, on a character's edge; true when it did.
func clip(s string) (string, bool) {
	if len(s) <= core.MaxContactText {
		return s, false
	}
	n := core.MaxContactText
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n], true
}

func object(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func list(v any) []any {
	l, _ := v.([]any)
	return l
}

func text(v any) string {
	s, _ := v.(string)
	return s
}

// sortedTrue are the keys of a set whose value is true, in order.
func sortedTrue(m map[string]any) []string {
	var out []string
	for k, v := range m {
		if v == true {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// kinds are the kinds of an entry of the directory gocore gives: those of RFC 9670 the core's
// directory has. An entry of another kind is left out.
var kinds = map[string]bool{core.EntryIndividual: true, core.EntryGroup: true, core.EntryLocation: true,
	core.EntryResource: true}

// Directory searches the domain's directory (Principal/query, then Principal/get of its ids, in one
// request), in the order of the names, the core's only one. The core keeps out the closed accounts
// and the hidden entries, the account's own aside. Each text is cut at core.MaxContactText bytes.
func (m *Mailbox) Directory(ctx context.Context, q core.DirectoryQuery) (core.DirectoryPage, error) {
	if q.Limit <= 0 || q.Limit > maxEntries || !searchText(q.Text) {
		return core.DirectoryPage{}, errQuery
	}
	offset := 0
	if q.Cursor != "" {
		o, ok := readOffset(q.Cursor)
		if !ok {
			return core.DirectoryPage{}, errQuery
		}
		offset = o
	}
	args := map[string]any{"accountId": m.account.ID, "position": offset, "limit": q.Limit + 1}
	if q.Text != "" {
		args["filter"] = map[string]any{"text": q.Text}
	}
	query, err := method("Principal/query", "q", args)
	if err != nil {
		return core.DirectoryPage{}, err
	}
	get, err := method("Principal/get", "g", map[string]any{"accountId": m.account.ID,
		"#ids":       map[string]any{"resultOf": "q", "name": "Principal/query", "path": "/ids"},
		"properties": []string{"id", "type", "name", "email", "description"}})
	if err != nil {
		return core.DirectoryPage{}, err
	}
	ans, err := m.call(ctx, query, get)
	if err != nil {
		return core.DirectoryPage{}, err
	}
	var found struct {
		IDs []string `json:"ids"`
	}
	var got struct {
		List []struct {
			ID          string  `json:"id"`
			Type        string  `json:"type"`
			Name        string  `json:"name"`
			Email       *string `json:"email"`
			Description *string `json:"description"`
		} `json:"list"`
	}
	if json.Unmarshal(ans["q"], &found) != nil || json.Unmarshal(ans["g"], &got) != nil {
		return core.DirectoryPage{}, fmt.Errorf("%w: Principal/query: unreadable answer", core.ErrUnavailable)
	}
	more := len(found.IDs) > q.Limit
	if more {
		found.IDs = found.IDs[:q.Limit]
	}
	byID := map[string]core.Entry{}
	for _, p := range got.List {
		if !validID(p.ID) || !kinds[p.Type] {
			continue
		}
		e := core.Entry{ID: p.ID, Kind: p.Type}
		e.Name, _ = clip(p.Name)
		if p.Email != nil {
			e.Address, _ = clip(*p.Email)
		}
		if p.Description != nil {
			e.Description, _ = clip(*p.Description)
		}
		byID[p.ID] = e
	}
	page := core.DirectoryPage{Items: []core.Entry{}, Next: next(offset, q.Limit, more)}
	for _, id := range found.IDs {
		if e, ok := byID[id]; ok {
			page.Items = append(page.Items, e)
		}
	}
	if err := ctx.Err(); err != nil {
		return core.DirectoryPage{}, fmt.Errorf("%w: %w", core.ErrUnavailable, err)
	}
	return page, nil
}
