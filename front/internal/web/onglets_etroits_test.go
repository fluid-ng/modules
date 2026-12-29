// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"os"
	"strings"
	"testing"
)

// The tab bar of a phone keeps each tab's name in a span of its own, so that a very narrow screen (320 px is
// also a page zoomed to 400 %) can show the icon alone and leave the name to a screen reader: a long word
// such as the German one for Settings would otherwise push the other tabs.
func TestTabNamesCanBeHiddenOnAVeryNarrowScreen(t *testing.T) {
	_, h := serverAccount(t)
	_, body := getWhole(t, h, "/ng/", nil)
	nav := body[strings.Index(body, `<nav class="onglets"`):]
	nav = nav[:strings.Index(nav, "</nav>")]
	if n := strings.Count(nav, `<a class="onglet`); n < 3 || strings.Count(nav, `<span class="onglet-nom">`) != n {
		t.Errorf("each of the %d tabs has its name in a span:\n%s", n, nav)
	}
	css, err := os.ReadFile("static/front.css")
	if err != nil {
		t.Fatal(err)
	}
	i := strings.Index(string(css), "@media (max-width: 339px)")
	if i < 0 || !strings.Contains(string(css)[i:i+300], ".onglet-nom { position: absolute;") {
		t.Error("no rule that hides the tab names under 340 px, for the eye only")
	}
}

// On a phone, the chips of the list ("All", "Unread · 3", "Flagged") wrap when a language writes them longer
// than another does, instead of pushing the sort button off the screen: Italian does at 320 px.
func TestListChipsWrapInsteadOfPushingTheSortButtonAway(t *testing.T) {
	css, err := os.ReadFile("static/front.css")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(css), ".liste-tete .filtres { flex: 0 1 auto; flex-wrap: wrap; min-width: 0; }") {
		t.Error("the chips of the list header can neither shrink nor wrap")
	}
	if strings.Contains(string(css), ".liste-tete .filtres { flex: none; }") {
		t.Error("the chips of the list header keep their whole width")
	}
}
