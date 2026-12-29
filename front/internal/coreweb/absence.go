// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The automatic reply is the account's VacationResponse (RFC 8621, 8): one object, "singleton", updated and never made nor destroyed. It is
// a message and its dates: the core has nothing for another message to the outside, an appointment in the calendar or a reminder to keep.
const (
	capVacation = "urn:ietf:params:jmap:vacationresponse"
	// maxAbsenceText is what the core keeps of a text of the response, in octets (mail.MaxVacationBody).
	maxAbsenceText = 64 << 10
)

var (
	errAbsenceTooLong = mail.Say(i18n.New("The message is too long: 64 KiB at most."))
	errAbsenceText    = mail.Say(i18n.New("The server does not accept this message."))
	errAbsenceDates   = mail.Say(i18n.New("The server does not accept these dates."))
)

// PlainAbsence tells the pages that the automatic reply here is a message and its dates.
func (s *Store) PlainAbsence() bool { return true }

type vacationRow struct {
	IsEnabled bool       `json:"isEnabled"`
	FromDate  *time.Time `json:"fromDate"`
	ToDate    *time.Time `json:"toDate"`
	Subject   *string    `json:"subject"`
	TextBody  *string    `json:"textBody"`
	HTMLBody  *string    `json:"htmlBody"`
}

// vacationAccount is the account of the VacationResponse: the one the session names for it, else the account of the mail.
func (j *jmapSession) vacationAccount() string {
	if a := j.PrimaryAccounts[capVacation]; a != "" {
		return a
	}
	return j.mailAccount()
}

// vacationGet is the call that reads the response, for a request of its own or one with others.
func (j *jmapSession) vacationGet() invocation {
	return call("VacationResponse/get", map[string]any{"accountId": j.vacationAccount()}, "v")
}

// readVacation reads the answer of VacationResponse/get: the singleton, or a response that was never set (off, nothing in it).
func readVacation(r response) (vacationRow, error) {
	var got struct {
		List []vacationRow `json:"list"`
	}
	if err := decode(r, "VacationResponse/get", &got); err != nil {
		return vacationRow{}, err
	}
	if len(got.List) == 0 {
		return vacationRow{}, nil
	}
	return got.List[0], nil
}

// wholeDays says whether a response's dates are whole days in the zone: each date given is the first instant of a day. The end is
// exclusive for the core: the last day is the one of the instant just before it.
func wholeDays(v vacationRow, loc *time.Location) bool {
	return (v.FromDate == nil || mail.IsDayStart(*v.FromDate, loc)) && (v.ToDate == nil || mail.IsDayStart(*v.ToDate, loc))
}

// absenceOf reads a response as the page shows it, in the zone of the account.
func absenceOf(v vacationRow, loc *time.Location) mail.Absence {
	a := mail.Absence{Active: v.IsEnabled, Offered: true, Remind: true}
	if v.TextBody != nil {
		a.Message = *v.TextBody
	}
	if v.HTMLBody != nil {
		a.HTML = *v.HTMLBody
	}
	a.Hours = !wholeDays(v, loc)
	if v.FromDate != nil {
		a.From = *v.FromDate
	}
	if v.ToDate != nil {
		a.To = *v.ToDate
		if !a.Hours {
			y, m, d := v.ToDate.Add(-time.Microsecond).In(loc).Date()
			a.To = mail.DayStart(y, m, d, loc)
		}
	}
	return a
}

// Absence reads the automatic reply.
func (s *Store) Absence(ctx context.Context) (mail.Absence, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return mail.Absence{}, err
	}
	if !j.offers(capVacation) {
		return mail.Absence{}, mail.ErrNotOffered
	}
	_, rs, err := s.api(ctx, []string{capCore, capVacation}, j.vacationGet())
	if err != nil {
		return mail.Absence{}, notOffered(err)
	}
	v, err := readVacation(rs[0])
	if err != nil {
		return mail.Absence{}, notOffered(err)
	}
	a := absenceOf(v, s.Timezone(ctx))
	if p, ok, e := s.prefsFor(ctx); e == nil && ok && p.VacationReminder != nil {
		a.Remind = *p.VacationReminder // the reminder the account chose (vacationReminder)
	}
	return a, nil
}

// lines is a text of the form with its line ends as the core keeps text: the browser sends CRLF.
func lines(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

// WriteAbsence writes the automatic reply: only what changed, the message as text alone (the HTML a client left is taken off, so that
// it does not contradict the text), the dates in UTC. A whole day has its first instant, and the last day ends at the first of the next
// (the core's end is exclusive).
func (s *Store) WriteAbsence(ctx context.Context, a mail.Absence) error {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return err
	}
	if !j.offers(capVacation) {
		return mail.ErrNotOffered
	}
	msg := lines(a.Message)
	if len(msg) > maxAbsenceText {
		return errAbsenceTooLong
	}
	_, rs, err := s.api(ctx, []string{capCore, capVacation}, j.vacationGet())
	if err != nil {
		return notOffered(err)
	}
	was, err := readVacation(rs[0])
	if err != nil {
		return notOffered(err)
	}
	loc := s.Timezone(ctx)
	var from, to *time.Time
	if !a.From.IsZero() {
		t := a.From
		if !a.Hours {
			y, m, d := t.In(loc).Date()
			t = mail.DayStart(y, m, d, loc)
		}
		from = &t
	}
	if !a.To.IsZero() {
		t := a.To
		if !a.Hours {
			t = mail.NextDayStart(t, loc)
		}
		to = &t
	}
	change := map[string]any{}
	if was.IsEnabled != a.Active {
		change["isEnabled"] = a.Active
	}
	if same := was.TextBody != nil && lines(*was.TextBody) == msg || was.TextBody == nil && msg == ""; !same {
		change["textBody"] = nilIfEmpty(msg)
	}
	if was.HTMLBody != nil {
		change["htmlBody"] = nil
	}
	if !sameDate(was.FromDate, from) {
		change["fromDate"] = utc(from)
	}
	if !sameDate(was.ToDate, to) {
		change["toDate"] = utc(to)
	}
	if len(change) == 0 {
		return nil
	}
	return s.vacationSet(ctx, j, change)
}

// StopAbsence turns the automatic reply off, and leaves its text and its dates.
func (s *Store) StopAbsence(ctx context.Context) error {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return err
	}
	if !j.offers(capVacation) {
		return mail.ErrNotOffered
	}
	_, rs, err := s.api(ctx, []string{capCore, capVacation}, j.vacationGet())
	if err != nil {
		return notOffered(err)
	}
	was, err := readVacation(rs[0])
	if err != nil {
		return notOffered(err)
	}
	if !was.IsEnabled {
		return nil
	}
	return s.vacationSet(ctx, j, map[string]any{"isEnabled": false})
}

func (s *Store) vacationSet(ctx context.Context, j *jmapSession, change map[string]any) error {
	_, rs, err := s.api(ctx, []string{capCore, capVacation},
		call("VacationResponse/set", map[string]any{"accountId": j.vacationAccount(), "update": map[string]any{"singleton": change}}, "s"))
	if err != nil {
		return notOffered(err)
	}
	var got struct {
		NotUpdated map[string]setRefusal `json:"notUpdated"`
	}
	if err := decode(rs[0], "VacationResponse/set", &got); err != nil {
		return setError(err)
	}
	if r, bad := got.NotUpdated["singleton"]; bad {
		return vacationRefusal(r)
	}
	return nil
}

func vacationRefusal(r setRefusal) error {
	if r.Type == "invalidProperties" {
		for _, p := range r.Properties {
			switch p {
			case "textBody", "htmlBody", "subject":
				return errAbsenceText
			case "fromDate", "toDate":
				return errAbsenceDates
			}
		}
	}
	return r.err()
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// utc gives a date as JMAP writes it (RFC 8620, 1.4), or null.
func utc(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// sameDate compares two dates at the microsecond, which is what the core keeps; two missing ones are the same.
func sameDate(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.UTC().Truncate(time.Microsecond).Equal(b.UTC().Truncate(time.Microsecond))
}

// absenceInfo puts the automatic reply in the Info of the login, for the reminder: on, and its dates as the core has them (the end is
// exclusive, as the reminder reads it). Nothing keeps the reminder off: it is always wanted.
func absenceInfo(info *mail.Info, v vacationRow) {
	info.AbsenceOn, info.AbsenceRemind, info.AbsenceOffered = v.IsEnabled, true, true // prefsInfo then reads vacationReminder
	if v.FromDate == nil && v.ToDate == nil {
		return
	}
	// Info.AbsenceReminderDue is Classic's: both bounds, or none. The core's response may have one alone, which holds from then on, or
	// until then (RFC 8621, 8): the bound it lacks is put as far as it can go.
	info.AbsenceFrom, info.AbsenceUntil = time.Unix(1, 0), time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	if v.FromDate != nil {
		info.AbsenceFrom = *v.FromDate
	}
	if v.ToDate != nil {
		info.AbsenceUntil = *v.ToDate
	}
}
