// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// What the fake plays of the core's contacts (zcs-ng-core, internal/jmapcontacts: addressbook.go, card.go, query.go): the
// address books and the cards the test gives it, JSContact as the core keeps them, read as the core reads them. The filter is the
// core's: inAddressBook, uid, kind, hasMember, and the texts (a term is folded, marks and case gone, and found in the folded
// text of its field); its bounds are the core's (1024 octets a text, 32 terms, 1024 nodes), and a card with no surname or no given
// name sorts after those that have it.

func (f *fakeCore) primaryAccounts() map[string]string {
	m := map[string]string{capMail: "A1", capQuota: "A1"}
	if f.Books != nil {
		m[capContacts] = "A1"
	}
	if f.Calendars != nil {
		m[capCalendars] = "A1"
	}
	if f.Vacation != nil {
		m[capVacation] = "A1"
	}
	return m
}

func (f *fakeCore) contactMethod(name string, args map[string]any) (any, bool) {
	switch name {
	case "AddressBook/get":
		if f.Books == nil {
			return nil, false
		}
		list := f.Books
		if args["ids"] != nil {
			list = byIDs(f.Books, strs(args["ids"]))
		}
		return map[string]any{"accountId": args["accountId"], "state": f.stateOf("AddressBook"), "list": pickProps(list, strs(args["properties"])), "notFound": []string{}}, true
	case "AddressBook/set":
		if f.Books == nil {
			return nil, false
		}
		if args["create"] != nil || args["destroy"] != nil {
			return f.bookSet(args), true
		}
		return f.shareSet("AddressBook", f.Books, args), true
	case "ContactCard/get":
		if f.Books == nil {
			return nil, false
		}
		list := f.Cards
		if args["ids"] != nil {
			list = byIDs(f.Cards, strs(args["ids"])) // in the order of the ids asked, as the core gives them
		}
		if args["ids"] == nil && len(list) > f.maxGet() {
			return map[string]any{"type": "requestTooLarge"}, false
		}
		return map[string]any{"accountId": args["accountId"], "state": "s", "list": pickProps(list, strs(args["properties"])), "notFound": []string{}}, true
	case "ContactCard/parse":
		if f.Books == nil || !f.VCard {
			return nil, false
		}
		return f.cardParse(args), true
	case "ContactCard/export":
		if f.Books == nil || !f.VCard {
			return nil, false
		}
		return f.cardExport(args), true
	case "ContactCard/set":
		if f.Books == nil {
			return nil, false
		}
		return f.cardSet(args), true
	case "Principal/query":
		return f.principalQuery(args), true
	case "ContactCard/query":
		if f.Books == nil {
			return nil, false
		}
		return f.cardQuery(args), true
	}
	return nil, false
}

// pickProps keeps the properties asked of each object (id always), all when none is asked.
func pickProps(list []map[string]any, props []string) []map[string]any {
	out := []map[string]any{}
	for _, o := range list {
		if len(props) == 0 {
			out = append(out, o)
			continue
		}
		p := map[string]any{"id": o["id"]}
		for _, k := range props {
			if v, ok := o[k]; ok {
				p[k] = v
			}
		}
		out = append(out, p)
	}
	return out
}

// fold is the core's: case and marks gone, white space one space.
func contactFold(s string) string {
	s = strings.ToLower(norm.NFKD.String(strings.ToLower(s)))
	s = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

func jobj(v any) map[string]any { m, _ := v.(map[string]any); return m }

func jstr(v any) string { s, _ := v.(string); return s }

// cardTexts are the texts of a field of a card, as the core's textFields has them.
func cardTexts(c map[string]any, field string) []string {
	var out []string
	vals := func(property string, props ...string) {
		for _, o := range jobj(c[property]) {
			for _, p := range props {
				if s := jstr(jobj(o)[p]); s != "" {
					out = append(out, s)
				}
			}
		}
	}
	name := func(kind string) {
		n := jobj(c["name"])
		if s := jstr(n["full"]); kind == "" && s != "" {
			out = append(out, s)
		}
		comps, _ := n["components"].([]any)
		for _, x := range comps {
			comp := jobj(x)
			if s := jstr(comp["value"]); s != "" && (kind == "" || jstr(comp["kind"]) == kind) {
				out = append(out, s)
			}
		}
	}
	switch field {
	case "name":
		name("")
	case "email":
		vals("emails", "address", "label")
	case "phone":
		vals("phones", "number", "label")
	case "organization":
		vals("organizations", "name")
	case "nickname":
		vals("nicknames", "name")
	case "note":
		vals("notes", "note")
	case "text":
		vals("titles", "name")
		for _, f := range []string{"name", "nickname", "organization", "email", "phone", "note"} {
			out = append(out, cardTexts(c, f)...)
		}
	}
	return out
}

// matches says whether the card is taken by a filter (a condition, or an operator over conditions).
func cardMatches(c map[string]any, filter map[string]any) bool {
	if op := jstr(filter["operator"]); op != "" {
		conds, _ := filter["conditions"].([]any)
		switch op {
		case "AND":
			for _, x := range conds {
				if !cardMatches(c, jobj(x)) {
					return false
				}
			}
			return true
		case "OR":
			for _, x := range conds {
				if cardMatches(c, jobj(x)) {
					return true
				}
			}
			return false
		default: // NOT
			for _, x := range conds {
				if cardMatches(c, jobj(x)) {
					return false
				}
			}
			return true
		}
	}
	for k, v := range filter {
		s := jstr(v)
		switch k {
		case "inAddressBook":
			if jobj(c["addressBookIds"])[s] != true {
				return false
			}
		case "uid":
			if jstr(c["uid"]) != s {
				return false
			}
		case "kind":
			if jstr(c["kind"]) != s {
				return false
			}
		case "hasMember":
			if jobj(c["members"])[s] != true {
				return false
			}
		default:
			texts := cardTexts(c, k)
			for _, t := range strings.Fields(contactFold(s)) {
				found := false
				for _, x := range texts {
					found = found || strings.Contains(contactFold(x), t)
				}
				if !found {
					return false
				}
			}
		}
	}
	return true
}

// cardSortKey is what a sort compares of a card: its surname or its given name, and whether it has one.
func cardSortKey(c map[string]any, property string) (string, bool) {
	kind := strings.TrimPrefix(property, "name/")
	t := cardTexts2(c, kind)
	if len(t) == 0 {
		return "", false
	}
	return contactFold(t[0]), true
}

func cardTexts2(c map[string]any, kind string) []string {
	var out []string
	comps, _ := jobj(c["name"])["components"].([]any)
	for _, x := range comps {
		comp := jobj(x)
		if jstr(comp["kind"]) == kind && jstr(comp["value"]) != "" {
			out = append(out, jstr(comp["value"]))
		}
	}
	return out
}

// cardQuery plays ContactCard/query: the filter, then the sort (a card without the property after the others), the order of
// the cards for what does not tell them apart, then the window.
func (f *fakeCore) cardQuery(args map[string]any) map[string]any {
	filter := jobj(args["filter"])
	var ids []string
	var taken []map[string]any
	for _, c := range f.Cards {
		if filter == nil || cardMatches(c, filter) {
			taken = append(taken, c)
		}
	}
	sorts, _ := args["sort"].([]any)
	slices.SortStableFunc(taken, func(a, b map[string]any) int {
		for _, s := range sorts {
			p := jstr(jobj(s)["property"])
			ka, oka := cardSortKey(a, p)
			kb, okb := cardSortKey(b, p)
			switch {
			case oka != okb:
				if oka {
					return -1
				}
				return 1
			case ka != kb:
				return strings.Compare(ka, kb)
			}
		}
		return 0
	})
	for _, c := range taken {
		ids = append(ids, c["id"].(string))
	}
	pos, _ := args["position"].(float64)
	start := min(int(pos), len(ids))
	end := len(ids)
	if lim, ok := args["limit"].(float64); ok {
		if f.QueryCap > 0 && int(lim) > f.QueryCap {
			lim = float64(f.QueryCap) // the core caps a page, and says it in limit
		}
		if start+int(lim) < end {
			end = start + int(lim)
		}
	}
	return map[string]any{"accountId": args["accountId"], "queryState": "s", "canCalculateChanges": false, "position": start,
		"ids": append([]string{}, ids[start:end]...), "total": len(ids)}
}

// principalList is the directory the fake serves.
func (f *fakeCore) principalList() []map[string]any {
	list := []map[string]any{{"id": "P-A", "name": "Alice A", "email": "a@example.org", "type": "individual", "accounts": map[string]any{"A1": map[string]any{}}}}
	ids := make([]string, 0, len(f.Shared))
	for id := range f.Shared {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		sh := f.Shared[id]
		caps := map[string]any{capMail: map[string]any{}}
		if sh.Calendars != nil {
			caps[capCalendars] = map[string]any{}
		}
		list = append(list, map[string]any{"id": "P-" + id, "name": sh.Name, "email": sh.Name, "type": "individual",
			"accounts": map[string]any{id: map[string]any{"name": sh.Name, "accountCapabilities": caps}}})
	}
	return append(list, f.Principals...)
}

// filterNodes counts the operators and conditions of a filter: the core's holds 1024 (maxFilterNodes).
func filterNodes(f map[string]any) int {
	n := 1
	conds, _ := f["conditions"].([]any)
	for _, x := range conds {
		n += filterNodes(jobj(x))
	}
	return n
}

// principalMax is what Principal/query gives in one call (zcs-ng-core, gal.MaxLimit), and says in « limit » when it cut the request.
const principalMax = 100

// principalQuery plays Principal/query (RFC 9670, 2.5): text, name, email and type filter by substring (case folded, not marks),
// the order is the name's.
func (f *fakeCore) principalQuery(args map[string]any) map[string]any {
	filter := jobj(args["filter"])
	var taken []map[string]any
	for _, p := range f.principalList() {
		ok := true
		for k, v := range filter {
			s := plainFold(jstr(v))
			switch k {
			case "type":
				ok = ok && jstr(p["type"]) == jstr(v)
			case "text":
				ok = ok && (strings.Contains(plainFold(jstr(p["name"])), s) || strings.Contains(plainFold(jstr(p["email"])), s) || strings.Contains(plainFold(jstr(p["description"])), s))
			case "name", "email":
				ok = ok && strings.Contains(plainFold(jstr(p[k])), s)
			}
		}
		if ok {
			taken = append(taken, p)
		}
	}
	slices.SortStableFunc(taken, func(a, b map[string]any) int {
		return strings.Compare(plainFold(jstr(a["name"])), plainFold(jstr(b["name"])))
	})
	var ids []string
	for _, p := range taken {
		ids = append(ids, p["id"].(string))
	}
	pos, _ := args["position"].(float64)
	start := min(int(pos), len(ids))
	limit := principalMax
	clamped := true
	if lim, ok := args["limit"].(float64); ok && int(lim) <= principalMax {
		limit, clamped = int(lim), false
	}
	end := min(start+limit, len(ids))
	out := map[string]any{"accountId": args["accountId"], "queryState": "s", "canCalculateChanges": false, "position": start,
		"ids": append([]string{}, ids[start:end]...), "total": len(ids)}
	if clamped {
		out["limit"] = principalMax // the core says it gave less than it was asked
	}
	return out
}

// fold2 is the case folded, as the principals' search has it (it keeps the marks).
func plainFold(s string) string { return strings.ToLower(s) }

// byIDs are the objects of the ids given, in the order of the ids.
func byIDs(all []map[string]any, ids []string) []map[string]any {
	var out []map[string]any
	for _, id := range ids {
		for _, o := range all {
			if o["id"] == id {
				out = append(out, o)
				break
			}
		}
	}
	return out
}

// maxVCardSize is what the core keeps of a card: the vCard written from it is 128 KiB at most (contacts.MaxVCardSize); the fake
// counts the JSON of the card, which is the larger of the two for what the tests write.
const maxVCardSize = 128 << 10

// checkCard is the core's CheckCard (zcs-ng-core, contacts/jscontact.go): the properties that are not what they say, in order.
func checkCard(card map[string]any) []string {
	var bad []string
	for k, v := range card {
		if !checkProperty(k, v) {
			bad = append(bad, k)
		}
	}
	for _, k := range []string{"@type", "version", "uid"} {
		if _, ok := card[k]; !ok {
			bad = append(bad, k)
		}
	}
	slices.Sort(bad)
	return bad
}

func checkProperty(k string, v any) bool {
	if v == nil {
		return false // no property of a Card is null; one removed is absent
	}
	s, isString := v.(string)
	switch k {
	case "@type":
		return s == "Card"
	case "version":
		return s == "1.0"
	case "uid":
		return isString && s != "" && len(s) <= 1024
	case "kind", "language", "prodId":
		return isString
	case "name", "speakToAs":
		return jobj(v) != nil
	case "members", "keywords":
		m := jobj(v)
		if m == nil {
			return false
		}
		for _, b := range m {
			if b != true {
				return false
			}
		}
		return true
	case "nicknames", "organizations", "titles", "emails", "onlineServices", "phones", "preferredLanguages", "calendars", "schedulingAddresses",
		"addresses", "cryptoKeys", "directories", "links", "media", "anniversaries", "notes", "personalInfo", "relatedTo", "localizations":
		m := jobj(v)
		if m == nil {
			return false
		}
		for _, e := range m {
			o := jobj(e)
			if o == nil {
				return false
			}
			if _, blob := o["blobId"]; blob && k == "media" {
				return false // a media whose content is a blob is not taken yet
			}
		}
		return true
	case "vCardProps":
		_, ok := v.([]any)
		return ok
	}
	return true
}

func deepCopy(m map[string]any) map[string]any {
	b, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

func setRefused(typ, description string, props ...string) map[string]any {
	r := map[string]any{"type": typ, "description": description}
	if len(props) > 0 {
		r["properties"] = props
	}
	return r
}

// cardSet plays ContactCard/set (RFC 8620, 5.3; zcs-ng-core, jmapcontacts/card.go): a card is created in one address book at least
// that exists, with a uid the server gives; it is changed by a patch, whose pointers go through objects that are there, are at most 64
// parts, and are not the prefix of one another; its uid, its @type and its version do not change; what it becomes is checked whole;
// it is at most 128 KiB.
func (f *fakeCore) cardSet(args map[string]any) map[string]any {
	created, notCreated := map[string]any{}, map[string]any{}
	updated, notUpdated := map[string]any{}, map[string]any{}
	destroyed, notDestroyed := []string{}, map[string]any{}
	bookIDs := func(v any) ([]string, bool) {
		m := jobj(v)
		var ids []string
		for k, b := range m {
			if b != true || !slices.ContainsFunc(f.Books, func(bk map[string]any) bool { return bk["id"] == k }) {
				return nil, false
			}
			ids = append(ids, k)
		}
		return ids, len(ids) > 0
	}
	for cid, v := range jobj(args["create"]) {
		o := deepCopy(jobj(v))
		for k, x := range o {
			if x == nil {
				delete(o, k)
			}
		}
		if _, ok := o["id"]; ok {
			notCreated[cid] = setRefused("invalidProperties", "the server sets a ContactCard's id", "id")
			continue
		}
		if _, ok := bookIDs(o["addressBookIds"]); !ok {
			notCreated[cid] = setRefused("invalidProperties", "a card is in one address book at least, each named with true", "addressBookIds")
			continue
		}
		if _, ok := o["uid"]; !ok {
			o["uid"] = fmt.Sprintf("urn:uuid:00000000-0000-4000-8000-%012d", len(f.Cards)+1)
		}
		if bad := checkCard(o); len(bad) > 0 {
			notCreated[cid] = setRefused("invalidProperties", "", bad...)
			continue
		}
		if slices.ContainsFunc(f.Cards, func(c map[string]any) bool { return c["uid"] == o["uid"] }) {
			notCreated[cid] = setRefused("invalidProperties", cmpOr(f.DupWords, "another card of the account has this uid"), "uid")
			continue
		}
		if b, _ := json.Marshal(o); len(b) > maxVCardSize {
			notCreated[cid] = setRefused("tooLarge", "the vCard written from a card is 131072 octets at most")
			continue
		}
		id := fmt.Sprintf("n%d", len(f.Cards)+1)
		o["id"] = id
		f.Cards = append(f.Cards, o)
		created[cid] = map[string]any{"id": id}
	}
	for id, v := range jobj(args["update"]) {
		i := slices.IndexFunc(f.Cards, func(c map[string]any) bool { return c["id"] == id })
		if i < 0 {
			notUpdated[id] = setRefused("notFound", "")
			continue
		}
		card := deepCopy(f.Cards[i])
		patch := jobj(v)
		f.Patches = append(f.Patches, patch)
		keys := make([]string, 0, len(patch))
		for k := range patch {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if se := checkPointers(keys, patch); se != nil {
			notUpdated[id] = se
			continue
		}
		var refused map[string]any
		for _, k := range keys {
			if refused = patchCard(card, k, patch[k]); refused != nil {
				break
			}
		}
		if refused != nil {
			notUpdated[id] = refused
			continue
		}
		if card["uid"] != f.Cards[i]["uid"] {
			notUpdated[id] = setRefused("invalidProperties", "a card's uid does not change", "uid")
			continue
		}
		if _, ok := bookIDs(card["addressBookIds"]); !ok {
			notUpdated[id] = setRefused("invalidProperties", "a card is in one address book at least, each named with true", "addressBookIds")
			continue
		}
		if bad := checkCard(card); len(bad) > 0 {
			notUpdated[id] = setRefused("invalidProperties", "", bad...)
			continue
		}
		if b, _ := json.Marshal(card); len(b) > maxVCardSize {
			notUpdated[id] = setRefused("tooLarge", "the vCard written from a card is 131072 octets at most")
			continue
		}
		f.Cards[i] = card
		updated[id] = nil
	}
	for _, id := range strs(args["destroy"]) {
		i := slices.IndexFunc(f.Cards, func(c map[string]any) bool { return c["id"] == id })
		if i < 0 {
			notDestroyed[id] = setRefused("notFound", "")
			continue
		}
		f.Cards = slices.Delete(f.Cards, i, i+1)
		destroyed = append(destroyed, id)
	}
	return map[string]any{"accountId": args["accountId"], "oldState": "s", "newState": "s", "created": created, "notCreated": notCreated,
		"updated": updated, "notUpdated": notUpdated, "destroyed": destroyed, "notDestroyed": notDestroyed}
}

// checkPointers refuses a patch that has a pointer of more than 64 parts, or one that is the prefix of another (RFC 8620, 5.3).
func checkPointers(keys []string, patch map[string]any) map[string]any {
	for _, k := range keys {
		if strings.Count(k, "/") >= 64 {
			return setRefused("invalidPatch", "a pointer of more than 64 parts")
		}
		for i := range len(k) {
			if k[i] != '/' {
				continue
			}
			if _, ok := patch[k[:i]]; ok {
				return setRefused("invalidPatch", "a pointer is the prefix of another: "+k[:i])
			}
		}
	}
	return nil
}

var pointerUnescape = strings.NewReplacer("~1", "/", "~0", "~")

// patchCard applies one pointer: each part before the last names an object that is there; the last is set to the value, or removed by null.
// addressBookIds is set whole, or one address book at a time.
func patchCard(card map[string]any, pointer string, v any) map[string]any {
	if ref, ok := strings.CutPrefix(pointer, "addressBookIds/"); ok {
		ids := jobj(card["addressBookIds"])
		if ids == nil || (v != true && v != nil) {
			return setRefused("invalidProperties", "an address book named with true, or taken out with null", "addressBookIds")
		}
		if v == nil {
			delete(ids, ref)
		} else {
			ids[ref] = true
		}
		return nil
	}
	if pointer == "id" {
		return setRefused("invalidProperties", "the server sets a ContactCard's id", "id")
	}
	parts := strings.Split(pointer, "/")
	for i, p := range parts {
		if p == "" {
			return setRefused("invalidPatch", "an empty part of a pointer: "+pointer)
		}
		parts[i] = pointerUnescape.Replace(p)
	}
	at := card
	for _, p := range parts[:len(parts)-1] {
		next, ok := at[p].(map[string]any)
		if !ok {
			return setRefused("invalidPatch", "no object at a part of a pointer: "+pointer)
		}
		at = next
	}
	if v == nil {
		delete(at, parts[len(parts)-1])
		return nil
	}
	at[parts[len(parts)-1]] = v
	return nil
}

// bookSet plays AddressBook/set for a creation (a name is wanted, the book is the account's own, not the default) and a destruction (a
// book that takes the addresses the account writes to is forgotten by the preferences, as the core does).
func (f *fakeCore) bookSet(args map[string]any) map[string]any {
	created, notCreated, destroyed, notDestroyed := map[string]any{}, map[string]any{}, []string{}, map[string]any{}
	for cid, v := range jobj(args["create"]) {
		name := jstr(jobj(v)["name"])
		if strings.TrimSpace(name) == "" {
			notCreated[cid] = setRefused("invalidProperties", "", "name")
			continue
		}
		f.BooksMade++
		id := fmt.Sprintf("bk-new%d", f.BooksMade)
		b := newBook(id, name, false)
		f.Books = append(f.Books, b)
		f.cids[cid] = id
		created[cid] = map[string]any{"id": id}
	}
	for _, id := range strs(args["destroy"]) {
		i := slices.IndexFunc(f.Books, func(b map[string]any) bool { return b["id"] == id })
		switch {
		case i < 0:
			notDestroyed[id] = setRefused("notFound", "")
		case f.Books[i]["isDefault"] == true:
			notDestroyed[id] = setRefused("forbidden", "")
		default:
			f.Books = slices.Delete(f.Books, i, i+1)
			destroyed = append(destroyed, id)
			if f.Prefs != nil && f.Prefs["emailedAddressBookId"] == id {
				f.Prefs["emailedAddressBookId"] = nil
			}
		}
	}
	return map[string]any{"accountId": args["accountId"], "oldState": "s", "newState": "s1", "created": created, "notCreated": notCreated,
		"destroyed": destroyed, "notDestroyed": notDestroyed}
}
