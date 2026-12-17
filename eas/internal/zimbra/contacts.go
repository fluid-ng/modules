package zimbra

import (
	"context"
	"encoding/json"
	"fmt"
	netmail "net/mail"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

const idEmailed = "13"

// contactZ is a contact as Zimbra returns it. A multi-valued attribute is an array there: only the
// first is kept.
type contactZ struct {
	ID     string                     `json:"id"`
	L      string                     `json:"l"`
	FileAs string                     `json:"fileAsStr"`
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

// fieldsContact maps the front's fields to Zimbra's attributes. Addresses, apart, can be several.
var fieldsContact = []struct {
	attr string
	val  func(*mail.Contact) *string
}{
	{"firstName", func(c *mail.Contact) *string { return &c.FirstName }},
	{"lastName", func(c *mail.Contact) *string { return &c.NameFamily }},
	{"company", func(c *mail.Contact) *string { return &c.Company }},
	{"jobTitle", func(c *mail.Contact) *string { return &c.Position }},
	{"department", func(c *mail.Contact) *string { return &c.Service }},
	{"mobilePhone", func(c *mail.Contact) *string { return &c.Mobile }},
	{"workPhone", func(c *mail.Contact) *string { return &c.PhoneWork }},
	{"homePhone", func(c *mail.Contact) *string { return &c.PhoneHome }},
	{"workStreet", func(c *mail.Contact) *string { return &c.Street }},
	{"workPostalCode", func(c *mail.Contact) *string { return &c.CodePostal }},
	{"workCity", func(c *mail.Contact) *string { return &c.City }},
	{"workCountry", func(c *mail.Contact) *string { return &c.Country }},
	{"workURL", func(c *mail.Contact) *string { return &c.Site }},
	{"birthday", func(c *mail.Contact) *string { return &c.Birthday }},
	{"notes", func(c *mail.Contact) *string { return &c.Notes }},
}

var attrsEmail = []string{"email", "email2", "email3"}

func (z *contactZ) toFront() mail.Contact {
	c := mail.Contact{ID: z.ID, AddressBookID: z.L, NameFull: z.attr("fullName"), Group: z.attr("type") == "group"}
	for _, ch := range fieldsContact {
		*ch.val(&c) = z.attr(ch.attr)
	}
	for _, a := range attrsEmail {
		if e := z.attr(a); e != "" {
			c.Emails = append(c.Emails, e)
		}
	}
	if c.Group {
		c.NameFull = z.attr("nickname")
		if c.NameFull == "" {
			c.NameFull = z.FileAs
		}
		for _, m := range z.M {
			c.Members = append(c.Members, memberOf(m.Type, m.Value, m.CN))
		}
	}
	if c.Label() == "(sans nom)" && z.FileAs != "" {
		c.NameFull = z.FileAs
	}
	return c
}

// memberOf reads a group member: inline (« "nom" <adresse> »), or a reference, which
// derefGroupMember has resolved into a record.
func memberOf(kind, value string, cards []contactZ) mail.Member {
	if len(cards) > 0 {
		c := cards[0].toFront()
		return mail.Member{Name: c.Label(), Email: c.Email(), Type: kind, Value: value}
	}
	if kind == "I" {
		if a, err := netmail.ParseAddress(value); err == nil {
			return mail.Member{Name: a.Name, Email: a.Address, Type: kind, Value: value}
		}
	}
	return mail.Member{Name: value, Type: kind, Value: value}
}

// attrsOf writes the attributes of a record. empty: also send the empty ones, which removes them
// from an existing record.
func attrsOf(c *mail.Contact, empty bool) []any {
	var a []any
	add := func(n, v string) {
		if v != "" || empty {
			a = append(a, map[string]any{"n": n, "_content": v})
		}
	}
	if c.Group {
		add("type", "group")
		add("nickname", c.NameFull)
		add("fileAs", "8:"+c.NameFull)
		return a
	}
	for _, ch := range fieldsContact {
		add(ch.attr, *ch.val(c))
	}
	for i, n := range attrsEmail {
		v := ""
		if i < len(c.Emails) {
			v = c.Emails[i]
		}
		add(n, v)
	}
	return a
}

func membersOf(c *mail.Contact) []any {
	var m []any
	for _, x := range c.Members {
		m = append(m, map[string]any{"type": "I", "value": mail.WriteAddress(x.Name, x.Email)})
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
	out := []mail.Folder{{ID: mail.AddressBookContacts, Name: "Contacts", Icon: "user", View: "contact"}, {ID: idEmailed, Name: "Contacts émis", Icon: "sent", View: "contact"}}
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
	out = append(out, mail.Folder{ID: mail.AddressBookDirectory, Name: "Annuaire", Icon: "search", View: "contact"},
		mail.Folder{ID: mail.AddressBookTrash, Name: "Corbeille", Icon: "trash", View: "contact"})
	return append(out, trashed(&rep, "contact")...), nil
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
	return out, nil
}

func cardGal(l []contactZ) []mail.Contact {
	var out []mail.Contact
	for i := range l {
		c := l[i].toFront()
		if c.Email() == "" {
			continue // a resource without an address is not read here
		}
		c.ID, c.AddressBookID = c.Email(), mail.AddressBookDirectory
		out = append(out, c)
	}
	return out
}

// Contact reads a complete record.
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
	c := rep.CN[0].toFront()
	c.AddressBookID = addressBook
	return &c, nil
}

// CreateContact adds a record.
func (s *Store) CreateContact(ctx context.Context, c mail.Contact) (string, error) {
	cn := map[string]any{"l": c.AddressBookID, "a": attrsOf(&c, false)}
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
		return "", fmt.Errorf("zimbra : CreateContactResponse sans contact")
	}
	return rep.CN[0].ID, nil
}

// attrsChanges keeps only the modified attributes. Sending back the others would overwrite the
// multi-valued ones, of which the front reads only the first.
func attrsChanges(old, c *mail.Contact) []any {
	before := map[string]string{}
	for _, a := range attrsOf(old, true) {
		m := a.(map[string]any)
		before[m["n"].(string)] = m["_content"].(string)
	}
	var out []any
	for _, a := range attrsOf(c, true) {
		m := a.(map[string]any)
		if v, ok := before[m["n"].(string)]; !ok || v != m["_content"] {
			out = append(out, a)
		}
	}
	return out
}

// membersChanges rewrites a group's members if they changed. A member that was a reference to a
// record or to the directory stays one, instead of becoming a frozen address.
func membersChanges(old, c *mail.Contact) []any {
	if slices.EqualFunc(old.Members, c.Members, func(a, b mail.Member) bool {
		return strings.EqualFold(a.Email, b.Email) && a.Name == b.Name
	}) {
		return nil
	}
	refs := map[string]mail.Member{}
	for _, m := range old.Members {
		refs[strings.ToLower(m.Email)] = m
	}
	out := []any{map[string]any{"op": "reset"}}
	for _, m := range c.Members {
		e := map[string]any{"op": "+", "type": "I", "value": mail.WriteAddress(m.Name, m.Email)}
		if r, ok := refs[strings.ToLower(m.Email)]; ok && r.Value != "" && r.Type != "I" {
			e["type"], e["value"] = r.Type, r.Value
		}
		out = append(out, e)
	}
	return out
}

// EditContact changes what the screen changed, and nothing else: merge mode (replace=0) leaves in
// place any attribute not sent, like the photo or a second phone.
func (s *Store) EditContact(ctx context.Context, c mail.Contact) error {
	old, err := s.Contact(ctx, c.AddressBookID, c.ID)
	if err != nil {
		return err
	}
	a := attrsChanges(old, &c)
	var m []any
	if c.Group {
		m = membersChanges(old, &c)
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
	if op == mail.ContactMove {
		action["l"] = target
	}
	return s.call(ctx, "ContactAction", map[string]any{"_jsns": nsMail, "action": action}, nil)
}

// ExportAddressBook returns a notebook in vCard format.
func (s *Store) ExportAddressBook(ctx context.Context, addressBook string) (*mail.AttachmentBlob, error) {
	return s.c.read(ctx, mail.Token(ctx), "/service/home/~/?auth=co&fmt=vcf&id="+url.QueryEscape(addressBook), "contacts.vcf")
}

// ImportVCard adds a record from its card.
func (s *Store) ImportVCard(ctx context.Context, addressBook, card string) error {
	return s.call(ctx, "CreateContact", map[string]any{"_jsns": nsMail, "verbose": 0,
		"cn": map[string]any{"l": addressBook, "vcard": content{card}}}, nil)
}
