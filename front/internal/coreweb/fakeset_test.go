// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// emailSet plays Email/set of the core (zcs-ng-core, jmapmail: emailset.go) for an update by patch or whole, and a
// destruction, with the refusals it gives: an Email that is not there (notFound), a property that is not keywords or
// mailboxIds, a keyword the format refuses or one too many (invalidProperties, tooManyKeywords), a folder that is not
// there or none left (invalidProperties), a folder the account may not take mail out of (forbidden).
func (f *fakeCore) emailSet(args map[string]any) any {
	updated, notUpdated := map[string]any{}, map[string]any{}
	destroyed, notDestroyed := []string{}, map[string]any{}
	refused := func(m map[string]any, id, typ string, props ...string) {
		r := map[string]any{"type": typ}
		if len(props) > 0 {
			r["properties"] = props
		}
		m[id] = r
	}
	box := func(id string) map[string]any {
		i := slices.IndexFunc(f.Mailboxes, func(b map[string]any) bool { return b["id"] == id })
		if i < 0 {
			return nil
		}
		return f.Mailboxes[i]
	}
	mayRemove := func(e map[string]any) bool {
		boxes, _ := e["mailboxIds"].(map[string]bool)
		for id := range boxes {
			if b := box(id); b != nil {
				if r, _ := b["myRights"].(map[string]bool); r != nil && !r["mayRemoveItems"] {
					return false
				}
			}
		}
		return true
	}
	find := func(id string) map[string]any {
		i := slices.IndexFunc(f.Emails, func(e map[string]any) bool { return e["id"] == id })
		if i < 0 {
			return nil
		}
		return f.Emails[i]
	}
	created, notCreated := map[string]any{}, map[string]any{}
	for _, cid := range sortedKeys(mapOf(args["create"])) {
		obj, _ := mapOf(args["create"])[cid].(map[string]any)
		if e, se := f.draftOf(obj); se != nil {
			notCreated[cid] = se
		} else {
			f.Emails = append(f.Emails, e)
			f.cids[cid] = e["id"].(string)
			created[cid] = map[string]any{"id": e["id"], "blobId": "blob-" + e["id"].(string), "threadId": e["threadId"], "size": 100}
		}
	}
	ups, _ := args["update"].(map[string]any)
	for _, id := range sortedKeys(ups) {
		e := find(id)
		if e == nil {
			refused(notUpdated, id, "notFound")
			continue
		}
		patch, _ := ups[id].(map[string]any)
		kw := map[string]bool{}
		for k, v := range e["keywords"].(map[string]bool) {
			kw[k] = v
		}
		boxes := map[string]bool{}
		for k, v := range e["mailboxIds"].(map[string]bool) {
			boxes[k] = v
		}
		moves := false
		var bad []string
		typ := ""
		for _, p := range sortedKeys(patch) {
			v := patch[p]
			switch {
			case p == "keywords":
				kw = map[string]bool{}
				for k := range v.(map[string]any) {
					kw[k] = true
				}
			case strings.HasPrefix(p, "keywords/"):
				if on, _ := v.(bool); on {
					kw[strings.TrimPrefix(p, "keywords/")] = true
				} else {
					delete(kw, strings.TrimPrefix(p, "keywords/"))
				}
			case p == "mailboxIds":
				boxes, moves = map[string]bool{}, true
				for k := range v.(map[string]any) {
					boxes[k] = true
				}
			case strings.HasPrefix(p, "mailboxIds/"):
				moves = true
				if on, _ := v.(bool); on {
					boxes[strings.TrimPrefix(p, "mailboxIds/")] = true
				} else {
					delete(boxes, strings.TrimPrefix(p, "mailboxIds/"))
				}
			default:
				bad = append(bad, p)
			}
		}
		for k := range kw {
			if k == "" || len(k) > 255 || strings.ContainsAny(k, " (){}[]%*\"\\") {
				bad = append(bad, "keywords")
			}
		}
		if len(kw) > 128 {
			typ = "tooManyKeywords"
		}
		for b := range boxes {
			if box(b) == nil {
				bad = append(bad, "mailboxIds")
			}
		}
		if moves && len(boxes) == 0 {
			bad = append(bad, "mailboxIds")
		}
		switch {
		case typ != "":
			refused(notUpdated, id, typ)
		case len(bad) > 0:
			refused(notUpdated, id, "invalidProperties", bad...)
		case moves && !mayRemove(e):
			refused(notUpdated, id, "forbidden")
		default:
			e["keywords"], e["mailboxIds"] = kw, boxes
			updated[id] = nil
		}
	}
	for _, id := range strs(args["destroy"]) {
		e := find(id)
		switch {
		case e == nil:
			refused(notDestroyed, id, "notFound")
		case !mayRemove(e) || f.NoDestroy:
			refused(notDestroyed, id, "forbidden")
		default:
			f.Emails = slices.DeleteFunc(f.Emails, func(x map[string]any) bool { return x["id"] == id })
			destroyed = append(destroyed, id)
		}
	}
	return map[string]any{"accountId": args["accountId"], "oldState": "s", "newState": "s2", "created": created, "notCreated": notCreated,
		"updated": updated, "notUpdated": notUpdated, "destroyed": destroyed, "notDestroyed": notDestroyed}
}

// draftProperties are what a creation gives (zcs-ng-core, jmapmail: draft.go, emailCreatable); a header:… form is read apart,
// but none of those the properties write.
var draftProperties = []string{"mailboxIds", "keywords", "receivedAt", "messageId", "inReplyTo", "references", "sender", "from", "to",
	"cc", "bcc", "replyTo", "subject", "sentAt", "bodyStructure", "bodyValues", "textBody", "htmlBody", "attachments"}
var propertyFields = []string{"from", "sender", "reply-to", "to", "cc", "bcc", "subject", "date", "message-id", "in-reply-to", "references", "mime-version"}

// draftOf plays the creation of an Email: the properties it knows, the mailboxes that are there, the keywords, the
// addresses, the parts and their values; the Email it makes, or the refusal (invalidProperties with the properties, tooLarge).
func (f *fakeCore) draftOf(obj map[string]any) (map[string]any, map[string]any) {
	bad := func(msg string, props ...string) (map[string]any, map[string]any) {
		return nil, map[string]any{"type": "invalidProperties", "description": msg, "properties": props}
	}
	e := map[string]any{}
	for _, k := range sortedKeys(obj) {
		if h, ok := strings.CutPrefix(k, "header:"); ok {
			if name, _, _ := strings.Cut(strings.ToLower(h), ":"); slices.Contains(propertyFields, name) {
				return bad("a header a property writes", k)
			}
			continue
		}
		if !slices.Contains(draftProperties, k) {
			return bad("not a property to give", k)
		}
	}
	boxes := map[string]bool{}
	for id := range mapOf(obj["mailboxIds"]) {
		if f.folderAt(id) == nil {
			return bad("no such mailbox", "mailboxIds")
		}
		boxes[id] = true
	}
	if len(boxes) == 0 {
		return bad("an Email is in a mailbox", "mailboxIds")
	}
	kw := map[string]bool{}
	for k := range mapOf(obj["keywords"]) {
		if k == "" || strings.ContainsAny(k, " (){}[]%*\"\\") {
			return bad("not a keyword", "keywords")
		}
		kw[k] = true
	}
	for _, name := range []string{"from", "sender", "replyTo", "to", "cc", "bcc"} {
		list, _ := obj[name].([]any)
		for _, a := range list {
			if addr, _ := mapOf(a)["email"].(string); !strings.Contains(addr, "@") {
				return bad("not an address", name)
			}
		}
	}
	// The identifiers of a header of Message-IDs are given without the angle brackets (RFC 8621, 4.1.2.5), and each as
	// msgbuild.CheckID has it: not empty, no space or angle bracket, an « @ ».
	for _, name := range []string{"messageId", "inReplyTo", "references"} {
		list, _ := obj[name].([]any)
		for _, x := range list {
			if id, _ := x.(string); id == "" || len(id) > 900 || strings.ContainsAny(id, " \t\r\n\x00<>") || !strings.Contains(id, "@") {
				return bad("not a message identifier", name)
			}
		}
	}
	values, _ := obj["bodyValues"].(map[string]any)
	var parts int
	var blobs []string
	var walk func(p map[string]any) bool
	walk = func(p map[string]any) bool {
		parts++
		if subs, ok := p["subParts"].([]any); ok {
			for _, sp := range subs {
				if !walk(mapOf(sp)) {
					return false
				}
			}
			return true
		}
		if bid, isBlob := p["blobId"].(string); isBlob {
			if _, text := p["partId"]; text || bid == "" {
				return false
			}
			blobs = append(blobs, bid)
			return true
		}
		id, _ := p["partId"].(string)
		_, has := values[id]
		return id != "" && has
	}
	structure := mapOf(obj["bodyStructure"])
	_, hasText := obj["textBody"]
	_, hasHTML := obj["htmlBody"]
	_, hasFiles := obj["attachments"]
	if hasText || hasHTML || hasFiles {
		// The forms that stand for a structure (RFC 8621, 4.6), which the core builds as msgbuild.FromBodies does: the images an HTML
		// names by their cid with it as related, the files after as mixed.
		if structure != nil {
			return bad("bodyStructure, or the forms that stand for it", "bodyStructure", "textBody", "htmlBody", "attachments")
		}
		var msg string
		if structure, msg = fromBodies(obj); msg != "" {
			return bad(msg, "textBody", "htmlBody", "attachments")
		}
	}
	if structure == nil || !walk(structure) {
		return bad("a part of the body has no value", "bodyStructure")
	}
	if parts > 256 {
		return bad("more parts than a creation takes", "bodyStructure")
	}
	// The blobs the parts take: the account's uploads, its messages whole or a part of one (blobNotFound with each that is
	// not, tooLarge over the octets a message takes: zcs-ng-core, jmapmail: draft.go, readBlobs).
	var missing []string
	var total int64
	for _, b := range blobs {
		if n, ok := f.blobSize(b); ok {
			total += n
		} else {
			missing = append(missing, b)
		}
	}
	if len(missing) > 0 {
		return nil, map[string]any{"type": "blobNotFound", "description": "blobs the account cannot read", "notFound": missing}
	}
	if total > f.maxUpload() {
		return nil, map[string]any{"type": "tooLarge", "description": "more octets of blobs than maxSizeAttachmentsPerEmail"}
	}
	f.made++
	id := "mk" + strconv.Itoa(f.made)
	e = map[string]any{"id": id, "threadId": "tk" + strconv.Itoa(f.made), "mailboxIds": boxes, "keywords": kw, "receivedAt": "2026-12-20T10:00:00Z",
		"messageId": []string{id + "@example.org"}, "preview": ""}
	for _, k := range sortedKeys(obj) {
		if k != "mailboxIds" && k != "keywords" && k != "textBody" && k != "htmlBody" && k != "attachments" {
			e[k] = obj[k]
		}
	}
	e["bodyStructure"] = structure
	return e, nil
}

func (f *fakeCore) folderAt(id string) map[string]any {
	i := slices.IndexFunc(f.Mailboxes, func(b map[string]any) bool { return b["id"] == id })
	if i < 0 {
		return nil
	}
	return f.Mailboxes[i]
}

func sortedKeys(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// mailboxSet plays Mailbox/set of the core (jmapmail: mailboxset.go): create, update (name, parentId, sortOrder,
// isSubscribed), destroy with onDestroyRemoveEmails, and what it refuses: a property that is not one (invalidProperties), a
// name that is not one or is taken in the place, a folder under itself or under a folder that is not there (parentId), a
// folder with a role that is renamed, moved or removed (forbidden), one with folders under it (mailboxHasChild) or with
// messages without onDestroyRemoveEmails (mailboxHasEmail).
func (f *fakeCore) mailboxSet(args map[string]any) any {
	created, notCreated := map[string]any{}, map[string]any{}
	updated, notUpdated := map[string]any{}, map[string]any{}
	destroyed, notDestroyed := []string{}, map[string]any{}
	refused := func(m map[string]any, id, typ, text string, props ...string) {
		r := map[string]any{"type": typ, "description": text}
		if len(props) > 0 {
			r["properties"] = props
		}
		m[id] = r
	}
	at := func(id string) int {
		return slices.IndexFunc(f.Mailboxes, func(b map[string]any) bool { return b["id"] == id })
	}
	parentOf := func(b map[string]any) any { return b["parentId"] }
	taken := func(name string, parent any, except string) bool {
		return slices.ContainsFunc(f.Mailboxes, func(b map[string]any) bool {
			return b["id"] != except && b["name"] == name && parentOf(b) == parent
		})
	}
	under := func(id, ancestor string) bool { // id is ancestor, or below it
		for cur := id; cur != ""; {
			if cur == ancestor {
				return true
			}
			i := at(cur)
			if i < 0 {
				return false
			}
			p, _ := f.Mailboxes[i]["parentId"].(string)
			cur = p
		}
		return false
	}
	roleTaken := func(r any) bool {
		role, _ := r.(string)
		return role != "" && slices.ContainsFunc(f.Mailboxes, func(b map[string]any) bool { return b["role"] == role })
	}
	validName := func(n string) bool { return n != "" && !strings.ContainsAny(n, "/\x00") && len(n) <= 255 }
	for _, cid := range sortedKeys(mapOf(args["create"])) {
		obj := mapOf(args["create"])[cid].(map[string]any)
		name, _ := obj["name"].(string)
		var parent any = obj["parentId"]
		switch {
		case !validName(name):
			refused(notCreated, cid, "invalidProperties", "not a folder name", "name")
		case parent != nil && at(parent.(string)) < 0:
			refused(notCreated, cid, "invalidProperties", "no such folder", "parentId")
		case taken(name, parent, ""):
			refused(notCreated, cid, "invalidProperties", "a folder of that name is there already", "name")
		case roleTaken(obj["role"]):
			refused(notCreated, cid, "invalidProperties", "a folder has that role already", "role")
		default:
			id := "u-new" + strconv.Itoa(len(f.Mailboxes))
			order := 10 // the core gives a new folder 10, above those of the system (1 to 7)
			if n, ok := obj["sortOrder"].(float64); ok {
				order = int(n)
			}
			role, _ := obj["role"].(string)
			b := box(id, name, nil, role, order, 0, 0)
			b["parentId"] = parent
			f.Mailboxes = append(f.Mailboxes, b)
			created[cid] = map[string]any{"id": id}
		}
	}
	for _, id := range sortedKeys(mapOf(args["update"])) {
		i := at(id)
		if i < 0 {
			refused(notUpdated, id, "notFound", "")
			continue
		}
		b := f.Mailboxes[i]
		patch := mapOf(args["update"])[id].(map[string]any)
		var bad []string
		for _, k := range sortedKeys(patch) {
			if !slices.Contains([]string{"name", "parentId", "sortOrder", "isSubscribed"}, k) {
				bad = append(bad, k)
			}
		}
		if len(bad) > 0 {
			refused(notUpdated, id, "invalidProperties", "", bad...)
			continue
		}
		name, hasName := patch["name"].(string)
		parent, hasParent := patch["parentId"]
		if !hasName {
			name, _ = b["name"].(string)
		}
		if !hasParent {
			parent = b["parentId"]
		}
		switch {
		case (hasName || hasParent) && b["role"] != nil:
			refused(notUpdated, id, "forbidden", "a folder with a role is not renamed or moved")
		case hasName && !validName(name):
			refused(notUpdated, id, "invalidProperties", "not a folder name", "name")
		case hasParent && parent != nil && (at(parent.(string)) < 0 || under(parent.(string), id)):
			refused(notUpdated, id, "invalidProperties", "a folder under itself or not there", "parentId")
		case (hasName || hasParent) && taken(name, parent, id):
			refused(notUpdated, id, "invalidProperties", "a folder of that name is there already", "name")
		default:
			for k, v := range patch {
				b[k] = v
			}
			updated[id] = nil
		}
	}
	remove, _ := args["onDestroyRemoveEmails"].(bool)
	for _, id := range strs(args["destroy"]) {
		i := at(id)
		if i < 0 {
			refused(notDestroyed, id, "notFound", "")
			continue
		}
		in := func(e map[string]any) bool { return e["mailboxIds"].(map[string]bool)[id] }
		switch {
		case f.Mailboxes[i]["role"] != nil:
			refused(notDestroyed, id, "forbidden", "a folder with a role is not removed")
		case slices.ContainsFunc(f.Mailboxes, func(b map[string]any) bool { return b["parentId"] == id }):
			refused(notDestroyed, id, "mailboxHasChild", "the folder has folders under it")
		case !remove && slices.ContainsFunc(f.Emails, in):
			refused(notDestroyed, id, "mailboxHasEmail", "the folder holds messages")
		default:
			var keep []map[string]any
			for _, e := range f.Emails {
				if in(e) {
					boxes := e["mailboxIds"].(map[string]bool)
					delete(boxes, id)
					if len(boxes) == 0 {
						continue // left in no folder: destroyed
					}
				}
				keep = append(keep, e)
			}
			f.Emails = keep
			f.Mailboxes = slices.Delete(f.Mailboxes, i, i+1)
			destroyed = append(destroyed, id)
		}
	}
	return map[string]any{"accountId": args["accountId"], "oldState": "s", "newState": "s2", "created": created, "notCreated": notCreated,
		"updated": updated, "notUpdated": notUpdated, "destroyed": destroyed, "notDestroyed": notDestroyed}
}

func mapOf(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// fromBodies is msgbuild.FromBodies on the forms of a creation: the structure they stand for, or what is wrong with them.
func fromBodies(obj map[string]any) (map[string]any, string) {
	one := func(key, typ string) (map[string]any, string) {
		list, ok := obj[key].([]any)
		if !ok {
			return nil, ""
		}
		if len(list) != 1 {
			return nil, key + ": one part"
		}
		p := mapOf(list[0])
		if t, _ := p["type"].(string); t != "" && !strings.EqualFold(t, typ) {
			return nil, key + ": a part of type " + typ
		}
		return p, ""
	}
	text, msg := one("textBody", "text/plain")
	if msg != "" {
		return nil, msg
	}
	html, msg := one("htmlBody", "text/html")
	if msg != "" {
		return nil, msg
	}
	var inline, attached []any
	files, _ := obj["attachments"].([]any)
	for _, x := range files {
		a := mapOf(x)
		if _, text := a["partId"]; text || a["blobId"] == nil {
			return nil, "attachments: a part is a blob"
		}
		if cid, _ := a["cid"].(string); html != nil && cid != "" && !strings.EqualFold(fmt.Sprint(a["disposition"]), "attachment") {
			inline = append(inline, a)
		} else {
			attached = append(attached, a)
		}
	}
	var body map[string]any
	var htmlPart map[string]any
	if html != nil {
		htmlPart = html
		if len(inline) > 0 {
			htmlPart = map[string]any{"type": "multipart/related", "subParts": append([]any{html}, inline...)}
		}
	}
	switch {
	case text != nil && htmlPart != nil:
		body = map[string]any{"type": "multipart/alternative", "subParts": []any{text, htmlPart}}
	case text != nil:
		body = text
	case htmlPart != nil:
		body = htmlPart
	}
	if len(attached) == 0 {
		return body, ""
	}
	if body == nil {
		if len(attached) == 1 {
			return mapOf(attached[0]), ""
		}
		return map[string]any{"type": "multipart/mixed", "subParts": attached}, ""
	}
	return map[string]any{"type": "multipart/mixed", "subParts": append([]any{body}, attached...)}, ""
}
