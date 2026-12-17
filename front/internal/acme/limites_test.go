// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"strings"
	"testing"
	"time"
)

func TestCheckSameSet(t *testing.T) {
	now := at(10, 12, 0)
	names := []string{"mail.example.org", "webmail.example.org"}
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	// The same set four times, written otherwise each time.
	same := []Issued{
		{[]string{"webmail.example.org", "mail.example.org"}, ago(6 * 24 * time.Hour)},
		{[]string{"MAIL.example.org", "webmail.example.org"}, ago(5 * 24 * time.Hour)},
		{[]string{"mail.example.org", "webmail.example.org", "mail.example.org"}, ago(2 * 24 * time.Hour)},
		{names, ago(time.Hour)},
	}
	// Other sets, too old, or to come: none counts.
	other := []Issued{
		{[]string{"mail.example.org"}, ago(time.Hour)},
		{[]string{"mail.example.org", "webmail.example.org", "autre.example.org"}, ago(time.Hour)},
		{names, ago(SameSetPeriod)},
		{names, now.Add(time.Second)},
	}

	if again, err := CheckSameSet(append(same[:3:3], other...), names, now); err != nil || !again.IsZero() {
		t.Errorf("trois : %v %v", again, err)
	}
	again, err := CheckSameSet(append(same, other...), names, now)
	want := same[0].At.Add(SameSetPeriod)
	if err == nil || !again.Equal(want) {
		t.Fatalf("quatre : %v %v, voulu %v", again, err, want)
	}
	for _, s := range []string{"Already 4 certificates", "Let's Encrypt allows 5", "possible on 2026-12-11 at 12:00"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("%q : manque %q", err, s)
		}
	}
	// Just within the period, it counts.
	edge := append(same[1:4:4], Issued{names, ago(SameSetPeriod - time.Second)})
	if _, err := CheckSameSet(edge, names, now); err == nil {
		t.Errorf("au bord : accepté")
	}
	// Five already, out of order: the date is that of the second oldest.
	five := append([]Issued{same[3], {names, ago(6*24*time.Hour + time.Hour)}}, same[:3]...)
	again, err = CheckSameSet(five, names, now)
	if want := same[0].At.Add(SameSetPeriod); err == nil || !again.Equal(want) || !strings.Contains(err.Error(), "Already 5") {
		t.Errorf("cinq : %v %v, voulu %v", again, err, want)
	}
	// The date is shown in the server's time.
	_, err = CheckSameSet(same, names, now.In(time.UTC))
	if err == nil || !strings.Contains(err.Error(), "possible on 2026-12-11 at 11:00") {
		t.Errorf("en UTC : %v", err)
	}
}
