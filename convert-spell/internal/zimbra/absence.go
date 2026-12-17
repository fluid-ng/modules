// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The automatic reply, as Classic's « Absent du bureau » writes it: its preferences, and the
// appointment that blocks the calendar, whose identifier Classic keeps in the mailbox metadata
// (section zwc:implicit, ZmSetting.VACATION_CALENDAR_APPT_ID): either client replaces the other's.
const (
	sectionImplicit = "zwc:implicit"
	metaAbsenceAppt = "zimbraPrefOutOfOfficeCalApptID"
)

// Absence reads the automatic reply and whether the class of service offers it, in one GetInfo,
// and whether an appointment blocks the calendar.
func (s *Store) Absence(ctx context.Context) (mail.Absence, error) {
	var rep struct {
		Attrs struct {
			Attrs struct {
				Feature string `json:"zimbraFeatureOutOfOfficeReplyEnabled"`
			} `json:"_attrs"`
		} `json:"attrs"`
		Prefs struct {
			Attrs map[string]any `json:"_attrs"`
		} `json:"prefs"`
	}
	if err := s.call(ctx, "GetInfo", map[string]any{"_jsns": nsAccount, "sections": "attrs,prefs", "rights": ""}, &rep); err != nil {
		return mail.Absence{}, err
	}
	get := func(n string) string { v, _ := rep.Prefs.Attrs[n].(string); return v }
	on := func(n string) bool { return strings.EqualFold(get(n), "TRUE") }
	a := mail.Absence{Active: on("zimbraPrefOutOfOfficeReplyEnabled"), Message: get("zimbraPrefOutOfOfficeReply"),
		OutsideMessage: get("zimbraPrefOutOfOfficeExternalReply"), Busy: strings.EqualFold(get("zimbraPrefOutOfOfficeFreeBusyStatus"), "BUSY"),
		Offered: strings.EqualFold(rep.Attrs.Attrs.Feature, "TRUE"), Remind: !strings.EqualFold(get("zimbraPrefOutOfOfficeStatusAlertOnLogin"), "FALSE")}
	a.From, _ = time.Parse(dateLDAP, get("zimbraPrefOutOfOfficeFromDate"))
	a.To, _ = time.Parse(dateLDAP, get("zimbraPrefOutOfOfficeUntilDate"))
	// As Classic reads it: whole days when it starts at midnight and stops at 23:59:59, in the
	// account's zone; given hours otherwise.
	if !a.From.IsZero() && !a.To.IsZero() {
		loc := s.Timezone(ctx)
		f, t := a.From.In(loc), a.To.In(loc)
		a.Hours = f.Hour()+f.Minute()+f.Second() != 0 || t.Hour() != 23 || t.Minute() != 59 || t.Second() != 59
	}
	switch {
	case on("zimbraPrefOutOfOfficeSuppressExternalReply"):
		a.Outside = mail.OutsideNone
	case on("zimbraPrefOutOfOfficeExternalReplyEnabled") && strings.EqualFold(get("zimbraPrefExternalSendersType"), "ALLNOTINAB"):
		a.Outside = mail.OutsideUnknown
	case on("zimbraPrefOutOfOfficeExternalReplyEnabled"):
		a.Outside = mail.OutsideAll
	}
	// As Classic shows it: checked when the reply is on and an appointment is known.
	id, err := s.absenceAppointment(ctx)
	if err != nil {
		slog.Warn("absence: calendar appointment", "err", err)
	}
	a.Calendar = a.Active && id != ""
	return a, nil
}

// StopAbsence turns the automatic reply off, to the domain and to the outside; the rest stays as
// it is, for when it is offered again.
func (s *Store) StopAbsence(ctx context.Context) error {
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{
		"zimbraPrefOutOfOfficeReplyEnabled": "FALSE", "zimbraPrefOutOfOfficeExternalReplyEnabled": "FALSE"}}, nil)
}

// WriteAbsenceReminder sets the reminder at login, as Classic's « Ne plus me le rappeler » does.
func (s *Store) WriteAbsenceReminder(ctx context.Context, remind bool) error {
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{
		"zimbraPrefOutOfOfficeStatusAlertOnLogin": map[bool]string{true: "TRUE", false: "FALSE"}[remind]}}, nil)
}

func inLDAP(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(dateLDAP)
}

// over says whether an absence read from the server has ended at now: its end is written there
// as the very moment, the last second of its last day in the account's zone for whole days.
func over(a mail.Absence, now time.Time) bool {
	return !a.To.IsZero() && !a.To.After(now)
}

// WriteAbsence writes the automatic reply, then replaces the appointment as Classic does
// (ZmMailPrefsPage._postSaveVacation): the old one goes unless it is over, a new one comes when
// asked, its identifier kept for both clients.
func (s *Store) WriteAbsence(ctx context.Context, a mail.Absence) error {
	old, err := s.Absence(ctx)
	if err != nil {
		return err
	}
	b := func(v bool) string {
		if v {
			return "TRUE"
		}
		return "FALSE"
	}
	attrs := map[string]string{
		"zimbraPrefOutOfOfficeReplyEnabled": b(a.Active), "zimbraPrefOutOfOfficeReply": a.Message,
		"zimbraPrefOutOfOfficeFromDate": inLDAP(a.From), "zimbraPrefOutOfOfficeUntilDate": inLDAP(a.Ends()),
		"zimbraPrefOutOfOfficeExternalReply":         a.OutsideMessage,
		"zimbraPrefOutOfOfficeSuppressExternalReply": b(a.Outside == mail.OutsideNone),
		"zimbraPrefOutOfOfficeExternalReplyEnabled":  b(a.Outside == mail.OutsideAll || a.Outside == mail.OutsideUnknown),
		"zimbraPrefOutOfOfficeFreeBusyStatus":        map[bool]string{true: "BUSY", false: "OUTOFOFFICE"}[a.Busy],
	}
	if a.Outside == mail.OutsideUnknown {
		attrs["zimbraPrefExternalSendersType"] = "ALLNOTINAB"
	} else if a.Outside == mail.OutsideAll {
		attrs["zimbraPrefExternalSendersType"] = "ALL"
	}
	if err := s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": attrs}, nil); err != nil {
		return err
	}
	return s.replaceAbsenceAppointment(ctx, old, a)
}

func (s *Store) replaceAbsenceAppointment(ctx context.Context, old, a mail.Absence) error {
	id, err := s.absenceAppointment(ctx)
	if err != nil {
		return err
	}
	loc := s.Timezone(ctx)
	if id != "" && !over(old, time.Now()) {
		err := s.call(ctx, "ItemAction", map[string]any{"_jsns": nsMail, "action": map[string]any{"op": "trash", "id": id}}, nil)
		var f *Fault
		if err != nil && !(errors.As(err, &f) && f.Code == "mail.NO_SUCH_ITEM") {
			return err
		}
		if err := s.keepAbsenceAppointment(ctx, ""); err != nil {
			return err
		}
	}
	if !a.BlocksCalendar() {
		return nil
	}
	e := a.AbsenceEvent(i18n.From(ctx))
	var rep struct {
		Item string `json:"calItemId"`
		Appt string `json:"apptId"`
	}
	if err := s.call(ctx, "CreateAppointment", map[string]any{"_jsns": nsMail, "m": messageInvitation(&e, component(&e, loc))}, &rep); err != nil {
		return err
	}
	if item := cmp.Or(rep.Item, rep.Appt); item != "" {
		return s.keepAbsenceAppointment(ctx, item)
	}
	return nil
}

// absenceAppointment reads the appointment's identifier; "" when none, Classic's "-1" included.
func (s *Store) absenceAppointment(ctx context.Context) (string, error) {
	var rep struct {
		Meta []struct {
			Section string            `json:"section"`
			Attrs   map[string]string `json:"_attrs"`
		} `json:"meta"`
	}
	if err := s.call(ctx, "GetMailboxMetadata", map[string]any{"_jsns": nsMail, "meta": map[string]any{"section": sectionImplicit}}, &rep); err != nil {
		return "", err
	}
	for _, m := range rep.Meta {
		if v := strings.TrimSpace(m.Attrs[metaAbsenceAppt]); m.Section == sectionImplicit && v != "" && v != "-1" {
			return v, nil
		}
	}
	return "", nil
}

// keepAbsenceAppointment writes it, alone in the section (ModifyMailboxMetadata): Classic's other
// keys stay; "" writes Classic's "-1".
func (s *Store) keepAbsenceAppointment(ctx context.Context, id string) error {
	if id == "" {
		id = "-1"
	}
	return s.call(ctx, "ModifyMailboxMetadata", map[string]any{"_jsns": nsMail, "meta": map[string]any{
		"section": sectionImplicit, "_attrs": map[string]string{metaAbsenceAppt: id}}}, nil)
}
