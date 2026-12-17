// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"slices"
	"testing"
)

// The entries Classic accepts (ZmWhiteBlackList._validate), and those it refuses.
func TestValidSenderEntry(t *testing.T) {
	for e, want := range map[string]bool{"nom@exemple.fr": true, "@exemple.fr": true, "@.exemple.fr": true, "@.": true, "exemple.fr": true,
		"@[192.0.2.1]": true, "@[IPv6:2001:db8::1]": true, "Nom <nom@exemple.fr>": false, "nom@": false, "@": false, "@exemple..fr": false,
		"exemple..fr": false, "@[192.0.2]": false, "a@b@c": false, "": false} {
		if ValidSenderEntry(e) != want {
			t.Errorf("%q : %v", e, !want)
		}
	}
}

func TestReadSenderEntries(t *testing.T) {
	entries, invalid := ReadSenderEntries("a@x.fr, @y.fr;z.fr\n A@X.FR nope@ ,,")
	if !slices.Equal(entries, []string{"a@x.fr", "@y.fr", "z.fr"}) || !slices.Equal(invalid, []string{"nope@"}) {
		t.Errorf("%q %q", entries, invalid)
	}
	if !HasSenderEntry([]string{"Nom@Exemple.fr"}, "nom@exemple.FR") || HasSenderEntry([]string{"nom@exemple.fr"}, "@exemple.fr") {
		t.Error("comparaison")
	}
}
