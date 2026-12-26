// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/lecture"
)

// A browser follows an address with a raw space (URL Standard): the sanitizer must keep it, written
// as a browser sends it, and refuse what no browser follows.
func TestLinkWithSpaces(t *testing.T) {
	cases := []struct {
		name, in, want string // want: the href kept; empty when the link loses it
	}{
		{"espace dans la requête (courriel d'invitation)",
			`<a href="https://example.com/accept?providerName=NOM SOCIETE&id=7">Accept invitation</a>`,
			"https://example.com/accept?providerName=NOM%20SOCIETE&amp;id=7"},
		{"espace dans le chemin", `<a href="https://example.com/mon dossier/page">x</a>`, "https://example.com/mon%20dossier/page"},
		{"espace dans le fragment", `<a href="https://example.com/p#une ancre">x</a>`, "https://example.com/p#une%20ancre"},
		{"espaces et sauts de ligne aux extrémités", "<a href=\"\n  https://example.com/a \t\">x</a>", "https://example.com/a"},
		{"tabulation et saut de ligne au milieu", "<a href=\"https://exa\nmple.com/a\tb\">x</a>", "https://example.com/ab"},
		{"contrôle dans la requête", "<a href=\"https://example.com/a?b=\x01c\">x</a>", "https://example.com/a?b=%01c"},
		{"schéma en majuscules", `<a href="HTTPS://example.com/a b">x</a>`, "https://example.com/a%20b"},
		{"adresse sans espace, inchangée", `<a href="https://example.com/a?b=c%20d">x</a>`, "https://example.com/a?b=c%20d"},
		{"espace dans l'hôte, refusée", `<a href="https://exa mple.com/a">x</a>`, ""},
		{"espace dans l'hôte avant la requête", `<a href="https://example.com a/b">x</a>`, ""},
		{"javascript: précédé d'espaces, refusé", `<a href=" javascript:alert(1)">x</a>`, ""},
		{"javascript: coupé par une tabulation, refusé", "<a href=\"java\tscript:alert(1)\">x</a>", ""},
		{"mailto: espace dans la requête (désabonnement)", `<a href="mailto:stop@example.com?subject=Se désabonner&body=Merci beaucoup">x</a>`,
			"mailto:stop@example.com?subject=Se%20désabonner&amp;body=Merci%20beaucoup"},
		{"mailto: sans requête, inchangé", `<a href="mailto:a@example.com">x</a>`, "mailto:a@example.com"},
		{"mailto: espaces aux extrémités", `<a href=" mailto:a@example.com ">x</a>`, "mailto:a@example.com"},
	}
	for _, c := range cases {
		out := sanitize(lecture.PolicyWithoutImages, c.in)
		if c.want == "" {
			if strings.Contains(out, "href") {
				t.Errorf("%s : l'adresse devait être refusée : %s", c.name, out)
			}
			continue
		}
		if !strings.Contains(out, `href="`+c.want+`"`) {
			t.Errorf("%s : href attendu %q, obtenu %s", c.name, c.want, out)
		}
	}
}

func TestImageWithSpaces(t *testing.T) {
	out := sanitize(lecture.PolicyWithImages, `<img src="https://example.com/mon image.png?a=b c">`)
	if !strings.Contains(out, `src="https://example.com/mon%20image.png?a=b%20c"`) {
		t.Errorf("image : %s", out)
	}
	if out := sanitize(lecture.PolicyWithoutImages, `<img src="https://example.com/mon image.png">`); strings.Contains(out, "src") {
		t.Errorf("sans images distantes, la source doit rester refusée : %s", out)
	}
}

func TestNormalizeURLKeepsWhatItDoesNotKnow(t *testing.T) {
	for _, v := range []string{"cid:abc", "data:image/png;base64,AAAA", "mailto:a@example.com", "#ancre", "/relatif b"} {
		if got := lecture.NormalizeURL(v); got != v {
			t.Errorf("%q devient %q", v, got)
		}
	}
}
