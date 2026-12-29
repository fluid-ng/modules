// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The calendars of the core are those of JMAP Calendars (draft-ietf-jmap-calendars-36, 4), read here as the calendars of Classic
// (mail.Folder of the view « appointment »). The core keeps the calendars in iCalendar and serves them as JSCalendar
// (draft-ietf-calext-jscalendarbis-25): the front reads what it serves, and says « not offered » of what it does not (the
// invitations received by mail, the reminders' window, the availabilities: they come with the core's next tranches).
const (
	capCalendars   = "urn:ietf:params:jmap:calendars"
	capPreferences = "https://fluid-ng.com/ns/jmap/preferences"
)

// calendarsAccount is the account that holds the token's calendars: the session's primary one for them, else its mail's.
func (j *jmapSession) calendarsAccount() string {
	if a := j.PrimaryAccounts[capCalendars]; a != "" {
		return a
	}
	return j.mailAccount()
}

// calendarAccounts are the accounts the calendars are read from: the token's own first, then those of the session that share
// calendars with it, by name.
func (j *jmapSession) calendarAccounts() []string {
	out := []string{j.calendarsAccount()}
	var others []string
	for id, a := range j.Accounts {
		if id == j.calendarsAccount() || id == j.mailAccount() || a.IsPersonal {
			continue
		}
		if _, ok := a.Capabilities[capCalendars]; ok {
			others = append(others, id)
		}
	}
	slices.SortFunc(others, func(a, b string) int {
		if c := strings.Compare(mail.Fold(j.Accounts[a].Name), mail.Fold(j.Accounts[b].Name)); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	return append(out, others...)
}

// calendarsOffered says whether the core gives calendars to the token's account.
func (j *jmapSession) calendarsOffered() bool {
	if _, ok := j.Capabilities[capCalendars]; !ok {
		return false
	}
	if acct, known := j.Accounts[j.calendarsAccount()]; known && acct.Capabilities != nil {
		_, ok := acct.Capabilities[capCalendars]
		return ok
	}
	return true
}

// calendarAccountOf is the account a front identifier says: the token's own, or one of those that share calendars.
func (j *jmapSession) calendarAccountOf(front string) (acct, raw string, err error) {
	a, raw := splitID(front)
	if a == "" {
		return j.calendarsAccount(), raw, nil
	}
	if !slices.Contains(j.calendarAccounts(), a) {
		return "", "", mail.ErrNotFound
	}
	return a, raw, nil
}

// coreCalendar is a Calendar of the core (draft-ietf-jmap-calendars-36, 4).
type coreCalendar struct {
	ID                    string          `json:"id"`
	Name                  string          `json:"name"`
	Color                 *string         `json:"color"`
	IsVisible             bool            `json:"isVisible"`
	IsSubscribed          bool            `json:"isSubscribed"`
	IsDefault             bool            `json:"isDefault"`
	IncludeInAvailability string          `json:"includeInAvailability"`
	TimeZone              *string         `json:"timeZone"`
	MyRights              map[string]bool `json:"myRights"`
	acct                  string          // the account that holds it
}

var calendarProperties = []string{"id", "name", "color", "isVisible", "isSubscribed", "isDefault", "includeInAvailability", "timeZone", "myRights"}

// frontID is the identifier the front gives the calendar: « 10 », the one its pages know, for the account's own default
// calendar, whatever the core numbers it; the core's own for the others, with the account when it is a shared one.
func (c coreCalendar) frontID(own bool) string {
	switch {
	case own && c.IsDefault:
		return mail.PrimaryCalendar
	case own:
		return c.ID
	}
	return joinID(c.acct, c.ID)
}

// calendarRights are the letters the front keeps of what the account may do in a calendar: read, write (put, change, delete an
// event), share, and label the events without writing them (mail.TagRight, the core's mayUpdatePrivate).
func calendarRights(r map[string]bool) string {
	var s string
	if r["mayReadItems"] {
		s += "r"
	} else if r["mayReadFreeBusy"] || r["mayRSVP"] {
		s += mail.FreeBusyRight // free and busy time: the level the page names so
	}
	if r["mayWriteAll"] {
		s += "wid"
	}
	if r["mayShare"] {
		s += "x"
	}
	if r["mayUpdatePrivate"] {
		s += mail.TagRight
	}
	return s
}

// calendars reads the calendars of the accounts they are read from, the token's own first, its default calendar at its head.
func (s *Store) calendars(ctx context.Context) (*jmapSession, []coreCalendar, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, nil, err
	}
	if !j.calendarsOffered() {
		return nil, nil, mail.ErrNotOffered
	}
	accounts := j.calendarAccounts()
	var calls []invocation
	for i, a := range accounts {
		calls = append(calls, call("Calendar/get", map[string]any{"accountId": a, "properties": calendarProperties}, "c"+strconv.Itoa(i)))
	}
	rs, err := s.apiAll(ctx, []string{capCore, capCalendars}, calls...)
	if err != nil {
		return nil, nil, err
	}
	var out []coreCalendar
	for i, a := range accounts {
		var got struct {
			List []coreCalendar `json:"list"`
		}
		if err := decode(rs[i], "Calendar/get", &got); err != nil {
			if i > 0 {
				continue // a share that went away: the others are still read
			}
			return nil, nil, err
		}
		for _, c := range got.List {
			c.acct = a
			out = append(out, c)
		}
	}
	rank := map[string]int{}
	for i, a := range accounts {
		rank[a] = i
	}
	slices.SortStableFunc(out, func(a, b coreCalendar) int {
		switch {
		case a.acct != b.acct:
			return rank[a.acct] - rank[b.acct]
		case a.IsDefault != b.IsDefault:
			if a.IsDefault {
				return -1
			}
			return 1
		}
		return 0
	})
	return j, out, nil
}

// Calendars lists the calendars: the account's, those shared with it. The account's default is « 10 », as everywhere in the
// front. A shared calendar the account did not subscribe to is listed, not displayed: ticking it subscribes to it.
func (s *Store) Calendars(ctx context.Context) ([]mail.Folder, error) {
	j, cals, err := s.calendars(ctx)
	if err != nil {
		return nil, err
	}
	l := i18n.From(ctx)
	var out []mail.Folder
	for _, c := range cals {
		own := c.acct == j.calendarsAccount()
		f := mail.Folder{ID: c.frontID(own), Name: c.Name, Icon: "cal", View: "appointment", Ticked: c.IsVisible && (own || c.IsSubscribed),
			NoFreeBusy: own && c.IncludeInAvailability == "none", CanShare: own}
		if own && c.IsDefault && c.Name == "" {
			f.Name = l.T("Calendar")
		}
		if c.Color != nil {
			f.RGB = *c.Color
		}
		if !own {
			f.Share, f.Owner, f.Rights, f.Remote = true, j.Accounts[c.acct].Name, calendarRights(c.MyRights), c.ID
			f.Link = c.IsSubscribed
		}
		out = append(out, f)
	}
	return out, nil
}

// calendarOf finds the calendar a front identifier says.
func (s *Store) calendarOf(ctx context.Context, front string) (*jmapSession, coreCalendar, error) {
	j, cals, err := s.calendars(ctx)
	if err != nil {
		return nil, coreCalendar{}, err
	}
	for _, c := range cals {
		if c.frontID(c.acct == j.calendarsAccount()) == front {
			return j, c, nil
		}
	}
	return nil, coreCalendar{}, mail.ErrNotFound
}

// setCalendar changes properties of a calendar, its own or one of a share.
func (s *Store) setCalendar(ctx context.Context, c coreCalendar, patch map[string]any) error {
	_, rs, err := s.api(ctx, []string{capCore, capCalendars}, call("Calendar/set", map[string]any{"accountId": c.acct,
		"update": map[string]any{c.ID: patch}}, "s"))
	if err != nil {
		return err
	}
	var got struct {
		NotUpdated map[string]struct {
			Type string `json:"type"`
		} `json:"notUpdated"`
	}
	if err := decode(rs[0], "Calendar/set", &got); err != nil {
		return err
	}
	if _, bad := got.NotUpdated[c.ID]; bad {
		return mail.ErrRefused
	}
	return nil
}

// TickCalendar displays a calendar, or hides it. A shared calendar must be subscribed to first: ticking it does both.
func (s *Store) TickCalendar(ctx context.Context, id string, ticked bool) error {
	j, c, err := s.calendarOf(ctx, id)
	if err != nil {
		return err
	}
	patch := map[string]any{"isVisible": ticked}
	if c.acct != j.calendarsAccount() && ticked && !c.IsSubscribed {
		patch["isSubscribed"] = true
	}
	return s.setCalendar(ctx, c, patch)
}

// ExcludeFreeBusy leaves an own calendar out of the free and busy times, or counts it again.
func (s *Store) ExcludeFreeBusy(ctx context.Context, id string, excluded bool) error {
	j, c, err := s.calendarOf(ctx, id)
	if err != nil {
		return err
	}
	if c.acct != j.calendarsAccount() {
		return mail.ErrNotOffered
	}
	v := "all"
	if excluded {
		v = "none"
	}
	return s.setCalendar(ctx, c, map[string]any{"includeInAvailability": v})
}

// Timezone is the account's time zone: the one of its preferences at the core; else the one of its default calendar; else the
// zone of the front's server, as a name the core knows (frontZone). It is never time.Local: the core is told the zone by its name,
// and the front reads what it gives in the same zone. It is read once for the session, and again when the session is (sessionTTL);
// it is not kept when the core could not be asked.
func (s *Store) Timezone(ctx context.Context) *time.Location {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return frontZone()
	}
	j.mu.Lock()
	z := j.zone
	j.mu.Unlock()
	if z != nil {
		return z
	}
	z, final := s.readZone(ctx, j)
	if final {
		j.mu.Lock()
		j.zone = z
		j.mu.Unlock()
	}
	return z
}

// frontZone is the zone of the front's server when it has a name of the database to be told by (TZ), else UTC: the core has no
// word for « Local », and a LocalDateTime written in a zone it is not told is read in UTC.
func frontZone() *time.Location {
	if n := strings.TrimPrefix(os.Getenv("TZ"), ":"); n != "" && n != "Local" {
		if z, err := time.LoadLocation(n); err == nil {
			return z
		}
	}
	return time.UTC
}

// readZone asks the core for the account's zone. A name the front cannot load is none. final says that the core answered: a zone
// that comes of an error is not kept.
func (s *Store) readZone(ctx context.Context, j *jmapSession) (z *time.Location, final bool) {
	if _, ok := j.Capabilities[capPreferences]; ok {
		id, err := s.zoneID(ctx, j)
		if err != nil {
			return frontZone(), false
		}
		if id != "" {
			if z, err := time.LoadLocation(id); err == nil {
				return z, true
			}
		}
	}
	if j.calendarsOffered() {
		_, cals, err := s.calendars(ctx)
		if err != nil {
			return frontZone(), false
		}
		for _, c := range cals {
			if c.acct == j.calendarsAccount() && c.IsDefault && c.TimeZone != nil {
				if z, err := time.LoadLocation(*c.TimeZone); err == nil {
					return z, true
				}
			}
		}
	}
	return frontZone(), true
}

// zoneID is the time zone of the account's preferences at the core: « » when it has none.
func (s *Store) zoneID(ctx context.Context, j *jmapSession) (string, error) {
	_, rs, err := s.api(ctx, []string{capCore, capPreferences}, call("Preferences/get", map[string]any{"accountId": j.mailAccount(),
		"ids": []string{"singleton"}, "properties": []string{"timeZone"}}, "p"))
	if err != nil {
		return "", err
	}
	var got struct {
		List []struct {
			TimeZone *string `json:"timeZone"`
		} `json:"list"`
	}
	if err := decode(rs[0], "Preferences/get", &got); err != nil {
		return "", err
	}
	if len(got.List) == 1 && got.List[0].TimeZone != nil {
		return *got.List[0].TimeZone, nil
	}
	return "", nil
}

// TimezoneID is the time zone of the account's preferences at the core, empty when it has none.
func (s *Store) TimezoneID(ctx context.Context) (string, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return "", err
	}
	if _, ok := j.Capabilities[capPreferences]; !ok {
		return "", mail.ErrNotOffered
	}
	return s.zoneID(ctx, j)
}

// WriteTimezone changes the time zone of the account's preferences at the core: a name of the database.
func (s *Store) WriteTimezone(ctx context.Context, id string) error {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return err
	}
	if _, ok := j.Capabilities[capPreferences]; !ok {
		return mail.ErrNotOffered
	}
	if _, err := time.LoadLocation(id); err != nil || id == "" || id == "Local" {
		return mail.ErrRefused
	}
	_, rs, err := s.api(ctx, []string{capCore, capPreferences}, call("Preferences/set", map[string]any{"accountId": j.mailAccount(),
		"update": map[string]any{"singleton": map[string]any{"timeZone": id}}}, "p"))
	if err != nil {
		return err
	}
	var got struct {
		NotUpdated map[string]any `json:"notUpdated"`
	}
	if err := decode(rs[0], "Preferences/set", &got); err != nil {
		return err
	}
	if len(got.NotUpdated) > 0 {
		return mail.ErrRefused
	}
	j.mu.Lock()
	j.zone = nil
	j.mu.Unlock()
	return nil
}

// CalendarPrefs are the account's, as the core keeps them in its Preferences: the view the calendar opens on, the first day of the week
// (the language's while the account has none), the working hours, the length of a new event, the declined events and the numbers of the
// weeks. A core that does not give them leaves the front's default, which is the week from the language's first day and Classic's
// working hours; the reminder and the calendar of a new event are the front's own (the core keeps neither).
func (s *Store) CalendarPrefs(ctx context.Context) (mail.CalendarPrefs, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return mail.CalendarPrefs{}, err
	}
	if !j.calendarsOffered() {
		return mail.CalendarPrefs{}, mail.ErrNotOffered
	}
	return s.calendarPrefs(ctx), nil
}
