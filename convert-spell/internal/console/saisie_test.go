// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// What a form sends is text: one line unless the field is a textarea, no control character, no line
// longer than maxValue. Refused before anything reaches the server.
func TestFormRefusesControlCharacters(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	path := "/ngadmin/comptes/camille.bernard@exemple.test"
	tok := h.csrf(path)
	for _, c := range []struct {
		name, value string
		ok          bool
	}{
		{"nomaffiche", "Camille\nBernard", false},
		{"nomaffiche", "Camille\rBernard", false},
		{"nomaffiche", "Camille\x00", false},
		{"nomaffiche", "Camille\tBernard", false},
		{"nomaffiche", "Camille\x7f", false},
		{"nomaffiche", "Camille\u0085", false},
		{"nomaffiche", strings.Repeat("é", maxValue+1), false},
		{"nomaffiche", strings.Repeat("é", maxValue), true},
		{"nomaffiche", "Camille Bernard-Lefèvre", true},
	} {
		writes := h.accountWrites()
		res, body := h.post(path, url.Values{"csrf": {tok}, "champs": {"nomaffiche"}, c.name: {c.value}})
		if c.ok != (res.StatusCode == http.StatusSeeOther) {
			t.Errorf("%q : %d", c.value[:min(len(c.value), 20)], res.StatusCode)
		}
		if !c.ok && (h.accountWrites() != writes || !strings.Contains(body, "Saisie refusée") || !strings.Contains(body, "« nomaffiche »")) {
			t.Errorf("%q : écrit, ou refus non dit", c.value[:min(len(c.value), 20)])
		}
	}
}

// A textarea keeps its lines; each line follows the same rules.
func TestFormTextareaLines(t *testing.T) {
	r, _ := http.NewRequest(http.MethodPost, "/", strings.NewReader(url.Values{
		"zimbraMtaRelayHost": {"relais-a.exemple.test:25\r\nrelais-b.exemple.test:25"}, "nomaffiche": {"x"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := r.ParseForm(); err != nil || formTrouble(r) != "" {
		t.Fatalf("lignes d'une zone de texte refusées : %v, %q", err, formTrouble(r))
	}
	r, _ = http.NewRequest(http.MethodPost, "/", strings.NewReader(url.Values{"zimbraMtaRelayHost": {"relais:25\n\x01"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.ParseForm()
	if formTrouble(r) != "zimbraMtaRelayHost" {
		t.Error("un caractère de contrôle dans une ligne d'une zone de texte doit être refusé")
	}
}

func TestCheckHost(t *testing.T) {
	for _, c := range []struct {
		v        string
		withPort bool
		ok       bool
	}{
		{"relais.exemple.test", true, true},
		{"relais.exemple.test:25", true, true},
		{"[relais.exemple.test]:587", true, true},
		{"[relais.exemple.test]", true, true},
		{"192.0.2.1:25", true, true},
		{"[2001:db8::1]:25", true, true},
		{"2001:db8::1", true, true},
		{"2001:db8::1", false, true},
		{"relais.exemple.test.", false, true},
		{"relais.exemple.test:25", false, false},
		{"relais exemple.test", true, false},
		{"relais.exemple.test:0", true, false},
		{"relais.exemple.test:99999", true, false},
		{"relais.exemple.test:", true, false},
		{"[relais.exemple.test", true, false},
		{"[relais.exemple.test]x", true, false},
		{"-relais.exemple.test", true, false},
		{"relais..exemple.test", true, false},
		{"relais.exemple.test,autre.test", true, false},
		{strings.Repeat("a", 64) + ".test", true, false},
		{"", true, false},
	} {
		if err := checkHost(c.v, c.withPort); (err == nil) != c.ok {
			t.Errorf("checkHost(%q, %v) = %v", c.v, c.withPort, err)
		}
	}
	f, _ := fieldOf("zimbraMtaRelayHost")
	if err := checkValue(f, "relais exemple"); err == nil || !strings.HasPrefix(i18n.In(french, err), "Relais : ") {
		t.Errorf("relais mal formé : %v", err)
	}
}
