// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The contacts of the core are RFC 9610's (JSContact cards, RFC 9553): the front reads them here and shows them as the
// record of Classic (mail.Contact). What the core does not offer, the front does not invent: no trash (a destroyed card
// is destroyed, and says so before), no « emitted contacts » book before the front writes them, no photo but the one
// the card carries as a data: address.
const capContacts = "urn:ietf:params:jmap:contacts"

// contactsAccount is the account that holds the token's contacts: the session's primary one for them, else its mail's.
func (j *jmapSession) contactsAccount() string {
	if a := j.PrimaryAccounts[capContacts]; a != "" {
		return a
	}
	return j.mailAccount()
}

// contactAccounts are the accounts the contacts are read from: the token's own first, then those of the session that
// share contacts with it, by name.
func (j *jmapSession) contactAccounts() []string {
	out := []string{j.contactsAccount()}
	var others []string
	for id, a := range j.Accounts {
		if id == j.contactsAccount() || id == j.mailAccount() || a.IsPersonal {
			continue
		}
		if _, ok := a.Capabilities[capContacts]; ok {
			others = append(others, id)
		}
	}
	slices.SortFunc(others, func(a, b string) int {
		if c := strings.Compare(mail.Fold(j.Accounts[a].Name), mail.Fold(j.Accounts[b].Name)); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	return append(out, others...)
}

// contactsOffered says whether the core gives contacts to the token's account.
func (j *jmapSession) contactsOffered() bool {
	_, ok := j.Capabilities[capContacts]
	if !ok {
		return false
	}
	if acct, known := j.Accounts[j.contactsAccount()]; known && acct.Capabilities != nil {
		_, ok = acct.Capabilities[capContacts]
	}
	return ok
}

// contactAccountOf is the account a front identifier says: the token's own, or one of those that share contacts.
func (j *jmapSession) contactAccountOf(front string) (acct, raw string, err error) {
	a, raw := splitID(front)
	if a == "" {
		return j.contactsAccount(), raw, nil
	}
	if !slices.Contains(j.contactAccounts(), a) {
		return "", "", mail.ErrNotFound
	}
	return a, raw, nil
}

// coreBook is an AddressBook of the core (RFC 9610, 2).
type coreBook struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	IsDefault    bool            `json:"isDefault"`
	IsSubscribed bool            `json:"isSubscribed"`
	SortOrder    int             `json:"sortOrder"`
	MyRights     map[string]bool `json:"myRights"`
	acct         string          // the account that holds it
	emailed      bool            // the book the account's preferences name for the addresses it writes to
}

// frontID is the identifier the front gives the book: « 7 », the one its pages know, for the account's own default
// book, whatever the core numbers it; « 13 », Classic's emitted contacts, for the own one the account's preferences name for the
// addresses it writes to (the default book, if they name it, stays « 7 »); the core's own for the others, with the account when it
// is a shared one.
func (b coreBook) frontID(own bool) string {
	switch {
	case own && b.IsDefault:
		return mail.AddressBookContacts
	case own && b.emailed:
		return mail.AddressBookEmailed
	case own:
		return b.ID
	}
	return joinID(b.acct, b.ID)
}

// bookRights are the letters the front keeps of what the account may do in a book: read, write (put, change, delete a
// card) and share.
func bookRights(r map[string]bool) string {
	var s string
	if r["mayRead"] {
		s += "r"
	}
	if r["mayWrite"] {
		s += "wid"
	}
	if r["mayShare"] {
		s += "x"
	}
	return s
}

var bookProperties = []string{"id", "name", "isDefault", "isSubscribed", "sortOrder", "myRights"}

// books reads the address books of the accounts the contacts are read from, the token's own first.
func (s *Store) books(ctx context.Context) (*jmapSession, []coreBook, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, nil, err
	}
	if !j.contactsOffered() {
		return nil, nil, mail.ErrNotOffered
	}
	accounts := j.contactAccounts()
	var calls []invocation
	for i, a := range accounts {
		calls = append(calls, call("AddressBook/get", map[string]any{"accountId": a, "properties": bookProperties}, "b"+strconv.Itoa(i)))
	}
	// The preferences say which book takes the addresses the account writes to, in the same request.
	using, prefs := []string{capCore, capContacts}, false
	if _, ok := j.Capabilities[capPreferences]; ok {
		using, prefs = append(using, capPreferences), true
		calls = append(calls, call("Preferences/get", map[string]any{"accountId": j.mailAccount(), "ids": []string{"singleton"},
			"properties": []string{"emailedAddressBookId"}}, "pe"))
	}
	rs, err := s.apiAll(ctx, using, calls...)
	if err != nil {
		return nil, nil, err
	}
	emailed := ""
	if prefs {
		var got struct {
			List []struct {
				Book *string `json:"emailedAddressBookId"`
			} `json:"list"`
		}
		if decode(rs[len(accounts)], "Preferences/get", &got) == nil && len(got.List) == 1 && got.List[0].Book != nil {
			emailed = *got.List[0].Book
		}
	}
	var out []coreBook
	for i, a := range accounts {
		var got struct {
			List []coreBook `json:"list"`
		}
		if err := decode(rs[i], "AddressBook/get", &got); err != nil {
			if i > 0 {
				continue // a share that went away: the others are still read
			}
			return nil, nil, err
		}
		for _, b := range got.List {
			b.acct = a
			b.emailed = i == 0 && emailed != "" && b.ID == emailed
			out = append(out, b)
		}
	}
	rank := map[string]int{}
	for i, a := range accounts {
		rank[a] = i
	}
	slices.SortStableFunc(out, func(a, b coreBook) int {
		switch {
		case a.acct != b.acct:
			return rank[a.acct] - rank[b.acct]
		case a.IsDefault != b.IsDefault:
			if a.IsDefault {
				return -1
			}
			return 1
		}
		return a.SortOrder - b.SortOrder
	})
	return j, out, nil
}

// AddressBooks lists the address books: the account's, those shared with it, and the directory when the core has one. The
// account's default is « 7 », as everywhere in the front.
func (s *Store) AddressBooks(ctx context.Context) ([]mail.Folder, error) {
	j, books, err := s.books(ctx)
	if err != nil {
		return nil, err
	}
	l := i18n.From(ctx)
	var out []mail.Folder
	for _, b := range books {
		own := b.acct == j.contactsAccount()
		f := mail.Folder{ID: b.frontID(own), Name: b.Name, Icon: "user", View: "contact", CanShare: own}
		if own && b.IsDefault {
			f.Name = l.T("Contacts")
		}
		if f.ID == mail.AddressBookEmailed {
			f.Icon = "sent" // as Classic and the other sources draw it
		}
		if !own {
			f.Share, f.Owner, f.Rights = true, j.Accounts[b.acct].Name, bookRights(b.MyRights)
			f.Link = true
		}
		out = append(out, f)
	}
	if _, ok := j.Capabilities[capPrincipals]; ok {
		out = append(out, mail.Folder{ID: mail.AddressBookDirectory, Name: l.T("Directory"), Icon: "search", View: "contact"})
	}
	return out, nil
}

// bookOf is the core's book and account a front identifier says; ErrNotFound for one the core does not hold (the trash of Classic
// is not there, and the emitted contacts only when the preferences name no book for them).
func (s *Store) bookOf(ctx context.Context, front string) (*jmapSession, coreBook, error) {
	j, books, err := s.books(ctx)
	if err != nil {
		return nil, coreBook{}, err
	}
	for _, b := range books {
		if b.frontID(b.acct == j.contactsAccount()) == front {
			return j, b, nil
		}
	}
	return nil, coreBook{}, mail.ErrNotFound
}

// listProperties are what a list of contacts reads of a card: its names, its first address, its company.
var listProperties = []string{"id", "uid", "kind", "name", "emails", "organizations", "titles", "addressBookIds"}

// maxQueryText is what the core takes of one text of a filter (1024 octets).
const maxQueryText = 1024

// queryText is a text the user typed, as the core's filter takes it: no longer than 1024 octets, cut at a character.
func queryText(q string) string {
	q = strings.TrimSpace(q)
	for len(q) > maxQueryText {
		_, n := utf8.DecodeLastRuneInString(q)
		q = q[:len(q)-n]
	}
	return q
}

// coreCard is a ContactCard of the core (RFC 9610, 3), a Card of JSContact (RFC 9553) with its id and its books.
type coreCard map[string]any

func (c coreCard) str(k string) string { s, _ := c[k].(string); return s }

func (c coreCard) obj(k string) map[string]any { m, _ := c[k].(map[string]any); return m }

// ListContacts reads an address book in the order of its names (surname, then given name: a card without them comes
// last, as the core sorts), q filtering it; offset and limit make the page, limit at most what the core gives in one get.
func (s *Store) ListContacts(ctx context.Context, addressBook, q string, offset, limit int) ([]mail.Contact, error) {
	if addressBook == mail.AddressBookDirectory {
		return s.listDirectory(ctx, q, offset, limit)
	}
	j, book, err := s.bookOf(ctx, addressBook)
	if err != nil {
		return nil, err
	}
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 || limit > j.maxGet() {
		limit = j.maxGet()
	}
	filter := map[string]any{"inAddressBook": book.ID}
	if t := queryText(q); t != "" {
		filter = map[string]any{"operator": "AND", "conditions": []any{filter, map[string]any{"text": t}}}
	}
	_, rs, err := s.api(ctx, []string{capCore, capContacts},
		call("ContactCard/query", map[string]any{"accountId": book.acct, "filter": filter, "position": offset, "limit": limit,
			"sort": []any{map[string]any{"property": "name/surname"}, map[string]any{"property": "name/given"}}}, "q"),
		call("ContactCard/get", map[string]any{"accountId": book.acct, "properties": listProperties,
			"#ids": map[string]any{"resultOf": "q", "name": "ContactCard/query", "path": "/ids"}}, "g"))
	if err != nil {
		return nil, err
	}
	cards, err := cardsOf(rs[1])
	if err != nil {
		return nil, err
	}
	own := book.acct == j.contactsAccount()
	out := make([]mail.Contact, 0, len(cards))
	for _, c := range cards {
		out = append(out, contactOf(c, book.acct, addressBook, own))
	}
	return out, nil
}

// cardsOf reads the cards of a ContactCard/get answer.
func cardsOf(r response) ([]coreCard, error) {
	var got struct {
		List []coreCard `json:"list"`
	}
	if err := decode(r, "ContactCard/get", &got); err != nil {
		return nil, err
	}
	return got.List, nil
}

// Contact reads a whole record. addressBook says the directory; for a card, the identifier does: « account:id » for a card of
// a share.
func (s *Store) Contact(ctx context.Context, addressBook, id string) (*mail.Contact, error) {
	if addressBook == mail.AddressBookDirectory {
		return s.directoryContact(ctx, id)
	}
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, err
	}
	if !j.contactsOffered() {
		return nil, mail.ErrNotOffered
	}
	acct, raw, err := j.contactAccountOf(id)
	if err != nil {
		return nil, err
	}
	_, rs, err := s.api(ctx, []string{capCore, capContacts}, call("ContactCard/get", map[string]any{"accountId": acct, "ids": []string{raw}}, "g"))
	if err != nil {
		return nil, err
	}
	cards, err := cardsOf(rs[0])
	if err != nil {
		return nil, err
	}
	if len(cards) == 0 {
		return nil, mail.ErrNotFound
	}
	c := contactOf(cards[0], acct, addressBook, acct == j.contactsAccount())
	if book := s.bookIDs(ctx, j, acct, cards[0]); book != "" {
		c.AddressBookID = book
	}
	c.Members = s.membersOf(ctx, acct, cards[0])
	return &c, nil
}

// bookIDs is the front's identifier of the first book of a card.
func (s *Store) bookIDs(ctx context.Context, j *jmapSession, acct string, c coreCard) string {
	_, books, err := s.books(ctx)
	if err != nil {
		return ""
	}
	own := acct == j.contactsAccount()
	for _, b := range books {
		if b.acct == acct && c.obj("addressBookIds")[b.ID] == true {
			return b.frontID(own)
		}
	}
	return ""
}

// ContactByAddress finds whose an address is: a card of the account's address books, else the directory. The core's search
// by address is a text one, over the labels as well, and finds longer addresses (« a@x.org » within « aa@x.org »): what it
// gives is read again for an address that is exactly this one. ErrNotFound: neither knows it.
func (s *Store) ContactByAddress(ctx context.Context, address string) (*mail.Contact, error) {
	address = strings.TrimSpace(address)
	if address == "" || len(address) > maxQueryText {
		return nil, mail.ErrNotFound
	}
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, err
	}
	if j.contactsOffered() {
		acct := j.contactsAccount()
		_, rs, err := s.api(ctx, []string{capCore, capContacts},
			call("ContactCard/query", map[string]any{"accountId": acct, "filter": map[string]any{"email": address}, "limit": j.maxGet(),
				"sort": []any{map[string]any{"property": "name/surname"}, map[string]any{"property": "name/given"}}}, "q"),
			call("ContactCard/get", map[string]any{"accountId": acct, "properties": []string{"id", "emails"},
				"#ids": map[string]any{"resultOf": "q", "name": "ContactCard/query", "path": "/ids"}}, "g"))
		if err != nil {
			return nil, err
		}
		cards, err := cardsOf(rs[1])
		if err != nil {
			return nil, err
		}
		// What the search found is read for its addresses only: the record that is exactly this one is then read whole, alone.
		for _, c := range cards {
			if slices.ContainsFunc(emailsOf(c), func(e string) bool { return strings.EqualFold(e, address) }) {
				return s.Contact(ctx, "", c.str("id"))
			}
		}
	}
	if _, ok := j.Capabilities[capPrincipals]; ok {
		if c, err := s.directoryContact(ctx, address); err == nil {
			return c, nil
		} else if !errors.Is(err, mail.ErrNotFound) {
			return nil, err
		}
	}
	return nil, mail.ErrNotFound
}

// maxMembers is how many members of a group are resolved to a record in all: past it the members are kept, shown by what the card
// says of them (their uid), with no address, so that no one takes the sending of a message to the group for reaching them.
const maxMembers = 2000

// memberFilter is how many uids a filter holds at once: the core's filter takes 1024 nodes, and the operator is one.
const memberFilter = 500

// membersOf are the members of a group: a member that is an address (mailto:, whatever its case) is one, and a member that is the
// uid of another card is that record, read by a filter on its uid, piece by piece; one the core does not find, or past maxMembers,
// is kept as it was written.
func (s *Store) membersOf(ctx context.Context, acct string, c coreCard) []mail.Member {
	var out []mail.Member
	for _, r := range s.memberRows(ctx, acct, c) {
		out = append(out, r.Member)
	}
	return out
}

// memberRow is a member of a group with the key it has in the card's members.
type memberRow struct {
	key string
	mail.Member
}

// memberRows are the members of membersOf with their keys.
func (s *Store) memberRows(ctx context.Context, acct string, c coreCard) []memberRow {
	if c.str("kind") != "group" {
		return nil
	}
	keys := mapKeys(c.obj("members"))
	var out []memberRow
	var uids []string
	for _, k := range keys {
		if len(k) >= len("mailto:") && strings.EqualFold(k[:len("mailto:")], "mailto:") {
			addr := k[len("mailto:"):]
			out = append(out, memberRow{k, mail.Member{Name: addr, Email: addr, Type: "I", Value: addr}})
			continue
		}
		uids = append(uids, k)
	}
	found := map[string]coreCard{}
	if j, _, err := s.jmapSession(ctx); err == nil {
		piece := min(memberFilter, j.maxGet())
		for i := 0; i < len(uids) && i < maxMembers; i += piece {
			var cond []any
			for _, u := range uids[i:min(i+piece, len(uids), maxMembers)] {
				cond = append(cond, map[string]any{"uid": u})
			}
			_, rs, err := s.api(ctx, []string{capCore, capContacts},
				call("ContactCard/query", map[string]any{"accountId": acct, "filter": map[string]any{"operator": "OR", "conditions": cond}}, "q"),
				call("ContactCard/get", map[string]any{"accountId": acct, "properties": []string{"id", "uid", "name", "emails"},
					"#ids": map[string]any{"resultOf": "q", "name": "ContactCard/query", "path": "/ids"}}, "g"))
			if err != nil {
				break
			}
			cards, err := cardsOf(rs[1])
			if err != nil {
				break
			}
			for _, m := range cards {
				found[m.str("uid")] = m
			}
		}
	}
	j, _, _ := s.jmapSession(ctx)
	own := j != nil && acct == j.contactsAccount()
	for _, u := range uids {
		m, ok := found[u]
		if !ok {
			out = append(out, memberRow{u, mail.Member{Name: u, Type: "C", Value: u}}) // kept: no address, the record is not there or not read
			continue
		}
		email := ""
		if e := emailsOf(m); len(e) > 0 {
			email = e[0]
		}
		id := m.str("id")
		if !own {
			id = joinID(acct, id)
		}
		out = append(out, memberRow{u, mail.Member{Name: nameLabel(m), Email: email, Type: "C", Value: id}})
	}
	return out
}

// contactOf is the record of a card. addressBook is the book it is read from, the front's identifier of it.
func contactOf(c coreCard, acct, addressBook string, own bool) mail.Contact {
	id := c.str("id")
	if !own {
		id = joinID(acct, id)
	}
	out := mail.Contact{ID: id, AddressBookID: addressBook, Group: c.str("kind") == "group"}
	name := c.obj("name")
	out.NameFull = strOf(name["full"])
	var given, given2, title, suffix, surname2 []string
	for _, k := range listOf(name["components"]) {
		comp, _ := k.(map[string]any)
		v := strOf(comp["value"])
		switch strOf(comp["kind"]) {
		case "given":
			given = append(given, v)
		case "given2":
			given2 = append(given2, v)
		case "surname":
			out.NameFamily = strings.TrimSpace(out.NameFamily + " " + v)
		case "surname2":
			surname2 = append(surname2, v)
		case "title":
			title = append(title, v)
		case "generation", "credential":
			suffix = append(suffix, v)
		}
	}
	out.FirstName, out.Middle, out.Prefix = strings.Join(given, " "), strings.Join(given2, " "), strings.Join(title, " ")
	out.Suffix, out.Maiden = strings.Join(suffix, " "), strings.Join(surname2, " ")
	if n := ordered(c.obj("nicknames")); len(n) > 0 {
		out.Nickname = strOf(n[0]["name"])
	}
	if o := ordered(c.obj("organizations")); len(o) > 0 {
		out.Company = strOf(o[0]["name"])
		if units, _ := o[0]["units"].([]any); len(units) > 0 {
			u, _ := units[0].(map[string]any)
			out.Service = strOf(u["name"])
		}
	}
	for _, t := range ordered(c.obj("titles")) {
		if k := strOf(t["kind"]); k == "" || k == "title" {
			out.Position = strOf(t["name"])
			break
		}
	}
	out.Emails = emailsOf(c)
	for _, p := range ordered(c.obj("phones")) {
		if ph, ok := phoneOf(p); ok {
			out.Phones = append(out.Phones, ph)
		}
	}
	for _, a := range ordered(c.obj("addresses")) {
		out.Addresses = append(out.Addresses, postalAddress(a))
	}
	for _, l := range ordered(c.obj("links")) {
		if site, ok := siteOf(l); ok {
			out.Sites = append(out.Sites, site)
		}
	}
	for _, d := range ordered(c.obj("anniversaries")) {
		if date, ok := dateOf(d); ok {
			out.Dates = append(out.Dates, date)
		}
	}
	var notes []string
	for _, n := range ordered(c.obj("notes")) {
		if t := strOf(n["note"]); t != "" {
			notes = append(notes, t)
		}
	}
	out.Notes = strings.Join(notes, "\n\n")
	for _, m := range ordered(c.obj("media")) {
		// The photo is the one the card carries, as a data: address: an address elsewhere is never fetched.
		if _, _, ok := dataURI(strOf(m["uri"])); ok && strOf(m["kind"]) == "photo" {
			out.Photo = "photo"
			break
		}
	}
	for _, k := range mapKeys(c.obj("keywords")) {
		out.Tags = append(out.Tags, mail.Tag{Name: k})
	}
	return out
}

// phoneOf is the phone of a JSContact one, as the record has it; not one without a number.
func phoneOf(p map[string]any) (mail.Phone, bool) {
	n := strOf(p["number"])
	return mail.Phone{Kind: phoneKind(p), Number: n}, n != ""
}

// siteOf is the site of a JSContact link; not one without an address.
func siteOf(l map[string]any) (mail.Site, bool) {
	u := strOf(l["uri"])
	return mail.Site{Kind: map[string]string{"work": "workURL", "private": "homeURL"}[contextOf(l)] + otherURL(contextOf(l)), URL: u}, u != ""
}

// dateOf is the date of a JSContact anniversary; not a death (Classic has no date for it: it is not an anniversary), nor one whose
// date the front cannot write.
func dateOf(d map[string]any) (mail.ContactDate, bool) {
	if strOf(d["kind"]) == "death" {
		return mail.ContactDate{}, false
	}
	date := partialDate(d["date"])
	return mail.ContactDate{Kind: map[bool]string{true: "birthday", false: "anniversary"}[strOf(d["kind"]) == "birth"], Date: date}, date != ""
}

func otherURL(context string) string {
	if context == "work" || context == "private" {
		return ""
	}
	return "otherURL"
}

func contextOf(o map[string]any) string {
	ctx, _ := o["contexts"].(map[string]any)
	switch {
	case ctx["work"] == true:
		return "work"
	case ctx["private"] == true:
		return "private"
	}
	return ""
}

func strOf(v any) string { s, _ := v.(string); return s }

// sortedKeys are the keys of a JSON object, in order: the core's objects have none of their own.
func mapKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func listOf(v any) []any {
	l, _ := v.([]any)
	return l
}

// entry is an object of a JSContact map with its key.
type entry struct {
	key string
	obj map[string]any
}

// orderedEntries are the objects of a JSContact map with their keys, those with a preference first (pref 1 before pref 2), then by
// key.
func orderedEntries(m map[string]any) []entry {
	type ranked struct {
		entry
		pref int
	}
	var es []ranked
	for k, v := range m {
		o, _ := v.(map[string]any)
		if o == nil {
			continue
		}
		pref := 1 << 20
		if p, ok := o["pref"].(float64); ok && p >= 1 {
			pref = int(p)
		}
		es = append(es, ranked{entry{k, o}, pref})
	}
	slices.SortFunc(es, func(a, b ranked) int {
		if a.pref != b.pref {
			return a.pref - b.pref
		}
		return strings.Compare(a.key, b.key)
	})
	out := make([]entry, len(es))
	for i, e := range es {
		out[i] = e.entry
	}
	return out
}

// ordered are the objects of a JSContact map, in the order of orderedEntries.
func ordered(m map[string]any) []map[string]any {
	es := orderedEntries(m)
	out := make([]map[string]any, len(es))
	for i, e := range es {
		out[i] = e.obj
	}
	return out
}

// emailsOf are the addresses of a card, the preferred first.
func emailsOf(c coreCard) []string {
	var out []string
	for _, e := range ordered(c.obj("emails")) {
		if a := strOf(e["address"]); a != "" {
			out = append(out, a)
		}
	}
	return out
}

// nameLabel is how a card is called when it is a member of a group.
func nameLabel(c coreCard) string {
	ct := contactOf(c, "", "", true)
	return ct.Label()
}

// phoneKind is the kind of Classic's twelve that a JSContact phone is (RFC 9553, 2.3.3: features and contexts). What the
// norm has no word for (a car phone, a callback, an assistant's) was written by the migration in the vCard's own TYPE, which the
// card keeps as vCardParams.type; the label is read last.
func phoneKind(p map[string]any) string {
	features, _ := p["features"].(map[string]any)
	// The words that say what the norm has none for: the vCard's TYPE, in tokens (« car,voice », « x-callback »), and the label as
	// a whole.
	words := map[string]bool{}
	if vp, _ := p["vCardParams"].(map[string]any); vp != nil {
		for _, t := range strings.FieldsFunc(strings.ToLower(fmt.Sprint(vp["type"])), func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
			words[strings.TrimPrefix(t, "x-")] = true
		}
	}
	if l := strings.ToLower(strings.TrimSpace(strOf(p["label"]))); l != "" {
		words[strings.TrimPrefix(l, "x-")] = true
	}
	context := contextOf(p)
	switch {
	case words["car"]:
		return "carPhone"
	case words["callback"]:
		return "callbackPhone"
	case words["assistant"]:
		return "assistantPhone"
	case features["main-number"] == true:
		return "companyPhone"
	case features["pager"] == true:
		return "pager"
	case features["fax"] == true:
		return map[string]string{"work": "workFax", "private": "homeFax"}[context] + map[bool]string{true: "otherFax"}[context == ""]
	case features["mobile"] == true || features["cell"] == true:
		return "mobilePhone"
	}
	return map[string]string{"work": "workPhone", "private": "homePhone"}[context] + map[bool]string{true: "otherPhone"}[context == ""]
}

// postalAddress is the address of a JSContact address (RFC 9553, 2.5.1): its street is its components that are neither a
// locality, a region, a post code nor a country, or its full text when it has no component.
func postalAddress(a map[string]any) mail.PostalAddress {
	out := mail.PostalAddress{Kind: map[string]string{"work": "work", "private": "home"}[contextOf(a)]}
	if out.Kind == "" {
		out.Kind = "other"
	}
	var street []string
	comps, _ := a["components"].([]any)
	for _, c := range comps {
		comp, _ := c.(map[string]any)
		v := strOf(comp["value"])
		switch strOf(comp["kind"]) {
		case "locality":
			out.City = v
		case "region":
			out.State = v
		case "postcode":
			out.PostalCode = v
		case "country":
			out.Country = v
		case "countryCode", "separator":
		default:
			street = append(street, v)
		}
	}
	out.Street = strings.Join(street, " ")
	if len(comps) == 0 {
		out.Street = strOf(a["full"])
	}
	return out
}

// partialDate writes a JSContact date (RFC 9553, 1.4.2) as the front does: YYYY-MM-DD, or --MM-DD without the year.
func partialDate(v any) string {
	d, _ := v.(map[string]any)
	// A Timestamp (RFC 9553, 1.4.3) is a day when read in UTC.
	if utc := strOf(d["utc"]); len(utc) >= len("2006-01-02") {
		if t, err := time.Parse("2006-01-02", utc[:10]); err == nil {
			return t.Format("2006-01-02")
		}
	}
	month, day := int(num(d["month"])), int(num(d["day"]))
	if month < 1 || day < 1 {
		return ""
	}
	if year := int(num(d["year"])); year >= 1 {
		return fmt.Sprintf("%04d-%02d-%02d", year, month, day)
	}
	return fmt.Sprintf("--%02d-%02d", month, day)
}

func num(v any) float64 { f, _ := v.(float64); return f }

// The directory is the principals of the core (RFC 9670): only their name, their address and their description. The
// identifier of a record of it is its address.
const directoryProperties = "name,email,description"

func (s *Store) listDirectory(ctx context.Context, q string, offset, limit int) ([]mail.Contact, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, err
	}
	if _, ok := j.Capabilities[capPrincipals]; !ok {
		return nil, mail.ErrNotFound
	}
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 || limit > j.maxGet() {
		limit = j.maxGet()
	}
	filter := map[string]any{"type": "individual"}
	if t := queryText(q); t != "" {
		filter["text"] = t
	}
	return s.principals(ctx, j, filter, offset, limit)
}

func (s *Store) directoryContact(ctx context.Context, address string) (*mail.Contact, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, err
	}
	if _, ok := j.Capabilities[capPrincipals]; !ok {
		return nil, mail.ErrNotFound
	}
	list, err := s.principals(ctx, j, map[string]any{"email": address}, 0, j.maxGet())
	if err != nil {
		return nil, err
	}
	for _, c := range list {
		if strings.EqualFold(c.Email(), address) {
			return &c, nil
		}
	}
	return nil, mail.ErrNotFound
}

// principalsPage is the most Principal/query gives in one call, whatever limit it is asked (zcs-ng-core gal.MaxLimit): a longer
// list is read in pieces.
const principalsPage = 100

// principals reads limit entries of the directory from offset, in pieces of principalsPage at most, until limit is reached or a piece
// comes short (the end). A record with no address is left out of the list but counted in the position: it is in the core's.
func (s *Store) principals(ctx context.Context, j *jmapSession, filter map[string]any, offset, limit int) ([]mail.Contact, error) {
	acct := j.mailAccount()
	var out []mail.Contact
	for position := offset; position < offset+limit; {
		want := min(offset+limit-position, principalsPage)
		_, rs, err := s.api(ctx, []string{capCore, capPrincipals},
			call("Principal/query", map[string]any{"accountId": acct, "filter": filter, "position": position, "limit": want,
				"sort": []any{map[string]any{"property": "name"}}}, "q"),
			call("Principal/get", map[string]any{"accountId": acct, "properties": strings.Split(directoryProperties, ","),
				"#ids": map[string]any{"resultOf": "q", "name": "Principal/query", "path": "/ids"}}, "g"))
		if err != nil {
			return nil, err
		}
		var asked struct {
			IDs   []string `json:"ids"`
			Limit *int     `json:"limit"`
		}
		if err := decode(rs[0], "Principal/query", &asked); err != nil {
			return nil, err
		}
		var got struct {
			List []struct {
				Name        string  `json:"name"`
				Email       *string `json:"email"`
				Description *string `json:"description"`
			} `json:"list"`
		}
		if err := decode(rs[1], "Principal/get", &got); err != nil {
			return nil, err
		}
		for _, p := range got.List {
			if p.Email == nil || *p.Email == "" {
				continue // a record of the directory is its address
			}
			c := mail.Contact{ID: *p.Email, AddressBookID: mail.AddressBookDirectory, NameFull: p.Name, Emails: []string{*p.Email}}
			if p.Description != nil {
				c.Notes = *p.Description
			}
			out = append(out, c)
		}
		// A piece shorter than what the core said it would give is the end; the core says its own limit when it cut ours.
		piece := want
		if asked.Limit != nil && *asked.Limit < piece {
			piece = max(*asked.Limit, 1)
		}
		if len(asked.IDs) < piece {
			break
		}
		position += len(asked.IDs)
	}
	return out, nil
}

// maxPhoto is what the front reads of a photo: the core keeps a card within 128 KiB (MaxVCardSize), the photo's text with it.
const maxPhoto = 128 << 10

// ContactPhoto reads the photo of a record: the one its card carries as a data: address, decoded. Another address is not
// fetched, and a card without one has none (ErrNotFound). The directory has no photo to give.
func (s *Store) ContactPhoto(ctx context.Context, id, part string) (*mail.AttachmentBlob, error) {
	if part == mail.PhotoDirectory {
		return nil, mail.ErrNotFound
	}
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, err
	}
	if !j.contactsOffered() {
		return nil, mail.ErrNotOffered
	}
	acct, raw, err := j.contactAccountOf(id)
	if err != nil {
		return nil, err
	}
	_, rs, err := s.api(ctx, []string{capCore, capContacts}, call("ContactCard/get", map[string]any{"accountId": acct, "ids": []string{raw}, "properties": []string{"media"}}, "g"))
	if err != nil {
		return nil, err
	}
	cards, err := cardsOf(rs[0])
	if err != nil {
		return nil, err
	}
	if len(cards) == 0 {
		return nil, mail.ErrNotFound
	}
	for _, m := range ordered(cards[0].obj("media")) {
		if strOf(m["kind"]) != "photo" {
			continue
		}
		if typ, body, ok := dataURI(strOf(m["uri"])); ok {
			return &mail.AttachmentBlob{Name: "photo", Type: typ, Body: io.NopCloser(bytes.NewReader(body))}, nil
		}
	}
	return nil, mail.ErrNotFound
}

// dataURI reads a data: address (RFC 2397) that holds an image in base64: its type and its content, within maxPhoto.
func dataURI(uri string) (typ string, body []byte, ok bool) {
	rest, found := strings.CutPrefix(uri, "data:")
	if !found || len(uri) > 2*maxPhoto {
		return "", nil, false
	}
	head, data, found := strings.Cut(rest, ",")
	typ, found64 := strings.CutSuffix(head, ";base64")
	if !found || !found64 || !strings.HasPrefix(typ, "image/") {
		return "", nil, false
	}
	body, err := base64.StdEncoding.DecodeString(data)
	if err != nil || len(body) == 0 || len(body) > maxPhoto {
		return "", nil, false
	}
	return typ, body, true
}
