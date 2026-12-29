// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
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
	if !got.Advanced || len(got.Unknown) != 2 || got.Unknown[0] != mail.UnknownReply || got.Unknown[1] != "social network" {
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
	n, err := s.ApplyRule(ctxSession, mail.Outgoing, "A", []string{"7", "8", "9"})
	if err != nil || n != 3 {
		t.Errorf("%d, %v", n, err)
	}
	if m := f.last("ApplyOutgoingFilterRules").Body["m"].(map[string]any)["ids"]; m != "7,8,9" {
		t.Errorf("%v", m)
	}
}

// A rule runs on the messages named, never on a query: only the account's own message numbers go,
// and nothing is asked otherwise; no message, no request.
func TestApplyRuleTakesOwnMessages(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"ApplyFilterRules": fixed(map[string]any{"m": []any{map[string]any{"ids": "1"}}}),
	})
	if n, err := s.ApplyRule(ctxSession, mail.Incoming, "A", []string{"2", "31"}); err != nil || n != 1 {
		t.Errorf("%d, %v", n, err)
	}
	b := f.last("ApplyFilterRules").Body
	if _, ok := b["query"]; ok || b["m"].(map[string]any)["ids"] != "2,31" || mustJSON(t, b["filterRules"]) != `[{"filterRule":[{"name":"A"}]}]` {
		t.Errorf("%v", b)
	}
	f.mu.Lock()
	asked := len(f.queries)
	f.mu.Unlock()
	if n, err := s.ApplyRule(ctxSession, mail.Incoming, "A", nil); err != nil || n != 0 {
		t.Errorf("rien : %d, %v", n, err)
	}
	for _, id := range []string{"", "8b3c1d2e-0000-4000-8000-123456789abc:257", "2,3", "2 3", "-2", strings.Repeat("9", 11)} {
		if _, err := s.ApplyRule(ctxSession, mail.Incoming, "A", []string{"2", id}); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("%q: %v", id, err)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queries) != asked {
		t.Errorf("asked anyway: %d", len(f.queries)-asked)
	}
}

// A folder's messages, by identifier, the most recent first; the next page after the last one
// listed and its date, as Classic's cursor; the folder and the position checked before anything.
func TestFolderMessages(t *testing.T) {
	more := true
	s, f := mount(t, map[string]func(map[string]any) any{
		"Search": func(map[string]any) any {
			return map[string]any{"hit": []any{map[string]any{"id": "31", "sf": "1793869200000"}, map[string]any{"id": "30", "sf": "1793865600000"}}, "more": more}
		},
	})
	ids, next, err := s.FolderMessages(ctxSession, "257", "", 2)
	if err != nil || !slices.Equal(ids, []string{"31", "30"}) || next != "30:1793865600000" {
		t.Errorf("%v %q %v", ids, next, err)
	}
	b := f.last("Search").Body
	if b["query"] != `inid:"257"` || b["types"] != "message" || b["sortBy"] != "dateDesc" || b["resultMode"] != "IDS" || b["limit"] != float64(2) || b["cursor"] != nil {
		t.Errorf("%v", b)
	}
	more = false
	ids, next, err = s.FolderMessages(ctxSession, "257", "30:1793865600000", 2)
	if err != nil || len(ids) != 2 || next != "" {
		t.Errorf("la fin : %v %q %v", ids, next, err)
	}
	if c := mustJSON(t, f.last("Search").Body["cursor"]); c != `{"id":"30","sortVal":"1793865600000"}` {
		t.Errorf("curseur : %s", c)
	}
	f.mu.Lock()
	asked := len(f.queries)
	f.mu.Unlock()
	for _, c := range [][2]string{{`2" OR in:"5`, ""}, {"", ""}, {"257", "30"}, {"257", "30:"}, {"257", ":1"}, {"257", "a:1"}, {"257", "30:1 OR x"}, {"257", "30:-1"}} {
		if _, _, err := s.FolderMessages(ctxSession, c[0], c[1], 2); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("%q: %v", c, err)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queries) != asked {
		t.Errorf("asked anyway: %d", len(f.queries)-asked)
	}
}

// A position the server would send unreadable stops the listing, rather than starting over; more
// announced without a message ends it.
func TestFolderMessagesUnreadablePosition(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{
		"Search": fixed(map[string]any{"hit": []any{map[string]any{"id": "31"}}, "more": true}),
	})
	if _, _, err := s.FolderMessages(ctxSession, "2", "", 1); err == nil || errors.Is(err, mail.ErrNotFound) {
		t.Errorf("%v", err)
	}
	s, _ = mount(t, map[string]func(map[string]any) any{"Search": fixed(map[string]any{"more": true})})
	if ids, next, err := s.FolderMessages(ctxSession, "2", "", 1); err != nil || len(ids) != 0 || next != "" {
		t.Errorf("%v %q %v", ids, next, err)
	}
}

// zimbraFilterBatchSize read on the account, written as a string; unsaid, the default of the
// class of service.
func TestFilterBatch(t *testing.T) {
	for v, want := range map[any]int{"500": 500, nil: 10000, "0": 10000} {
		attrs := map[string]any{}
		if v != nil {
			attrs["zimbraFilterBatchSize"] = v
		}
		s, _ := mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(map[string]any{"attrs": map[string]any{"_attrs": attrs}})})
		if n, err := s.FilterBatch(ctxSession); err != nil || n != want {
			t.Errorf("%v : %d %v", v, n, err)
		}
	}
}

// A folder's messages are counted, its subfolders apart.
func TestFoldersCount(t *testing.T) {
	tree := map[string]any{"folder": []any{map[string]any{"id": "1", "name": "USER_ROOT", "folder": []any{
		map[string]any{"id": "2", "name": "Inbox", "view": "message", "n": 40, "folder": []any{
			map[string]any{"id": "260", "name": "Clients", "view": "message", "n": "7"},
		}},
		map[string]any{"id": "5", "name": "Sent", "view": "message", "n": 12},
		map[string]any{"id": "300", "name": "Archives", "view": "message", "n": 3},
		map[string]any{"id": "257", "name": "Projets", "view": "message"},
	}}}}
	s, _ := mount(t, map[string]func(map[string]any) any{"GetFolder": fixed(tree), "GetTag": fixed(map[string]any{})})
	l, err := s.Folders(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, d := range l {
		got[d.ID] = d.Count
	}
	if want := map[string]int{"2": 40, "260": 7, "5": 12, "300": 3, "257": 0, "flag": 0, "6": 0, "4": 0, "3": 0}; !maps.Equal(got, want) {
		t.Errorf("%v, attendu %v", got, want)
	}
}

// An advanced rule that discards says so, wherever the deletion lies: on a message already
// received, it is for good.
func TestAdvancedRuleDiscards(t *testing.T) {
	for raw, want := range map[string]bool{
		`{"name":"A","filterTests":[{"twitterTest":[{}]}],"filterActions":[{"actionDiscard":[{}]}]}`:                                        true,
		`{"name":"A","filterTests":[{"twitterTest":[{}]}],"filterActions":[{"actionTag":[{"tagName":"x"}]}]}`:                               false,
		`{"name":"A","filterTests":[{"anyof":true}],"filterActions":[{}],"nestedRule":{"filterActions":[{"actionDiscard":[{"index":0}]}]}}`: true,
		`{"name":"A","filterTests":[],"filterActions":[{"actionDiscard":[{}]}, {"actionStop":[{}]}]}`:                                       true,
	} {
		if got := readRule(fromJSON(t, raw)); !got.Advanced || got.Delete != want {
			t.Errorf("%s : %+v", raw, got)
		}
	}
}

// pageRules lit les règles comme une page, et rend le contexte d'un geste sur celle de rang i : ce que la page a lu en est l'empreinte.
func pageRules(t *testing.T, s *Store, i int) (mail.Rule, context.Context) {
	t.Helper()
	rules, err := s.Rules(ctxSession, mail.Incoming)
	if err != nil || len(rules) <= i || rules[i].Print == "" {
		t.Fatalf("règles lues : %+v, %v", rules, err)
	}
	return rules[i], mail.WithRulesSeen(ctxSession, mail.RulesSeen{Print: rules[i].Print})
}

func ruleNamed2(name, word string) map[string]any {
	var z map[string]any
	if err := json.Unmarshal([]byte(`{"name":"`+name+`","active":true,"filterTests":[{"condition":"allof","headerTest":[{"header":"subject","stringComparison":"contains","value":"`+word+`","index":0}]}],"filterActions":[{"actionStop":[{"index":0}]}]}`), &z); err != nil {
		panic(err)
	}
	return z
}

// Zimbra garde deux règles de même nom : le geste vise celle que la page montrait, pas la première qui porte ce nom.
func TestAGestureLandsOnTheRuleShownNotOnItsName(t *testing.T) {
	gestures := map[string]func(s *Store, ctx context.Context) error{
		"supprimer": func(s *Store, ctx context.Context) error { return s.DeleteRule(ctx, mail.Incoming, "Doublon") },
		"éteindre":  func(s *Store, ctx context.Context) error { return s.ActivateRule(ctx, mail.Incoming, "Doublon", false) },
		"monter":    func(s *Store, ctx context.Context) error { return s.MoveRule(ctx, mail.Incoming, "Doublon", -1) },
		"modifier": func(s *Store, ctx context.Context) error {
			return s.SaveRule(ctx, mail.Incoming, "Doublon", mail.Rule{Name: "Doublon", Active: true, Read: true,
				Conditions: []mail.Condition{{Field: mail.FieldSubject, Comparison: mail.CompContains, Value: "trois"}}})
		},
	}
	for name, do := range gestures {
		t.Run(name, func(t *testing.T) {
			first, second := ruleNamed2("Doublon", "un"), ruleNamed2("Doublon", "deux")
			s, f := mount(t, map[string]func(map[string]any) any{
				"GetFilterRules":    fixed(listRules(first, second)),
				"ModifyFilterRules": fixed(map[string]any{}),
			})
			_, ctx := pageRules(t, s, 1) // la page montrait la seconde
			if err := do(s, ctx); err != nil {
				t.Fatal(err)
			}
			l := written(f)
			value := func(r any) string {
				return r.(map[string]any)["filterTests"].([]any)[0].(map[string]any)["headerTest"].([]any)[0].(map[string]any)["value"].(string)
			}
			switch name {
			case "supprimer":
				if len(l) != 1 || value(l[0]) != "un" {
					t.Errorf("la première reste, seule la seconde part : %v", l)
				}
			case "éteindre":
				if l[0].(map[string]any)["active"] != true || l[1].(map[string]any)["active"] != false {
					t.Errorf("seule la seconde est éteinte : %v", l)
				}
			case "monter":
				if value(l[0]) != "deux" || value(l[1]) != "un" {
					t.Errorf("la seconde monte : %v", l)
				}
			case "modifier":
				if value(l[0]) != "un" || value(l[1]) != "trois" {
					t.Errorf("la seconde est remplacée, la première non : %v", l)
				}
			}
		})
	}
}

// Une règle changée ailleurs depuis la page n'est plus celle que la page montrait : le geste est refusé, rien n'est écrit.
func TestAGestureOnARuleChangedElsewhereIsRefused(t *testing.T) {
	for name, do := range map[string]func(s *Store, ctx context.Context) error{
		"supprimer": func(s *Store, ctx context.Context) error { return s.DeleteRule(ctx, mail.Incoming, "Compta") },
		"éteindre":  func(s *Store, ctx context.Context) error { return s.ActivateRule(ctx, mail.Incoming, "Compta", false) },
		"monter":    func(s *Store, ctx context.Context) error { return s.MoveRule(ctx, mail.Incoming, "Compta", -1) },
		"modifier": func(s *Store, ctx context.Context) error {
			return s.SaveRule(ctx, mail.Incoming, "Compta", mail.Rule{Name: "Compta", Active: true, Read: true,
				Conditions: []mail.Condition{{Field: mail.FieldSubject, Comparison: mail.CompContains, Value: "x"}}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			current := listRules(ruleNamed2("Autre", "z"), ruleNamed2("Compta", "avant"))
			s, f := mount(t, map[string]func(map[string]any) any{
				"GetFilterRules":    func(map[string]any) any { return current },
				"ModifyFilterRules": fixed(map[string]any{}),
			})
			_, ctx := pageRules(t, s, 1)
			current = listRules(ruleNamed2("Autre", "z"), ruleNamed2("Compta", "apres")) // un autre client l'a changée
			if err := do(s, ctx); !errors.Is(err, mail.ErrRulesChanged) {
				t.Errorf("geste : %v, attendu ErrRulesChanged", err)
			}
			if slices.Contains(f.names(), "ModifyFilterRules") {
				t.Error("une écriture est partie")
			}
		})
	}
}

// Sans empreinte (un appel sans page), le geste vise la première qui porte le nom, et elle seule.
func TestWithoutAPrintTheFirstOfTheNameGoesAlone(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetFilterRules":    fixed(listRules(ruleNamed2("Doublon", "un"), ruleNamed2("Doublon", "deux"))),
		"ModifyFilterRules": fixed(map[string]any{}),
	})
	if err := s.DeleteRule(ctxSession, mail.Incoming, "Doublon"); err != nil {
		t.Fatal(err)
	}
	if l := written(f); len(l) != 1 || l[0].(map[string]any)["filterTests"].([]any)[0].(map[string]any)["headerTest"].([]any)[0].(map[string]any)["value"] != "deux" {
		t.Errorf("seule la première part : %v", l)
	}
}
