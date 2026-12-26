// SPDX-License-Identifier: AGPL-3.0-or-later

package dialect

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

type certInfo struct {
	Fingerprint string    `json:"fingerprint" former:"empreinte"`
	NotAfter    time.Time `json:"not_after" former:"fin"`
	Names       []string  `json:"names,omitempty" former:"noms"`
}

type embedded struct {
	certInfo
	InService bool `json:"in_service" former:"en_service"`
}

type step struct {
	Command string `json:"command" former:"commande"`
	End     string `json:"end" former:"fin"` // the same former name as certInfo.NotAfter, on another struct
}

type rollback struct {
	To string `json:"to" former:"vers" values:"previous=precedent,self-signed=auto-signe"`
	OK bool   `json:"ok"`
}

type reply struct {
	OK       bool                `json:"ok"`
	Error    string              `json:"error,omitempty" former:"erreur"`
	Steps    []step              `json:"steps,omitempty" former:"etapes"`
	Rollback *rollback           `json:"rollback,omitempty" former:"retour"`
	Previous []certInfo          `json:"previous,omitempty" former:"precedents"`
	ByName   map[string]embedded `json:"by_name,omitempty" former:"par_nom"`
	Free     any                 `json:"free,omitempty" former:"libre"`
}

var sample = `{"ok":true,"erreur":"non","etapes":[{"commande":"zmprov","fin":"x"}],"retour":{"vers":"precedent","ok":true},` +
	`"precedents":[{"empreinte":"ab","fin":"2026-01-02T03:04:05Z","noms":["a"]}],"par_nom":{"k":{"empreinte":"cd","en_service":true}},"libre":{"empreinte":"x"}}`

func TestFormerNamesAreReadAsPresentOnes(t *testing.T) {
	var r reply
	if err := Unmarshal([]byte(sample), &r, Both, true); err != nil {
		t.Fatal(err)
	}
	if r.Error != "non" || r.Steps[0].Command != "zmprov" || r.Steps[0].End != "x" || r.Rollback.To != "previous" ||
		r.Previous[0].Fingerprint != "ab" || r.Previous[0].NotAfter.Year() != 2026 || !r.ByName["k"].InService || r.ByName["k"].Fingerprint != "cd" {
		t.Fatalf("%+v", r)
	}
	// What is held in an interface is left as it is.
	if m, _ := r.Free.(map[string]any); m["empreinte"] != "x" {
		t.Errorf("free = %v", r.Free)
	}
}

func TestSameFormerNameOnTwoStructsGoesToTheirOwnField(t *testing.T) {
	var r reply
	if err := Unmarshal([]byte(`{"etapes":[{"fin":"e"}],"precedents":[{"fin":"2026-01-02T03:04:05Z"}]}`), &r, Both, true); err != nil {
		t.Fatal(err)
	}
	if r.Steps[0].End != "e" || r.Previous[0].NotAfter.IsZero() {
		t.Errorf("%+v", r)
	}
}

func TestPresentNamesAreReadToo(t *testing.T) {
	var r reply
	if err := Unmarshal([]byte(`{"ok":true,"error":"no","rollback":{"to":"previous","ok":true}}`), &r, Both, true); err != nil || r.Error != "no" || r.Rollback.To != "previous" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestBothNamesOfOneFieldAreRefused(t *testing.T) {
	var r reply
	err := Unmarshal([]byte(`{"error":"a","erreur":"b"}`), &r, Both, true)
	if err == nil || !strings.Contains(err.Error(), "both of its names") {
		t.Errorf("%v", err)
	}
}

func TestStrictRefusesAnUnknownField(t *testing.T) {
	var r reply
	if err := Unmarshal([]byte(`{"ok":true,"inconnu":1}`), &r, Both, true); err == nil {
		t.Error("an unknown field is refused when strict")
	}
	if err := Unmarshal([]byte(`{"ok":true,"inconnu":1}`), &r, Both, false); err != nil {
		t.Errorf("and ignored when not: %v", err)
	}
}

func TestFormerModeTakesOnlyFormerNames(t *testing.T) {
	var r reply
	if err := Unmarshal([]byte(sample), &r, Former, true); err != nil || r.Error != "non" {
		t.Fatalf("a former state is read: %v", err)
	}
	if err := Unmarshal([]byte(`{"ok":true,"error":"x"}`), &r, Former, true); err == nil {
		t.Error("a present name in a former state is a mistake")
	}
	if err := Unmarshal([]byte(`{"ok":true,"erreur":"x","retour":{"to":"previous"}}`), &r, Former, true); err == nil {
		t.Error("a present name at a depth is a mistake too")
	}
}

func TestPresentModeTakesOnlyPresentNames(t *testing.T) {
	var r reply
	if err := Unmarshal([]byte(`{"ok":true,"error":"x"}`), &r, Present, true); err != nil || r.Error != "x" {
		t.Fatalf("%v", err)
	}
	if err := Unmarshal([]byte(`{"ok":true,"erreur":"x"}`), &r, Present, true); err == nil {
		t.Error("a former name is an unknown field in a present state")
	}
	if err := Unmarshal([]byte(`{"ok":true,"error":"x","erreur":"y"}`), &r, Present, true); err == nil {
		t.Error("a mixed state is refused")
	}
}

func TestMarshalSpeaksTheLanguageOfThePeer(t *testing.T) {
	r := reply{OK: true, Error: "non", Steps: []step{{Command: "c", End: "e"}}, Rollback: &rollback{To: "previous", OK: true},
		Previous: []certInfo{{Fingerprint: "ab", NotAfter: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}}}
	b, err := Marshal(r, false)
	if err != nil || !strings.Contains(string(b), `"error":"non"`) || !strings.Contains(string(b), `"to":"previous"`) {
		t.Fatalf("%s %v", b, err)
	}
	b, err = Marshal(r, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"erreur":"non"`, `"etapes"`, `"commande":"c"`, `"fin":"e"`, `"retour"`, `"vers":"precedent"`, `"precedents"`, `"empreinte":"ab"`, `"fin":"2026-01-02T03:04:05Z"`, `"ok":true`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("missing %s in %s", want, b)
		}
	}
	for _, not := range []string{`"error"`, `"steps"`, `"rollback"`, `"to"`, `"not_after"`} {
		if strings.Contains(string(b), not) {
			t.Errorf("%s left in %s", not, b)
		}
	}
	// A reader of the former names takes it back to the same value.
	var back reply
	if err := Unmarshal(b, &back, Former, true); err != nil {
		t.Fatal(err)
	}
	b2, _ := Marshal(back, false)
	b1, _ := Marshal(r, false)
	if string(b1) != string(b2) {
		t.Errorf("round trip:\n%s\n%s", b1, b2)
	}
}

func TestSpeaks(t *testing.T) {
	if !Speaks([]byte(`{"retour":{"ok":true}}`), reply{}) || !Speaks([]byte(`{"etapes":[{"commande":"x"}]}`), reply{}) {
		t.Error("a former name is spoken")
	}
	if Speaks([]byte(`{"error":"x","steps":[{"command":"x"}]}`), reply{}) || Speaks([]byte(`{"ok":true}`), reply{}) {
		t.Error("present names, or names that did not change, are not")
	}
}

func TestEmbeddedStructsAreFlattened(t *testing.T) {
	var e embedded
	if err := Unmarshal([]byte(`{"empreinte":"x","fin":"2026-01-02T03:04:05Z","en_service":true}`), &e, Both, true); err != nil || e.Fingerprint != "x" || !e.InService || e.NotAfter.IsZero() {
		t.Fatalf("%+v %v", e, err)
	}
	b, _ := Marshal(e, true)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m["empreinte"] != "x" || m["en_service"] != true {
		t.Errorf("%s", b)
	}
}

func TestTrailingDataAndNonPointers(t *testing.T) {
	var r reply
	if err := Unmarshal([]byte(`{"ok":true} {"ok":false}`), &r, Both, true); err == nil {
		t.Error("data after the value is refused")
	}
	if err := Unmarshal([]byte(`{}`), r, Both, true); err == nil {
		t.Error("a value that is not a pointer is refused")
	}
}

type withVocab struct {
	Env  string `json:"environment" former:"environnement" vocab:"testenv"`
	Same string `json:"mode" vocab:"testmode"`
}

func TestVocabularyWordsFollowTheNames(t *testing.T) {
	Vocabulary("testenv", map[string]string{"staging": "essai"})
	Vocabulary("testmode", map[string]string{"automatic": "automatique"})
	var v withVocab
	if err := Unmarshal([]byte(`{"environnement":"essai","mode":"automatique"}`), &v, Both, true); err != nil || v.Env != "staging" || v.Same != "automatic" {
		t.Fatalf("%+v %v", v, err)
	}
	// The present names bring present words: nothing is mapped.
	if err := Unmarshal([]byte(`{"environment":"staging","mode":"automatic"}`), &v, Both, true); err != nil || v.Env != "staging" || v.Same != "automatic" {
		t.Fatalf("%+v %v", v, err)
	}
	b, err := Marshal(v, true)
	if err != nil || string(b) != `{"environnement":"essai","mode":"automatique"}` {
		t.Errorf("%s %v", b, err)
	}
	if PresentWord("testenv", "essai") != "staging" || PresentWord("testenv", "staging") != "staging" || PresentWord("testenv", "x") != "x" ||
		FormerWord("testenv", "staging") != "essai" || FormerWord("testenv", "x") != "x" {
		t.Error("words of a vocabulary")
	}
}
