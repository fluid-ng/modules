// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"context"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// TestWiderSelectors: a selector read wider leaves out the pseudo-classes this package does not
// read, functional, dynamic or not known, and nothing else: no combinator, no pseudo-element, no
// attribute test. It reads as the selector without them.
func TestWiderSelectors(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"p:nth-child(2)", "p"},
		{"div:has(b)", "div"},
		{"p:not(.v)", "p"},
		{`p:not(")")`, "p"},
		{`p:has([title="a)b"])`, "p"},
		{`p:is(.a, :not(.b))`, "p"},
		{`p:not(.a\)):empty`, "p"},
		{`p:not([title="a\")"])`, "p"},
		{":is(.z) span", "* span"},
		{"a:hover:not(.v) > .x:empty", "a > .x"},
		{"td:nth-child(2) .x", "td .x"},
		{".a:visited:nth-child(1) + b", ".a + b"},
		{"div:-webkit-any-link ~ p:first-child", "div ~ p:first-child"},
		{"p::before:not(.x)", "p::before"}, // generated content touches no text, read wider or not
		{"p:not(.x)::after", "p::after"},
	} {
		got, ok := parseWider(c.in)
		want, wok := parseSelector(c.want)
		for _, s := range []*selector{&got, &want} {
			for i := range s.parts {
				if s.parts[i].tag == "" {
					s.parts[i].tag = "*" // any, as * reads
				}
			}
		}
		if !ok || !wok || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v %v, want %+v", c.in, got, ok, want)
		}
	}
	for _, in := range []string{
		"*|p", "svg|a", "p::part(x)", "p::-webkit-scrollbar", "p::first-line", "p:first-letter", "p:not(.x",
		`p:not(")`, `p[title="a\"b"]`, "td || p", "p:", "p :nth-child(2)$",
	} {
		if s, ok := parseWider(in); ok {
			t.Errorf("%s: read wider as %+v", in, s)
		}
	}
	// Strictly, a pseudo-class that needs a gesture of the reader does not hold at rest; read wider,
	// it may. One that may hold at rest is not read strictly: it goes through fileWider.
	for _, in := range []string{"a:hover", "a:active", "p:target"} {
		if s, ok := parseSelector(in); !ok || !s.parts[0].never {
			t.Errorf("%s: %+v %v", in, s, ok)
		}
	}
	for _, in := range []string{"a:visited", "a:link", "input:checked", "input:focus", "div:focus-within", "a:focus-visible"} {
		if s, ok := parseSelector(in); ok {
			t.Errorf("%s: read as %+v", in, s)
		}
	}
	if s, ok := parseSelector("a:any-link"); !ok || !s.parts[0].link || s.parts[0].never {
		t.Errorf("a:any-link: %+v %v", s, ok)
	}
	if s, ok := parseWider("a:visited:nth-child(2)"); !ok || s.parts[0].never {
		t.Errorf("a:visited:nth-child(2) read wider: %+v %v", s, ok)
	}
}

// drawn is a selector drawn at random: compounds of the tests this package reads and of
// pseudo-classes it does not (extras), which the test judges itself.
type drawn struct {
	parts []drawnPart
	combs []byte
}

type drawnPart struct {
	tag         string
	id          string
	classes     []string
	first, last bool
	extras      []string
}

func (d drawn) String() string {
	var b strings.Builder
	for i, p := range d.parts {
		if i > 0 {
			if d.combs[i-1] == ' ' {
				b.WriteString(" ")
			} else {
				fmt.Fprintf(&b, " %c ", d.combs[i-1])
			}
		}
		b.WriteString(p.tag)
		if p.id != "" {
			b.WriteString("#" + p.id)
		}
		for _, c := range p.classes {
			b.WriteString("." + c)
		}
		if p.first {
			b.WriteString(":first-child")
		}
		if p.last {
			b.WriteString(":last-child")
		}
		for _, e := range p.extras {
			b.WriteString(e)
		}
		if p.tag == "" && p.id == "" && len(p.classes) == 0 && !p.first && !p.last && len(p.extras) == 0 {
			b.WriteString("*")
		}
	}
	return b.String()
}

var (
	drawnTags    = []string{"div", "span", "b", "section", "em"}
	drawnClasses = []string{"x", "y", "z"}
	drawnExtras  = []string{":nth-child(2)", ":nth-child(2n+1)", ":nth-last-child(1)", ":not(.x)", ":not(span)",
		":empty", ":first-of-type", ":last-of-type", ":only-of-type", ":has(.y)", ":has(> b)", ":is(.x, em)",
		":where(div)", ":hover", ":focus", ":visited", ":not(:hover)"}
)

func drawSelector(r *rand.Rand) drawn {
	var d drawn
	for i := range 1 + r.IntN(3) {
		var p drawnPart
		if r.IntN(2) == 0 {
			p.tag = drawnTags[r.IntN(len(drawnTags))]
		}
		if r.IntN(6) == 0 {
			p.id = []string{"a", "b"}[r.IntN(2)]
		}
		for range r.IntN(2) {
			p.classes = append(p.classes, drawnClasses[r.IntN(len(drawnClasses))])
		}
		p.first, p.last = r.IntN(8) == 0, r.IntN(8) == 0
		for range r.IntN(3) {
			p.extras = append(p.extras, drawnExtras[r.IntN(len(drawnExtras))])
		}
		if i > 0 {
			d.combs = append(d.combs, " >+~"[r.IntN(4)])
		}
		d.parts = append(d.parts, p)
	}
	// At least one test this package does not read.
	last := &d.parts[len(d.parts)-1]
	last.extras = append(last.extras, drawnExtras[r.IntN(len(drawnExtras))])
	return d
}

// drawTree draws a tree of elements under root, some with a text.
func drawTree(r *rand.Rand, root *html.Node, depth int) {
	for range r.IntN(4) {
		n := &html.Node{Type: html.ElementNode, Data: drawnTags[r.IntN(len(drawnTags))]}
		if r.IntN(3) == 0 {
			n.Attr = append(n.Attr, html.Attribute{Key: "class", Val: drawnClasses[r.IntN(len(drawnClasses))]})
		}
		if r.IntN(8) == 0 {
			n.Attr = append(n.Attr, html.Attribute{Key: "id", Val: []string{"a", "b"}[r.IntN(2)]})
		}
		root.AppendChild(n)
		if depth < 3 {
			drawTree(r, n, depth+1)
		}
		if r.IntN(3) == 0 {
			n.AppendChild(&html.Node{Type: html.TextNode, Data: "t"})
		}
	}
}

func elementsOf(n *html.Node) []*html.Node {
	var out []*html.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			out = append(out, c)
		}
	}
	return out
}

// judge says whether the drawn selector touches n, by its own reading: the oracle.
func (d drawn) judge(i int, n *html.Node) bool {
	p := d.parts[i]
	if p.tag != "" && n.Data != p.tag || p.id != "" && attr(n, "id") != p.id {
		return false
	}
	classes := strings.Fields(attr(n, "class"))
	for _, c := range p.classes {
		if !slices.Contains(classes, c) {
			return false
		}
	}
	var siblings []*html.Node
	if n.Parent != nil {
		siblings = elementsOf(n.Parent)
	} else {
		siblings = []*html.Node{n}
	}
	at := slices.Index(siblings, n)
	var same []*html.Node
	for _, s := range siblings {
		if s.Data == n.Data {
			same = append(same, s)
		}
	}
	if p.first && at != 0 || p.last && at != len(siblings)-1 {
		return false
	}
	has := func(child bool, ok func(*html.Node) bool) bool {
		var walk func(*html.Node) bool
		walk = func(m *html.Node) bool {
			for _, c := range elementsOf(m) {
				if ok(c) || !child && walk(c) {
					return true
				}
			}
			return false
		}
		return walk(n)
	}
	class := func(m *html.Node, c string) bool { return slices.Contains(strings.Fields(attr(m, "class")), c) }
	for _, e := range p.extras {
		holds := false
		switch e {
		case ":nth-child(2)":
			holds = at == 1
		case ":nth-child(2n+1)":
			holds = at%2 == 0
		case ":nth-last-child(1)":
			holds = at == len(siblings)-1
		case ":not(.x)":
			holds = !class(n, "x")
		case ":not(span)":
			holds = n.Data != "span"
		case ":empty":
			holds = n.FirstChild == nil
		case ":first-of-type":
			holds = same[0] == n
		case ":last-of-type":
			holds = same[len(same)-1] == n
		case ":only-of-type":
			holds = len(same) == 1
		case ":has(.y)":
			holds = has(false, func(m *html.Node) bool { return class(m, "y") })
		case ":has(> b)":
			holds = has(true, func(m *html.Node) bool { return m.Data == "b" })
		case ":is(.x, em)":
			holds = class(n, "x") || n.Data == "em"
		case ":where(div)":
			holds = n.Data == "div"
		case ":not(:hover)":
			holds = true
		}
		if !holds {
			return false
		}
	}
	if i == 0 {
		return true
	}
	switch d.combs[i-1] {
	case '>':
		return n.Parent != nil && n.Parent.Type == html.ElementNode && d.judge(i-1, n.Parent)
	case ' ':
		for a := n.Parent; a != nil && a.Type == html.ElementNode; a = a.Parent {
			if d.judge(i-1, a) {
				return true
			}
		}
	case '+':
		return at > 0 && d.judge(i-1, siblings[at-1])
	case '~':
		for _, s := range siblings[:at] {
			if d.judge(i-1, s) {
				return true
			}
		}
	}
	return false
}

// TestWiderSuperset: on trees drawn at random, every element a selector touches, as the test
// reads it, is one its reading wider touches.
func TestWiderSuperset(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 11))
	touched, wider := 0, 0
	for range 20000 {
		d := drawSelector(r)
		s := d.String()
		sel, ok := parseWider(s)
		if !ok {
			t.Fatalf("%s: not read wider", s)
		}
		root := &html.Node{Type: html.ElementNode, Data: "div"}
		drawTree(r, root, 0)
		left := 1 << 20
		m := matcher{left: &left, memo: map[memoKey]bool{}}
		var walk func(n *html.Node)
		walk = func(n *html.Node) {
			for _, c := range elementsOf(n) {
				is := d.judge(len(d.parts)-1, c)
				may, _ := m.matches(&sel, c)
				if is && !may {
					t.Fatalf("%s touches a %s that its reading wider does not", s, c.Data)
				}
				if is {
					touched++
				}
				if may {
					wider++
				}
				walk(c)
			}
		}
		walk(root)
	}
	if touched < 1000 || wider <= touched {
		t.Errorf("touched %d, wider %d: the draw proves nothing", touched, wider)
	}
	t.Logf("elements touched %d, by the readings wider %d", touched, wider)
}

// FuzzWider: parseWider reads every selector parseSelector reads, and touches every element it
// touches.
func FuzzWider(f *testing.F) {
	for _, s := range []string{"p:nth-child(2)", "a:hover > .x:empty", `p:not(")")`, `p:not(.a\))`, "p::first-line",
		"td || p", "*|p", ":is(.x) b", "div.x p#a:first-child", "a:visited"} {
		f.Add(s)
	}
	doc, err := html.Parse(strings.NewReader(`<div class="x"><p id="a">t</p><span class="y"><b>u</b></span></div>` +
		`<p class="x y">v</p><a href="#">w</a><em class="z">z</em>`))
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, s string) {
		strict, sok := parseSelector(s)
		wide, wok := parseWider(s)
		if sok && !wok {
			t.Fatalf("%q: read, not read wider", s)
		}
		if !sok {
			return
		}
		left := 1 << 20
		m := matcher{left: &left, memo: map[memoKey]bool{}}
		var walk func(n *html.Node)
		walk = func(n *html.Node) {
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.ElementNode && first(m.matches(&strict, c)) && !first(m.matches(&wide, c)) {
					t.Fatalf("%q touches a %s that its reading wider does not", s, c.Data)
				}
				walk(c)
			}
		}
		walk(doc)
	})
}

// TestWiderWeight: the declarations of a rule read wider are under condition, of a specificity
// that may be any. A sure declaration of the mail does not leave them out, nor they it, whatever
// their weight; a rule of the pane of a specificity above their recomputed one does not either.
func TestWiderWeight(t *testing.T) {
	wide := decl{prop: "display", value: "block", cond: true, weight: anySpecificity}
	sure := decl{prop: "display", value: "none", weight: 1 << 8}
	if rules, _ := weighed([]decl{sure, wide}, nil); len(rules) != 2 {
		t.Errorf("weighed: %+v", rules)
	}
	page := decl{prop: "color", value: "#000", page: true, weight: 1<<8 | 2}
	white := decl{prop: "color", value: "#fff", cond: true, weight: anySpecificity}
	if rules, _ := overridden([]decl{page, white}, nil); !slices.ContainsFunc(rules, func(d decl) bool { return d.value == "#fff" }) {
		t.Errorf("overridden: %+v", rules)
	}
	// As filed: p:nth-child(2) counts more than p, which a rule of the pane of an id would override.
	x := newExtractor(context.Background(), MaxChars, &Result{}, newBudgets(1))
	x.index = map[string][]*rule{}
	x.fileWider("p:nth-child(2)", []decl{{prop: "color", value: "#fff"}})
	id := decl{prop: "color", value: "#000", page: true, weight: 1 << 16}
	for _, rs := range x.index {
		for _, r := range rs {
			d := r.decls[0]
			d.weight |= r.weight
			if rules, _ := overridden([]decl{id, d}, nil); !d.cond || !slices.ContainsFunc(rules, func(d decl) bool { return d.value == "#fff" }) {
				t.Errorf("filed wider: %+v, overridden: %+v", d, rules)
			}
		}
	}
	if len(x.index) != 1 {
		t.Errorf("filed wider: %v", x.index)
	}
	// .x is hidden; td:nth-child(2) .x shows it in the second column only. Read wider, it shows
	// nothing: the text stays out where the selector does not hold, and where it does, the pane
	// shows a text the model does not read, which only costs.
	for _, column := range []string{`<td><p class="x">SECRET</p></td><td>b</td>`, `<td>a</td><td><p class="x">SECRET</p></td>`} {
		r := Extract(context.Background(), Mail{HTML: `<style>.x{display:none} td:nth-child(2) .x{display:block}</style>` +
			`<p>VISIBLE</p><table><tr>` + column + `</tr></table>`}, MaxChars)
		if strings.Contains(r.Text, "SECRET") || !strings.Contains(r.Text, "VISIBLE") {
			t.Errorf("%s: %q", column, r.Text)
		}
	}
}

// first is the first of two results.
func first(a, _ bool) bool { return a }
