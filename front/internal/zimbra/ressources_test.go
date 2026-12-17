// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"slices"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func TestResourceSettings(t *testing.T) {
	for attrs, want := range map[string]mail.ResourceSettings{
		"":           {Rooms: true, Equipment: true, DoubleBooking: true},
		"gal":        {DoubleBooking: true},
		"group":      {Rooms: true, DoubleBooking: true},
		"double":     {Rooms: true, Equipment: true},
		"gal,double": {},
	} {
		a := map[string]any{}
		for _, k := range []string{"gal", "group", "double"} {
			if slices.Contains(splitComma(attrs), k) {
				a[map[string]string{"gal": "zimbraFeatureGalEnabled", "group": "zimbraFeatureGroupCalendarEnabled", "double": "zimbraCalendarResourceDoubleBookingAllowed"}[k]] = "FALSE"
			}
		}
		s, _ := mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(map[string]any{"attrs": map[string]any{"_attrs": a}})})
		if got, err := s.ResourceSettings(ctxSession); err != nil || got != want {
			t.Errorf("%q : %+v %v", attrs, got, err)
		}
	}
}

func splitComma(s string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == ',' {
			if i > start {
				out = append(out, s[start:i])
			}
			start = i + 1
		}
	}
	return out
}

// As Classic's picker asks (ZmAttendeePicker.searchCalendarResources): the type, then each field;
// the name as the request's name.
func TestSearchResources(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"SearchCalendarResources": fixed(map[string]any{"more": true, "calresource": []any{
		map[string]any{"name": "Salle-Monet@exemple.fr", "id": "x", "_attrs": map[string]any{"fullName": "Salle Monet", "zimbraCalResType": "Location",
			"zimbraCalResCapacity": "12", "zimbraCalResSite": "Siège", "zimbraCalResBuilding": "A", "zimbraCalResFloor": "2", "description": "Écran"}},
		map[string]any{"name": "renoir@exemple.fr", "_attrs": map[string]any{"email": "salle-renoir@exemple.fr"}}}})})
	l, more, err := s.SearchResources(ctxSession, mail.ResourceSearch{Kind: mail.ResourceRoom, Name: " Monet ", Site: "Siège", Floor: "2", Capacity: 10})
	if err != nil || !more || len(l) != 2 {
		t.Fatalf("%+v %v %v", l, more, err)
	}
	if l[0] != (mail.Resource{Email: "salle-monet@exemple.fr", Name: "Salle Monet", Kind: mail.ResourceRoom, Capacity: 12, Site: "Siège", Building: "A", Floor: "2", Note: "Écran"}) ||
		l[1].Email != "salle-renoir@exemple.fr" || l[1].Kind != mail.ResourceRoom {
		t.Errorf("%+v", l)
	}
	b := f.last("SearchCalendarResources").Body
	if b["_jsns"] != "urn:zimbraAccount" || b["attrs"] != resourceAttrs || b["limit"] != float64(50) || mustJSON(t, b["name"]) != `{"_content":"Monet"}` {
		t.Errorf("requête : %v", b)
	}
	if got := mustJSON(t, b["searchFilter"]); got != `{"conds":{"cond":[{"attr":"zimbraCalResType","op":"eq","value":"Location"},{"attr":"zimbraCalResSite","op":"has","value":"Siège"},{"attr":"zimbraCalResFloor","op":"eq","value":"2"},{"attr":"zimbraCalResCapacity","op":"ge","value":"10"}]}}` {
		t.Errorf("conditions : %s", got)
	}
	// No field: the type alone, no name.
	_, _, _ = s.SearchResources(ctxSession, mail.ResourceSearch{Kind: mail.ResourceEquipment})
	if b := f.last("SearchCalendarResources").Body; b["name"] != nil || mustJSON(t, b["searchFilter"]) != `{"conds":{"cond":[{"attr":"zimbraCalResType","op":"eq","value":"Equipment"}]}}` {
		t.Errorf("sans critère : %v", b)
	}
}

func TestResourceConflicts(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "CheckRecurConflicts": fixed(map[string]any{"inst": []any{
		map[string]any{"s": 1793865600000, "dur": 3600000, "usr": []any{map[string]any{"name": "Salle-Monet@exemple.fr", "fb": "B"}}},
		map[string]any{"s": 1794470400000, "dur": 3600000}}})})
	paris, _ := time.LoadLocation("Europe/Paris")
	e := mail.Event{UID: "uid-1", Start: time.Date(2026, 11, 5, 10, 0, 0, 0, paris), End: time.Date(2026, 11, 5, 11, 0, 0, 0, paris), Frequence: "WEE", Interval: 1}
	until := mail.ConflictHorizon(e)
	l, err := s.ResourceConflicts(ctxSession, e, []string{"salle-monet@exemple.fr", "videoprojecteur@exemple.fr"}, until)
	if err != nil || len(l) != 1 || !l[0].Start.Equal(time.UnixMilli(1793865600000)) || !slices.Equal(l[0].Busy, []string{"salle-monet@exemple.fr"}) {
		t.Fatalf("%+v %v", l, err)
	}
	b := f.last("CheckRecurConflicts").Body
	if b["s"] != float64(e.Start.UnixMilli()) || b["e"] != float64(until.UnixMilli()) || b["excludeUid"] != "uid-1" ||
		mustJSON(t, b["usr"]) != `[{"name":"salle-monet@exemple.fr"},{"name":"videoprojecteur@exemple.fr"}]` {
		t.Errorf("requête : %v", b)
	}
	if got := mustJSON(t, b["comp"]); got != `[{"e":{"d":"20261105T110000","tz":"Europe/Paris"},"recur":{"add":{"rule":{"freq":"WEE","interval":{"ival":1}}}},"s":{"d":"20261105T100000","tz":"Europe/Paris"}}]` {
		t.Errorf("comp : %s", got)
	}
	if !until.Equal(e.Start.AddDate(0, 0, 28)) {
		t.Errorf("horizon : %v", until)
	}
	// No resource: no question.
	before := len(f.names())
	if l, err := s.ResourceConflicts(ctxSession, e, nil, until); err != nil || l != nil || len(f.names()) != before {
		t.Errorf("sans ressource : %v %v", l, err)
	}
}

// A room is written as Classic writes it: in the location, as an address, and among the guests as
// a resource with no part to take; equipment, the same outside the location.
func TestEventResourcesWritten(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "CreateAppointment": fixed(map[string]any{})})
	paris, _ := time.LoadLocation("Europe/Paris")
	e := mail.Event{Title: "Comité", CalendarID: "10", Location: "Bureau 2", Start: time.Date(2026, 11, 5, 10, 0, 0, 0, paris), End: time.Date(2026, 11, 5, 11, 0, 0, 0, paris),
		Participants: []mail.Participant{{Email: "anne@exemple.fr"}, {Name: "Salle Monet", Email: "salle-monet@exemple.fr", Resource: mail.ResourceRoom},
			{Name: "Vidéoprojecteur", Email: "videoprojecteur@exemple.fr", Resource: mail.ResourceEquipment}}}
	if err := s.CreateEvent(ctxSession, e); err != nil {
		t.Fatal(err)
	}
	m := f.last("CreateAppointment").Body["m"].(map[string]any)
	comp := m["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
	if comp["loc"] != `"Salle Monet" <salle-monet@exemple.fr>; Bureau 2` {
		t.Errorf("lieu : %q", comp["loc"])
	}
	if got := mustJSON(t, comp["at"]); got != `[{"a":"anne@exemple.fr","ptst":"NE","role":"REQ","rsvp":1},{"a":"salle-monet@exemple.fr","cutype":"RES","d":"Salle Monet","ptst":"NE","role":"NON","rsvp":1},{"a":"videoprojecteur@exemple.fr","cutype":"RES","d":"Vidéoprojecteur","ptst":"NE","role":"NON","rsvp":1}]` {
		t.Errorf("invités : %s", got)
	}
	if got := mustJSON(t, m["e"]); got != `[{"a":"anne@exemple.fr","t":"t"},{"a":"salle-monet@exemple.fr","t":"t"},{"a":"videoprojecteur@exemple.fr","t":"t"}]` {
		t.Errorf("destinataires : %s", got)
	}
}

// Read back: a resource the location names is a room, another is equipment; the location keeps
// what was typed.
func TestEventResourcesRead(t *testing.T) {
	c := seriesClassic()
	c["loc"] = `"Salle Monet" <salle-monet@exemple.fr>; Bureau 2`
	c["uid"] = "uid-7"
	c["at"] = []any{map[string]any{"a": "anne@exemple.fr", "ptst": "AC", "role": "REQ"},
		map[string]any{"a": "salle-monet@exemple.fr", "d": "Salle Monet", "ptst": "AC", "role": "NON", "cutype": "RES"},
		map[string]any{"a": "videoprojecteur@exemple.fr", "d": "Vidéoprojecteur", "ptst": "DE", "role": "NON", "cutype": "RES"}}
	s, _ := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "GetMsg": fixed(map[string]any{"m": []any{map[string]any{"id": "500-499", "inv": []any{map[string]any{"comp": []any{c}}}}}})})
	e, err := s.Event(ctxSession, "500-499", "")
	if err != nil {
		t.Fatal(err)
	}
	if e.Location != "Bureau 2" || e.UID != "uid-7" || len(e.People()) != 1 || len(e.Rooms()) != 1 || e.Rooms()[0].Response != "AC" ||
		len(e.Equipment()) != 1 || e.Equipment()[0].Email != "videoprojecteur@exemple.fr" || e.Equipment()[0].Response != "DE" {
		t.Errorf("%q %q %+v", e.Location, e.UID, e.Participants)
	}
}

// In the lists, the location shows each room by its name, as Classic's bubbles do.
func TestEventsListRoomNames(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "Search": fixed(map[string]any{"appt": []any{
		map[string]any{"id": "500", "invId": "500-499", "l": "10", "name": "Comité", "loc": `"Salle Monet" <salle-monet@exemple.fr>; Bureau 2`, "dur": 3600000,
			"inst": []any{map[string]any{"s": 1793865600000, "ridZ": "20261105T090000Z"},
				map[string]any{"s": 1794470400000, "ridZ": "20261112T090000Z", "loc": `<salle-renoir@exemple.fr>`}}}}})})
	start := time.UnixMilli(1793865600000).AddDate(0, 0, -1)
	l, err := s.Events(ctxSession, []mail.Folder{{ID: "10"}}, start, start.AddDate(0, 0, 30))
	if err != nil || len(l) != 2 || l[0].Location != "Salle Monet; Bureau 2" || l[1].Location != "salle-renoir@exemple.fr" {
		t.Fatalf("%+v %v", l, err)
	}
}

// A calendar the server knows nothing of (n: no right to read it) comes as such, not as free.
func TestAvailabilitiesNoData(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetFreeBusy": fixed(map[string]any{"usr": []any{
		map[string]any{"id": "salle-a@exemple.fr", "n": []any{map[string]any{"s": 1000, "e": 5000}}},
		map[string]any{"id": "salle-b@exemple.fr", "f": []any{map[string]any{"s": 1000, "e": 5000}}}}})})
	got, err := s.Availabilities(ctxSession, []string{"salle-a@exemple.fr", "salle-b@exemple.fr"}, time.UnixMilli(1000), time.UnixMilli(5000), "")
	if err != nil {
		t.Fatal(err)
	}
	if a := got["salle-a@exemple.fr"]; len(a) != 1 || a[0].State != "n" || !a[0].Start.Equal(time.UnixMilli(1000)) || !a[0].End.Equal(time.UnixMilli(5000)) {
		t.Errorf("salle A : %+v", a)
	}
	if b := got["salle-b@exemple.fr"]; len(b) != 0 {
		t.Errorf("salle B, libre : %+v", b)
	}
}

// The event being changed is left out of everyone's free/busy by its UID; without one, nothing is.
func TestAvailabilitiesExclude(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetFreeBusy": fixed(map[string]any{})})
	if _, err := s.Availabilities(ctxSession, []string{"a@exemple.fr"}, time.UnixMilli(1000), time.UnixMilli(5000), "uid-42"); err != nil {
		t.Fatal(err)
	}
	if b := f.last("GetFreeBusy").Body; b["excludeUid"] != "uid-42" || b["name"] != "a@exemple.fr" {
		t.Errorf("%v", b)
	}
	s.Availabilities(ctxSession, []string{"a@exemple.fr"}, time.UnixMilli(1000), time.UnixMilli(5000), "")
	if _, ok := f.last("GetFreeBusy").Body["excludeUid"]; ok {
		t.Error("excludeUid sans événement")
	}
}
