// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The shares the account gives, on the core: the shareWith of an address book (RFC 9610, 2) and of a folder, and their
// shareWithDomain, the row of the whole domain (the core's own capability, below). The owner reads and writes them in its own
// account, a row by the id of its principal, with its rights in JMAP's names.
//
// What the front says of a right is Zimbra's (r, w, i, d, a: mail.Access), and the core's is not the same: the table of the core's import
// (zimport/acl.go) is followed, in both ways. The right to manage, a, is the right to share further: the core gives it to no one
// (sharing.noShare), and the front says so instead of writing it.

// domainRow is the identifier of the domain's row among the accesses: no principal's identifier has a colon.
const domainRow = "domain:"

var (
	errNoManage     = mail.Say(i18n.New("The core does not give the right to manage a share: only the owner shares."))
	errShareTooMany = mail.Say(i18n.New("A folder or an address book is shared with 100 accounts at most: remove one first."))
	errShareOwn     = mail.Say(i18n.New("This is your own account."))
	errShareRefused = mail.Say(i18n.New("The core does not accept this share."))
	errShareMoved   = mail.Say(i18n.New("The sharing has just changed: try again."))
)

// ShareRights are the rights the core gives in a share: reading, and reading with writing.
func (s *Store) ShareRights(context.Context) []string {
	return []string{mail.ReadRight, mail.WriteRight}
}

// ShareNotifies says that the core tells the grantee itself, in the grantee's account: the front sends no message.
func (s *Store) ShareNotifies() bool { return true }

// shareObject is a container of the account that can be shared, and what is read of its sharing.
type shareObject struct {
	typ    string // AddressBook, Calendar or Mailbox
	acct   string
	id     string // the core's
	domain bool   // the core has shareWithDomain
	book   bool
	cal    bool
}

// using are the capabilities a call on the container asks for.
func (o shareObject) using() []string {
	u := []string{capCore, capMail}
	switch {
	case o.book:
		u = []string{capCore, capContacts}
	case o.cal:
		u = []string{capCore, capCalendars}
	}
	if o.domain {
		u = append(u, capSharing)
	}
	return u
}

// shareable finds the container a front identifier says: an address book of the account's own (« 7 » or its core identifier), or a
// folder of its own. A book of a share, the directory, a view such as « flag », and what is not the account's are not.
func (s *Store) shareable(ctx context.Context, folder string) (*jmapSession, shareObject, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, shareObject{}, err
	}
	if j.contactsOffered() {
		_, books, err := s.books(ctx)
		if err != nil {
			return nil, shareObject{}, err
		}
		for _, b := range books {
			if b.acct == j.contactsAccount() && b.frontID(true) == folder {
				return j, shareObject{typ: "AddressBook", acct: b.acct, id: b.ID, book: true, domain: j.sharing()}, nil
			}
		}
	}
	if j.calendarsOffered() {
		_, cals, err := s.calendars(ctx)
		if err != nil {
			return nil, shareObject{}, err
		}
		for _, c := range cals {
			if c.acct == j.calendarsAccount() && c.frontID(true) == folder {
				return j, shareObject{typ: "Calendar", acct: c.acct, id: c.ID, cal: true, domain: j.sharing()}, nil
			}
		}
	}
	if _, m, err := s.mailboxes(ctx); err == nil {
		if box, ok := m.core(folder); ok && !box.shared && box.account == j.mailAccount() {
			if !j.sharing() {
				return nil, shareObject{}, mail.ErrNotOffered
			}
			return j, shareObject{typ: "Mailbox", acct: box.account, id: box.ID, domain: true}, nil
		}
	} else {
		return nil, shareObject{}, err
	}
	return nil, shareObject{}, mail.ErrNotFound
}

// givenShare is the sharing of a container as the core holds it, with the state it was read in.
type givenShare struct {
	state  string
	with   map[string]map[string]bool
	domain map[string]bool
}

func (o shareObject) properties() []string {
	if o.domain {
		return []string{"id", "shareWith", "shareWithDomain"}
	}
	return []string{"id", "shareWith"}
}

type shareRead struct {
	State string `json:"state"`
	List  []struct {
		ID              string                     `json:"id"`
		ShareWith       map[string]map[string]bool `json:"shareWith"`
		ShareWithDomain map[string]bool            `json:"shareWithDomain"`
	} `json:"list"`
}

// readSharing reads the sharing of a container.
func (s *Store) readSharing(ctx context.Context, o shareObject) (givenShare, error) {
	_, rs, err := s.api(ctx, o.using(), call(o.typ+"/get", map[string]any{"accountId": o.acct, "ids": []string{o.id}, "properties": o.properties()}, "g"))
	if err != nil {
		return givenShare{}, err
	}
	var got shareRead
	if err := decode(rs[0], o.typ+"/get", &got); err != nil {
		return givenShare{}, err
	}
	if len(got.List) == 0 {
		return givenShare{}, mail.ErrNotFound
	}
	return givenShare{state: got.State, with: got.List[0].ShareWith, domain: got.List[0].ShareWithDomain}, nil
}

// frontRights are the rights of a row in Zimbra's letters: r, then w, i, d for what the core's names allow. maySubmit, which is the
// folder's p, says nothing: a letter p would read « private items included ».
func frontRights(o shareObject, row map[string]bool) string {
	var w, i, d bool
	r := row["mayRead"] || row["mayReadItems"]
	if o.cal {
		// A calendar's write is mayWriteAll, which holds all the rest (the core closes the row): mayWriteOwn alone is the right to add and to
		// change what one made.
		w, i, d = row["mayWriteAll"], row["mayWriteAll"] || row["mayWriteOwn"], row["mayWriteAll"]
		if !r && (row["mayReadFreeBusy"] || row["mayRSVP"]) {
			// A row that does not read the items sees free and busy time at most (the level of Zimbra's f, or of Outlook's): the page says it so,
			// never « Read ».
			return mail.FreeBusyRight
		}
	} else if o.book {
		w = row["mayWrite"]
		i, d = w, w || row["mayDelete"]
	} else {
		w = row["maySetSeen"] || row["maySetKeywords"]
		i = row["mayAddItems"] || row["mayCreateChild"]
		d = row["mayRemoveItems"] || row["mayRename"] || row["mayDelete"]
	}
	out := ""
	for _, l := range []struct {
		on bool
		c  string
	}{{r, "r"}, {w, "w"}, {i, "i"}, {d, "d"}} {
		if l.on {
			out += l.c
		}
	}
	if out == "" {
		return mail.ReadRight // a row with no right the front names (addItems alone) reads as the least
	}
	return out
}

// coreRights are the names a front's rights set, and to what: a book's r is mayRead alone (mayWrite and mayDelete false), rwidx is
// mayRead and mayWrite, mayDelete is not touched; a folder's r is mayReadItems alone, rwidx is all that the table gives, rename and delete
// together (they are the one letter x); maySubmit is never touched.
func coreRights(o shareObject, rights string) (map[string]bool, error) {
	if strings.Contains(rights, "a") {
		return nil, errNoManage
	}
	write := strings.ContainsAny(rights, "wid")
	if o.cal {
		// Reading is free/busy and the items; writing is what mayWriteAll holds, the core refusing a row that has it without the rest
		// (draft-ietf-jmap-calendars-36, 4). mayShare is never given.
		return map[string]bool{"mayReadFreeBusy": true, "mayReadItems": true, "mayWriteAll": write, "mayWriteOwn": write, "mayUpdatePrivate": write,
			"mayRSVP": write}, nil
	}
	if o.book {
		return map[string]bool{"mayRead": true, "mayWrite": write}, nil
	}
	m := map[string]bool{"mayReadItems": true}
	for _, n := range []string{"maySetSeen", "maySetKeywords", "mayAddItems", "mayCreateChild", "mayRemoveItems", "mayRename", "mayDelete"} {
		m[n] = write
	}
	return m, nil
}

// withoutDelete adds to a book's r what the table says: mayDelete goes too (a row that can delete the book is not read-only).
func withoutDelete(o shareObject, m map[string]bool, rights string) map[string]bool {
	if o.book && !strings.ContainsAny(rights, "wid") {
		m["mayDelete"] = false
	}
	return m
}

// sharePatch is the patch that gives a row these rights, as the core takes it: the whole shareWith where it has none (a path into a
// null is refused), the entry where it has rows but none for this id, the rights alone where it has the row.
func sharePatch(prop string, have map[string]map[string]bool, id string, rights map[string]bool) map[string]any {
	switch {
	case len(have) == 0:
		return map[string]any{prop: map[string]any{id: rights}}
	case have[id] == nil:
		return map[string]any{pointer(prop, id): rights}
	}
	out := map[string]any{}
	for n, v := range rights {
		out[pointer(prop, id, n)] = v
	}
	return out
}

// domainPatch is the same for the row of the domain.
func domainPatch(have map[string]bool, rights map[string]bool) map[string]any {
	if len(have) == 0 {
		return map[string]any{"shareWithDomain": rights}
	}
	out := map[string]any{}
	for n, v := range rights {
		out[pointer("shareWithDomain", n)] = v
	}
	return out
}

// writeSharing changes the sharing of a container: build says the patch from what is read. The core is asked for the state it was read in;
// if it moved (another share was given meanwhile), it is read again, once.
func (s *Store) writeSharing(ctx context.Context, o shareObject, build func(givenShare) (map[string]any, error)) error {
	var err error
	for try := 0; try < 2; try++ {
		var cur givenShare
		if cur, err = s.readSharing(ctx, o); err != nil {
			return err
		}
		patch, berr := build(cur)
		if berr != nil {
			return berr
		}
		if len(patch) == 0 {
			return nil
		}
		args := map[string]any{"accountId": o.acct, "update": map[string]any{o.id: patch}}
		if cur.state != "" {
			args["ifInState"] = cur.state
		}
		_, rs, aerr := s.api(ctx, o.using(), call(o.typ+"/set", args, "s"))
		if aerr != nil {
			return setError(aerr)
		}
		var ans struct {
			NotUpdated map[string]setRefusal `json:"notUpdated"`
		}
		if err = decode(rs[0], o.typ+"/set", &ans); err != nil {
			if isStale(err) {
				if try == 1 {
					return errShareMoved
				}
				continue
			}
			return setError(err)
		}
		if r, bad := ans.NotUpdated[o.id]; bad {
			return shareRefusal(r)
		}
		return nil
	}
	return err
}

// shareRefusal is what the front says of a sharing the core refuses: a sentence of its own, never the core's English.
func shareRefusal(r setRefusal) error {
	if r.Type != "invalidProperties" && r.Type != "invalidPatch" {
		return r.err()
	}
	switch d := r.Description; {
	case strings.Contains(d, "more than 100 rows"):
		return errShareTooMany
	case strings.Contains(d, "right to share further"):
		return errNoManage
	case strings.Contains(d, "owner is not in shareWith"):
		return errShareOwn
	case strings.Contains(d, "that the account sees"):
		return mail.ErrUnknown
	}
	return errShareRefused
}

// principalOf finds the principal of an address: the core's search by address is a text one, of at most a hundred answers a call, and
// finds longer addresses: it is read through, a hundred at a time, until the address that is exactly this one, or the end.
func (s *Store) principalOf(ctx context.Context, j *jmapSession, address string) (string, error) {
	if _, ok := j.Capabilities[capPrincipals]; !ok {
		return "", mail.ErrNotOffered
	}
	address = strings.TrimSpace(address)
	if address == "" || len(address) > maxQueryText {
		return "", mail.ErrUnknown
	}
	for position := 0; ; {
		_, rs, err := s.api(ctx, []string{capCore, capPrincipals},
			call("Principal/query", map[string]any{"accountId": j.mailAccount(), "filter": map[string]any{"email": address}, "position": position,
				"limit": principalsPage, "sort": []any{map[string]any{"property": "name"}}}, "q"),
			call("Principal/get", map[string]any{"accountId": j.mailAccount(), "properties": []string{"email"},
				"#ids": map[string]any{"resultOf": "q", "name": "Principal/query", "path": "/ids"}}, "g"))
		if err != nil {
			return "", err
		}
		var asked struct {
			IDs []string `json:"ids"`
		}
		if err := decode(rs[0], "Principal/query", &asked); err != nil {
			return "", err
		}
		var got struct {
			List []struct {
				ID    string  `json:"id"`
				Email *string `json:"email"`
			} `json:"list"`
		}
		if err := decode(rs[1], "Principal/get", &got); err != nil {
			return "", err
		}
		for _, p := range got.List {
			if p.Email != nil && strings.EqualFold(*p.Email, address) {
				return p.ID, nil
			}
		}
		if len(asked.IDs) < principalsPage {
			return "", mail.ErrUnknown
		}
		position += len(asked.IDs)
	}
}

// Share gives an account, or a list, access to a folder or an address book of the account. ErrUnknown: the address is not a principal the
// account sees, and nothing was written.
func (s *Store) Share(ctx context.Context, folder, address, rights string) error {
	j, o, err := s.shareable(ctx, folder)
	if err != nil {
		return err
	}
	names, err := coreRights(o, rights)
	if err != nil {
		return err
	}
	id, err := s.principalOf(ctx, j, address)
	if err != nil {
		return err
	}
	return s.writeSharing(ctx, o, func(cur givenShare) (map[string]any, error) {
		return sharePatch("shareWith", cur.with, id, withoutDelete(o, names, rights)), nil
	})
}

// ChangeRights gives a grantee other rights: the row, or the domain's.
func (s *Store) ChangeRights(ctx context.Context, folder string, a mail.Access, rights string) error {
	_, o, err := s.shareable(ctx, folder)
	if err != nil {
		return err
	}
	names, err := coreRights(o, rights)
	if err != nil {
		return err
	}
	names = withoutDelete(o, names, rights)
	return s.writeSharing(ctx, o, func(cur givenShare) (map[string]any, error) {
		if a.ID == domainRow {
			if !o.domain {
				return nil, mail.ErrNotOffered
			}
			return domainPatch(cur.domain, names), nil
		}
		if cur.with[a.ID] == nil {
			return nil, mail.ErrNotFound
		}
		return sharePatch("shareWith", cur.with, a.ID, names), nil
	})
}

// RemoveAccess takes a row back: the principal's, or the domain's (null).
func (s *Store) RemoveAccess(ctx context.Context, folder, id string) error {
	_, o, err := s.shareable(ctx, folder)
	if err != nil {
		return err
	}
	return s.writeSharing(ctx, o, func(cur givenShare) (map[string]any, error) {
		switch {
		case id == domainRow && len(cur.domain) > 0:
			return map[string]any{"shareWithDomain": nil}, nil
		case id != domainRow && cur.with[id] != nil:
			return map[string]any{pointer("shareWith", id): nil}, nil
		}
		return nil, nil // not there any more: nothing to take back
	})
}

// NotifyShare sends nothing: the core writes the grantee's notice itself (ShareNotifies).
func (s *Store) NotifyShare(context.Context, string, string, string, string) error {
	return mail.ErrNotOffered
}

// principalInfo are what the front shows of a grantee.
type principalInfo struct {
	name, email, typ string
}

// principalsOf reads grantees by their identifiers, in as many calls as the core's bound asks for; one it does not give is not in the map.
func (s *Store) principalsOf(ctx context.Context, j *jmapSession, ids []string) (map[string]principalInfo, error) {
	out := map[string]principalInfo{}
	if len(ids) == 0 {
		return out, nil
	}
	if _, ok := j.Capabilities[capPrincipals]; !ok {
		return out, nil
	}
	for i := 0; i < len(ids); i += j.maxGet() {
		_, rs, err := s.api(ctx, []string{capCore, capPrincipals}, call("Principal/get",
			map[string]any{"accountId": j.mailAccount(), "ids": ids[i:min(i+j.maxGet(), len(ids))], "properties": []string{"name", "email", "type"}}, "g"))
		if err != nil {
			return nil, err
		}
		var got struct {
			List []struct {
				ID    string  `json:"id"`
				Name  string  `json:"name"`
				Email *string `json:"email"`
				Type  string  `json:"type"`
			} `json:"list"`
		}
		if err := decode(rs[0], "Principal/get", &got); err != nil {
			return nil, err
		}
		for _, p := range got.List {
			e := ""
			if p.Email != nil {
				e = *p.Email
			}
			out[p.ID] = principalInfo{p.Name, e, p.Type}
		}
	}
	return out, nil
}

// accessesOf are the accesses of a container: a row for each principal, Gone for one that the directory does not give (hidden, or closed),
// and the domain's, with the name of the domain.
func (s *Store) accessesOf(ctx context.Context, j *jmapSession, o shareObject, cur givenShare) ([]mail.Access, error) {
	ids := mapKeysOf(cur.with)
	who, err := s.principalsOf(ctx, j, ids)
	if err != nil {
		return nil, err
	}
	var out []mail.Access
	for _, id := range ids {
		a := mail.Access{ID: id, Rights: frontRights(o, cur.with[id])}
		if p, ok := who[id]; ok {
			a.Name, a.Type = cmpOr(p.email, p.name), mail.GranteeUser
			if p.typ == "group" {
				a.Type = mail.GranteeGroup
			}
		} else {
			a.Gone = true
		}
		out = append(out, a)
	}
	slices.SortStableFunc(out, func(a, b mail.Access) int { return strings.Compare(mail.Fold(a.Name), mail.Fold(b.Name)) })
	if len(cur.domain) > 0 {
		_, domain, _ := strings.Cut(j.Accounts[o.acct].Name, "@")
		out = append(out, mail.Access{ID: domainRow, Name: domain, Type: mail.GranteeDomain, Rights: frontRights(o, cur.domain)})
	}
	return out, nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func mapKeysOf[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Access lists who sees a folder or an address book of the account.
func (s *Store) Access(ctx context.Context, folder string) ([]mail.Access, error) {
	j, o, err := s.shareable(ctx, folder)
	if err != nil {
		return nil, err
	}
	cur, err := s.readSharing(ctx, o)
	if err != nil {
		return nil, err
	}
	return s.accessesOf(ctx, j, o, cur)
}

// SharesGiven lists, container by container, who sees the account's address books and, when the core has it, its folders.
func (s *Store) SharesGiven(ctx context.Context) (map[string][]mail.Access, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string][]mail.Access{}
	if j.contactsOffered() {
		_, books, err := s.books(ctx)
		if err != nil {
			return nil, err
		}
		o := shareObject{typ: "AddressBook", acct: j.contactsAccount(), book: true, domain: j.sharing()}
		all, err := s.readAllSharing(ctx, o)
		if err != nil {
			return nil, err
		}
		for _, b := range books {
			if cur, ok := all[b.ID]; ok && b.acct == j.contactsAccount() {
				o.id = b.ID
				if a, err := s.accessesOf(ctx, j, o, cur); err != nil {
					return nil, err
				} else if len(a) > 0 {
					out[b.frontID(true)] = a
				}
			}
		}
	}
	if j.calendarsOffered() {
		_, cals, err := s.calendars(ctx)
		if err != nil {
			return nil, err
		}
		o := shareObject{typ: "Calendar", acct: j.calendarsAccount(), cal: true, domain: j.sharing()}
		all, err := s.readAllSharing(ctx, o)
		if err != nil {
			return nil, err
		}
		for _, c := range cals {
			if cur, ok := all[c.ID]; ok && c.acct == j.calendarsAccount() {
				o.id = c.ID
				if a, err := s.accessesOf(ctx, j, o, cur); err != nil {
					return nil, err
				} else if len(a) > 0 {
					out[c.frontID(true)] = a
				}
			}
		}
	}
	if j.sharing() {
		_, m, err := s.mailboxes(ctx)
		if err != nil {
			return nil, err
		}
		o := shareObject{typ: "Mailbox", acct: j.mailAccount(), domain: true}
		all, err := s.readAllSharing(ctx, o)
		if err != nil {
			return nil, err
		}
		for _, b := range m.boxes {
			if cur, ok := all[b.ID]; ok {
				o.id = b.ID
				if a, err := s.accessesOf(ctx, j, o, cur); err != nil {
					return nil, err
				} else if len(a) > 0 {
					out[b.frontID] = a
				}
			}
		}
	}
	return out, nil
}

// readAllSharing reads the sharing of all the containers of a type, by their core identifiers.
func (s *Store) readAllSharing(ctx context.Context, o shareObject) (map[string]givenShare, error) {
	_, rs, err := s.api(ctx, o.using(), call(o.typ+"/get", map[string]any{"accountId": o.acct, "properties": o.properties()}, "g"))
	if err != nil {
		return nil, err
	}
	var got shareRead
	if err := decode(rs[0], o.typ+"/get", &got); err != nil {
		return nil, err
	}
	out := map[string]givenShare{}
	for _, c := range got.List {
		if len(c.ShareWith) > 0 || len(c.ShareWithDomain) > 0 {
			out[c.ID] = givenShare{state: got.State, with: c.ShareWith, domain: c.ShareWithDomain}
		}
	}
	return out, nil
}

var _ mail.ShareTerms = (*Store)(nil)
