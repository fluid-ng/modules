// SPDX-License-Identifier: AGPL-3.0-or-later

package i18n

import (
	"context"
	"encoding/json"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

func withTable(t *testing.T, code string, table map[string]string) {
	t.Helper()
	old, had := langs[code]
	langs[code] = &Lang{code: code, table: table}
	t.Cleanup(func() {
		if had {
			langs[code] = old
		} else {
			delete(langs, code)
		}
	})
}

func TestEnglishIsTheSource(t *testing.T) {
	for _, l := range []*Lang{nil, English, {}} {
		if got := l.T("Wrong password"); got != "Wrong password" {
			t.Errorf("%v: %q", l, got)
		}
		if l.Code() != "en" {
			t.Errorf("code %q", l.Code())
		}
	}
	if got := English.Tf("%d accounts", 3); got != "3 accounts" {
		t.Errorf("%q", got)
	}
}

func TestTranslationAndFallback(t *testing.T) {
	withTable(t, "xx", map[string]string{"Open": "Ouvert", "Empty": ""})
	l, ok := Lookup("xx")
	if !ok {
		t.Fatal("xx is not found")
	}
	if l.T("Open") != "Ouvert" {
		t.Error("translation")
	}
	if l.T("Missing") != "Missing" {
		t.Error("a missing key falls back to English")
	}
	if l.T("Empty") != "Empty" {
		t.Error("an empty translation is a hole, not a text")
	}
}

func TestContext(t *testing.T) {
	withTable(t, "xx", map[string]string{"New|message": "Nouveau", "New|folder": "Nouvelle"})
	l, _ := Lookup("xx")
	if l.T("New|message") != "Nouveau" || l.T("New|folder") != "Nouvelle" {
		t.Error("two contexts, two translations")
	}
	if English.T("New|message") != "New" || l.T("New|other") != "New" {
		t.Errorf("without translation the English text is the part before the context: %q %q", English.T("New|message"), l.T("New|other"))
	}
}

func TestPlural(t *testing.T) {
	withTable(t, "fr", map[string]string{"%d failure": "%d échec", "%d failures": "%d échecs"})
	fr, _ := Lookup("fr")
	for n, want := range map[int]string{0: "0 échec", 1: "1 échec", 2: "2 échecs"} {
		if got := fr.Nf(n, "%d failure", "%d failures"); got != want {
			t.Errorf("fr %d: %q", n, got)
		}
	}
	for n, want := range map[int]string{0: "0 failures", 1: "1 failure", 2: "2 failures"} {
		if got := English.Nf(n, "%d failure", "%d failures"); got != want {
			t.Errorf("en %d: %q (0 is plural in English)", n, got)
		}
	}
}

func TestLookup(t *testing.T) {
	withTable(t, "fr", map[string]string{})
	withTable(t, "pt-br", map[string]string{})
	for in, want := range map[string]string{
		"fr": "fr", "FR": "fr", "fr_CA": "fr", "fr-ca": "fr", " fr ": "fr",
		"pt_BR": "pt-br", "pt_PT": "", "en": "en", "en_US": "en", "en-GB": "en",
		"ja": "", "": "", "../fr": "", "fr/x": "", "fr\x00": "", strings.Repeat("a", 36): "", "f r": "",
	} {
		l, ok := Lookup(in)
		if want == "" {
			if ok {
				t.Errorf("%q: found %q", in, l.Code())
			}
			continue
		}
		if !ok || l.Code() != want {
			t.Errorf("%q: %v %v, want %q", in, l, ok, want)
		}
	}
}

func TestChoose(t *testing.T) {
	withTable(t, "fr", map[string]string{})
	if got := Choose("", "ja", "fr").Code(); got != "fr" {
		t.Error("the first language of ours")
	}
	if got := Choose("en_US", "fr").Code(); got != "en" {
		t.Error("an English profile is a choice: it does not fall through to the browser")
	}
	if got := Choose().Code(); got != "en" {
		t.Error("English by default")
	}
}

func TestAcceptLanguage(t *testing.T) {
	cases := map[string][]string{
		"fr-CH, fr;q=0.9, en;q=0.8, *;q=0.5": {"fr-CH", "fr", "en"},
		"en;q=0.5, fr;q=0.9":                 {"fr", "en"},
		"fr;q=0, en":                         {"en"},
		"fr;q=2, en;q=x, de;level=1, es":     {"es"},
		"*":                                  nil,
		"":                                   nil,
		",,,;q=1":                            nil,
		"../x, fr":                           {"fr"},
	}
	for in, want := range cases {
		if got := AcceptLanguage(in); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %v, want %v", in, got, want)
		}
	}
	if got := AcceptLanguage(strings.Repeat("aa,", 100)); len(got) != maxEntries {
		t.Errorf("%d entries", len(got))
	}
	if got := AcceptLanguage(strings.Repeat("x", 5000) + ",fr"); len(got) != 0 {
		t.Errorf("a header over the bound is cut: %v", got)
	}
}

func TestContextCarriesTheLanguage(t *testing.T) {
	withTable(t, "fr", map[string]string{"Open": "Ouvrir"})
	fr, _ := Lookup("fr")
	if From(context.Background()) != English {
		t.Error("English by default")
	}
	if From(With(context.Background(), fr)) != fr {
		t.Error("the carried language")
	}
}

func TestAvailable(t *testing.T) {
	got := Available()
	if got[0] != "en" || !sort.StringsAreSorted(got[1:]) {
		t.Errorf("%v", got)
	}
	for _, c := range got {
		if _, ok := Lookup(c); !ok {
			t.Errorf("%q is offered but not found", c)
		}
	}
}

var verb = regexp.MustCompile(`%(\[\d+\])?[-+# 0]*(\d+|\*)?(\.(\d+|\*))?[a-zA-Z%]`)

// verbs is the formatting verbs of a text, in order, "%%" aside.
func verbs(s string) []string {
	var out []string
	for _, v := range verb.FindAllString(s, -1) {
		if v != "%%" {
			out = append(out, v)
		}
	}
	return out
}

// Every language file is valid JSON of strings, and each translation keeps the verbs of its key: a
// translator who writes another count or type of verb makes Tf print "%!d(MISSING)" in front of a user.
// It keeps its value names too, the words between backquotes: flag.PrintDefaults shows the one of an
// option's help as the value it takes ("-listen addr"), and a translated name would be another word.
func TestLocaleFilesAreSound(t *testing.T) {
	entries, err := files.ReadDir("locales")
	if err != nil || len(entries) == 0 {
		t.Fatalf("no locale files: %v", err)
	}
	for _, e := range entries {
		raw, err := files.ReadFile("locales/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		var tab map[string]string
		if err := json.Unmarshal(raw, &tab); err != nil {
			t.Errorf("%s: %v", e.Name(), err)
			continue
		}
		for k, v := range tab {
			src := k
			if i := strings.LastIndex(k, contextSep); i > 0 {
				src = k[:i]
			}
			if !reflect.DeepEqual(verbs(src), verbs(v)) {
				t.Errorf("%s: %q: verbs %v, the key has %v", e.Name(), k, verbs(v), verbs(src))
			}
			// A text joined to another keeps the space that separates them.
			// French may add one, before a colon; none is lost.
			if want, got := edges(src), edges(v); (want[0] != "" && got[0] == "") || (want[1] != "" && got[1] == "") {
				t.Errorf("%s: %q: the translation lost the space the key begins or ends with", e.Name(), k)
			}
			if !reflect.DeepEqual(valueNames(src), valueNames(v)) {
				t.Errorf("%s: %q: value names %q, the key has %q", e.Name(), k, valueNames(v), valueNames(src))
			}
		}
	}
}

// edges is the space s begins and ends with.
func edges(s string) [2]string {
	return [2]string{s[:len(s)-len(strings.TrimLeft(s, " \t\n"))], s[len(strings.TrimRight(s, " \t\n")):]}
}

// valueNames is the words between backquotes of s, sorted, as a translation may move them; a
// backquote left open counts as one more name, "`".
func valueNames(s string) []string {
	parts := strings.Split(s, "`")
	var out []string
	for i := 1; i+1 < len(parts); i += 2 {
		out = append(out, parts[i])
	}
	if len(parts)%2 == 0 {
		out = append(out, "`")
	}
	sort.Strings(out)
	return out
}

func TestValueNamesCheckSeesADifference(t *testing.T) {
	if reflect.DeepEqual(valueNames("listen on `address`"), valueNames("écoute sur `adresse`")) {
		t.Error("a translated value name must differ")
	}
	if reflect.DeepEqual(valueNames("listen on `address`"), valueNames("écoute sur `address")) {
		t.Error("an open backquote must differ")
	}
	if reflect.DeepEqual(valueNames("listen on `address`"), valueNames("écoute sur address")) {
		t.Error("a lost name must differ")
	}
	if !reflect.DeepEqual(valueNames("`n` workers on `addr`"), valueNames("sur `addr`, `n` processus")) {
		t.Error("same names, moved")
	}
}

func TestVerbsCheckSeesADifference(t *testing.T) {
	if reflect.DeepEqual(verbs("%d accounts for %s"), verbs("%s comptes")) {
		t.Error("different verbs must differ")
	}
	if !reflect.DeepEqual(verbs("100%% of %[1]d"), verbs("100%% de %[1]d")) {
		t.Error("same verbs, %% aside")
	}
}
