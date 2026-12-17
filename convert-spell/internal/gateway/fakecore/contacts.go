// SPDX-License-Identifier: AGPL-3.0-or-later

package fakecore

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
)

// card is a card of an account's address book: a JSContact Card (RFC 9553) as it was given.
type card struct {
	id   string
	body map[string]any
}

// BookName is the name of the one address book of each account, whose identifier is ContactsID.
const BookName = "Contacts"

// AddCard files a card in the account's address book and returns its identifier. The card is kept
// as it is given, odd values included, as the Go core keeps what it does not check: the objects of
// a card's maps are the client's that wrote it.
func (c *Core) AddCard(account string, body map[string]any) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.box(account)
	id := strconv.Itoa(b.next)
	b.next++
	b.cards = append(b.cards, card{id: id, body: maps.Clone(body)})
	return id
}

// AddEntry adds an entry to the directory every account reads, and returns its identifier; the
// entry's own is not read. Its Kind is one of RFC 9670's, or another for a test of an odd core.
func (c *Core) AddEntry(e core.Entry) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	e.ID = strconv.Itoa(900000 + len(c.directory))
	c.directory = append(c.directory, e)
	return e.ID
}

// capabilityOf is the capability a method of the socket needs among those the request names.
func capabilityOf(method string) string {
	switch {
	case strings.HasPrefix(method, "AddressBook/"), strings.HasPrefix(method, "ContactCard/"):
		return "urn:ietf:params:jmap:contacts"
	case strings.HasPrefix(method, "Principal/"):
		return "urn:ietf:params:jmap:principals"
	}
	return "urn:ietf:params:jmap:mail"
}

// refIDs are the ids a /get asks for: its ids, or those of a back-reference to the /query of that
// name, at /ids (RFC 8620, 3.7). false: neither.
func refIDs(args map[string]json.RawMessage, results map[string]any, query string) ([]string, bool) {
	ref, ok := args["#ids"]
	if !ok {
		var ids []string
		return ids, json.Unmarshal(args["ids"], &ids) == nil
	}
	var r struct{ ResultOf, Name, Path string }
	if json.Unmarshal(ref, &r) != nil || r.Name != query || r.Path != "/ids" {
		return nil, false
	}
	q, ok := results[r.ResultOf].(map[string]any)
	if !ok {
		return nil, false
	}
	ids, ok := q["ids"].([]string)
	return ids, ok
}

// window reads a /query's position and limit: no limit is -1. false: one of them is not a number
// the core takes.
func window(args map[string]json.RawMessage) (position, limit int, ok bool) {
	limit = -1
	if p, there := args["position"]; there && (json.Unmarshal(p, &position) != nil || position < 0) {
		return 0, 0, false
	}
	if l, there := args["limit"]; there && (json.Unmarshal(l, &limit) != nil || limit < 0) {
		return 0, 0, false
	}
	return position, limit, true
}

// page is the ids from position, limit of them at most (none: -1).
func page(all []string, position, limit int) []string {
	ids := []string{}
	for i := position; i < len(all) && (limit < 0 || len(ids) < limit); i++ {
		ids = append(ids, all[i])
	}
	return ids
}

// pick keeps of all the properties asked, every one of them when none is; a property the type does
// not have is false. One all has not, the object does not have: it is left out.
func pick(all map[string]any, props []string, known func(string) bool) (map[string]any, bool) {
	if props == nil {
		return all, true
	}
	out := map[string]any{}
	for _, p := range props {
		if !known(p) {
			return nil, false
		}
		if v, ok := all[p]; ok {
			out[p] = v
		}
	}
	return out, true
}

// threads answers Thread/get: each thread's messages the socket shows, oldest first.
func (s *GoSocket) threads(account string, args map[string]json.RawMessage) (any, string) {
	var ids []string
	if json.Unmarshal(args["ids"], &ids) != nil {
		return nil, "invalidArguments"
	}
	visible := s.visible(s.c.box(account))
	slices.SortStableFunc(visible, func(x, y core.Message) int {
		if c := x.Date.Compare(y.Date); c != 0 {
			return c
		}
		return strings.Compare(x.ID, y.ID)
	})
	list, notFound := []any{}, []string{}
	for _, id := range ids {
		emails := []string{}
		for _, m := range visible {
			if UUID(m.Thread) == id {
				emails = append(emails, UUID(m.ID))
			}
		}
		if len(emails) == 0 {
			notFound = append(notFound, id)
			continue
		}
		list = append(list, map[string]any{"id": id, "emailIds": emails})
	}
	return map[string]any{"accountId": account, "state": "s", "list": list, "notFound": notFound}, ""
}

// addressBooks answers AddressBook/get: the account's one address book.
func (s *GoSocket) addressBooks(account string, args map[string]json.RawMessage) (any, string) {
	var props []string
	if p, ok := args["properties"]; ok && json.Unmarshal(p, &props) != nil {
		return nil, "invalidArguments"
	}
	book, ok := pick(map[string]any{"id": UUID(ContactsID), "name": BookName, "isDefault": true},
		props, func(p string) bool { return p == "id" || p == "name" || p == "isDefault" })
	if !ok {
		return nil, "invalidArguments"
	}
	return map[string]any{"accountId": account, "state": "s", "list": []any{book}, "notFound": []string{}}, ""
}

func object(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func text(v any) string {
	s, _ := v.(string)
	return s
}

// cardTexts are the texts of a card a field of ContactCard/query's filter searches (RFC 9610, 3.3.1):
// those of its name, its emails, its phones, its organizations, and for text its notes too, as the
// core's text does.
func cardTexts(body map[string]any, field string) []string {
	var out []string
	add := func(prop string, keys ...string) {
		for _, o := range object(body[prop]) {
			for _, k := range keys {
				out = append(out, text(object(o)[k]))
			}
		}
	}
	if field == "name" || field == "text" {
		name := object(body["name"])
		out = append(out, text(name["full"]))
		comps, _ := name["components"].([]any)
		for _, c := range comps {
			out = append(out, text(object(c)["value"]))
		}
	}
	if field == "email" || field == "text" {
		add("emails", "address", "label")
	}
	if field == "phone" || field == "text" {
		add("phones", "number", "label")
	}
	if field == "organization" || field == "text" {
		add("organizations", "name")
	}
	if field == "text" {
		add("notes", "note")
	}
	return out
}

// matchCard applies ContactCard/query's filter: its operators, and the fields of cardTexts, each
// within one of the card's texts, the case aside.
func matchCard(body map[string]any, raw json.RawMessage) (bool, error) {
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
			ok, err := matchCard(body, c)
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
	for k, v := range f {
		var needle string
		switch k {
		case "name", "email", "phone", "organization", "text":
			if json.Unmarshal(v, &needle) != nil {
				return false, errFilter
			}
		default:
			return false, errFilter
		}
		found := slices.ContainsFunc(cardTexts(body, k), func(t string) bool {
			return t != "" && strings.Contains(strings.ToLower(t), strings.ToLower(needle))
		})
		if !found {
			return false, nil
		}
	}
	return true, nil
}

// cardQuery answers ContactCard/query: the cards the filter takes, by their names.
func (s *GoSocket) cardQuery(account string, args map[string]json.RawMessage) (any, string) {
	position, limit, ok := window(args)
	if !ok {
		return nil, "invalidArguments"
	}
	b := s.c.box(account)
	var hits []card
	for _, cd := range b.cards {
		met := true
		if raw, there := args["filter"]; there && string(raw) != "null" {
			var err error
			if met, err = matchCard(cd.body, raw); err != nil {
				return nil, "unsupportedFilter"
			}
		}
		if met {
			hits = append(hits, cd)
		}
	}
	name := func(cd card) string {
		n := object(cd.body["name"])
		return strings.ToLower(text(n["full"]))
	}
	slices.SortStableFunc(hits, func(x, y card) int { return strings.Compare(name(x), name(y)) })
	all := make([]string, len(hits))
	for i, cd := range hits {
		all[i] = UUID(cd.id)
	}
	return map[string]any{"accountId": account, "queryState": "q", "canCalculateChanges": false,
		"position": position, "ids": page(all, position, limit)}, ""
}

// cardGet answers ContactCard/get: each card as it was given, with its id and its address book.
func (s *GoSocket) cardGet(account string, args map[string]json.RawMessage, results map[string]any) (any, string) {
	ids, ok := refIDs(args, results, "ContactCard/query")
	if !ok {
		return nil, "invalidArguments"
	}
	var props []string
	if p, there := args["properties"]; there && json.Unmarshal(p, &props) != nil {
		return nil, "invalidArguments"
	}
	byID := map[string]card{}
	for _, cd := range s.c.box(account).cards {
		byID[UUID(cd.id)] = cd
	}
	list, notFound := []any{}, []string{}
	for _, id := range ids {
		cd, there := byID[id]
		if !there {
			notFound = append(notFound, id)
			continue
		}
		all := maps.Clone(cd.body)
		all["id"], all["addressBookIds"] = id, map[string]bool{UUID(ContactsID): true}
		o, ok := pick(all, props, func(string) bool { return true })
		if !ok {
			return nil, "invalidArguments"
		}
		list = append(list, o)
	}
	return map[string]any{"accountId": account, "state": "s", "list": list, "notFound": notFound}, ""
}

// principalQuery answers Principal/query: the entries whose name, address or description holds
// text, whose name holds name, whose address holds email, the case aside, by their names. The core
// gives 100 at most at once, and says so (limit).
func (s *GoSocket) principalQuery(account string, args map[string]json.RawMessage) (any, string) {
	position, limit, ok := window(args)
	if !ok {
		return nil, "invalidArguments"
	}
	var f map[string]string
	if raw, there := args["filter"]; there && string(raw) != "null" && json.Unmarshal(raw, &f) != nil {
		return nil, "unsupportedFilter"
	}
	in := func(hay, needle string) bool { return strings.Contains(strings.ToLower(hay), strings.ToLower(needle)) }
	var hits []core.Entry
	for _, e := range s.c.directory {
		met := true
		for k, v := range f {
			switch k {
			case "text":
				met = met && (in(e.Name, v) || in(e.Address, v) || in(e.Description, v))
			case "name":
				met = met && in(e.Name, v)
			case "email":
				met = met && in(e.Address, v)
			default:
				return nil, "unsupportedFilter"
			}
		}
		if met {
			hits = append(hits, e)
		}
	}
	slices.SortStableFunc(hits, func(x, y core.Entry) int {
		return strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name))
	})
	all := make([]string, len(hits))
	for i, e := range hits {
		all[i] = UUID(e.ID)
	}
	out := map[string]any{"accountId": account, "queryState": "q", "canCalculateChanges": false,
		"position": position}
	if limit < 0 || limit > 100 {
		limit = 100
		out["limit"] = limit
	}
	out["ids"] = page(all, position, limit)
	return out, ""
}

// principalGet answers Principal/get, the properties of RFC 9670 that the core gives.
func (s *GoSocket) principalGet(account string, args map[string]json.RawMessage, results map[string]any) (any, string) {
	ids, ok := refIDs(args, results, "Principal/query")
	if !ok {
		return nil, "invalidArguments"
	}
	var props []string
	if p, there := args["properties"]; there && json.Unmarshal(p, &props) != nil {
		return nil, "invalidArguments"
	}
	known := func(p string) bool {
		return slices.Contains([]string{"id", "type", "name", "description", "email", "timeZone", "capabilities",
			"accounts"}, p)
	}
	orNull := func(s string) any {
		if s == "" {
			return nil
		}
		return s
	}
	byID := map[string]core.Entry{}
	for _, e := range s.c.directory {
		byID[UUID(e.ID)] = e
	}
	list, notFound := []any{}, []string{}
	for _, id := range ids {
		e, there := byID[id]
		if !there {
			notFound = append(notFound, id)
			continue
		}
		all := map[string]any{"id": id, "type": e.Kind, "name": e.Name, "description": orNull(e.Description),
			"email": orNull(e.Address), "timeZone": nil, "capabilities": map[string]any{}, "accounts": nil}
		o, ok := pick(all, props, known)
		if !ok {
			return nil, "invalidArguments"
		}
		list = append(list, o)
	}
	return map[string]any{"accountId": account, "state": "s", "list": list, "notFound": notFound}, ""
}
