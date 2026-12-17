// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

func invitationsOf(enabled bool, forwardTo ...string) Invitations {
	return Invitations{ForwardTo: forwardTo, Forwarding: Forwarding{Enabled: enabled, MaxAddrs: 3, Own: []string{"moi@exemple.fr", "alias@autre.exemple.fr"}}}
}

// An address of the account's domains, its name's or an alias's, is inside; any other is outside.
func TestInvitationsInside(t *testing.T) {
	i := invitationsOf(true)
	for a, want := range map[string]bool{"a@exemple.fr": true, "B@Exemple.FR": true, "c@autre.exemple.fr": true, "d@sous.exemple.fr": false,
		"e@ailleurs.invalid": false, "pas-une-adresse": false, "@exemple.fr": true} {
		if i.Inside(a) != want {
			t.Errorf("%s : %v", a, !want)
		}
	}
}

// The outside addresses follow the mail's forwarding: refused new when it is off, kept when there
// before; the account's own refused; once each; bounded.
func TestReadForwardTo(t *testing.T) {
	for _, c := range []struct {
		i       Invitations
		typed   string
		want    string
		problem string
	}{
		{invitationsOf(true), "a@exemple.fr, b@ailleurs.invalid;\nA@exemple.fr", "a@exemple.fr b@ailleurs.invalid", ""},
		{invitationsOf(false), "a@exemple.fr c@autre.exemple.fr", "a@exemple.fr c@autre.exemple.fr", ""},
		{invitationsOf(false), "a@exemple.fr b@ailleurs.invalid", "", "Le transfert du courrier est coupé pour ce compte : les invitations ne vont qu’aux adresses de votre domaine. Refusée : b@ailleurs.invalid."},
		{invitationsOf(false, "B@ailleurs.invalid"), "b@ailleurs.invalid", "b@ailleurs.invalid", ""},
		{invitationsOf(true), "Moi@exemple.fr", "", "Les invitations ne peuvent pas être transférées à ce compte lui-même : Moi@exemple.fr."},
		{invitationsOf(true), "Bob <b@exemple.fr>", "", "Ce n’est pas une adresse : Bob."},
		{invitationsOf(true), "a@exemple.fr b@exemple.fr c@exemple.fr", "a@exemple.fr b@exemple.fr c@exemple.fr", ""},
		{invitationsOf(true), "a@exemple.fr b@exemple.fr c@exemple.fr d@exemple.fr", "", "Le serveur permet 3 adresses de transfert au plus."},
		{invitationsOf(true), "  ", "", ""},
	} {
		got, problem := c.i.ReadForwardTo(i18n.Choose("fr"), c.typed)
		if strings.Join(got, " ") != c.want || problem != c.problem {
			t.Errorf("%q : %v %q", c.typed, got, problem)
		}
	}
}

// Kept are the outside addresses still there while the forwarding is off; none when it is on.
func TestInvitationsKept(t *testing.T) {
	if k := invitationsOf(false, "a@exemple.fr", "b@ailleurs.invalid").Kept(); !slices.Equal(k, []string{"b@ailleurs.invalid"}) {
		t.Errorf("%v", k)
	}
	if k := invitationsOf(true, "b@ailleurs.invalid").Kept(); k != nil {
		t.Errorf("%v", k)
	}
}
