// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// listRow is conversation id's row in a list: its <li>, up to the button that closes it.
func listRow(t *testing.T, body, id string) string {
	t.Helper()
	i := strings.Index(body, `data-conv="`+id+`"`)
	if i < 0 {
		t.Fatalf("ligne %s absente", id)
	}
	start := strings.LastIndex(body[:i], "<li")
	end := strings.Index(body[i:], "</li>")
	if start < 0 || end < 0 {
		t.Fatalf("ligne %s mal formée", id)
	}
	return body[start : i+end]
}

const (
	rowToFollow = `class="ibtn ligne-lu ligne-drapeau" type="button" data-lu="7" data-op="flag" ` +
		`aria-label="Suivre" title="Suivre"`
	rowFollowed = `class="ibtn ligne-lu ligne-drapeau drapeau-plein" type="button" data-lu="7" data-op="!flag" ` +
		`aria-label="Ne plus suivre" title="Ne plus suivre"`
)

// A row of the list has its flag beside « Archiver » and « Marquer comme lu »: it follows the mail,
// then stops following it, the way those buttons act (a gesture from the list, the list sent back).
// Followed, the row shows a full flag and its button says how to stop; not followed, the button is an
// outline. The open conversation's button follows only when the row is the one open.
func TestRowFlagToggles(t *testing.T) {
	h := server(t)
	_, page := get(t, h, "/ng/d/2", nil)
	row := listRow(t, page, "7")
	if !strings.Contains(row, rowToFollow) || strings.Contains(row, "drapeau-plein") ||
		strings.Contains(row, "i-suivi") {
		t.Fatalf("ligne non suivie : %s", row)
	}
	// Another conversation open: only the list changes.
	res, body := sendScript(t, h, "/ng/d/2/m/7/action", "/ng/d/2", url.Values{"op": {"flag"}, "liste": {"1"},
		"ouverte": {"3"}})
	if res.StatusCode != 200 || res.Header.Get("HX-Reswap") != "none" || strings.Contains(body, `id="bouton-suivi"`) {
		t.Fatalf("poser depuis la ligne : %d, %q\n%s", res.StatusCode, res.Header.Get("HX-Reswap"), body)
	}
	row = listRow(t, body, "7")
	if !strings.Contains(row, rowFollowed) || !strings.Contains(row, `class="i-suivi"`) ||
		!strings.Contains(row, ` suivi"`) {
		t.Errorf("ligne suivie : %s", row)
	}
	if _, followed := get(t, h, "/ng/d/flag", nil); !strings.Contains(followed, `data-conv="7"`) {
		t.Error("le mail suivi manque dans Suivis")
	}
	// The row open: its conversation's button follows, full.
	_, body = sendScript(t, h, "/ng/d/2/m/7/action", "/ng/d/2", url.Values{"op": {"!flag"}, "liste": {"1"},
		"ouverte": {"7"}})
	row = listRow(t, body, "7")
	if !strings.Contains(row, rowToFollow) || strings.Contains(row, "drapeau-plein") ||
		strings.Contains(row, "i-suivi") {
		t.Errorf("ligne plus suivie : %s", row)
	}
	if !strings.Contains(body, `id="bouton-suivi" class="ibtn" `) || !strings.Contains(body, `title="Suivre (S)"`) {
		t.Errorf("bouton de la conversation ouverte : %s", body)
	}
	if _, followed := get(t, h, "/ng/d/flag", nil); strings.Contains(followed, `data-conv="7"`) {
		t.Error("le mail n'est plus suivi, il reste dans Suivis")
	}
	_, body = sendScript(t, h, "/ng/d/2/m/7/action", "/ng/d/2", url.Values{"op": {"flag"}, "liste": {"1"},
		"ouverte": {"7"}})
	if !strings.Contains(body, `id="bouton-suivi" class="ibtn actif drapeau-plein" `) ||
		!strings.Contains(body, `title="Ne plus suivre (S)"`) {
		t.Errorf("bouton de la conversation ouverte, suivie : %s", body)
	}
	// The conversation opened: its button is full too.
	_, open := get(t, h, "/ng/d/2/m/7", nil)
	if !strings.Contains(open, `id="bouton-suivi" class="ibtn actif drapeau-plein" `) {
		t.Error("conversation suivie ouverte : le bouton n'est pas plein")
	}
}

// The flag of a followed mail is red and full, in both themes, and stands out from every background a
// row or a button takes (WCAG 1.4.11: 3:1 for what is not text). The full shape is the CSS's: not
// followed, nothing fills the outline.
func TestFollowedFlagIsFullRed(t *testing.T) {
	raw, err := staticFS.ReadFile("static/front.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(raw)
	rules := []string{".i-suivi { color: var(--drapeau); }", ".ibtn.drapeau-plein { color: var(--drapeau); }",
		".i-suivi .ico, .drapeau-plein .ico { fill: currentColor; }"}
	for _, rule := range rules {
		if !strings.Contains(css, rule) {
			t.Errorf("règle absente : %s", rule)
		}
	}
	themes := map[string]string{
		"clair": blockAfter(t, css, ":root {"),
		"sombre (système)": blockAfter(t, css,
			`@media (prefers-color-scheme: dark) {`+"\n"+`  :root:not([data-theme="light"]) {`),
		"sombre (choisi)": blockAfter(t, css, `:root[data-theme="dark"] {`),
	}
	for theme, block := range themes {
		flag := token(t, block, "drapeau")
		// Red, not the orange of the other marks: its hue within 10° of 0.
		if r, g, b := rgb(t, flag); r <= max(g, b) || math.Abs(60*(g-b)/(r-min(g, b))) > 10 {
			t.Errorf("%s : %s n'est pas rouge", theme, flag)
		}
		for _, bg := range []string{"surface", "hover", "accent-soft", "bg"} {
			if c := contrast(t, flag, token(t, block, bg)); c < 3 {
				t.Errorf("%s : drapeau %s sur --%s, contraste %.2f", theme, flag, bg, c)
			}
		}
	}
}

// blockAfter is the declarations that follow start, up to the first « } ».
func blockAfter(t *testing.T, css, start string) string {
	t.Helper()
	i := strings.Index(css, start)
	if i < 0 {
		t.Fatalf("bloc absent : %s", start)
	}
	rest := css[i+len(start):]
	return rest[:strings.Index(rest, "}")]
}

func token(t *testing.T, block, name string) string {
	t.Helper()
	m := regexp.MustCompile(`--` + regexp.QuoteMeta(name) + `:\s*(#[0-9A-Fa-f]{6});`).FindStringSubmatch(block)
	if m == nil {
		t.Fatalf("--%s absent", name)
	}
	return m[1]
}

func rgb(t *testing.T, hex string) (r, g, b float64) {
	t.Helper()
	v, err := strconv.ParseUint(hex[1:], 16, 32)
	if err != nil {
		t.Fatal(err)
	}
	return float64(v >> 16), float64(v >> 8 & 0xff), float64(v & 0xff)
}

// contrast is the WCAG contrast ratio of two colors.
func contrast(t *testing.T, a, b string) float64 {
	t.Helper()
	lum := func(hex string) float64 {
		r, g, b := rgb(t, hex)
		lin := func(c float64) float64 {
			if c /= 255; c <= 0.04045 {
				return c / 12.92
			}
			return math.Pow((c+0.055)/1.055, 2.4)
		}
		return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
	}
	la, lb := lum(a), lum(b)
	return (math.Max(la, lb) + 0.05) / (math.Min(la, lb) + 0.05)
}
