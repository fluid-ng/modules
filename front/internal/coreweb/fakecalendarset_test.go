// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"
)

// What the real core refuses of a write of an event (draft-ietf-jmap-calendars-36, 5.9), as the fake refuses it:
//   - a creation names calendars of the account (calendarIds), has a start, and gives none of what the server sets (id, baseEventId, isOrigin,
//     isDraft, method, a version other than 2.0);
//   - an update by the synthetic id of a date changes nothing a date takes from its series (occurrenceFixed): invalidProperties;
//   - a patch that goes into an object that is not there is invalidPatch (RFC 8620, 5.3);
//   - the destruction of a synthetic id takes the date out of its series (an excluded override);
//   - sendSchedulingMessages true is noSupportedScheduleMethods when f.Unreachable says that someone of the event has no calendar address (the
//     core cannot send to them); the messages themselves are not made, the test reads the arguments (f.Sets).

// participantMembers are the members of a Participant of jscalendarbis-25, as the core reads them: a role is one string, the organizer has isOwner.
var participantMembers = []string{"@type", "name", "email", "description", "descriptionContentType", "sendTo", "kind", "role", "isOwner", "participationStatus",
	"participationComment", "expectReply", "delegatedTo", "delegatedFrom", "memberOf", "links", "scheduleAgent", "scheduleForceSend", "scheduleSequence",
	"scheduleStatus", "scheduleUpdated", "sentBy", "invitedBy", "calendarAddress", "language", "locationId", "progress", "progressUpdated", "percentComplete", "iCalendar"}

// badParticipants says whether an event has a participant with a member jscalendarbis does not give a Participant (« roles », the set of RFC 8984).
func badParticipants(o map[string]any) bool {
	for _, p := range jobj(o["participants"]) {
		for k := range jobj(p) {
			if !slices.Contains(participantMembers, k) {
				return true
			}
		}
	}
	return false
}

var occurrenceFixedProps = []string{"@type", "method", "organizerCalendarAddress", "privacy", "prodId", "recurrenceId", "recurrenceIdTimeZone", "sentBy",
	"uid", "version", "recurrenceRule", "recurrenceOverrides", "id", "baseEventId", "calendarIds", "isOrigin", "isDraft", "utcStart", "utcEnd",
	"mayInviteSelf", "mayInviteOthers", "hideAttendees"}

func (f *fakeCore) calendarSetMethod(name string, args map[string]any) (any, bool) {
	switch name {
	case "Calendar/set":
		if jobj(args["create"]) == nil {
			return nil, false
		}
		created, notCreated := map[string]any{}, map[string]any{}
		for cid, o := range jobj(args["create"]) {
			c := o.(map[string]any)
			if n, _ := c["name"].(string); n == "" || len(n) > 255 {
				notCreated[cid] = map[string]any{"type": "invalidProperties", "properties": []string{"name"}}
				continue
			}
			if args["accountId"] != "A1" {
				notCreated[cid] = map[string]any{"type": "forbidden"}
				continue
			}
			id := fmt.Sprintf("cal-n%d", len(f.Calendars)+1)
			cal := newCalendar(id, c["name"].(string), false, map[string]any{"isDefault": false})
			maps.Copy(cal, c)
			cal["id"] = id
			f.Calendars = append(f.Calendars, cal)
			created[cid] = map[string]any{"id": id}
		}
		f.Sets = append(f.Sets, map[string]any{"create": args["create"]})
		return map[string]any{"accountId": args["accountId"], "oldState": "s", "newState": "s1", "created": created, "notCreated": notCreated}, true
	case "CalendarEvent/parse":
		if !f.ICal {
			return nil, false
		}
		return f.eventParse(args), true
	case "CalendarEvent/export":
		if !f.ICal {
			return nil, false
		}
		return f.eventExport(args), true
	case "CalendarEvent/answerOffered":
		f.Answered = append(f.Answered, args)
		if f.AnswerMakes != nil {
			f.CalEvents = append(f.CalEvents, f.AnswerMakes)
		}
		var id any
		if f.AnswerEventID != "" {
			id = f.AnswerEventID
		}
		return map[string]any{"accountId": args["accountId"], "oldState": "s", "newState": "s2", "eventId": id}, true
	case "CalendarEvent/set":
		return f.eventSetCall(args), true
	case "CalendarEvent/copy":
		return f.eventCopyCall(args), true
	}
	return nil, false
}

// applyPatch applies a patch (RFC 8620, 5.3) to an object: a path goes into objects that are there. nil removes.
func applyPatch(obj map[string]any, patch map[string]any) bool {
	for path, v := range patch {
		parts := strings.Split(path, "/")
		cur := obj
		for _, p := range parts[:len(parts)-1] {
			next, ok := cur[p].(map[string]any)
			if !ok {
				return false
			}
			cur = next
		}
		last := parts[len(parts)-1]
		if v == nil {
			delete(cur, last)
		} else {
			cur[last] = v
		}
	}
	return true
}

func (f *fakeCore) eventSetCall(args map[string]any) any {
	f.Sets = append(f.Sets, args)
	created, notCreated := map[string]any{}, map[string]any{}
	updated, notUpdated := map[string]any{}, map[string]any{}
	var destroyed []string
	notDestroyed := map[string]any{}
	send, _ := args["sendSchedulingMessages"].(bool)
	invalid := func(props ...string) map[string]any {
		return map[string]any{"type": "invalidProperties", "properties": props}
	}
	for cid, o := range jobj(args["create"]) {
		c := deepCopy(o.(map[string]any))
		var bad []string
		for _, k := range []string{"id", "baseEventId", "isOrigin", "isDraft", "method"} {
			if _, ok := c[k]; ok {
				bad = append(bad, k)
			}
		}
		if v, ok := c["version"]; ok && v != "2.0" {
			bad = append(bad, "version")
		}
		ids, _ := c["calendarIds"].(map[string]any)
		if len(ids) == 0 {
			bad = append(bad, "calendarIds")
		}
		for id := range ids {
			if len(byIDs(f.Calendars, []string{id})) == 0 {
				bad = append(bad, "calendarIds")
			}
		}
		if _, ok := c["start"].(string); !ok {
			bad = append(bad, "start")
		}
		for k := range c {
			if !slices.Contains(calEventProps, k) {
				bad = append(bad, k)
			}
		}
		if badParticipants(c) {
			bad = append(bad, "participants")
		}
		if len(bad) > 0 {
			slices.Sort(bad)
			notCreated[cid] = invalid(slices.Compact(bad)...)
			continue
		}
		if parts := jobj(c["participants"]); len(parts) > 0 && c["organizerCalendarAddress"] == nil {
			c["organizerCalendarAddress"] = "mailto:a@example.org"
		}
		if send && (f.Unreachable || f.NoSchedule) {
			notCreated[cid] = f.scheduleRefusal()
			continue
		}
		id := fmt.Sprintf("n%d", len(f.CalEvents)+1)
		// A uid the front gives is the event's: held by what the user does not see, it is forbidden; held by an event /get shows (one of
		// the account's, or made earlier in this very call), alreadyExists, with the id of that event.
		if uid, _ := c["uid"].(string); uid != "" {
			if f.HiddenUIDs[uid] {
				notCreated[cid] = map[string]any{"type": "forbidden"}
				continue
			}
			if i := slices.IndexFunc(f.CalEvents, func(e map[string]any) bool { return e["uid"] == uid }); i >= 0 {
				notCreated[cid] = map[string]any{"type": "alreadyExists", "existingId": f.CalEvents[i]["id"]}
				continue
			}
		} else {
			c["uid"] = "uid-" + id
		}
		c["id"], c["@type"], c["version"], c["isOrigin"], c["isDraft"] = id, "Event", "2.0", true, false
		c["sequence"] = float64(0)
		f.CalEvents = append(f.CalEvents, c)
		created[cid] = map[string]any{"id": id, "uid": c["uid"]}
	}
	for id, p := range jobj(args["update"]) {
		patch := maps.Clone(p.(map[string]any)) // the call keeps what was asked: the flag is taken out of the copy
		// The flag scheduleForceSend of a participant (RFC 8984, 4.4.6) is read and not kept, as the real core does: it is taken out of the
		// patch, `updated` says the participants whenever it was set (even when nothing goes out), and a value that is no boolean is refused.
		forced, badFlag := map[string]bool{}, false
		for path, v := range patch {
			if rest, ok := strings.CutPrefix(path, "participants/"); ok && strings.HasSuffix(rest, "/scheduleForceSend") {
				if _, isBool := v.(bool); !isBool {
					badFlag = true
				}
				forced[strings.TrimSuffix(rest, "/scheduleForceSend")] = true
				delete(patch, path)
			}
		}
		if badFlag {
			notUpdated[id] = invalid("participants")
			continue
		}
		if len(forced) > 0 {
			f.Forced = append(f.Forced, ForcedSend{ID: id, Participants: slices.Sorted(maps.Keys(forced)), Sent: send})
		}
		told := func() any {
			if len(forced) > 0 {
				return map[string]any{"participants": nil}
			}
			return nil
		}
		base, key, synthetic := strings.Cut(id, "_")
		var target map[string]any
		for _, e := range f.CalEvents {
			if e["id"] == base {
				target = e
			}
		}
		if target == nil {
			notUpdated[id] = map[string]any{"type": "notFound"}
			continue
		}
		// The core refuses the whole update, as soon as a guest is forced, when a guest it tells has no calendar address (schedule.go: addressless
		// looks at every participant, the forced or not): nothing is written, nothing is sent.
		if len(forced) > 0 && send && addresslessGuest(target) {
			notUpdated[id] = f.scheduleRefusal()
			continue
		}
		if !synthetic {
			after := deepCopy(target)
			if !applyPatch(after, patch) {
				notUpdated[id] = map[string]any{"type": "invalidPatch"}
				continue
			}
			if badParticipants(after) {
				notUpdated[id] = invalid("participants")
				continue
			}
			if v, ok := after["calendarIds"].(map[string]any); ok {
				for cid := range v {
					if len(byIDs(f.Calendars, []string{cid})) == 0 {
						notUpdated[id] = invalid("calendarIds")
					}
				}
				if notUpdated[id] != nil {
					continue
				}
			}
			if send && (f.Unreachable || f.NoSchedule) {
				notUpdated[id] = f.scheduleRefusal()
				continue
			}
			seq, _ := target["sequence"].(float64)
			after["sequence"] = seq + 1
			clear(target)
			maps.Copy(target, after)
			updated[id] = told()
			continue
		}
		// A date of a series: the patch is read on the occurrence, and what it changes is written as an override.
		var occ map[string]any
		for _, o := range expandEvent(target, time.Time{}, time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), time.UTC) {
			if o["id"] == base+"_"+key {
				occ = o
			}
		}
		if occ == nil {
			notUpdated[id] = map[string]any{"type": "notFound"}
			continue
		}
		var bad []string
		for path := range patch {
			if top, _, _ := strings.Cut(path, "/"); slices.Contains(occurrenceFixedProps, top) {
				bad = append(bad, top)
			}
		}
		if len(bad) > 0 {
			slices.Sort(bad)
			notUpdated[id] = invalid(slices.Compact(bad)...)
			continue
		}
		after := deepCopy(occ)
		if !applyPatch(after, patch) {
			notUpdated[id] = map[string]any{"type": "invalidPatch"}
			continue
		}
		ov := map[string]any{}
		for k, v := range after {
			if !reflect.DeepEqual(v, occ[k]) {
				ov[k] = v
			}
		}
		for k := range occ {
			if _, ok := after[k]; !ok {
				ov[k] = nil
			}
		}
		overrides, _ := target["recurrenceOverrides"].(map[string]any)
		if overrides == nil {
			overrides = map[string]any{}
			target["recurrenceOverrides"] = overrides
		}
		rid, _ := occ["recurrenceId"].(string)
		prior, _ := overrides[rid].(map[string]any)
		if prior != nil {
			merged := maps.Clone(prior)
			maps.Copy(merged, ov)
			ov = merged
		}
		if len(forced) == 0 || len(ov) > 0 || prior != nil { // a flag alone leaves no override: the core empties what it made
			overrides[rid] = ov
		}
		updated[id] = told()
	}
	for _, id := range strs(args["destroy"]) {
		base, key, synthetic := strings.Cut(id, "_")
		idx := slices.IndexFunc(f.CalEvents, func(e map[string]any) bool { return e["id"] == base })
		switch {
		case idx < 0:
			notDestroyed[id] = map[string]any{"type": "notFound"}
		case send && (f.Unreachable || f.NoSchedule): // a destruction sends a CANCEL, or a message to the organizer
			notDestroyed[id] = f.scheduleRefusal()
		case !synthetic:
			f.CalEvents = slices.Delete(f.CalEvents, idx, idx+1)
			destroyed = append(destroyed, id)
		default:
			target := f.CalEvents[idx]
			found := false
			for _, o := range expandEvent(target, time.Time{}, time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), time.UTC) {
				if o["id"] == base+"_"+key {
					overrides, _ := target["recurrenceOverrides"].(map[string]any)
					if overrides == nil {
						overrides = map[string]any{}
						target["recurrenceOverrides"] = overrides
					}
					overrides[o["recurrenceId"].(string)] = map[string]any{"excluded": true}
					found = true
				}
			}
			if !found {
				notDestroyed[id] = map[string]any{"type": "notFound"}
				continue
			}
			destroyed = append(destroyed, id)
		}
	}
	if destroyed == nil {
		destroyed = []string{}
	}
	if len(created)+len(updated)+len(destroyed) > 0 {
		f.bumpEvents()
	}
	return map[string]any{"accountId": args["accountId"], "oldState": "s", "newState": f.stateOf("CalendarEvent"), "created": created, "notCreated": notCreated,
		"updated": updated, "notUpdated": notUpdated, "destroyed": destroyed, "notDestroyed": notDestroyed}
}

// eventCopyCall plays CalendarEvent/copy: between accounts only (RFC 8620, 5.4), with onSuccessDestroyOriginal.
func (f *fakeCore) eventCopyCall(args map[string]any) any {
	f.Sets = append(f.Sets, args)
	if args["fromAccountId"] == args["accountId"] {
		return map[string]any{"type": "invalidArguments"}
	}
	f.Copies = append(f.Copies, args)
	created := map[string]any{}
	for cid, o := range jobj(args["create"]) {
		c := o.(map[string]any)
		created[cid] = map[string]any{"id": "copy-" + c["id"].(string)}
	}
	return map[string]any{"fromAccountId": args["fromAccountId"], "accountId": args["accountId"], "oldState": "s", "newState": "s1", "created": created, "notCreated": map[string]any{}}
}

// scheduleRefusal is what the core answers a sending it refuses, with its own words: a server that sends none (noSchedule), or a guest it
// cannot send to (unreachable).
func (f *fakeCore) scheduleRefusal() map[string]any {
	if f.NoSchedule {
		return map[string]any{"type": "noSupportedScheduleMethods", "description": "this server sends no scheduling message"}
	}
	return map[string]any{"type": "noSupportedScheduleMethods", "description": "a participant has no calendar address this server sends to"}
}

// addresslessGuest says whether an event has a guest the server tells (not the owner, not one that sends its own messages) with no calendar address of
// mailto:, as the core's addressless sees it: the participants of the event and those of each of its overrides.
func addresslessGuest(e map[string]any) bool {
	lists := []any{e["participants"]}
	for _, ov := range jobj(e["recurrenceOverrides"]) {
		lists = append(lists, jobj(ov)["participants"])
	}
	for _, list := range lists {
		for _, p := range jobj(list) {
			g := jobj(p)
			if g == nil {
				continue // a participant an override takes out
			}
			agent, _ := g["scheduleAgent"].(string)
			agent = strings.ToLower(agent)
			if g["isOwner"] == true || agent == "client" || agent == "none" {
				continue
			}
			if a, _ := g["calendarAddress"].(string); !strings.HasPrefix(strings.ToLower(a), "mailto:") {
				return true
			}
		}
	}
	return false
}
