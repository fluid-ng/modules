// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"os"
	"strings"
	"testing"
)

// A list pasted in To, Cc or Bcc becomes one badge per address (a comma, a semicolon or a line break apart, « Name <address> »
// too), and what is not an address stays in the field and is said. The behaviour itself is played in WebKit (the probe of the
// ticket); here the script keeps the three pieces it rests on.
func TestAPastedListOfAddressesBecomesOneBadgeEach(t *testing.T) {
	b, err := os.ReadFile("static/redaction.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	for _, want := range []string{
		"function splitAddresses(", // the list is cut outside the quotes and the angle brackets
		"function readAddress(",    // « Name <address> » keeps its name
		"[^\\\\s@<>|]+@",           // no « | » in an address: the badge is « address|name »
		"semicolon = true",         // Outlook: commas inside the names when a semicolon is there
		"document.addEventListener('paste'",
		"announce(Tf('Not a valid address: %s'",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("redaction.js lacks %q", want)
		}
	}
	// One address only was read before: validate() took the whole field as a single address.
	if strings.Contains(js, "createBadge(field, v, '')") {
		t.Error("validate() still takes the whole field for one address")
	}
	for _, loc := range []string{"de", "it", "es", "fr"} {
		l, err := os.ReadFile("../i18n/locales/" + loc + ".json")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(l), `"Not a valid address: %s"`) {
			t.Errorf("%s lacks the text that says an address is not valid", loc)
		}
	}
}
