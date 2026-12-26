// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
)

// Port 80 is named only for a validation whose connection did not succeed.
func TestFailureWords(t *testing.T) {
	const port80 = "Let's Encrypt could not reach this server on port 80. Open it from the Internet, then start again."
	const refused = "Let's Encrypt refused."
	at := "the authority refuses the challenge of mail.exemple.test: 192.0.2.1: Fetching http://mail.exemple.test/.well-known/acme-challenge/x: "
	for message, want := range map[string]string{
		at + "Timeout during connect (likely firewall problem)": port80,
		at + "Connection refused":                               port80,
		at + `Get "http://mail.exemple.test/": context deadline exceeded (Client.Timeout exceeded while awaiting headers)`: port80,
		at + `Get "http://mail.exemple.test/": dial tcp 192.0.2.1:80: i/o timeout`:                                         port80,
		at + "Error getting validation data": port80,
		at + "Invalid response: 404":         refused,
		"the authority refuses the challenge of a.test: DNS problem: NXDOMAIN looking up A": refused,
		"the authority refuses (403 urn:ietf:params:acme:error:rejectedIdentifier): no":     refused,
		"the authority does not answer: context deadline exceeded":                          "Let's Encrypt did not answer.",
	} {
		if got := failureWords(acmeadmin.ReasonACME, message); got != want {
			t.Errorf("%q : %q", message, got)
		}
	}
	if failureWords(acmeadmin.ReasonCheck, at+"Connection refused") != "" {
		t.Error("une autre raison dite comme un échec de Let's Encrypt")
	}
	for in, want := range map[string]string{
		"counted against the limit of § 6.4":            "counted against the limit",
		"decision taken alone (§ 7): due":               "decision taken alone: due",
		"compté pour la limite du § 6.4":                "compté pour la limite",
		"a detail without any reference, 6.4 s of wait": "a detail without any reference, 6.4 s of wait",
	} {
		if got := agentDetail(in); got != want {
			t.Errorf("%q : %q", in, got)
		}
	}
}

// The page says the codes in words and the failure in the reader's language, the agent's text
// behind « détails »; the summary says what cannot be checked from the server.
func TestLetsEncryptAgentInWords(t *testing.T) {
	const why = "the authority refuses the challenge of mail.exemple.test: Timeout during connect"
	a := &stubACME{summary: leOrderSummary(), command: leCommand, state: acmeadmin.State{Operation: ended(acmeadmin.ActionObtain, "challenge", acmeadmin.ReasonACME)},
		events: acmeadmin.Events{List: []acmeadmin.Event{
			{Command: leCommand, Action: acmeadmin.ActionObtain, Step: "reload", Result: "error", Code: acmeadmin.ReasonGestures, Detail: "zmpostfix reload : 1"},
			{Command: leCommand, Action: acmeadmin.ActionObtain, Step: "history", Result: "ok", Detail: "counted against the limit of § 6.4"},
		}}}
	a.state.Operation.Message = why
	h := leHarness(t, a)
	_, body := h.get(lePage)
	part := top(body)
	if !strings.Contains(part, "n&#39;a pas pu joindre ce serveur sur le port 80") || !regexp.MustCompile(`<details><summary>détails</summary>`+regexp.QuoteMeta(why)).MatchString(part) {
		t.Errorf("échec de validation : %s", part)
	}
	for _, want := range []string{"Let&#39;s Encrypt a refusé", "une commande a échoué sur le serveur", "Une commande que l&#39;agent lance sur le serveur a échoué.",
		`<table class="droits empile journal">`} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %q", want)
		}
	}
	if strings.Contains(body, "§ 6.4") || strings.Contains(body, `<code class="sous">acme</code>`) || strings.Contains(body, ">actions<") {
		t.Error("un code ou un renvoi à l'écran")
	}
	css, err := os.ReadFile("static/console.css")
	if err != nil || !strings.Contains(string(css), "table.droits.journal td:nth-child(-n+5) { overflow-wrap: normal; white-space: nowrap; }") {
		t.Error("les colonnes du journal")
	}
	_, body = h.post(leControls, url.Values{"csrf": {h.csrf(lePage)}, "environnement": {"production"}, "taille": {"2048"}})
	if !strings.Contains(body, `id="port-80">Le port 80 doit être ouvert depuis Internet`) {
		t.Error("le récapitulatif ne dit rien du port 80")
	}
}

// A fingerprint in full, repeated for every port, is cut to its first 16 digits.
func TestAgentDetailCutsFingerprints(t *testing.T) {
	fp := strings.Repeat("0123456789abcdef", 4)
	if got, want := agentDetail("443 "+fp+"; 25 "+fp), "443 0123456789abcdef…; 25 0123456789abcdef…"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}
