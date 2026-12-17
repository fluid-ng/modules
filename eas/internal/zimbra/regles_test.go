package zimbra

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// What GetFilterRules returns for a rule written by the Classic client.
const ruleClassic = `{"name":"Compta","active":true,"filterTests":[{"condition":"allof",
 "addressTest":[{"header":"from","part":"all","stringComparison":"contains","value":"compta@","index":0}],
 "headerTest":[{"header":"subject","stringComparison":"is","value":"Facture","negative":true,"index":1}],
 "attachmentTest":[{"index":2}],
 "sizeTest":[{"numberComparison":"over","s":"5M","index":3}]}],
 "filterActions":[{"actionFileInto":[{"folderPath":"/Inbox/Compta","index":0}],
 "actionTag":[{"tagName":"Finance","index":1}],
 "actionFlag":[{"flagName":"flagged","index":2},{"flagName":"read","index":3}],
 "actionStop":[{"index":4}]}]}`

func fromJSON(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestReadRuleClassic(t *testing.T) {
	got := readRule(fromJSON(t, ruleClassic))
	expected := mail.Rule{Name: "Compta", Active: true, All: true, Conditions: []mail.Condition{
		{Field: mail.FieldFrom, Comparison: mail.CompContains, Value: "compta@"},
		{Field: mail.FieldSubject, Comparison: mail.CompIs, Except: true, Value: "Facture"},
		{Field: mail.FieldAttachment, Comparison: mail.CompExists},
		{Field: mail.FieldSize, Comparison: mail.CompPlus, Value: "5M"}},
		Folder: "/Inbox/Compta", Tag: "Finance", Flagged: true, Read: true, Stop: true}
	if !reflect.DeepEqual(got, expected) {
		t.Errorf("\n%+v\n%+v", got, expected)
	}
}

// Everything the screen can express must come back identical after a round trip to Zimbra.
func TestRuleRoundTrip(t *testing.T) {
	for _, r := range []mail.Rule{
		{Name: "Une", Active: true, Conditions: []mail.Condition{{Field: mail.FieldToOrCc, Comparison: mail.CompPattern, Value: "*@x.fr"}}, Read: true},
		{Name: "Deux", All: true, Conditions: []mail.Condition{
			{Field: mail.FieldHeader, Header: "List-Id", Comparison: mail.CompContains, Value: "x"},
			{Field: mail.FieldBody, Comparison: mail.CompContains, Except: true, Value: "y"},
			{Field: mail.FieldAttachment, Comparison: mail.CompExists, Except: true},
			{Field: mail.FieldSize, Comparison: mail.CompMinus, Value: "500K"}}, Delete: true, Stop: true},
		{Name: "Trois", Active: true, Conditions: []mail.Condition{{Field: mail.FieldCc, Comparison: mail.CompIs, Value: "a@x.fr"}},
			Redirect: "b@x.fr", Keep: true, Folder: "/Projets/Clients", Tag: "Finance", Flagged: true},
	} {
		// Through JSON, as on the network: numbers and lists change type.
		b, err := json.Marshal(writeRule(r))
		if err != nil {
			t.Fatal(err)
		}
		if got := readRule(fromJSON(t, string(b))); !reflect.DeepEqual(got, r) {
			t.Errorf("%s\n%+v\n%+v", b, got, r)
		}
	}
}

// What the screen cannot represent must above all not present itself there as editable.
func TestRuleAdvanced(t *testing.T) {
	tests := `"filterTests":[{"condition":"anyof","headerTest":[{"header":"subject","stringComparison":"contains","value":"x"}]}]`
	actions := `"filterActions":[{"actionKeep":[{}]}]`
	for name, z := range map[string]string{
		"test inconnu":    `{"name":"A","filterTests":[{"twitterTest":[{}]}],` + actions + `}`,
		"action inconnue": `{"name":"A",` + tests + `,"filterActions":[{"actionReply":[{"content":["x"]}]}]}`,
		"imbriquée":       `{"name":"A",` + tests + `,"nestedRule":{},` + actions + `}`,
		"variables":       `{"name":"A",` + tests + `,"filterVariables":[{}],` + actions + `}`,
		"comptage":        `{"name":"A","filterTests":[{"headerTest":[{"header":"subject","countComparison":"gt","value":"1"}]}],` + actions + `}`,
		"deux dossiers":   `{"name":"A",` + tests + `,"filterActions":[{"actionFileInto":[{"folderPath":"/a"},{"folderPath":"/b"}]}]}`,
		"copie":           `{"name":"A",` + tests + `,"filterActions":[{"actionFileInto":[{"folderPath":"/a","copy":true}]}]}`,
		"sans action":     `{"name":"A",` + tests + `}`,
	} {
		if !readRule(fromJSON(t, z)).Advanced {
			t.Errorf("%s : la règle doit être avancée", name)
		}
	}
	if readRule(fromJSON(t, ruleClassic)).Advanced {
		t.Error("une règle ordinaire n'est pas avancée")
	}
}

func listRules(z ...map[string]any) map[string]any {
	l := make([]any, len(z))
	for i, r := range z {
		l[i] = r
	}
	return map[string]any{"filterRules": []any{map[string]any{"filterRule": l}}}
}

func written(f *falseZimbra) []any {
	return f.last("ModifyFilterRules").Body["filterRules"].([]any)[0].(map[string]any)["filterRule"].([]any)
}

// Enabling or moving an advanced rule must not make it lose anything.
func TestAdvancedRuleComesBackIntact(t *testing.T) {
	advanced := `{"name":"Av","active":true,"filterTests":[{"dateTest":[{"d":"20261105"}]}],"filterActions":[{"actionNotify":[{"a":"x@x.fr"}]}]}`
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetFilterRules":    fixed(listRules(fromJSON(t, ruleClassic), fromJSON(t, advanced))),
		"ModifyFilterRules": fixed(map[string]any{}),
	})
	if err := s.ActivateRule(ctxSession, mail.Incoming, "Av", false); err != nil {
		t.Fatal(err)
	}
	r := written(f)[1].(map[string]any)
	if r["active"] != false || !strings.Contains(mustJSON(t, r), `"actionNotify"`) || !strings.Contains(mustJSON(t, r), `"dateTest"`) {
		t.Errorf("%v", r)
	}
	if err := s.MoveRule(ctxSession, mail.Incoming, "Av", -1); err != nil {
		t.Fatal(err)
	}
	if l := written(f); l[0].(map[string]any)["name"] != "Av" || l[1].(map[string]any)["name"] != "Compta" {
		t.Errorf("%v", l)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSaveRule(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetFilterRules":    fixed(listRules(map[string]any{"name": "A"}, map[string]any{"name": "B"}, map[string]any{"name": "C"})),
		"ModifyFilterRules": fixed(map[string]any{}),
	})
	r := mail.Rule{Name: "B2", Active: true, Conditions: []mail.Condition{{Field: mail.FieldFrom, Comparison: mail.CompIs, Value: "x"}}, Read: true}
	if err := s.SaveRule(ctxSession, mail.Incoming, "B", r); err != nil {
		t.Fatal(err)
	}
	if l := written(f); len(l) != 3 || l[1].(map[string]any)["name"] != "B2" {
		t.Errorf("une règle modifiée garde son rang : %v", l)
	}
	if err := s.SaveRule(ctxSession, mail.Incoming, "", mail.Rule{Name: "c"}); err != mail.ErrExistsAlready {
		t.Errorf("nom pris : %v", err)
	}
	if err := s.SaveRule(ctxSession, mail.Incoming, "Disparue", mail.Rule{Name: "D"}); err != mail.ErrNotFound {
		t.Errorf("règle disparue : %v", err)
	}
}

// A rule from the Zimbra round trip must never overwrite its neighbor if one overruns the list.
func TestMoveRuleToEdges(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetFilterRules":    fixed(listRules(map[string]any{"name": "A"}, map[string]any{"name": "B"})),
		"ModifyFilterRules": fixed(map[string]any{}),
	})
	if err := s.MoveRule(ctxSession, mail.Incoming, "A", -1); err != nil {
		t.Fatal(err)
	}
	for _, n := range f.names() {
		if n == "ModifyFilterRules" {
			t.Error("rien à écrire au bord de la liste")
		}
	}
}

// A rule files by the real path, not by the displayed name.
func TestPathOfFolders(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{
		"GetFolder": fixed(map[string]any{"folder": []any{map[string]any{"id": "1", "name": "USER_ROOT", "folder": []any{
			map[string]any{"id": "2", "name": "Inbox", "view": "message", "folder": []any{map[string]any{"id": "300", "name": "Clients", "view": "message"}}},
			map[string]any{"id": "257", "name": "Projets", "view": "message", "folder": []any{map[string]any{"id": "258", "name": "2026", "view": "message"}}},
		}}}}),
		"GetTag": fixed(map[string]any{}),
	})
	l, err := s.Folders(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]string{}
	for _, d := range l {
		paths[d.ID] = d.Path
	}
	for id, expected := range map[string]string{"2": "/Inbox", "300": "/Inbox/Clients", "257": "/Projets", "258": "/Projets/2026"} {
		if paths[id] != expected {
			t.Errorf("%s : %q, attendu %q", id, paths[id], expected)
		}
	}
}

// A calendar in the trash remains restorable, but is no longer active. So is a notebook.
func TestCalendarsAndAddressBooksTrashed(t *testing.T) {
	tree := func(view string) any {
		return map[string]any{"folder": []any{map[string]any{"id": "1", "name": "USER_ROOT", "folder": []any{
			map[string]any{"id": "3", "name": "Trash", "view": "message", "folder": []any{map[string]any{"id": "300", "name": "Ancien", "view": view}}},
			map[string]any{"id": "301", "name": "Actuel", "view": view},
		}}}}
	}
	s, _ := mount(t, map[string]func(map[string]any) any{"GetFolder": func(c map[string]any) any { return tree(c["view"].(string)) }})
	calendars, err := s.Calendars(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	addressBooks, err := s.AddressBooks(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	for name, l := range map[string][]mail.Folder{"agendas": calendars, "carnets": addressBooks} {
		state := map[string]bool{}
		for _, f := range l {
			if f.ID == "300" || f.ID == "301" {
				state[f.ID] = f.Trash
			}
		}
		if v, ok := state["300"]; !ok || !v {
			t.Errorf("%s : l'élément jeté doit être marqué : %v", name, l)
		}
		if v, ok := state["301"]; !ok || v {
			t.Errorf("%s : l'élément actif ne doit pas l'être : %v", name, l)
		}
	}
}

// Every condition the screen offers must survive the trip to the server and back, as JSON.
func TestEveryConditionRoundTrips(t *testing.T) {
	conditions := []mail.Condition{
		{Field: mail.FieldFrom, Comparison: mail.CompIs, Value: "a@x.fr", LetterCase: true},
		{Field: mail.FieldFrom, Comparison: mail.CompContains, Value: "exemple.fr", Part: mail.PartDomain, Except: true},
		{Field: mail.FieldTo, Comparison: mail.CompPattern, Value: "ad*", Part: mail.PartLocal},
		{Field: mail.FieldBcc, Comparison: mail.CompIs, Value: "b@x.fr"},
		{Field: mail.FieldToOrCc, Comparison: mail.CompContains, Value: "c"},
		{Field: mail.FieldSubject, Comparison: mail.CompPattern, Value: "[x]*", LetterCase: true},
		{Field: mail.FieldSubject, Comparison: mail.CompExists, Except: true},
		{Field: mail.FieldHeader, Header: "List-Id", Comparison: mail.CompExists},
		{Field: mail.FieldHeader, Header: "X-Spam", Comparison: mail.CompIs, Value: "yes", Except: true},
		{Field: mail.FieldBody, Comparison: mail.CompContains, Value: "Bonjour", LetterCase: true},
		{Field: mail.FieldAttachment, Comparison: mail.CompExists},
		{Field: mail.FieldSize, Comparison: mail.CompPlus, Value: "5M", Except: true},
		{Field: mail.FieldDate, Comparison: mail.CompBefore, Value: "2026-03-29"},
		{Field: mail.FieldDate, Comparison: mail.CompAfter, Value: "2026-12-31", Except: true},
		{Field: mail.FieldReceipt, Comparison: mail.CompExists, Except: true},
		{Field: mail.FieldAddressBook, Header: mail.FieldFrom, Comparison: mail.CompContacts},
		{Field: mail.FieldAddressBook, Header: mail.FieldToOrCc, Comparison: mail.CompMe, Except: true},
		{Field: mail.FieldAddressBook, Header: mail.FieldCc, Comparison: mail.CompFrequent},
		{Field: mail.FieldInvitation, Comparison: mail.CompRequest},
		{Field: mail.FieldInvitation, Comparison: mail.CompResponse, Except: true},
		{Field: mail.FieldExchange, Comparison: mail.CompLance},
		{Field: mail.FieldExchange, Comparison: mail.CompParticipates, Except: true},
		{Field: mail.FieldExchange, Comparison: mail.CompBulk},
		{Field: mail.FieldExchange, Comparison: mail.CompList, Except: true},
		{Field: mail.FieldExchange, Comparison: mail.CompHigh},
		{Field: mail.FieldExchange, Comparison: mail.CompNormal},
		{Field: mail.FieldExchange, Comparison: mail.CompLow},
		{Field: mail.FieldExchange, Comparison: mail.CompFlagged, Except: true},
		{Field: mail.FieldExchange, Comparison: mail.CompRead},
		{Field: mail.FieldExchange, Comparison: mail.CompHighPriority},
	}
	r := mail.Rule{Name: "Tout", Active: true, Conditions: conditions, HighPriority: true, Read: true}
	b, err := json.Marshal(writeRule(r))
	if err != nil {
		t.Fatal(err)
	}
	got := readRule(fromJSON(t, string(b)))
	if got.Advanced {
		t.Fatalf("advanced: %v", got.Unknown)
	}
	if len(got.Conditions) != len(conditions) {
		t.Fatalf("%d conditions", len(got.Conditions))
	}
	for i, c := range conditions {
		if got.Conditions[i] != c {
			t.Errorf("%d\nsent %+v\ngot  %+v", i, c, got.Conditions[i])
		}
	}
	if !got.HighPriority || !got.Read {
		t.Errorf("%+v", got)
	}
}

// What the server answers has its own forms: a date at its midnight, a method as {_content}.
func TestConditionsAsTheServerWritesThem(t *testing.T) {
	got := readRule(fromJSON(t, `{"name":"A","filterTests":[{"condition":"anyof",
	 "dateTest":[{"dateComparison":"before","d":1791500400,"index":0}],
	 "inviteTest":[{"method":[{"_content":"anyreply"}],"index":1}],
	 "mimeHeaderTest":[{"header":"Content-Type","stringComparison":"contains","value":"message/disposition-notification","index":2}]}],
	 "filterActions":[{"actionKeep":[{"index":0}]}]}`))
	if got.Advanced {
		t.Fatalf("%+v", got)
	}
	if got.Conditions[0].Value != "2026-10-09" || got.Conditions[0].Comparison != mail.CompBefore {
		t.Errorf("midnight in Paris is the day before in UTC: %+v", got.Conditions[0])
	}
	if got.Conditions[1].Field != mail.FieldInvitation || got.Conditions[1].Comparison != mail.CompResponse {
		t.Errorf("%+v", got.Conditions[1])
	}
	if got.Conditions[2].Field != mail.FieldReceipt {
		t.Errorf("%+v", got.Conditions[2])
	}
}

func TestAdvancedRuleSaysWhy(t *testing.T) {
	got := readRule(fromJSON(t, `{"name":"A","filterTests":[{"twitterTest":[{}]}],"filterActions":[{"actionReply":[{}]}]}`))
	if !got.Advanced || len(got.Unknown) != 2 || got.Unknown[0] != "réponse automatique" || got.Unknown[1] != "réseau social" {
		t.Errorf("%+v", got)
	}
}

func TestOutgoingRulesHaveTheirOwnRequests(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetOutgoingFilterRules":    fixed(listRules(map[string]any{"name": "A", "active": true})),
		"ModifyOutgoingFilterRules": fixed(map[string]any{}),
		"ApplyOutgoingFilterRules":  fixed(map[string]any{"m": []any{map[string]any{"ids": "1,2,3"}}}),
	})
	if err := s.ActivateRule(ctxSession, mail.Outgoing, "A", false); err != nil {
		t.Fatal(err)
	}
	if f.last("ModifyOutgoingFilterRules").Body == nil {
		t.Error("outgoing rules must not touch incoming ones")
	}
	n, err := s.ApplyRule(ctxSession, mail.Outgoing, "A", "5")
	if err != nil || n != 3 {
		t.Errorf("%d, %v", n, err)
	}
	if q := f.last("ApplyOutgoingFilterRules").Body["query"].(map[string]any)["_content"]; q != `inid:"5"` {
		t.Errorf("%v", q)
	}
}
