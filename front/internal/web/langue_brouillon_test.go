// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"testing"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// English is the language of a request that names none we have: the pages of the other tests are read
// in French, a test of the default sets it back.
func withEnglishDefault(t *testing.T) {
	t.Helper()
	before := otherwiseLanguage
	otherwiseLanguage = ""
	t.Cleanup(func() { otherwiseLanguage = before })
}

func codesOf(choices []LanguageChoice) []string {
	var out []string
	for _, c := range choices {
		out = append(out, c.Code)
	}
	return out
}

// German, Italian and Spanish are drafts: a German browser has English, the setting lists neither of the
// three, and an account whose saved preference is one of them has English, kept as it is by the setting.
func TestDraftLanguagesAreNotChosenNorOffered(t *testing.T) {
	withEnglishDefault(t)
	for _, accept := range []string{"de-DE, de;q=0.9", "it", "es-ES, es;q=0.8, en;q=0.5"} {
		if got := languageOf("", accept).Code(); got != "en" {
			t.Errorf("browser %q: %q, want en", accept, got)
		}
	}
	for _, pref := range []string{"de", "it_IT", "es"} {
		if got := languageOf(pref, "").Code(); got != "en" {
			t.Errorf("saved preference %q: %q, want en", pref, got)
		}
	}
	got := codesOf(languageChoices(i18n.English, ""))
	if len(got) != 2 || got[0] != "en" || got[1] != "fr" {
		t.Errorf("the setting offers %v, want [en fr]", got)
	}
	kept := languageChoices(i18n.English, "de")
	last := kept[len(kept)-1]
	if last.Code != "de" || !last.Selected {
		t.Errorf("a saved draft is listed as it is, selected: %+v", last)
	}
}

// With the server's setting that shows the drafts, the three are chosen and offered.
func TestDraftLanguagesAppearWithTheServerSetting(t *testing.T) {
	withEnglishDefault(t)
	i18n.ShowDrafts(true)
	t.Cleanup(func() { i18n.ShowDrafts(false) })
	if got := languageOf("", "de-DE, en;q=0.5").Code(); got != "de" {
		t.Errorf("German browser: %q, want de", got)
	}
	if got := languageOf("es", "").Code(); got != "es" {
		t.Errorf("saved preference: %q, want es", got)
	}
	got := codesOf(languageChoices(i18n.English, ""))
	want := []string{"en", "de", "es", "fr", "it"}
	if len(got) != len(want) {
		t.Fatalf("the setting offers %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("the setting offers %v, want %v", got, want)
			break
		}
	}
	for _, c := range got {
		if i18n.Name(c) == c {
			t.Errorf("no name for %q", c)
		}
	}
}
