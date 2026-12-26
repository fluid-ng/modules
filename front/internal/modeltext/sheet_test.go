// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/fluid-ng/modules/front/internal/lecture"
)

// dumpSheet writes rules as the tests compare them.
func dumpSheet(rs []*sheetRule, indent string, b *strings.Builder) {
	for _, r := range rs {
		if r.at != "" {
			fmt.Fprintf(b, "%s%s [%s]\n", indent, r.at, r.prelude)
		} else {
			fmt.Fprintf(b, "%s%q approx=%v\n", indent, r.selectors, r.approx)
		}
		for _, d := range r.decls {
			fmt.Fprintf(b, "%s  %s: %q imp=%v\n", indent, d.prop, d.value, d.important)
		}
		dumpSheet(r.rules, indent+"  ", b)
	}
}

// TestSheetReader holds the reader of stylesheets to CSS Syntax 3, nesting included, as WebKit,
// Blink and Gecko read: a rule after a stray } or ; at the top is dropped, a string ends at its
// line, a } in parentheses closes nothing, a comment in a string is none, a declaration that
// holds a block is a nested rule.
func TestSheetReader(t *testing.T) {
	for _, c := range []struct {
		sheet    string
		complete bool
		want     string
	}{
		{"div{color:#000; p{display:none}}", true,
			`["div"] approx=false
  color: "#000" imp=false
["div p"] approx=false
  display: "none" imp=false
`},
		{"div {\n  color: #000;\n  p{display: none;\n}\n", true,
			`["div"] approx=false
  color: "#000" imp=false
["div p"] approx=false
  display: "none" imp=false
`},
		{"div{color:#000; & p{display:none}}", true,
			`["div"] approx=false
  color: "#000" imp=false
["div p"] approx=false
  display: "none" imp=false
`},
		{"div, span{color:#000; .x &{display:none} &.y{opacity:0} >b{z-index:1}}", true,
			`["div" "span"] approx=false
  color: "#000" imp=false
[".x div" ".x span"] approx=true
  display: "none" imp=false
["div.y" "span.y"] approx=false
  opacity: "0" imp=false
["div >b" "span >b"] approx=false
  z-index: "1" imp=false
`},
		{"div{color:#000;@media screen{display:none; p{color:red}}}", true,
			`["div"] approx=false
  color: "#000" imp=false
@media [screen]
  ["div"] approx=false
    display: "none" imp=false
  ["div p"] approx=false
    color: "red" imp=false
`},
		{"@supports (display:block){p{display:none}}", true,
			`@supports [(display:block)]
  ["p"] approx=false
    display: "none" imp=false
`},
		{"p{color:red}}p{display:none} q{x:y}", true,
			`["p"] approx=false
  color: "red" imp=false
["q"] approx=false
  x: "y" imp=false
`},
		{"a{color:red}; p{display:none} q{x:y}", true,
			`["a"] approx=false
  color: "red" imp=false
["q"] approx=false
  x: "y" imp=false
`},
		{"p{;display:none ! IMPORTANT}", true,
			`["p"] approx=false
  display: "none" imp=true
`},
		{"@\\6d edia print{p{display:none}} @import url(http://x/y.css) screen; @font-face{font-family:\"X\";src:url(data:font/woff2;base64,AAAA)} @keyframes k{from{opacity:0}} p{animation:k 1s}", true,
			`@media [print]
  ["p"] approx=false
    display: "none" imp=false
@import [url(http://x/y.css) screen]
@font-face []
  font-family: "\"X\"" imp=false
  src: "url(data:font/woff2;base64,AAAA)" imp=false
@keyframes [k]
["p"] approx=false
  animation: "k 1s" imp=false
`},
		{"p{font-family:\"/*\"} div{display:none} b{x:\"*/\"}", true,
			`["p"] approx=false
  font-family: "\"/*\"" imp=false
["div"] approx=false
  display: "none" imp=false
["b"] approx=false
  x: "\"*/\"" imp=false
`},
		{"p{content:\"abc\n} div{display:none}", true,
			`["p"] approx=false
  content: "\"abc" imp=false
["div"] approx=false
  display: "none" imp=false
`},
		{"p{color:rgb(0,0,0}; display:none} div{display:none}", true,
			`["p"] approx=false
  color: "rgb(0,0,0}; display:none} div{display:none}" imp=false
`},
		{"<!-- p{display:none} -->", true,
			`["p"] approx=false
  display: "none" imp=false
`},
		{"a:hover{color:red} a:not(.x){display:none}", true,
			`["a:hover"] approx=false
  color: "red" imp=false
["a:not(.x)"] approx=false
  display: "none" imp=false
`},
		{"div{a:hover{color:red}}", true,
			`["div"] approx=false
["div a:hover"] approx=false
  color: "red" imp=false
`},
		{"@media screen{color:red; p{display:none}}", true,
			`@media [screen]
  ["p"] approx=false
    display: "none" imp=false
`},
		{"p\\{x{display:none}", true,
			`["p\\{x"] approx=false
  display: "none" imp=false
`},
	} {
		left := maxTokens
		rs, complete := readSheet(c.sheet, &left)
		var b strings.Builder
		dumpSheet(rs, "", &b)
		if b.String() != c.want || complete != c.complete {
			t.Errorf("%q: complete %v\n%s\nwant %v\n%s", c.sheet, complete, b.String(), c.complete, c.want)
		}
	}
}

// A sheet nested deeper than maxDepth, or longer than its tokens allow, is not complete.
func TestSheetReaderBounds(t *testing.T) {
	left := maxTokens
	if _, complete := readSheet(strings.Repeat("@media screen{", maxDepth+1)+"p{display:none}"+strings.Repeat("}", maxDepth+1), &left); complete {
		t.Error("too deep: complete")
	}
	left = 10
	if _, complete := readSheet(strings.Repeat("p{color:red}", 10), &left); complete {
		t.Error("too long: complete")
	}
	left = maxTokens
	if _, complete := readSheet(strings.Repeat("@media screen{", maxDepth-1)+"p{display:none}"+strings.Repeat("}", maxDepth-1), &left); !complete {
		t.Error("deep enough: not complete")
	}
}

// TestMediaQueries: the conditions a mail's rules apply under. Those of the screen apply, those of
// print and speech do not; the reader's scheme decides prefers-color-scheme where it is known;
// any other may apply or not.
func TestMediaQueries(t *testing.T) {
	type verdict struct{ applies, maybe bool }
	always, never, maybe := verdict{true, false}, verdict{false, true}, verdict{true, true}
	for _, c := range []struct {
		query               string
		light, dark, either verdict
	}{
		{"", always, always, always},
		{"screen", always, always, always},
		{"ONLY  Screen", always, always, always},
		{"print", never, never, never},
		{"print, screen", always, always, always},
		{"speech", never, never, never},
		{"(prefers-color-scheme: dark)", never, always, maybe},
		{"screen and ( prefers-color-scheme : light )", always, never, maybe},
		{"(prefers-color-scheme: light), print", always, never, maybe},
		{"not print", maybe, maybe, maybe},
		{"(min-width: 1px)", maybe, maybe, maybe},
		{"(prefers-color-scheme: dark) and (min-width: 1px)", maybe, maybe, maybe},
		{`\70 rint`, never, never, never},
	} {
		for _, p := range []struct {
			prefers byte
			want    verdict
		}{{schemeLight, c.light}, {schemeDark, c.dark}, {schemeEither, c.either}} {
			x := &extractor{root: rootLook(p.prefers, schemeLight)}
			applies, maybe := x.media(c.query)
			if got := (verdict{applies, maybe}); got != p.want {
				t.Errorf("%q, prefers %c: %v, want %v", c.query, p.prefers, got, p.want)
			}
		}
	}
}

// TestColorSchemes: the scheme an element is drawn in.
func TestColorSchemes(t *testing.T) {
	for _, c := range []struct {
		value           string
		prefers, normal byte
		want            byte
		ok              bool
	}{
		{"dark", schemeLight, schemeLight, schemeDark, true},
		{"light dark", schemeDark, schemeLight, schemeDark, true},
		{"light dark", schemeEither, schemeLight, schemeEither, true},
		{"only light", schemeDark, schemeLight, schemeLight, true},
		{"dark only", schemeLight, schemeLight, schemeDark, true},
		{"foo", schemeLight, schemeDark, schemeDark, true},
		{"normal", schemeLight, schemeLight, 0, false},
		{"only", schemeLight, schemeLight, 0, false},
		{"dark 1x", schemeLight, schemeLight, 0, false},
		{"", schemeLight, schemeLight, 0, false},
	} {
		got, ok := listScheme(c.value, c.prefers, c.normal)
		if got != c.want || ok != c.ok {
			t.Errorf("%q: %c %v, want %c %v", c.value, got, ok, c.want, c.ok)
		}
	}
	in := rootLook(schemeEither, schemeLight)
	for _, c := range []struct {
		decls []decl
		want  byte
	}{
		{nil, schemeLight},
		{[]decl{{prop: "color-scheme", value: "dark"}}, schemeDark},
		{[]decl{{prop: "color-scheme", value: "dark"}, {prop: "color-scheme", value: "light"}}, schemeEither},
		{[]decl{{prop: "color-scheme", value: "dark"}, {prop: "color-scheme", value: "bad value!"}}, schemeDark},
		{[]decl{{prop: "color-scheme", value: "var(--s)", filled: true}}, schemeEither},
		{[]decl{{prop: "color-scheme", value: "light dark"}}, schemeEither},
	} {
		if got := elementScheme(c.decls, in); got != c.want {
			t.Errorf("%v: %c, want %c", c.decls, got, c.want)
		}
	}
}

// TestRemoteAddresses: only Google's fonts are let in, written as Google writes them.
func TestRemoteAddresses(t *testing.T) {
	for href, want := range map[string][]string{
		"https://fonts.googleapis.com/css2?family=Open+Sans:wght@400;700&family=Lato&display=swap": {"open sans", "lato"},
		"https://fonts.googleapis.com/css?family=Roboto:400,700|Open+Sans":                         {"roboto", "open sans"},
		"https://fonts.googleapis.com/css2?family=Roboto&text=abc":                                 {"roboto"},
		"https://fonts.googleapis.com/css2":                                                        nil,
		// &amp; as a <style> holds it: the key it names.
		"https://fonts.googleapis.com/css?family=Nunito+Sans:400,700&amp;display=swap": {"nunito sans"},
		"https://fonts.googleapis.com/css2?family=Roboto&amp;family=Lato":              {"roboto", "lato"},
	} {
		got, ok := googleSheet(href)
		if !ok || !slices.Equal(got, want) {
			t.Errorf("%s: %q %v, want %q", href, got, ok, want)
		}
	}
	for _, href := range []string{
		"http://fonts.googleapis.com/css2?family=Roboto",
		"https://fonts.googleapis.com@autre.example/css2?family=Roboto",
		"https://fonts.googleapis.com.autre.example/css2?family=Roboto",
		"https://www.google.com/url?q=https://fonts.googleapis.com/css2?family=Roboto",
		"https://FONTS.googleapis.com/css2?family=Roboto",
		"https://fonts.googleapis.com/css2?family=Roboto#x",
		"https://fonts.googleapis.com/css3?family=Roboto",
		"https://fonts.googleapis.com/icon?family=Material+Icons",
		"https://fonts.googleapis.com:8443/css2?family=Roboto",
		"//fonts.googleapis.com/css2?family=Roboto",
		"https://fonts.googleapis.com/css2?family=Roboto%",
		"https://fonts.googleapis.com/css?family=Roboto&effect=shadow-multiple",
		// amp; before a key out of the list, or twice, or before a value out of the list.
		"https://fonts.googleapis.com/css?family=Roboto&amp;effect=fire",
		"https://fonts.googleapis.com/css?family=Roboto&amp;amp;display=swap",
		"https://fonts.googleapis.com/css?family=Roboto&amp;display=bogus",
		"https://fonts.googleapis.com/css?family=Roboto&amp;subset=latin;effect=fire",
		// A server that splits on ";" too would read effect= there.
		"https://fonts.googleapis.com/css?family=Roboto&display=swap;effect=fire",
		"https://fonts.googleapis.com/css?family=Roboto;effect=fire",
		"https://fonts.googleapis.com/css?family=Roboto&text=a;effect=fire",
		"https://fonts.googleapis.com/css?family=Roboto&subset=latin;effect=fire",
		// A server that decodes the query before it splits it on ";" too: no ";", no "%" outside a
		// family's name.
		"https://fonts.googleapis.com/css?family=Roboto&text=a;effect%3Dfire",
		"https://fonts.googleapis.com/css?family=Roboto&subset=latin%3Beffect%3Dfire",
		"https://fonts.googleapis.com/css?family=Roboto&display=bogus",
	} {
		if _, ok := googleSheet(href); ok {
			t.Errorf("%s: let in", href)
		}
	}
	for _, href := range []string{"https://fonts.gstatic.com/s/roboto/v30/KFOmCnqEu92Fr1Mu4mxK.woff2",
		"https://fonts.googleapis.com/css?family=Roboto&subset=latin,latin-ext&display=optional"} {
		if !googleFont.MatchString(href) && !googleCSS.MatchString(href) {
			t.Errorf("%s: not of Google", href)
		}
		if strings.Contains(href, "googleapis") {
			if _, ok := googleSheet(href); !ok {
				t.Errorf("%s: not let in", href)
			}
		}
	}
	for _, href := range []string{"http://fonts.gstatic.com/s/roboto/v30/a.woff2", "https://fonts.gstatic.com@autre.example/s/roboto/a.woff2",
		"https://fonts.gstatic.com/s/roboto/../../s/redactedscript/v1/a.woff2", "https://fonts.gstatic.com/s/roboto/./a.woff2",
		"https://fonts.gstatic.com/s/roboto/", "https://fonts.gstatic.com/s/roboto", "https://fonts.gstatic.com/l/font?kit=x"} {
		if googleFont.MatchString(href) {
			t.Errorf("%s: a font of Google", href)
		}
	}
}

// TestRemoteLoads: what a sheet in a mail loads, and what it leaves undecided.
func TestRemoteLoads(t *testing.T) {
	for _, c := range []struct {
		sheet  string
		blind  bool
		unread []string
	}{
		{"@import url(https://autre.example/x.css);", true, nil},
		{`@import "https://fonts.googleapis.com/css2?family=Zzyzx+Inconnue";`, false, []string{"zzyzx inconnue"}},
		{"@font-face{font-family:Z;src:url(https://autre.example/f.woff2)}", true, nil},
		{"@font-face{font-family:'Z 1';src:url(data:font/woff2;base64,AAAA)}", false, []string{"z 1"}},
		{"@font-face{font-family:Z;src:url(cid:police1)}", false, []string{"z"}},
		{"@font-face{font-family:Z;src:local(Wingdings)}", false, []string{"z"}},
		{"@font-face{font-family:Z;src:local(Arial)}", false, nil},
		{"@font-face{font-family:Z;src:url(https://fonts.gstatic.com/s/redactedscript/v1/a.woff2)}", false, []string{"z"}},
		{"@font-face{font-family:Z;src:url(https://fonts.gstatic.com/s/roboto/v30/a.woff2) format('woff2')}", false, nil},
		{`@import url("data:text/css,@import url(https://autre.example/x.css);");`, true, nil},
		// A counter style: markers of any size, drawn where the list is not known.
		{"@counter-style s{system:cyclic;symbols:'x'}", true, nil},
		{"@media screen{@counter-style s{system:cyclic;symbols:'x'}}", true, nil},
		{"li::marker{color:red}", false, nil},
		// A selector of a marker read in part is widened; not read even so, blind.
		{"li:has(b)::marker{color:red}", false, nil},
		{"li >>> b::marker{color:red}", true, nil},
	} {
		x := newExtractor(context.Background(), MaxChars, &Result{}, newBudgets(1))
		body, _ := lecture.BodyOf("<style>" + c.sheet + "</style><p>x</p>")
		x.sheets(documentOf(body))
		var unread []string
		for f := range x.unreadFonts {
			unread = append(unread, f)
		}
		slices.Sort(unread)
		if x.blind != c.blind || !slices.Equal(unread, c.unread) {
			t.Errorf("%s: blind %v unread %q, want %v %q", c.sheet, x.blind, unread, c.blind, c.unread)
		}
	}
}

func TestDataText(t *testing.T) {
	for href, want := range map[string]string{
		"data:text/css,p%7Bdisplay:none%7D":             "p{display:none}",
		"DATA:text/css;base64,cC50e2Rpc3BsYXk6bm9uZX0=": "p.t{display:none}",
		"data:;base64,cC50e2Rpc3Bs YXk6bm9uZX0":         "p.t{display:none}",
		"data:text/css;charset=utf-8;base64,cHt9":       "p{}",
		"data:text/css,%":                               "%",
	} {
		if got, ok := dataText(href); !ok || got != want {
			t.Errorf("%s: %q %v, want %q", href, got, ok, want)
		}
	}
	if _, ok := dataText("https://x/y.css"); ok {
		t.Error("not data: read as data:")
	}
}

// TestSheetNotReadWhole: a sheet not read in full, nested past the bound, past the budget of
// tokens, or imported past maxImports, leaves the whole text undecided: what its part not read
// hides is not known. A mail that chooses the size of its sheet must not turn off what is read.
func TestSheetNotReadWhole(t *testing.T) {
	const hide = "p.t{display:none}"
	deep := strings.Repeat("@media all{", maxDepth+2) + hide + strings.Repeat("}", maxDepth+2)
	escape := strings.NewReplacer("{", "%7B", "}", "%7D", " ", "%20").Replace
	// imports nests a sheet in n @import of data: addresses, each written in the one around it.
	imports := func(n int) string {
		sheet := hide
		for range n {
			var b strings.Builder
			for _, c := range []byte(sheet) {
				fmt.Fprintf(&b, "%%%02X", c)
			}
			sheet = `@import url("data:text/css,` + b.String() + `");`
		}
		return "<style>" + sheet + "</style>"
	}
	const body = `<p>VISIBLE</p><p class="t">SECRET</p>`
	for _, head := range []string{
		"<style>" + deep + "</style>",
		`<link rel="stylesheet" href="data:text/css,` + escape(deep) + `">`,
		`<style>@import url("data:text/css,` + escape(deep) + `");</style>`,
		"<style>" + strings.Repeat("a ", maxTokens) + "</style><style>" + hide + "</style>",
		imports(maxImports + 1),
	} {
		r := Extract(context.Background(), Mail{HTML: head + body}, MaxChars)
		if strings.Contains(r.Text, "SECRET") || strings.Contains(r.Text, "VISIBLE") || r.Hidden == 0 || !r.StylesUnevaluated {
			t.Errorf("%.80s: %q, hidden %d, unevaluated %v", head, r.Text, r.Hidden, r.StylesUnevaluated)
		}
	}
	// Within the bounds, the sheet is read: what it hides only.
	for _, head := range []string{
		"<style>" + strings.Repeat("@media all{", maxDepth-1) + hide + strings.Repeat("}", maxDepth-1) + "</style>",
		imports(maxImports),
	} {
		r := Extract(context.Background(), Mail{HTML: head + body}, MaxChars)
		if strings.Contains(r.Text, "SECRET") || !strings.Contains(r.Text, "VISIBLE") || r.StylesUnevaluated {
			t.Errorf("%.80s: %q, unevaluated %v", head, r.Text, r.StylesUnevaluated)
		}
	}
}

// paneDocument is the pane's document of a mail, in a theme, and the mail's sheet in it.
func paneDocument(t *testing.T, mail, theme string) (*html.Node, string) {
	t.Helper()
	v := lecture.Pane(mail)
	body, _ := lecture.BodyOf(v.Document(theme))
	if body == nil {
		t.Fatal("no pane document")
	}
	return body, v.Sheet
}

// TestPaneSheetRead: the pane's own stylesheet is read, as the pane's rendering lays the mail out:
// it breaks the words of the mail at the line's end (body), anywhere in a mail drawn in the theme.
func TestPaneSheetRead(t *testing.T) {
	for _, c := range []struct {
		mail string
		wrap int
	}{{`<p style="color:red">x</p>`, 1}, {"<p>x</p>", 2}} {
		for _, theme := range []string{"light", "dark"} {
			body, sheet := paneDocument(t, c.mail, theme)
			x := newExtractor(context.Background(), MaxChars, &Result{}, newBudgets(1))
			x.pane, x.mailSheet = true, sheet
			x.sheets(documentOf(body))
			l, shown, undecided := x.document(body)
			if !shown || undecided || l.frame.wrap != c.wrap {
				t.Errorf("%s, %s: wrap %d shown %v undecided %v, want wrap %d", c.mail, theme, l.frame.wrap, shown, undecided, c.wrap)
			}
		}
	}
}

// TestPaneRulesRead: of the pane's own rules, those this package does not read are for what the
// pane adds (a misleading link's warning, a folded quote), never for the mail's elements; a new one
// must be looked at.
func TestPaneRulesRead(t *testing.T) {
	want := []string{
		"a[data-ailleurs]:is(:hover, :focus-visible)::after",
		"details.cite > summary::-webkit-details-marker",
	}
	for _, mail := range []string{"<p>x</p>", `<p style="color:red">x</p>`} {
		for _, theme := range []string{"light", "dark"} {
			body, sheet := paneDocument(t, mail, theme)
			var unread []string
			var each func(rs []*sheetRule)
			each = func(rs []*sheetRule) {
				for _, r := range rs {
					each(r.rules)
					for _, s := range r.selectors {
						b := s
						if base, _, ok := generated(s); ok {
							b = base
						}
						if _, ok := parseSelector(b); !ok && !slices.Contains(unread, s) {
							unread = append(unread, s)
						}
					}
				}
			}
			var walk func(n *html.Node)
			walk = func(n *html.Node) {
				if n.DataAtom == atom.Style && n.FirstChild != nil && n.FirstChild.Data != sheet {
					left := maxTokens
					rs, complete := readSheet(n.FirstChild.Data, &left)
					if !complete {
						t.Errorf("%s, %s: the pane's sheet is not read whole", mail, theme)
					}
					each(rs)
				}
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					walk(c)
				}
			}
			walk(documentOf(body))
			slices.Sort(unread)
			if !slices.Equal(unread, want) {
				t.Errorf("%s, %s: rules not read %q, want %q", mail, theme, unread, want)
			}
		}
	}
}

// TestPaneDropsNotApplied: what the pane's filter of rules drops (web/corps.go, ruleSafe) is never
// applied in its rendering; what it keeps is. Sheets drawn at random: a rule that hides, in a
// context the pane drops or keeps, among rules that hide nothing.
func TestPaneDropsNotApplied(t *testing.T) {
	dropped := []string{
		"@supports (display:block){%s{display:none}}",
		"@layer a{%s{display:none}}",
		"@media (prefers-color-scheme: dark){%s{display:none}}",
		"@media screen and (prefers-color-scheme:DARK){%s{display:none}}",
		`%s{dis\play:none}`,
		"%s{mso-hide:all}",
		"@font-face{font-family:x}%s{font-family:x;behavior:url(x.htc)}",
	}
	kept := []string{
		"%s{display:none}",
		"@media screen{%s{display:none}}",
		"%s{color:#123456;display:none}",
		"%s{display:none !important;behavior:url(x.htc)}",
		"@media all and (min-width:1px){%s{visibility:hidden}}",
	}
	noise := []string{
		".a{font-weight:bold}", "p.b{margin:0}", "#c{color:#333}", "@media print{.d{display:none}}",
		"@supports (color:red){.e{color:red}}", "div{padding:1px}", ".f{display:none}",
	}
	selectors := []string{".k", "p.k", "#i", "p#i.k", "[class=k]"}
	rnd := rand.New(rand.NewPCG(1, 2))
	for i := range 400 {
		keep := rnd.IntN(2) == 0
		pool := dropped
		if keep {
			pool = kept
		}
		target := fmt.Sprintf(pool[rnd.IntN(len(pool))], selectors[rnd.IntN(len(selectors))])
		rules := []string{target}
		for range rnd.IntN(4) {
			rules = append(rules, noise[rnd.IntN(len(noise))])
		}
		rnd.Shuffle(len(rules), func(a, b int) { rules[a], rules[b] = rules[b], rules[a] })
		mail := "<style>" + strings.Join(rules, "\n") + `</style><p>temoin</p><p id="i" class="k">cible</p>`
		body, _ := lecture.BodyOf(mail)
		raw := texts(documentOf(body), true)
		var target1 *html.Node
		for _, n := range raw {
			if n.Data == "cible" {
				target1 = n
			}
		}
		v := lecture.Pane(mail)
		j := judge(context.Background(), v.Document("light"), v.Sheet, "light", v.Simple, raw, MaxChars, newBudgets(1))
		got := j.sight(target1)
		if keep && got != unseen || !keep && got != seen {
			t.Errorf("%d: %s: sight %d, kept %v (pane sheet %q)", i, mail, got, keep, v.Sheet)
		}
	}
}
