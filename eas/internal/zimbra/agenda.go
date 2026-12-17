package zimbra

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// un reads an item that Zimbra writes alone or in an array.
type un[T any] struct {
	V  T
	Ok bool
}

func (u *un[T]) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '[' {
		var l []T
		if err := json.Unmarshal(b, &l); err != nil {
			return err
		}
		if len(l) > 0 {
			u.V, u.Ok = l[0], true
		}
		return nil
	}
	u.Ok = true
	return json.Unmarshal(b, &u.V)
}

type instZ struct {
	S      whole  `json:"s"`
	Tzo    *whole `json:"tzo"` // absent when it equals the event's
	Dur    whole  `json:"dur"`
	RidZ   string `json:"ridZ"`
	InvID  string `json:"invId"`
	Name   string `json:"name"`
	Loc    string `json:"loc"`
	Ptst   string `json:"ptst"`
	Fba    string `json:"fba"`
	AllDay *flag  `json:"allDay"`
}

type apptZ struct {
	ID     string  `json:"id"`
	InvID  string  `json:"invId"`
	L      string  `json:"l"`
	Name   string  `json:"name"`
	Loc    string  `json:"loc"`
	Fba    string  `json:"fba"`
	Ptst   string  `json:"ptst"`
	Class  string  `json:"class"`
	AllDay flag    `json:"allDay"`
	Dur    whole   `json:"dur"`
	Tzo    whole   `json:"tzo"`
	Recur  flag    `json:"recur"`
	IsOrg  flag    `json:"isOrg"`
	Inst   []instZ `json:"inst"`
}

// dtZ is an event date.
type dtZ struct {
	D  string `json:"d"`
	TZ string `json:"tz"`
	U  whole  `json:"u"`
}

type durationZ struct {
	Neg flag  `json:"neg"`
	W   whole `json:"w"`
	D   whole `json:"d"`
	H   whole `json:"h"`
	M   whole `json:"m"`
	S   whole `json:"s"`
}

func (d durationZ) duration() time.Duration {
	return time.Duration(d.W)*7*24*time.Hour + time.Duration(d.D)*24*time.Hour + time.Duration(d.H)*time.Hour +
		time.Duration(d.M)*time.Minute + time.Duration(d.S)*time.Second
}

type compZ struct {
	Name   string `json:"name"`
	Loc    string `json:"loc"`
	Fb     string `json:"fb"`
	Class  string `json:"class"`
	Status string `json:"status"`
	Method string `json:"method"`
	UID    string `json:"uid"`
	RSVP   flag   `json:"rsvp"`
	AllDay flag   `json:"allDay"`
	IsOrg  flag   `json:"isOrg"`
	Folder string `json:"ciFolder"`
	Item   string `json:"calItemId"`
	// Tâches
	Priority  whole         `json:"priority"`
	Percent   whole         `json:"percentComplete"`
	Completed string        `json:"completed"`
	S         un[dtZ]       `json:"s"`
	E         un[dtZ]       `json:"e"`
	Dur       un[durationZ] `json:"dur"`
	Or        un[struct {
		A string `json:"a"`
		D string `json:"d"`
	}] `json:"or"`
	At []struct {
		A    string `json:"a"`
		D    string `json:"d"`
		Ptst string `json:"ptst"`
	} `json:"at"`
	Desc  un[content] `json:"desc"`
	Recur un[struct {
		Add un[struct {
			Rule un[ruleZ] `json:"rule"`
		}] `json:"add"`
	}] `json:"recur"`
	Alarm un[struct {
		Trigger un[struct {
			Rel un[durationZ] `json:"rel"`
		}] `json:"trigger"`
	}] `json:"alarm"`
}

type invZ struct {
	Comp []compZ `json:"comp"`
}

// ruleZ is the first rule of a series. What else it carries (day of the month, Nth Tuesday…)
// remains in the raw record, and goes back unchanged as long as the rhythm is not changed.
type ruleZ struct {
	Freq     string `json:"freq"`
	Interval un[struct {
		Ival whole `json:"ival"`
	}] `json:"interval"`
	Count un[struct {
		Num whole `json:"num"`
	}] `json:"count"`
	Until un[struct {
		D string `json:"d"`
	}] `json:"until"`
	ByDay un[struct {
		Wkday []struct {
			Day string `json:"day"`
		} `json:"wkday"`
	}] `json:"byday"`
}

func readDate(d dtZ, loc *time.Location, day bool) time.Time {
	if !day && d.U != 0 {
		return time.UnixMilli(int64(d.U))
	}
	if z, err := time.LoadLocation(d.TZ); err == nil && d.TZ != "" {
		loc = z
	}
	for _, f := range []string{"20060102T150405Z", "20060102T150405", "20060102"} {
		z := loc
		if strings.HasSuffix(f, "Z") {
			z = time.UTC
		}
		if t, err := time.ParseInLocation(f, d.D, z); err == nil {
			return t
		}
	}
	return time.Time{}
}

// toEvent reads a record. An all-day event ends, in Zimbra, on the last day included; in the front,
// the end is excluded.
func (c *compZ) toEvent(id string, loc *time.Location) mail.Event {
	e := mail.Event{ID: id, CalendarID: c.Folder, Title: c.Name, Location: c.Loc, WholeDay: bool(c.AllDay), Organizer: bool(c.IsOrg),
		Availability: c.Fb, Private: c.Class == "PRI", Cancelled: c.Status == "CANC" || c.Method == "CANCEL", UID: c.UID, Method: c.Method, RSVP: bool(c.RSVP)}
	e.Start = readDate(c.S.V, loc, e.WholeDay)
	e.End = readDate(c.E.V, loc, e.WholeDay)
	switch {
	case c.Dur.Ok && !c.E.Ok:
		e.End = e.Start.Add(c.Dur.V.duration()) // a record gives its end, or its duration
	case e.WholeDay:
		e.End = e.End.AddDate(0, 0, 1)
	case e.End.IsZero():
		e.End = e.Start.Add(time.Hour)
	}
	e.Description = c.Desc.V.Content
	if c.Or.Ok {
		e.OrganizerEmail, e.OrganizerName = c.Or.V.A, c.Or.V.D
	}
	for _, a := range c.At {
		e.Participants = append(e.Participants, mail.Participant{Name: a.D, Email: a.A, Response: a.Ptst})
	}
	if c.Recur.Ok {
		r := c.Recur.V.Add.V.Rule.V
		e.Recurring, e.Frequence, e.Interval, e.Repeats = true, r.Freq, max(1, int(r.Interval.V.Ival)), int(r.Count.V.Num)
		for _, j := range r.ByDay.V.Wkday {
			e.Days = append(e.Days, j.Day)
		}
		if r.Until.Ok {
			f := readDate(dtZ{D: r.Until.V.D}, loc, false).In(loc)
			e.EndSeries = time.Date(f.Year(), f.Month(), f.Day(), 0, 0, 0, 0, loc)
		}
	}
	if c.Alarm.Ok {
		e.Reminder = int(c.Alarm.V.Trigger.V.Rel.V.duration().Minutes())
	}
	return e
}

// CreateCalendar adds a calendar, checked: nobody creates a calendar in order not to see it.
func (s *Store) CreateCalendar(ctx context.Context, name, nuance string) error {
	indices := map[string]int{"bleu": 1, "sarcelle": 2, "violet": 4, "rose": 5, "orange": 9}
	return errorFolder(s.call(ctx, "CreateFolder", map[string]any{"_jsns": nsMail, "folder": map[string]any{
		"name": name, "l": idRoot, "view": "appointment", "f": "#", "color": indices[nuance]}}, nil))
}

// Calendars reads the account's calendars, then those shared with it.
func (s *Store) Calendars(ctx context.Context) ([]mail.Folder, error) {
	var rep struct {
		Folder []folderZ `json:"folder"`
	}
	if err := s.call(ctx, "GetFolder", map[string]any{"_jsns": nsMail, "view": "appointment", "tr": 1}, &rep); err != nil {
		return nil, err
	}
	var personal, shares []mail.Folder
	var walk func(d *folderZ, prof int)
	walk = func(d *folderZ, prof int) {
		for i := range d.Folder {
			e := &d.Folder[i]
			if e.ID == idTrash {
				continue // a deleted calendar is no longer an active calendar: see trashed
			}
			if e.View == "appointment" {
				f := mail.Folder{ID: e.ID, Name: e.Name, Short: e.Name, Icon: "folder", Depth: prof, View: "appointment",
					Color: color(e.Color, e.RGB), Ticked: strings.Contains(e.F, "#")}
				if e.ID == mail.PrimaryCalendar {
					f.Icon, f.Name, f.Short = "cal", "Agenda", ""
				}
				personal = append(personal, f)
			}
			walk(e, prof+1)
		}
		for i := range d.Link {
			l := &d.Link[i]
			if l.View == "appointment" && !bool(l.Broken) {
				shares = append(shares, mail.Folder{ID: l.ID, Name: l.Name, Short: l.Name, Icon: "user", Share: true, Link: true, Owner: l.Owner,
					Rights: l.Perm, View: "appointment", Color: color(l.Color, l.RGB), Ticked: strings.Contains(l.F, "#"),
					Remote: l.ZID + ":" + strconv.Itoa(int(l.RID))})
			}
		}
	}
	if len(rep.Folder) > 0 {
		walk(&rep.Folder[0], 0)
	}
	return append(append(personal, shares...), trashed(&rep, "appointment")...), nil
}

// Events lists the occurrences of the calendars between two dates. The server expands the
// recurrences: a series arrives with one occurrence per date.
func (s *Store) Events(ctx context.Context, calendars []mail.Folder, start, end time.Time) ([]mail.Event, error) {
	if len(calendars) == 0 {
		return nil, nil
	}
	loc := s.Timezone(ctx)
	ids := make([]string, len(calendars))
	folder := map[string]mail.Folder{}
	for i, a := range calendars {
		ids[i] = "inid:" + a.ID // they come from the server, not from the request
		folder[a.ID] = a
		if a.Remote != "" {
			folder[a.Remote] = a
		}
	}
	var out []mail.Event
	for offset := 0; offset < 2000; offset += 500 {
		var rep struct {
			Appt []apptZ `json:"appt"`
			More flag    `json:"more"`
		}
		err := s.call(ctx, "Search", map[string]any{"_jsns": nsMail, "types": "appointment", "sortBy": "none", "limit": 500, "offset": offset,
			"calExpandInstStart": start.UnixMilli(), "calExpandInstEnd": end.UnixMilli(), "query": strings.Join(ids, " OR ")}, &rep)
		if err != nil {
			return nil, err
		}
		for i := range rep.Appt {
			out = append(out, rep.Appt[i].occurrences(folder[rep.Appt[i].L], loc)...)
		}
		if !rep.More {
			break
		}
	}
	return out, nil
}

// accountResponse says what the account replied to a received invitation. The message does not
// carry it: the reply lives on the event. If it is not found, the mail remains readable.
func (s *Store) accountResponse(ctx context.Context, item string, e mail.Event) string {
	if item == "" {
		return e.Response
	}
	var rep struct {
		Appt []apptZ `json:"appt"`
	}
	err := s.call(ctx, "Search", map[string]any{"_jsns": nsMail, "types": "appointment", "sortBy": "none", "limit": 1,
		"calExpandInstStart": e.Start.UnixMilli(), "calExpandInstEnd": e.End.UnixMilli() + 1, "query": "item:" + item}, &rep)
	if err != nil || len(rep.Appt) == 0 {
		return e.Response
	}
	a := rep.Appt[0]
	for _, i := range a.Inst {
		if i.Ptst != "" {
			return i.Ptst
		}
	}
	return a.Ptst
}

// occurrences expands an event. An occurrence carries only what differs from its series.
func (a *apptZ) occurrences(f mail.Folder, loc *time.Location) []mail.Event {
	out := make([]mail.Event, 0, len(a.Inst))
	for _, i := range a.Inst {
		e := mail.Event{ID: a.InvID, CalendarID: f.ID, Color: f.Color, Title: a.Name, Location: a.Loc, WholeDay: bool(a.AllDay),
			Organizer: bool(a.IsOrg), Response: a.Ptst, Recurring: bool(a.Recur), Availability: a.Fba, Private: a.Class == "PRI"}
		dur := int64(a.Dur)
		if i.Dur != 0 {
			dur = int64(i.Dur)
		}
		// ridZ also arrives for a simple event: only a series has separate dates.
		if a.Recur {
			e.Occurrence = i.RidZ
			// A date already modified has its own invitation. The identifier remains that of the
			// series,
			// which only the original invitation allows to modify; the other travels with the date.
			if i.InvID != "" && i.InvID != a.InvID {
				e.Occurrence += separatorOccurrence + i.InvID
			}
		}
		if i.Name != "" {
			e.Title = i.Name
		}
		if i.Loc != "" {
			e.Location = i.Loc
		}
		if i.Ptst != "" {
			e.Response = i.Ptst
		}
		if i.Fba != "" {
			e.Availability = i.Fba
		}
		if i.AllDay != nil {
			e.WholeDay = bool(*i.AllDay)
		}
		if e.WholeDay {
			// A whole day is read at the time of its own zone: s+tzo falls at midnight, and that
			// is the day displayed, wherever the account is.
			tzo := int64(a.Tzo)
			if i.Tzo != nil {
				tzo = int64(*i.Tzo)
			}
			j := time.UnixMilli(int64(i.S) + tzo).UTC()
			e.Start = time.Date(j.Year(), j.Month(), j.Day(), 0, 0, 0, 0, loc)
			e.End = e.Start.AddDate(0, 0, max(1, int((dur+12*3600*1000)/(24*3600*1000))))
		} else {
			e.Start = time.UnixMilli(int64(i.S))
			e.End = e.Start.Add(time.Duration(dur) * time.Millisecond)
		}
		out = append(out, e)
	}
	return out
}

// separatorOccurrence separates, in Occurrence, the date from the invitation that is its own.
const separatorOccurrence = "|"

// card reads an invitation, in two forms: read for the front, and raw, to send back what the screen
// does not show. neuter=0: the raw HTML is never displayed, it goes back to the server.
func (s *Store) card(ctx context.Context, inv string) (*compZ, map[string]any, []partZ, error) {
	var rep struct {
		M []struct {
			Inv []struct {
				Comp []json.RawMessage `json:"comp"`
			} `json:"inv"`
			MP []partZ `json:"mp"`
		} `json:"m"`
	}
	if err := s.call(ctx, "GetMsg", map[string]any{"_jsns": nsMail, "m": map[string]any{"id": inv, "neuter": 0}}, &rep); err != nil {
		return nil, nil, nil, err
	}
	if len(rep.M) == 0 || len(rep.M[0].Inv) == 0 || len(rep.M[0].Inv[0].Comp) == 0 {
		return nil, nil, nil, mail.ErrNotFound
	}
	var c compZ
	var rawSource map[string]any
	if err := json.Unmarshal(rep.M[0].Inv[0].Comp[0], &c); err != nil {
		return nil, nil, nil, err
	}
	if err := json.Unmarshal(rep.M[0].Inv[0].Comp[0], &rawSource); err != nil {
		return nil, nil, nil, err
	}
	return &c, rawSource, rep.M[0].MP, nil
}

// Event reads a complete record. Its ID remains that of the series, even for a modified date.
func (s *Store) Event(ctx context.Context, id, occurrence string) (*mail.Event, error) {
	inv := id
	if _, x, ok := strings.Cut(occurrence, separatorOccurrence); ok {
		inv = x
	}
	c, _, mp, err := s.card(ctx, inv)
	if err != nil {
		return nil, err
	}
	e := c.toEvent(id, s.Timezone(ctx))
	if e.Description == "" {
		e.Description = textPlain(mp)
	}
	return &e, nil
}

// textPlain looks for the plain text of a message: that is where Zimbra stores a description.
func textPlain(l []partZ) string {
	for _, p := range l {
		if strings.HasPrefix(p.CT, "text/plain") && p.Content != "" {
			return p.Content
		}
		if t := textPlain(p.MP); t != "" {
			return t
		}
	}
	return ""
}

func dateOf(t time.Time, loc *time.Location, day bool) map[string]any {
	if day {
		return map[string]any{"d": t.In(loc).Format("20060102")}
	}
	if n := loc.String(); n == "" || n == "Local" || n == "UTC" {
		return map[string]any{"d": t.UTC().Format("20060102T150405Z")}
	}
	return map[string]any{"d": t.In(loc).Format("20060102T150405"), "tz": loc.String()}
}

// ruleOf writes the rhythm of a series.
func ruleOf(e *mail.Event, loc *time.Location) map[string]any {
	r := map[string]any{"freq": e.Frequence, "interval": map[string]any{"ival": max(1, e.Interval)}}
	if e.Frequence == "WEE" && len(e.Days) > 0 {
		var l []any
		for _, j := range e.Days {
			l = append(l, map[string]any{"day": j})
		}
		r["byday"] = map[string]any{"wkday": l}
	}
	if !e.EndSeries.IsZero() {
		// UNTIL: a date, or a time in UTC. The last day is included.
		d := e.EndSeries.Format("20060102")
		if !e.WholeDay {
			f := e.EndSeries.In(loc)
			d = time.Date(f.Year(), f.Month(), f.Day(), 23, 59, 59, 0, loc).UTC().Format("20060102T150405Z")
		}
		r["until"] = map[string]any{"d": d}
	}
	if e.Repeats > 0 {
		r["count"] = map[string]any{"num": e.Repeats}
	}
	return r
}

// component writes an event for Zimbra.
func component(e *mail.Event, loc *time.Location) map[string]any {
	fb := e.Availability
	if fb == "" {
		fb = "B"
	}
	class := "PUB"
	if e.Private {
		class = "PRI"
	}
	transp := "O"
	if fb == "F" {
		transp = "T"
	}
	end := e.End
	if e.WholeDay {
		end = end.AddDate(0, 0, -1) // in Zimbra, the last day is included
	}
	c := map[string]any{"name": e.Title, "loc": e.Location, "fb": fb, "class": class, "transp": transp, "status": "CONF",
		"allDay": e.WholeDay, "s": dateOf(e.Start, loc, e.WholeDay), "e": dateOf(end, loc, e.WholeDay)}
	if e.OrganizerEmail != "" {
		o := map[string]any{"a": e.OrganizerEmail, "d": e.OrganizerName}
		if e.OrganizerBy != "" {
			o["sentBy"] = e.OrganizerBy
		}
		c["or"] = o
	}
	var at []any
	for _, p := range e.Participants {
		x := map[string]any{"a": p.Email, "role": "REQ", "ptst": "NE", "rsvp": 1}
		if p.Name != "" {
			x["d"] = p.Name
		}
		at = append(at, x)
	}
	if len(at) > 0 {
		c["at"] = at
	}
	if e.Frequence != "" {
		c["recur"] = map[string]any{"add": map[string]any{"rule": ruleOf(e, loc)}}
	}
	if e.Reminder > 0 {
		c["alarm"] = map[string]any{"action": "DISPLAY", "trigger": map[string]any{"rel": map[string]any{"related": "START", "neg": 1, "m": e.Reminder}}}
	}
	return c
}

// messageInvitation writes the message that carries an event and has it forwarded to its guests.
func messageInvitation(e *mail.Event, comp map[string]any) map[string]any {
	m := map[string]any{"su": content{e.Title}, "inv": map[string]any{"comp": []any{comp}},
		"mp": []any{map[string]any{"ct": "text/plain", "content": content{e.Description}}}}
	if e.CalendarID != "" {
		m["l"] = e.CalendarID
	}
	var recipient []any
	for _, p := range e.Participants {
		recipient = append(recipient, map[string]any{"a": p.Email, "t": "t"})
	}
	if len(recipient) > 0 {
		m["e"] = recipient
	}
	return m
}

// CreateEvent adds an event, and invites its participants.
func (s *Store) CreateEvent(ctx context.Context, e mail.Event) error {
	comp := component(&e, s.Timezone(ctx))
	return s.call(ctx, "CreateAppointment", map[string]any{"_jsns": nsMail, "m": messageInvitation(&e, comp)}, nil)
}

// patch puts back onto a rewritten record what came from the original record and that the user did
// not change. ModifyAppointment replaces everything: without this, saving a title would flatten a
// biweekly series, erase the guests' replies and lose the email reminders.
func patch(c, rawSource map[string]any, old, e *mail.Event) {
	if old.Start.Equal(e.Start) && old.End.Equal(e.End) && old.WholeDay == e.WholeDay {
		delete(c, "e")
		for _, k := range []string{"s", "e", "dur"} {
			if v, ok := rawSource[k]; ok {
				c[k] = v
			}
		}
	}
	if r, ok := rawSource["recur"]; ok && old.SameRecurrence(*e) {
		c["recur"] = r
	}
	if a, ok := rawSource["alarm"]; ok && old.Reminder == e.Reminder {
		c["alarm"] = a
	}
	if o, ok := rawSource["or"]; ok {
		c["or"] = o
	}
	known := map[string]any{}
	for _, a := range elements(rawSource["at"]) {
		known[strings.ToLower(fieldText(a, "a"))] = a
	}
	var at []any
	for i, p := range elementsAt(c) {
		if x, ok := known[strings.ToLower(e.Participants[i].Email)]; ok {
			at = append(at, x)
		} else {
			at = append(at, p)
		}
	}
	if len(at) > 0 {
		c["at"] = at
	}
	// The record says public or private; an intermediate value remains the server's.
	if !e.Private && fieldText(rawSource, "class") == "CON" {
		c["class"] = "CON"
	}
	if t, ok := rawSource["transp"]; ok && old.Availability == e.Availability {
		c["transp"] = t
	}
	for _, k := range []string{"status", "category", "comment", "contact", "geo", "url", "xprop", "priority"} {
		if v, ok := rawSource[k]; ok {
			c[k] = v
		}
	}
}

func elementsAt(c map[string]any) []any {
	l, _ := c["at"].([]any)
	return l
}

// descriptionHTML keeps the formatting of a description that was not changed.
func descriptionHTML(m, rawSource map[string]any, old, e *mail.Event) {
	h := elements(rawSource["descHtml"])
	if len(h) == 0 || fieldText(h[0], "_content") == "" || !sameText(old.Description, e.Description) {
		return
	}
	m["mp"] = []any{map[string]any{"ct": "multipart/alternative", "mp": []any{
		map[string]any{"ct": "text/plain", "content": content{e.Description}},
		map[string]any{"ct": "text/html", "content": content{fieldText(h[0], "_content")}}}}}
}

// sameText compares a description with what a form returns: an input field changes the line
// endings, and that is not a modification.
func sameText(a, b string) bool {
	net := func(s string) string { return strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), " \n") }
	return net(a) == net(b)
}

// rewrite prepares the modification of an invitation from its original record.
func (s *Store) rewrite(ctx context.Context, inv string, e *mail.Event) (comp, m, rawSource map[string]any, err error) {
	c, rawSource, mp, err := s.card(ctx, inv)
	if err != nil {
		return nil, nil, nil, err
	}
	loc := s.Timezone(ctx)
	old := c.toEvent(inv, loc)
	if old.Description == "" {
		old.Description = textPlain(mp)
	}
	comp = component(e, loc)
	patch(comp, rawSource, &old, e)
	m = messageInvitation(e, comp)
	descriptionHTML(m, rawSource, &old, e)
	// The message is rebuilt from the request: an attachment not cited there disappears.
	if attachment := attachmentsOf(mp, inv); len(attachment) > 0 {
		m["attach"] = map[string]any{"mp": attachment}
	}
	// On a shared calendar, the folder's local id looks like a move on the owner's side, and Zimbra
	// then does not notify the guests.
	if e.SameCalendar {
		delete(m, "l")
	}
	return comp, m, rawSource, nil
}

// attachmentsOf lists the attachments of an invitation, to be taken over as they are.
func attachmentsOf(l []partZ, inv string) []any {
	var out []any
	for _, p := range l {
		if p.CD == "attachment" && p.Part != "" {
			out = append(out, map[string]any{"mid": inv, "part": p.Part})
		}
		out = append(out, attachmentsOf(p.MP, inv)...)
	}
	return out
}

// EditEvent replaces an event, or its whole series.
func (s *Store) EditEvent(ctx context.Context, e mail.Event) error {
	_, m, _, err := s.rewrite(ctx, e.ID, &e)
	if err != nil {
		return err
	}
	return s.call(ctx, "ModifyAppointment", map[string]any{"_jsns": nsMail, "id": e.ID, "comp": 0, "m": m}, nil)
}

// EditOccurrence modifies a single date of a series. The first time, it becomes an
// exception; afterwards it has its own invitation, which is modified like an event.
func (s *Store) EditOccurrence(ctx context.Context, e mail.Event) error {
	rid, inv, alreadyModified := strings.Cut(e.Occurrence, separatorOccurrence)
	source, query := e.ID, "CreateAppointmentException"
	if alreadyModified {
		source, query = inv, "ModifyAppointment"
	}
	e.Frequence, e.Days, e.Interval, e.Repeats, e.EndSeries = "", nil, 0, 0, time.Time{} // a date does not repeat
	comp, m, rawSource, err := s.rewrite(ctx, source, &e)
	if err != nil {
		return err
	}
	delete(comp, "recur")
	comp["exceptId"] = map[string]any{"d": rid}
	if x, ok := rawSource["exceptId"]; ok {
		comp["exceptId"] = x
	}
	return s.call(ctx, query, map[string]any{"_jsns": nsMail, "id": source, "comp": 0, "m": m}, nil)
}

// DeleteEvent cancels an event or an occurrence, and notifies its participants.
func (s *Store) DeleteEvent(ctx context.Context, id, occurrence string) error {
	rid, _, _ := strings.Cut(occurrence, separatorOccurrence)
	body := map[string]any{"_jsns": nsMail, "id": id, "comp": 0}
	if rid != "" {
		body["inst"] = map[string]any{"d": rid}
	}
	if e, err := s.Event(ctx, id, occurrence); err == nil && e.Organizer && len(e.Participants) > 0 {
		var recipient []any
		for _, p := range e.Participants {
			recipient = append(recipient, map[string]any{"a": p.Email, "t": "t"})
		}
		body["m"] = map[string]any{"e": recipient, "su": content{"Annulé : " + e.Title},
			"mp": []any{map[string]any{"ct": "text/plain", "content": content{"Cet événement est annulé."}}}}
	} else if errors.Is(err, mail.ErrSession) {
		return err
	}
	return s.call(ctx, "CancelAppointment", body, nil)
}

// RespondInvitation replies to an invitation and notifies the organizer. A date never yet modified
// is designated within the series; a date already modified has its own invitation.
func (s *Store) RespondInvitation(ctx context.Context, id, occurrence, verb string) error {
	body := map[string]any{"_jsns": nsMail, "id": id, "compNum": 0, "verb": verb, "updateOrganizer": 1}
	if rid, inv, modified := strings.Cut(occurrence, separatorOccurrence); modified {
		body["id"] = inv
	} else if rid != "" {
		body["exceptId"] = map[string]any{"d": rid}
	}
	return s.call(ctx, "SendInviteReply", body, nil)
}

// TickCalendar says whether a calendar is displayed.
func (s *Store) TickCalendar(ctx context.Context, id string, ticked bool) error {
	op := "!check"
	if ticked {
		op = "check"
	}
	return s.call(ctx, "FolderAction", map[string]any{"_jsns": nsMail, "action": map[string]any{"id": id, "op": op}}, nil)
}

// Availabilities says when these addresses are busy.
func (s *Store) Availabilities(ctx context.Context, addresses []string, start, end time.Time) (map[string][]mail.Slot, error) {
	type span struct {
		S whole `json:"s"`
		E whole `json:"e"`
	}
	var rep struct {
		Usr []struct {
			ID string `json:"id"`
			B  []span `json:"b"`
			T  []span `json:"t"`
			U  []span `json:"u"`
		} `json:"usr"`
	}
	if err := s.call(ctx, "GetFreeBusy", map[string]any{"_jsns": nsMail, "s": start.UnixMilli(), "e": end.UnixMilli(), "name": strings.Join(addresses, ",")}, &rep); err != nil {
		return nil, err
	}
	out := map[string][]mail.Slot{}
	for _, u := range rep.Usr {
		for _, g := range []struct {
			state string
			l     []span
		}{{"b", u.B}, {"t", u.T}, {"u", u.U}} {
			for _, p := range g.l {
				out[u.ID] = append(out[u.ID], mail.Slot{Start: time.UnixMilli(int64(p.S)), End: time.UnixMilli(int64(p.E)), State: g.state})
			}
		}
	}
	return out, nil
}

// Timezone reads the account's time zone. Failing that, that of the front's server.
func (s *Store) Timezone(ctx context.Context) *time.Location {
	var rep struct {
		Attrs struct {
			TZ string `json:"zimbraPrefTimeZoneId"`
		} `json:"_attrs"`
	}
	err := s.call(ctx, "GetPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "pref": []any{map[string]any{"name": "zimbraPrefTimeZoneId"}}}, &rep)
	if err != nil {
		slog.Warn("fuseau du compte", "err", fmt.Errorf("lecture : %w", err))
		return time.Local
	}
	loc, err := time.LoadLocation(rep.Attrs.TZ)
	if err != nil || rep.Attrs.TZ == "" {
		return time.Local
	}
	return loc
}
