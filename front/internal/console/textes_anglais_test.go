// Copyright (C) 2026 Christophe BAILLON <cb@eyona.com> and <dev@fluid-ng.com>
// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"strings"
	"testing"
)

// The administrators' page in English: the badge of a second factor that is on reads "active", its class
// stays the style's, and a field's example has no key prefix.
func TestAdministratorsPageWordsInEnglish(t *testing.T) {
	h := newHarness(t)
	h.accept = "en"
	h.signIn("admin@exemple.test")
	_, body := h.get("/ngadmin/administrateurs")
	if !strings.Contains(body, `<span class="etiquette actif">active</span>`) {
		t.Error("the badge of a second factor that is on")
	}
	if strings.Contains(body, `placeholder="placeholder=`) {
		t.Error("a field shows the key of its example")
	}
}
