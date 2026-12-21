// SPDX-License-Identifier: AGPL-3.0-or-later
package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The accent color is a choice of the account: blue by default (nothing on <html>), written to the account
// from Réglages › Général, the session's copy dropped, then on every page of the account.
func TestColorSetting(t *testing.T) {
	account, h := serverAccount(t)
	_, page := get(t, h, "/ng/reglages/general", nil)
	if !strings.Contains(page, `id="couleur"`) || !strings.Contains(page, `<input type="radio" name="couleur" value="" checked>`) {
		t.Fatalf("carte, bleu choisi par défaut : %.300s", page[max(0, strings.Index(page, `id="couleur"`)-50):])
	}
	for _, c := range mail.Colors {
		if !strings.Contains(page, `data-c="`+c.Value+`"`) || !strings.Contains(page, ">"+french.T(c.Name)+"</span>") {
			t.Errorf("choix ou nom de %q absent", c.Value)
		}
	}
	for _, p := range []string{"/ng/d/2", "/ng/agenda", "/ng/reglages/general"} {
		if _, body := get(t, h, p, nil); strings.Contains(body, "data-couleur") {
			t.Errorf("%s : une couleur sans l'avoir choisie", p)
		}
	}
	write := func(color string) *http.Response {
		res, _ := submit(t, h, http.MethodPost, "/ng/reglages/couleur", map[string]string{cookieCSRF: tokenTest, cookieFront: "1--e--0--"}, url.Values{"csrf": {tokenTest}, "couleur": {color}}, nil)
		return res
	}
	res := write("violet")
	dropped := false
	for _, c := range res.Cookies() {
		dropped = dropped || (c.Name == cookieFront && c.MaxAge < 0)
	}
	if p, _ := account.FrontPrefs(t.Context()); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/general?ok=couleur" || p.Color != "violet" || !dropped {
		t.Fatalf("enregistré : %d %s %+v, copie retirée %v", res.StatusCode, res.Header.Get("Location"), p, dropped)
	}
	for _, p := range []string{"/ng/d/2", "/ng/agenda", "/ng/contacts/c/7", "/ng/fichiers/d/16/f/f3/editer", "/ng/reglages/general?ok=couleur"} {
		if _, body := get(t, h, p, nil); !strings.Contains(body, ` data-couleur="violet"`) {
			t.Errorf("%s : la couleur du compte manque", p)
		}
	}
	_, page = get(t, h, "/ng/reglages/general?ok=couleur", nil)
	if !strings.Contains(page, `name="couleur" value="violet" checked`) || !strings.Contains(page, "Couleur enregistrée.") {
		t.Error("carte : violet coché")
	}
	// The session's copy says it too: no second reading of the account.
	if _, body := get(t, h, "/ng/d/2", map[string]string{"Cookie": cookieFront + "=1--e--0-vert-1-"}); !strings.Contains(body, ` data-couleur="vert"`) {
		t.Error("copie de la session")
	}
	// A color that is none is refused, the account untouched; blue is written, and the page is plain again.
	if res := write("mauve"); res.StatusCode != http.StatusBadRequest {
		t.Errorf("couleur inconnue : %d", res.StatusCode)
	}
	if p, _ := account.FrontPrefs(t.Context()); p.Color != "violet" {
		t.Errorf("refusée, mais écrite : %+v", p)
	}
	if res := write(""); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("bleu : %d", res.StatusCode)
	}
	if _, body := get(t, h, "/ng/d/2", nil); strings.Contains(body, "data-couleur") {
		t.Error("bleu, mais une couleur reste")
	}
}

// Each color has its swatch and, once chosen, its name written under the swatches: the rule that shows the name looks for the
// swatch's own value (blue's is empty), or a name would never come (blue's did not).
func TestColorNameRules(t *testing.T) {
	raw, err := staticFS.ReadFile("static/front.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range mail.Colors {
		rule := `.carte:has(.choix-couleur[data-c="` + c.Value + `"] input:checked) .couleur-nom span[data-c="` + c.Value + `"]`
		if !strings.Contains(string(raw), rule) {
			t.Errorf("%q : la règle du nom manque : %s", c.Value, rule)
		}
	}
}

// Each color restates the four accent variables, light then dark, and reads: the accent on the surface, the
// page and its soft tint, the ink of a button on the accent and on its hover; the red of a flag on the soft
// tint. Blue is the :root's own. The swatch (.choix-couleur) takes the same values as the page.
func TestColorPalettes(t *testing.T) {
	raw, err := staticFS.ReadFile("static/front.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(raw)
	surfaces := map[string]string{"clair": blockAfter(t, css, ":root {"), "sombre": blockAfter(t, css, `:root[data-theme="dark"] {`)}
	base := map[string]map[string]string{"clair": {}, "sombre": {}}
	for theme, block := range surfaces {
		for _, k := range []string{"accent", "accent-hover", "accent-ink", "accent-soft"} {
			base[theme][k] = token(t, block, k)
		}
	}
	for _, c := range mail.Colors {
		name := cmpOr(c.Value, "bleu")
		choix := `.choix-couleur[data-c="` + c.Value + `"]`
		starts := map[string][]string{
			"clair":  {`:root[data-couleur="` + name + `"], ` + choix + ` {`},
			"sombre": {`:root[data-theme="dark"][data-couleur="` + name + `"], :root[data-theme="dark"] ` + choix + ` {`, `:root:not([data-theme="light"])[data-couleur="` + name + `"], :root:not([data-theme="light"]) ` + choix + ` {`},
		}
		for theme, blocks := range starts {
			var first map[string]string
			for _, start := range blocks {
				v := map[string]string{}
				block := blockAfter(t, css, start)
				for _, k := range []string{"accent", "accent-hover", "accent-ink", "accent-soft"} {
					v[k] = token(t, block, k)
				}
				if first == nil {
					first = v
				}
				for k := range v {
					if v[k] != first[k] {
						t.Errorf("%s, %s : --%s diffère entre le thème choisi et celui du système", name, theme, k)
					}
				}
			}
			surface, bg, hover := token(t, surfaces[theme], "surface"), token(t, surfaces[theme], "bg"), token(t, surfaces[theme], "hover")
			if c.Value == "" {
				for k := range first {
					if first[k] != base[theme][k] {
						t.Errorf("bleu, %s : --%s n'est pas celui du :root", theme, k)
					}
				}
			}
			for what, pair := range map[string][2]string{
				"accent sur la surface": {first["accent"], surface}, "accent sur le fond": {first["accent"], bg},
				"accent sur le survol": {first["accent"], hover}, "accent sur sa teinte": {first["accent"], first["accent-soft"]},
				"encre sur l'accent": {first["accent-ink"], first["accent"]}, "encre sur le survol du bouton": {first["accent-ink"], first["accent-hover"]},
				"drapeau sur la teinte": {token(t, surfaces[theme], "drapeau"), first["accent-soft"]},
			} {
				min := 4.5
				if strings.HasPrefix(what, "drapeau") {
					min = 3
				}
				if got := contrast(t, pair[0], pair[1]); got < min {
					t.Errorf("%s, %s : %s, contraste %.2f (%s sur %s), %.1f au moins", name, theme, what, got, pair[0], pair[1], min)
				}
			}
		}
	}
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
