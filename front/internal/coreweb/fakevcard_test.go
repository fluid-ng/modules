// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// What the fake plays of the core's vCard files (zcs-ng-core, jmapcontacts/vcardfile.go): ContactCard/parse reads blobs of the user's own
// uploads as vCard files, 3.0 or 4.0, a list of cards for each, none written; a blob is notParsable when it is no vCard, holds none, more
// than 10 000 cards, more than 8 MiB, or a card that ContactCard/set would refuse for its size. ContactCard/export writes the cards of an
// address book the user reads as a blob of its own.

const (
	fakeMaxParseOctets = 8 << 20
	fakeMaxParseCards  = 10000
)

// fakeCardOfVCard reads the properties of one vCard that the fake knows, as JSContact (RFC 9553).
func fakeCardOfVCard(text string) (map[string]any, bool) {
	var version string
	card := map[string]any{"@type": "Card", "version": "1.0", "kind": "individual", "id": nil, "addressBookIds": nil}
	emails, phones, orgs, notes, members := map[string]any{}, map[string]any{}, map[string]any{}, map[string]any{}, map[string]any{}
	media := map[string]any{}
	text = strings.NewReplacer("\r\n ", "", "\n ", "").Replace(text) // folded lines
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		prop, params, _ := strings.Cut(name, ";")
		n := func(m map[string]any) string { return fmt.Sprintf("k%d", len(m)+1) }
		switch strings.ToUpper(prop) {
		case "VERSION":
			version = value
		case "UID":
			card["uid"] = value
		case "FN":
			card["name"] = map[string]any{"full": value}
		case "N":
			parts := strings.Split(value, ";")
			var comps []any
			if len(parts) > 0 && parts[0] != "" {
				comps = append(comps, map[string]any{"kind": "surname", "value": parts[0]})
			}
			if len(parts) > 1 && parts[1] != "" {
				comps = append(comps, map[string]any{"kind": "given", "value": parts[1]})
			}
			name := jobj(card["name"])
			if name == nil {
				name = map[string]any{}
			}
			name["components"] = comps
			card["name"] = name
		case "EMAIL":
			emails[n(emails)] = map[string]any{"address": value}
		case "TEL":
			phones[n(phones)] = map[string]any{"number": value}
		case "ORG":
			orgs[n(orgs)] = map[string]any{"name": strings.Split(value, ";")[0]}
		case "NOTE":
			notes[n(notes)] = map[string]any{"note": value}
		case "PHOTO":
			if strings.Contains(strings.ToUpper(params), "ENCODING=B") {
				media[n(media)] = map[string]any{"kind": "photo", "uri": "data:image/jpeg;base64," + value}
			}
		case "X-ADDRESSBOOKSERVER-KIND":
			if strings.EqualFold(value, "group") {
				card["kind"] = "group"
			}
		case "MEMBER":
			members[strings.TrimPrefix(value, "urn:uuid:")] = true
		}
	}
	if version != "3.0" && version != "4.0" {
		return nil, false
	}
	for k, m := range map[string]map[string]any{"emails": emails, "phones": phones, "organizations": orgs, "notes": notes, "media": media, "members": members} {
		if len(m) > 0 {
			card[k] = m
		}
	}
	return card, true
}

// cardParse plays ContactCard/parse.
func (f *fakeCore) cardParse(args map[string]any) map[string]any {
	if f.DropAtParse {
		f.Uploads = map[string]fakeUpload{}
	}
	parsed, notParsable, notFound := map[string]any{}, []string{}, []string{}
	for _, id := range strs(args["blobIds"]) {
		u, ok := f.Uploads[id]
		if !ok {
			notFound = append(notFound, id)
			continue
		}
		blocks := mail.SplitVCard(u.Data)
		var cards []map[string]any
		bad := len(u.Data) > fakeMaxParseOctets || len(blocks) == 0 || len(blocks) > fakeMaxParseCards
		for _, b := range blocks {
			c, ok := fakeCardOfVCard(b)
			if !ok {
				bad = true
				break
			}
			if j, _ := jsonSize(c); j > maxVCardSize { // a card that ContactCard/set would refuse for its size refuses the whole file
				bad = true
				break
			}
			cards = append(cards, c)
		}
		if bad {
			notParsable = append(notParsable, id)
			continue
		}
		parsed[id] = cards
	}
	out := map[string]any{"accountId": args["accountId"], "parsed": nil, "notParsable": nil, "notFound": nil}
	if len(parsed) > 0 {
		out["parsed"] = parsed
	}
	if len(notParsable) > 0 {
		out["notParsable"] = notParsable
	}
	if len(notFound) > 0 {
		out["notFound"] = notFound
	}
	return out
}

func jsonSize(c map[string]any) (int, error) {
	b, err := json.Marshal(c)
	return len(b), err
}

// vcardOf writes a card as a vCard, in a version.
func fakeVCardOf(c map[string]any, version string) string {
	var b strings.Builder
	b.WriteString("BEGIN:VCARD\r\nVERSION:" + version + "\r\nUID:" + jstr(c["uid"]) + "\r\n")
	name := jobj(c["name"])
	fn := jstr(name["full"])
	var family, given string
	comps, _ := name["components"].([]any)
	for _, x := range comps {
		switch k := jobj(x); jstr(k["kind"]) {
		case "surname":
			family = jstr(k["value"])
		case "given":
			given = jstr(k["value"])
		}
	}
	b.WriteString("FN:" + fn + "\r\nN:" + family + ";" + given + ";;;\r\n")
	for _, k := range mapKeys(jobj(c["emails"])) {
		b.WriteString("EMAIL:" + jstr(jobj(jobj(c["emails"])[k])["address"]) + "\r\n")
	}
	for _, k := range mapKeys(jobj(c["phones"])) {
		b.WriteString("TEL:" + jstr(jobj(jobj(c["phones"])[k])["number"]) + "\r\n")
	}
	b.WriteString("END:VCARD\r\n")
	return b.String()
}

// cardExport plays ContactCard/export: the cards of an address book the user reads, as one blob of its own.
func (f *fakeCore) cardExport(args map[string]any) map[string]any {
	version := "4.0"
	if v, ok := args["version"].(string); ok {
		version = v
	}
	f.Exports = append(f.Exports, args)
	book, _ := args["addressBookId"].(string)
	var out strings.Builder
	var written []string
	for _, c := range f.Cards {
		if jobj(c["addressBookIds"])[book] == true {
			out.WriteString(fakeVCardOf(c, version))
			written = append(written, jstr(c["id"]))
		}
	}
	// An upload of the user's own account, whichever account the book is in.
	if f.Uploads == nil {
		f.Uploads = map[string]fakeUpload{}
	}
	id := fmt.Sprintf("ex-%d", len(f.Exports))
	f.Uploads[id] = fakeUpload{Type: "text/vcard; charset=utf-8", Data: out.String()}
	return map[string]any{"accountId": args["accountId"], "blobId": id, "type": "text/vcard; charset=utf-8", "size": out.Len(),
		"ids": slices.Clone(written), "notFound": nil}
}
