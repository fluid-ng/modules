// SPDX-License-Identifier: AGPL-3.0-or-later

package i18n

import (
	"slices"
	"testing"
)

// showDraftsFor turns the draft languages on for one test.
func showDraftsFor(t *testing.T) {
	t.Helper()
	ShowDrafts(true)
	t.Cleanup(func() { ShowDrafts(false) })
}

// A draft language has its file and is not one of ours: nothing that chooses a language finds it.
func TestADraftLanguageIsHidden(t *testing.T) {
	for _, c := range []string{"de", "it", "es"} {
		for _, name := range []string{c, c + "_" + c, c + "-XX"} {
			if _, ok := Lookup(name); ok {
				t.Errorf("%q is found while the drafts are hidden", name)
			}
		}
		if slices.Contains(Available(), c) {
			t.Errorf("%q is offered while the drafts are hidden", c)
		}
	}
	if got := Choose("de", "it_IT", "es").Code(); got != "en" {
		t.Errorf("a draft is chosen: %q", got)
	}
	if got := Choose("de", "fr").Code(); got != "fr" {
		t.Errorf("the next language is not chosen after a draft: %q", got)
	}
}

// With the server's setting, the same languages are ordinary ones.
func TestDraftLanguagesShownByTheSetting(t *testing.T) {
	showDraftsFor(t)
	for _, c := range []string{"de", "it", "es"} {
		l, ok := Lookup(c + "_" + c)
		if !ok || l.Code() != c {
			t.Errorf("%q is not found with the drafts shown", c)
		}
		if !slices.Contains(Available(), c) {
			t.Errorf("%q is not offered with the drafts shown", c)
		}
	}
	if got := Choose("de-AT").T("Sign in"); got != "Anmelden" {
		t.Errorf("the German of the sign-in page: %q", got)
	}
}

// Every draft names a file that is there, and a language whose file is there and which is not a draft
// has been reviewed: the list cannot hold a code that no longer means anything.
func TestEveryDraftHasItsFile(t *testing.T) {
	for c := range drafts {
		if _, ok := langs[c]; !ok {
			t.Errorf("%q is a draft with no file", c)
		}
		if !Draft(c) {
			t.Errorf("Draft(%q)", c)
		}
	}
	if Draft("fr") || Draft("en") {
		t.Error("French and English are not drafts")
	}
}
