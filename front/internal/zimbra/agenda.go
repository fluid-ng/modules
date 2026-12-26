// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	stdhtml "html"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"

	"github.com/fluid-ng/modules/front/internal/i18n"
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
	// OtherAtt: this date's own, when it differs from its series'.
	OtherAtt *flag `json:"otherAtt"`
}

type apptZ struct {
	ID     string `json:"id"`
	TN     string `json:"tn"`
	InvID  string `json:"invId"`
	L      string `json:"l"`
	Name   string `json:"name"`
	Loc    string `json:"loc"`
	Fba    string `json:"fba"`
	Ptst   string `json:"ptst"`
	Class  string `json:"class"`
	AllDay flag   `json:"allDay"`
	Dur    whole  `json:"dur"`
	Tzo    whole  `json:"tzo"`
	Recur  flag   `json:"recur"`
	IsOrg  flag   `json:"isOrg"`
	// OtherAtt: attendees besides the organizer, in the search's summary (Classic's
	// otherAttendees).
	OtherAtt flag    `json:"otherAtt"`
	Inst     []instZ `json:"inst"`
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
	TN     string `json:"-"` // the item's labels: GetMsg gives them on the message, not on the component
	UID    string `json:"uid"`
	Name   string `json:"name"`
	Loc    string `json:"loc"`
	Fb     string `json:"fb"`
	Class  string `json:"class"`
	Status string `json:"status"`
	Method string `json:"method"`
	Seq    whole  `json:"seq"`
	// ExceptID is the date of a series a mail's invitation is about.
	ExceptID un[dtZ] `json:"exceptId"`
	AllDay   flag    `json:"allDay"`
	IsOrg    flag    `json:"isOrg"`
	Folder   string  `json:"ciFolder"`
	Item     string  `json:"calItemId"`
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
		A      string `json:"a"`
		D      string `json:"d"`
		Ptst   string `json:"ptst"`
		Role   string `json:"role"`
		Cutype string `json:"cutype"`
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
			Abs un[dtZ]       `json:"abs"` // a task's, as Classic sets it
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
	e := mail.Event{ID: id, UID: c.UID, CalendarID: c.Folder, Title: c.Name, Location: c.Loc, WholeDay: bool(c.AllDay), Organizer: bool(c.IsOrg),
		Availability: c.Fb, Private: c.Class == "PRI", Cancelled: c.Status == "CANC" || c.Method == "CANCEL", Method: c.Method}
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
	// A resource is RES (ROO, which Classic defines, too); a room is the one the location names,
	// as Classic decides (ZmAppt._setAttendees). The location keeps what was typed.
	var rooms []mail.Participant
	for _, a := range c.At {
		p := mail.Participant{Name: a.D, Email: a.A, Response: a.Ptst, Optional: a.Role == "OPT"}
		if a.Cutype == "RES" || a.Cutype == "ROO" {
			p.Resource = mail.ResourceEquipment
			if mail.IsRoom(c.Loc, p) {
				p.Resource = mail.ResourceRoom
				rooms = append(rooms, p)
			}
		}
		e.Participants = append(e.Participants, p)
	}
	if len(rooms) > 0 {
		e.Location = mail.TypedPlace(c.Loc, rooms)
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
		if e.Reminder == 0 && c.Alarm.V.Trigger.V.Rel.Ok {
			e.Reminder = mail.ReminderAtStart // at the time it starts, as Classic offers it
		}
	}
	return e
}

// indexColor is the server's number for a palette color; 0, « none », for an unknown name.
func indexColor(name string) int {
	return max(slices.Index(colorsClassic[:], name), 0)
}

// CreateCalendar adds a calendar, checked: nobody creates a calendar in order not to see it.
func (s *Store) CreateCalendar(ctx context.Context, name, nuance string) error {
	return errorFolder(s.call(ctx, "CreateFolder", map[string]any{"_jsns": nsMail, "folder": map[string]any{
		"name": name, "l": idRoot, "view": "appointment", "f": "#", "color": indexColor(nuance)}}, nil))
}

// SubscribeCalendar creates the calendar with its address, as Classic's ZmNewCalendarDialog does
// after ZmExternalCalendarDialog (url, f « # » or « b# » to stay out of free/busy): the server
// reads it at once, the creation failing when it cannot.
func (s *Store) SubscribeCalendar(ctx context.Context, name, nuance, address string, excludeBusy bool) error {
	flags := "#"
	if excludeBusy {
		flags = "b#"
	}
	return errorFeed(errorFolder(s.call(ctx, "CreateFolder", map[string]any{"_jsns": nsMail, "folder": map[string]any{
		"name": name, "l": idRoot, "view": "appointment", "f": flags, "color": indexColor(nuance), "url": address}}, nil)))
}

// SyncCalendar reads the address again (FolderAction sync), as Classic's « Synchroniser ».
func (s *Store) SyncCalendar(ctx context.Context, id string) error {
	return errorFeed(s.call(ctx, "FolderAction", map[string]any{"_jsns": nsMail, "action": map[string]any{"id": id, "op": "sync"}}, nil))
}

// errorFeed says that the server could not read a calendar's address: any other refusal of the
// server, the name's being translated by errorFolder.
func errorFeed(err error) error {
	var f *Fault
	if errors.As(err, &f) {
		return fmt.Errorf("%w: %s (%s)", mail.ErrUnreadable, f.Reason, f.Code)
	}
	return err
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
					Ticked: strings.Contains(e.F, "#"), NoFreeBusy: strings.Contains(e.F, "b"), Feed: e.URL}
				f.Color, f.RGB = tint(e.Color, e.RGB, calendarColorDefault)
				if e.ID == mail.PrimaryCalendar {
					f.Icon, f.Name, f.Short = "cal", i18n.From(ctx).T("Calendar"), ""
				}
				personal = append(personal, f)
			}
			walk(e, prof+1)
		}
		for i := range d.Link {
			l := &d.Link[i]
			if l.View == "appointment" && !bool(l.Broken) {
				f := mail.Folder{ID: l.ID, Name: l.Name, Short: l.Name, Icon: "user", Share: true, Link: true, Owner: l.Owner,
					Rights: l.Perm, View: "appointment", Ticked: strings.Contains(l.F, "#"), Remote: l.ZID + ":" + strconv.Itoa(int(l.RID))}
				f.Color, f.RGB = tint(l.Color, l.RGB, calendarColorDefault)
				shares = append(shares, f)
			}
		}
	}
	if len(rep.Folder) > 0 {
		walk(&rep.Folder[0], 0)
	}
	return append(append(personal, shares...), trashed(&rep, "appointment")...), nil
}

// BusyDays gives the days on which the calendars have an occurrence (GetMiniCal), as Classic's small
// calendar asks for them: the server expands the series, resolves the shares, and reads the days
// in the account's time zone. A calendar it cannot read is left out (an error of its own in the
// answer), not the others.
func (s *Store) BusyDays(ctx context.Context, calendars []mail.Folder, start, end time.Time) (map[string]bool, error) {
	out := map[string]bool{}
	if len(calendars) == 0 {
		return out, nil
	}
	folders := make([]map[string]any, len(calendars))
	for i, a := range calendars {
		folders[i] = map[string]any{"id": a.ID}
	}
	var rep struct {
		Date []json.RawMessage `json:"date"`
	}
	if err := s.call(ctx, "GetMiniCal", map[string]any{"_jsns": nsMail, "s": start.UnixMilli(), "e": end.UnixMilli(), "folder": folders}, &rep); err != nil {
		return nil, err
	}
	for _, raw := range rep.Date {
		// <date>20261114</date>: {"_content": "20261114"}, or the bare text.
		var day struct {
			Content string `json:"_content"`
		}
		if json.Unmarshal(raw, &day) != nil {
			_ = json.Unmarshal(raw, &day.Content)
		}
		if t, err := time.Parse("20060102", day.Content); err == nil {
			out[t.Format("2006-01-02")] = true
		}
	}
	return out, nil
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
	tags := tagReader{s: s}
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
			l, err := tags.read(ctx, rep.Appt[i].TN)
			if err != nil {
				return nil, err
			}
			for _, e := range rep.Appt[i].occurrences(folder[rep.Appt[i].L], loc) {
				e.Tags = l
				out = append(out, e)
			}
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
		e := mail.Event{ID: a.InvID, CalendarID: f.ID, Color: f.Color, RGB: f.RGB, Title: a.Name, Location: mail.PlaceLabel(a.Loc), WholeDay: bool(a.AllDay),
			Organizer: bool(a.IsOrg), Response: a.Ptst, Recurring: bool(a.Recur), Availability: a.Fba, Private: a.Class == "PRI", Guests: bool(a.OtherAtt)}
		if i.OtherAtt != nil {
			e.Guests = bool(*i.OtherAtt)
		}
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
			e.Location = mail.PlaceLabel(i.Loc)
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
			TN string  `json:"tn"`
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
	c.TN = rep.M[0].TN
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
	e.Read = inv
	if e.Description == "" {
		e.Description = textPlain(mp)
	}
	e.Attachments = eventAttachments(i18n.From(ctx), mp)
	if e.Tags, err = (&tagReader{s: s}).read(ctx, c.TN); err != nil {
		return nil, err
	}
	return &e, nil
}

// eventAttachments are an invitation's files, an event's or a task's: Zimbra marks them as
// attachments, apart from its description and its iCalendar part.
func eventAttachments(lang *i18n.Lang, l []partZ) []mail.Attachment {
	var out []mail.Attachment
	for _, p := range l {
		if p.CD == "attachment" {
			out = append(out, attachment(lang, p, strings.ToLower(p.CT)))
		}
		out = append(out, eventAttachments(lang, p.MP)...)
	}
	return out
}

// attachNode is what a write of an event or a task attaches, as Classic sends it (ZmCalItem,
// common to both, _getInviteFromRequest): the uploads (aid), then the parts carried (mp), a part
// with no message being the record's own (inv). Unless the form chose (reuseSet), the record keeps
// its own (kept). Nil when there is nothing.
func attachNode(files []string, reuse []mail.Reuse, reuseSet bool, kept []any, inv string) map[string]any {
	if reuseSet {
		kept = nil
		for _, r := range reuse {
			kept = append(kept, map[string]any{"mid": cmp.Or(r.Msg, inv), "part": r.Part})
		}
	}
	if len(files) == 0 && len(kept) == 0 {
		return nil
	}
	n := map[string]any{}
	if len(files) > 0 {
		n["aid"] = strings.Join(files, ",")
	}
	if len(kept) > 0 {
		n["mp"] = kept
	}
	return n
}

// EventAttachment returns a file of the invitation it belongs to: a date modified has its own.
func (s *Store) EventAttachment(ctx context.Context, id, occurrence, part string) (*mail.AttachmentBlob, error) {
	inv := id
	if _, x, ok := strings.Cut(occurrence, separatorOccurrence); ok {
		inv = x
	}
	return s.AttachmentBlob(ctx, inv, part)
}

// EventOriginal reads the invitation raw, the date's own when it has one (ContentServlet: the
// calendar item's subpart message, id apptId-invId).
func (s *Store) EventOriginal(ctx context.Context, id, occurrence string) (*mail.AttachmentBlob, error) {
	inv := id
	if _, x, ok := strings.Cut(occurrence, separatorOccurrence); ok {
		inv = x
	}
	return s.rawSource(ctx, inv)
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
	var rooms []mail.Participant
	for _, p := range e.Participants {
		if p.Resource == mail.ResourceRoom {
			rooms = append(rooms, p)
		}
	}
	c := map[string]any{"name": e.Title, "loc": mail.PlaceOf(rooms, e.Location), "fb": fb, "class": class, "transp": transp, "status": "CONF",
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
		if p.Optional {
			x["role"] = "OPT" // ZmCalItem.ROLE_OPTIONAL: Classic's « Facultatif »
		}
		if p.Resource != "" {
			// As Classic writes a resource (ZmAppt._addAttendeeToSoap): no part to take, an answer
			// asked for, which the server gives by itself.
			x["role"], x["cutype"] = "NON", "RES"
		}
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
	// At the time it starts (ReminderAtStart): 0 minutes before, as Classic writes it (_setReminderUnits).
	if e.Reminder != 0 {
		c["alarm"] = map[string]any{"action": "DISPLAY", "trigger": map[string]any{"rel": map[string]any{"related": "START", "neg": 1, "m": max(e.Reminder, 0)}}}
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
	m := messageInvitation(&e, comp)
	if a := attachNode(e.Files, e.Reuse, e.ReuseSet, nil, ""); a != nil {
		m["attach"] = a
	}
	return s.call(ctx, "CreateAppointment", map[string]any{"_jsns": nsMail, "m": m}, nil)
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
	// The message is rebuilt from the request: an attachment not cited there disappears. Unless
	// the form chose, the record keeps its own.
	if a := attachNode(e.Files, e.Reuse, e.ReuseSet, attachmentsOf(mp, inv), inv); a != nil {
		m["attach"] = a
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
	for _, a := range eventAttachments(i18n.English, l) { // only the part numbers are read
		out = append(out, map[string]any{"mid": inv, "part": a.Part})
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
		body["m"] = map[string]any{"e": recipient, "su": content{i18n.From(ctx).Tf("Cancelled: %s", e.Title)},
			"mp": []any{map[string]any{"ct": "text/plain", "content": content{i18n.From(ctx).T("This event is cancelled.")}}}}
	} else if errors.Is(err, mail.ErrSession) {
		return err
	}
	return s.call(ctx, "CancelAppointment", body, nil)
}

// replySubjects prefix the subject of a reply written by hand, as the server prefixes its own
// (CalendarMailSender.getReplySubject; ZsMsg_fr writes « À confirmé », which is a slip).
var replySubjects = map[string]string{"ACCEPT": i18n.Mark("Accepted: %s"), "TENTATIVE": i18n.Mark("To be confirmed: %s"), "DECLINE": i18n.Mark("Declined: %s")}

// RespondInvitation replies to an invitation. The organizer is told, by the server's message or by
// a note to them (an <m>, which the server sends with the reply's iCalendar), unless the reply is
// silent (updateOrganizer=0). A date never yet modified is designated within the series; a date
// already modified has its own invitation.
func (s *Store) RespondInvitation(ctx context.Context, id, occurrence, verb string, reply mail.InviteReply) error {
	body := map[string]any{"_jsns": nsMail, "id": id, "compNum": 0, "verb": verb, "updateOrganizer": 1}
	if reply.Silent {
		body["updateOrganizer"] = 0
	}
	if rid, inv, modified := strings.Cut(occurrence, separatorOccurrence); modified {
		body["id"] = inv
	} else if rid != "" {
		body["exceptId"] = map[string]any{"d": rid}
	}
	if note := strings.TrimSpace(reply.Note); note != "" && !reply.Silent {
		e, err := s.Event(ctx, id, occurrence)
		if err != nil {
			return err
		}
		if e.OrganizerEmail != "" {
			to := map[string]any{"a": e.OrganizerEmail, "t": "t"}
			if e.OrganizerName != "" {
				to["p"] = e.OrganizerName
			}
			html := "<html><body>" + strings.ReplaceAll(stdhtml.EscapeString(note), "\n", "<br>") + "</body></html>"
			body["m"] = map[string]any{"e": []any{to}, "su": content{i18n.From(ctx).Tf(replySubjects[verb], e.Title)},
				"mp": []any{map[string]any{"ct": "multipart/alternative", "mp": []any{
					map[string]any{"ct": "text/plain", "content": content{note}},
					map[string]any{"ct": "text/html", "content": content{html}}}}}}
		}
	}
	return s.call(ctx, "SendInviteReply", body, nil)
}

// ProposeTime proposes another time to the organizer, as Classic's « Proposer un nouvel horaire »
// (ZmAppt.sendCounterAppointmentRequest): the server sends them a COUNTER, the event does not
// change. A date of a series is named by its exceptId, a date already modified by its own
// invitation as well. Read from a mail, the invitation is the event's, then the message's, as
// Classic writes it (apptId-msgId).
func (s *Store) ProposeTime(ctx context.Context, id, occurrence string, p mail.Proposal) error {
	inv := id
	rid, x, modified := strings.Cut(occurrence, separatorOccurrence)
	if modified {
		inv = x
	}
	c, raw, _, err := s.card(ctx, inv)
	if err != nil {
		return err
	}
	if !c.Or.Ok || c.Or.V.A == "" || bool(c.IsOrg) {
		return mail.ErrRefused // nobody to propose to
	}
	if !strings.Contains(inv, "-") && c.Item != "" {
		inv = c.Item + "-" + inv
	}
	loc := s.Timezone(ctx)
	end := p.End
	if p.WholeDay {
		end = end.AddDate(0, 0, -1) // in Zimbra, the last day is included
	}
	or := map[string]any{"a": c.Or.V.A}
	if c.Or.V.D != "" {
		or["d"] = c.Or.V.D
	}
	comp := map[string]any{"name": c.Name, "uid": c.UID, "allDay": p.WholeDay, "s": dateOf(p.Start, loc, p.WholeDay), "e": dateOf(end, loc, p.WholeDay), "or": or}
	if c.Seq > 0 {
		comp["seq"] = int(c.Seq)
	}
	if rid != "" {
		comp["exceptId"] = map[string]any{"d": rid}
	} else if x, ok := raw["exceptId"]; ok {
		comp["exceptId"] = x // a mail's invitation for one date
	}
	to := map[string]any{"a": c.Or.V.A, "t": "t"}
	if c.Or.V.D != "" {
		to["p"] = c.Or.V.D
	}
	html := "<html><body>" + strings.ReplaceAll(stdhtml.EscapeString(p.Text), "\n", "<br>") + "</body></html>"
	return s.call(ctx, "CounterAppointment", map[string]any{"_jsns": nsMail, "id": inv, "comp": 0, "m": map[string]any{
		"su": content{i18n.From(ctx).Tf("New time proposed: %s", c.Name)}, "e": []any{to},
		"mp": []any{map[string]any{"ct": "multipart/alternative", "mp": []any{
			map[string]any{"ct": "text/plain", "content": content{p.Text}},
			map[string]any{"ct": "text/html", "content": content{html}}}}},
		"inv": map[string]any{"comp": []any{comp}}}}, nil)
}

// ResendInvitation sends an invitation again to all its participants, unchanged, as Classic's
// « Ré-inviter les participants » (ZmCalViewController._sendAppt): the record rewritten as it is
// (rewrite keeps the replies, the rules, the formatting and the files), which the server sends to
// every participant. A date already modified goes alone, with its own invitation; any other date of
// a series sends the series, as Classic does.
func (s *Store) ResendInvitation(ctx context.Context, id, occurrence string) error {
	if _, _, modified := strings.Cut(occurrence, separatorOccurrence); !modified {
		occurrence = ""
	}
	e, err := s.Event(ctx, id, occurrence)
	if err != nil {
		return err
	}
	if !e.Organizer || len(e.Participants) == 0 {
		return mail.ErrRefused
	}
	e.SameCalendar = true // not a move: the server tells the guests
	if occurrence != "" {
		e.Occurrence = occurrence
		return s.EditOccurrence(ctx, *e)
	}
	return s.EditEvent(ctx, *e)
}

// ProposalEvent finds, for a proposal received, the organizer's event it is about, as Classic's
// acceptProposedTime (getAppointmentByInvite, then setInvIdFromProposedInvite): the event the
// server matched (calItemId), its series' invitation, and the date the proposal names, with the
// invitation of its own when that date was already modified.
func (s *Store) ProposalEvent(ctx context.Context, msg string) (string, string, error) {
	c, _, _, err := s.card(ctx, msg)
	if err != nil {
		return "", "", err
	}
	if c.Method != "COUNTER" || c.Item == "" {
		return "", "", mail.ErrNotFound
	}
	q := map[string]any{"_jsns": nsMail, "types": "appointment", "sortBy": "none", "limit": 1, "query": "item:" + c.Item}
	rid := ""
	if c.ExceptID.Ok {
		t := readDate(c.ExceptID.V, s.Timezone(ctx), len(c.ExceptID.V.D) == 8)
		rid = t.UTC().Format("20060102T150405Z")
		if len(c.ExceptID.V.D) == 8 {
			rid = c.ExceptID.V.D // a whole day is named by its date
		}
		q["calExpandInstStart"], q["calExpandInstEnd"] = t.Add(-24*time.Hour).UnixMilli(), t.Add(24*time.Hour).UnixMilli()
	}
	var rep struct {
		Appt []apptZ `json:"appt"`
	}
	if err := s.call(ctx, "Search", q, &rep); err != nil {
		return "", "", err
	}
	if len(rep.Appt) == 0 || rep.Appt[0].InvID == "" {
		return "", "", mail.ErrNotFound
	}
	a := rep.Appt[0]
	if rid == "" {
		return a.InvID, "", nil
	}
	for _, i := range a.Inst {
		if i.RidZ == rid && i.InvID != "" && i.InvID != a.InvID {
			return a.InvID, rid + separatorOccurrence + i.InvID, nil
		}
	}
	return a.InvID, rid, nil
}

// TickCalendar says whether a calendar is displayed.
func (s *Store) TickCalendar(ctx context.Context, id string, ticked bool) error {
	op := "!check"
	if ticked {
		op = "check"
	}
	return s.call(ctx, "FolderAction", map[string]any{"_jsns": nsMail, "action": map[string]any{"id": id, "op": op}}, nil)
}

// ExcludeFreeBusy leaves a calendar out of the free and busy times, or counts it again, as
// Classic's folder properties (ZmCalendar.setFreeBusy: FolderAction fb, excludeFreeBusy).
func (s *Store) ExcludeFreeBusy(ctx context.Context, id string, excluded bool) error {
	return s.call(ctx, "FolderAction", map[string]any{"_jsns": nsMail, "action": map[string]any{"id": id, "op": "fb",
		"excludeFreeBusy": map[bool]string{true: "1", false: "0"}[excluded]}}, nil)
}

// Availabilities says when these addresses are busy, and when the server knows nothing of them (n:
// a calendar the account may not read).
func (s *Store) Availabilities(ctx context.Context, addresses []string, start, end time.Time, excludeUID string) (map[string][]mail.Slot, error) {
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
			N  []span `json:"n"`
		} `json:"usr"`
	}
	body := map[string]any{"_jsns": nsMail, "s": start.UnixMilli(), "e": end.UnixMilli(), "name": strings.Join(addresses, ",")}
	if excludeUID != "" {
		body["excludeUid"] = excludeUID
	}
	if err := s.call(ctx, "GetFreeBusy", body, &rep); err != nil {
		return nil, err
	}
	out := map[string][]mail.Slot{}
	for _, u := range rep.Usr {
		for _, g := range []struct {
			state string
			l     []span
		}{{"b", u.B}, {"t", u.T}, {"u", u.U}, {"n", u.N}} {
			for _, p := range g.l {
				out[u.ID] = append(out[u.ID], mail.Slot{Start: time.UnixMilli(int64(p.S)), End: time.UnixMilli(int64(p.E)), State: g.state})
			}
		}
	}
	return out, nil
}

// zoneTTL is how long a session's time zone is kept: the agenda asks for it at each date, and every
// page with mail dates once. Changed through the front, it is forgotten at once; in Classic, after
// this delay.
const zoneTTL = keptTTL

// zoneCache keeps each session's time zone.
type zoneCache = perSession[*time.Location]

// Timezone reads the account's time zone. Failing that, that of the front's server, not kept: the
// next page asks again.
func (s *Store) Timezone(ctx context.Context) *time.Location {
	loc, _ := s.Zone(ctx)
	if loc == nil {
		return time.Local
	}
	return loc
}

// Zone is Timezone, except for a token Zimbra refuses: then the session's end, mail.ErrSession, so
// that the handler that asks stops there, before it computes anything.
func (s *Store) Zone(ctx context.Context) (*time.Location, error) {
	token, now := mail.Token(ctx), time.Now()
	if loc, ok := s.zones.get(token, now); ok {
		return loc, nil
	}
	id, err := s.TimezoneID(ctx)
	if errors.Is(err, mail.ErrSession) {
		return nil, err
	}
	if err != nil {
		slog.Warn("account time zone", "err", fmt.Errorf("read: %w", err))
		return time.Local, nil
	}
	loc, err := time.LoadLocation(id)
	if err != nil || id == "" {
		return time.Local, nil
	}
	s.zones.put(token, loc, now)
	return loc, nil
}

// TimezoneID reads zimbraPrefTimeZoneId. The attribute may hold several values: the first counts,
// as for the server (Util.getAccountTimeZone).
func (s *Store) TimezoneID(ctx context.Context) (string, error) {
	var rep struct {
		Attrs struct {
			TZ un[string] `json:"zimbraPrefTimeZoneId"`
		} `json:"_attrs"`
	}
	err := s.call(ctx, "GetPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "pref": []any{map[string]any{"name": "zimbraPrefTimeZoneId"}}}, &rep)
	return rep.Attrs.TZ.V, err
}

// WriteTimezone sets it, as Classic's Préférences › Général do (ModifyPrefs).
func (s *Store) WriteTimezone(ctx context.Context, id string) error {
	defer s.zones.forget(mail.Token(ctx))
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{"zimbraPrefTimeZoneId": id}}, nil)
}

// ExportCalendar returns a calendar in iCalendar format, its events' attachments inside, as
// Classic's export asks for them (icalAttach=inline).
func (s *Store) ExportCalendar(ctx context.Context, id string) (*mail.AttachmentBlob, error) {
	return s.c.read(ctx, mail.Token(ctx), "/service/home/~/?auth=co&fmt=ics&icalAttach=inline&id="+url.QueryEscape(id), "agenda.ics")
}

// ImportCalendar sends the file, then has the server add its events (ImportAppointments): it
// keeps an event by its UID, sends no invitation, and skips what it cannot read. Its answer
// gives the events of the file (n) and those it took (ids, « item-invite » each).
func (s *Store) ImportCalendar(ctx context.Context, id string, ics []byte) (mail.CalendarImport, error) {
	aid, err := s.c.Upload(ctx, mail.Token(ctx), "agenda.ics", "text/calendar", bytes.NewReader(ics))
	if err != nil {
		return mail.CalendarImport{}, err
	}
	var rep struct {
		Appt []struct {
			IDs string `json:"ids"`
			N   int    `json:"n"`
		} `json:"appt"`
	}
	if err := s.call(ctx, "ImportAppointments", map[string]any{"_jsns": nsMail, "l": id, "ct": "ics", "content": map[string]any{"aid": aid}}, &rep); err != nil {
		return mail.CalendarImport{}, err
	}
	if len(rep.Appt) == 0 {
		return mail.CalendarImport{}, nil
	}
	taken := 0
	if rep.Appt[0].IDs != "" {
		taken = strings.Count(rep.Appt[0].IDs, ",") + 1
	}
	return mail.CalendarImport{Total: rep.Appt[0].N, Taken: taken, Refused: max(rep.Appt[0].N-taken, 0)}, nil
}

// ForwardEvent forwards the invitation as Classic does (ZmAppt.forward): the item, the date
// within the series (exceptId) when only it goes, and a message to the new recipients. The server
// sends the organizer its notice.
//
// The message's text becomes the invitation's description (ForwardCalendarItem: setDescProps and
// ReplacingVisitor), found only in a multipart, as Classic always sends it
// (ZmCalItem._addNotesToRequest): a single text/plain part is not seen, and the description goes
// with nothing in its place. So the note goes above the description, as Classic's form has it.
func (s *Store) ForwardEvent(ctx context.Context, id, occurrence string, to []mail.Address, note string) error {
	e, err := s.Event(ctx, id, occurrence)
	if err != nil {
		return err
	}
	var recipients []any
	for _, a := range to {
		r := map[string]any{"a": a.Email, "t": "t"}
		if a.Name != "" {
			r["p"] = a.Name
		}
		recipients = append(recipients, r)
	}
	text := strings.TrimSpace(note)
	if d := strings.TrimSpace(e.Notes()); d != "" {
		text = strings.TrimSpace(text + "\n\n" + d)
	}
	html := "<html><body>" + strings.ReplaceAll(stdhtml.EscapeString(text), "\n", "<br>") + "</body></html>"
	body := map[string]any{"_jsns": nsMail, "id": id, "m": map[string]any{"e": recipients, "su": content{e.Title},
		"mp": []any{map[string]any{"ct": "multipart/alternative", "mp": []any{
			map[string]any{"ct": "text/plain", "content": content{text}},
			map[string]any{"ct": "text/html", "content": content{html}}}}}}}
	if rid, _, _ := strings.Cut(occurrence, separatorOccurrence); rid != "" {
		body["exceptId"] = map[string]any{"d": rid}
	}
	return s.call(ctx, "ForwardAppointment", body, nil)
}
