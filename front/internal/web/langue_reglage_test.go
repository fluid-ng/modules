// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

func localeOf(t *testing.T, s *demo.Store) string {
	t.Helper()
	v, err := s.Locale(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// Réglages › Général: the account's language, among the catalogue's, written where Classic writes it
// (zimbraPrefLocale), and read back.
func TestLanguageSetting(t *testing.T) {
	s, h, _ := tasksAtTime(t, nil)
	_, page := get(t, h, "/ng/reglages/general", nil)
	for _, want := range []string{`<form class="carte" id="langue" method="post" action="/ng/reglages/langue">`,
		`<option value="en">English</option>`, `<option value="fr" selected>Français</option>`, "réglage de langue de la version classique"} {
		if !strings.Contains(page, want) {
			t.Errorf("manque %s", want)
		}
	}
	res, _ := settingsPost(t, h, "langue", url.Values{"langue": {"en"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/general?ok=langue" {
		t.Fatalf("%d %v", res.StatusCode, res.Header)
	}
	if got := localeOf(t, s); got != "en" {
		t.Fatalf("zimbraPrefLocale : %q", got)
	}
	// Read back: the next page is English, with the language chosen.
	_, page = get(t, h, "/ng/reglages/general?ok=langue", nil)
	for _, want := range []string{`<html lang="en"`, "Language saved.", `<option value="en" selected>English</option>`, "language setting of the classic version"} {
		if !strings.Contains(page, want) {
			t.Errorf("après l'enregistrement, manque %s", want)
		}
	}
	// Not one of the catalogue: refused, nothing changes.
	res, body := settingsPost(t, h, "langue", url.Values{"langue": {"zz"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "This language is not offered.") || localeOf(t, s) != "en" {
		t.Errorf("refus : %d, %q", res.StatusCode, localeOf(t, s))
	}
}

// A language set elsewhere that the catalogue lacks is shown as it is, and never replaced unless the
// account chooses another.
func TestLanguageSetElsewhereIsKept(t *testing.T) {
	s, h, _ := tasksAtTime(t, nil)
	if err := s.WriteLocale(t.Context(), "ja"); err != nil {
		t.Fatal(err)
	}
	_, page := get(t, h, "/ng/reglages/general", nil)
	if !strings.Contains(page, `<option value="ja" selected>ja (absente de cette interface)</option>`) {
		t.Errorf("la langue posée ailleurs n'est pas montrée :\n%s", page)
	}
	if res, _ := settingsPost(t, h, "langue", url.Values{"langue": {"ja"}}); res.StatusCode != http.StatusSeeOther || localeOf(t, s) != "ja" {
		t.Errorf("enregistrer sans changer : %d, %q", res.StatusCode, localeOf(t, s))
	}
	if res, _ := settingsPost(t, h, "langue", url.Values{"langue": {"fr"}}); res.StatusCode != http.StatusSeeOther || localeOf(t, s) != "fr" {
		t.Errorf("choisir une autre : %d, %q", res.StatusCode, localeOf(t, s))
	}
}

// "fr_CA" is French for the catalogue: saved untouched when the account keeps French.
func TestLanguageOfARegionIsKept(t *testing.T) {
	s, h, _ := tasksAtTime(t, nil)
	if err := s.WriteLocale(t.Context(), "fr_CA"); err != nil {
		t.Fatal(err)
	}
	_, page := get(t, h, "/ng/reglages/general", nil)
	if !strings.Contains(page, `<option value="fr" selected>Français</option>`) {
		t.Error("fr_CA n'est pas montré comme le français")
	}
	if res, _ := settingsPost(t, h, "langue", url.Values{"langue": {"fr"}}); res.StatusCode != http.StatusSeeOther || localeOf(t, s) != "fr_CA" {
		t.Errorf("%d, %q", res.StatusCode, localeOf(t, s))
	}
	if res, _ := settingsPost(t, h, "langue", url.Values{"langue": {"en"}}); res.StatusCode != http.StatusSeeOther || localeOf(t, s) != "en" {
		t.Errorf("%d, %q", res.StatusCode, localeOf(t, s))
	}
}

func TestEveryLanguageHasItsName(t *testing.T) {
	for _, c := range languageCodes() {
		if i18n.Name(c) == c {
			t.Errorf("no name for the language %q", c)
		}
	}
}

// Nothing is not a language: an empty value is refused, whether the account has one or not.
func TestLanguageEmptyIsRefused(t *testing.T) {
	s, h, _ := tasksAtTime(t, nil)
	for _, before := range []string{"", "ja", "en"} {
		if err := s.WriteLocale(t.Context(), before); err != nil {
			t.Fatal(err)
		}
		res, _ := settingsPost(t, h, "langue", url.Values{"langue": {""}})
		if res.StatusCode != http.StatusUnprocessableEntity || localeOf(t, s) != before {
			t.Errorf("langue vide avec %q : %d, %q", before, res.StatusCode, localeOf(t, s))
		}
	}
}
