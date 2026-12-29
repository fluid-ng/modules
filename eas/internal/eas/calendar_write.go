// Copyright (C) 2026 Christophe BAILLON <cb@eyona.com> and <dev@fluid-ng.com>
// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/fluid-ng/modules/front/internal/eas/wbxml"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// child finds a direct child: Find also goes through the Exceptions of an item, whose fields must
// not pass for those of the series.
func child(el *wbxml.Element, name string) *wbxml.Element {
	for _, n := range el.Children {
		if c, ok := n.(*wbxml.Element); ok && c.Name == name {
			return c
		}
	}
	return nil
}

func field(el *wbxml.Element, name string) (string, bool) {
	c := child(el, name)
	if c == nil {
		return "", false
	}
	return string(contentOf(c)), true
}

func parseEASTime(s string) (time.Time, error) {
	for _, layout := range []string{"20060102T150405Z", "2006-01-02T15:04:05.000Z"} {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("date %q", s)
}

// nearestMidnight gives the day an all-day time means. Devices write midnight in their own zone,
// or in UTC: half a day later is the right date in both cases.
func nearestMidnight(t time.Time, zone *time.Location) time.Time {
	d := t.In(zone).Add(12 * time.Hour)
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, zone)
}

// appointmentFrom reads an ApplicationData over the item it changes, or over nothing for a new one.
// As in SOGo, a field left out stays as it is, except the reminder and the recurrence: their absence
// means there are none. The TimeZone of the device is ignored, also as in SOGo: times are absolute,
// and the account's zone keeps a series on the same hour across a change of time.
func appointmentFrom(data *wbxml.Element, base *Appointment, zone *time.Location, account string) (*Appointment, error) {
	a := &Appointment{Busy: "B", Class: "PUB", Reminder: -1, Own: true, Stamp: time.Now(), Zone: zone}
	var exceptions []Exception // those of the item as read
	if base != nil {
		exceptions = base.Exceptions
		c := *base
		a = &c
		a.Exceptions = nil
	}
	if v, ok := field(data, "Subject"); ok {
		a.Subject = v
	}
	if v, ok := field(data, "Location"); ok {
		a.Location = v
	}
	if v, ok := field(data, "UID"); ok && a.UID == "" {
		a.UID = v
	}
	if v, ok := field(data, "AllDayEvent"); ok {
		a.AllDay = v == "1"
	}
	if b := child(data, "Body"); b != nil {
		if v, ok := field(b, "Data"); ok {
			a.Notes = v
		}
	}
	if v, ok := field(data, "BusyStatus"); ok {
		a.Busy = map[string]string{"0": "F", "1": "T", "3": "O"}[v]
		if a.Busy == "" {
			a.Busy = "B"
		}
	}
	if v, ok := field(data, "Sensitivity"); ok {
		a.Class = map[string]string{"2": "PRI", "3": "CON"}[v]
		if a.Class == "" {
			a.Class = "PUB"
		}
	}
	a.Reminder = -1
	if v, ok := field(data, "Reminder"); ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			a.Reminder = n
		}
	}
	for _, f := range []struct {
		name string
		to   *time.Time
	}{{"StartTime", &a.Start}, {"EndTime", &a.End}} {
		if v, ok := field(data, f.name); ok {
			t, err := parseEASTime(v)
			if err != nil {
				return nil, err
			}
			*f.to = t
		}
	}
	if a.Start.IsZero() || a.End.IsZero() {
		return nil, errors.New("no start or no end")
	}
	if a.AllDay {
		a.Start, a.End = nearestMidnight(a.Start, a.Zone), nearestMidnight(a.End, a.Zone)
		if !a.End.After(a.Start) {
			a.End = a.Start.AddDate(0, 0, 1)
		}
	}
	if l := child(data, "Attendees"); l != nil {
		a.Attendees = attendeesFrom(l, a.Attendees)
		if len(a.Attendees) > 0 && a.OrganizerEmail == "" {
			a.OrganizerEmail = account
		}
	}
	a.Recurrence = nil
	if r := child(data, "Recurrence"); r != nil {
		rule, err := recurrenceFrom(r, a.Start.In(a.Zone))
		if err != nil {
			return nil, err
		}
		a.Recurrence = rule
	}
	if l := child(data, "Exceptions"); l != nil {
		for _, n := range l.FindAll("Exception") {
			x, err := exceptionFrom(n, a, exceptions, account)
			if err != nil {
				return nil, err
			}
			a.Exceptions = append(a.Exceptions, x)
		}
	}
	return a, nil
}

// attendeesFrom keeps the answers already known: a device only sends what it knows.
func attendeesFrom(l *wbxml.Element, known []Attendee) []Attendee {
	var out []Attendee
	for _, n := range l.FindAll("Attendee") {
		p := Attendee{Name: text(n, "Name"), Email: text(n, "Email"), Optional: text(n, "AttendeeType") == "2", Resource: text(n, "AttendeeType") == "3"}
		if i := slices.IndexFunc(known, func(k Attendee) bool { return k.Email == p.Email }); i >= 0 {
			p.Status = known[i].Status
			if p.Name == p.Email && known[i].Name == "" {
				p.Name = "" // the address stood in for the name on the way to the device
			}
		}
		out = append(out, p)
	}
	return out
}

var dayOrder = []string{"SU", "MO", "TU", "WE", "TH", "FR", "SA"}

func daysOf(mask string) []string {
	n, _ := strconv.Atoi(mask)
	var out []string
	for i, d := range dayOrder {
		if n&(1<<i) != 0 {
			out = append(out, d)
		}
	}
	return out
}

func recurrenceFrom(el *wbxml.Element, start time.Time) (*Recurrence, error) {
	r := &Recurrence{Interval: 1}
	if v, ok := field(el, "Recurrence_Interval"); ok {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			r.Interval = n
		}
	}
	mask, _ := field(el, "Recurrence_DayOfWeek")
	nth := func() {
		r.Nth, _ = strconv.Atoi(text(el, "Recurrence_WeekOfMonth"))
		if r.Nth >= 5 {
			r.Nth = -1
		}
		r.Days = daysOf(mask)
	}
	monthDay := func() { r.MonthDay, _ = strconv.Atoi(text(el, "Recurrence_DayOfMonth")) }
	month := func() {
		r.Month, _ = strconv.Atoi(text(el, "Recurrence_MonthOfYear"))
		if r.Month == 0 {
			r.Month = int(start.Month())
		}
	}
	switch text(el, "Recurrence_Type") {
	case "0":
		r.Frequency, r.Days = "DAI", daysOf(mask)
	case "1":
		r.Frequency, r.Days = "WEE", daysOf(mask)
	case "2":
		r.Frequency = "MON"
		monthDay()
	case "3":
		r.Frequency = "MON"
		nth()
	case "5":
		r.Frequency = "YEA"
		monthDay()
		month()
	case "6":
		r.Frequency = "YEA"
		nth()
		month()
	default:
		return nil, fmt.Errorf("recurrence type %q", text(el, "Recurrence_Type"))
	}
	if v, ok := field(el, "Recurrence_Occurrences"); ok {
		r.Count, _ = strconv.Atoi(v)
	}
	if v, ok := field(el, "Recurrence_Until"); ok {
		t, err := parseEASTime(v)
		if err != nil {
			return nil, err
		}
		r.Until = t
	}
	return r, nil
}

// exceptionFrom reads an occurrence. iOS may write ExceptionStartTime with a wrong hour (SOGo saw
// 04:00Z for 06:00Z): an occurrence starts at the time of the series, so only its day counts. A field
// left out of a date already modified stays as that date has it, not as the series has it.
func exceptionFrom(el *wbxml.Element, series *Appointment, known []Exception, account string) (Exception, error) {
	v, _ := field(el, "ExceptionStartTime")
	t, err := parseEASTime(v)
	if err != nil {
		return Exception{}, err
	}
	day, at := t.In(series.Zone), series.Start.In(series.Zone)
	x := Exception{Original: time.Date(day.Year(), day.Month(), day.Day(), at.Hour(), at.Minute(), at.Second(), 0, series.Zone)}
	if d, _ := field(el, "Deleted"); d == "1" {
		x.Deleted = true
		return x, nil
	}
	base := *series
	base.Recurrence, base.Exceptions = nil, nil
	base.Start, base.End = x.Original, x.Original.Add(series.End.Sub(series.Start))
	for _, k := range known {
		if k.Original.Equal(x.Original) && k.Override != nil {
			base = *k.Override
		}
	}
	o, err := appointmentFrom(el, &base, series.Zone, account)
	if err != nil {
		return Exception{}, err
	}
	x.Override = o
	return x, nil
}

// remember notes what the device holds now, so that the next delta does not send it back.
func (s *Server) remember(ctx context.Context, c *Collection, id string) error {
	a, err := s.src.Appointment(ctx, id)
	if err != nil {
		return err
	}
	_, state, err := s.appointmentState(a, c)
	if err != nil {
		return err
	}
	c.Known[id] = state
	return nil
}

// restore sends the server's version back: the device changed something the server refused.
func restore(c *Collection, id string) {
	c.Known[id] = "?"
	if !slices.ContainsFunc(c.Pending, func(ch Change) bool { return ch.ID == id }) {
		c.Pending = append(c.Pending, Change{ID: id})
	}
}

func (s *Server) calendarAdd(ctx context.Context, c *Collection, collection string, el *wbxml.Element) (*wbxml.Element, error) {
	p := wbxml.PageAirSync
	clientID := text(el, "ClientId")
	refuse := func(err error) (*wbxml.Element, error) {
		s.logger.Warn("eas: calendar add refused", "error", err)
		return wbxml.E(p, "Add", e(p, "ClientId", clientID), e(p, "Status", "6")), nil
	}
	data := child(el, "ApplicationData")
	if data == nil {
		return refuse(errors.New("no ApplicationData"))
	}
	a, err := appointmentFrom(data, nil, s.src.AccountZone(ctx), c.who.login)
	if err != nil {
		return refuse(err)
	}
	id, err := s.src.CreateAppointment(ctx, collection, a)
	if errors.Is(err, ErrMessage) {
		return refuse(err)
	}
	if err != nil {
		return nil, err
	}
	if err := s.remember(ctx, c, id); err != nil {
		return nil, err
	}
	return wbxml.E(p, "Add", e(p, "ClientId", clientID), e(p, "ServerId", id), e(p, "Status", "1")), nil
}

func (s *Server) calendarChange(ctx context.Context, c *Collection, el *wbxml.Element, id string) (*wbxml.Element, error) {
	p := wbxml.PageAirSync
	status := func(v string) (*wbxml.Element, error) {
		return wbxml.E(p, "Change", e(p, "ServerId", id), e(p, "Status", v)), nil
	}
	refuse := func(err error) (*wbxml.Element, error) {
		s.logger.Warn("eas: calendar change refused", "id", id, "error", err)
		restore(c, id)
		return status("6")
	}
	base, err := s.src.Appointment(ctx, id)
	if errors.Is(err, mail.ErrNotFound) {
		return status("8")
	}
	if err != nil {
		return nil, err
	}
	data := child(el, "ApplicationData")
	if data == nil {
		return refuse(errors.New("no ApplicationData"))
	}
	a, err := appointmentFrom(data, base, base.Zone, c.who.login)
	if err != nil {
		return refuse(err)
	}
	wholeNotes(a, base, c.Options.Truncation)
	err = s.src.ChangeAppointment(ctx, id, a)
	switch {
	case errors.Is(err, mail.ErrNotFound):
		return status("8")
	case errors.Is(err, ErrMessage):
		return refuse(err)
	case err != nil:
		return nil, err
	}
	if err := s.remember(ctx, c, id); err != nil {
		return nil, err
	}
	return status("1")
}

// wholeNotes gives back their end to notes that the device received cut and sends back unchanged.
func wholeNotes(a, base *Appointment, limit int) {
	restore := func(to *Appointment, from string) {
		full := crlf(clean(from))
		if limit > 0 && len(full) > limit && crlf(to.Notes) == truncate(full, limit) {
			to.Notes = from
		}
	}
	restore(a, base.Notes)
	for _, x := range a.Exceptions {
		if x.Override == nil {
			continue
		}
		from := base.Notes
		for _, k := range base.Exceptions {
			if k.Original.Equal(x.Original) && k.Override != nil {
				from = k.Override.Notes
			}
		}
		restore(x.Override, from)
	}
}

func (s *Server) calendarDelete(ctx context.Context, c *Collection, id string) (*wbxml.Element, error) {
	p := wbxml.PageAirSync
	err := s.src.DeleteAppointment(ctx, id)
	switch {
	case errors.Is(err, ErrMessage):
		s.logger.Warn("eas: calendar delete refused", "id", id, "error", err)
		restore(c, id)
		return wbxml.E(p, "Delete", e(p, "ServerId", id), e(p, "Status", "6")), nil
	case err != nil && !errors.Is(err, mail.ErrNotFound):
		return nil, err
	}
	delete(c.Known, id)
	c.Pending = slices.DeleteFunc(c.Pending, func(ch Change) bool { return ch.ID == id })
	return wbxml.E(p, "Delete", e(p, "ServerId", id), e(p, "Status", "1")), nil
}

// meetingResponse answers an invitation. The device tells the organiser itself, by a SendMail
// holding the iCalendar reply: the server only updates the account's calendar.
func (s *Server) meetingResponse(rq *request) (*wbxml.Element, error) {
	p := wbxml.PageMeetingResponse
	if rq.doc == nil {
		return wbxml.E(p, "MeetingResponse", wbxml.E(p, "Result", e(p, "Status", "2"))), nil
	}
	a, err := s.store.Read(rq.owner, rq.device)
	if err != nil {
		return nil, err
	}
	var out []wbxml.Node
	for _, r := range rq.doc.FindAll("Request") {
		id := text(r, "RequestId")
		res := []wbxml.Node{e(p, "RequestId", id)}
		verb := map[string]string{"1": "ACCEPT", "2": "TENTATIVE", "3": "DECLINE"}[text(r, "UserResponse")]
		if verb == "" || id == "" {
			out = append(out, wbxml.E(p, "Result", append(res, e(p, "Status", "2"))...))
			continue
		}
		var instance time.Time
		if v, ok := field(r, "InstanceId"); ok {
			if instance, err = parseEASTime(v); err != nil {
				out = append(out, wbxml.E(p, "Result", append(res, e(p, "Status", "2"))...))
				continue
			}
		}
		fromCalendar := classOf(a.Folders[text(r, "CollectionId")].Type) == classCalendar
		calendarID, err := s.src.RespondToMeeting(rq.ctx, id, fromCalendar, verb, instance)
		switch {
		case errors.Is(err, mail.ErrNotFound):
			res = append(res, e(p, "Status", "2"))
		case errors.Is(err, ErrMessage):
			s.logger.Warn("eas: invitation answer refused", "id", id, "error", err)
			res = append(res, e(p, "Status", "3"))
		case err != nil:
			return nil, err
		default:
			res = append(res, e(p, "Status", "1"))
			if verb != "DECLINE" {
				res = append(res, e(p, "CalendarId", calendarID))
			}
		}
		out = append(out, wbxml.E(p, "Result", res...))
	}
	return wbxml.E(p, "MeetingResponse", out...), nil
}
