// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import "testing"

// Outside of systemd (demo, tests, a terminal), the console has no journal: the audit then copies
// its lines to the process log. A journal made all the same would hold no connection to send by.
func TestOpenJournalOutsideSystemd(t *testing.T) {
	t.Setenv("JOURNAL_STREAM", "")
	t.Setenv("INVOCATION_ID", "")
	j, err := OpenJournal(JournalSocket)
	if j != nil || err != nil {
		t.Fatalf("hors de systemd, OpenJournal rend %v, %v ; attendu nil, nil", j, err)
	}
}
