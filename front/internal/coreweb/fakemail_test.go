// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// resolveRefs replaces each "#name" argument by what the earlier answer says at its path (RFC 8620, 3.7): "*" walks a
// list.
func resolveRefs(args map[string]any, results map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range args {
		if !strings.HasPrefix(k, "#") {
			out[k] = v
			continue
		}
		r := v.(map[string]any)
		out[strings.TrimPrefix(k, "#")] = walk(results[r["resultOf"].(string)], strings.Split(strings.TrimPrefix(r["path"].(string), "/"), "/"))
	}
	return out
}

func walk(v any, path []string) any {
	if len(path) == 0 {
		return v
	}
	switch x := v.(type) {
	case map[string]any:
		return walk(x[path[0]], path[1:])
	case []any:
		if path[0] != "*" {
			return nil
		}
		var out []any
		for _, e := range x {
			switch w := walk(e, path[1:]).(type) {
			case []any:
				out = append(out, w...)
			default:
				out = append(out, w)
			}
		}
		return out
	}
	return nil
}

func strs(v any) []string {
	var out []string
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		for _, e := range x {
			out = append(out, e.(string))
		}
	}
	return out
}

// matches says whether an Email satisfies a filter condition of Email/query.
func matches(e map[string]any, c map[string]any) bool {
	if op, _ := c["operator"].(string); op != "" {
		subs, _ := c["conditions"].([]any)
		switch op {
		case "NOT":
			return !matches(e, subs[0].(map[string]any))
		case "OR":
			for _, sub := range subs {
				if matches(e, sub.(map[string]any)) {
					return true
				}
			}
			return false
		}
		for _, sub := range subs {
			if !matches(e, sub.(map[string]any)) {
				return false
			}
		}
		return true
	}
	// Text conditions: the words are found in the fields, without the case.
	has := func(field, word string) bool {
		var text string
		switch v := e[field].(type) {
		case string:
			text = v
		case []map[string]any:
			for _, a := range v {
				text += fmt.Sprint(a["name"], " ", a["email"], " ")
			}
		}
		return strings.Contains(strings.ToLower(text), strings.ToLower(word))
	}
	for k, fields := range map[string][]string{"from": {"from"}, "to": {"to"}, "cc": {"cc"}, "bcc": {"bcc"}, "subject": {"subject"}, "text": {"subject", "from", "to", "preview"}} {
		if w, ok := c[k].(string); ok {
			found := false
			for _, f := range fields {
				found = found || has(f, w)
			}
			if !found {
				return false
			}
		}
	}
	// A header condition (RFC 8621, 4.4.1) on the Message-ID, as the core keeps it: without the angle brackets, found as a
	// LIKE is, so that an exact comparison is the front's to make.
	if h := strs(c["header"]); len(h) > 0 {
		if !strings.EqualFold(h[0], "Message-ID") {
			return false
		}
		found := len(h) == 1
		var ids []string
		switch v := e["messageId"].(type) {
		case []string:
			ids = v
		case []any:
			ids = strs(v)
		}
		for _, id := range ids {
			found = found || len(h) > 1 && strings.Contains(strings.ToLower(id), strings.ToLower(strings.Trim(h[1], "<> \t")))
		}
		if !found {
			return false
		}
	}
	if _, ok := c["inMailboxOtherThan"]; ok {
		ids := strs(c["inMailboxOtherThan"])
		boxes, _ := e["mailboxIds"].(map[string]bool)
		other := false
		for b := range boxes {
			other = other || !slices.Contains(ids, b)
		}
		if !other {
			return false
		}
	}
	if v, ok := c["after"].(string); ok && e["receivedAt"].(string) < v {
		return false
	}
	if v, ok := c["before"].(string); ok && e["receivedAt"].(string) >= v {
		return false
	}
	if v, ok := c["minSize"].(float64); ok && float64(e["size"].(int)) < v {
		return false
	}
	if v, ok := c["maxSize"].(float64); ok && float64(e["size"].(int)) >= v {
		return false
	}
	kw, _ := e["keywords"].(map[string]bool)
	if v, ok := c["inMailbox"].(string); ok {
		boxes, _ := e["mailboxIds"].(map[string]bool)
		if !boxes[v] {
			return false
		}
	}
	if v, ok := c["hasKeyword"].(string); ok && !kw[v] {
		return false
	}
	if v, ok := c["notKeyword"].(string); ok && kw[v] {
		return false
	}
	if v, ok := c["hasAttachment"].(bool); ok && e["hasAttachment"] != v {
		return false
	}
	return true
}

// mailMethod plays Email/query, Email/get and Thread/get over f.Emails.
func (f *fakeCore) mailMethod(name string, args map[string]any) (any, bool) {
	switch name {
	case "Email/query":
		filter, _ := args["filter"].(map[string]any)
		var hit []map[string]any
		for _, e := range f.Emails {
			if filter == nil || matches(e, filter) {
				hit = append(hit, e)
			}
		}
		sort.SliceStable(hit, func(i, j int) bool { return hit[i]["receivedAt"].(string) > hit[j]["receivedAt"].(string) })
		if collapse, _ := args["collapseThreads"].(bool); collapse {
			seen := map[string]bool{}
			var one []map[string]any
			for _, e := range hit {
				if t := e["threadId"].(string); !seen[t] {
					seen[t] = true
					one = append(one, e)
				}
			}
			hit = one
		}
		pos, _ := args["position"].(float64)
		lim, _ := args["limit"].(float64)
		var ids []string
		for i, e := range hit {
			if i >= int(pos) && (lim == 0 || len(ids) < int(lim)) {
				ids = append(ids, e["id"].(string))
			}
		}
		return map[string]any{"accountId": args["accountId"], "queryState": "q", "ids": ids, "position": int(pos), "total": len(hit)}, true
	case "Email/get":
		props := strs(args["properties"])
		var list []map[string]any
		notFound := []string{}
		for _, id := range strs(args["ids"]) {
			i := slices.IndexFunc(f.Emails, func(e map[string]any) bool { return e["id"] == id })
			if i < 0 {
				notFound = append(notFound, id)
				continue
			}
			out := map[string]any{"id": id}
			for _, p := range props {
				if v, ok := f.Emails[i][p]; ok {
					out[p] = v
				}
			}
			// The bodies are those asked for, cut at maxBodyValueBytes as the core cuts them.
			if bv, ok := out["bodyValues"].(map[string]any); ok {
				cut := map[string]any{}
				max, _ := args["maxBodyValueBytes"].(float64)
				for k, v := range bv {
					val := v.(map[string]any)
					text, _ := val["value"].(string)
					if max > 0 && len(text) > int(max) {
						val = map[string]any{"value": text[:int(max)], "isTruncated": true}
					}
					cut[k] = val
				}
				out["bodyValues"] = cut
			}
			list = append(list, out)
		}
		return map[string]any{"accountId": args["accountId"], "state": "s", "list": list, "notFound": notFound}, true
	case "Email/set":
		return f.emailSet(args), true
	case "Thread/get":
		var list []map[string]any
		for _, id := range strs(args["ids"]) {
			var ids []string
			var es []map[string]any
			for _, e := range f.Emails {
				if e["threadId"] == id {
					es = append(es, e)
				}
			}
			sort.SliceStable(es, func(i, j int) bool { return es[i]["receivedAt"].(string) < es[j]["receivedAt"].(string) })
			for _, e := range es {
				ids = append(ids, e["id"].(string))
			}
			if len(ids) > 0 {
				list = append(list, map[string]any{"id": id, "emailIds": ids})
			}
		}
		return map[string]any{"accountId": args["accountId"], "state": "s", "list": list, "notFound": []string{}}, true
	}
	return nil, false
}

func (f *fakeCore) maxSet() int {
	if f.MaxSet > 0 {
		return f.MaxSet
	}
	return 500
}

func (f *fakeCore) maxGet() int {
	if f.MaxGet > 0 {
		return f.MaxGet
	}
	return 500
}

// The properties the core knows (zcs-ng-core, jmapmail: emailProperties and emailBodyProperties, mailboxProperties,
// identityProperties).
var coreProperties = map[string][]string{
	"Email/get": {"id", "blobId", "threadId", "mailboxIds", "keywords", "size", "receivedAt", "messageId", "inReplyTo", "references",
		"sender", "from", "to", "cc", "bcc", "replyTo", "subject", "sentAt", "hasAttachment", "preview",
		"bodyStructure", "bodyValues", "textBody", "htmlBody", "attachments", "headers"},
	"Mailbox/get": {"id", "name", "parentId", "role", "sortOrder", "totalEmails", "unreadEmails", "totalThreads", "unreadThreads",
		"myRights", "isSubscribed", "shareWith", "shareWithDomain"},
	"AddressBook/get": {"id", "name", "description", "sortOrder", "isDefault", "isSubscribed", "shareWith", "shareWithDomain", "myRights"},
	"ContactCard/get": {"id", "addressBookIds", "@type", "version", "uid", "created", "updated", "vCardProps", "kind", "language", "prodId",
		"name", "speakToAs", "nicknames", "organizations", "titles", "emails", "onlineServices", "phones", "preferredLanguages", "calendars",
		"schedulingAddresses", "addresses", "cryptoKeys", "directories", "links", "media", "anniversaries", "notes", "personalInfo",
		"relatedTo", "localizations", "members", "keywords"},
	"Identity/get": {"id", "name", "email", "replyTo", "bcc", "textSignature", "htmlSignature", "mayDelete"},
}

// refuses plays what the core answers with an error for a get it will not make.
func (f *fakeCore) refuses(name string, args map[string]any) (typ, text string) {
	if f.Calendars != nil {
		if typ, text := f.calendarRefuses(name, args); typ != "" {
			return typ, text
		}
	}
	if known, ok := coreProperties[name]; ok {
		for _, p := range strs(args["properties"]) {
			if !slices.Contains(known, p) {
				return "invalidArguments", "unknown property " + p
			}
		}
	}
	if (name == "AddressBook/set" || name == "Mailbox/set" || name == "Calendar/set") && f.staleShare(name, args) {
		return "stateMismatch", ""
	}
	// The sharing of a folder, and the domain's row, are under the core's own capability.
	if (name == "Mailbox/get" || name == "AddressBook/get") && !f.Sharing {
		for _, p := range strs(args["properties"]) {
			if p == "shareWithDomain" || (name == "Mailbox/get" && p == "shareWith") {
				return "invalidArguments", "unknown property " + p
			}
		}
	}
	// An Email/set that asks for a state that is not the account's refuses the whole call.
	if st, ok := args["ifInState"].(string); ok && name == "Email/set" && st != "s" {
		return "stateMismatch", ""
	}
	if name == "ContactCard/set" && f.SetFailsAt > 0 && f.Called[name] == f.SetFailsAt {
		return "serverFail", ""
	}
	if name == "ContactCard/export" {
		book, hasBook := args["addressBookId"].(string)
		if hasBook == (args["ids"] != nil) {
			return "invalidArguments", "exactly one of addressBookId and ids is given"
		}
		if v, ok := args["version"].(string); ok && v != "3.0" && v != "4.0" {
			return "invalidArguments", `version is null, "3.0" or "4.0"`
		}
		if hasBook && !slices.ContainsFunc(f.Books, func(b map[string]any) bool { return b["id"] == book }) {
			return "invalidArguments", "addressBookId names no address book the user reads"
		}
		if f.ExportFull {
			return "overQuota", "the user's uploads waiting for a message are over what it may keep"
		}
	}
	if name == "CalendarEvent/export" {
		cal, hasCal := args["calendarId"].(string)
		if hasCal == (args["ids"] != nil) {
			return "invalidArguments", "exactly one of calendarId and ids is given"
		}
		if hasCal && !slices.ContainsFunc(f.Calendars, func(c map[string]any) bool { return c["id"] == cal }) {
			return "invalidArguments", "calendarId names no calendar the user reads"
		}
		if f.ExportTooLarge {
			return "requestTooLarge", ""
		}
		if f.ExportFull && len(f.eventsOfCalendar(cal)) > 0 {
			return "overQuota", "the user's uploads waiting for a message are over what it may keep"
		}
	}
	if name == "ContactCard/set" {
		if n := len(jobj(args["create"])) + len(jobj(args["update"])) + len(strs(args["destroy"])); n > f.maxSet() {
			return "requestTooLarge", ""
		}
		if args["ifInState"] != nil && f.StaleSets > 0 {
			f.StaleSets--
			return "stateMismatch", ""
		}
	}
	if name == "ContactCard/query" {
		if f, _ := args["filter"].(map[string]any); f != nil && filterNodes(f) > 1024 {
			return "unsupportedFilter", "a filter has 1024 operators and conditions at most"
		}
	}
	if name == "Email/query" {
		// The bounds of the core's filter (zcs-ng-core, jmapmail: search.go and email.go): 32 words and phrases of text,
		// body and subject over the whole filter, 1024 bytes in each text, 1024 nodes. Each is an unsupportedFilter.
		if f, _ := args["filter"].(map[string]any); f != nil {
			terms, nodes, long := textTerms(f)
			if terms > 32 || nodes > 1024 || long {
				return "unsupportedFilter", "the filter is beyond the bounds of the search"
			}
		}
	}
	// Without ids, Principal/get gives the whole directory, or requestTooLarge beyond maxObjectsInGet.
	if name == "Principal/get" && args["ids"] == nil && len(f.Shared)+1 > f.maxGet() {
		return "requestTooLarge", ""
	}
	if strings.HasSuffix(name, "/get") && len(strs(args["ids"])) > f.maxGet() {
		return "requestTooLarge", ""
	}
	return "", ""
}

// textTerms counts the words and phrases of the text, body and subject conditions of a filter, its nodes, and whether a
// text is longer than 1024 bytes.
func textTerms(c map[string]any) (terms, nodes int, long bool) {
	nodes = 1
	for _, k := range []string{"text", "body", "subject"} {
		if v, ok := c[k].(string); ok {
			terms += len(mail.QueryWords(v))
			long = long || len(v) > 1024
		}
	}
	if subs, ok := c["conditions"].([]any); ok {
		for _, x := range subs {
			t, n, l := textTerms(x.(map[string]any))
			terms, nodes, long = terms+t, nodes+n, long || l
		}
	}
	return terms, nodes, long
}

// download plays /jmap/download/{accountId}/{blobId}/{name}?type={type} (RFC 8620, 6.2): the blob, as a file.
func (f *fakeCore) download(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer tok-a" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	segs := strings.Split(strings.TrimPrefix(r.URL.EscapedPath(), "/jmap/download/"), "/")
	f.mu.Lock()
	blobs := f.Blobs
	if sh := f.Shared[segs[0]]; sh != nil {
		blobs = sh.Blobs
	}
	body, ok := blobs[segs[1]]
	if u, k := f.Uploads[segs[1]]; !ok && k && segs[0] == "A1" {
		body, ok = u.Data, true // an upload of the account, as an export gives
	}
	f.Downloads = append(f.Downloads, r.URL.EscapedPath()+"?"+r.URL.RawQuery)
	f.mu.Unlock()
	if len(segs) != 3 || (segs[0] != "A1" && f.Shared[segs[0]] == nil) || !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", r.URL.Query().Get("type"))
	w.Write([]byte(body))
}

// stateID is the state of the account as the core numbers its events: all its types and their states, in order.
func (f *fakeCore) stateID() string {
	if f.StateID == "" {
		return "Email:s1,Mailbox:s1,Thread:s1"
	}
	return f.StateID
}

// eventSource plays /jmap/eventsource (RFC 8620, 7.3) as the core does: a client that gives back an id that is not the
// state of the account is told at once (closeafter=state: and the stream closes); with the state it holds, it hears what the
// test wrote (a ping, say), and the stream closes; with no id it is told nothing.
func (f *fakeCore) eventSource(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer tok-a" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	f.mu.Lock()
	last := r.Header.Get("Last-Event-ID")
	f.Sources = append(f.Sources, r.URL.RawQuery+" | "+last)
	events, full, state := f.Events, f.SourcesFull, f.stateID()
	f.mu.Unlock()
	if full {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(`{"type":"about:blank","detail":"too many event sources open for the account"}`))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	if last != "" && last != state {
		fmt.Fprintf(w, "event: state\ndata: {\"@type\":\"StateChange\",\"changed\":{\"A1\":{\"Email\":\"s2\"}}}\nid: %s\n\n", state)
		return
	}
	w.Write([]byte(events))
}

// maxCalls is the bound of the core on the calls of one request.
func (f *fakeCore) maxCalls() int {
	if f.MaxCalls > 0 {
		return f.MaxCalls
	}
	return 64
}
