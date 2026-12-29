// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The events are written as CalendarEvent/set (draft-ietf-jmap-calendars-36, 5.9) writes them. An event that is changed is read first, and
// only what the person changed is sent, as a patch (RFC 8620, 5.3): the rest of the event, the properties the screen does not show, is not
// touched. An occurrence is changed by its synthetic id, which the core writes as an override of its series; a series' recurrence, its
// privacy, its organizer, are not changed that way (5.9: occurrenceFixed).
//
// The core sends the scheduling messages of 5.9.2 when sendSchedulingMessages is true (iTIP, RFC 5546, in mail, RFC 6047): what goes is its
// to judge (messageDue), and each gesture says here whether it asks:
//   - creating an event with participants: a REQUEST to each of them; without participants, nothing goes;
//   - changing one: a REQUEST again for a change that concerns them (time, place, participants), nothing for what concerns only the person
//     (a reminder, a label, a color); a change of the calendar alone sends nothing, and the front does not ask (false);
//   - deleting one, or a date of a series: a CANCEL to all of them, from the organizer; from a participant who had answered, a message to the
//     organizer (the participant's answer is withdrawn);
//   - answering an invitation: a REPLY to the organizer, unless the person asks not to notify (InviteReply.Silent);
//   - putting a label on an event: false; copying an event to another account, importing a file: false (the copy would invite again, and an
//     import writes what a file says without telling anyone).
// The core refuses a sending when someone invited has no calendar address (noSupportedScheduleMethods): the page says so, and the front does
// not write the event again without sending, in silence.

// InvitationsUnsent says that the participants of an event written here are not told: the core tells them.
func (s *Store) InvitationsUnsent() bool { return false }

// NoAnswerNote says that a word to the organizer cannot go with an answer: the core's REPLY (5.9.2.3) carries none.
func (s *Store) NoAnswerNote() bool { return true }

// What the core says of a sending it refuses (noSupportedScheduleMethods): a server that sends none (before the core sent them), or someone
// invited whom it cannot send to. The two are told apart by the core's own words, and each has its own.
var (
	errUnreachable = mail.Say(i18n.New("The invitations of this event cannot be sent: someone invited has no calendar address the server can send to. Nothing was changed."))
	errNoSchedule  = mail.Say(i18n.New("This server does not send invitations or answers yet. Nothing was changed."))
)

// noSchedule is the description the core gives when the server sends no scheduling message (jmapcalendars, eventset.go).
const noSchedule = "sends no scheduling message"

// NoAway says that « away » is not offered: JSCalendar has no word for it.
func (s *Store) NoAway() bool { return true }

// hexColors are the colors of the palette of the front (mail.ColorsClassic), as a calendar of the core keeps its color.
var hexColors = map[string]string{"bleu": "#3b82f6", "cyan": "#06b6d4", "vert": "#22a559", "violet": "#8b5cf6", "rouge": "#dc2626", "jaune": "#eab308",
	"rose": "#ec4899", "gris": "#6b7280", "orange": "#f97316"}

// CreateCalendar adds a displayed calendar, of a color of the palette.
func (s *Store) CreateCalendar(ctx context.Context, name, color string) error {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return err
	}
	if !j.calendarsOffered() {
		return mail.ErrNotOffered
	}
	c := map[string]any{"name": name, "isVisible": true, "isSubscribed": true}
	if hex, ok := hexColors[color]; ok {
		c["color"] = hex
	}
	_, rs, err := s.api(ctx, []string{capCore, capCalendars}, call("Calendar/set", map[string]any{"accountId": j.calendarsAccount(),
		"create": map[string]any{"c": c}}, "s"))
	if err != nil {
		return setError(err)
	}
	var got struct {
		NotCreated map[string]setRefusal `json:"notCreated"`
	}
	if err := decode(rs[0], "Calendar/set", &got); err != nil {
		return setError(err)
	}
	if r, bad := got.NotCreated["c"]; bad {
		return r.created()
	}
	return nil
}

// eventSet sends one CalendarEvent/set to an account, with what it asks of one event; it says what the core refused of it.
// send asks the core to send the scheduling messages of the change (see above).
func (s *Store) eventSet(ctx context.Context, acct string, args map[string]any, id string, send bool) error {
	args["accountId"] = acct
	args["sendSchedulingMessages"] = send
	_, rs, err := s.api(ctx, []string{capCore, capCalendars}, call("CalendarEvent/set", args, "s"))
	if err != nil {
		return setError(err)
	}
	var got struct {
		NotCreated   map[string]setRefusal `json:"notCreated"`
		NotUpdated   map[string]setRefusal `json:"notUpdated"`
		NotDestroyed map[string]setRefusal `json:"notDestroyed"`
	}
	if err := decode(rs[0], "CalendarEvent/set", &got); err != nil {
		return setError(err)
	}
	for _, list := range []map[string]setRefusal{got.NotCreated, got.NotUpdated, got.NotDestroyed} {
		if r, bad := list[id]; bad {
			if r.Type == "noSupportedScheduleMethods" {
				if strings.Contains(r.Description, noSchedule) {
					return errNoSchedule
				}
				return errUnreachable
			}
			return r.created()
		}
	}
	return nil
}

// durationOf is the length of a time as an ISO 8601 duration: whole days for an event of days, hours, minutes and seconds otherwise.
func durationOf(start, end time.Time, wholeDay bool) string {
	if wholeDay {
		return fmt.Sprintf("P%dD", max(1, int(end.Sub(start).Hours()/24+0.5)))
	}
	sec := int(end.Sub(start) / time.Second)
	if sec <= 0 {
		return "PT0S"
	}
	var b strings.Builder
	b.WriteString("PT")
	if h := sec / 3600; h > 0 {
		fmt.Fprintf(&b, "%dH", h)
	}
	if m := sec % 3600 / 60; m > 0 {
		fmt.Fprintf(&b, "%dM", m)
	}
	if x := sec % 60; x > 0 {
		fmt.Fprintf(&b, "%dS", x)
	}
	return b.String()
}

// alertOf is the alert of a reminder, minutes before the start.
func alertOf(minutes int) map[string]any {
	offset := "PT0S"
	if minutes > 0 {
		offset = fmt.Sprintf("-PT%dM", minutes)
	}
	return map[string]any{"a1": map[string]any{"@type": "Alert", "action": "display",
		"trigger": map[string]any{"@type": "OffsetTrigger", "offset": offset, "relativeTo": "start"}}}
}

// ruleOf is the recurrence the screen says, as JSCalendar's rule: a frequency, an interval, the days of a week, and an end.
func ruleOf(e mail.Event, z *time.Location) map[string]any {
	freq := map[string]string{"DAI": "daily", "WEE": "weekly", "MON": "monthly", "YEA": "yearly"}[e.Frequence]
	if freq == "" {
		return nil
	}
	r := map[string]any{"@type": "RecurrenceRule", "frequency": freq}
	if e.Interval > 1 {
		r["interval"] = e.Interval
	}
	if e.Frequence == "WEE" && len(e.Days) > 0 {
		var days []any
		for _, d := range mail.NamesDays {
			if slices.Contains(e.Days, d.Code) {
				days = append(days, map[string]any{"@type": "NDay", "day": strings.ToLower(d.Code)})
			}
		}
		r["byDay"] = days
	}
	switch {
	case e.Repeats > 0:
		r["count"] = e.Repeats
	case !e.EndSeries.IsZero():
		r["until"] = e.EndSeries.In(z).Format("2006-01-02") + "T23:59:59"
	}
	return r
}

// keySpace is the name space of the keys -32 gives an element (2.1.4); participantKey is the UUID version 5 of the value of the ATTENDEE, here the
// calendar address as written: the key the core derives for it, which it need not keep.
var keySpace = [16]byte{0x7f, 0x1e, 0x19, 0x65, 0xae, 0x73, 0x44, 0x54, 0xb0, 0x88, 0x23, 0x2c, 0x90, 0x73, 0x0c, 0xe2}

func participantKey(address string) string {
	h := sha1.New()
	h.Write(keySpace[:])
	h.Write([]byte("mailto:" + address))
	var u [16]byte
	copy(u[:], h.Sum(nil))
	u[6] = u[6]&0x0f | 0x50
	u[8] = u[8]&0x3f | 0x80
	x := hex.EncodeToString(u[:])
	return x[0:8] + "-" + x[8:12] + "-" + x[12:16] + "-" + x[16:20] + "-" + x[20:]
}

// participantOf is a guest as the core says it: its calendar address (the one its invitation goes to), its role, its answer asked for.
func participantOf(p mail.Participant) map[string]any {
	role := "required"
	if p.Optional {
		role = "optional"
	}
	o := map[string]any{"@type": "Participant", "name": p.Name, "email": p.Email, "calendarAddress": "mailto:" + p.Email, "kind": "individual", "role": role,
		"participationStatus": "needs-action", "expectReply": true}
	switch p.Resource {
	case "Location":
		o["kind"], o["expectReply"] = "location", false
	case "Equipment":
		o["kind"], o["expectReply"] = "resource", false
	}
	if p.Name == "" {
		delete(o, "name")
	}
	return o
}

// ownerOf is the organizer as a participant of the event: the account, who owns it and has accepted. In a calendar of another, it is written on
// their behalf: sentBy is the account.
func ownerOf(e mail.Event) map[string]any {
	o := map[string]any{"@type": "Participant", "email": e.OrganizerEmail, "calendarAddress": "mailto:" + e.OrganizerEmail, "kind": "individual",
		"isOwner": true, "role": "required", "participationStatus": "accepted"}
	if e.OrganizerName != "" {
		o["name"] = e.OrganizerName
	}
	if e.OrganizerBy != "" {
		o["sentBy"] = e.OrganizerBy
	}
	return o
}

// availabilityOf is the properties that say a letter of the screen: F free, B busy, T tentative. « O » (away) has no word in JSCalendar.
func availabilityOf(letter string, cur *coreEvent) (map[string]any, error) {
	status := "confirmed"
	if cur != nil && cur.Status == "cancelled" {
		status = "cancelled"
	}
	switch letter {
	case "F":
		return map[string]any{"freeBusyStatus": "free", "status": status}, nil
	case "B", "":
		return map[string]any{"freeBusyStatus": "busy", "status": status}, nil
	case "T":
		return map[string]any{"freeBusyStatus": "busy", "status": "tentative"}, nil
	}
	return nil, mail.ErrNotOffered
}

// letterOf is the letter of the screen for what an event says.
func (e coreEvent) letter() string {
	switch {
	case e.Status == "cancelled" || e.FreeBusyStatus == "free": // a cancelled meeting is free, as the screen reads it (frontEvent)
		return "F"
	case e.Status == "tentative":
		return "T"
	}
	return "B"
}

// eventPatch is what must be written to make cur (nil: no event yet) the event the screen says. For an occurrence, what a date takes from its
// series is left out.
func (s *Store) eventPatch(z *time.Location, e mail.Event, cur *coreEvent, occurrence bool) (map[string]any, error) {
	p := map[string]any{}
	if cur == nil || cur.Title != e.Title {
		p["title"] = e.Title
	}
	// The place: one location, as the screen has one. An event with several keeps them while the text is the same.
	if cur == nil && e.Location != "" || cur != nil && cur.location() != e.Location {
		if e.Location == "" {
			p["locations"] = nil
			p["mainLocationId"] = nil
		} else {
			p["locations"] = map[string]any{"l1": map[string]any{"@type": "Location", "name": e.Location}}
			p["mainLocationId"] = "l1"
		}
	}
	// The text: an HTML description is read as text, and is written back only when the text changed.
	was := ""
	if cur != nil {
		was = cur.Description
		if cur.DescriptionType == "text/html" {
			was = textOfHTML(was)
		}
	}
	if e.Description != was {
		p["description"] = e.Description
		p["descriptionContentType"] = "text/plain"
	}
	// The time.
	if cur == nil || !cur.sameTime(z, e) {
		start, name, duration := "", "", durationOf(e.Start, e.End, e.WholeDay)
		if e.WholeDay {
			start = e.Start.In(z).Format("2006-01-02") + "T00:00:00"
		} else {
			// The zone of the event stays; a floating one stays floating; a new one is in the account's.
			at := z
			switch {
			case cur == nil:
				name = zoneName(z)
			case cur.TimeZone != nil && !cur.ShowWithoutTime:
				if l, err := time.LoadLocation(*cur.TimeZone); err == nil {
					at, name = l, *cur.TimeZone
				}
			case cur.ShowWithoutTime: // from a day to hours: the account's zone
				name = zoneName(z)
			}
			start = e.Start.In(at).Format(localLayout)
		}
		set := func(k string, v any, was any) {
			if cur == nil || !reflect.DeepEqual(v, was) {
				p[k] = v
			}
		}
		if cur == nil {
			p["showWithoutTime"] = e.WholeDay
			p["start"], p["duration"] = start, duration
			if name != "" {
				p["timeZone"] = name
			}
		} else {
			set("showWithoutTime", e.WholeDay, cur.ShowWithoutTime)
			set("start", start, cur.Start)
			set("duration", duration, cur.Duration)
			switch {
			case e.WholeDay && cur.TimeZone != nil:
				p["timeZone"] = nil
			case name != "" && (cur.TimeZone == nil || *cur.TimeZone != name):
				p["timeZone"] = name
			}
		}
	}
	if cur == nil || cur.letter() != e.Availability && e.Availability != "" {
		a, err := availabilityOf(e.Availability, cur)
		if err != nil {
			return nil, err
		}
		maps2(p, a)
	}
	if e.Reminder != cur.reminder() {
		if e.Reminder == 0 {
			p["alerts"] = nil
		} else {
			p["alerts"] = alertOf(e.Reminder)
		}
		p["useDefaultAlerts"] = false
	}
	if !occurrence {
		if (cur == nil && e.Private) || (cur != nil && (cur.Privacy == "private" || cur.Privacy == "secret") != e.Private) {
			p["privacy"] = map[bool]string{true: "private", false: "public"}[e.Private]
		}
		if cur == nil && e.Frequence != "" {
			p["recurrenceRule"] = ruleOf(e, z)
		} else if cur != nil {
			was, _ := cur.frontEvent(z, true, "", nil)
			if !was.SameRecurrence(e) {
				if r := ruleOf(e, z); r != nil {
					p["recurrenceRule"] = r
				} else {
					p["recurrenceRule"] = nil
				}
			}
		}
	}
	s.participantsPatch(p, e, cur)
	return p, nil
}

func maps2(dst, src map[string]any) {
	for k, v := range src {
		dst[k] = v
	}
}

// reminder is the first alert of an event before its start, 0 for none: also for no event.
func (e *coreEvent) reminder() int {
	if e == nil {
		return 0
	}
	return e.reminderMinutes()
}

// sameTime says whether an event is where the screen puts it: the same start, the same end, the same kind of day.
func (e *coreEvent) sameTime(z *time.Location, o mail.Event) bool {
	a, b, ok := e.span(z)
	return ok && e.ShowWithoutTime == o.WholeDay && a.Equal(o.Start) && b.Equal(o.End)
}

// participantsPatch says the guests: the whole map for an event that has none, else a patch of the guest that comes or goes, the owner and
// the answers of the others left alone.
func (s *Store) participantsPatch(p map[string]any, e mail.Event, cur *coreEvent) {
	want := map[string]mail.Participant{}
	for _, g := range e.Participants {
		if g.Email != "" {
			want[strings.ToLower(g.Email)] = g
		}
	}
	// The organizer is the owner of the event: if the screen lists its address among the guests too, it is one participant, the owner, not two.
	delete(want, strings.ToLower(e.OrganizerEmail))
	if cur == nil || len(cur.Participants) == 0 {
		if len(want) == 0 {
			return
		}
		all := map[string]any{participantKey(e.OrganizerEmail): ownerOf(e)}
		for _, g := range want {
			all[participantKey(g.Email)] = participantOf(g)
		}
		p["participants"] = all
		return
	}
	have := map[string]string{} // the address of a guest, to its key
	for k, g := range cur.Participants {
		have[g.address()] = k
	}
	for a, g := range want {
		k, ok := have[a]
		switch {
		case !ok:
			p["participants/"+participantKey(g.Email)] = participantOf(g)
		case (cur.Participants[k].Role == "optional") != g.Optional && !cur.Participants[k].IsOwner:
			role := "required"
			if g.Optional {
				role = "optional"
			}
			p["participants/"+k+"/role"] = role
		}
	}
	for a, k := range have {
		if _, ok := want[a]; !ok && !cur.Participants[k].IsOwner {
			p["participants/"+k] = nil
		}
	}
}

// readOne reads an event of an account, or one of its dates, as the core has it.
func (s *Store) readOne(ctx context.Context, acct, id string) (*coreEvent, error) {
	_, rs, err := s.api(ctx, []string{capCore, capCalendars}, call("CalendarEvent/get", map[string]any{"accountId": acct, "ids": []string{id},
		"properties": eventProperties}, "g"))
	if err != nil {
		return nil, setError(err)
	}
	var g struct {
		List []coreEvent `json:"list"`
	}
	if err := decode(rs[0], "CalendarEvent/get", &g); err != nil {
		return nil, setError(err)
	}
	if len(g.List) != 1 {
		return nil, mail.ErrNotFound
	}
	g.List[0].acct = acct
	return &g.List[0], nil
}

// CreateEvent adds an event to its calendar (the account's default one when it names none). Its participants are kept in it and are not told.
func (s *Store) CreateEvent(ctx context.Context, e mail.Event) error {
	if len(e.Files) > 0 || len(e.Reuse) > 0 {
		return mail.ErrNotOffered
	}
	_, byID, err := s.calMap(ctx)
	if err != nil {
		return err
	}
	cal, ok := byID[cmpOr(e.CalendarID, mail.PrimaryCalendar)]
	if !ok {
		return mail.ErrNotFound
	}
	z := s.Timezone(ctx)
	p, err := s.eventPatch(z, e, nil, false)
	if err != nil {
		return err
	}
	p["calendarIds"] = map[string]any{cal.ID: true}
	return s.eventSet(ctx, cal.acct, map[string]any{"create": map[string]any{"c": p}}, "c", true)
}

// EditEvent writes what was changed of an event, or of its whole series.
func (s *Store) EditEvent(ctx context.Context, e mail.Event) error {
	return s.edit(ctx, e, "")
}

// EditOccurrence writes what was changed of one date of a series, as an exception to it.
func (s *Store) EditOccurrence(ctx context.Context, e mail.Event) error {
	if !occurrenceKey.MatchString(e.Occurrence) {
		return mail.ErrNotFound
	}
	return s.edit(ctx, e, e.Occurrence)
}

func (s *Store) edit(ctx context.Context, e mail.Event, occurrence string) error {
	if len(e.Files) > 0 || len(e.Reuse) > 0 {
		return mail.ErrNotOffered
	}
	j, byID, err := s.calMap(ctx)
	if err != nil {
		return err
	}
	acct, raw, err := j.calendarAccountOf(e.ID)
	if err != nil {
		return err
	}
	id := raw
	if occurrence != "" {
		id = raw + "_" + occurrence
	}
	cur, err := s.readOne(ctx, acct, id)
	if err != nil {
		return err
	}
	z := s.Timezone(ctx)
	p, err := s.eventPatch(z, e, cur, occurrence != "")
	if err != nil {
		return err
	}
	// The calendar: another of the same account is a patch of calendarIds; one of another account is a copy there and the original destroyed.
	var moveTo *coreCalendar
	if want, ok := byID[e.CalendarID]; ok && occurrence == "" && !e.SameCalendar && e.CalendarID != "" {
		if want.acct == acct {
			if len(cur.CalendarIDs) != 1 || !cur.CalendarIDs[want.ID] {
				p["calendarIds"] = map[string]any{want.ID: true}
			}
		} else {
			moveTo = &want
		}
	}
	if len(p) > 0 {
		// A change of the calendar alone sends nothing: the front does not ask.
		if err := s.eventSet(ctx, acct, map[string]any{"update": map[string]any{id: p}}, id, len(p) > 1 || p["calendarIds"] == nil); err != nil {
			return err
		}
	}
	if moveTo != nil {
		return s.copyEvent(ctx, acct, raw, *moveTo)
	}
	return nil
}

// copyEvent puts an event in a calendar of another account, and destroys the original once it is there (CalendarEvent/copy).
func (s *Store) copyEvent(ctx context.Context, from, id string, to coreCalendar) error {
	_, rs, err := s.api(ctx, []string{capCore, capCalendars}, call("CalendarEvent/copy", map[string]any{"fromAccountId": from, "accountId": to.acct,
		"create": map[string]any{"c": map[string]any{"id": id, "calendarIds": map[string]any{to.ID: true}}}, "onSuccessDestroyOriginal": true,
		"sendSchedulingMessages": false}, "c"))
	if err != nil {
		return setError(err)
	}
	var got struct {
		NotCreated map[string]setRefusal `json:"notCreated"`
	}
	if err := decode(rs[0], "CalendarEvent/copy", &got); err != nil {
		return setError(err)
	}
	if r, bad := got.NotCreated["c"]; bad {
		return r.created()
	}
	return nil
}

// DeleteEvent deletes an event, or one date of a series: the date is destroyed by its synthetic id, and the core makes it an exclusion of its
// series (5.9).
func (s *Store) DeleteEvent(ctx context.Context, id, occurrence string) error {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return err
	}
	if !j.calendarsOffered() {
		return mail.ErrNotOffered
	}
	acct, raw, err := j.calendarAccountOf(id)
	if err != nil {
		return err
	}
	target := raw
	if occurrence != "" {
		if !occurrenceKey.MatchString(occurrence) {
			return mail.ErrNotFound
		}
		target = raw + "_" + occurrence
	}
	// A guest who removes a cancelled meeting says nothing: the cancellation came in, and removing it does not answer it. The organizer does not know that the
	// cancellation went out (another client may have written the status without sending): the removal keeps its sending.
	send := true
	if ev, err := s.Event(ctx, id, occurrence); err == nil && ev.Cancelled && !ev.Organizer {
		send = false
	}
	return s.eventSet(ctx, acct, map[string]any{"destroy": []string{target}}, target, send)
}

// statusOfVerb is the participationStatus a reply says.
var statusOfVerb = map[string]string{"ACCEPT": "accepted", "TENTATIVE": "tentative", "DECLINE": "declined"}

// RespondInvitation answers an invitation of an event that is in the account's calendar: the answer of the account's own participant, for the
// whole event or one date (mayRSVP is all a shared calendar asks). The core sends the REPLY to the organizer (5.9.2.3), unless the person asks
// not to notify (InviteReply.Silent: the answer is only written). A word with the answer has no place in that REPLY: it is not offered, and
// asked all the same it is refused, not dropped. An identifier of a message is not an event's.
func (s *Store) RespondInvitation(ctx context.Context, id, occurrence, verb string, reply mail.InviteReply) error {
	status, ok := statusOfVerb[verb]
	if !ok {
		return mail.ErrRefused
	}
	if reply.Note != "" && !reply.Silent {
		return mail.ErrNotOffered
	}
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return err
	}
	if !j.calendarsOffered() {
		return mail.ErrNotOffered
	}
	acct, raw, err := j.calendarAccountOf(id)
	if err != nil {
		return err
	}
	target := raw
	if occurrence != "" {
		if !occurrenceKey.MatchString(occurrence) {
			return mail.ErrNotFound
		}
		target = raw + "_" + occurrence
	}
	cur, err := s.readOne(ctx, acct, target)
	if err != nil {
		return err
	}
	self, err := s.identities(ctx, j)
	if err != nil {
		return err
	}
	// The account's participants: as the core knows them (isMine: the calendar address), every one, in the order of their keys.
	patch := map[string]any{}
	keys := make([]string, 0, len(cur.Participants))
	for k := range cur.Participants {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if p := cur.Participants[k]; p.isMine(self) && p.Status != status {
			patch["participants/"+k+"/participationStatus"] = status
		}
	}
	if len(patch) == 0 {
		for _, p := range cur.Participants {
			if p.isMine(self) {
				return nil // already said
			}
		}
		return mail.ErrRefused // the account is not invited to it
	}
	return s.eventSet(ctx, acct, map[string]any{"update": map[string]any{target: patch}}, target, !reply.Silent)
}
