// Copyright (C) 2026 Christophe BAILLON <cb@eyona.com> and <dev@fluid-ng.com>
// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

const languagesLink = `href="/ngadmin/langues"`

// Without the server's option there is no page, no entry in the menu, and no draft language.
func TestNoDraftLanguageWithoutTheOption(t *testing.T) {
	noOtherwise(t)
	h := newHarness(t)
	h.accept = "de"
	h.signIn("admin@exemple.test")
	_, body := h.get("/ngadmin/domaines")
	if strings.Contains(body, languagesLink) || !strings.Contains(body, `<html lang="en">`) {
		t.Error("a draft, or its page, without the option")
	}
	if res, _ := h.get("/ngadmin/langues"); res.StatusCode != http.StatusNotFound {
		t.Errorf("the page: %d", res.StatusCode)
	}
	res, _ := h.post("/ngadmin/langues", url.Values{"csrf": {h.csrf("/ngadmin/domaines")}, "langue": {"de"}})
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("the choice: %d", res.StatusCode)
	}
}

// With it, a global administrator chooses a draft for their session, and only theirs.
func TestTheServersAdministratorChoosesADraft(t *testing.T) {
	noOtherwise(t)
	h := newHarness(t)
	h.server.OfferDrafts()
	h.accept = "de"
	h.signIn("admin@exemple.test")
	_, body := h.get("/ngadmin/langues")
	for _, want := range []string{`<html lang="en">`, languagesLink, `>Deutsch (draft)</option>`, `>Italiano (draft)</option>`,
		`>Español (draft)</option>`, `>Français</option>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q: %s", want, body[strings.Index(body, "<select"):strings.Index(body, "</select>")])
		}
	}
	choose := func(code string) string {
		res, _ := h.post("/ngadmin/langues", url.Values{"csrf": {h.csrf("/ngadmin/langues")}, "langue": {code}})
		if res.StatusCode != http.StatusSeeOther {
			t.Fatalf("choosing %q: %d", code, res.StatusCode)
		}
		_, page := h.get("/ngadmin/domaines")
		return page
	}
	if page := choose("it"); !strings.Contains(page, `<html lang="it">`) || !strings.Contains(page, ">Domini<") {
		t.Error("Italian chosen, not shown")
	}
	if page := choose("../x"); !strings.Contains(page, `<html lang="en">`) {
		t.Errorf("an unknown code is not cleared: %s", page[:200])
	}
}

// A delegated administrator has neither the page nor the entry.
func TestADelegateHasNoLanguagesPage(t *testing.T) {
	noOtherwise(t)
	h := newHarness(t)
	h.server.OfferDrafts()
	h.accept = "en"
	h.signIn("domaine@filiale.test")
	_, body := h.get("/ngadmin/domaines")
	if strings.Contains(body, languagesLink) {
		t.Error("the entry")
	}
	if res, _ := h.get("/ngadmin/langues"); res.StatusCode != http.StatusNotFound {
		t.Errorf("the page: %d", res.StatusCode)
	}
}
