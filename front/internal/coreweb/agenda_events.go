// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"html"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The events of the core are CalendarEvents (draft-ietf-jmap-calendars-36, 5): JSCalendar events (jscalendarbis-25). The core gives
// the occurrences of a series, for a window, as events of their own: an identifier of the series' and the key of the date,
// « <id>_<key> » (the key is the date as iCalendar writes it, 20261218T100000), which the front keeps as the occurrence of an
// event: the front's Occurrence is that key.

// localLayout is a LocalDateTime of JSCalendar.
const localLayout = "2006-01-02T15:04:05"

// maxWindow is the longest window the front asks the core to expand: the core refuses more than 400 days (maxExpandedQueryDuration).
const maxWindow = 360 * 24 * time.Hour

// occurrenceKey is what the core calls a date of a series: eight digits, a T, six digits.
var occurrenceKey = regexp.MustCompile(`^\d{8}T\d{6}$`)

// coreEvent is a CalendarEvent of the core, as far as the front reads it.
type coreEvent struct {
	ID               string  `json:"id"`
	BaseEventID      *string `json:"baseEventId"`
	RecurrenceID     *string `json:"recurrenceId"`
	RecurrenceIDZone *string `json:"recurrenceIdTimeZone"`
	UID              string  `json:"uid"`
	Title            string  `json:"title"`
	Description      string  `json:"description"`
	DescriptionType  string  `json:"descriptionContentType"`
	ShowWithoutTime  bool    `json:"showWithoutTime"`
	Start            string  `json:"start"`
	TimeZone         *string `json:"timeZone"`
	Duration         string  `json:"duration"`
	UTCStart         string  `json:"utcStart"`
	UTCEnd           string  `json:"utcEnd"`
	Locations        map[string]struct {
		Name string `json:"name"`
	} `json:"locations"`
	MainLocationID *string                    `json:"mainLocationId"`
	Participants   map[string]coreParticipant `json:"participants"`
	Organizer      *string                    `json:"organizerCalendarAddress"`
	FreeBusyStatus string                     `json:"freeBusyStatus"`
	Privacy        string                     `json:"privacy"`
	Status         string                     `json:"status"`
	Alerts         map[string]coreAlert       `json:"alerts"`
	Rule           *coreRule                  `json:"recurrenceRule"`
	CalendarIDs    map[string]bool            `json:"calendarIds"`
	IsOrigin       bool                       `json:"isOrigin"`
	Keywords       map[string]bool            `json:"keywords"`            // the user's own (-36 5.4); nil when the event has none (absent or null)
	Method         string                     `json:"method"`              // CalendarEvent/parse: the METHOD of the file the event is of, in lower case
	Sequence       int                        `json:"sequence"`            // the SEQUENCE: only asked of the event a file names (invitation.go)
	Overrides      map[string]any             `json:"recurrenceOverrides"` // the dates of a series that were changed, by their local date (asked of a renewed invitation only)
	acct           string                     // the account that holds it
}

// coreParticipant is a participant as the core says it (jscalendarbis-25, -32, 2.3.4): a role is one string (required, optional, chair,
// informational), the organizer has isOwner, and the address the invitations go to is the calendarAddress.
type coreParticipant struct {
	Name            string `json:"name"`
	Email           string `json:"email"`
	CalendarAddress string `json:"calendarAddress"`
	Kind            string `json:"kind"`
	Role            string `json:"role"`
	IsOwner         bool   `json:"isOwner"`
	Status          string `json:"participationStatus"`
	ScheduleAgent   string `json:"scheduleAgent"`
}

// isMine says whether the participant is one of the account's: by its calendar address, as the core knows it (an event's participant is the one
// an address names), else by its e-mail address.
func (p coreParticipant) isMine(self []string) bool {
	if a := strings.ToLower(strings.TrimPrefix(p.CalendarAddress, "mailto:")); a != "" {
		return slices.Contains(self, a)
	}
	return slices.Contains(self, p.address())
}

// address is the participant's e-mail address, from its email or its calendar address (a mailto: address).
func (p coreParticipant) address() string {
	a := p.Email
	if a == "" {
		a = strings.TrimPrefix(p.CalendarAddress, "mailto:")
	}
	return strings.ToLower(a)
}

type coreAlert struct {
	Trigger struct {
		Type       string `json:"@type"`
		Offset     string `json:"offset"`
		RelativeTo string `json:"relativeTo"`
	} `json:"trigger"`
}

type coreRule struct {
	Frequency string `json:"frequency"`
	Interval  int    `json:"interval"`
	ByDay     []struct {
		Day string `json:"day"`
	} `json:"byDay"`
	Count int    `json:"count"`
	Until string `json:"until"`
}

var eventProperties = []string{"id", "baseEventId", "recurrenceId", "uid", "title", "description", "descriptionContentType", "showWithoutTime",
	"start", "timeZone", "duration", "utcStart", "utcEnd", "locations", "mainLocationId", "participants", "organizerCalendarAddress",
	"freeBusyStatus", "privacy", "status", "alerts", "recurrenceRule", "calendarIds", "isOrigin", "keywords"}

// the properties the days of a month are read from: no participants, no texts.
var dayProperties = []string{"id", "start", "timeZone", "duration", "showWithoutTime", "utcStart", "utcEnd"}

// zoneName is the name the core is told of a zone: a name of the database. A zone that has none (time.Local, which Timezone never
// gives) is UTC.
func zoneName(z *time.Location) string {
	if z == nil || z == time.Local || z.String() == "Local" {
		return "UTC"
	}
	return z.String()
}

// parseLocal reads a LocalDateTime in a zone.
func parseLocal(s string, z *time.Location) (time.Time, bool) {
	t, err := time.ParseInLocation(localLayout, s, z)
	return t, err == nil
}

// addDuration adds an ISO 8601 duration (P1DT2H30M, PT1H, P1W) to a time: the days and weeks are calendar days, the rest elapsed
// time. A negative duration has its sign in front.
func addDuration(t time.Time, d string) (time.Time, bool) {
	days, rest, ok := splitDuration(d)
	if !ok {
		return t, false
	}
	return t.AddDate(0, 0, days).Add(rest), true
}

// splitDuration reads an ISO 8601 duration as a number of calendar days and a time of the day.
func splitDuration(d string) (days int, rest time.Duration, ok bool) {
	sign := 1
	if strings.HasPrefix(d, "-") {
		sign, d = -1, d[1:]
	}
	d, found := strings.CutPrefix(d, "P")
	if !found || d == "" {
		return 0, 0, false
	}
	inTime := false
	num := ""
	parts := 0
	for _, r := range d {
		switch {
		case r >= '0' && r <= '9' || r == '.' && inTime:
			num += string(r)
		case r == 'T':
			inTime = true
		default:
			if num == "" {
				return 0, 0, false
			}
			f, err := strconv.ParseFloat(num, 64)
			if err != nil {
				return 0, 0, false
			}
			num = ""
			parts++
			switch {
			case r == 'W' && !inTime:
				days += sign * 7 * int(f)
			case r == 'D' && !inTime:
				days += sign * int(f)
			case r == 'H' && inTime:
				rest += time.Duration(sign) * time.Duration(f*float64(time.Hour))
			case r == 'M' && inTime:
				rest += time.Duration(sign) * time.Duration(f*float64(time.Minute))
			case r == 'S' && inTime:
				rest += time.Duration(sign) * time.Duration(f*float64(time.Second))
			default:
				return 0, 0, false
			}
		}
	}
	return days, rest, num == "" && parts > 0
}

var (
	htmlBreaks = regexp.MustCompile(`(?i)<br\s*/?>|</p>|</div>|</li>`)
	htmlTags   = regexp.MustCompile(`<[^>]*>`)
)

// textOfHTML is a description written in HTML, read as text: the tags go, a break or a paragraph is a line. The front shows a
// description as text, and writes it back only when the person changed it.
func textOfHTML(s string) string {
	s = htmlBreaks.ReplaceAllString(s, "\n")
	s = htmlTags.ReplaceAllString(s, "")
	return strings.TrimSpace(html.UnescapeString(s))
}

// cals maps the front's identifiers of the calendars to the core's.
type calMap map[string]coreCalendar

func (s *Store) calMap(ctx context.Context) (*jmapSession, calMap, error) {
	j, cals, err := s.calendars(ctx)
	if err != nil {
		return nil, nil, err
	}
	m := calMap{}
	for _, c := range cals {
		m[c.frontID(c.acct == j.calendarsAccount())] = c
	}
	return j, m, nil
}

// identities are the addresses of the account (ParticipantIdentity, read only at the core), in lower case.
func (s *Store) identities(ctx context.Context, j *jmapSession) ([]string, error) {
	_, rs, err := s.api(ctx, []string{capCore, capCalendars}, call("ParticipantIdentity/get", map[string]any{"accountId": j.calendarsAccount(),
		"properties": []string{"calendarAddress"}}, "i"))
	if err != nil {
		return nil, err
	}
	var got struct {
		List []struct {
			CalendarAddress string `json:"calendarAddress"`
		} `json:"list"`
	}
	if err := decode(rs[0], "ParticipantIdentity/get", &got); err != nil {
		return nil, err
	}
	var out []string
	for _, i := range got.List {
		out = append(out, strings.ToLower(strings.TrimPrefix(i.CalendarAddress, "mailto:")))
	}
	return out, nil
}

// occurrencesOf reads the occurrences that overlap a window in a calendar: one query of the core (its filter takes one calendar,
// and its expansion no operator, and no more than 400 days), then the events of the page, a page of the most the core gives at
// once.
func (s *Store) occurrencesOf(ctx context.Context, j *jmapSession, c coreCalendar, z *time.Location, start, end time.Time, props []string) ([]coreEvent, error) {
	var out []coreEvent
	seen := map[string]bool{}
	limit := min(j.maxGet(), 1000)
	for from := start; from.Before(end); from = from.Add(maxWindow) {
		to := from.Add(maxWindow)
		if to.After(end) {
			to = end
		}
		for position := 0; ; {
			filter := map[string]any{"inCalendar": c.ID, "after": from.In(z).Format(localLayout), "before": to.In(z).Format(localLayout)}
			_, rs, err := s.api(ctx, []string{capCore, capCalendars},
				call("CalendarEvent/query", map[string]any{"accountId": c.acct, "filter": filter, "sort": []map[string]any{{"property": "start"}},
					"expandRecurrences": true, "timeZone": zoneName(z), "position": position, "limit": limit}, "q"),
				call("CalendarEvent/get", map[string]any{"accountId": c.acct, "properties": props, "timeZone": zoneName(z),
					"#ids": map[string]any{"resultOf": "q", "name": "CalendarEvent/query", "path": "/ids"}}, "g"))
			if err != nil {
				return nil, err
			}
			var q struct {
				IDs   []string `json:"ids"`
				Limit *int     `json:"limit"`
			}
			var g struct {
				List []coreEvent `json:"list"`
			}
			if err := decode(rs[0], "CalendarEvent/query", &q); err != nil {
				return nil, err
			}
			if err := decode(rs[1], "CalendarEvent/get", &g); err != nil {
				return nil, err
			}
			for _, e := range g.List {
				if seen[e.ID] {
					continue // an occurrence at the joint of two windows
				}
				seen[e.ID] = true
				e.acct = c.acct
				out = append(out, e)
			}
			// The core may give fewer than were asked, and then says its limit (RFC 8620, 5.5): a page is full when it holds that many.
			page := limit
			if q.Limit != nil && *q.Limit > 0 {
				page = min(limit, *q.Limit)
			}
			if len(q.IDs) < page {
				break
			}
			position += len(q.IDs)
		}
	}
	return out, nil
}

// span is the start and the end (exclusive) of an event, in the account's zone. An event of a whole day has no time: its days are
// those of its date, in that zone; a floating event is read in that zone too.
func (e coreEvent) span(z *time.Location) (start, end time.Time, ok bool) {
	if !e.ShowWithoutTime && e.UTCStart != "" && e.UTCEnd != "" {
		a, err1 := time.Parse(time.RFC3339, e.UTCStart)
		b, err2 := time.Parse(time.RFC3339, e.UTCEnd)
		if err1 == nil && err2 == nil {
			return a.In(z), b.In(z), true
		}
	}
	at := z
	if e.TimeZone != nil && !e.ShowWithoutTime {
		l, err := time.LoadLocation(*e.TimeZone)
		if err != nil {
			return start, end, false
		}
		at = l
	}
	start, ok = parseLocal(e.Start, at)
	if !ok {
		return start, end, false
	}
	end, ok = addDuration(start, cmpDuration(e.Duration))
	return start.In(z), end.In(z), ok
}

func cmpDuration(d string) string {
	if d == "" {
		return "PT0S"
	}
	return d
}

// reminderMinutes is the first alert before the start of the event, in minutes: ReminderAtStart for one at the start.
func (e coreEvent) reminderMinutes() int {
	keys := make([]string, 0, len(e.Alerts))
	for k := range e.Alerts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		a := e.Alerts[k]
		if a.Trigger.Type != "OffsetTrigger" || (a.Trigger.RelativeTo != "" && a.Trigger.RelativeTo != "start") {
			continue
		}
		days, rest, ok := splitDuration(a.Trigger.Offset)
		if !ok {
			continue
		}
		d := time.Duration(days)*24*time.Hour + rest
		switch {
		case d == 0:
			return mail.ReminderAtStart
		case d < 0:
			return int((-d) / time.Minute)
		}
	}
	return 0
}

// frontEvent reads a CalendarEvent as the record of the front. The calendar is the front's identifier of the one it is in.
func (e coreEvent) frontEvent(z *time.Location, own bool, calendar string, self []string) (mail.Event, bool) {
	start, end, ok := e.span(z)
	if !ok {
		return mail.Event{}, false
	}
	id := e.ID
	var occurrence string
	if e.BaseEventID != nil && *e.BaseEventID != "" {
		id = *e.BaseEventID
		occurrence = strings.TrimPrefix(e.ID, id+"_")
		if !occurrenceKey.MatchString(occurrence) {
			occurrence = ""
		}
	}
	if !own {
		id = joinID(e.acct, id)
	}
	ev := mail.Event{ID: id, UID: e.UID, Occurrence: occurrence, CalendarID: calendar, Title: e.Title, Start: start, End: end, WholeDay: e.ShowWithoutTime,
		Recurring: e.Rule != nil || occurrence != "", Availability: "B", Private: e.Privacy == "private" || e.Privacy == "secret",
		Cancelled: e.Status == "cancelled", Reminder: e.reminderMinutes()}
	if e.DescriptionType == "text/html" {
		ev.Description = textOfHTML(e.Description)
	} else {
		ev.Description = e.Description
	}
	ev.Location = e.location()
	switch {
	case e.Status == "cancelled" || e.FreeBusyStatus == "free": // a cancelled meeting takes no time
		ev.Availability = "F"
	case e.Status == "tentative":
		ev.Availability = "T"
	}
	if e.Organizer != nil {
		ev.OrganizerEmail = strings.ToLower(strings.TrimPrefix(*e.Organizer, "mailto:"))
	}
	keys := make([]string, 0, len(e.Participants))
	for k := range e.Participants {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		p := e.Participants[k]
		a := p.address()
		if a != "" && (p.IsOwner || a == ev.OrganizerEmail) && ev.OrganizerName == "" {
			ev.OrganizerName = p.Name
			if ev.OrganizerEmail == "" {
				ev.OrganizerEmail = a
			}
		}
		if slices.Contains(self, a) {
			ev.Response = responseOf(p.Status)
		}
		if p.IsOwner {
			continue
		}
		part := mail.Participant{Name: p.Name, Email: a, Response: responseOf(p.Status), Optional: p.Role == "optional"}
		switch p.Kind {
		case "location":
			part.Resource = "Location"
		case "resource":
			part.Resource = "Equipment"
		}
		ev.Participants = append(ev.Participants, part)
	}
	ev.Guests = len(ev.Participants) > 0
	ev.Organizer = e.IsOrigin && (ev.OrganizerEmail == "" || slices.Contains(self, ev.OrganizerEmail))
	if e.Rule != nil {
		ev.Frequence, ev.Interval, ev.Repeats = frequenceOf(e.Rule.Frequency), e.Rule.Interval, e.Rule.Count
		for _, d := range e.Rule.ByDay {
			ev.Days = append(ev.Days, strings.ToUpper(d.Day))
		}
		// The end of a series is a day, as the screen shows it and reads it back (midnight): the hour of the until does not count.
		if until, ok := parseLocal(e.Rule.Until, z); ok {
			ev.EndSeries = time.Date(until.Year(), until.Month(), until.Day(), 0, 0, 0, 0, z)
		}
	}
	return ev, true
}

func (e coreEvent) location() string {
	if e.MainLocationID != nil {
		if l, ok := e.Locations[*e.MainLocationID]; ok {
			return l.Name
		}
	}
	keys := make([]string, 0, len(e.Locations))
	for k := range e.Locations {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if n := e.Locations[k].Name; n != "" {
			return n
		}
	}
	return ""
}

func responseOf(s string) string {
	switch s {
	case "accepted":
		return mail.ResponseAccepted
	case "tentative":
		return mail.ResponseProvisional
	case "declined":
		return mail.ResponseRefused
	}
	return mail.ResponseWaiting
}

func frequenceOf(f string) string {
	switch f {
	case "daily":
		return "DAI"
	case "weekly":
		return "WEE"
	case "monthly":
		return "MON"
	case "yearly":
		return "YEA"
	}
	return ""
}

// Events lists the occurrences of these calendars between two dates.
func (s *Store) Events(ctx context.Context, calendars []mail.Folder, start, end time.Time) ([]mail.Event, error) {
	j, byID, err := s.calMap(ctx)
	if err != nil {
		return nil, err
	}
	self, err := s.identities(ctx, j)
	if err != nil {
		return nil, err
	}
	z := s.Timezone(ctx)
	var out []mail.Event
	for _, f := range calendars {
		c, ok := byID[f.ID]
		if !ok {
			continue
		}
		list, err := s.occurrencesOf(ctx, j, c, z, start, end, eventProperties)
		if err != nil {
			return nil, err
		}
		own := c.acct == j.calendarsAccount()
		for _, ce := range list {
			if ev, ok := ce.frontEvent(z, own, f.ID, self); ok {
				ev.Color, ev.RGB = f.Color, f.RGB
				out = append(out, ev)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b mail.Event) int { return a.Start.Compare(b.Start) })
	return out, nil
}

// BusyDays gives the days on which these calendars have an occurrence between two dates, in the account's zone.
func (s *Store) BusyDays(ctx context.Context, calendars []mail.Folder, start, end time.Time) (map[string]bool, error) {
	j, byID, err := s.calMap(ctx)
	if err != nil {
		return nil, err
	}
	z := s.Timezone(ctx)
	out := map[string]bool{}
	for _, f := range calendars {
		c, ok := byID[f.ID]
		if !ok {
			continue
		}
		list, err := s.occurrencesOf(ctx, j, c, z, start, end, dayProperties)
		if err != nil {
			return nil, err
		}
		for _, ce := range list {
			a, b, ok := ce.span(z)
			if !ok {
				continue
			}
			last := b
			if b.After(a) {
				last = b.Add(-time.Nanosecond)
			}
			// From noon, by dates: midnight does not exist the day summer time starts there at midnight (Santiago, Havana).
			for d := time.Date(a.Year(), a.Month(), a.Day(), 12, 0, 0, 0, z); d.Format("2006-01-02") <= last.Format("2006-01-02"); d = d.AddDate(0, 0, 1) {
				out[d.Format("2006-01-02")] = true
			}
		}
	}
	return out, nil
}

// Event reads an event, or one date of a series. An identifier of a message (an invitation read from a mail) is not an event of the
// core's: the core does not match an invitation received to its event yet.
func (s *Store) Event(ctx context.Context, id, occurrence string) (*mail.Event, error) {
	j, byID, err := s.calMap(ctx)
	if err != nil {
		return nil, err
	}
	acct, raw, err := j.calendarAccountOf(id)
	if err != nil {
		return nil, err
	}
	ids := []string{raw}
	if occurrence != "" {
		if !occurrenceKey.MatchString(occurrence) {
			return nil, mail.ErrNotFound
		}
		ids = []string{raw + "_" + occurrence, raw}
	}
	self, err := s.identities(ctx, j)
	if err != nil {
		return nil, err
	}
	z := s.Timezone(ctx)
	_, rs, err := s.api(ctx, []string{capCore, capCalendars}, call("CalendarEvent/get", map[string]any{"accountId": acct, "ids": ids,
		"properties": eventProperties, "timeZone": zoneName(z)}, "g"))
	if err != nil {
		return nil, err
	}
	var g struct {
		List []coreEvent `json:"list"`
	}
	if err := decode(rs[0], "CalendarEvent/get", &g); err != nil {
		return nil, err
	}
	var main, base *coreEvent
	for i := range g.List {
		switch g.List[i].ID {
		case ids[0]:
			main = &g.List[i]
		case raw:
			base = &g.List[i]
		}
	}
	if main == nil {
		return nil, mail.ErrNotFound
	}
	main.acct = acct
	if main.Rule == nil && base != nil {
		main.Rule = base.Rule // the series' rule: an occurrence has none of its own
	}
	own := acct == j.calendarsAccount()
	calendar := ""
	for _, k := range trueKeys(main.CalendarIDs) {
		for front, c := range byID {
			if c.acct == acct && c.ID == k && (calendar == "" || front < calendar) {
				calendar = front
			}
		}
		if calendar != "" {
			break
		}
	}
	ev, ok := main.frontEvent(z, own, calendar, self)
	if !ok {
		return nil, mail.ErrNotFound
	}
	// The state of the series is read with the date, in the same call: a date cancelled by the organizer leaves the series standing (the core records an
	// exception of status cancelled), and removing the series from a date that is cancelled alone would remove all of it.
	if base != nil {
		ev.SeriesCancelled = base.Status == "cancelled"
	} else {
		ev.SeriesCancelled = ev.Cancelled
	}
	ev.Tags = s.eventTags(ctx, main.Keywords)
	if f := byID[calendar]; f.RGB() != "" {
		ev.RGB = f.RGB()
	}
	return &ev, nil
}

func trueKeys(m map[string]bool) []string {
	var out []string
	for k, v := range m {
		if v {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// RGB is the free color of a calendar, as the front shows it.
func (c coreCalendar) RGB() string {
	if c.Color == nil {
		return ""
	}
	return *c.Color
}
