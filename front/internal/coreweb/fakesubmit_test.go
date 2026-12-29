// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// submissionSet plays EmailSubmission/set as the core does (zcs-ng-core, jmapmail: submission.go): what a creation names, the
// identity and the message, the message's From and Sender against the identity, the recipients and the limits of sending,
// and, after the call, the Email/set of onSuccessUpdateEmail, answered under the call's identifier.
func (f *fakeCore) submissionSet(args map[string]any) (any, any) {
	created, notCreated := map[string]any{}, map[string]any{}
	refuse := func(cid, typ, text string, props ...string) {
		r := map[string]any{"type": typ, "description": text}
		if len(props) > 0 {
			r["properties"] = props
		}
		notCreated[cid] = r
	}
	resolve := func(ref string) string {
		if id, ok := f.cids[strings.TrimPrefix(ref, "#")]; ok && strings.HasPrefix(ref, "#") {
			return id
		}
		return ref
	}
	emails := func(e map[string]any, name string) []string {
		var out []string
		list, _ := e[name].([]any)
		for _, a := range list {
			out = append(out, mapOf(a)["email"].(string))
		}
		return out
	}
	maxRcpt, maxDay := f.MaxRcpt, f.MaxDay
	if maxRcpt == 0 {
		maxRcpt = 100
	}
	if maxDay == 0 {
		maxDay = 1000
	}
	done := map[string]string{} // submission creation id -> its Email
	for _, cid := range sortedKeys(mapOf(args["create"])) {
		obj := mapOf(mapOf(args["create"])[cid])
		var bad []string
		for k := range obj {
			if k != "identityId" && k != "emailId" && k != "envelope" {
				bad = append(bad, k)
			}
		}
		if len(bad) > 0 {
			slices.Sort(bad)
			refuse(cid, "invalidProperties", "", bad...)
			continue
		}
		var identity map[string]any
		for _, i := range f.Identities {
			if i["id"] == obj["identityId"] {
				identity = i
			}
		}
		if identity == nil {
			refuse(cid, "invalidProperties", "no such identity", "identityId")
			continue
		}
		emailID, _ := obj["emailId"].(string)
		var e map[string]any
		for _, x := range f.Emails {
			if x["id"] == resolve(emailID) {
				e = x
			}
		}
		if e == nil {
			refuse(cid, "invalidProperties", "no such email", "emailId")
			continue
		}
		me := identity["email"].(string)
		// An envelope given (RFC 8621, 7): its sender is the identity's, its only parameter HOLDFOR within maxDelayedSend, its
		// recipients are the ones a message goes to (the core's own checks of the message follow, on the message's).
		var hold time.Duration
		var envelope []string
		if env, ok := obj["envelope"].(map[string]any); ok {
			mf := mapOf(env["mailFrom"])
			if !strings.EqualFold(fmt.Sprint(mf["email"]), me) {
				refuse(cid, "forbiddenMailFrom", "the envelope's sender must be the identity's address")
				continue
			}
			badParam := false
			for k, v := range mapOf(mf["parameters"]) {
				n, err := strconv.Atoi(fmt.Sprint(v))
				if !strings.EqualFold(k, "HOLDFOR") || err != nil || n < 0 || int64(n) > f.maxDelayed() {
					badParam = true
				}
				hold = time.Duration(n) * time.Second
			}
			if badParam {
				refuse(cid, "invalidProperties", "HOLDFOR beyond maxDelayedSend", "envelope")
				continue
			}
			rcptTo, _ := env["rcptTo"].([]any)
			for _, r := range rcptTo {
				envelope = append(envelope, fmt.Sprint(mapOf(r)["email"]))
			}
		}
		from, sender := emails(e, "from"), emails(e, "sender")
		switch {
		case len(from) != 1 || !strings.EqualFold(from[0], me):
			refuse(cid, "forbiddenFrom", "the message's From must be the identity's address, once")
			continue
		case len(sender) > 1 || len(sender) == 1 && !strings.EqualFold(sender[0], me):
			refuse(cid, "forbiddenFrom", "the message's Sender must be the identity's address")
			continue
		}
		rcpt := envelope
		for _, name := range []string{"to", "cc", "bcc"} {
			if envelope != nil {
				break
			}
			for _, a := range emails(e, name) {
				if !slices.ContainsFunc(rcpt, func(x string) bool { return strings.EqualFold(x, a) }) {
					rcpt = append(rcpt, a)
				}
			}
		}
		sent := 0
		for _, s := range f.Submissions {
			sent += s["rcpt"].(int)
		}
		switch {
		case slices.ContainsFunc(rcpt, func(a string) bool { return !strings.Contains(a, "@") }):
			refuse(cid, "invalidRecipients", "not addresses")
			continue
		case len(rcpt) == 0:
			refuse(cid, "noRecipients", "")
			continue
		case len(rcpt) > maxRcpt:
			refuse(cid, "tooManyRecipients", "at most "+strconv.Itoa(maxRcpt))
			continue
		case sent+len(rcpt) > maxDay:
			refuse(cid, "forbiddenToSend", "at most "+strconv.Itoa(maxDay)+" recipients a day")
			continue
		}
		// Held, it is pending until it is released; not held, the core hands it to the MTA at once.
		status := "final"
		if hold > 0 {
			status = "pending"
		}
		id := "sub" + strconv.Itoa(len(f.Submissions)+1)
		f.Submissions = append(f.Submissions, map[string]any{"id": id, "emailId": e["id"], "identityId": identity["id"], "rcpt": len(rcpt), "undoStatus": status, "hold": hold, "to": rcpt})
		f.cids[cid] = id
		done[cid] = e["id"].(string)
		created[cid] = map[string]any{"id": id, "threadId": e["threadId"], "sendAt": "2026-12-20T10:00:00Z", "undoStatus": status,
			"deliveryStatus": nil, "dsnBlobIds": []string{}, "mdnBlobIds": []string{}}
	}
	// The updates (RFC 8621, 7.5): undoStatus to canceled, while it is pending; once the MTA has it, cannotUnsend.
	updated, notUpdated := map[string]any{}, map[string]any{}
	ups, _ := args["update"].(map[string]any)
	for _, id := range sortedKeys(ups) {
		patch := mapOf(ups[id])
		i := slices.IndexFunc(f.Submissions, func(x map[string]any) bool { return x["id"] == id })
		switch {
		case i < 0:
			notUpdated[id] = map[string]any{"type": "notFound"}
		case len(patch) != 1 || patch["undoStatus"] != "canceled":
			notUpdated[id] = map[string]any{"type": "invalidProperties", "properties": []string{"undoStatus"}}
		case f.Submissions[i]["undoStatus"] != "pending":
			notUpdated[id] = map[string]any{"type": "cannotUnsend", "description": "it was given to the MTA already"}
		default:
			f.Submissions[i]["undoStatus"] = "canceled"
			updated[id] = nil
			done[id] = f.Submissions[i]["emailId"].(string)
		}
	}
	res := map[string]any{"accountId": args["accountId"], "oldState": "s", "newState": "s2", "created": created, "notCreated": notCreated,
		"updated": updated, "notUpdated": notUpdated}
	update := map[string]any{}
	patches, _ := args["onSuccessUpdateEmail"].(map[string]any)
	for _, ref := range sortedKeys(patches) {
		if email, ok := done[strings.TrimPrefix(ref, "#")]; ok {
			update[email] = patches[ref]
		}
	}
	destroy := []string{}
	for _, ref := range strs(args["onSuccessDestroyEmail"]) {
		if email, ok := done[strings.TrimPrefix(ref, "#")]; ok && !slices.Contains(destroy, email) {
			destroy = append(destroy, email)
			delete(update, email) // an Email destroyed is not updated
		}
	}
	if len(update) == 0 && len(destroy) == 0 || f.SkipThen {
		return res, nil
	}
	return res, f.emailSet(map[string]any{"accountId": args["accountId"], "update": update, "destroy": destroy})
}

// submissionQuery plays EmailSubmission/query (RFC 8621, 7.3) on the filters the front uses: emailIds, and NOT undoStatus.
func (f *fakeCore) submissionQuery(args map[string]any) any {
	var match func(s map[string]any, c map[string]any) bool
	match = func(s map[string]any, c map[string]any) bool {
		if op, _ := c["operator"].(string); op != "" {
			// RFC 8620, 5.5: AND, all of the conditions; OR, at least one; NOT, none of them.
			subs, _ := c["conditions"].([]any)
			hit := 0
			for _, sub := range subs {
				if match(s, mapOf(sub)) {
					hit++
				}
			}
			switch op {
			case "AND":
				return hit == len(subs)
			case "OR":
				return hit > 0
			case "NOT":
				return hit == 0
			}
			return false
		}
		if ids, ok := c["emailIds"]; ok && !slices.Contains(strs(ids), s["emailId"].(string)) {
			return false
		}
		if u, ok := c["undoStatus"].(string); ok && s["undoStatus"] != u {
			return false
		}
		return true
	}
	ids := []string{}
	filter, _ := args["filter"].(map[string]any)
	for _, s := range f.Submissions {
		if filter == nil || match(s, filter) {
			ids = append(ids, s["id"].(string))
		}
	}
	return map[string]any{"accountId": args["accountId"], "queryState": "q", "canCalculateChanges": false, "position": 0, "ids": ids}
}

// submissionGet plays EmailSubmission/get for the properties the front reads.
func (f *fakeCore) submissionGet(args map[string]any) any {
	list, notFound := []map[string]any{}, []string{}
	props := strs(args["properties"])
	for _, id := range strs(args["ids"]) {
		i := slices.IndexFunc(f.Submissions, func(s map[string]any) bool { return s["id"] == id })
		if i < 0 {
			notFound = append(notFound, id)
			continue
		}
		o := map[string]any{"id": id}
		for _, p := range props {
			if v, ok := f.Submissions[i][p]; ok {
				o[p] = v
			}
		}
		list = append(list, o)
	}
	return map[string]any{"accountId": args["accountId"], "state": "s", "list": list, "notFound": notFound}
}

// fakeUpload is a file the core keeps for a message to take (zcs-ng-core, jmap: upload).
type fakeUpload struct {
	Type string
	Data string
}

func (f *fakeCore) maxUpload() int64 {
	if f.MaxUpload > 0 {
		return f.MaxUpload
	}
	return 1000000
}

// upload plays /jmap/upload/{accountId}: 201 and the blob, 413 over maxSizeUpload with the limit problem, or what UploadStatus says.
func (f *fakeCore) upload(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer tok-a" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	problem := func(status int, typ string) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]any{"type": typ})
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.UploadStatus != 0 {
		problem(f.UploadStatus, f.UploadType)
		return
	}
	if strings.TrimPrefix(r.URL.Path, "/jmap/upload/") != "A1" {
		problem(http.StatusNotFound, "about:blank")
		return
	}
	data, _ := io.ReadAll(io.LimitReader(r.Body, f.maxUpload()+1))
	if int64(len(data)) > f.maxUpload() {
		problem(http.StatusRequestEntityTooLarge, "urn:ietf:params:jmap:error:limit")
		return
	}
	if f.Uploads == nil {
		f.Uploads = map[string]fakeUpload{}
	}
	id := "up-" + strconv.Itoa(len(f.Uploads)+1)
	f.Uploads[id] = fakeUpload{Type: r.Header.Get("Content-Type"), Data: string(data)}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(map[string]any{"accountId": "A1", "blobId": id, "type": r.Header.Get("Content-Type"), "size": len(data)})
}

// blobSize is the octets of a blob a message may take: an upload, a message of the account whole, or a part of one.
func (f *fakeCore) blobSize(id string) (int64, bool) {
	if u, ok := f.Uploads[id]; ok {
		return int64(len(u.Data)), true
	}
	for _, e := range f.Emails {
		if "blob-"+e["id"].(string) == id {
			return 100, true
		}
		if bs, ok := e["bodyStructure"].(map[string]any); ok && partHasBlob(bs, id) {
			return 100, true
		}
	}
	return 0, false
}

func partHasBlob(p map[string]any, id string) bool {
	if p["blobId"] == id {
		return true
	}
	subs, _ := p["subParts"].([]any)
	for _, s := range subs {
		if sp, ok := s.(map[string]any); ok && partHasBlob(sp, id) {
			return true
		}
	}
	return false
}

// mdnSend plays MDN/send (zcs-ng-core, jmapmail: mdn_send.go) for what the front gives: the identity must be the account's, each
// receipt is checked in the order of its creation id (the message has a Disposition-Notification-To and no $mdnsent, the day's limit),
// and the patch of onSuccessUpdateEmail must set $mdnsent. A nil result is a call refused whole (invalidArguments).
func (f *fakeCore) mdnSend(args map[string]any) (any, any) {
	known := false
	for _, i := range f.Identities {
		known = known || i["id"] == args["identityId"]
	}
	send, _ := args["send"].(map[string]any)
	if !known || send == nil || f.NoMDN {
		return nil, nil
	}
	day := f.MDNPerDay
	if day == 0 {
		day = 100
	}
	patches, _ := args["onSuccessUpdateEmail"].(map[string]any)
	sent, notSent := map[string]any{}, map[string]any{}
	update := map[string]any{}
	for _, cid := range sortedKeys(send) {
		mdn := mapOf(send[cid])
		d := mapOf(mdn["disposition"])
		patch := mapOf(patches["#"+cid])
		if mdn["forEmailId"] == nil || d["actionMode"] == nil || d["sendingMode"] == nil || d["type"] == nil || patch["keywords/$mdnsent"] != true {
			notSent[cid] = map[string]any{"type": "invalidProperties"}
			continue
		}
		var e map[string]any
		for _, x := range f.Emails {
			if x["id"] == mdn["forEmailId"] {
				e = x
			}
		}
		to := false
		switch hs := e["headers"].(type) {
		case []map[string]any:
			for _, h := range hs {
				to = to || strings.EqualFold(fmt.Sprint(h["name"]), "Disposition-Notification-To")
			}
		}
		switch {
		case e == nil || !to:
			notSent[cid] = map[string]any{"type": "notFound"}
		case e["keywords"].(map[string]bool)["$mdnsent"]:
			notSent[cid] = map[string]any{"type": "mdnAlreadySent"}
		case len(f.Receipts) >= day:
			notSent[cid] = map[string]any{"type": "rateLimit"}
		default:
			f.Receipts = append(f.Receipts, map[string]any{"forEmailId": e["id"], "identityId": args["identityId"], "disposition": d})
			sent[cid] = map[string]any{}
			update[e["id"].(string)] = patch
		}
	}
	res := map[string]any{"accountId": args["accountId"], "sent": sent, "notSent": notSent}
	if len(update) == 0 {
		return res, nil
	}
	return res, f.emailSet(map[string]any{"accountId": args["accountId"], "update": update})
}

// maxDelayed is maxDelayedSend, in seconds: the core's 10 minutes unless the test says otherwise (-1: none).
func (f *fakeCore) maxDelayed() int64 {
	switch {
	case f.MaxDelayed < 0:
		return 0
	case f.MaxDelayed == 0:
		return 600
	}
	return f.MaxDelayed
}

// release hands the held submissions to the MTA, as the core's task does when their time has come.
func (f *fakeCore) release() {
	for _, s := range f.Submissions {
		if s["undoStatus"] == "pending" {
			s["undoStatus"] = "final"
		}
	}
}

// tagSet plays Tag/set (zcs-ng-core, jmapmail: tags.go): a name is required and is another label's when it is the same by a fold of
// case (invalidProperties name), at most MaxTags (overQuota), a keyword drawn from the name; an update changes name, color or
// isListed; a destruction takes the keyword from the messages when it is asked to (onDestroyRemoveKeyword).
func (f *fakeCore) tagSet(args map[string]any) any {
	created, notCreated, updated, notUpdated, notDestroyed := map[string]any{}, map[string]any{}, map[string]any{}, map[string]any{}, map[string]any{}
	destroyed := []string{}
	find := func(id string) int {
		return slices.IndexFunc(f.Tags, func(t map[string]any) bool { return t["id"] == id })
	}
	taken := func(name, but string) bool {
		return slices.ContainsFunc(f.Tags, func(t map[string]any) bool {
			return t["id"] != but && strings.EqualFold(fmt.Sprint(t["name"]), name)
		})
	}
	max := f.MaxTags
	if max == 0 {
		max = 200
	}
	for _, cid := range sortedKeys(mapOf(args["create"])) {
		obj := mapOf(mapOf(args["create"])[cid])
		name, _ := obj["name"].(string)
		switch {
		case name == "":
			notCreated[cid] = map[string]any{"type": "invalidProperties", "properties": []string{"name"}}
		case taken(name, ""):
			notCreated[cid] = map[string]any{"type": "invalidProperties", "description": "a tag has that name already", "properties": []string{"name"}}
		case len(f.Tags) >= max:
			notCreated[cid] = map[string]any{"type": "overQuota"}
		default:
			keyword := strings.ToLower(name)
			if strings.Trim(keyword, "abcdefghijklmnopqrstuvwxyz0123456789") != "" {
				keyword = "t:tag" + strconv.Itoa(len(f.Tags)+1)
			}
			t := map[string]any{"id": base64.RawURLEncoding.EncodeToString([]byte(keyword)), "keyword": keyword, "name": name, "color": nil, "isListed": true}
			f.Tags = append(f.Tags, t)
			created[cid] = map[string]any{"id": t["id"], "keyword": keyword, "color": nil, "isListed": true}
		}
	}
	for _, id := range sortedKeys(mapOf(args["update"])) {
		patch := mapOf(mapOf(args["update"])[id])
		i := find(id)
		if i < 0 {
			notUpdated[id] = map[string]any{"type": "notFound"}
			continue
		}
		if name, ok := patch["name"].(string); ok {
			if name == "" {
				notUpdated[id] = map[string]any{"type": "invalidProperties", "properties": []string{"name"}}
				continue
			}
			if taken(name, id) {
				notUpdated[id] = map[string]any{"type": "invalidProperties", "description": "a tag has that name already", "properties": []string{"name"}}
				continue
			}
			f.Tags[i]["name"] = name
		}
		if c, ok := patch["color"]; ok {
			if cs, isString := c.(string); isString && !regexp.MustCompile(`^#[0-9a-fA-F]{6}$`).MatchString(cs) {
				notUpdated[id] = map[string]any{"type": "invalidProperties", "properties": []string{"color"}}
				continue
			}
			f.Tags[i]["color"] = c
		}
		if v, ok := patch["isListed"].(bool); ok {
			f.Tags[i]["isListed"] = v
		}
		updated[id] = nil
	}
	remove, _ := args["onDestroyRemoveKeyword"].(bool)
	for _, id := range strs(args["destroy"]) {
		i := find(id)
		if i < 0 {
			notDestroyed[id] = map[string]any{"type": "notFound"}
			continue
		}
		if remove {
			for _, e := range f.Emails {
				delete(e["keywords"].(map[string]bool), fmt.Sprint(f.Tags[i]["keyword"]))
			}
		}
		f.Tags = slices.Delete(f.Tags, i, i+1)
		destroyed = append(destroyed, id)
	}
	return map[string]any{"accountId": args["accountId"], "oldState": "s", "newState": "s2", "created": created, "notCreated": notCreated,
		"updated": updated, "notUpdated": notUpdated, "destroyed": destroyed, "notDestroyed": notDestroyed}
}

// accountCaps are the capabilities of the token's own account.
func (f *fakeCore) accountCaps() map[string]any {
	c := map[string]any{capMail: map[string]any{}, capQuota: map[string]any{}}
	sub := map[string]any{"maxDelayedSend": f.maxDelayed()}
	if !f.NoFutureRelease { // the extension HOLDFOR is, with its longest interval and its latest date (RFC 4865)
		sub["submissionExtensions"] = map[string]any{"FUTURERELEASE": []string{strconv.FormatInt(f.maxDelayed(), 10), "2030-01-02T03:04:05Z"}}
	}
	c[capSubmission] = sub
	if f.Tags != nil && !f.NoAccountTags {
		c[capTags] = map[string]any{}
	}
	if f.Books != nil {
		c[capContacts] = map[string]any{}
	}
	if f.Calendars != nil {
		c[capCalendars] = map[string]any{}
	}
	if f.Sched != nil {
		flags := map[string]any{}
		for k, v := range f.Sched {
			flags[k] = v
		}
		c[capScheduling] = flags
	}
	if f.Vacation != nil {
		c[capVacation] = map[string]any{}
	}
	if f.Prefs != nil {
		c[capPreferences] = map[string]any{}
	}
	if f.Sieve != nil || f.SieveOn {
		c[capSieve] = map[string]any{}
		if f.SieveErrors {
			c[capSieveErrors] = map[string]any{}
		}
	}
	return c
}
