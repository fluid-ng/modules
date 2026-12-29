// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"regexp"
	"strings"
	"testing"
)

// The iPhone's profile in ActiveSync says which services the server holds: the mail, the calendar, the contacts and the tasks (the
// Reminders) on; the notes off, the module does not carry them yet. The device does not offer what the server does not hold. The Mac's
// profile and the iPhone's in IMAP carry no such key.
func TestTheActiveSyncProfileSaysWhichServices(t *testing.T) {
	enable := regexp.MustCompile(`<key>(Enable[A-Za-z]+)</key><(true|false)/>`)
	for _, spec := range []string{clientsSpec, davSpec} {
		clients, err := ParseClients(spec)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, m := range enable.FindAllStringSubmatch(string(mobileconfig(french, profileTicket{Account: "c@exemple.fr", Name: "Appareil", Kind: kindIPhone, EAS: true}, "mdp-app", *clients)), -1) {
			got[m[1]] = m[2]
		}
		want := map[string]string{"EnableMail": "true", "EnableCalendars": "true", "EnableContacts": "true", "EnableReminders": "true", "EnableNotes": "false"}
		if len(got) != len(want) {
			t.Errorf("%s : %v", spec, got)
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s : %s = %q, want %q", spec, k, got[k], v)
			}
		}
		for _, k := range []string{kindMac, kindIPhone} {
			if doc := string(mobileconfig(french, profileTicket{Account: "c@exemple.fr", Name: "Appareil", Kind: k}, "mdp-app", *clients)); strings.Contains(doc, "<key>Enable") {
				t.Errorf("%s : the profile without ActiveSync says which services it holds", spec)
			}
		}
	}
}
