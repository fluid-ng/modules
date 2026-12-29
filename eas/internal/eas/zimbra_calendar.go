// Copyright (C) 2026 Christophe BAILLON <cb@eyona.com> and <dev@fluid-ng.com>
// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

// Appointment reads a calendar item. GetAppointment gives the series and each exception in its own
// invite; the shapes below come from real responses.
func (z *Zimbra) Appointment(ctx context.Context, id string) (*Appointment, error) {
	_, a, err := z.readAppointment(ctx, id)
	return a, err
}

func (z *Zimbra) readAppointment(ctx context.Context, id string) (*apptZ, *Appointment, error) {
	var rep struct {
		Appt oneOrMany[apptZ] `json:"appt"`
	}
	err := z.call(ctx, "GetAppointment", map[string]any{"_jsns": nsMail, "id": id, "includeContent": 1, "sync": 1}, &rep)
	if err := writeError(err); err != nil {
		return nil, nil, err
	}
	if len(rep.Appt) == 0 {
		return nil, nil, mail.ErrNotFound
	}
	// Reading the account's zone costs a request, and only all-day events need it.
	var zone *time.Location
	accountZone := func() *time.Location {
		if zone == nil {
			zone = z.s.Timezone(ctx)
		}
		return zone
	}
	a, err := rep.Appt[0].appointment(accountZone)
	if err != nil {
		return nil, nil, fmt.Errorf("%w (%s: %v)", ErrMessage, id, err)
	}
	return &rep.Appt[0], a, nil
}

// writeError sorts the refusals of the server from the failures worth retrying.
func writeError(err error) error {
	var f *zimbra.Fault
	if errors.As(err, &f) {
		if strings.Contains(f.Code, "NO_SUCH") {
			return mail.ErrNotFound
		}
		return fmt.Errorf("%w (%s)", ErrMessage, f.Code)
	}
	return err
}

func (z *Zimbra) AccountZone(ctx context.Context) *time.Location { return z.s.Timezone(ctx) }

func (z *Zimbra) CreateAppointment(ctx context.Context, calendar string, a *Appointment) (string, error) {
	m := a.message()
	m["l"] = calendar
	var rep struct {
		CalItemID looseString `json:"calItemId"`
	}
	if err := writeError(z.call(ctx, "CreateAppointment", map[string]any{"_jsns": nsMail, "m": m}, &rep)); err != nil {
		return "", err
	}
	if rep.CalItemID == "" {
		return "", errors.New("zimbra: CreateAppointmentResponse without an identifier")
	}
	return string(rep.CalItemID), nil
}

// ChangeAppointment rewrites the series only if the device changed something: a rewrite bumps its
// sequence, and a device often sends the whole series to change one occurrence. Every invitation to
// be rewritten is read whole before the first write.
func (z *Zimbra) ChangeAppointment(ctx context.Context, id string, a *Appointment) error {
	x, cur, err := z.readAppointment(ctx, id)
	if err != nil {
		return err
	}
	series := changed(cur, a)
	var sources []string
	if series {
		sources = append(sources, x.series().inviteID(id))
	}
	for _, w := range a.Exceptions {
		p, err := planException(id, x, cur, w)
		if err != nil {
			return err
		}
		if p.source != "" {
			sources = append(sources, p.source)
		}
	}
	read := map[string]*inviteZ{}
	for _, inv := range sources {
		if read[inv] != nil {
			continue
		}
		if read[inv], err = z.readInvite(ctx, inv); err != nil {
			return err
		}
	}
	if series && cur.Recurrence != nil {
		if err := read[x.series().inviteID(id)].keepsDates(x, cur, a); err != nil {
			return err
		}
	}
	if series {
		source := x.series().inviteID(id)
		err := z.call(ctx, "ModifyAppointment", map[string]any{"_jsns": nsMail, "id": source, "comp": x.series().number(),
			"m": read[source].rewrite(cur, a, true)}, nil)
		if err := writeError(err); err != nil {
			return err
		}
		if x, cur, err = z.readAppointment(ctx, id); err != nil {
			return err
		}
	}
	for _, w := range a.Exceptions {
		if err := z.applyException(ctx, id, x, cur, w); err != nil {
			return err
		}
	}
	return nil
}

// exceptionPlan is how to write one date of a series.
type exceptionPlan struct {
	request, rid   string // no request: nothing to write
	target, source string // the invitation written to, and the one read to write it, if one is
	comp           int    // the component of the target
	old            *Appointment
	ownDates       bool
}

func planException(id string, x *apptZ, cur *Appointment, w Exception) (exceptionPlan, error) {
	p := exceptionPlan{rid: easTime(w.Original)}
	if cur.AllDay {
		p.rid = w.Original.In(cur.Zone).Format("20060102")
	}
	var have *Exception
	for i := range cur.Exceptions {
		if cur.Exceptions[i].Original.Equal(w.Original) {
			have = &cur.Exceptions[i]
		}
	}
	series := x.series().inviteID(id)
	switch {
	case w.Deleted:
		if have == nil || !have.Deleted {
			p.request, p.target, p.comp = "CancelAppointment", series, x.series().number()
		}
		return p, nil
	case w.Override == nil:
		return p, nil
	case have != nil && have.Override != nil && !changed(have.Override, w.Override):
		return p, nil
	}
	// The date as the series gives it: what a new exception starts from.
	of := *cur
	of.Recurrence, of.Exceptions = nil, nil
	of.Start, of.End = w.Original, w.Original.Add(cur.End.Sub(cur.Start))
	p.request, p.target, p.source, p.old = "CreateAppointmentException", series, series, &of
	p.comp = x.series().number()
	if have == nil {
		return p, nil
	}
	for i := range x.Inv {
		inv := &x.Inv[i]
		if len(inv.Comp) == 0 || !bool(inv.Comp[0].Ex) {
			continue
		}
		if at, err := inv.original(cur.Zone); err != nil || !at.Equal(w.Original) {
			continue
		}
		p.request, p.target = "ModifyAppointment", inv.inviteID(id)
		p.comp = inv.number()
		if have.Override != nil {
			p.source, p.old, p.ownDates = p.target, have.Override, true
		}
		return p, nil
	}
	return p, fmt.Errorf("%w (%s: the modified date %s has no invitation)", ErrMessage, id, p.rid)
}

func (z *Zimbra) applyException(ctx context.Context, id string, x *apptZ, cur *Appointment, w Exception) error {
	p, err := planException(id, x, cur, w)
	if err != nil || p.request == "" {
		return err
	}
	if w.Deleted {
		return writeError(z.call(ctx, p.request, map[string]any{"_jsns": nsMail, "id": p.target, "comp": p.comp, "inst": map[string]any{"d": p.rid}}, nil))
	}
	v, err := z.readInvite(ctx, p.source)
	if err != nil {
		return err
	}
	m := v.rewrite(p.old, w.Override, p.ownDates)
	c := m["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
	delete(c, "recur") // a date does not repeat
	if !p.ownDates || c["exceptId"] == nil {
		c["exceptId"] = map[string]any{"d": p.rid}
	}
	return writeError(z.call(ctx, p.request, map[string]any{"_jsns": nsMail, "id": p.target, "comp": p.comp, "m": m}, nil))
}

func (z *Zimbra) itemAction(ctx context.Context, action map[string]any) error {
	return writeError(z.call(ctx, "ItemAction", map[string]any{"_jsns": nsMail, "action": action}, nil))
}

// DeleteAppointment goes through the trash, like mail: nothing is destroyed, and nobody is told. A
// device tells the attendees itself.
func (z *Zimbra) DeleteAppointment(ctx context.Context, id string) error {
	return z.itemAction(ctx, map[string]any{"id": id, "op": "trash"})
}

func (z *Zimbra) MoveAppointment(ctx context.Context, id, calendar string) error {
	return z.itemAction(ctx, map[string]any{"id": id, "op": "move", "l": calendar})
}

func (z *Zimbra) RespondToMeeting(ctx context.Context, id string, fromCalendar bool, verb string, instance time.Time) (string, error) {
	target := id
	if fromCalendar {
		x, _, err := z.readAppointment(ctx, id)
		if err != nil {
			return "", err
		}
		target = x.series().inviteID(id)
	}
	req := map[string]any{"_jsns": nsMail, "id": target, "compNum": 0, "verb": verb, "updateOrganizer": 0}
	if !instance.IsZero() {
		req["exceptId"] = map[string]any{"d": easTime(instance)}
	}
	var rep struct {
		CalItemID looseString `json:"calItemId"`
	}
	if err := writeError(z.call(ctx, "SendInviteReply", req, &rep)); err != nil {
		return "", err
	}
	if rep.CalItemID == "" {
		return id, nil
	}
	return string(rep.CalItemID), nil
}

func (z *Zimbra) CreateCalendar(ctx context.Context, name string) (string, error) {
	var rep struct {
		Folder oneOrMany[struct {
			ID string `json:"id"`
		}] `json:"folder"`
	}
	err := z.call(ctx, "CreateFolder", map[string]any{"_jsns": nsMail,
		"folder": map[string]any{"name": name, "l": "1", "view": "appointment", "f": "#"}}, &rep)
	if err := folderError(err); err != nil {
		return "", err
	}
	if len(rep.Folder) == 0 {
		return "", errors.New("zimbra: CreateFolderResponse without a folder")
	}
	return rep.Folder[0].ID, nil
}

// message writes an item as CreateAppointment and ModifyAppointment want it.
func (a *Appointment) message() map[string]any {
	return map[string]any{"su": map[string]any{"_content": a.Subject}, "inv": map[string]any{"comp": []any{a.comp()}},
		"mp": []any{map[string]any{"ct": "text/plain", "content": map[string]any{"_content": a.Notes}}}}
}

// comp writes the fields a device shows of an item. An answer already received goes back with its
// attendee.
func (a *Appointment) comp() map[string]any {
	fb := a.Busy
	if fb == "" {
		fb = "B"
	}
	class := a.Class
	if class == "" {
		class = "PUB"
	}
	transp, status := "O", "CONF"
	if fb == "F" {
		transp = "T"
	}
	if a.Cancelled {
		status = "CANC"
	}
	end := a.End
	if a.AllDay {
		end = end.AddDate(0, 0, -1) // Zimbra writes the last day
	}
	c := map[string]any{"name": a.Subject, "loc": a.Location, "fb": fb, "class": class, "transp": transp, "status": status,
		"allDay": a.AllDay, "s": a.date(a.Start), "e": a.date(end)}
	if a.UID != "" {
		c["uid"] = a.UID
	}
	if a.OrganizerEmail != "" {
		o := map[string]any{"a": a.OrganizerEmail}
		if a.OrganizerName != "" {
			o["d"] = a.OrganizerName
		}
		c["or"] = o
	}
	var at []any
	for _, p := range a.Attendees {
		x := map[string]any{"a": p.Email, "role": "REQ", "ptst": "NE"}
		if p.Status != "" {
			x["ptst"] = p.Status
		}
		if p.Optional {
			x["role"] = "OPT"
		}
		if p.Name != "" {
			x["d"] = p.Name
		}
		if p.Resource {
			x["cutype"] = "RES"
		}
		at = append(at, x)
	}
	if at != nil {
		c["at"] = at
	}
	if a.Recurrence != nil {
		c["recur"] = map[string]any{"add": map[string]any{"rule": a.Recurrence.rule(a)}}
	}
	if a.Reminder >= 0 {
		c["alarm"] = map[string]any{"action": "DISPLAY", "trigger": map[string]any{"rel": map[string]any{"related": "START", "neg": 1, "m": a.Reminder}}}
	}
	return c
}

func (a *Appointment) date(t time.Time) map[string]any {
	if a.AllDay {
		return map[string]any{"d": t.In(a.Zone).Format("20060102")}
	}
	if n := a.Zone.String(); n == "" || n == "UTC" || n == "Local" {
		return map[string]any{"d": easTime(t)}
	}
	return map[string]any{"d": t.In(a.Zone).Format("20060102T150405"), "tz": a.Zone.String()}
}

// rule writes a recurrence. Without a day or a month, the series follows its first occurrence.
func (r *Recurrence) rule(a *Appointment) map[string]any {
	x := map[string]any{"freq": r.Frequency, "interval": map[string]any{"ival": max(1, r.Interval)}}
	if len(r.Days) > 0 {
		var days []any
		for _, d := range r.Days {
			w := map[string]any{"day": d}
			if r.Nth != 0 {
				w["ordwk"] = r.Nth
			}
			days = append(days, w)
		}
		x["byday"] = map[string]any{"wkday": days}
	}
	if r.MonthDay != 0 {
		x["bymonthday"] = map[string]any{"modaylist": strconv.Itoa(r.MonthDay)}
	}
	if r.Month != 0 {
		x["bymonth"] = map[string]any{"molist": strconv.Itoa(r.Month)}
	}
	if r.Count > 0 {
		x["count"] = map[string]any{"num": r.Count}
	}
	if !r.Until.IsZero() {
		x["until"] = map[string]any{"d": easTime(r.Until)}
	}
	return x
}

type apptZ struct {
	D   int64           `json:"d"`
	UID string          `json:"uid"`
	Inv oneOrMany[invZ] `json:"inv"`
}

type invZ struct {
	ID      looseString      `json:"id"`
	RecurID string           `json:"recurId"`
	Comp    oneOrMany[compZ] `json:"comp"`
}

// inviteID names an invite as Zimbra's calendar requests want it.
func (i *invZ) inviteID(item string) string { return item + "-" + string(i.ID) }

type compZ struct {
	// CompNum names the component in its invitation: not always the first one.
	CompNum int    `json:"compNum"`
	RidZ    string `json:"ridZ"` // the recurrence id in UTC
	Name    string `json:"name"`
	Loc     string `json:"loc"`
	Class   string `json:"class"`
	FB      string `json:"fb"`
	FBA     string `json:"fba"`
	Status  string `json:"status"`
	D       int64  `json:"d"`
	Ex      truth  `json:"ex"`
	IsOrg   truth  `json:"isOrg"`
	Rsvp    truth  `json:"rsvp"`
	AllDay  truth  `json:"allDay"`

	S   oneOrMany[dateZ] `json:"s"`
	E   oneOrMany[dateZ] `json:"e"`
	Dur oneOrMany[durZ]  `json:"dur"`
	Or  oneOrMany[struct {
		A string `json:"a"`
		D string `json:"d"`
	}] `json:"or"`
	At    oneOrMany[attendeeZ] `json:"at"`
	Desc  oneOrMany[textZ]     `json:"desc"`
	Alarm oneOrMany[alarmZ]    `json:"alarm"`
	Recur oneOrMany[recurZ]    `json:"recur"`
}

type dateZ struct {
	D  string `json:"d"`
	TZ string `json:"tz"`
	U  int64  `json:"u"`
}

type durZ struct {
	W int `json:"w"`
	D int `json:"d"`
	H int `json:"h"`
	M int `json:"m"`
	S int `json:"s"`
}

func (d durZ) minutes() int { return d.W*7*24*60 + d.D*24*60 + d.H*60 + d.M + d.S/60 }

type attendeeZ struct {
	A      string `json:"a"`
	D      string `json:"d"`
	Ptst   string `json:"ptst"`
	Role   string `json:"role"`
	CUType string `json:"cutype"`
}

type textZ struct {
	Content string `json:"_content"`
}

type alarmZ struct {
	Action  string `json:"action"`
	Trigger oneOrMany[struct {
		Rel oneOrMany[struct {
			durZ
			Neg     truth  `json:"neg"`
			Related string `json:"related"`
		}] `json:"rel"`
	}] `json:"trigger"`
}

type recurZ struct {
	Add oneOrMany[struct {
		Rule oneOrMany[ruleZ] `json:"rule"`
	}] `json:"add"`
}

type ruleZ struct {
	Freq     string `json:"freq"`
	Interval oneOrMany[struct {
		Ival int `json:"ival"`
	}] `json:"interval"`
	ByDay oneOrMany[struct {
		Wkday oneOrMany[struct {
			Day   string `json:"day"`
			Ordwk int    `json:"ordwk"`
		}] `json:"wkday"`
	}] `json:"byday"`
	ByMonthDay oneOrMany[struct {
		List looseString `json:"modaylist"`
	}] `json:"bymonthday"`
	ByMonth oneOrMany[struct {
		List looseString `json:"molist"`
	}] `json:"bymonth"`
	BySetPos oneOrMany[struct {
		List looseString `json:"poslist"`
	}] `json:"bysetpos"`
	Until oneOrMany[struct {
		D string `json:"d"`
	}] `json:"until"`
	Count oneOrMany[struct {
		Num int `json:"num"`
	}] `json:"count"`
}

// truth reads a boolean that Zimbra may write as true or as "1".
type truth bool

func (t *truth) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	v, _ := strconv.ParseBool(s)
	*t = truth(v)
	return nil
}

// number is what a request calls the component of an invite, beside the invite itself.
func (i *invZ) number() int {
	if len(i.Comp) == 0 {
		return 0
	}
	return i.Comp[0].CompNum
}

// original is the date of the series that an exception stands for. Zimbra gives it in UTC beside
// the recurrence id, whose zone may have a name this system does not know.
func (i *invZ) original(zone *time.Location) (time.Time, error) {
	if len(i.Comp) > 0 && i.Comp[0].RidZ != "" && !bool(i.Comp[0].AllDay) {
		return parseDate(i.Comp[0].RidZ, zone)
	}
	return parseDate(i.RecurID, zone)
}

// series gives the invite of the series. An account invited to a single occurrence has only that
// one, which then stands alone.
func (x *apptZ) series() *invZ {
	for i := range x.Inv {
		if len(x.Inv[i].Comp) > 0 && !bool(x.Inv[i].Comp[0].Ex) {
			return &x.Inv[i]
		}
	}
	if len(x.Inv) > 0 && len(x.Inv[0].Comp) > 0 {
		return &x.Inv[0]
	}
	return nil
}

// appointment joins the series and its exceptions.
func (x *apptZ) appointment(accountZone func() *time.Location) (*Appointment, error) {
	main := x.series()
	if main == nil {
		return nil, errors.New("no invite")
	}
	a, err := main.Comp[0].appointment(x, accountZone)
	if err != nil {
		return nil, err
	}
	if a.Recurrence == nil {
		return a, nil
	}
	for i := range x.Inv {
		inv := &x.Inv[i]
		if len(inv.Comp) == 0 || !bool(inv.Comp[0].Ex) {
			continue
		}
		c := &inv.Comp[0]
		original, err := inv.original(a.Zone)
		if err != nil {
			return nil, err
		}
		if c.Status == "CANC" {
			a.Exceptions = append(a.Exceptions, Exception{Original: original, Deleted: true})
			continue
		}
		o, err := c.appointment(x, accountZone)
		if err != nil {
			return nil, err
		}
		a.Exceptions = append(a.Exceptions, Exception{Original: original, Override: o})
	}
	return a, nil
}

func (c *compZ) appointment(x *apptZ, accountZone func() *time.Location) (*Appointment, error) {
	if len(c.S) == 0 {
		return nil, errors.New("no start")
	}
	zone := accountZone
	if loc, err := time.LoadLocation(c.S[0].TZ); c.S[0].TZ != "" && err == nil {
		zone = func() *time.Location { return loc }
	}
	a := &Appointment{UID: x.UID, Stamp: time.UnixMilli(c.D), Subject: c.Name, Location: c.Loc, AllDay: bool(c.AllDay),
		Own: bool(c.IsOrg), Rsvp: bool(c.Rsvp), Busy: c.FBA, Class: c.Class, Reminder: -1, Cancelled: c.Status == "CANC", Zone: zone()}
	if a.Busy == "" {
		a.Busy = c.FB
	}
	if c.D == 0 {
		a.Stamp = time.UnixMilli(x.D)
	}
	var err error
	if a.Start, a.End, err = c.times(a.Zone); err != nil {
		return nil, err
	}
	if len(c.Or) > 0 {
		a.OrganizerEmail, a.OrganizerName = c.Or[0].A, c.Or[0].D
	}
	for _, p := range c.At {
		a.Attendees = append(a.Attendees, Attendee{Name: p.D, Email: p.A, Status: p.Ptst, Optional: p.Role == "OPT", Resource: p.CUType == "RES"})
	}
	if len(c.Desc) > 0 {
		a.Notes = mail.Event{Description: c.Desc[0].Content}.Notes()
	}
	a.Reminder = c.reminder()
	a.Recurrence, err = c.recurrence(a.Zone)
	return a, err
}

// times gives the start and the excluded end. Zimbra writes the last day of an all-day event, and
// a rule may give a duration instead of an end.
func (c *compZ) times(zone *time.Location) (start, end time.Time, err error) {
	if start, err = c.S[0].instant(zone); err != nil {
		return
	}
	switch {
	case len(c.E) > 0:
		if end, err = c.E[0].instant(zone); err != nil {
			return
		}
	case len(c.Dur) > 0:
		end = start.Add(time.Duration(c.Dur[0].minutes()) * time.Minute)
	default:
		end = start
	}
	if c.AllDay {
		end = end.AddDate(0, 0, 1)
	}
	return
}

func (d dateZ) instant(zone *time.Location) (time.Time, error) {
	if d.U != 0 {
		return time.UnixMilli(d.U), nil
	}
	return parseDate(d.D, zone)
}

// parseDate reads a date as iCalendar writes it: in UTC, or as a day in the zone. Zimbra may name
// the zone before the date, as in the recurrence id of a modified date: TZID=Europe/Paris:…, or for an
// all-day series VALUE=DATE:….
func parseDate(s string, zone *time.Location) (time.Time, error) {
	s = strings.TrimPrefix(s, "VALUE=DATE:")
	// The last colon: the name of a zone may hold one.
	if rest, ok := strings.CutPrefix(s, "TZID="); ok {
		if i := strings.LastIndexByte(rest, ':'); i >= 0 {
			if loc, err := time.LoadLocation(strings.Trim(rest[:i], `"`)); err == nil {
				zone = loc
			}
			s = rest[i+1:]
		}
	}
	for _, f := range []struct {
		layout string
		loc    *time.Location
	}{{"20060102T150405Z", time.UTC}, {"20060102T150405", zone}, {"20060102", zone}} {
		if t, err := time.ParseInLocation(f.layout, s, f.loc); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("date %q", s)
}

func (c *compZ) reminder() int {
	for _, a := range c.Alarm {
		if a.Action != "DISPLAY" || len(a.Trigger) == 0 || len(a.Trigger[0].Rel) == 0 {
			continue
		}
		r := a.Trigger[0].Rel[0]
		if r.Related == "START" && (bool(r.Neg) || r.minutes() == 0) {
			return r.minutes()
		}
	}
	return -1
}

func (c *compZ) recurrence(zone *time.Location) (*Recurrence, error) {
	if len(c.Recur) == 0 || len(c.Recur[0].Add) == 0 || len(c.Recur[0].Add[0].Rule) == 0 {
		return nil, nil
	}
	x := c.Recur[0].Add[0].Rule[0]
	switch x.Freq {
	case "DAI", "WEE", "MON", "YEA":
	default:
		return nil, nil // EAS has no rule by the hour: the first occurrence stands alone
	}
	r := &Recurrence{Frequency: x.Freq, Interval: 1}
	if len(x.Interval) > 0 && x.Interval[0].Ival > 0 {
		r.Interval = x.Interval[0].Ival
	}
	if len(x.ByDay) > 0 {
		for _, d := range x.ByDay[0].Wkday {
			r.Days = append(r.Days, d.Day)
			if d.Ordwk != 0 {
				r.Nth = d.Ordwk
			}
		}
	}
	if len(x.ByMonthDay) > 0 {
		r.MonthDay, _ = strconv.Atoi(firstOf(x.ByMonthDay[0].List))
	}
	if len(x.ByMonth) > 0 {
		r.Month, _ = strconv.Atoi(firstOf(x.ByMonth[0].List))
	}
	if len(x.BySetPos) > 0 {
		r.Nth, _ = strconv.Atoi(firstOf(x.BySetPos[0].List))
	}
	if len(x.Count) > 0 {
		r.Count = x.Count[0].Num
	}
	if len(x.Until) > 0 {
		t, err := parseDate(x.Until[0].D, zone)
		if err != nil {
			return nil, err
		}
		if !strings.Contains(x.Until[0].D, "T") {
			t = t.AddDate(0, 0, 1).Add(-time.Second) // the last day is included
		}
		r.Until = t
	}
	return r, nil
}

func firstOf(list looseString) string {
	s, _, _ := strings.Cut(string(list), ",")
	return s
}
