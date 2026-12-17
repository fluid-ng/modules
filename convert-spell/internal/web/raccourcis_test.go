// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// The keys Classic has and the front lacked: the modules (G then 1 to 5, in the order of the bar),
// the settings (G then R), the help (?), junk (!), printing the open conversation (⌘P). The page
// carries what the script needs; the help and the palette say them.
func TestShortcutsWired(t *testing.T) {
	_, h := serverAccount(t)
	_, page := get(t, h, "/ng/d/2", nil)
	for i, m := range []string{"Courrier", "Agenda", "Contacts", "Fichiers", "Tâches"} {
		n := string(rune('1' + i))
		if !strings.Contains(page, `title="`+m+` (G puis `+n+`)" data-module-touche="`+n+`">`+m+`</a>`) {
			t.Errorf("module %s : touche %s absente de la barre", m, n)
		}
	}
	conv := regexp.MustCompile(`data-conv="([^"]+)"`).FindStringSubmatch(page)
	if conv == nil {
		t.Fatal("aucune conversation dans la boîte de réception")
	}
	_, open := get(t, h, "/ng/d/2/m/"+conv[1], nil)
	if !strings.Contains(open, `hx-vals='{"op":"spam"}' hx-target="#lecture" data-touche="!" hidden>`) || !strings.Contains(open, `/imprimer" target="_blank" rel="noopener" aria-label="Imprimer la conversation (⌘ P)" title="Imprimer la conversation (⌘ P)" data-imprimer>`) {
		t.Error("conversation ouverte : ! ou ⌘P non reliés")
	}
	// In Indésirables, ! takes it back out.
	if res, _ := sendScript(t, h, "/ng/d/2/m/"+conv[1]+"/action", "/ng/d/2", url.Values{"op": {"spam"}}); res.StatusCode >= 400 {
		t.Fatalf("indésirable : code %d", res.StatusCode)
	}
	if _, open := get(t, h, "/ng/d/4/m/"+conv[1], nil); !strings.Contains(open, `hx-vals='{"op":"!spam"}' hx-target="#lecture" data-touche="!" hidden>`) {
		t.Error("dans les indésirables, ! retire des indésirables")
	}

	_, help := get(t, h, "/ng/reglages/aide", nil)
	for _, want := range []string{`<kbd>G</kbd><span class="discret">puis</span><kbd>1</kbd><span class="discret">à</span><kbd>5</kbd>`,
		`<kbd>G</kbd><span class="discret">puis</span><kbd>R</kbd>`, `<kbd>?</kbd>`, `<kbd>Maj</kbd><kbd>J</kbd>`, `<kbd>Maj</kbd><kbd>X</kbd>`, `<kbd>!</kbd>`, `<kbd>⌘</kbd><kbd>P</kbd>`} {
		if !strings.Contains(help, want) {
			t.Errorf("aide : %q absent", want)
		}
	}
	_, palette := get(t, h, "/ng/palette?q=", nil)
	for _, want := range []string{"Créer une étiquette", `Ouvrir l’agenda</span></span>`, `<kbd>G</kbd><kbd>2</kbd>`, `<kbd>G</kbd><kbd>R</kbd>`, `<kbd>?</kbd>`} {
		if !strings.Contains(palette, want) {
			t.Errorf("palette : %q absent", want)
		}
	}
}
