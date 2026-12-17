// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/eas/wbxml"
)

func paris(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestTimeZoneInfo(t *testing.T) {
	type change struct{ month, weekday, week, hour int }
	cases := []struct {
		zone               string
		bias, extra        int
		standard, daylight change
	}{
		{"Europe/Paris", -60, -60, change{10, 0, 5, 3}, change{3, 0, 5, 2}},
		{"America/New_York", 300, -60, change{11, 0, 1, 2}, change{3, 0, 2, 2}},
		{"Australia/Sydney", -600, -60, change{4, 0, 1, 3}, change{10, 0, 1, 2}},
		{"Asia/Tokyo", -540, 0, change{}, change{}},
		{"UTC", 0, 0, change{}, change{}},
	}
	for _, c := range cases {
		t.Run(c.zone, func(t *testing.T) {
			loc, err := time.LoadLocation(c.zone)
			if err != nil {
				t.Fatal(err)
			}
			b, err := base64.StdEncoding.DecodeString(timeZoneInfo(loc, 2026))
			if err != nil {
				t.Fatal(err)
			}
			if len(b) != 172 {
				t.Fatalf("%d bytes", len(b))
			}
			le := binary.LittleEndian
			read := func(at int) change {
				return change{int(le.Uint16(b[at+2:])), int(le.Uint16(b[at+4:])), int(le.Uint16(b[at+6:])), int(le.Uint16(b[at+8:]))}
			}
			if got := int(int32(le.Uint32(b))); got != c.bias {
				t.Errorf("bias %d, want %d", got, c.bias)
			}
			if got := read(68); got != c.standard {
				t.Errorf("standard %+v, want %+v", got, c.standard)
			}
			if got := read(152); got != c.daylight {
				t.Errorf("daylight %+v, want %+v", got, c.daylight)
			}
			if got := int(int32(le.Uint32(b[168:]))); got != c.extra {
				t.Errorf("extra bias %d, want %d", got, c.extra)
			}
		})
	}
}

func TestRecurrenceData(t *testing.T) {
	loc := paris(t)
	monday := time.Date(2026, 11, 16, 9, 0, 0, 0, loc)
	cases := []struct {
		name string
		rule Recurrence
		want map[string]string
	}{
		{"daily", Recurrence{Frequency: "DAI", Interval: 2}, map[string]string{"Recurrence_Type": "0", "Recurrence_Interval": "2"}},
		{"every weekday", Recurrence{Frequency: "DAI", Days: []string{"MO", "TU", "WE", "TH", "FR"}}, map[string]string{"Recurrence_Type": "1", "Recurrence_DayOfWeek": "62"}},
		{"weekly from the start", Recurrence{Frequency: "WEE", Count: 6}, map[string]string{"Recurrence_Type": "1", "Recurrence_DayOfWeek": "2", "Recurrence_Occurrences": "6"}},
		{"weekly", Recurrence{Frequency: "WEE", Days: []string{"MO", "TH"}, Until: time.Date(2028, 10, 31, 22, 59, 59, 0, time.UTC)},
			map[string]string{"Recurrence_Type": "1", "Recurrence_DayOfWeek": "18", "Recurrence_Until": "20281031T225959Z"}},
		{"monthly", Recurrence{Frequency: "MON"}, map[string]string{"Recurrence_Type": "2", "Recurrence_DayOfMonth": "16"}},
		{"last Friday", Recurrence{Frequency: "MON", Days: []string{"FR"}, Nth: -1}, map[string]string{"Recurrence_Type": "3", "Recurrence_DayOfWeek": "32", "Recurrence_WeekOfMonth": "5"}},
		{"yearly", Recurrence{Frequency: "YEA"}, map[string]string{"Recurrence_Type": "5", "Recurrence_DayOfMonth": "16", "Recurrence_MonthOfYear": "11"}},
		{"second Monday of March", Recurrence{Frequency: "YEA", Days: []string{"MO"}, Nth: 2, Month: 3},
			map[string]string{"Recurrence_Type": "6", "Recurrence_DayOfWeek": "2", "Recurrence_WeekOfMonth": "2", "Recurrence_MonthOfYear": "3"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rule := c.rule
			if _, ok := c.want["Recurrence_Interval"]; !ok {
				c.want["Recurrence_Interval"] = "1"
			}
			n := recurrenceData(&Appointment{Start: monday, Zone: loc, Recurrence: &rule})
			for k, v := range c.want {
				if got := text(n, k); got != v {
					t.Errorf("%s: %q, want %q", k, got, v)
				}
			}
			if len(n.Children) != len(c.want) {
				t.Errorf("%d fields, want %d", len(n.Children), len(c.want))
			}
		})
	}
}

// Shapes taken from a real GetAppointment, with names changed.
const seriesJSON = `{"d":1793955546000,"id":"766","l":"764","uid":"series-uid","inv":[
 {"comp":[{"alarm":[{"action":"DISPLAY","desc":[{}],"trigger":[{"rel":[{"m":10,"neg":true,"related":"START"}]}]}],"class":"PUB","d":1793955546000,
   "desc":[{"_content":"Series notes"}],"e":[{"d":"20261116T100000","tz":"Europe/Brussels","u":1794819600000}],"fb":"B","fba":"B","isOrg":true,"loc":"Room","method":"PUBLISH","name":"Series",
   "recur":[{"add":[{"rule":[{"byday":[{"wkday":[{"day":"MO"}]}],"count":[{"num":6}],"freq":"WEE","interval":[{"ival":1}]}]}]}],
   "s":[{"d":"20261116T090000","tz":"Europe/Brussels","u":1794816000000}],"status":"CONF"}],"id":765},
 {"comp":[{"class":"PUB","d":1793955546000,"e":[{"d":"20261123T090000Z","u":1795424400000}],"ex":true,"exceptId":[{"d":"20261123T080000Z"}],"fb":"B","fba":"B","isOrg":true,"loc":"Room",
   "method":"CANCEL","name":"Cancelled: Series","ridZ":"20261123T080000Z","s":[{"d":"20261123T080000Z","u":1795420800000}],"status":"CANC"}],"id":769,"recurId":"20261123T080000Z"},
 {"comp":[{"class":"PUB","d":1793955546000,"e":[{"d":"20261130T120000","tz":"Europe/Brussels","u":1795333200000}],"ex":true,"exceptId":[{"d":"20261130T080000Z"}],"fb":"B","fba":"B","isOrg":true,"loc":"Room",
   "name":"Moved","ridZ":"20261130T080000Z","s":[{"d":"20261130T110000","tz":"Europe/Brussels","u":1795329600000}],"status":"CONF"}],"id":770,"recurId":"20261130T080000Z"}]}`

const allDayJSON = `{"d":1793955546000,"id":"768","uid":"day-uid","inv":[{"comp":[{"allDay":true,"class":"PUB","d":1793955546000,"e":[{"d":"20261121"}],
 "fb":"F","fba":"F","isOrg":true,"name":"Day off","s":[{"d":"20261120"}],"status":"CONF"}],"id":767}]}`

const invitationJSON = `{"d":1793870407000,"id":"309","uid":"invite-uid","inv":[{"comp":[{"at":[{"a":"camille@example.org","d":"Camille","ptst":"AC","role":"REQ"},{"a":"salle@example.org","cutype":"RES","ptst":"NE"}],
 "class":"PRI","d":1793870397000,"desc":[{"_content":"Summary by the server\r\n*~*~*~*~*~*~*~*~*~*\r\nWhat the organiser wrote"}],"e":[{"d":"20261105T100000","tz":"Europe/Paris","u":1793869200000}],
 "fb":"B","fba":"T","method":"REQUEST","name":"Invitation","or":{"a":"claire@example.org","d":"Claire Martin"},"s":[{"d":"20261105T090000","tz":"Europe/Paris","u":1793865600000}],"status":"CONF"}],"id":308}]}`

func parseAppointment(t *testing.T, doc string) *Appointment {
	t.Helper()
	var x apptZ
	if err := json.Unmarshal([]byte(doc), &x); err != nil {
		t.Fatal(err)
	}
	a, err := x.appointment(func() *time.Location { return paris(t) })
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestSeriesFromZimbra(t *testing.T) {
	a := parseAppointment(t, seriesJSON)
	if a.Zone.String() != "Europe/Brussels" || easTime(a.Start) != "20261116T080000Z" || easTime(a.End) != "20261116T090000Z" {
		t.Fatalf("times: %s %s %s", a.Zone, a.Start, a.End)
	}
	if a.Subject != "Series" || a.Location != "Room" || a.Notes != "Series notes" || a.Reminder != 10 || !a.Own {
		t.Fatalf("fields: %+v", a)
	}
	if r := a.Recurrence; r == nil || r.Frequency != "WEE" || r.Count != 6 || len(r.Days) != 1 || r.Days[0] != "MO" {
		t.Fatalf("rule: %+v", a.Recurrence)
	}
	if len(a.Exceptions) != 2 {
		t.Fatalf("exceptions: %+v", a.Exceptions)
	}
	if x := a.Exceptions[0]; !x.Deleted || easTime(x.Original) != "20261123T080000Z" {
		t.Errorf("deleted occurrence: %+v", x)
	}
	if x := a.Exceptions[1]; x.Deleted || x.Override == nil || x.Override.Subject != "Moved" || easTime(x.Original) != "20261130T080000Z" {
		t.Errorf("moved occurrence: %+v", x)
	}
	n := wbxml.E(wbxml.PageAirSync, "ApplicationData", appointmentData(a, newIdentity("camille@example.org"), Options{})...)
	if got := text(n, "MeetingStatus"); got != "0" {
		t.Errorf("own event, no attendee: MeetingStatus %s", got)
	}
	if x := n.Find("Exceptions").FindAll("Exception"); len(x) != 2 || text(x[0], "Deleted") != "1" || text(x[1], "Subject") != "Moved" {
		t.Errorf("exceptions: %+v", x)
	}
}

func TestAllDayFromZimbra(t *testing.T) {
	a := parseAppointment(t, allDayJSON)
	loc := paris(t)
	if !a.AllDay || !a.Start.Equal(time.Date(2026, 11, 20, 0, 0, 0, 0, loc)) || !a.End.Equal(time.Date(2026, 11, 22, 0, 0, 0, 0, loc)) {
		t.Fatalf("all day: %s %s", a.Start, a.End)
	}
	if a.Reminder != -1 || a.Busy != "F" {
		t.Fatalf("fields: %+v", a)
	}
}

func TestInvitationFromZimbra(t *testing.T) {
	a := parseAppointment(t, invitationJSON)
	if a.Own || a.OrganizerEmail != "claire@example.org" || a.OrganizerName != "Claire Martin" || a.Notes != "What the organiser wrote" {
		t.Fatalf("fields: %+v", a)
	}
	n := wbxml.E(wbxml.PageAirSync, "ApplicationData", appointmentData(a, newIdentity("Camille@example.org"), Options{})...)
	for k, v := range map[string]string{"MeetingStatus": "3", "ResponseType": "3", "BusyStatus": "1", "Sensitivity": "2"} {
		if got := text(n, k); got != v {
			t.Errorf("%s: %q, want %q", k, got, v)
		}
	}
	people := n.Find("Attendees").FindAll("Attendee")
	if len(people) != 2 || text(people[1], "AttendeeType") != "3" || text(people[1], "Name") != "salle@example.org" || text(people[1], "AttendeeStatus") != "5" {
		t.Fatalf("attendees: %+v", people)
	}
}

func sampleAppointment(subject string, t *testing.T) *Appointment {
	loc := paris(t)
	start := time.Date(2026, 11, 16, 9, 0, 0, 0, loc)
	return &Appointment{UID: "uid-" + subject, Stamp: start, Subject: subject, Location: "Room", Notes: "Notes", Start: start, End: start.Add(time.Hour),
		Zone: loc, Own: true, Busy: "B", Class: "PUB", Reminder: 15}
}

func TestCalendarSync(t *testing.T) {
	a, src, _ := bench(t)
	id := src.AddAppointment(sampleAppointment("Standup", t))
	r := a.folderSync()
	var kinds []string
	for _, add := range r.FindAll("Add") {
		if text(add, "ServerId") == "10" {
			kinds = append(kinds, text(add, "Type"), text(add, "ParentId"))
		}
	}
	if strings.Join(kinds, " ") != "8 0" {
		t.Fatalf("calendar in FolderSync: %v", kinds)
	}
	s := a.sync("10")
	equal(t, "class", text(s, "Class"), "Calendar")
	s = a.sync("10")
	adds := s.FindAll("Add")
	if len(adds) != 1 || text(adds[0], "ServerId") != id {
		t.Fatalf("adds: %+v", allIDs(s, "Add"))
	}
	for k, v := range map[string]string{"Subject": "Standup", "StartTime": "20261116T080000Z", "EndTime": "20261116T090000Z", "Location": "Room", "UID": "uid-Standup",
		"Reminder": "15", "BusyStatus": "2", "MeetingStatus": "0", "AllDayEvent": "0", "Sensitivity": "0", "Data": "Notes"} {
		equal(t, k, text(adds[0], k), v)
	}
	if r := a.sync("10"); r != nil {
		t.Fatalf("nothing changed, yet: %+v", r)
	}
	src.ReplaceAppointment(id, sampleAppointment("Standup moved", t))
	s = a.sync("10")
	if ch := s.FindAll("Change"); len(ch) != 1 || text(ch[0], "Subject") != "Standup moved" {
		t.Fatalf("change: %+v", allIDs(s, "Change"))
	}
	src.ReplaceAppointment(id, sampleAppointment("Standup moved", t))
	if r := a.sync("10"); r != nil {
		t.Fatalf("same content, yet: %+v", r)
	}
	src.DeleteOnServer(id)
	s = a.sync("10")
	if d := allIDs(s, "Delete"); len(d) != 1 || d[0] != id {
		t.Fatalf("delete: %v", d)
	}
}

func TestCalendarEstimateAndPing(t *testing.T) {
	a, src, _ := bench(t)
	src.AddAppointment(sampleAppointment("One", t))
	a.folderSync()
	a.sync("10")
	p := wbxml.PageGetItemEstimate
	est := a.command("GetItemEstimate", wbxml.E(p, "GetItemEstimate", wbxml.E(p, "Collections", wbxml.E(p, "Collection",
		e(wbxml.PageAirSync, "SyncKey", a.keys["10"]), e(p, "CollectionId", "10")))))
	equal(t, "estimate", text(est, "Estimate"), "1")
	equal(t, "class", text(est, "Class"), "Calendar")
	a.sync("10")
	src.AddAppointment(sampleAppointment("Two", t))
	q := wbxml.PagePing
	r := a.command("Ping", wbxml.E(q, "Ping", e(q, "HeartbeatInterval", "1"), wbxml.E(q, "Folders",
		wbxml.E(q, "Folder", e(q, "Id", "10"), e(q, "Class", "Calendar")))))
	equal(t, "ping", text(r, "Status"), "2")
}
