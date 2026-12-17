// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Classic's « Proposer un nouvel horaire » (ZmAppt.sendCounterAppointmentRequest): a COUNTER to the
// organizer, the time proposed in the account's zone, the event's iCalendar identity, the date
// within a series, and nothing Classic leaves out (method, attendees, location, recurrence).
func TestProposeTime(t *testing.T) {
	invite := seriesClassic()
	invite["isOrg"] = false
	invite["or"] = []any{map[string]any{"a": "orga@exemple.test", "d": "Orga"}}
	var asked []string
	s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "CounterAppointment": fixed(map[string]any{}),
		"GetMsg": func(c map[string]any) any {
			id := c["m"].(map[string]any)["id"].(string)
			asked = append(asked, id)
			comp := maps.Clone(invite)
			switch id {
			case "322": // a mail that invites to one date of a series
				comp["exceptId"] = map[string]any{"d": "20261119T090000Z"}
			case "323":
				comp["seq"], comp["or"] = 0, []any{map[string]any{"a": "orga@exemple.test"}}
			case "324":
				comp["isOrg"] = true
			case "325":
				delete(comp, "or")
			case "326":
				comp["method"] = "COUNTER"
			}
			return map[string]any{"m": []any{map[string]any{"id": id, "inv": []any{map[string]any{"comp": []any{comp}}}}}}
		}})
	paris, _ := time.LoadLocation("Europe/Paris")
	p := mail.Proposal{Start: time.Date(2026, 11, 12, 14, 0, 0, 0, paris), End: time.Date(2026, 11, 12, 15, 30, 0, 0, paris), Text: "Heure : <jeudi>\nNote"}
	parts := []any{map[string]any{"ct": "multipart/alternative", "mp": []any{
		map[string]any{"ct": "text/plain", "content": content{"Heure : <jeudi>\nNote"}},
		map[string]any{"ct": "text/html", "content": content{"<html><body>Heure : &lt;jeudi&gt;<br>Note</body></html>"}}}}}
	comp := func(extra map[string]any) map[string]any {
		c := map[string]any{"name": "Comité", "uid": "abc", "seq": 3, "allDay": false, "s": map[string]any{"d": "20261112T140000", "tz": "Europe/Paris"},
			"e": map[string]any{"d": "20261112T153000", "tz": "Europe/Paris"}, "or": map[string]any{"a": "orga@exemple.test", "d": "Orga"}}
		maps.Copy(c, extra)
		for k, v := range extra {
			if v == nil {
				delete(c, k)
			}
		}
		return c
	}
	request := func(id string, c map[string]any) string {
		return mustJSON(t, map[string]any{"_jsns": "urn:zimbraMail", "id": id, "comp": 0, "m": map[string]any{
			"su": content{"Nouvelle heure proposée: Comité"}, "e": []any{map[string]any{"a": "orga@exemple.test", "p": "Orga", "t": "t"}},
			"mp": parts, "inv": map[string]any{"comp": []any{c}}}})
	}
	for _, c := range []struct {
		name, id, occurrence, asked, want string
	}{
		{"la série", "500-499", "", "500-499", request("500-499", comp(nil))},
		{"une date", "500-499", "20261112T090000Z", "500-499", request("500-499", comp(map[string]any{"exceptId": map[string]any{"d": "20261112T090000Z"}}))},
		{"une date déjà modifiée", "500-499", "20261112T090000Z|500-777", "500-777", request("500-777", comp(map[string]any{"exceptId": map[string]any{"d": "20261112T090000Z"}}))},
		{"depuis un mail", "321", "", "321", request("500-321", comp(nil))},
		{"un mail pour une date", "322", "", "322", request("500-322", comp(map[string]any{"exceptId": map[string]any{"d": "20261119T090000Z"}}))},
	} {
		asked = nil
		if err := s.ProposeTime(ctxSession, c.id, c.occurrence, p); err != nil {
			t.Fatalf("%s : %v", c.name, err)
		}
		if got := mustJSON(t, f.last("CounterAppointment").Body); got != c.want || !slices.Equal(asked, []string{c.asked}) {
			t.Errorf("%s : %v\n%s\nattendu :\n%s", c.name, asked, got, c.want)
		}
	}
	// A sequence at 0 is not written, as Classic; nor a name the organizer has not.
	if err := s.ProposeTime(ctxSession, "323", "", p); err != nil {
		t.Fatal(err)
	}
	body := f.last("CounterAppointment").Body
	sent := body["m"].(map[string]any)["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
	if _, has := sent["seq"]; has || mustJSON(t, sent["or"]) != mustJSON(t, map[string]any{"a": "orga@exemple.test"}) ||
		mustJSON(t, body["m"].(map[string]any)["e"]) != mustJSON(t, []any{map[string]any{"a": "orga@exemple.test", "t": "t"}}) {
		t.Errorf("séquence 0 : %s", mustJSON(t, body))
	}
	// A whole day ends, in Zimbra, on its last day.
	day := mail.Proposal{Start: time.Date(2026, 11, 12, 0, 0, 0, 0, paris), End: time.Date(2026, 11, 14, 0, 0, 0, 0, paris), WholeDay: true, Text: "x"}
	if err := s.ProposeTime(ctxSession, "500-499", "", day); err != nil {
		t.Fatal(err)
	}
	sent = f.last("CounterAppointment").Body["m"].(map[string]any)["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
	if mustJSON(t, sent["s"]) != `{"d":"20261112"}` || mustJSON(t, sent["e"]) != `{"d":"20261113"}` || sent["allDay"] != true {
		t.Errorf("journée : %s", mustJSON(t, sent))
	}
	// A mail's invitation says its method: a COUNTER does not ask for an answer.
	if e, err := s.Event(ctxSession, "326", ""); err != nil || e.Method != "COUNTER" || e.Requested() {
		t.Errorf("méthode : %v %v", e, err)
	}
	// Nobody to propose to: the account organizes, or no organizer.
	before := len(f.names())
	for _, id := range []string{"324", "325"} {
		if err := s.ProposeTime(ctxSession, id, "", p); !errors.Is(err, mail.ErrRefused) {
			t.Errorf("%s : %v", id, err)
		}
	}
	if slices.Contains(f.names()[before:], "CounterAppointment") {
		t.Error("une proposition est partie")
	}
}

// Classic's acceptProposedTime: the event the server matched (calItemId), its series' invitation,
// and the date the proposal names (exceptId, in UTC as the instances), with that date's own
// invitation when it was already modified.
func TestProposalEvent(t *testing.T) {
	counter := func(extra map[string]any) map[string]any {
		c := map[string]any{"name": "Comité", "method": "COUNTER", "calItemId": "500", "uid": "abc"}
		maps.Copy(c, extra)
		return c
	}
	comps := map[string]map[string]any{
		"1": counter(nil),
		"2": counter(map[string]any{"exceptId": []any{map[string]any{"d": "20261112T100000", "tz": "Europe/Paris"}}}),
		"3": counter(map[string]any{"exceptId": []any{map[string]any{"d": "20261119T090000Z"}}}),
		"4": counter(map[string]any{"exceptId": []any{map[string]any{"d": "20261126"}}}),
		"5": counter(map[string]any{"method": "REQUEST"}),
		"6": counter(map[string]any{"calItemId": ""}),
		"7": counter(map[string]any{"calItemId": "999"}),
		"8": counter(map[string]any{"calItemId": "998"}),
	}
	var searched []map[string]any
	s, _ := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(),
		"GetMsg": func(c map[string]any) any {
			id := c["m"].(map[string]any)["id"].(string)
			return map[string]any{"m": []any{map[string]any{"id": id, "inv": []any{map[string]any{"comp": []any{comps[id]}}}}}}
		},
		"Search": func(c map[string]any) any {
			searched = append(searched, c)
			switch c["query"] {
			case "item:998":
				return map[string]any{"appt": []any{map[string]any{"name": "sans invitation"}}}
			case "item:500":
			default:
				return map[string]any{}
			}
			return map[string]any{"appt": []any{map[string]any{"invId": "500-499", "inst": []any{
				map[string]any{"ridZ": "20261112T090000Z", "invId": "500-777"}, map[string]any{"ridZ": "20261119T090000Z", "invId": "500-499"},
				map[string]any{"ridZ": "20261126"}}}}}
		}})
	for msg, want := range map[string][2]string{"1": {"500-499", ""}, "2": {"500-499", "20261112T090000Z|500-777"}, "3": {"500-499", "20261119T090000Z"}, "4": {"500-499", "20261126"}} {
		searched = nil
		id, occurrence, err := s.ProposalEvent(ctxSession, msg)
		if err != nil || id != want[0] || occurrence != want[1] {
			t.Errorf("%s : %q %q %v", msg, id, occurrence, err)
		}
		_, expanded := searched[0]["calExpandInstStart"]
		if len(searched) != 1 || searched[0]["types"] != "appointment" || expanded != (want[1] != "") {
			t.Errorf("%s : recherche %v", msg, searched)
		}
	}
	// The date, a day around it: its instance is among those found.
	searched = nil
	s.ProposalEvent(ctxSession, "2")
	start, end := searched[0]["calExpandInstStart"].(float64), searched[0]["calExpandInstEnd"].(float64)
	at := float64(time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC).UnixMilli())
	if start != at-24*3600*1000 || end != at+24*3600*1000 {
		t.Errorf("fenêtre : %v %v", start, end)
	}
	for _, msg := range []string{"5", "6", "7", "8"} {
		searched = nil
		if _, _, err := s.ProposalEvent(ctxSession, msg); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("%s : %v", msg, err)
		}
		// Neither a request nor an event the server did not match is looked for.
		if (msg == "5" || msg == "6") && len(searched) != 0 {
			t.Errorf("%s : recherche %v", msg, searched)
		}
	}
}

// Classic's « Ré-inviter les participants »: the record written again as it is, to every
// participant, the replies, the rule and the place kept; a date already modified alone, any other
// date the series.
func TestResendInvitation(t *testing.T) {
	exception := seriesClassic()
	delete(exception, "recur")
	exception["exceptId"] = []any{map[string]any{"d": "20261112T090000Z"}}
	guest := seriesClassic()
	guest["isOrg"] = false
	alone := seriesClassic()
	delete(alone, "at")
	s, f := mountCalendar(t, map[string]map[string]any{"500-499": seriesClassic(), "500-777": exception, "600-599": guest, "700-699": alone})
	for _, occurrence := range []string{"", "20261112T090000Z"} {
		before := len(f.names())
		if err := s.ResendInvitation(ctxSession, "500-499", occurrence); err != nil {
			t.Fatal(err)
		}
		if sent := f.names()[before:]; !slices.Contains(sent, "ModifyAppointment") || slices.Contains(sent, "CreateAppointmentException") {
			t.Errorf("%q : %v", occurrence, sent)
		}
		q := f.last("ModifyAppointment").Body
		m := q["m"].(map[string]any)
		c := compWritten(f, "ModifyAppointment")
		_, place := m["l"]
		if q["id"] != "500-499" || mustJSON(t, m["e"]) != `[{"a":"b@exemple.test","t":"t"},{"a":"c@exemple.test","t":"t"}]` || place ||
			mustJSON(t, c["recur"]) != mustJSON(t, seriesClassic()["recur"]) || c["exceptId"] != nil || c["loc"] != "Salle" ||
			!strings.Contains(mustJSON(t, c["at"]), `"ptst":"AC"`) || !strings.Contains(mustJSON(t, c["at"]), `"ptst":"DE"`) {
			t.Errorf("%q : %s", occurrence, mustJSON(t, q))
		}
	}
	before := len(f.names())
	if err := s.ResendInvitation(ctxSession, "500-499", "20261112T090000Z|500-777"); err != nil {
		t.Fatal(err)
	}
	if q := f.last("ModifyAppointment").Body; q["id"] != "500-777" || mustJSON(t, compWritten(f, "ModifyAppointment")["exceptId"]) != `[{"d":"20261112T090000Z"}]` ||
		slices.Contains(f.names()[before:], "CreateAppointmentException") {
		t.Errorf("date modifiée : %s", mustJSON(t, q))
	}
	before = len(f.names())
	for _, id := range []string{"600-599", "700-699"} {
		if err := s.ResendInvitation(ctxSession, id, ""); !errors.Is(err, mail.ErrRefused) {
			t.Errorf("%s : %v", id, err)
		}
	}
	if slices.Contains(f.names()[before:], "ModifyAppointment") {
		t.Error("un refus a renvoyé")
	}
}
