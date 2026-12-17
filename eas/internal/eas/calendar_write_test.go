// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/eas/wbxml"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func writes(cmds ...wbxml.Node) *wbxml.Element {
	return wbxml.E(wbxml.PageAirSync, "Commands", cmds...)
}

func eventData(extra ...wbxml.Node) *wbxml.Element {
	c := wbxml.PageCalendar
	n := []wbxml.Node{e(c, "TimeZone", ""), e(c, "AllDayEvent", "0"), e(c, "StartTime", "20261116T080000Z"), e(c, "EndTime", "20261116T090000Z"),
		e(c, "Subject", "From the phone"), e(c, "UID", "phone-uid"), e(c, "BusyStatus", "2"), e(c, "Sensitivity", "0"), e(c, "MeetingStatus", "0")}
	return wbxml.E(wbxml.PageAirSync, "ApplicationData", append(n, extra...)...)
}

func ready(t *testing.T) (*phone, *Memory, string) {
	t.Helper()
	a, src, _ := bench(t)
	id := src.AddAppointment(sampleAppointment("Standup", t))
	a.folderSync()
	a.sync("10")
	a.sync("10")
	return a, src, id
}

func TestCalendarAdd(t *testing.T) {
	a, src, _ := ready(t)
	p, b := wbxml.PageAirSync, wbxml.PageAirSyncBase
	s := a.sync("10", writes(wbxml.E(p, "Add", e(p, "ClientId", "c1"), eventData(e(wbxml.PageCalendar, "Location", "Room"), e(wbxml.PageCalendar, "Reminder", "10"),
		wbxml.E(b, "Body", e(b, "Type", "1"), e(b, "Data", "Written on the phone"))))))
	add := s.Find("Responses").Find("Add")
	equal(t, "status", text(add, "Status"), "1")
	equal(t, "client", text(add, "ClientId"), "c1")
	id := text(add, "ServerId")
	got, err := src.Appointment(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Subject != "From the phone" || got.Location != "Room" || got.Notes != "Written on the phone" || got.Reminder != 10 || got.UID != "phone-uid" || !got.Own {
		t.Fatalf("stored: %+v", got)
	}
	if easTime(got.Start) != "20261116T080000Z" || easTime(got.End) != "20261116T090000Z" {
		t.Fatalf("times: %s %s", got.Start, got.End)
	}
	if r := a.sync("10"); r != nil {
		t.Fatalf("the device's own item came back: %+v", r)
	}
}

func TestCalendarChange(t *testing.T) {
	a, src, id := ready(t)
	p := wbxml.PageAirSync
	s := a.sync("10", writes(wbxml.E(p, "Change", e(p, "ServerId", id), eventData())))
	equal(t, "status", text(s.Find("Responses").Find("Change"), "Status"), "1")
	got, _ := src.Appointment(context.Background(), id)
	if got.Subject != "From the phone" {
		t.Fatalf("stored: %+v", got)
	}
	if got.Location != "Room" || got.Notes != "Notes" {
		t.Fatalf("a field left out must stay: %+v", got)
	}
	if got.Reminder != -1 {
		t.Fatalf("no Reminder means none: %d", got.Reminder)
	}
	if r := a.sync("10"); r != nil {
		t.Fatalf("the device's own change came back: %+v", r)
	}
}

func TestCalendarDeleteGoesToTheServer(t *testing.T) {
	a, src, id := ready(t)
	p := wbxml.PageAirSync
	s := a.sync("10", writes(wbxml.E(p, "Delete", e(p, "ServerId", id))))
	equal(t, "status", text(s.Find("Responses").Find("Delete"), "Status"), "1")
	if _, err := src.Appointment(context.Background(), id); err == nil {
		t.Fatal("still there")
	}
	if r := a.sync("10"); r != nil {
		t.Fatalf("delta: %+v", r)
	}
}

func TestCalendarRefusalRestoresTheDevice(t *testing.T) {
	a, src, id := ready(t)
	src.RefuseCalendar = true
	p := wbxml.PageAirSync
	s := a.sync("10", writes(wbxml.E(p, "Change", e(p, "ServerId", id), eventData())))
	equal(t, "status", text(s.Find("Responses").Find("Change"), "Status"), "6")
	if s.Find("MoreAvailable") == nil {
		t.Fatal("the server's version must follow")
	}
	s = a.sync("10")
	ch := s.Find("Commands").FindAll("Change")
	if len(ch) != 1 || text(ch[0], "Subject") != "Standup" {
		t.Fatalf("restored: %+v", ch)
	}
}

func TestRecurrenceRoundTrip(t *testing.T) {
	loc := paris(t)
	start := time.Date(2026, 11, 16, 9, 0, 0, 0, loc)
	for name, r := range map[string]Recurrence{
		"weekly":  {Frequency: "WEE", Interval: 2, Days: []string{"MO", "TH"}, Count: 6},
		"monthly": {Frequency: "MON", Interval: 1, MonthDay: 16, Until: time.Date(2027, 11, 16, 8, 0, 0, 0, time.UTC)},
		"nth":     {Frequency: "MON", Interval: 1, Days: []string{"FR"}, Nth: -1},
		"yearly":  {Frequency: "YEA", Interval: 1, MonthDay: 16, Month: 11},
		"yearNth": {Frequency: "YEA", Interval: 1, Days: []string{"MO"}, Nth: 2, Month: 3},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := recurrenceFrom(recurrenceData(&Appointment{Start: start, Zone: loc, Recurrence: &r}), start)
			if err != nil {
				t.Fatal(err)
			}
			if got.Frequency != r.Frequency || got.Interval != r.Interval || got.Nth != r.Nth || got.Month != r.Month || got.MonthDay != r.MonthDay || got.Count != r.Count ||
				!got.Until.Equal(r.Until) || strings.Join(got.Days, ",") != strings.Join(r.Days, ",") {
				t.Fatalf("got %+v, want %+v", got, r)
			}
		})
	}
}

func TestAllDayFromDevice(t *testing.T) {
	c, loc := wbxml.PageCalendar, paris(t)
	for _, start := range []string{"20261108T230000Z", "20261109T000000Z"} {
		d := eventData()
		d.Children = nil
		for _, n := range []wbxml.Node{e(c, "AllDayEvent", "1"), e(c, "StartTime", start), e(c, "EndTime", strings.Replace(strings.Replace(start, "08T", "09T", 1), "09T00", "10T00", 1)), e(c, "Subject", "Off")} {
			d.Children = append(d.Children, n)
		}
		a, err := appointmentFrom(d, nil, loc, "camille@example.org")
		if err != nil {
			t.Fatal(err)
		}
		if !a.Start.Equal(time.Date(2026, 11, 9, 0, 0, 0, 0, loc)) || !a.End.Equal(time.Date(2026, 11, 10, 0, 0, 0, 0, loc)) {
			t.Errorf("%s: %s %s", start, a.Start, a.End)
		}
	}
}

func TestExceptionsFromDevice(t *testing.T) {
	c, loc := wbxml.PageCalendar, paris(t)
	d := eventData(wbxml.E(c, "Recurrence", e(c, "Recurrence_Type", "1"), e(c, "Recurrence_DayOfWeek", "2"), e(c, "Recurrence_Interval", "1")),
		wbxml.E(c, "Exceptions",
			wbxml.E(c, "Exception", e(c, "ExceptionStartTime", "20261123T060000Z"), e(c, "Deleted", "1")),
			wbxml.E(c, "Exception", e(c, "ExceptionStartTime", "20261130T080000Z"), e(c, "Subject", "Moved"),
				e(c, "StartTime", "20261130T100000Z"), e(c, "EndTime", "20261130T110000Z"))))
	a, err := appointmentFrom(d, nil, loc, "camille@example.org")
	if err != nil {
		t.Fatal(err)
	}
	if a.Subject != "From the phone" {
		t.Fatalf("an exception's subject took over the series: %q", a.Subject)
	}
	if len(a.Exceptions) != 2 {
		t.Fatalf("exceptions: %+v", a.Exceptions)
	}
	if x := a.Exceptions[0]; !x.Deleted || easTime(x.Original) != "20261123T080000Z" {
		t.Errorf("the hour of an occurrence comes from the series: %+v", x)
	}
	if x := a.Exceptions[1]; x.Override == nil || x.Override.Subject != "Moved" || easTime(x.Override.Start) != "20261130T100000Z" || x.Override.Recurrence != nil {
		t.Errorf("override: %+v", x)
	}
}

func TestMeetingResponse(t *testing.T) {
	a, src, _ := bench(t)
	inv := sampleAppointment("Invitation", t)
	inv.Own, inv.OrganizerEmail, inv.Rsvp = false, "claire@example.org", true
	inv.Attendees = []Attendee{{Email: "camille@example.org", Status: "NE"}}
	id := src.AddAppointment(inv)
	a.folderSync()
	a.sync("10")
	s := a.sync("10")
	equal(t, "requested", text(s, "ResponseRequested"), "1")
	p := wbxml.PageMeetingResponse
	r := a.command("MeetingResponse", wbxml.E(p, "MeetingResponse", wbxml.E(p, "Request",
		e(p, "UserResponse", "1"), e(p, "CollectionId", "10"), e(p, "RequestId", id))))
	equal(t, "status", text(r, "Status"), "1")
	equal(t, "calendar", text(r, "CalendarId"), id)
	if len(src.Responses) != 1 || src.Responses[0] != "ACCEPT" {
		t.Fatalf("responses: %v", src.Responses)
	}
	r = a.command("MeetingResponse", wbxml.E(p, "MeetingResponse", wbxml.E(p, "Request",
		e(p, "UserResponse", "9"), e(p, "CollectionId", "10"), e(p, "RequestId", id))))
	equal(t, "bad answer", text(r, "Status"), "2")
}

func TestEmptyPingDropsAFolderThatLeft(t *testing.T) {
	a, src, _ := bench(t)
	a.folderSync()
	id, err := src.CreateFolder(context.Background(), "Passing", "0")
	if err != nil {
		t.Fatal(err)
	}
	a.folderSync()
	a.sync(id)
	a.sync("2")
	a.sync("2")
	q := wbxml.PagePing
	r := a.command("Ping", wbxml.E(q, "Ping", e(q, "HeartbeatInterval", "1"), wbxml.E(q, "Folders",
		wbxml.E(q, "Folder", e(q, "Id", id), e(q, "Class", "Email")), wbxml.E(q, "Folder", e(q, "Id", "2"), e(q, "Class", "Email")))))
	equal(t, "first ping", text(r, "Status"), "1")

	if err := src.TrashFolder(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	a.folderSync()
	for range 2 { // an iPhone sends no list here, and a status 7 would loop for ever
		r = a.command("Ping", wbxml.E(q, "Ping"))
		equal(t, "empty ping", text(r, "Status"), "1")
	}
}

func TestEmptyFolderSyncKey(t *testing.T) {
	a, _, _ := bench(t)
	a.folderSync()
	p := wbxml.PageFolderHierarchy
	r := a.command("FolderSync", wbxml.E(p, "FolderSync"))
	equal(t, "status", text(r, "Status"), "9")
	if r := a.folderSync(); text(r, "Count") != "0" {
		t.Fatalf("the hierarchy started over: %s", text(r, "Count"))
	}
}

func TestCalendarCreatedOnTheDeviceIsACalendarAtOnce(t *testing.T) {
	a, src, _ := ready(t)
	f := wbxml.PageFolderHierarchy
	r := a.command("FolderCreate", wbxml.E(f, "FolderCreate", e(f, "SyncKey", a.keys["hierarchy"]), e(f, "ParentId", "0"),
		e(f, "DisplayName", "Family"), e(f, "Type", "13")))
	equal(t, "status", text(r, "Status"), "1")
	cal := text(r, "ServerId")
	a.keys["hierarchy"] = text(r, "SyncKey")
	s := a.sync(cal) // before any FolderSync
	equal(t, "class", text(s, "Class"), "Calendar")
	folders, err := src.Folders(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	r = a.folderSync()
	if n := len(r.FindAll("Update")) + len(r.FindAll("Add")); n != 0 {
		t.Fatalf("%d changes after the device's own creation, among %d folders", n, len(folders))
	}
}

func TestCreateCalendarAndMove(t *testing.T) {
	a, src, id := ready(t)
	f := wbxml.PageFolderHierarchy
	r := a.command("FolderCreate", wbxml.E(f, "FolderCreate", e(f, "SyncKey", a.keys["hierarchy"]), e(f, "ParentId", "0"),
		e(f, "DisplayName", "Family"), e(f, "Type", "13")))
	equal(t, "status", text(r, "Status"), "1")
	cal := text(r, "ServerId")
	a.folderSync()
	m := wbxml.PageMove
	r = a.command("MoveItems", wbxml.E(m, "MoveItems", wbxml.E(m, "Move", e(m, "SrcMsgId", id), e(m, "SrcFldId", "10"), e(m, "DstFldId", cal))))
	equal(t, "move", text(r, "Status"), "3")
	if st := src.State(id); st == nil || st.FolderID != cal {
		t.Fatalf("moved: %+v", st)
	}
}

func invitationMessage(t *testing.T, method string) *mail.Message {
	t.Helper()
	loc := paris(t)
	start := time.Date(2026, 11, 6, 13, 15, 0, 0, loc)
	return &mail.Message{ID: "894", Subject: "invite", From: "Claire", Email: "claire@example.org", Date: start, HTML: "<p>Hello</p>",
		Attachments: []mail.Attachment{{Name: "meeting.ics", Part: "3", Type: "text/calendar", Bytes: 1292}, {Name: "agenda.pdf", Part: "4", Type: "application/pdf"}},
		Invitation: &mail.Event{Title: "invite", Location: "Room", Start: start, End: start.Add(30 * time.Minute), OrganizerName: "Claire", OrganizerEmail: "claire@example.org",
			UID: "94BEC5B9", Method: method, RSVP: true, Participants: []mail.Participant{{Email: "camille@example.org", Response: "AC"}}}}
}

func TestInvitationIsAMeetingRequest(t *testing.T) {
	d, err := messageData(context.Background(), NewMemory(), invitationMessage(t, "REQUEST"), Options{Body: "2"})
	if err != nil {
		t.Fatal(err)
	}
	n := wbxml.E(wbxml.PageAirSync, "ApplicationData", d...)
	equal(t, "class", text(n, "MessageClass"), "IPM.Schedule.Meeting.Request")
	equal(t, "content class", text(n, "ContentClass"), "urn:content-classes:calendarmessage")
	q := n.Find("MeetingRequest")
	if q == nil {
		t.Fatal("no MeetingRequest")
	}
	for k, v := range map[string]string{"StartTime": "2026-11-06T12:15:00.000Z", "EndTime": "2026-11-06T12:45:00.000Z", "AllDayEvent": "0", "InstanceType": "0",
		"Location": "Room", "ResponseRequested": "1", "MeetingMessageType": "1", "BusyStatus": "2"} {
		equal(t, k, text(q, k), v)
	}
	raw, err := base64.StdEncoding.DecodeString(text(q, "GlobalObjId"))
	if err != nil {
		t.Fatal(err)
	}
	want := "vCal-Uid\x01\x00\x00\x0094BEC5B9"
	if len(raw) != 40+len(want) || string(raw[40:]) != want || binary.LittleEndian.Uint32(raw[36:]) != uint32(len(want)) || raw[0] != 4 || raw[15] != 8 {
		t.Fatalf("GlobalObjId: %x", raw)
	}
	files := n.FindAll("Attachment")
	if len(files) != 1 || text(files[0], "DisplayName") != "agenda.pdf" {
		t.Fatalf("the .ics must not show as a file: %+v", files)
	}
}

func TestMeetingClasses(t *testing.T) {
	for method, want := range map[string]string{"CANCEL": "IPM.Schedule.Meeting.Canceled", "REPLY": "IPM.Schedule.Meeting.Resp.Pos", "PUBLISH": "IPM.Appointment"} {
		if got := meetingClass(invitationMessage(t, method).Invitation); got != want {
			t.Errorf("%s: %s, want %s", method, got, want)
		}
	}
}

func TestPingDoesNotRepeatAChange(t *testing.T) {
	a, src, _ := bench(t)
	a.folderSync()
	a.sync("2")
	a.sync("2")
	src.Add("2", "Claire", "claire@example.org", "One", "text")
	q := wbxml.PagePing
	r := a.command("Ping", wbxml.E(q, "Ping", e(q, "HeartbeatInterval", "1"), wbxml.E(q, "Folders", wbxml.E(q, "Folder", e(q, "Id", "2"), e(q, "Class", "Email")))))
	equal(t, "first", text(r, "Status"), "2")
	for range 2 { // the device does not synchronise: it must not spin
		r = a.command("Ping", wbxml.E(q, "Ping"))
		equal(t, "again", text(r, "Status"), "1")
	}
	src.Add("2", "Claire", "claire@example.org", "Two", "text")
	r = a.command("Ping", wbxml.E(q, "Ping"))
	equal(t, "something new", text(r, "Status"), "2")
}

func TestPingHeartbeatLeftOut(t *testing.T) {
	a, _, _ := bench(t)
	a.folderSync()
	a.sync("2")
	a.sync("2")
	q := wbxml.PagePing
	folders := wbxml.E(q, "Folders", wbxml.E(q, "Folder", e(q, "Id", "2"), e(q, "Class", "Email")))
	a.command("Ping", wbxml.E(q, "Ping", e(q, "HeartbeatInterval", "1"), folders))
	r := a.command("Ping", wbxml.E(q, "Ping", folders))
	equal(t, "folders alone", text(r, "Status"), "1")
}
