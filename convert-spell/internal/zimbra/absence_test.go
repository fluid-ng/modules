// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"slices"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

func absenceServer(t *testing.T, prefs map[string]any, appt string) (*Store, *falseZimbra) {
	t.Helper()
	meta := map[string]any{"meta": []any{map[string]any{"section": sectionImplicit, "_attrs": map[string]any{"zimbraPrefFoldersExpanded": "2:true"}}}}
	if appt != "" {
		meta = map[string]any{"meta": []any{map[string]any{"section": sectionImplicit, "_attrs": map[string]any{metaAbsenceAppt: appt}}}}
	}
	return mount(t, map[string]func(map[string]any) any{
		"GetPrefs":              fixed(map[string]any{"_attrs": map[string]any{}}), // the account's time zone
		"ModifyPrefs":           fixed(map[string]any{}),
		"GetMailboxMetadata":    fixed(meta),
		"ModifyMailboxMetadata": fixed(map[string]any{}),
		"ItemAction":            fixed(map[string]any{}),
		"CreateAppointment":     fixed(map[string]any{"calItemId": "900", "invId": "900-899"}),
		"GetInfo": fixed(map[string]any{"attrs": map[string]any{"_attrs": map[string]any{"zimbraFeatureOutOfOfficeReplyEnabled": "TRUE"}},
			"prefs": map[string]any{"_attrs": prefs}}),
	})
}

// Classic's four choices for the outside, the free/busy status, and the calendar checked when an
// appointment is known and the reply is on.
func TestAbsenceRead(t *testing.T) {
	base := map[string]any{"zimbraPrefOutOfOfficeReplyEnabled": "TRUE", "zimbraPrefOutOfOfficeReply": "Absent",
		"zimbraPrefOutOfOfficeFromDate": "20261222000000Z", "zimbraPrefOutOfOfficeExternalReply": "Away"}
	with := func(kv ...string) map[string]any {
		m := map[string]any{}
		for k, v := range base {
			m[k] = v
		}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	for _, c := range []struct {
		prefs    map[string]any
		appt     string
		outside  string
		calendar bool
		busy     bool
	}{
		{with(), "", mail.OutsideSame, false, false},
		{with("zimbraPrefOutOfOfficeExternalReplyEnabled", "TRUE", "zimbraPrefExternalSendersType", "ALL"), "-1", mail.OutsideAll, false, false},
		{with("zimbraPrefOutOfOfficeExternalReplyEnabled", "TRUE", "zimbraPrefExternalSendersType", "ALLNOTINAB"), "512", mail.OutsideUnknown, true, false},
		{with("zimbraPrefOutOfOfficeSuppressExternalReply", "TRUE", "zimbraPrefOutOfOfficeExternalReplyEnabled", "TRUE", "zimbraPrefOutOfOfficeFreeBusyStatus", "BUSY"), "512", mail.OutsideNone, true, true},
		{with("zimbraPrefOutOfOfficeReplyEnabled", "FALSE"), "512", mail.OutsideSame, false, false},
	} {
		s, _ := absenceServer(t, c.prefs, c.appt)
		a, err := s.Absence(ctxSession)
		if err != nil || a.Message != "Absent" || a.OutsideMessage != "Away" || a.From.Year() != 2026 || a.Outside != c.outside || a.Calendar != c.calendar || a.Busy != c.busy {
			t.Errorf("%v %s : %+v %v", c.prefs, c.appt, a, err)
		}
	}
}

// An absence read from the server ends at the moment written there: the last second of its last
// day in the account's zone for whole days (the 30th in New York ends at 04:59:59 UTC on the 31st),
// the very hour otherwise.
func TestAbsenceOver(t *testing.T) {
	at := func(s string) time.Time { v, _ := time.Parse(dateLDAP, s); return v }
	for _, c := range []struct {
		to, now string
		want    bool
	}{
		{"20261231045959Z", "20261231120000Z", true},
		{"20261231045959Z", "20261231045000Z", false},
		{"20261231225959Z", "20261231220000Z", false},
		{"20261231225959Z", "20261231233000Z", true},
		{"", "20261231233000Z", false},
		{"20261231120000Z", "20261231115900Z", false},
		{"20261231120000Z", "20261231120000Z", true},
	} {
		if got := over(mail.Absence{To: at(c.to)}, at(c.now)); got != c.want {
			t.Errorf("fin %s à %s : %v, attendu %v", c.to, c.now, got, c.want)
		}
	}
}

// Writing: the outside's preferences, the last day to its last second; an appointment not over
// goes to the trash and a new one is created, its identifier kept alone in the section. The days
// are those of the account's zone, which the server gives here.
func TestAbsenceWrite(t *testing.T) {
	future := time.Now().AddDate(0, 0, 10).UTC().Format(dateLDAP)
	s, f := absenceServer(t, map[string]any{"zimbraPrefOutOfOfficeReplyEnabled": "TRUE", "zimbraPrefOutOfOfficeUntilDate": future}, "512")
	f.responses["GetPrefs"] = fixed(map[string]any{"_attrs": map[string]any{"zimbraPrefTimeZoneId": "Europe/Paris"}})
	loc, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	a := mail.Absence{Active: true, Message: "En congés", From: time.Date(2026, 12, 22, 0, 0, 0, 0, loc), To: time.Date(2026, 12, 31, 0, 0, 0, 0, loc),
		Outside: mail.OutsideUnknown, OutsideMessage: "Absent", Calendar: true, Busy: true}
	if err := s.WriteAbsence(ctxSession, a); err != nil {
		t.Fatal(err)
	}
	p := f.last("ModifyPrefs").Body["_attrs"].(map[string]any)
	for k, want := range map[string]string{"zimbraPrefOutOfOfficeUntilDate": "20261231225959Z", "zimbraPrefOutOfOfficeExternalReplyEnabled": "TRUE",
		"zimbraPrefExternalSendersType": "ALLNOTINAB", "zimbraPrefOutOfOfficeSuppressExternalReply": "FALSE", "zimbraPrefOutOfOfficeExternalReply": "Absent",
		"zimbraPrefOutOfOfficeFreeBusyStatus": "BUSY"} {
		if p[k] != want {
			t.Errorf("%s : %v, attendu %s", k, p[k], want)
		}
	}
	if action := f.last("ItemAction").Body["action"].(map[string]any); action["op"] != "trash" || action["id"] != "512" {
		t.Errorf("ancien rendez-vous : %v", action)
	}
	comp := f.last("CreateAppointment").Body["m"].(map[string]any)["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
	if comp["name"] != i18n.Choose("fr").T(mail.AbsenceTitle) || comp["fb"] != "B" || comp["allDay"] != true ||
		comp["s"].(map[string]any)["d"] != "20261222" || comp["e"].(map[string]any)["d"] != "20261231" {
		t.Errorf("rendez-vous : %v", comp)
	}
	if meta := f.last("ModifyMailboxMetadata").Body["meta"].(map[string]any); meta["section"] != sectionImplicit ||
		len(meta["_attrs"].(map[string]any)) != 1 || meta["_attrs"].(map[string]any)[metaAbsenceAppt] != "900" {
		t.Errorf("métadonnées : %v", meta)
	}

	// The account's zone, not the front server's: midnight at UTC+14 is the day before in every
	// other zone, and midnight at UTC-11 the day after at UTC+13 and +14. One of the two tells them
	// apart, whatever the server's zone (TZ).
	for _, zone := range []string{"Pacific/Kiritimati", "Pacific/Pago_Pago"} {
		s, f = absenceServer(t, map[string]any{"zimbraPrefOutOfOfficeUntilDate": future}, "")
		f.responses["GetPrefs"] = fixed(map[string]any{"_attrs": map[string]any{"zimbraPrefTimeZoneId": zone}})
		at, err := time.LoadLocation(zone)
		if err != nil {
			t.Fatal(err)
		}
		b := a
		b.From, b.To = time.Date(2026, 12, 22, 0, 0, 0, 0, at), time.Date(2026, 12, 31, 0, 0, 0, 0, at)
		if err := s.WriteAbsence(ctxSession, b); err != nil {
			t.Fatal(err)
		}
		comp = f.last("CreateAppointment").Body["m"].(map[string]any)["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
		if comp["s"].(map[string]any)["d"] != "20261222" || comp["e"].(map[string]any)["d"] != "20261231" {
			t.Errorf("zone du compte %s, zone du serveur %v : %v", zone, time.Local, comp)
		}
	}

	// The account's zone unread: the form reads its days in the zone of the front's server
	// (Store.Timezone), and the appointment takes the same days, whatever that zone (TZ).
	s, f = absenceServer(t, map[string]any{"zimbraPrefOutOfOfficeUntilDate": future}, "")
	b := a
	b.From, b.To = time.Date(2026, 12, 22, 0, 0, 0, 0, s.Timezone(ctxSession)), time.Date(2026, 12, 31, 0, 0, 0, 0, s.Timezone(ctxSession))
	if err := s.WriteAbsence(ctxSession, b); err != nil {
		t.Fatal(err)
	}
	comp = f.last("CreateAppointment").Body["m"].(map[string]any)["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
	if comp["s"].(map[string]any)["d"] != "20261222" || comp["e"].(map[string]any)["d"] != "20261231" {
		t.Errorf("zone du serveur %v : %v", time.Local, comp)
	}

	// An absence over keeps its appointment; without the calendar, none is made; outside nothing.
	past := time.Now().AddDate(0, 0, -3).UTC().Format(dateLDAP)
	s, f = absenceServer(t, map[string]any{"zimbraPrefOutOfOfficeUntilDate": past}, "512")
	a.Calendar, a.Outside, a.Busy = false, mail.OutsideNone, false
	if err := s.WriteAbsence(ctxSession, a); err != nil {
		t.Fatal(err)
	}
	if n := f.names(); slices.Contains(n, "ItemAction") || slices.Contains(n, "CreateAppointment") || slices.Contains(n, "ModifyMailboxMetadata") {
		t.Errorf("appels : %v", n)
	}
	if p := f.last("ModifyPrefs").Body["_attrs"].(map[string]any); p["zimbraPrefOutOfOfficeSuppressExternalReply"] != "TRUE" ||
		p["zimbraPrefOutOfOfficeExternalReplyEnabled"] != "FALSE" || p["zimbraPrefOutOfOfficeFreeBusyStatus"] != "OUTOFOFFICE" {
		t.Errorf("rien à l'extérieur : %v", p)
	}
}

// Whether the class of service offers the reply, read with it; its stop writes the two switches.
func TestAbsenceOfferedAndStop(t *testing.T) {
	s, f := absenceServer(t, map[string]any{"zimbraPrefOutOfOfficeReplyEnabled": "TRUE"}, "")
	if a, err := s.Absence(ctxSession); err != nil || !a.Offered || !a.Active {
		t.Errorf("offerte : %+v %v", a, err)
	}
	if b := f.last("GetInfo").Body; b["sections"] != "attrs,prefs" {
		t.Errorf("GetInfo : %v", b)
	}
	for _, feature := range []any{"FALSE", nil} {
		attrs := map[string]any{}
		if feature != nil {
			attrs["zimbraFeatureOutOfOfficeReplyEnabled"] = feature
		}
		f.responses["GetInfo"] = fixed(map[string]any{"attrs": map[string]any{"_attrs": attrs}, "prefs": map[string]any{"_attrs": map[string]any{"zimbraPrefOutOfOfficeReplyEnabled": "TRUE"}}})
		if a, _ := s.Absence(ctxSession); a.Offered || !a.Active {
			t.Errorf("%v : %+v", feature, a)
		}
	}
	if err := s.StopAbsence(ctxSession); err != nil {
		t.Fatal(err)
	}
	if p := f.last("ModifyPrefs").Body["_attrs"].(map[string]any); p["zimbraPrefOutOfOfficeReplyEnabled"] != "FALSE" ||
		p["zimbraPrefOutOfOfficeExternalReplyEnabled"] != "FALSE" || len(p) != 2 {
		t.Errorf("arrêt : %v", p)
	}
}

// Hours, as Classic reads them: whole days start at midnight and stop at 23:59:59 in the account's
// zone, anything else is hours; written as given, the appointment then timed.
func TestAbsenceHours(t *testing.T) {
	for until, hours := range map[string]bool{"20261231225959Z": false, "20261231110000Z": true, "20261231220000Z": true} {
		s, f := absenceServer(t, map[string]any{"zimbraPrefOutOfOfficeReplyEnabled": "TRUE", "zimbraPrefOutOfOfficeFromDate": "20261221230000Z",
			"zimbraPrefOutOfOfficeUntilDate": until}, "")
		f.responses["GetPrefs"] = fixed(map[string]any{"_attrs": map[string]any{"zimbraPrefTimeZoneId": "Europe/Paris"}})
		if a, err := s.Absence(ctxSession); err != nil || a.Hours != hours {
			t.Errorf("%s : %+v %v", until, a, err)
		}
	}
	s, f := absenceServer(t, map[string]any{"zimbraPrefOutOfOfficeFromDate": "20261221230000Z", "zimbraPrefOutOfOfficeUntilDate": "20261222140000Z"}, "")
	f.responses["GetPrefs"] = fixed(map[string]any{"_attrs": map[string]any{"zimbraPrefTimeZoneId": "Europe/Paris"}})
	if a, _ := s.Absence(ctxSession); !a.Hours {
		t.Errorf("début à minuit, fin à 15:00 : %+v", a)
	}
	paris := time.FixedZone("Paris", 3600)
	a := mail.Absence{Active: true, Message: "Réunion", From: time.Date(2026, 12, 22, 14, 30, 0, 0, paris), To: time.Date(2026, 12, 22, 17, 0, 0, 0, paris),
		Hours: true, Calendar: true}
	if err := s.WriteAbsence(ctxSession, a); err != nil {
		t.Fatal(err)
	}
	if p := f.last("ModifyPrefs").Body["_attrs"].(map[string]any); p["zimbraPrefOutOfOfficeFromDate"] != "20261222133000Z" || p["zimbraPrefOutOfOfficeUntilDate"] != "20261222160000Z" {
		t.Errorf("heures écrites : %v", p)
	}
	comp := f.last("CreateAppointment").Body["m"].(map[string]any)["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
	if comp["allDay"] == true || comp["s"].(map[string]any)["d"] == "20261222" {
		t.Errorf("rendez-vous à l'heure : %v", comp)
	}
}

// The reminder at login: on unless set to FALSE, written alone.
func TestAbsenceReminder(t *testing.T) {
	s, f := absenceServer(t, map[string]any{}, "")
	if a, _ := s.Absence(ctxSession); !a.Remind {
		t.Errorf("par défaut : %+v", a)
	}
	f.responses["GetInfo"] = fixed(map[string]any{"prefs": map[string]any{"_attrs": map[string]any{"zimbraPrefOutOfOfficeStatusAlertOnLogin": "FALSE"}}})
	if a, _ := s.Absence(ctxSession); a.Remind {
		t.Errorf("FALSE : %+v", a)
	}
	for remind, want := range map[bool]string{true: "TRUE", false: "FALSE"} {
		if err := s.WriteAbsenceReminder(ctxSession, remind); err != nil {
			t.Fatal(err)
		}
		if p := f.last("ModifyPrefs").Body["_attrs"].(map[string]any); p["zimbraPrefOutOfOfficeStatusAlertOnLogin"] != want || len(p) != 1 {
			t.Errorf("%v : %v", remind, p)
		}
	}
}
