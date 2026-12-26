// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"context"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/fluid-ng/modules/front/internal/lecture"
)

// allocated is what fn allocates, in bytes.
func allocated(fn func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// a style attribute of 64 KiB of all:inherit put about 150 declarations per
// all on its element, before any budget was looked at: 1.28 GiB for one paragraph, 61 GiB for 120.
// One all of a block is left, the one the others give way to: a paragraph costs its parse. (all:
// inherit puts inherit on the properties that place a box, which leaves the text undecided: the
// cost is measured with it, the text read with unset.) The 120 paragraphs share out the alls of
// one and a half: all of the attribute's on each would weigh past the work bound (work.go), and the
// mail would not be read. Under the race detector, what is allocated is not bounded
// (race_on_test.go); the texts and the work bound are checked all the same.
func TestAllCost(t *testing.T) {
	for _, value := range []string{"inherit", "unset"} {
		all := "all:" + value + ";"
		style := strings.Repeat(all, (maxInlineStyle-200)/len(all))
		one := `<p style="` + style + `">Bonjour</p>`
		var r Result
		if n := allocated(func() { r = Extract(context.Background(), Mail{HTML: one}, MaxChars) }); n > 64<<20 && !raceDetector ||
			value == "unset" && r.Text != "Bonjour" {
			t.Fatalf("one paragraph, %s: %d MiB allocated, %+v", value, n>>20, r)
		}
		many := strings.Repeat(`<p style="`+strings.Repeat(all, (maxInlineStyle-200)/len(all)/80)+`">Bonjour</p>`, 120)
		if weightOf(many) > maxWork {
			t.Fatalf("120 paragraphs, %s: past the work bound", value)
		}
		if n := allocated(func() { r = Extract(context.Background(), Mail{HTML: many}, MaxChars) }); n > 1<<30 && !raceDetector ||
			value == "unset" && (!strings.HasPrefix(r.Text, "Bonjour") || r.StylesUnevaluated) {
			t.Fatalf("120 paragraphs, %s: %d MiB allocated, %+v", value, n>>20, r)
		}
		// The same in a sheet's rule that every element matches.
		sheet := "<style>p{" + style + "}</style>" + strings.Repeat("<p>Bonjour</p>", 120)
		if n := allocated(func() { r = Extract(context.Background(), Mail{HTML: sheet}, MaxChars) }); n > 1<<30 && !raceDetector ||
			value == "unset" && !strings.HasPrefix(r.Text, "Bonjour") {
			t.Fatalf("a sheet's rule, %s: %d MiB allocated, %+v", value, n>>20, r)
		}
	}
}

// lastAlls: in one block, an all a later one overrides whole goes; one it does not override stays.
func TestLastAlls(t *testing.T) {
	d := func(prop, value string, weight uint32) decl { return decl{prop: prop, value: value, weight: weight} }
	names := func(ds []decl) string {
		var out []string
		for _, x := range ds {
			out = append(out, x.prop+":"+x.value)
		}
		return strings.Join(out, ";")
	}
	for _, c := range []struct {
		in   []decl
		want string
	}{
		{[]decl{d("all", "inherit", 0), d("color", "red", 0), d("all", "initial", 0)}, "color:red;all:initial"},
		{[]decl{d("all", "inherit", importantWeight), d("all", "initial", 0)}, "all:inherit;all:initial"},
		{[]decl{d("all", "inherit", 0), d("all", "initial", importantWeight)}, "all:initial"},
		{[]decl{d("all", "inherit", 0), {prop: "all", value: "var(--x)", filled: true}}, "all:inherit;all:var(--x)"},
		{[]decl{d("all", "inherit", 0), {prop: "all", value: "unset", cond: true}}, "all:inherit;all:unset"},
		{[]decl{d("all", "inherit", 0), d("all", "red", 0)}, "all:inherit;all:red"},
		{[]decl{d("all", "inherit", 0), d("all", "unset", 0), d("all", "revert", 0)}, "all:revert"},
		{[]decl{d("color", "red", 0), d("all", "inherit", 0)}, "color:red;all:inherit"},
	} {
		if got := names(lastAlls(c.in)); got != c.want {
			t.Errorf("%s: %s, %s wanted", names(c.in), got, c.want)
		}
	}
}

// Past the budget of the declarations applied, an element that adds some is undecided, and one that
// adds none is read: it costs nothing. The deadline is looked at after enough declarations weighed,
// short of 1024 nodes.
func TestAllBudget(t *testing.T) {
	var r Result
	for _, c := range []struct {
		style string
		spent bool
	}{{"all:unset", true}, {"", false}} {
		x := newExtractor(context.Background(), MaxChars, &r, newBudgets(1))
		*x.applies = -1
		p := &html.Node{Type: html.ElementNode, Data: "p", DataAtom: atom.P}
		if c.style != "" {
			p.Attr = []html.Attribute{{Key: "style", Val: c.style}}
		}
		ds, ok := x.declarations(p)
		if gone := len(ds) == 1 && ds[0].prop == "spent"; !ok || gone != c.spent {
			t.Fatalf("past the budget, style %q: %+v", c.style, ds)
		}
	}
	// What all puts is counted before it is put: an element's, and a box generated before it.
	for _, c := range []struct{ sheet, style string }{{"", "all:unset"}, {"p::before{all:unset;content:'x'}", ""}} {
		x := newExtractor(context.Background(), MaxChars, &r, newBudgets(1))
		body, _ := lecture.BodyOf("<style>" + c.sheet + "</style><p style=\"" + c.style + "\">x</p>")
		x.sheets(documentOf(body))
		*x.applies = len(allResets()) - 2
		var el *html.Node
		for n := range documentOf(body).Descendants() {
			if n.Type == html.ElementNode && n.DataAtom == atom.P {
				el = n
			}
		}
		var ds []decl
		if c.sheet == "" {
			ds, _ = x.declarations(el)
		} else {
			ds = x.generatedDecls(el, "before")
		}
		if len(ds) != 1 || ds[0].prop != "spent" {
			t.Errorf("%s%s: all put past the budget: %d declarations", c.sheet, c.style, len(ds))
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// 480 paragraphs, under 1024 nodes: each weighs the 150 or so properties all resets.
	r = Extract(ctx, Mail{HTML: "<style>p{all:unset}</style>" + strings.Repeat("<p>a</p>", 480)}, MaxChars)
	if !r.Truncated || r.Text != markUnevaluated {
		t.Fatalf("a canceled reading of few nodes and much work: %+v", r)
	}
}
