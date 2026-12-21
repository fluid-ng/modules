// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// What the front writes of a card is a patch (RFC 8620, 5.3), never the card whole: a client of CardDAV may have left properties
// in it that the front does not know, and an entry of a list may carry fields the front never shows (a preference, a label, a
// vCard parameter). Each property the front knows is compared with what the front read of the card; what did not change is not
// written, and an entry that changed is written field by field. A card that is created is the same patch over a card with nothing.

var (
	errCardTooLarge = mail.Say(i18n.New("This record is too large for the server: take out some text or the photo."))
	errNoCustom     = mail.Say(i18n.New("The server keeps no custom fields: leave them empty."))
	errOtherAccount = mail.Say(i18n.New("A record cannot be moved to the address book of another account."))
)

// cardPatch is the patch that turns a card into the one the person wrote. Its pointers are those of RFC 6901.
type cardPatch struct {
	old   coreCard
	set   map[string]any            // pointer → value; nil is null: the property or the entry is taken away
	fresh map[string]map[string]any // a map the card does not have: the entries it is given, set whole
	last  map[string]string         // the last key given to an entry of a map
}

func newPatch(old coreCard) *cardPatch {
	return &cardPatch{old: old, set: map[string]any{}, fresh: map[string]map[string]any{}, last: map[string]string{}}
}

var pointerPart = strings.NewReplacer("~", "~0", "/", "~1")

func pointer(parts ...string) string {
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = pointerPart.Replace(p)
	}
	return strings.Join(out, "/")
}

func (p *cardPatch) put(v any, parts ...string) { p.set[pointer(parts...)] = v }
func (p *cardPatch) drop(parts ...string)       { p.set[pointer(parts...)] = nil }

// addEntry gives an entry to a map of the card, under a key that sorts after those it has, so that the entry comes last as the
// front's lists show it.
func (p *cardPatch) addEntry(prop string, e map[string]any) {
	hi := p.last[prop]
	for k := range p.old.obj(prop) {
		hi = max(hi, k)
	}
	key := hi + "z"
	if hi == "" {
		key = "z"
	}
	p.last[prop] = key
	if p.old.obj(prop) != nil {
		p.put(e, prop, key)
		return
	}
	if p.fresh[prop] == nil {
		p.fresh[prop] = map[string]any{}
	}
	p.fresh[prop][key] = e
}

// done is the patch.
func (p *cardPatch) done() map[string]any {
	for prop, m := range p.fresh {
		p.set[prop] = m
	}
	return p.set
}

// emitSet writes a field of an object that is a set or a map of flags (features, contexts): whole, or taken away when it has no flag.
func (p *cardPatch) emitSet(obj map[string]any, ptr []string, field string, flags map[string]any) {
	have, _ := obj[field].(map[string]any)
	if len(have) == 0 && len(flags) == 0 {
		return
	}
	if len(flags) == 0 {
		p.drop(append(slices.Clone(ptr), field)...)
		return
	}
	p.put(flags, append(slices.Clone(ptr), field)...)
}

// syncEntries matches the front's list with the entries of a map that the front reads, by value first: an entry that has the value
// still in the list is not written, and keeps its key with all its fields (label, preference, parameters). What is left of the list is
// then written over the entries left, in order (one that changed), added (one more) or, for the entries left over, taken away. So
// taking out or moving a value never gives its entry's fields to the value next to it. The entries the front does not read stay.
func syncEntries[T comparable](p *cardPatch, prop string, read func(map[string]any) (T, bool), now []T,
	change func(p *cardPatch, ptr []string, obj map[string]any, was, now T), build func(T) map[string]any) {
	type slot struct {
		key  string
		obj  map[string]any
		val  T
		used bool
	}
	var slots []*slot
	for _, e := range orderedEntries(p.old.obj(prop)) {
		if v, ok := read(e.obj); ok {
			slots = append(slots, &slot{key: e.key, obj: e.obj, val: v})
		}
	}
	var left []T
	for _, n := range now {
		i := slices.IndexFunc(slots, func(s *slot) bool { return !s.used && s.val == n })
		if i < 0 {
			left = append(left, n)
			continue
		}
		slots[i].used = true
	}
	var free []*slot
	for _, s := range slots {
		if !s.used {
			free = append(free, s)
		}
	}
	for i, n := range left {
		if i < len(free) {
			change(p, []string{prop, free[i].key}, free[i].obj, free[i].val, n)
		} else {
			p.addEntry(prop, build(n))
		}
	}
	for _, s := range free[min(len(left), len(free)):] {
		p.drop(prop, s.key)
	}
}

// cardPatchOf is the patch that makes a card the record now, knowing what the front read of it (was). Members are not in it.
func cardPatchOf(old coreCard, was, now mail.Contact) *cardPatch {
	p := newPatch(old)
	p.name(was, now)
	if now.Group {
		return p
	}
	p.single("nicknames", "name", func(map[string]any) bool { return true }, was.Nickname, now.Nickname, "Nickname", nil)
	p.organization(was, now)
	p.single("titles", "name", func(o map[string]any) bool { k := strOf(o["kind"]); return k == "" || k == "title" }, was.Position, now.Position, "Title",
		map[string]any{"kind": "title"})
	syncEntries(p, "emails", func(e map[string]any) (string, bool) { a := strOf(e["address"]); return a, a != "" }, now.Emails,
		func(p *cardPatch, ptr []string, _ map[string]any, _, now string) {
			p.put(now, append(ptr, "address")...)
		},
		func(a string) map[string]any { return map[string]any{"@type": "EmailAddress", "address": a} })
	syncEntries(p, "phones", phoneOf, now.Phones, changePhone, phoneEntry)
	syncEntries(p, "addresses", func(a map[string]any) (mail.PostalAddress, bool) { return postalAddress(a), true }, now.Addresses, changeAddress, addressEntry)
	syncEntries(p, "links", siteOf, now.Sites, changeSite, siteEntry)
	syncEntries(p, "anniversaries", dateOf, now.Dates, changeDate, dateEntry)
	p.notes(was.Notes, now.Notes)
	return p
}

// name writes the parts of the name that changed. A part that is not the front's (a separator, a kind the front does not show)
// stays where it is; a part that changed replaces those of its kind, where the first was.
func (p *cardPatch) name(was, now mail.Contact) {
	name := p.old.obj("name")
	if now.Group {
		if was.NameFull != now.NameFull {
			p.nameField(name, "full", now.NameFull)
		}
		return
	}
	type part struct {
		kinds    []string
		was, now string
		kind     string
		rank     int
	}
	parts := []part{
		{[]string{"title"}, was.Prefix, now.Prefix, "title", 0},
		{[]string{"given"}, was.FirstName, now.FirstName, "given", 1},
		{[]string{"given2"}, was.Middle, now.Middle, "given2", 2},
		{[]string{"surname"}, was.NameFamily, now.NameFamily, "surname", 3},
		{[]string{"surname2"}, was.Maiden, now.Maiden, "surname2", 4},
		{[]string{"generation", "credential"}, was.Suffix, now.Suffix, "generation", 5},
	}
	rank := map[string]int{}
	for _, pt := range parts {
		for _, k := range pt.kinds {
			rank[k] = pt.rank
		}
	}
	comps := slices.Clone(listOf(name["components"]))
	changed := false
	for _, pt := range parts {
		if pt.was == pt.now {
			continue
		}
		changed = true
		at := -1
		var kept []any
		for _, c := range comps {
			if comp, _ := c.(map[string]any); comp != nil && slices.Contains(pt.kinds, strOf(comp["kind"])) {
				if at < 0 {
					at = len(kept)
				}
				continue
			}
			kept = append(kept, c)
		}
		if pt.now != "" {
			if at < 0 { // before the first part the front knows that comes after it, else last
				at = len(kept)
				for i, c := range kept {
					comp, _ := c.(map[string]any)
					if r, known := rank[strOf(comp["kind"])]; known && r > pt.rank {
						at = i
						break
					}
				}
			}
			kept = slices.Insert(kept, at, any(map[string]any{"@type": "NameComponent", "kind": pt.kind, "value": pt.now}))
		}
		comps = kept
	}
	if !changed {
		return
	}
	// The full name follows the parts when it was written from them; a full name that is the person's or the migration's stays.
	full := was.NameFull
	if was.NameFull == "" || was.NameFull == was.FullName() {
		full = now.FullName()
	}
	if name == nil {
		whole := map[string]any{"@type": "Name"}
		if len(comps) > 0 {
			whole["components"] = comps
		}
		if full != "" {
			whole["full"] = full
		}
		if len(whole) > 1 {
			p.put(whole, "name")
		}
		return
	}
	if len(comps) > 0 {
		p.put(comps, "name", "components")
	} else if _, had := name["components"]; had {
		p.drop("name", "components")
	}
	if full != was.NameFull {
		p.nameField(name, "full", full)
	}
}

// nameField writes the full name of a card, in its name object or, if it has none, as the name object.
func (p *cardPatch) nameField(name map[string]any, field, value string) {
	switch {
	case name == nil && value != "":
		p.put(map[string]any{"@type": "Name", field: value}, "name")
	case name != nil && value != "":
		p.put(value, "name", field)
	case name != nil:
		p.drop("name", field)
	}
}

// single writes a text that sits in the first entry of a map that the front reads (a nickname, a title): the entry is changed, taken
// away when it holds nothing else, or added.
func (p *cardPatch) single(prop, field string, pick func(map[string]any) bool, was, now, typ string, extra map[string]any) {
	if was == now {
		return
	}
	var at *entry
	for _, e := range orderedEntries(p.old.obj(prop)) {
		if pick(e.obj) {
			at = &e
			break
		}
	}
	switch {
	case at == nil && now != "":
		e := map[string]any{"@type": typ, field: now}
		maps.Copy(e, extra)
		p.addEntry(prop, e)
	case at == nil:
	case now == "" && !holdsMore(at.obj, "@type", field, "kind"):
		p.drop(prop, at.key)
	case now == "":
		p.drop(prop, at.key, field)
	default:
		p.put(now, prop, at.key, field)
	}
}

// holdsMore says whether an entry has a field other than those named.
func holdsMore(o map[string]any, named ...string) bool {
	for k := range o {
		if !slices.Contains(named, k) {
			return true
		}
	}
	return false
}

// organization writes the company and the department of the first organization.
func (p *cardPatch) organization(was, now mail.Contact) {
	if was.Company == now.Company && was.Service == now.Service {
		return
	}
	es := orderedEntries(p.old.obj("organizations"))
	if len(es) == 0 {
		if now.Company == "" && now.Service == "" {
			return
		}
		e := map[string]any{"@type": "Organization"}
		if now.Company != "" {
			e["name"] = now.Company
		}
		if now.Service != "" {
			e["units"] = []any{map[string]any{"@type": "OrgUnit", "name": now.Service}}
		}
		p.addEntry("organizations", e)
		return
	}
	at := es[0]
	units := slices.Clone(listOf(at.obj["units"]))
	if was.Service != now.Service {
		switch {
		case now.Service == "" && len(units) > 0:
			units = units[1:]
		case now.Service != "" && len(units) > 0:
			u, _ := units[0].(map[string]any)
			u = maps.Clone(u)
			if u == nil {
				u = map[string]any{"@type": "OrgUnit"}
			}
			u["name"] = now.Service
			units[0] = u
		case now.Service != "":
			units = []any{map[string]any{"@type": "OrgUnit", "name": now.Service}}
		}
	}
	if now.Company == "" && len(units) == 0 && !holdsMore(at.obj, "@type", "name", "units") {
		p.drop("organizations", at.key)
		return
	}
	if was.Company != now.Company {
		if now.Company == "" {
			p.drop("organizations", at.key, "name")
		} else {
			p.put(now.Company, "organizations", at.key, "name")
		}
	}
	if was.Service != now.Service {
		if len(units) == 0 {
			p.drop("organizations", at.key, "units")
		} else {
			p.put(units, "organizations", at.key, "units")
		}
	}
}

// notes writes the text of the notes. The front reads them as one text, the notes that have a text one after the other: a text that
// changed goes in the first of them and the others go; a card with none has one added.
func (p *cardPatch) notes(was, now string) {
	if was == now {
		return
	}
	var slots []entry
	for _, e := range orderedEntries(p.old.obj("notes")) {
		if strOf(e.obj["note"]) != "" {
			slots = append(slots, e)
		}
	}
	switch {
	case len(slots) == 0 && now != "":
		p.addEntry("notes", map[string]any{"@type": "Note", "note": now})
	case now == "":
		for _, s := range slots {
			if holdsMore(s.obj, "@type", "note") {
				p.drop("notes", s.key, "note")
			} else {
				p.drop("notes", s.key)
			}
		}
	default:
		p.put(now, "notes", slots[0].key, "note")
		for _, s := range slots[1:] {
			if holdsMore(s.obj, "@type", "note") {
				p.drop("notes", s.key, "note")
			} else {
				p.drop("notes", s.key)
			}
		}
	}
}

// kindFlags are what JSContact says of each of Classic's twelve kinds of phone (RFC 9553, 2.3.3): features, contexts, and for what
// the norm has no word for (a car, a callback, an assistant's) the label, which phoneKind reads back.
var kindFlags = map[string]struct {
	features, contexts []string
	label              string
}{
	"mobilePhone":    {features: []string{"mobile"}},
	"workPhone":      {contexts: []string{"work"}},
	"workFax":        {features: []string{"fax"}, contexts: []string{"work"}},
	"companyPhone":   {features: []string{"main-number"}, contexts: []string{"work"}},
	"homePhone":      {contexts: []string{"private"}},
	"homeFax":        {features: []string{"fax"}, contexts: []string{"private"}},
	"pager":          {features: []string{"pager"}},
	"callbackPhone":  {label: "callback"},
	"assistantPhone": {label: "assistant"},
	"carPhone":       {label: "car"},
	"otherPhone":     {},
	"otherFax":       {features: []string{"fax"}},
}

// The flags that say a kind: the others (a phone that is also a text, a context of billing) are not the front's.
var (
	phoneFeatures = []string{"mobile", "cell", "fax", "pager", "main-number"}
	phoneContexts = []string{"work", "private"}
	phoneLabels   = []string{"car", "callback", "assistant"}
)

// flagged is a map of flags without those named, with those given.
func flagged(have any, drop, add []string) map[string]any {
	out := map[string]any{}
	if m, _ := have.(map[string]any); m != nil {
		maps.Copy(out, m)
	}
	for _, k := range drop {
		delete(out, k)
	}
	for _, k := range add {
		out[k] = true
	}
	return out
}

func phoneEntry(ph mail.Phone) map[string]any {
	k := kindFlags[ph.Kind]
	e := map[string]any{"@type": "Phone", "number": ph.Number}
	if f := flagged(nil, nil, k.features); len(f) > 0 {
		e["features"] = f
	}
	if c := flagged(nil, nil, k.contexts); len(c) > 0 {
		e["contexts"] = c
	}
	if k.label != "" {
		e["label"] = k.label
	}
	return e
}

func changePhone(p *cardPatch, ptr []string, obj map[string]any, was, now mail.Phone) {
	if was.Number != now.Number {
		p.put(now.Number, append(slices.Clone(ptr), "number")...)
	}
	if was.Kind == now.Kind {
		return
	}
	k := kindFlags[now.Kind]
	p.emitSet(obj, ptr, "features", flagged(obj["features"], phoneFeatures, k.features))
	p.emitSet(obj, ptr, "contexts", flagged(obj["contexts"], phoneContexts, k.contexts))
	// What said the old kind in words goes, and what says the new one is written: the vCard's TYPE as the migration kept it too.
	label := strings.ToLower(strings.TrimSpace(strOf(obj["label"])))
	switch {
	case k.label != "":
		p.put(k.label, append(slices.Clone(ptr), "label")...)
	case slices.Contains(phoneLabels, strings.TrimPrefix(label, "x-")):
		p.drop(append(slices.Clone(ptr), "label")...)
	}
	if vp, _ := obj["vCardParams"].(map[string]any); vp != nil {
		if _, has := vp["type"]; has {
			p.drop(append(slices.Clone(ptr), "vCardParams", "type")...)
		}
	}
}

// contextFlags are the contexts of an address or a link of a kind: home is private, work is work.
func contextFlags(kind string) []string {
	switch kind {
	case "home", "homeURL":
		return []string{"private"}
	case "work", "workURL":
		return []string{"work"}
	}
	return nil
}

func addressEntry(a mail.PostalAddress) map[string]any {
	e := map[string]any{"@type": "Address", "components": addressComponents(nil, mail.PostalAddress{}, a)}
	if c := flagged(nil, nil, contextFlags(a.Kind)); len(c) > 0 {
		e["contexts"] = c
	}
	return e
}

// addressComponents are the components of an address once its parts that changed are written: those of the kind replaced, where
// the first was, or added.
func addressComponents(comps []any, was, now mail.PostalAddress) []any {
	type part struct {
		was, now string
		kind     string // "" for the street: all that is not another part
	}
	parts := []part{{was.Street, now.Street, ""}, {was.City, now.City, "locality"}, {was.State, now.State, "region"},
		{was.PostalCode, now.PostalCode, "postcode"}, {was.Country, now.Country, "country"}}
	named := []string{"locality", "region", "postcode", "country", "countryCode", "separator"}
	comps = slices.Clone(comps)
	for _, pt := range parts {
		if pt.was == pt.now {
			continue
		}
		at := -1
		var kept []any
		for _, c := range comps {
			comp, _ := c.(map[string]any)
			k := strOf(comp["kind"])
			if (pt.kind == "" && !slices.Contains(named, k)) || (pt.kind != "" && k == pt.kind) {
				if at < 0 {
					at = len(kept)
				}
				continue
			}
			kept = append(kept, c)
		}
		if pt.now != "" {
			if at < 0 {
				at = len(kept)
			}
			kind := cmp.Or(pt.kind, "name")
			kept = slices.Insert(kept, at, any(map[string]any{"@type": "AddressComponent", "kind": kind, "value": pt.now}))
		}
		comps = kept
	}
	return comps
}

func changeAddress(p *cardPatch, ptr []string, obj map[string]any, was, now mail.PostalAddress) {
	if was.Street != now.Street || was.City != now.City || was.State != now.State || was.PostalCode != now.PostalCode || was.Country != now.Country {
		comps := addressComponents(listOf(obj["components"]), was, now)
		if len(comps) > 0 {
			p.put(comps, append(slices.Clone(ptr), "components")...)
		} else if _, had := obj["components"]; had {
			p.drop(append(slices.Clone(ptr), "components")...)
		}
		if _, had := obj["full"]; had {
			p.drop(append(slices.Clone(ptr), "full")...) // its text is the old address's
		}
	}
	if was.Kind != now.Kind {
		p.emitSet(obj, ptr, "contexts", flagged(obj["contexts"], phoneContexts, contextFlags(now.Kind)))
	}
}

func siteEntry(s mail.Site) map[string]any {
	e := map[string]any{"@type": "Link", "uri": s.URL}
	if c := flagged(nil, nil, contextFlags(s.Kind)); len(c) > 0 {
		e["contexts"] = c
	}
	return e
}

func changeSite(p *cardPatch, ptr []string, obj map[string]any, was, now mail.Site) {
	if was.URL != now.URL {
		p.put(now.URL, append(slices.Clone(ptr), "uri")...)
	}
	if was.Kind != now.Kind {
		p.emitSet(obj, ptr, "contexts", flagged(obj["contexts"], phoneContexts, contextFlags(now.Kind)))
	}
}

// partialDateOf is a date of the front (YYYY-MM-DD, or --MM-DD without the year) as a PartialDate (RFC 9553, 1.4.2); nil for one
// that is not a date.
func partialDateOf(s string) map[string]any {
	d := map[string]any{"@type": "PartialDate"}
	if r, ok := strings.CutPrefix(s, "--"); ok {
		t, err := time.Parse("2006-01-02", "2000-"+r)
		if err != nil {
			return nil
		}
		d["month"], d["day"] = int(t.Month()), t.Day()
		return d
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return nil
	}
	d["year"], d["month"], d["day"] = t.Year(), int(t.Month()), t.Day()
	return d
}

func dateKind(kind string) string {
	if kind == "birthday" {
		return "birth"
	}
	return "wedding"
}

func dateEntry(d mail.ContactDate) map[string]any {
	e := map[string]any{"@type": "Anniversary", "kind": dateKind(d.Kind)}
	if pd := partialDateOf(d.Date); pd != nil {
		e["date"] = pd
	}
	return e
}

func changeDate(p *cardPatch, ptr []string, obj map[string]any, was, now mail.ContactDate) {
	if was.Kind != now.Kind {
		p.put(dateKind(now.Kind), append(slices.Clone(ptr), "kind")...)
	}
	if was.Date != now.Date {
		if pd := partialDateOf(now.Date); pd != nil {
			p.put(pd, append(slices.Clone(ptr), "date")...)
		}
	}
}
