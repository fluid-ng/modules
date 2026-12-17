// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A day name is lower-cased in the middle of a sentence in French only: English keeps its capitals.
func TestLowerFirstOnlyInFrench(t *testing.T) {
	if got := lowerFirst(french, "Lundi 9 novembre"); got != "lundi 9 novembre" {
		t.Errorf("fr : %q", got)
	}
	if got := lowerFirst(english, "Monday 9 November"); got != "Monday 9 November" {
		t.Errorf("en : %q", got)
	}
	start := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	e := mail.Event{Start: start, End: start.AddDate(0, 0, 3), WholeDay: true}
	if got := whenEvent(english, e, time.UTC); !strings.HasPrefix(got, "From Monday 5 January") {
		t.Errorf("en : %q", got)
	}
	if got := whenEvent(french, e, time.UTC); !strings.HasPrefix(got, "Du lundi 5 janvier") {
		t.Errorf("fr : %q", got)
	}
}
