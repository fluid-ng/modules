// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import "testing"

func TestImportance(t *testing.T) {
	for flags, want := range map[string]Importance{"u!f": ImportanceHigh, "?a": ImportanceLow, "": ImportanceNormal, "ufa": ImportanceNormal} {
		if got := ImportanceOfFlags(flags); got != want || ReadImportance(string(want)) != want {
			t.Errorf("%q : %q", flags, got)
		}
	}
	if ReadImportance("urgente") != ImportanceNormal || ImportanceHigh.Flag() != "!" || ImportanceLow.Flag() != "?" || ImportanceNormal.Flag() != "" {
		t.Error("lecture ou drapeau")
	}
}
