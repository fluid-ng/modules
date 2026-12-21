// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// cardSetAnswer is what ContactCard/set says (RFC 8620, 5.3), for the parts the front asks.
type cardSetAnswer struct {
	Created map[string]struct {
		ID string `json:"id"`
	} `json:"created"`
	NotCreated   map[string]setRefusal `json:"notCreated"`
	NotUpdated   map[string]setRefusal `json:"notUpdated"`
	Destroyed    []string              `json:"destroyed"`
	NotDestroyed map[string]setRefusal `json:"notDestroyed"`
}

// cardRefusal is what the front says of a card the core refuses to write: a card that is too large says so in the words of the
// front's own bound (a card that has a photo and much text may pass the core's bound with a photo that passes the front's).
func cardRefusal(r setRefusal) error {
	if r.Type == "tooLarge" {
		return errCardTooLarge
	}
	return r.err()
}

// cardSet sends one ContactCard/set to an account.
func (s *Store) cardSet(ctx context.Context, acct string, args map[string]any) (cardSetAnswer, error) {
	args["accountId"] = acct
	var out cardSetAnswer
	_, rs, err := s.api(ctx, []string{capCore, capContacts}, call("ContactCard/set", args, "s"))
	if err != nil {
		return out, setError(err)
	}
	if err := decode(rs[0], "ContactCard/set", &out); err != nil {
		return out, setError(err)
	}
	return out, nil
}

// isStale says whether the core refused a write because the card changed since it was read.
func isStale(err error) bool {
	var me *MethodError
	return errors.As(err, &me) && me.Type == "stateMismatch"
}

// contactsSession is the session of a token whose account has contacts, else ErrNotOffered.
func (s *Store) contactsSession(ctx context.Context) (*jmapSession, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, err
	}
	if !j.contactsOffered() {
		return nil, mail.ErrNotOffered
	}
	return j, nil
}

// CreateContact adds a record to its address book (the account's default one when it names none) and gives its identifier. The core
// gives the card its uid.
func (s *Store) CreateContact(ctx context.Context, c mail.Contact) (string, error) {
	if len(c.Others) > 0 {
		return "", errNoCustom
	}
	j, book, err := s.bookOf(ctx, cmp.Or(c.AddressBookID, mail.AddressBookContacts))
	if err != nil {
		return "", err
	}
	p := cardPatchOf(coreCard{}, mail.Contact{}, c)
	if c.Group {
		if err := s.memberPatch(ctx, book.acct, p, c.Members); err != nil {
			return "", err
		}
	}
	card := p.done()
	card["@type"], card["version"] = "Card", "1.0"
	card["kind"] = map[bool]string{true: "group", false: "individual"}[c.Group]
	card["addressBookIds"] = map[string]any{book.ID: true}
	ans, err := s.cardSet(ctx, book.acct, map[string]any{"create": map[string]any{"c": card}})
	if err != nil {
		return "", err
	}
	if r, bad := ans.NotCreated["c"]; bad {
		return "", cardRefusal(r)
	}
	created, ok := ans.Created["c"]
	if !ok || created.ID == "" {
		return "", ErrBadAnswer
	}
	if book.acct == j.contactsAccount() {
		return created.ID, nil
	}
	return joinID(book.acct, created.ID), nil
}

// EditContact writes what the person changed of a record: what it read of the card is compared with what it is given, and only the
// difference is sent, as a patch: the rest of the card is not touched. If the card changed between the reading and the writing, the
// core refuses (ifInState) and the front reads it again, once.
func (s *Store) EditContact(ctx context.Context, c mail.Contact) error {
	if len(c.Others) > 0 {
		return errNoCustom
	}
	err := s.editOnce(ctx, c)
	if isStale(err) {
		err = s.editOnce(ctx, c)
	}
	return err
}

func (s *Store) editOnce(ctx context.Context, c mail.Contact) error {
	j, err := s.contactsSession(ctx)
	if err != nil {
		return err
	}
	acct, raw, err := j.contactAccountOf(c.ID)
	if err != nil {
		return err
	}
	_, rs, err := s.api(ctx, []string{capCore, capContacts}, call("ContactCard/get", map[string]any{"accountId": acct, "ids": []string{raw}}, "g"))
	if err != nil {
		return err
	}
	var got struct {
		State string     `json:"state"`
		List  []coreCard `json:"list"`
	}
	if err := decode(rs[0], "ContactCard/get", &got); err != nil {
		return err
	}
	if len(got.List) == 0 {
		return mail.ErrNotFound
	}
	old := got.List[0]
	was := contactOf(old, acct, "", acct == j.contactsAccount())
	c.Group = was.Group // a record stays what it is
	p := cardPatchOf(old, was, c)
	if was.Group {
		if err := s.memberPatch(ctx, acct, p, c.Members); err != nil {
			return err
		}
	}
	patch := p.done()
	if len(patch) == 0 {
		return nil
	}
	args := map[string]any{"update": map[string]any{raw: patch}}
	if got.State != "" {
		args["ifInState"] = got.State
	}
	ans, err := s.cardSet(ctx, acct, args)
	if err != nil {
		return err
	}
	if r, bad := ans.NotUpdated[raw]; bad {
		return cardRefusal(r)
	}
	return nil
}

// memberPatch writes the members of a group. A member the card has stays as it is written (an address as mailto:, case and all; a
// record by its uid, which a record that is not found keeps too): a member is the same if its address is, or the record it is, and a
// member without an address stays whatever the form says, as the form does not show it. What the person took away goes, what they
// added comes: an address as mailto:, a record by its uid, which is read from its identifier.
func (s *Store) memberPatch(ctx context.Context, acct string, p *cardPatch, members []mail.Member) error {
	rows := s.memberRows(ctx, acct, p.old)
	want := map[string]bool{}
	byEmail, byValue := map[string][]string{}, map[string]string{}
	for _, r := range rows {
		if r.Email == "" {
			want[r.key] = true
			continue
		}
		byEmail[strings.ToLower(r.Email)] = append(byEmail[strings.ToLower(r.Email)], r.key)
		if r.Type == "C" {
			byValue[r.Value] = r.key
		}
	}
	var resolve []string // identifiers of the records to add, to read their uid
	for _, m := range members {
		if m.Type == "C" {
			if k, ok := byValue[m.Value]; ok {
				want[k] = true
			} else if !slices.ContainsFunc(rows, func(r memberRow) bool { return r.Email == "" && r.Value == m.Value }) {
				resolve = append(resolve, m.Value)
			}
			continue
		}
		addr := cmp.Or(m.Email, m.Value)
		if addr == "" {
			continue
		}
		// Two members with one address (a mailto and a record, or two records) are two rows: each line of the form takes one.
		if ks := byEmail[strings.ToLower(addr)]; len(ks) > 0 {
			want[ks[0]] = true
			byEmail[strings.ToLower(addr)] = ks[1:]
		} else {
			want["mailto:"+addr] = true
		}
	}
	if len(resolve) > 0 {
		uids, err := s.uidsOf(ctx, acct, resolve)
		if err != nil {
			return err
		}
		for _, u := range uids {
			want[u] = true
		}
	}
	old := mapKeys(p.old.obj("members"))
	for _, k := range old {
		if !want[k] {
			p.drop("members", k)
		}
	}
	var added []string
	for k := range want {
		if !slices.Contains(old, k) {
			added = append(added, k)
		}
	}
	slices.Sort(added)
	for _, k := range added {
		if p.old.obj("members") != nil {
			p.put(true, "members", k)
			continue
		}
		if p.fresh["members"] == nil {
			p.fresh["members"] = map[string]any{}
		}
		p.fresh["members"][k] = true
	}
	return nil
}

// uidsOf reads the uid of records of an account, by their identifiers, in as many calls as the core's bound asks for. A record that
// is not there, or is of another account, is ErrNotFound.
func (s *Store) uidsOf(ctx context.Context, acct string, ids []string) ([]string, error) {
	j, err := s.contactsSession(ctx)
	if err != nil {
		return nil, err
	}
	var raws []string
	for _, id := range ids {
		a, raw, err := j.contactAccountOf(id)
		if err != nil || a != acct {
			return nil, mail.ErrNotFound // a record of another account has no uid in this one
		}
		raws = append(raws, raw)
	}
	byRaw := map[string]string{}
	for i := 0; i < len(raws); i += j.maxGet() {
		_, rs, err := s.api(ctx, []string{capCore, capContacts}, call("ContactCard/get",
			map[string]any{"accountId": acct, "ids": raws[i:min(i+j.maxGet(), len(raws))], "properties": []string{"id", "uid"}}, "g"))
		if err != nil {
			return nil, err
		}
		cards, err := cardsOf(rs[0])
		if err != nil {
			return nil, err
		}
		for _, c := range cards {
			byRaw[c.str("id")] = c.str("uid")
		}
	}
	var out []string
	for _, raw := range raws {
		if byRaw[raw] == "" {
			return nil, mail.ErrNotFound
		}
		out = append(out, byRaw[raw])
	}
	return out, nil
}

// ActContact acts on records, whose identifiers are separated by commas. A record is moved into an address book of its own account
// (the core cannot copy one into another account's), labelled with a keyword of the card, or destroyed: the core has no trash. A
// record that is not found, or that the core refuses, stops the call; the records before it are done.
func (s *Store) ActContact(ctx context.Context, ids string, op mail.OpContact, target string) error {
	if op == mail.ContactTrash {
		return mail.ErrNotOffered
	}
	j, err := s.contactsSession(ctx)
	if err != nil {
		return err
	}
	var accounts []string
	raws := map[string][]string{}
	for _, id := range strings.Split(ids, ",") {
		acct, raw, err := j.contactAccountOf(id)
		if err != nil {
			return err
		}
		if !slices.Contains(accounts, acct) {
			accounts = append(accounts, acct)
		}
		raws[acct] = append(raws[acct], raw)
	}
	var book, from coreBook
	if f := mail.BookFrom(ctx); f != "" && (op == mail.ContactMove || op == mail.ContactDestroy) {
		// A card the core holds in several books leaves the page's alone; a book that is not the core's is no book to leave.
		if _, from, err = s.bookOf(ctx, f); err != nil {
			return err
		}
	}
	switch op {
	case mail.ContactMove:
		if _, book, err = s.bookOf(ctx, target); err != nil {
			return err
		}
		for _, a := range accounts {
			if a != book.acct {
				return errOtherAccount // before anything is moved
			}
		}
	case mail.ContactTag, mail.ContactUntag:
		if target == "" {
			return mail.ErrNotFound
		}
	case mail.ContactDestroy:
	default:
		return mail.ErrNotOffered
	}
	for _, acct := range accounts {
		for rest := raws[acct]; len(rest) > 0; {
			n := min(len(rest), j.maxSet(), j.maxGet())
			if err := s.actPiece(ctx, acct, rest[:n], op, target, book, from); err != nil {
				return err
			}
			rest = rest[n:]
		}
	}
	return nil
}

// cardBooks reads the books of cards of an account, in the order of the cards given; a card that is not there is ErrNotFound.
func (s *Store) cardBooks(ctx context.Context, acct string, raws []string) ([]coreCard, error) {
	_, rs, err := s.api(ctx, []string{capCore, capContacts}, call("ContactCard/get", map[string]any{"accountId": acct, "ids": raws, "properties": []string{"id", "addressBookIds"}}, "g"))
	if err != nil {
		return nil, err
	}
	cards, err := cardsOf(rs[0])
	if err != nil {
		return nil, err
	}
	if len(cards) < len(raws) {
		return nil, mail.ErrNotFound
	}
	return cards, nil
}

// actPiece acts on records of an account, as many as the core takes in one call.
func (s *Store) actPiece(ctx context.Context, acct string, raws []string, op mail.OpContact, target string, book, from coreBook) error {
	args := map[string]any{}
	leaving := from.ID != "" && from.acct == acct // the book the records leave, when the page names one of this account
	switch op {
	case mail.ContactDestroy:
		if !leaving {
			args["destroy"] = raws
			break
		}
		// A card that is in other books leaves this one and stays in them; the last book it is in destroys it.
		cards, err := s.cardBooks(ctx, acct, raws)
		if err != nil {
			return err
		}
		update := map[string]any{}
		var destroy []string
		for _, c := range cards {
			books := c.obj("addressBookIds")
			if len(books) > 1 && books[from.ID] == true {
				update[c.str("id")] = map[string]any{pointer("addressBookIds", from.ID): nil}
			} else {
				destroy = append(destroy, c.str("id"))
			}
		}
		if len(update) > 0 {
			args["update"] = update
		}
		if len(destroy) > 0 {
			args["destroy"] = destroy
		}
	case mail.ContactMove:
		update := map[string]any{}
		for _, r := range raws {
			switch {
			case !leaving:
				update[r] = map[string]any{"addressBookIds": map[string]any{book.ID: true}}
			case from.ID != book.ID:
				update[r] = map[string]any{pointer("addressBookIds", from.ID): nil, pointer("addressBookIds", book.ID): true}
			}
		}
		if len(update) == 0 {
			return nil
		}
		args["update"] = update
	default:
		// A keyword is a key of the card's keywords: where the card has none the whole map is written, else the key alone.
		_, rs, err := s.api(ctx, []string{capCore, capContacts}, call("ContactCard/get", map[string]any{"accountId": acct, "ids": raws, "properties": []string{"id", "keywords"}}, "g"))
		if err != nil {
			return err
		}
		cards, err := cardsOf(rs[0])
		if err != nil {
			return err
		}
		if len(cards) < len(raws) {
			return mail.ErrNotFound
		}
		update := map[string]any{}
		for _, c := range cards {
			kw := c.obj("keywords")
			switch {
			case op == mail.ContactTag && kw == nil:
				update[c.str("id")] = map[string]any{"keywords": map[string]any{target: true}}
			case op == mail.ContactTag:
				update[c.str("id")] = map[string]any{"keywords/" + pointerPart.Replace(target): true}
			case kw[target] == true:
				update[c.str("id")] = map[string]any{"keywords/" + pointerPart.Replace(target): nil}
			}
		}
		if len(update) == 0 {
			return nil
		}
		args["update"] = update
	}
	ans, err := s.cardSet(ctx, acct, args)
	if err != nil {
		return err
	}
	for _, id := range raws {
		if r, bad := ans.NotUpdated[id]; bad {
			return cardRefusal(r)
		}
		if r, bad := ans.NotDestroyed[id]; bad {
			return cardRefusal(r)
		}
	}
	return nil
}
