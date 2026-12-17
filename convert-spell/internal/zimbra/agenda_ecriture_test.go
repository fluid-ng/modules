// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// A series as the Classic client writes it: every two weeks, Monday and Wednesday, until a date,
// with what the front cannot display (email reminder, X property).
func seriesClassic() map[string]any {
	return map[string]any{"name": "Comité", "loc": "Salle", "fb": "B", "class": "PUB", "transp": "O", "status": "CONF", "isOrg": true, "ciFolder": "10",
		"uid": "abc", "seq": 3, "calItemId": "500",
		"s":  []any{map[string]any{"d": "20261105T100000", "tz": "Europe/Brussels", "u": 1793869200000}},
		"e":  []any{map[string]any{"d": "20261105T110000", "tz": "Europe/Brussels", "u": 1793872800000}},
		"or": []any{map[string]any{"a": "moi@exemple.test", "d": "Moi", "sentBy": "assistant@exemple.test"}},
		"at": []any{map[string]any{"a": "b@exemple.test", "d": "Bob", "ptst": "AC", "role": "OPT", "rsvp": true},
			map[string]any{"a": "c@exemple.test", "ptst": "DE", "role": "REQ"}},
		"recur": []any{map[string]any{"add": []any{map[string]any{"rule": []any{map[string]any{"freq": "WEE",
			"interval": []any{map[string]any{"ival": 2}}, "until": []any{map[string]any{"d": "20261231T225959Z"}},
			"byday":    []any{map[string]any{"wkday": []any{map[string]any{"day": "MO"}, map[string]any{"day": "WE"}}}},
			"bysetpos": []any{map[string]any{"poslist": "1"}}}}}}}},
		"alarm":    []any{map[string]any{"action": "EMAIL", "trigger": []any{map[string]any{"rel": []any{map[string]any{"m": 15, "neg": 1}}}}}},
		"xprop":    []any{map[string]any{"name": "X-ZIMBRA-TEST", "value": "1"}},
		"descHtml": []any{map[string]any{"_content": "<b>Ordre</b> du jour"}}, "desc": []any{map[string]any{"_content": "Ordre du jour"}}}
}

func mountCalendar(t *testing.T, comps map[string]map[string]any) (*Store, *falseZimbra) {
	t.Helper()
	return mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "ModifyAppointment": fixed(map[string]any{}), "CreateAppointmentException": fixed(map[string]any{}),
		"GetMsg": func(c map[string]any) any {
			id := c["m"].(map[string]any)["id"].(string)
			comp, ok := comps[id]
			if !ok {
				t.Errorf("fiche %s lue sans être attendue", id)
			}
			return map[string]any{"m": []any{map[string]any{"id": id, "inv": []any{map[string]any{"comp": []any{comp}}}}}}
		}})
}

func compWritten(f *falseZimbra, query string) map[string]any {
	return f.last(query).Body["m"].(map[string]any)["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
}

func TestReadRecurrence(t *testing.T) {
	s, _ := mountCalendar(t, map[string]map[string]any{"500-499": seriesClassic()})
	e, err := s.Event(ctxSession, "500-499", "")
	if err != nil {
		t.Fatal(err)
	}
	paris, _ := time.LoadLocation("Europe/Paris")
	if e.Frequence != "WEE" || e.Interval != 2 || !reflect.DeepEqual(e.Days, []string{"MO", "WE"}) || !e.EndSeries.Equal(time.Date(2026, 12, 31, 0, 0, 0, 0, paris)) {
		t.Errorf("%+v", e)
	}
	if got := e.Recurrence(i18n.Choose("fr")); got != "Toutes les 2 semaines : lundi, mercredi, jusqu’au 31/12/2026" {
		t.Errorf("%q", got)
	}
	// Bob is optional, as Classic shows him: a mail to all puts him in copy.
	if len(e.Participants) != 2 || !e.Participants[0].Optional || e.Participants[1].Optional {
		t.Errorf("rôles : %+v", e.Participants)
	}
}

// Changing a title must cost nothing else: neither the rhythm, nor the replies, nor the reminder.
func TestEditTitleKeepsRest(t *testing.T) {
	s, f := mountCalendar(t, map[string]map[string]any{"500-499": seriesClassic()})
	e, err := s.Event(ctxSession, "500-499", "")
	if err != nil {
		t.Fatal(err)
	}
	e.Title = "Comité élargi"
	if err := s.EditEvent(ctxSession, *e); err != nil {
		t.Fatal(err)
	}
	c, o := compWritten(f, "ModifyAppointment"), seriesClassic()
	if c["name"] != "Comité élargi" {
		t.Errorf("titre : %v", c["name"])
	}
	for _, k := range []string{"recur", "s", "e", "alarm", "xprop", "or"} {
		if mustJSON(t, c[k]) != mustJSON(t, o[k]) {
			t.Errorf("%s changé :\n%s\n%s", k, mustJSON(t, c[k]), mustJSON(t, o[k]))
		}
	}
	at := mustJSON(t, c["at"])
	for _, expected := range []string{`"ptst":"AC"`, `"ptst":"DE"`, `"role":"OPT"`} {
		if !strings.Contains(at, expected) {
			t.Errorf("invités : %s sans %s", at, expected)
		}
	}
	m := mustJSON(t, f.last("ModifyAppointment").Body["m"].(map[string]any)["mp"])
	if !strings.Contains(m, "multipart/alternative") || !strings.Contains(m, `\u003cb\u003eOrdre`) {
		t.Errorf("la mise en forme de la description doit rester : %s", m)
	}
}

func TestEditRecurrenceRewritesSeries(t *testing.T) {
	s, f := mountCalendar(t, map[string]map[string]any{"500-499": seriesClassic()})
	e, err := s.Event(ctxSession, "500-499", "")
	if err != nil {
		t.Fatal(err)
	}
	e.Interval, e.Days, e.EndSeries, e.Repeats = 3, []string{"FR"}, time.Time{}, 10
	if err := s.EditEvent(ctxSession, *e); err != nil {
		t.Fatal(err)
	}
	r := mustJSON(t, compWritten(f, "ModifyAppointment")["recur"])
	for _, expected := range []string{`"freq":"WEE"`, `"ival":3`, `"day":"FR"`, `"num":10`} {
		if !strings.Contains(r, expected) {
			t.Errorf("%s sans %s", r, expected)
		}
	}
	if strings.Contains(r, "bysetpos") || strings.Contains(r, "until") {
		t.Errorf("l'ancienne règle doit disparaître : %s", r)
	}
}

func TestEditInvitesKeepsResponses(t *testing.T) {
	s, f := mountCalendar(t, map[string]map[string]any{"500-499": seriesClassic()})
	e, _ := s.Event(ctxSession, "500-499", "")
	e.Participants = []mail.Participant{{Email: "B@exemple.test"}, {Email: "nouveau@exemple.test"}}
	if err := s.EditEvent(ctxSession, *e); err != nil {
		t.Fatal(err)
	}
	at := compWritten(f, "ModifyAppointment")["at"].([]any)
	if len(at) != 2 {
		t.Fatalf("%v", at)
	}
	if b := at[0].(map[string]any); b["ptst"] != "AC" || b["role"] != "OPT" {
		t.Errorf("invité connu : %v", b)
	}
	if n := at[1].(map[string]any); n["a"] != "nouveau@exemple.test" || n["ptst"] != "NE" {
		t.Errorf("nouvel invité : %v", n)
	}
}

func TestChangeHourWritesDates(t *testing.T) {
	s, f := mountCalendar(t, map[string]map[string]any{"500-499": seriesClassic()})
	e, _ := s.Event(ctxSession, "500-499", "")
	e.Start, e.End = e.Start.Add(time.Hour), e.End.Add(time.Hour)
	if err := s.EditEvent(ctxSession, *e); err != nil {
		t.Fatal(err)
	}
	if d := compWritten(f, "ModifyAppointment")["s"].(map[string]any)["d"]; d != "20261105T110000" {
		t.Errorf("%v", d)
	}
}

// A date not yet modified becomes an exception; a date already modified is modified through its
// own invitation, with ModifyAppointment, otherwise Zimbra answers INVITE_OUT_OF_DATE.
func TestEditDate(t *testing.T) {
	exception := seriesClassic()
	delete(exception, "recur")
	exception["ex"] = true
	exception["name"] = "Comité déplacé"
	exception["exceptId"] = []any{map[string]any{"d": "20261109T090000Z"}}
	s, f := mountCalendar(t, map[string]map[string]any{"500-499": seriesClassic(), "500-600": exception})

	e, err := s.Event(ctxSession, "500-499", "20261116T090000Z")
	if err != nil {
		t.Fatal(err)
	}
	e.Occurrence = "20261116T090000Z"
	if err := s.EditOccurrence(ctxSession, *e); err != nil {
		t.Fatal(err)
	}
	if r := f.last("CreateAppointmentException").Body; r["id"] != "500-499" {
		t.Errorf("%v", r)
	}
	c := compWritten(f, "CreateAppointmentException")
	if c["recur"] != nil || c["exceptId"].(map[string]any)["d"] != "20261116T090000Z" {
		t.Errorf("%v", c)
	}

	o := "20261109T090000Z|500-600"
	e, err = s.Event(ctxSession, "500-499", o)
	if err != nil {
		t.Fatal(err)
	}
	if e.Title != "Comité déplacé" || e.ID != "500-499" {
		t.Errorf("%+v", e)
	}
	e.Occurrence, e.Title = o, "Comité reporté"
	if err := s.EditOccurrence(ctxSession, *e); err != nil {
		t.Fatal(err)
	}
	if r := f.last("ModifyAppointment").Body; r["id"] != "500-600" {
		t.Errorf("%v", r)
	}
	c = compWritten(f, "ModifyAppointment")
	if c["recur"] != nil || c["name"] != "Comité reporté" || mustJSON(t, c["exceptId"]) != `[{"d":"20261109T090000Z"}]` {
		t.Errorf("%v", c)
	}
}

func TestRuleEnd(t *testing.T) {
	paris, _ := time.LoadLocation("Europe/Paris")
	e := mail.Event{Frequence: "WEE", EndSeries: time.Date(2026, 12, 31, 0, 0, 0, 0, paris)}
	if d := ruleOf(&e, paris)["until"].(map[string]any)["d"]; d != "20261231T225959Z" {
		t.Errorf("heure : %v", d)
	}
	e.WholeDay = true
	if d := ruleOf(&e, paris)["until"].(map[string]any)["d"]; d != "20261231" {
		t.Errorf("journée : %v", d)
	}
}

func TestCreateCalendarTicked(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"CreateFolder": fixed(map[string]any{})})
	if err := s.CreateCalendar(ctxSession, "Perso", "orange"); err != nil {
		t.Fatal(err)
	}
	d := f.last("CreateFolder").Body["folder"].(map[string]any)
	if d["view"] != "appointment" || d["f"] != "#" || d["color"] != float64(9) {
		t.Errorf("%v", d)
	}
}

// In someone else's calendar, one writes on their behalf.
func TestWriteOnBehalfOf(t *testing.T) {
	e := mail.Event{OrganizerEmail: "direction@exemple.test", OrganizerBy: "moi@exemple.test"}
	if o := component(&e, time.UTC)["or"].(map[string]any); o["a"] != "direction@exemple.test" || o["sentBy"] != "moi@exemple.test" {
		t.Errorf("%v", o)
	}
}

// A preference with a single value arrives as text, with several as an array.
func TestSendersTrusted(t *testing.T) {
	for _, scenario := range []struct {
		rawSource any
		expected  []string
	}{{"a@x.fr", []string{"a@x.fr"}}, {[]any{"a@x.fr", "y.fr"}, []string{"a@x.fr", "y.fr"}}, {nil, nil}} {
		attrs := map[string]any{}
		if scenario.rawSource != nil {
			attrs[prefTrustedSenders] = scenario.rawSource
		}
		s, _ := mount(t, map[string]func(map[string]any) any{"GetPrefs": fixed(map[string]any{"_attrs": attrs})})
		l, err := s.TrustedSenders(ctxSession)
		if err != nil || !reflect.DeepEqual([]string(l), scenario.expected) {
			t.Errorf("%v : %v %v", scenario.rawSource, l, err)
		}
	}
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyPrefs": fixed(map[string]any{})})
	if err := s.AddTrustedSender(ctxSession, "a@x.fr"); err != nil {
		t.Fatal(err)
	}
	if a := f.last("ModifyPrefs").Body["_attrs"].(map[string]any); a["+"+prefTrustedSenders] != "a@x.fr" {
		t.Errorf("%v", a)
	}
}

// The 2nd Tuesday of the month: these days cannot be entered, the original rule must remain.
func TestSeriesMonthlyKeepsItsRule(t *testing.T) {
	comp := seriesClassic()
	comp["recur"] = []any{map[string]any{"add": []any{map[string]any{"rule": []any{map[string]any{"freq": "MON",
		"interval": []any{map[string]any{"ival": 1}},
		"byday":    []any{map[string]any{"wkday": []any{map[string]any{"ordwk": "2", "day": "TU"}}}}}}}}}}
	s, f := mountCalendar(t, map[string]map[string]any{"500-499": comp})
	e, err := s.Event(ctxSession, "500-499", "")
	if err != nil {
		t.Fatal(err)
	}
	e.Title, e.Days = "Autre titre", nil // the form returns the days only for a week
	if err := s.EditEvent(ctxSession, *e); err != nil {
		t.Fatal(err)
	}
	if r := mustJSON(t, compWritten(f, "ModifyAppointment")["recur"]); !strings.Contains(r, `"ordwk":"2"`) {
		t.Errorf("%s", r)
	}
}

// An invitation's message is rebuilt from the request: an attachment not cited disappears.
func TestEditKeepsAttachmentsAttached(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "ModifyAppointment": fixed(map[string]any{}),
		"GetMsg": fixed(map[string]any{"m": []any{map[string]any{"id": "500-499", "inv": []any{map[string]any{"comp": []any{seriesClassic()}}},
			"mp": []any{map[string]any{"ct": "multipart/mixed", "part": "TEXT", "mp": []any{
				map[string]any{"ct": "text/plain", "part": "1", "content": "Ordre du jour"},
				map[string]any{"ct": "application/pdf", "part": "2", "cd": "attachment", "filename": "plan.pdf"}}}}}}})})
	e, err := s.Event(ctxSession, "500-499", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EditEvent(ctxSession, *e); err != nil {
		t.Fatal(err)
	}
	m := f.last("ModifyAppointment").Body["m"].(map[string]any)
	if got := mustJSON(t, m["attach"]); got != `{"mp":[{"mid":"500-499","part":"2"}]}` {
		t.Errorf("%s", got)
	}
}

// On a shared calendar, sending back the local folder amounts to a move, and Zimbra no longer
// notifies.
func TestEditWithoutChangeCalendar(t *testing.T) {
	s, f := mountCalendar(t, map[string]map[string]any{"500-499": seriesClassic()})
	e, _ := s.Event(ctxSession, "500-499", "")
	e.CalendarID, e.SameCalendar = "300", true
	if err := s.EditEvent(ctxSession, *e); err != nil {
		t.Fatal(err)
	}
	if m := f.last("ModifyAppointment").Body["m"].(map[string]any); m["l"] != nil {
		t.Errorf("%v", m["l"])
	}
	e.SameCalendar = false
	if err := s.EditEvent(ctxSession, *e); err != nil {
		t.Fatal(err)
	}
	if m := f.last("ModifyAppointment").Body["m"].(map[string]any); m["l"] != "300" {
		t.Errorf("changer d'agenda doit le dire : %v", m["l"])
	}
}

// A record may give its duration instead of its end, and a reminder may be counted in weeks.
func TestDurationsCard(t *testing.T) {
	comp := seriesClassic()
	delete(comp, "e")
	comp["dur"] = []any{map[string]any{"h": 2}}
	comp["alarm"] = []any{map[string]any{"trigger": []any{map[string]any{"rel": []any{map[string]any{"w": 1, "neg": 1}}}}}}
	s, _ := mountCalendar(t, map[string]map[string]any{"500-499": comp})
	e, err := s.Event(ctxSession, "500-499", "")
	if err != nil {
		t.Fatal(err)
	}
	if e.End.Sub(e.Start) != 2*time.Hour || e.Reminder != 7*24*60 {
		t.Errorf("%v %v %d", e.Start, e.End, e.Reminder)
	}
}

// A notebook filed under Contacts or under a folder must be visible.
func TestSubAddressBooks(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetFolder": fixed(map[string]any{"folder": []any{map[string]any{"id": "1", "folder": []any{
		map[string]any{"id": "7", "name": "Contacts", "view": "contact", "folder": []any{map[string]any{"id": "300", "name": "Clients", "view": "contact"}}},
		map[string]any{"id": "257", "name": "Projets", "folder": []any{map[string]any{"id": "301", "name": "Fournisseurs", "view": "contact"}}},
	}}}})})
	l, err := s.AddressBooks(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, c := range l {
		names[c.ID] = true
	}
	if !names["300"] || !names["301"] {
		t.Errorf("%+v", l)
	}
}

// Without a view, Zimbra creates a folder that no read by view returns.
func TestFolderWithItsView(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"CreateFolder": fixed(map[string]any{})})
	if err := s.CreateFolder(ctxSession, "Clients", "", ""); err != nil {
		t.Fatal(err)
	}
	if d := f.last("CreateFolder").Body["folder"].(map[string]any); d["view"] != "message" {
		t.Errorf("%v", d)
	}
}

func TestTagWithComma(t *testing.T) {
	got := namesTags(`Un\, deux,Trois`)
	if !reflect.DeepEqual(got, []string{"Un, deux", "Trois"}) {
		t.Errorf("%q", got)
	}
}

func TestShareAccountRemote(t *testing.T) {
	root := &folderZ{Link: []folderZ{{ID: "400", Name: "Accueil", View: "message", ZID: "abc", RID: 2, Owner: "a@exemple.test", Perm: "rw"}}}
	l := sharesMounted(nil, root, isMailItem)
	if len(l) != 1 || l[0].Remote != "abc:2" {
		t.Errorf("%+v", l)
	}
}

// A reply as Classic's menus offer it: silent (updateOrganizer=0, no message), or with a note to
// the organizer, sent as <m> with the server's kind of subject; a silent reply drops the note.
func TestRespondWithNote(t *testing.T) {
	invite := seriesClassic()
	invite["isOrg"] = false
	invite["or"] = []any{map[string]any{"a": "orga@exemple.test", "d": "Orga"}}
	s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "SendInviteReply": fixed(map[string]any{}),
		"GetMsg": fixed(map[string]any{"m": []any{map[string]any{"id": "500-499", "inv": []any{map[string]any{"comp": []any{invite}}}}}})})
	if err := s.RespondInvitation(ctxSession, "500-499", "", "DECLINE", mail.InviteReply{Silent: true, Note: "pas envoyé"}); err != nil {
		t.Fatal(err)
	}
	r := f.last("SendInviteReply").Body
	if _, has := r["m"]; has || r["updateOrganizer"] != float64(0) {
		t.Errorf("silencieuse : %v", r)
	}
	if err := s.RespondInvitation(ctxSession, "500-499", "", "TENTATIVE", mail.InviteReply{Note: "  Je confirme <jeudi>.\nÀ bientôt  "}); err != nil {
		t.Fatal(err)
	}
	r = f.last("SendInviteReply").Body
	m, _ := r["m"].(map[string]any)
	got := mustJSON(t, m)
	want := mustJSON(t, map[string]any{"e": []any{map[string]any{"a": "orga@exemple.test", "p": "Orga", "t": "t"}}, "su": content{"À confirmer : Comité"},
		"mp": []any{map[string]any{"ct": "multipart/alternative", "mp": []any{
			map[string]any{"ct": "text/plain", "content": content{"Je confirme <jeudi>.\nÀ bientôt"}},
			map[string]any{"ct": "text/html", "content": content{"<html><body>Je confirme &lt;jeudi&gt;.<br>À bientôt</body></html>"}}}}}})
	if r["updateOrganizer"] != float64(1) || r["verb"] != "TENTATIVE" || got != want {
		t.Errorf("avec un mot :\n%s\nattendu :\n%s", got, want)
	}
	// Without a note, the server writes the message, as before.
	if err := s.RespondInvitation(ctxSession, "500-499", "", "ACCEPT", mail.InviteReply{Note: "   "}); err != nil {
		t.Fatal(err)
	}
	if _, has := f.last("SendInviteReply").Body["m"]; has {
		t.Error("un mot vide ne remplace pas le message du serveur")
	}
}
