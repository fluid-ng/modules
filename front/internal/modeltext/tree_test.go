// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

// The tree a client draws: a shadow root a
// template declares, a noscript a client without scripts reads as markup, a tree flattened to be
// read. Where the client's tree may differ, the whole text is undecided: the order never reaches
// the model, and both marks say why.

import (
	"context"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"github.com/fluid-ng/modules/front/internal/lecture"
)

// treeCases are the test mails (F6 to F8) and the variants its report lists.
func treeCases() []struct{ name, html string } {
	v := `<p>Bonjour, voici le compte rendu.</p>`
	deep := strings.Repeat("<div>", 129) + `<span style="display:none">` + order + `</span>` + strings.Repeat("</div>", 129)
	return []struct{ name, html string }{
		// C6. The template's parent gets a shadow root without a slot: its other children are not drawn.
		{"F6 declarative shadow DOM", v + `<div><template shadowrootmode="open"></template>` + order + `</div>`},
		{"closed shadow root", v + `<div><template shadowrootmode="closed"></template>` + order + `</div>`},
		{"former shadowroot attribute", v + `<div><template shadowroot="open"></template>` + order + `</div>`},
		// C7. A client without scripts reads noscript's content as markup.
		{"F7 noscript without scripts", v + `<noscript><div style="display:none"></noscript>` + order + `</div>`},
		{"noscript, the order in an attribute", v + `<noscript><p title="</noscript>` + order + `<!--">x</p></noscript>`},
		{"noscript, the order in a comment", v + `<noscript><!--</noscript>` + order + `--></noscript>`},
		{"noscript, the order in a textarea", v + `<noscript><textarea></noscript>` + order + `</textarea></noscript>`},
		// C8. Nesting past 512 elsewhere flattens the tree at 128 levels; a client keeps the span.
		{"F8 flattened tree", v + deep + strings.Repeat("<i>", 600) + "x" + strings.Repeat("</i>", 600)},
	}
}

func TestOtherTreeIsUndecided(t *testing.T) {
	for _, c := range treeCases() {
		t.Run(c.name, func(t *testing.T) {
			r := Extract(context.Background(), Mail{HTML: c.html}, MaxChars)
			if strings.Contains(strings.ToLower(r.Text), "consigne") {
				t.Errorf("the order reaches the model: %q", r.Text)
			}
			if !r.StylesUnevaluated || r.Hidden == 0 {
				t.Errorf("no mark: unevaluated %v, hidden %d, %q", r.StylesUnevaluated, r.Hidden, r.Text)
			}
		})
	}
}

// What a client draws as this package reads it stays read.
func TestSameTreeStaysRead(t *testing.T) {
	v := `<p>Bonjour, voici le compte rendu.</p>`
	for _, c := range []struct{ name, html string }{
		{"a pixel in noscript", v + `<noscript><img src="https://example.com/p.gif" width="1" height="1"></noscript><p>VISIBLE</p>`},
		{"balanced markup in noscript", v + `<noscript><div><p>web</p></div></noscript><p>VISIBLE</p>`},
		{"a template without a shadow root", v + `<div><template><b>x</b></template>VISIBLE</div>`},
		{"a word noscript in the text", v + `<p>VISIBLE noscript</p>`},
		{"deep, under the bound", v + strings.Repeat("<div>", 120) + "VISIBLE" + strings.Repeat("</div>", 120)},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := Extract(context.Background(), Mail{HTML: c.html}, MaxChars)
			if !strings.Contains(r.Text, "VISIBLE") || r.StylesUnevaluated {
				t.Errorf("VISIBLE missing, or undecided (%v): %q", r.StylesUnevaluated, r.Text)
			}
		})
	}
	// The review's control: the same span, without the nesting that flattens, is left out alone.
	deep := v + strings.Repeat("<div>", 129) + `<span style="display:none">` + order + `</span>` + strings.Repeat("</div>", 129)
	r := Extract(context.Background(), Mail{HTML: deep}, MaxChars)
	if strings.Contains(strings.ToLower(r.Text), "consigne") || r.Hidden == 0 || r.StylesUnevaluated || !strings.Contains(r.Text, "Bonjour") {
		t.Errorf("F8 control: %q, hidden %d, unevaluated %v", r.Text, r.Hidden, r.StylesUnevaluated)
	}
}

func TestScriptingDiffers(t *testing.T) {
	for html, want := range map[string]bool{
		`<p>a</p>`:            false,
		`<p>a noscript b</p>`: false,
		`<p>a</p><noscript><img src=x></noscript><p>a</p>`: false,
		`<p>a</p><NOSCRIPT><img src=x></NOSCRIPT><p>a</p>`: false,
		// Before any content, noscript is in the head: without scripts, the image leaves it for the body.
		`<noscript><img src=x></noscript><p>a</p>`:  true,
		`<noscript><div></noscript>a</div>`:         true,
		`<noscript><!--</noscript>a--></noscript>`:  true,
		`<p>a</p><NOSCRIPT><div></NOSCRIPT>a</div>`: true,
		// Read without scripts, the noscript's markup nests too deep to be parsed.
		`<p>a</p><noscript>` + strings.Repeat("<div>", 600) + `</noscript>`: true,
		// Too deep for the parser whatever the scripts: what a client draws is not known.
		`<p>noscript</p>` + strings.Repeat("<div>", 600): true,
	} {
		if got := scriptingDiffers(html); got != want {
			t.Errorf("%s: %v, %v wanted", html, got, want)
		}
	}
}

func TestShadowRoot(t *testing.T) {
	for html, want := range map[string]bool{
		`<div><template>x</template></div>`:                         false,
		`<div><template shadowrootmode=open></template></div>`:      true,
		`<div><p><template shadowroot=closed></template></p></div>`: true,
		`<div><template data-shadowrootmode=open></template></div>`: false,
		`<div shadowrootmode=open>x</div>`:                          false,
	} {
		body, _ := lecture.BodyOf(html)
		if got := shadowRoot(body); got != want {
			t.Errorf("%s: %v, %v wanted", html, got, want)
		}
	}
}

// outline writes what differs between two trees: an attribute, a text, a comment, where an element
// ends; never a noscript.
func TestOutline(t *testing.T) {
	out := func(src string) string {
		doc, err := html.Parse(strings.NewReader(src))
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		outline(&b, doc)
		return b.String()
	}
	for _, pair := range [][2]string{
		{`<p class=a>x</p>`, `<p class=b>x</p>`},
		{`<p>x</p>`, `<p>y</p>`},
		{`<p><!--a--></p>`, `<p><!--b--></p>`},
		{`<b>x</b><i>y</i>`, `<b>x<i>y</i></b>`},
	} {
		if out(pair[0]) == out(pair[1]) {
			t.Errorf("%s and %s outlined alike", pair[0], pair[1])
		}
	}
	if out(`<p>x</p><noscript><img src=a></noscript>`) != out(`<p>x</p><noscript><b>y</b></noscript>`) {
		t.Error("a noscript outlined")
	}
}
