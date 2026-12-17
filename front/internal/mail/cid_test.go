// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestCalledCIDs(t *testing.T) {
	text := `<img src="cid:logo-1&#64;essai"><img src='CID:photo%40exemple.fr'><img src=cid:nu@x alt="">` +
		`<td style="background:url(cid:fond@x)">` + `<img src="cid:a&amp;b">`
	got := slices.Sorted(maps.Keys(CalledCIDs(text)))
	if want := "a&b fond@x logo-1@essai nu@x photo@exemple.fr"; strings.Join(got, " ") != want {
		t.Errorf("références : %q, attendues %q", got, want)
	}
}
