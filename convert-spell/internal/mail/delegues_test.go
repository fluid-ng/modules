// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"testing"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

func TestReadDelegate(t *testing.T) {
	for _, c := range []struct {
		typed        string
		as, onBehalf bool
		want         Delegate
		problem      string
	}{
		{"Marc Lefèvre <marc@exemple.fr>", true, false, Delegate{Address: "marc@exemple.fr", As: true}, ""},
		{"  marc@exemple.fr ", false, true, Delegate{Address: "marc@exemple.fr", OnBehalf: true}, ""},
		{"", true, true, Delegate{}, "Donnez l’adresse de la personne."},
		{"marc", true, false, Delegate{}, "Cette adresse n’est pas valide : marc"},
		{"ME@exemple.fr", true, false, Delegate{}, "C’est votre propre compte : il a déjà ces droits."},
		{"marc@exemple.fr", false, false, Delegate{}, "Choisissez au moins un droit : en votre nom, ou de votre part."},
	} {
		d, problem := ReadDelegate(i18n.Choose("fr"), c.typed, c.as, c.onBehalf, "me@exemple.fr")
		if d != c.want || problem != c.problem {
			t.Errorf("%q : %+v %q", c.typed, d, problem)
		}
	}
	for d, want := range map[Delegate]string{{As: true}: "en votre nom", {OnBehalf: true}: "de votre part", {As: true, OnBehalf: true}: "en votre nom et de votre part", {}: ""} {
		if got := i18n.Choose("fr").T(d.Rights()); got != want {
			t.Errorf("%+v : %q", d, got)
		}
	}
}
