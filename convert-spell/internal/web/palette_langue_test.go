// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"strings"
	"testing"
)

// The palette speaks the language of the page: its actions, and what typing looks for in them.
func TestPaletteInEnglish(t *testing.T) {
	noOtherwise(t)
	h := server(t)
	_, body := get(t, h, "/ng/palette?q=settings", map[string]string{"Accept-Language": "en"})
	if !strings.Contains(body, "Settings") || strings.Contains(body, "Réglages") {
		t.Errorf("en anglais : %s", body)
	}
	_, body = get(t, h, "/ng/palette?q=help", map[string]string{"Accept-Language": "en"})
	if !strings.Contains(body, `href="/ng/reglages/aide"`) {
		t.Errorf("l'aide se trouve par son nom anglais : %s", body)
	}
	_, body = get(t, h, "/ng/palette?q=r%C3%A9glages", map[string]string{"Accept-Language": "fr"})
	if !strings.Contains(body, "Réglages") {
		t.Errorf("en français : %s", body)
	}
}
