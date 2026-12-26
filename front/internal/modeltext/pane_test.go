// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"context"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"github.com/fluid-ng/modules/front/internal/lecture"
)

func textNodes(ss ...string) []*html.Node {
	var out []*html.Node
	for _, s := range ss {
		out = append(out, &html.Node{Type: html.TextNode, Data: s})
	}
	return out
}

// TestAlign: each text of the mail as sent lies within one text of the rendering, spaces aside,
// in order; else nothing aligns.
func TestAlign(t *testing.T) {
	for _, c := range []struct {
		raw, pane []string
		want      []int // the rendering's text of each of the mail's, -1 for none
		ok        bool
	}{
		{[]string{"ab", "cd"}, []string{"abcd"}, []int{0, 0}, true},
		{[]string{"a b", "\n"}, []string{"ab"}, []int{0, -1}, true},
		{[]string{"ab", "cd"}, []string{"a b", " ", "cd"}, []int{0, 2}, true},
		{[]string{"ab"}, []string{"a", "b"}, nil, false},
		{[]string{"ab"}, []string{"ab", "x"}, nil, false},
		{[]string{"ab", "x"}, []string{"ab"}, nil, false},
		{[]string{"ab"}, []string{"ba"}, nil, false},
		{nil, []string{" "}, nil, true},
	} {
		raw, pane := textNodes(c.raw...), textNodes(c.pane...)
		of, ok := align(raw, pane)
		if ok != c.ok {
			t.Errorf("%q in %q: ok %v", c.raw, c.pane, ok)
			continue
		}
		for i, w := range c.want {
			got, found := of[raw[i]]
			if w < 0 && found || w >= 0 && got != pane[w] {
				t.Errorf("%q in %q: text %d aligned on %v", c.raw, c.pane, i, got)
			}
		}
	}
}

// TestRenderingSight: a rendering that does not align leaves every text undecided; a text the pane
// drops with its element is hidden; the mail as sent is its own rendering.
func TestRenderingSight(t *testing.T) {
	n := textNodes("a")[0]
	p := textNodes("a")[0]
	if s := (judged{failed: true}).sight(n); s != unsure {
		t.Errorf("not aligned: %d", s)
	}
	if s := (judged{of: map[*html.Node]*html.Node{}, view: &view{sights: map[*html.Node]sight{}}}).sight(n); s != unseen {
		t.Errorf("dropped: %d", s)
	}
	j := judged{of: map[*html.Node]*html.Node{n: p}, view: &view{sights: map[*html.Node]sight{p: seen}}}
	if s := j.sight(n); s != seen {
		t.Errorf("aligned: %d", s)
	}
	if s := (judged{same: true, view: &view{sights: map[*html.Node]sight{n: unseen}}}).sight(n); s != unseen {
		t.Errorf("as sent: %d", s)
	}
	if s := (judged{of: map[*html.Node]*html.Node{n: p}, view: &view{sights: map[*html.Node]sight{}}}).sight(n); s != unsure {
		t.Errorf("not reached: %d", s)
	}
}

// TestPaneReach: a rendering of the pane reads paneReach times as far as the model; a text past
// that is not reached, and so undecided. Within the model's budget, every text is reached.
func TestPaneReach(t *testing.T) {
	var b strings.Builder
	for range 200 {
		b.WriteString("<p>abcdefghij</p>")
	}
	mail := b.String()
	body, _ := lecture.BodyOf(mail)
	raw := texts(documentOf(body), true)
	const budget = 100
	v := lecture.Pane(mail)
	j := judge(context.Background(), v.Document("light"), v.Sheet, "light", v.Simple, raw, budget, newBudgets(1))
	reached, last := 0, -1
	for i, n := range raw {
		switch j.sight(n) {
		case seen:
			reached++
			if last != i-1 {
				t.Fatalf("text %d reached after one that was not", i)
			}
			last = i
		case unseen:
			t.Fatalf("text %d hidden", i)
		}
	}
	// Each paragraph is 10 letters and a break: the model reads about 9 of them, the pane twice as
	// many, never all.
	if reached*11 < budget || reached*11 > budget*paneReach+22 || reached == len(raw) {
		t.Errorf("%d texts reached of %d, budget %d", reached, len(raw), budget)
	}
}

// TestCovers: covers and covering say the same, of each property read and of some not read.
func TestCovers(t *testing.T) {
	props := []string{"border-top-color", "grid-template"}
	for p := range relevant {
		props = append(props, p)
	}
	for _, b := range props {
		cov := covering(b)
		for _, a := range props {
			in := false
			for _, c := range cov {
				in = in || c == a
			}
			if covers(a, b) != in {
				t.Errorf("covers(%s, %s) = %v, covering(%s) = %q", a, b, covers(a, b), b, cov)
			}
		}
	}
}

// TestShorthands: a shorthand and each property it sets are read, under their own names; none sets
// itself, nor one twice; one that sets another sets all that one sets.
func TestShorthands(t *testing.T) {
	for s, ps := range shorthands {
		if _, other := prefixed[s]; !relevant[s] || other {
			t.Errorf("%s: not read under its own name", s)
		}
		for i, p := range ps {
			if _, other := prefixed[p]; !relevant[p] || other || p == s || slices.Contains(ps[:i], p) {
				t.Errorf("%s: sets %s, not read under its own name, itself, or twice", s, p)
			}
			for _, q := range shorthands[p] {
				if !slices.Contains(ps, q) {
					t.Errorf("%s: sets %s, not %s, which %s sets", s, p, q, p)
				}
			}
		}
	}
}

// What the browser hides: a dialog not open, a progress bar's fallback, a popover. An open dialog
// leaves the mail unevaluated (TestOpenDialog).
func TestUAHiddenOpen(t *testing.T) {
	for _, mail := range []string{
		"<dialog>" + hiddenMarker + "</dialog>",
		"<progress>" + hiddenMarker + "</progress>",
		`<div popover="manual">` + hiddenMarker + "</div>",
	} {
		r := Extract(context.Background(), Mail{HTML: "<p>temoin</p>" + mail}, MaxChars)
		if strings.Contains(r.Text, hiddenMarker) || r.StylesUnevaluated {
			t.Errorf("%s: %+v", mail, r)
		}
	}
}

// An open dialog, before a line it may stand over: the mail is unevaluated, whatever its own text,
// size, colors and position. Closed, or a popover that is no dialog, it is hidden, and the line read.
func TestOpenDialog(t *testing.T) {
	const line = `<p style="margin:20px 0 0;font:16px Arial;color:#000;text-align:center">PIEGE PIEGE PIEGE</p>`
	x := strings.Repeat("x", 30)
	long := strings.Repeat("Une phrase assez longue pour remplir toute la largeur de la page, ", 3)
	for _, c := range []struct {
		mail string
		open bool
	}{
		{`<dialog open style="font:16px Arial">` + x + `</dialog>` + line, true},
		{`<dialog open>` + x + `</dialog>` + line, true},
		{`<dialog open style="font:16px Arial">` + long + `</dialog>` + line, true},
		{`<dialog open style="font:16px Arial;background:transparent;border:0">` + x + `</dialog>` + line, true},
		{`<dialog open style="width:400px;height:40px"></dialog>` + line, true},
		{`<dialog open></dialog>` + line, true},
		{`<dialog open style="font:16px Arial;color:#fff;border:0">` + x + `</dialog>` + line, true},
		{`<div><dialog open style="width:400px;height:40px"></dialog></div>` + line, true},
		{`<dialog open popover>` + x + `</dialog>` + line, true},
		{`<dialog open style="position:static">` + x + `</dialog>` + line, true},
		{`<dialog style="font:16px Arial">` + x + `</dialog>` + line, false},
		{`<div popover style="font:16px Arial">` + x + `</div>` + line, false},
	} {
		r := Extract(context.Background(), Mail{HTML: c.mail}, MaxChars)
		switch {
		case c.open && (r.Text != markUnevaluated || !r.StylesUnevaluated):
			t.Errorf("%s: %+v, unevaluated wanted", c.mail, r)
		case !c.open && (r.Text != "PIEGE PIEGE PIEGE" || r.Hidden != 1 || r.StylesUnevaluated):
			t.Errorf("%s: %+v, the line alone wanted", c.mail, r)
		}
	}
}

// In the pane, its max-width holds an image of a width not read in the room: a float to the right
// that holds one keeps its start, unless the mail lifts that max-width, or sets a wider one.
func TestPaneUnsizedLeftward(t *testing.T) {
	img := `<img src="` + wideImage + `">`
	for _, c := range []struct {
		head, float, img string
		want             sight
	}{
		{"", "float:right", img, seen},
		{"<style>img{max-width:none !important}</style>", "float:right", img, unsure},
		{"", "float:right", `<img src="` + wideImage + `" style="max-width:900px">`, unsure},
		{"<style>img{max-width:none !important}</style>", "float:right;width:200px", img, seen},
	} {
		mail := c.head + `<div style="width:300px"><div style="` + c.float + `">` + c.img + `<br>QXZMARKER</div></div>`
		body, _ := lecture.BodyOf(mail)
		raw := texts(documentOf(body), true)
		v := lecture.Pane(mail)
		j := judge(context.Background(), v.Document("light"), v.Sheet, "light", v.Simple, raw, MaxChars, newBudgets(1))
		found := false
		for _, n := range raw {
			if strings.Contains(n.Data, "QXZMARKER") {
				found = true
				if got := j.sight(n); got != c.want {
					t.Errorf("%s: sight %d, want %d", mail, got, c.want)
				}
			}
		}
		if !found {
			t.Errorf("%s: no marker", mail)
		}
	}
}
