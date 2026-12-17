// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

func TestReadForwarding(t *testing.T) {
	f := Forwarding{Own: []string{"moi@exemple.fr", "alias@exemple.fr"}, MaxAddrs: 2, MaxLength: 40}
	for typed, want := range map[string]string{
		"a@x.fr, b@x.fr":          "a@x.fr|b@x.fr",
		"a@x.fr;A@X.FR\n":         "a@x.fr",
		"":                        "",
		"Nom <a@x.fr>":            "!Ce n’est pas une adresse : Nom.",
		"a@x.fr ALIAS@exemple.fr": "!Le courrier ne peut pas être transféré à ce compte lui-même : ALIAS@exemple.fr.",
		"a@x.fr b@x.fr c@x.fr":    "!Le serveur permet 2 adresses de transfert au plus.",
		strings.Repeat("a", 20) + "@x.fr " + strings.Repeat("b", 20) + "@x.fr": "!Le serveur permet 40 caractères au plus pour les adresses de transfert.",
	} {
		got, _, problem := f.ReadForwarding(i18n.Choose("fr"), typed, false)
		if (problem != "" && "!"+problem != want) || (problem == "" && strings.Join(got, "|") != want) {
			t.Errorf("%q : %q %q", typed, got, problem)
		}
	}
	// No copy kept needs somewhere to go: without an address, it is unticked, as in Classic.
	if got, noCopy, problem := f.ReadForwarding(i18n.Choose("fr"), " ", true); len(got) != 0 || noCopy || problem != "" {
		t.Errorf("sans adresse : %v %v %q", got, noCopy, problem)
	}
	if _, noCopy, _ := f.ReadForwarding(i18n.Choose("fr"), "a@x.fr", true); !noCopy {
		t.Error("avec une adresse, la copie peut être abandonnée")
	}
}

// What sends mail elsewhere or stops keeping it here asks first; the rest does not.
func TestNeedsConfirming(t *testing.T) {
	f := Forwarding{Addresses: []string{"a@x.fr"}}
	for _, c := range []struct {
		addresses []string
		noCopy    bool
		want      bool
	}{{[]string{"A@X.fr"}, false, false}, {[]string{"a@x.fr", "b@x.fr"}, false, true}, {nil, false, false}, {[]string{"a@x.fr"}, true, true}} {
		if f.NeedsConfirming(c.addresses, c.noCopy) != c.want {
			t.Errorf("%v %v", c.addresses, c.noCopy)
		}
	}
	f.NoLocalCopy = true
	if f.NeedsConfirming([]string{"a@x.fr"}, true) {
		t.Error("rien de nouveau")
	}
	if ForwardingValue([]string{"a@x.fr", "b@x.fr"}) != "a@x.fr,b@x.fr" || !slices.Equal(f.Addresses, []string{"a@x.fr"}) {
		t.Error("valeur")
	}
}
