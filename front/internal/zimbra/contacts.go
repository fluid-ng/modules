// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	netmail "net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

const idEmailed = "13"

// contactZ is a contact as Zimbra returns it. A multi-valued attribute is an array there: only the
// first is kept.
type contactZ struct {
	ID     string                     `json:"id"`
	L      string                     `json:"l"`
	FileAs string                     `json:"fileAsStr"`
	TN     string                     `json:"tn"`
	Attrs  map[string]json.RawMessage `json:"_attrs"`
	M      []struct {
		Type  string     `json:"type"`
		Value string     `json:"value"`
		CN    []contactZ `json:"cn"`
	} `json:"m"`
}

func (c *contactZ) attr(name string) string {
	v, ok := c.Attrs[name]
	if !ok {
		return ""
	}
	var s string
	if json.Unmarshal(v, &s) == nil {
		return s
	}
	var l []string
	if json.Unmarshal(v, &l) == nil && len(l) > 0 {
		return l[0]
	}
	return ""
}

// fieldsContact maps the front's single fields to Zimbra's attributes. The lists (addresses,
// numbers, sites, dates, custom fields) are read and written apart, numbered as Classic numbers
// them: workPhone, workPhone2…
var fieldsContact = []struct {
	attr string
	val  func(*mail.Contact) *string
}{
	{"firstName", func(c *mail.Contact) *string { return &c.FirstName }},
	{"lastName", func(c *mail.Contact) *string { return &c.NameFamily }},
	{"namePrefix", func(c *mail.Contact) *string { return &c.Prefix }},
	{"middleName", func(c *mail.Contact) *string { return &c.Middle }},
	{"nameSuffix", func(c *mail.Contact) *string { return &c.Suffix }},
	{"maidenName", func(c *mail.Contact) *string { return &c.Maiden }},
	{"nickname", func(c *mail.Contact) *string { return &c.Nickname }},
	{"company", func(c *mail.Contact) *string { return &c.Company }},
	{"jobTitle", func(c *mail.Contact) *string { return &c.Position }},
	{"department", func(c *mail.Contact) *string { return &c.Service }},
	{"notes", func(c *mail.Contact) *string { return &c.Notes }},
}

// The families of numbered attributes the front manages. Any other attribute (photo, instant
// messaging, workEmail1, phonetic names…) is neither read nor ever written.
var (
	familyEmail   = regexp.MustCompile(`^email(\d*)$`)
	familyPhone   = regexp.MustCompile(`^(` + strings.Join(mail.PhoneKinds, "|") + `)(\d*)$`)
	familyAddress = regexp.MustCompile(`^(home|work|other)(Street|PostalCode|City|State|Country)(\d*)$`)
	familySite    = regexp.MustCompile(`^(homeURL|workURL|otherURL)(\d*)$`)
	familyDate    = regexp.MustCompile(`^(birthday|anniversary)(\d*)$`)
	familyCustom  = regexp.MustCompile(`^custom(\d+)$`)
	families      = []*regexp.Regexp{familyEmail, familyPhone, familyAddress, familySite, familyDate, familyCustom}
)

// numbered is an attribute's name for the i-th value of its kind, from 0: workPhone, workPhone2.
func numbered(base string, i int) string {
	if i == 0 {
		return base
	}
	return base + strconv.Itoa(i+1)
}

// numberOf is a numbered name's position among its kind: "" is the first.
func numberOf(n string) int {
	if i, err := strconv.Atoi(n); err == nil {
		return i
	}
	return 1
}

// values reads an attribute: a string, or an array for a multi-valued one.
func (c *contactZ) values(name string) []string {
	v := c.Attrs[name]
	var s string
	if json.Unmarshal(v, &s) == nil {
		if s == "" {
			return nil
		}
		return []string{s}
	}
	var l []string
	_ = json.Unmarshal(v, &l)
	return slices.DeleteFunc(l, func(x string) bool { return x == "" })
}

// readLists reads the numbered families, each in Classic's order of kinds, then by number. A
// multi-valued attribute gives as many entries as it has values.
func (z *contactZ) readLists(c *mail.Contact) {
	type entry struct {
		kind, rank int
		values     []string
		match      []string
	}
	collect := func(f *regexp.Regexp, kinds []string) []entry {
		var out []entry
		for name := range z.Attrs {
			m := f.FindStringSubmatch(name)
			if m == nil {
				continue
			}
			e := entry{rank: numberOf(m[len(m)-1]), values: z.values(name), match: m}
			if kinds != nil {
				e.kind = slices.Index(kinds, m[1])
			}
			if len(e.values) > 0 {
				out = append(out, e)
			}
		}
		slices.SortStableFunc(out, func(a, b entry) int {
			if a.kind != b.kind {
				return a.kind - b.kind
			}
			if a.rank != b.rank {
				return a.rank - b.rank
			}
			return strings.Compare(a.match[0], b.match[0])
		})
		return out
	}
	for _, e := range collect(familyEmail, nil) {
		c.Emails = append(c.Emails, e.values...)
	}
	for _, e := range collect(familyPhone, mail.PhoneKinds) {
		for _, v := range e.values {
			c.Phones = append(c.Phones, mail.Phone{Kind: e.match[1], Number: v})
		}
	}
	for _, e := range collect(familySite, mail.SiteKinds) {
		for _, v := range e.values {
			c.Sites = append(c.Sites, mail.Site{Kind: e.match[1], URL: v})
		}
	}
	for _, e := range collect(familyDate, mail.DateKinds) {
		for _, v := range e.values {
			c.Dates = append(c.Dates, mail.ContactDate{Kind: e.match[1], Date: v})
		}
	}
	for _, e := range collect(familyCustom, nil) {
		c.Others = append(c.Others, e.values...)
	}
	// An address is the fields of one kind and number; a field with several values keeps them, a
	// line each.
	type key struct{ kind, rank int }
	byKey := map[key]*mail.PostalAddress{}
	var order []key
	for _, e := range collect(familyAddress, mail.AddressKinds) {
		k := key{e.kind, e.rank}
		a := byKey[k]
		if a == nil {
			a = &mail.PostalAddress{Kind: e.match[1]}
			byKey[k] = a
			order = append(order, k)
		}
		v := strings.Join(e.values, "\n")
		switch e.match[2] {
		case "Street":
			a.Street = v
		case "PostalCode":
			a.PostalCode = v
		case "City":
			a.City = v
		case "State":
			a.State = v
		case "Country":
			a.Country = v
		}
	}
	for _, k := range order {
		c.Addresses = append(c.Addresses, *byKey[k])
	}
}

func (z *contactZ) toFront() mail.Contact {
	c := mail.Contact{ID: z.ID, AddressBookID: z.L, NameFull: z.attr("fullName"), Group: z.attr("type") == "group", Photo: z.photo()}
	for _, ch := range fieldsContact {
		*ch.val(&c) = z.attr(ch.attr)
	}
	if c.Group {
		c.NameFull = z.attr("nickname")
		if c.NameFull == "" {
			c.NameFull = z.FileAs
		}
		for _, m := range z.M {
			c.Members = append(c.Members, memberOf(m.Type, m.Value, m.CN))
		}
	} else {
		z.readLists(&c)
	}
	if c.Label() == mail.NoNameLabel && z.FileAs != "" {
		c.NameFull = z.FileAs
	}
	return c
}

// memberOf reads a group member: inline (« "nom" <adresse> »), or a reference, which
// derefGroupMember has resolved into a record.
func memberOf(kind, value string, cards []contactZ) mail.Member {
	if len(cards) > 0 {
		c := cards[0].toFront()
		name := c.Label()
		if name == mail.NoNameLabel {
			name = "" // a record with no name: the page says it in its language
		}
		return mail.Member{Name: name, Email: c.Email(), Type: kind, Value: value}
	}
	if kind == "I" {
		if a, err := netmail.ParseAddress(value); err == nil {
			return mail.Member{Name: a.Name, Email: a.Address, Type: kind, Value: value}
		}
	}
	return mail.Member{Name: value, Type: kind, Value: value}
}

// attrMap writes a record as Zimbra's attributes, the empty ones left out: the single fields,
// then each list numbered by kind, as Classic does (ZmContact.getAttributeName).
func attrMap(c *mail.Contact) map[string]string {
	m := map[string]string{}
	put := func(n, v string) {
		if v = strings.TrimSpace(v); v != "" {
			m[n] = v
		}
	}
	if c.Group {
		put("type", "group")
		put("nickname", c.NameFull)
		put("fileAs", "8:"+c.NameFull)
		return m
	}
	for _, ch := range fieldsContact {
		put(ch.attr, *ch.val(c))
	}
	count := map[string]int{}
	next := func(base string) string {
		n := numbered(base, count[base])
		count[base]++
		return n
	}
	for _, e := range c.Emails {
		if strings.TrimSpace(e) != "" {
			put(next("email"), e)
		}
	}
	for _, p := range c.Phones {
		if slices.Contains(mail.PhoneKinds, p.Kind) && strings.TrimSpace(p.Number) != "" {
			put(next(p.Kind), p.Number)
		}
	}
	for _, a := range c.Addresses {
		if !slices.Contains(mail.AddressKinds, a.Kind) || strings.TrimSpace(a.Street+a.PostalCode+a.City+a.State+a.Country) == "" {
			continue
		}
		i := count["address-"+a.Kind]
		count["address-"+a.Kind]++
		for _, f := range []struct{ field, v string }{{"Street", a.Street}, {"PostalCode", a.PostalCode}, {"City", a.City}, {"State", a.State}, {"Country", a.Country}} {
			put(numbered(a.Kind+f.field, i), f.v)
		}
	}
	for _, s := range c.Sites {
		if slices.Contains(mail.SiteKinds, s.Kind) && strings.TrimSpace(s.URL) != "" {
			put(next(s.Kind), s.URL)
		}
	}
	for _, d := range c.Dates {
		if slices.Contains(mail.DateKinds, d.Kind) && strings.TrimSpace(d.Date) != "" {
			put(next(d.Kind), d.Date)
		}
	}
	i := 0
	for _, o := range c.Others {
		if strings.TrimSpace(o) != "" {
			i++
			put("custom"+strconv.Itoa(i), o) // custom1, custom2: Classic numbers this one from 1
		}
	}
	return m
}

// attrsOf writes a new record's attributes, in a stable order.
func attrsOf(c *mail.Contact) []any {
	m := attrMap(c)
	var a []any
	for _, n := range slices.Sorted(maps.Keys(m)) {
		a = append(a, map[string]any{"n": n, "_content": m[n]})
	}
	return a
}

// membersOf writes a new group's members: an address each, or the reference a member comes with
// (a record, as Classic's « Nouveau groupe » from a selection makes it).
func membersOf(c *mail.Contact) []any {
	var m []any
	for _, x := range c.Members {
		e := map[string]any{"type": "I", "value": mail.WriteAddress(x.Name, x.Email)}
		if x.Value != "" && x.Type != "" && x.Type != "I" {
			e["type"], e["value"] = x.Type, x.Value
		}
		m = append(m, e)
	}
	return m
}

// AddressBooks reads the notebooks: the account's, the directory, the shares, the trash.
func (s *Store) AddressBooks(ctx context.Context) ([]mail.Folder, error) {
	var rep struct {
		Folder []folderZ `json:"folder"`
	}
	if err := s.call(ctx, "GetFolder", map[string]any{"_jsns": nsMail, "view": "contact", "tr": 1}, &rep); err != nil {
		return nil, err
	}
	out := []mail.Folder{{ID: mail.AddressBookContacts, Name: i18n.From(ctx).T("Contacts"), Icon: "user", View: "contact"}, {ID: idEmailed, Name: i18n.From(ctx).T("Emailed contacts"), Icon: "sent", View: "contact"}}
	if len(rep.Folder) > 0 {
		var walk func(d *folderZ, prof int)
		walk = func(d *folderZ, prof int) {
			for i := range d.Folder {
				e := &d.Folder[i]
				if e.ID == idTrash {
					continue
				}
				if n, err := strconv.Atoi(e.ID); err == nil && n >= firstIDPersonal && e.View == "contact" {
					out = append(out, mail.Folder{ID: e.ID, Name: e.Name, Short: e.Name, Icon: "folder", Depth: prof, View: "contact"})
					walk(e, prof+1)
					continue
				}
				walk(e, prof) // a notebook can be filed under Contacts, or under a folder
			}
		}
		walk(&rep.Folder[0], 0)
		out = sharesMounted(out, &rep.Folder[0], func(d *folderZ) bool { return d.View == "contact" })
		for i := range out {
			out[i].View = "contact"
		}
	}
	out = append(out, mail.Folder{ID: mail.AddressBookDirectory, Name: i18n.From(ctx).T("Directory"), Icon: "search", View: "contact"},
		mail.Folder{ID: mail.AddressBookTrash, Name: i18n.From(ctx).T("Trash"), Icon: "trash", View: "contact"})
	out = append(out, trashed(&rep, "contact")...)
	if len(rep.Folder) > 0 {
		colorFolders(out, &rep.Folder[0])
	}
	return out, nil
}

// trashed lists the notebooks or calendars put in the trash, so they can be restored.
func trashed(rep *struct {
	Folder []folderZ `json:"folder"`
}, view string) []mail.Folder {
	var out []mail.Folder
	if len(rep.Folder) == 0 {
		return nil
	}
	for i := range rep.Folder[0].Folder {
		c := &rep.Folder[0].Folder[i]
		if c.ID != idTrash {
			continue
		}
		for j := range c.Folder {
			if e := &c.Folder[j]; e.View == view {
				out = append(out, mail.Folder{ID: e.ID, Name: e.Name, Short: e.Name, Icon: "folder", Depth: 1, View: view, Trash: true})
			}
		}
	}
	return out
}

// queryAddressBook writes the search of a notebook. The identifier enters it as in List: nothing
// but an identifier.
func queryAddressBook(addressBook, q string) (string, error) {
	var r string
	if _, err := strconv.Atoi(addressBook); err == nil {
		r = "inid:" + addressBook
	} else if idRemote.MatchString(addressBook) {
		r = "inid:" + quotationMarks(addressBook)
	} else {
		return "", mail.ErrNotFound
	}
	if q = strings.TrimSpace(q); q != "" {
		r += " contact:" + quotationMarks(q)
	}
	return r, nil
}

// ListContacts reads a notebook, or searches the directory.
func (s *Store) ListContacts(ctx context.Context, addressBook, q string, offset, limit int) ([]mail.Contact, error) {
	var rep struct {
		CN []contactZ `json:"cn"`
	}
	if addressBook == mail.AddressBookDirectory {
		name := strings.TrimSpace(q)
		if name == "" {
			name = "."
		}
		if err := s.call(ctx, "SearchGal", map[string]any{"_jsns": "urn:zimbraAccount", "name": name, "type": "account", "limit": limit, "offset": offset}, &rep); err != nil {
			return nil, err
		}
		return cardGal(rep.CN), nil
	}
	query, err := queryAddressBook(addressBook, q)
	if err != nil {
		return nil, err
	}
	if err := s.call(ctx, "Search", map[string]any{"_jsns": nsMail, "types": "contact", "sortBy": "nameAsc", "query": query, "limit": limit, "offset": offset}, &rep); err != nil {
		return nil, err
	}
	out := make([]mail.Contact, len(rep.CN))
	for i := range rep.CN {
		out[i] = rep.CN[i].toFront()
		out[i].AddressBookID = addressBook
	}
	return out, s.tagContacts(ctx, rep.CN, out)
}

func cardGal(l []contactZ) []mail.Contact {
	var out []mail.Contact
	for i := range l {
		c := l[i].toFront()
		if c.Email() == "" {
			continue // a resource without an address is not read here
		}
		c.ID, c.AddressBookID = c.Email(), mail.AddressBookDirectory
		if l[i].attr("thumbnailPhoto") != "" {
			c.Photo = mail.PhotoDirectory
		}
		out = append(out, c)
	}
	return out
}

// Contact reads a complete record. Its AddressBookID is the folder it really is in, which may not
// be the address book asked for: GetContacts reads it by its identifier, wherever it is.
func (s *Store) Contact(ctx context.Context, addressBook, id string) (*mail.Contact, error) {
	if addressBook == mail.AddressBookDirectory {
		var rep struct {
			CN []contactZ `json:"cn"`
		}
		if err := s.call(ctx, "SearchGal", map[string]any{"_jsns": "urn:zimbraAccount", "name": id, "type": "account", "limit": 10}, &rep); err != nil {
			return nil, err
		}
		for _, c := range cardGal(rep.CN) {
			if strings.EqualFold(c.ID, id) {
				return &c, nil
			}
		}
		return nil, mail.ErrNotFound
	}
	var rep struct {
		CN []contactZ `json:"cn"`
	}
	if err := s.call(ctx, "GetContacts", map[string]any{"_jsns": nsMail, "derefGroupMember": 1, "cn": []any{map[string]any{"id": id}}}, &rep); err != nil {
		return nil, err
	}
	if len(rep.CN) == 0 {
		return nil, mail.ErrNotFound
	}
	c := []mail.Contact{rep.CN[0].toFront()}
	if err := s.tagContacts(ctx, rep.CN[:1], c); err != nil {
		return nil, err
	}
	return &c[0], nil
}

// tagContacts sets the labels read in tn, with their colors. GetTag is asked only when a record
// carries one.
func (s *Store) tagContacts(ctx context.Context, read []contactZ, out []mail.Contact) error {
	tags := tagReader{s: s}
	for i := range read {
		var err error
		if out[i].Tags, err = tags.read(ctx, read[i].TN); err != nil {
			return err
		}
	}
	return nil
}

// CreateContact adds a record.
func (s *Store) CreateContact(ctx context.Context, c mail.Contact) (string, error) {
	cn := map[string]any{"l": c.AddressBookID, "a": attrsOf(&c)}
	if c.Group {
		cn["m"] = membersOf(&c)
	}
	var rep struct {
		CN []contactZ `json:"cn"`
	}
	// No verbose=0 here: the short response gives the id as a number, and the record is already
	// created when decoding fails.
	if err := s.call(ctx, "CreateContact", map[string]any{"_jsns": nsMail, "cn": cn}, &rep); err != nil {
		return "", err
	}
	if len(rep.CN) == 0 {
		return "", fmt.Errorf("zimbra: CreateContactResponse without a contact")
	}
	return rep.CN[0].ID, nil
}

// attrsChanges keeps only what changed. A single field goes alone. A list that changed is rewritten
// whole, over every name the server has for it: a value removed, or the numbers shifted, would
// otherwise leave old values behind, and a multi-valued attribute is only replaced by writing its
// name. An empty value removes the attribute. What the front does not manage is never sent.
func attrsChanges(raw *contactZ, old, c *mail.Contact) []any {
	before, after := attrMap(old), attrMap(c)
	out := map[string]string{}
	for _, n := range slices.Concat(slices.Collect(maps.Keys(before)), slices.Collect(maps.Keys(after))) {
		if before[n] != after[n] { // a list's names too: if they differ, the list is rewritten below
			out[n] = after[n]
		}
	}
	part := func(m map[string]string, f *regexp.Regexp) map[string]string {
		p := map[string]string{}
		for n, v := range m {
			if f.MatchString(n) {
				p[n] = v
			}
		}
		return p
	}
	for _, f := range families {
		if maps.Equal(part(before, f), part(after, f)) {
			continue
		}
		for n := range raw.Attrs {
			if f.MatchString(n) {
				out[n] = ""
			}
		}
		maps.Copy(out, part(after, f))
	}
	var a []any
	for _, n := range slices.Sorted(maps.Keys(out)) {
		a = append(a, map[string]any{"n": n, "_content": out[n]})
	}
	return a
}

// membersChanges rewrites a group's members if they changed. A member that was a reference to a
// record or to the directory stays one, instead of becoming a frozen address; a new member that
// comes as a reference (a record added to the group, as Classic adds it) is written as one.
func membersChanges(old, c *mail.Contact) []any {
	if slices.EqualFunc(old.Members, c.Members, func(a, b mail.Member) bool {
		return strings.EqualFold(a.Email, b.Email) && a.Name == b.Name
	}) {
		return nil
	}
	refs := map[string]mail.Member{}
	for _, m := range old.Members {
		if m.Email != "" { // a member with no address is not found by it
			refs[strings.ToLower(m.Email)] = m
		}
	}
	out := []any{map[string]any{"op": "reset"}}
	for _, m := range c.Members {
		e := map[string]any{"op": "+", "type": "I", "value": mail.WriteAddress(m.Name, m.Email)}
		if r, ok := refs[strings.ToLower(m.Email)]; ok && m.Email != "" && r.Value != "" && r.Type != "I" {
			e["type"], e["value"] = r.Type, r.Value
		} else if m.Value != "" && m.Type != "" && m.Type != "I" {
			e["type"], e["value"] = m.Type, m.Value
		}
		out = append(out, e)
	}
	return out
}

// EditContact changes what the screen changed, and nothing else: merge mode (replace=0) leaves in
// place any attribute not sent, like the photo or a second phone.
func (s *Store) EditContact(ctx context.Context, c mail.Contact) error {
	var rep struct {
		CN []contactZ `json:"cn"`
	}
	if err := s.call(ctx, "GetContacts", map[string]any{"_jsns": nsMail, "derefGroupMember": 1, "cn": []any{map[string]any{"id": c.ID}}}, &rep); err != nil {
		return err
	}
	if len(rep.CN) == 0 {
		return mail.ErrNotFound
	}
	raw := &rep.CN[0]
	old := raw.toFront()
	a := attrsChanges(raw, &old, &c)
	var m []any
	if c.Group {
		m = membersChanges(&old, &c)
	}
	if len(a) == 0 && len(m) == 0 {
		return nil
	}
	cn := map[string]any{"id": c.ID, "a": a}
	if len(m) > 0 {
		cn["m"] = m
	}
	return s.call(ctx, "ModifyContact", map[string]any{"_jsns": nsMail, "replace": 0, "verbose": 0, "cn": cn}, nil)
}

// ActContact acts on contacts.
func (s *Store) ActContact(ctx context.Context, ids string, op mail.OpContact, target string) error {
	action := map[string]any{"id": ids, "op": string(op)}
	switch op {
	case mail.ContactMove:
		action["l"] = target
	case mail.ContactTag, mail.ContactUntag:
		action["tn"] = target
	}
	return s.call(ctx, "ContactAction", map[string]any{"_jsns": nsMail, "action": action}, nil)
}

// ExportAddressBook returns a notebook in vCard format.
func (s *Store) ExportAddressBook(ctx context.Context, addressBook string) (*mail.AttachmentBlob, error) {
	return s.c.read(ctx, mail.Token(ctx), "/service/home/~/?auth=co&fmt=vcf&id="+url.QueryEscape(addressBook), "contacts.vcf")
}

// FormatsCSV asks the server for its CSV formats (GetAvailableCsvFormats), those of its
// zimbra-contact-fields.xml, as Classic does for its export and import page.
func (s *Store) FormatsCSV(ctx context.Context) ([]string, error) {
	var rep struct {
		CSV []struct {
			Name string `json:"name"`
		} `json:"csv"`
	}
	if err := s.call(ctx, "GetAvailableCsvFormats", map[string]any{"_jsns": "urn:zimbraAccount"}, &rep); err != nil {
		return nil, err
	}
	l := make([]string, 0, len(rep.CSV))
	for _, f := range rep.CSV {
		if f.Name != "" {
			l = append(l, f.Name)
		}
	}
	return l, nil
}

// ExportAddressBookCSV returns an address book in a CSV format, by the address Classic exports
// from (ZmImportExportController._doExportData): fmt=csv, the format in csvfmt, UTF-8. The
// server writes the columns in the account's language when the format has a version of it.
func (s *Store) ExportAddressBookCSV(ctx context.Context, addressBook, format string) (*mail.AttachmentBlob, error) {
	return s.c.read(ctx, mail.Token(ctx), "/service/home/~/?auth=co&fmt=csv&csvfmt="+url.QueryEscape(format)+"&charset=UTF-8&id="+url.QueryEscape(addressBook), "contacts.csv")
}

// ImportCSV sends the text, then has the server add its records (ImportContacts). As Classic's
// import, it names no format: the server takes the one whose columns best match the first line.
// The answer gives the records read (n) and those made (ids).
func (s *Store) ImportCSV(ctx context.Context, addressBook, text string) (int, error) {
	aid, err := s.c.Upload(ctx, mail.Token(ctx), "contacts.csv", "text/csv", strings.NewReader(text))
	if err != nil {
		return 0, err
	}
	var rep struct {
		Cn []struct {
			IDs string `json:"ids"`
			N   int    `json:"n"`
		} `json:"cn"`
	}
	err = s.call(ctx, "ImportContacts", map[string]any{"_jsns": nsMail, "l": addressBook, "ct": "csv", "content": map[string]any{"aid": aid}}, &rep)
	if f := (*Fault)(nil); errors.As(err, &f) && f.Code == "mail.UNABLE_TO_IMPORT_CONTACTS" {
		return 0, fmt.Errorf("%w: %s", mail.ErrUnreadable, f.Reason)
	}
	if err != nil || len(rep.Cn) == 0 {
		return 0, err
	}
	return rep.Cn[0].N, nil
}

// ImportVCard adds a record from its card.
func (s *Store) ImportVCard(ctx context.Context, addressBook, card string) error {
	return s.call(ctx, "CreateContact", map[string]any{"_jsns": nsMail, "verbose": 0,
		"cn": map[string]any{"l": addressBook, "vcard": content{card}}}, nil)
}
