// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/eas/wbxml"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The classes of item a folder holds.
const (
	classEmail    = "Email"
	classCalendar = "Calendar"
)

// classOf gives the class of a folder from its FolderSync type.
func classOf(folderType int) string {
	if folderType == typeCalendar || folderType == typeUserCalendar {
		return classCalendar
	}
	return classEmail
}

// Appointment is a calendar item as a device wants it: one event, or a series with its exceptions.
type Appointment struct {
	UID                      string
	Stamp                    time.Time
	Subject, Location, Notes string
	Start, End               time.Time      // End is excluded: an all-day event ends at midnight
	Zone                     *time.Location // what the times are meant for
	AllDay                   bool

	Own            bool // the account organises it
	Rsvp           bool // the organiser expects an answer
	OrganizerName  string
	OrganizerEmail string
	Attendees      []Attendee

	Busy      string // F free, T tentative, B busy, O out of office
	Class     string // PUB, PRI or CON
	Reminder  int    // minutes before the start, -1 for none
	Cancelled bool

	Recurrence *Recurrence
	Exceptions []Exception
}

// Attendee is someone invited.
type Attendee struct {
	Name, Email string
	Status      string // AC accepted, TE tentative, DE declined, otherwise no answer
	Optional    bool
	Resource    bool
}

// Recurrence is the rule of a series.
type Recurrence struct {
	Frequency string // DAI, WEE, MON or YEA
	Interval  int
	Days      []string // MO, TU…
	Nth       int      // which of those days in the month, -1 for the last, 0 for none
	MonthDay  int
	Month     int
	Until     time.Time
	Count     int
}

// Exception is one occurrence of a series that departs from it.
type Exception struct {
	Original time.Time
	Deleted  bool
	Override *Appointment // what the occurrence became, unless deleted
}

// calendarsEAS keeps the account's own calendars. The POC leaves shared ones aside, as for mail.
func calendarsEAS(fs []mail.Folder) []Folder {
	var out []Folder
	for _, f := range fs {
		if f.Share || f.Link || f.Trash || f.View != "appointment" {
			continue
		}
		d := Folder{ID: f.ID, Parent: "0", Name: f.Name, Type: typeUserCalendar}
		if f.ID == mail.PrimaryCalendar {
			d.Type = typeCalendar
		}
		out = append(out, d)
	}
	return out
}

func easTime(t time.Time) string { return t.UTC().Format("20060102T150405Z") }

// appointmentCommand says what to send for this item, or nil if the device already has it. The
// state of an item is the hash of what the device would receive.
func (s *Server) appointmentCommand(ctx context.Context, c *Collection, id string) (*wbxml.Element, error) {
	p := wbxml.PageAirSync
	a, err := s.src.Appointment(ctx, id)
	if err != nil {
		return nil, err
	}
	data, state, err := s.appointmentState(a, c)
	if err != nil {
		return nil, err
	}
	old, known := c.Known[id]
	c.Known[id] = state
	switch {
	case known && old == state:
		return nil, nil
	case known:
		return wbxml.E(p, "Change", e(p, "ServerId", id), data), nil
	}
	return wbxml.E(p, "Add", e(p, "ServerId", id), data), nil
}

// appointmentState gives what the device receives for an item, and the hash that stands for it.
func (s *Server) appointmentState(a *Appointment, c *Collection) (*wbxml.Element, string, error) {
	data := wbxml.E(wbxml.PageAirSync, "ApplicationData", appointmentData(a, c.who, c.Options)...)
	b, err := wbxml.Marshal(&wbxml.Document{Root: data}, s.registry)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(b)
	return data, hex.EncodeToString(sum[:8]), nil
}

// calendarClientCommand applies what a device sends about a calendar.
func (s *Server) calendarClientCommand(ctx context.Context, c *Collection, collection string, el *wbxml.Element, id string) (*wbxml.Element, error) {
	p := wbxml.PageAirSync
	switch el.Name {
	case "Add":
		return s.calendarAdd(ctx, c, collection, el)
	case "Change":
		return s.calendarChange(ctx, c, el, id)
	case "Delete":
		return s.calendarDelete(ctx, c, id)
	case "Fetch":
		a, err := s.src.Appointment(ctx, id)
		if errors.Is(err, mail.ErrNotFound) || errors.Is(err, ErrMessage) {
			return wbxml.E(p, "Fetch", e(p, "ServerId", id), e(p, "Status", "8")), nil
		}
		if err != nil {
			return nil, err
		}
		o := c.Options
		o.Truncation = 0
		return wbxml.E(p, "Fetch", e(p, "ServerId", id), e(p, "Status", "1"),
			wbxml.E(p, "ApplicationData", appointmentData(a, c.who, o)...)), nil
	}
	return nil, nil
}

// identity is the account, as the calendar sees it. login, the name the device signed in with,
// organises what the device creates; any of mine, the account's addresses in lower case, is the account
// among an item's attendees.
type identity struct {
	login string
	mine  []string
}

// newIdentity is the account for a device signed in as login, with the account's addresses. The name
// typed opened the session, so it is one of the account's addresses too, even one that is not an
// alias (an address in an alias domain).
func newIdentity(login string, addresses ...string) identity {
	who := identity{login: login}
	add := func(a string) {
		if a = strings.ToLower(strings.TrimSpace(a)); a != "" && !slices.Contains(who.mine, a) {
			who.mine = append(who.mine, a)
		}
	}
	for _, a := range addresses {
		add(a)
	}
	add(login)
	return who
}

// is says if the address is one of the account's.
func (i identity) is(addr string) bool {
	return slices.Contains(i.mine, strings.ToLower(strings.TrimSpace(addr)))
}

// appointmentData is the ApplicationData of an item, after iCalEvent+ActiveSync.m in SOGo.
func appointmentData(a *Appointment, who identity, o Options) []wbxml.Node {
	c := wbxml.PageCalendar
	out := []wbxml.Node{
		e(c, "TimeZone", timeZoneInfo(a.Zone, a.Start.Year())),
		e(c, "DTStamp", easTime(a.Stamp)),
		e(c, "UID", a.UID),
	}
	if a.OrganizerEmail != "" {
		out = append(out, e(c, "OrganizerEmail", a.OrganizerEmail))
		if a.OrganizerName != "" {
			out = append(out, e(c, "OrganizerName", a.OrganizerName))
		}
	}
	if len(a.Attendees) > 0 {
		var l []wbxml.Node
		for _, p := range a.Attendees {
			name := p.Name
			if name == "" {
				name = p.Email
			}
			l = append(l, wbxml.E(c, "Attendee", e(c, "Email", p.Email), e(c, "Name", name),
				e(c, "AttendeeStatus", answer(p.Status)), e(c, "AttendeeType", attendeeType(p))))
		}
		out = append(out, wbxml.E(c, "Attendees", l...))
	}
	if !a.Own {
		// The account may be invited under two of its addresses: the first one answers, and only once.
		for _, p := range a.Attendees {
			if who.is(p.Email) {
				out = append(out, e(c, "ResponseType", answer(p.Status)), e(c, "ResponseRequested", boolean(a.Rsvp)), e(c, "DisallowNewTimeProposal", "1"))
				break
			}
		}
	}
	out = append(out, eventFields(a, o)...)
	out = append(out, e(c, "Sensitivity", sensitivity(a.Class)))
	if a.Recurrence != nil {
		out = append(out, recurrenceData(a))
	}
	if len(a.Exceptions) > 0 {
		var l []wbxml.Node
		for _, x := range a.Exceptions {
			l = append(l, exceptionData(x, o))
		}
		out = append(out, wbxml.E(c, "Exceptions", l...))
	}
	return out
}

// eventFields are the fields an exception can override.
func eventFields(a *Appointment, o Options) []wbxml.Node {
	c := wbxml.PageCalendar
	out := []wbxml.Node{
		e(c, "AllDayEvent", boolean(a.AllDay)),
		e(c, "StartTime", easTime(a.Start)),
		e(c, "EndTime", easTime(a.End)),
		e(c, "Subject", a.Subject),
		e(c, "BusyStatus", busyStatus(a.Busy)),
		e(c, "MeetingStatus", meetingStatus(a)),
	}
	if a.Location != "" {
		out = append(out, e(c, "Location", a.Location))
	}
	if a.Reminder >= 0 {
		out = append(out, e(c, "Reminder", strconv.Itoa(a.Reminder)))
	}
	if a.Notes != "" {
		out = append(out, notesBody(a.Notes, o.Truncation))
	}
	return out
}

// notesBody writes the notes as text. As in SOGo, it leaves out Truncated when nothing is cut:
// Windows Phone 8 stops synchronising on a Truncated at 0.
func notesBody(notes string, limit int) *wbxml.Element {
	b := wbxml.PageAirSyncBase
	notes = crlf(clean(notes))
	size := len(notes)
	out := []wbxml.Node{e(b, "Type", "1"), e(b, "EstimatedDataSize", strconv.Itoa(size))}
	if limit > 0 && size > limit {
		notes = truncate(notes, limit)
		out = append(out, e(b, "Truncated", "1"))
	}
	return wbxml.E(b, "Body", append(out, e(b, "Data", notes))...)
}

func exceptionData(x Exception, o Options) *wbxml.Element {
	c := wbxml.PageCalendar
	out := []wbxml.Node{e(c, "ExceptionStartTime", easTime(x.Original))}
	if x.Deleted || x.Override == nil {
		return wbxml.E(c, "Exception", append(out, e(c, "Deleted", "1"))...)
	}
	return wbxml.E(c, "Exception", append(append(out, e(c, "DTStamp", easTime(x.Override.Stamp))), eventFields(x.Override, o)...)...)
}

func answer(status string) string {
	switch status {
	case "AC":
		return "3"
	case "TE":
		return "2"
	case "DE":
		return "4"
	}
	return "5"
}

func attendeeType(p Attendee) string {
	switch {
	case p.Resource:
		return "3"
	case p.Optional:
		return "2"
	}
	return "1"
}

func busyStatus(b string) string {
	switch b {
	case "F":
		return "0"
	case "T":
		return "1"
	case "O":
		return "3"
	}
	return "2"
}

func sensitivity(class string) string {
	switch class {
	case "PRI":
		return "2"
	case "CON":
		return "3"
	}
	return "0"
}

func meetingStatus(a *Appointment) string {
	status := 3 // received
	switch {
	case a.Own && len(a.Attendees) == 0, a.OrganizerEmail == "" && len(a.Attendees) == 0:
		return "0"
	case a.Own:
		status = 1
	}
	if a.Cancelled {
		status += 4
	}
	return strconv.Itoa(status)
}

// invitationData turns a message carrying an event into what a device shows as an invitation, after
// SOGoMailObject+ActiveSync.m. Unlike SOGo it asks for an answer when the organiser does: the device
// then tells the organiser itself, and MeetingResponse only records the answer.
func invitationData(inv *mail.Event, received time.Time) []wbxml.Node {
	p := wbxml.PageEmail
	sensitive := "0"
	if inv.Private {
		sensitive = "2"
	}
	busy := busyStatus(inv.Availability)
	if inv.Availability == "" {
		busy = "2"
	}
	body := []wbxml.Node{
		e(p, "AllDayEvent", boolean(inv.WholeDay)),
		e(p, "StartTime", inv.Start.UTC().Format(dateFormat)),
		e(p, "DTStamp", received.UTC().Format(dateFormat)),
		e(p, "EndTime", inv.End.UTC().Format(dateFormat)),
		e(p, "InstanceType", "0"),
	}
	if inv.Location != "" {
		body = append(body, e(p, "Location", inv.Location))
	}
	body = append(body, e(p, "Organizer", address(mail.Address{Name: inv.OrganizerName, Email: inv.OrganizerEmail})),
		e(p, "ResponseRequested", boolean(inv.RSVP)),
		e(p, "Sensitivity", sensitive),
		e(p, "BusyStatus", busy),
		e(p, "TimeZone", timeZoneInfo(inv.Start.Location(), inv.Start.Year())),
		e(p, "DisallowNewTimeProposal", "1"),
		e(p, "GlobalObjId", globalObjectID(inv.UID)),
		e(wbxml.PageEmail2, "MeetingMessageType", "1"))
	return []wbxml.Node{
		e(p, "MessageClass", meetingClass(inv)),
		wbxml.E(p, "MeetingRequest", body...),
		e(p, "ContentClass", "urn:content-classes:calendarmessage"),
	}
}

func meetingClass(inv *mail.Event) string {
	switch inv.Method {
	case "REQUEST":
		return "IPM.Schedule.Meeting.Request"
	case "CANCEL":
		return "IPM.Schedule.Meeting.Canceled"
	case "COUNTER":
		return "IPM.Schedule.Meeting.Resp.Tent"
	case "REPLY":
		status := ""
		if len(inv.Participants) > 0 {
			status = inv.Participants[0].Response
		}
		switch status {
		case "AC":
			return "IPM.Schedule.Meeting.Resp.Pos"
		case "DE":
			return "IPM.Schedule.Meeting.Resp.Neg"
		}
		return "IPM.Schedule.Meeting.Resp.Tent"
	}
	return "IPM.Appointment"
}

// globalObjectID wraps an iCalendar UID the way Outlook does (MS-ASEMAIL): a fixed prefix, an
// instance date left empty, a creation time left empty, then the length and "vCal-Uid" with the UID.
func globalObjectID(uid string) string {
	prefix := []byte{0x04, 0x00, 0x00, 0x00, 0x82, 0x00, 0xe0, 0x00, 0x74, 0xc5, 0xb7, 0x10, 0x1a, 0x82, 0xe0, 0x08}
	data := append([]byte("vCal-Uid\x01\x00\x00\x00"), uid...)
	b := make([]byte, 40, 40+len(data))
	copy(b, prefix)
	binary.LittleEndian.PutUint32(b[36:], uint32(len(data)))
	return base64.StdEncoding.EncodeToString(append(b, data...))
}

// weekDays gives the mask of each day in Recurrence_DayOfWeek.
var weekDays = map[string]int{"SU": 1, "MO": 2, "TU": 4, "WE": 8, "TH": 16, "FR": 32, "SA": 64}

func dayMask(days []string, start time.Time) string {
	n := 0
	for _, d := range days {
		n |= weekDays[d]
	}
	if n == 0 {
		n = 1 << int(start.Weekday())
	}
	return strconv.Itoa(n)
}

func recurrenceData(a *Appointment) *wbxml.Element {
	c := wbxml.PageCalendar
	r := a.Recurrence
	start := a.Start.In(a.Zone)
	var out []wbxml.Node
	field := func(name string, v int) { out = append(out, e(c, name, strconv.Itoa(v))) }
	nth := r.Nth
	if nth < 0 {
		nth = 5 // EAS: the last one of the month
	}
	day := r.MonthDay
	if day == 0 {
		day = start.Day()
	}
	month := r.Month
	if month == 0 {
		month = int(start.Month())
	}
	switch r.Frequency {
	case "WEE":
		field("Recurrence_Type", 1)
		out = append(out, e(c, "Recurrence_DayOfWeek", dayMask(r.Days, start)))
	case "MON":
		if nth > 0 {
			field("Recurrence_Type", 3)
			out = append(out, e(c, "Recurrence_DayOfWeek", dayMask(r.Days, start)))
			field("Recurrence_WeekOfMonth", nth)
		} else {
			field("Recurrence_Type", 2)
			field("Recurrence_DayOfMonth", day)
		}
	case "YEA":
		if nth > 0 {
			field("Recurrence_Type", 6)
			out = append(out, e(c, "Recurrence_DayOfWeek", dayMask(r.Days, start)))
			field("Recurrence_WeekOfMonth", nth)
		} else {
			field("Recurrence_Type", 5)
			field("Recurrence_DayOfMonth", day)
		}
		field("Recurrence_MonthOfYear", month)
	default:
		if len(r.Days) > 0 { // every weekday, say
			field("Recurrence_Type", 1)
			out = append(out, e(c, "Recurrence_DayOfWeek", dayMask(r.Days, start)))
		} else {
			field("Recurrence_Type", 0)
		}
	}
	field("Recurrence_Interval", max(1, r.Interval))
	if r.Count > 0 {
		field("Recurrence_Occurrences", r.Count)
	}
	if !r.Until.IsZero() {
		out = append(out, e(c, "Recurrence_Until", easTime(r.Until)))
	}
	return wbxml.E(c, "Recurrence", out...)
}

// timeZoneInfo encodes a zone as the Windows TIME_ZONE_INFORMATION structure, in base64: the bias,
// then for standard and daylight time a name, the date of the change, and an extra bias. As in
// SOGo, the names stay empty.
func timeZoneInfo(loc *time.Location, year int) string {
	var b [172]byte
	bias, standard, daylight, extra := zoneRules(loc, year)
	le := binary.LittleEndian
	le.PutUint32(b[0:], uint32(int32(bias)))
	copy(b[68:], standard[:])
	copy(b[152:], daylight[:])
	le.PutUint32(b[168:], uint32(int32(extra)))
	return base64.StdEncoding.EncodeToString(b[:])
}

// zoneRules reads the changes of a year. A zone with no daylight time leaves both dates empty.
func zoneRules(loc *time.Location, year int) (bias int, standard, daylight [16]byte, extra int) {
	if loc == nil {
		return
	}
	jan := time.Date(year, 1, 1, 12, 0, 0, 0, loc)
	_, janOffset := jan.Zone()
	_, first := jan.ZoneBounds()
	if first.IsZero() || first.Year() != year {
		return -janOffset / 60, standard, daylight, 0
	}
	_, midOffset := first.Zone()
	_, second := first.ZoneBounds()
	if second.IsZero() || second.Year() != year {
		return -midOffset / 60, standard, daylight, 0 // a zone that moved for good
	}
	toDaylight, toStandard, stdOffset, dstOffset := first, second, janOffset, midOffset
	if jan.IsDST() { // southern hemisphere
		toDaylight, toStandard, stdOffset, dstOffset = second, first, midOffset, janOffset
	}
	return -stdOffset / 60, systemTime(toStandard, dstOffset), systemTime(toDaylight, stdOffset), -(dstOffset - stdOffset) / 60
}

// systemTime writes a change of time as a Windows SYSTEMTIME with no year, which reads as a rule:
// the Nth such weekday of the month, 5 for the last one, at this time on the clock before the change.
func systemTime(change time.Time, offset int) (b [16]byte) {
	t := change.In(time.FixedZone("", offset))
	week := (t.Day()-1)/7 + 1
	if t.AddDate(0, 0, 7).Month() != t.Month() {
		week = 5
	}
	le := binary.LittleEndian
	le.PutUint16(b[2:], uint16(t.Month()))
	le.PutUint16(b[4:], uint16(t.Weekday()))
	le.PutUint16(b[6:], uint16(week))
	le.PutUint16(b[8:], uint16(t.Hour()))
	le.PutUint16(b[10:], uint16(t.Minute()))
	le.PutUint16(b[12:], uint16(t.Second()))
	return b
}
