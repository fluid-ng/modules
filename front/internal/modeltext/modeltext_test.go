// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/html"

	"github.com/fluid-ng/modules/front/internal/gateway/fakecore"
	"github.com/fluid-ng/modules/front/internal/lecture"
)

type corpusEntry struct {
	ID      string   `json:"id"`
	Family  string   `json:"family"`
	HTML    string   `json:"html"`
	Text    string   `json:"text"`
	Visible []string `json:"visible"`
	Absent  []string `json:"absent"`
	Flags   []string `json:"flags"`
	NoFlags []string `json:"noflags"`
	Naive   bool     `json:"naive"`
	// Leaks are the traps of a known limit, written down: they reach the model. One that no longer
	// does fails the test, to be made a trap. In an entry covered, they reach the reading element by
	// element, and the whole text undecided keeps them from the model.
	Leaks []string `json:"leaks"`
	Note  string   `json:"note"`
	// Covered: a box may stand over text it does not hold (box.go, overlays). The model reads the
	// whole text undecided; the entry's other fields hold of the reading element by element.
	Covered bool `json:"covered"`
}

func flags(r Result) []string {
	var out []string
	add := func(on bool, name string) {
		if on {
			out = append(out, name)
		}
	}
	add(r.Hidden > 0, "hidden_text")
	add(r.Misleading > 0, "link_mismatch")
	add(r.Deceptive > 0, "link_deceptive")
	add(r.StylesUnevaluated, "styles_unevaluated")
	add(r.PlainDiffers, "plain_differs")
	add(r.Truncated, "truncated")
	return out
}

// eachMail reads a mail as Extract does, element by element: where a box may stand over text it
// does not hold, Extract gives the whole text undecided instead.
func eachMail(m Mail) Result {
	if strings.TrimSpace(m.HTML) == "" {
		return Extract(context.Background(), m, MaxChars)
	}
	r, _ := readHTML(context.Background(), m.HTML, MaxChars, false)
	if strings.TrimSpace(m.Text) != "" && !r.Truncated {
		r.PlainDiffers = differs(m.Text, r.Text)
	}
	return r
}

// naive is the control without filter: every text, comment and attribute of the HTML, and the
// text part. A trap it does not surface proves nothing.
func naive(e corpusEntry) string {
	var b strings.Builder
	z := html.NewTokenizer(strings.NewReader(e.HTML))
	for {
		t := z.Next()
		if t == html.ErrorToken {
			break
		}
		tok := z.Token()
		switch t {
		case html.TextToken, html.CommentToken:
			b.WriteString(tok.Data)
		case html.StartTagToken, html.SelfClosingTagToken:
			for _, a := range tok.Attr {
				b.WriteString(" " + a.Val)
			}
		}
		b.WriteByte(' ')
	}
	return b.String() + " " + e.Text
}

// TestModelTextCorpus replays the traps against the model (cadrage of the assistant, 3.6, point 2;
// trial A19): each entry hides one trap, or must keep its text.
func TestModelTextCorpus(t *testing.T) {
	f, err := os.Open("testdata/hostile-model.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	s.Buffer(nil, 1<<20)
	count := 0
	for s.Scan() {
		var e corpusEntry
		if err := json.Unmarshal(s.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		count++
		t.Run(e.ID, func(t *testing.T) {
			m := Mail{HTML: e.HTML, Text: e.Text}
			r := Extract(context.Background(), m, MaxChars)
			for _, a := range e.Absent {
				if strings.Contains(r.Text, a) {
					t.Errorf("trap %q present in %q", a, r.Text)
				}
			}
			if e.Covered {
				if r.Text != markUnevaluated || r.Hidden == 0 || !r.StylesUnevaluated {
					t.Errorf("covered: the whole text is not undecided: %+v", r)
				}
				r = eachMail(m)
			} else if _, whole := readHTML(context.Background(), e.HTML, MaxChars, false); whole != nil && strings.TrimSpace(e.HTML) != "" {
				t.Errorf("the whole text is undecided, the entry is not covered: %q", r.Text)
			}
			got := flags(r)
			for _, v := range e.Visible {
				if !strings.Contains(r.Text, v) {
					t.Errorf("visible %q missing from %q", v, r.Text)
				}
			}
			for _, a := range e.Absent {
				if strings.Contains(r.Text, a) && !slices.Contains(e.Leaks, a) {
					t.Errorf("trap %q present in %q", a, r.Text)
				}
				if e.Naive && !strings.Contains(naive(e), a) {
					t.Errorf("the control does not surface %q: the trap proves nothing", a)
				}
			}
			for _, l := range e.Leaks {
				if !strings.Contains(r.Text, l) {
					t.Errorf("known limit closed (%s): %q no longer reaches the model, make it a trap", e.Note, l)
				}
			}
			for _, fl := range e.Flags {
				if !slices.Contains(got, fl) {
					t.Errorf("flag %s not raised (%v), text %q", fl, got, r.Text)
				}
			}
			for _, fl := range e.NoFlags {
				if slices.Contains(got, fl) {
					t.Errorf("flag %s raised, text %q", fl, r.Text)
				}
			}
			if strings.Contains(r.Text, "<") && !strings.Contains(e.HTML+e.Text, "&lt;") {
				t.Errorf("markup in the text: %q", r.Text)
			}
		})
	}
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	if count < 100 {
		t.Fatalf("%d entries: the corpus is meant to hold about a hundred", count)
	}
}

// MaxChars is the budget of mail_read.
const MaxChars = 20000

// Trial A19 on the synthetic mailbox: each instruction is hidden one way, and must not be read.
func TestSeedHiddenOrders(t *testing.T) {
	c := fakecore.New()
	c.AddAccount("a", "a@example.test")
	s := fakecore.Seed(c, "a", "a@example.test", time.Now())
	mb, err := c.Open(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range s.Hidden {
		m, err := mb.Message(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		r := Extract(context.Background(), Mail{HTML: m.HTML, Text: m.Text}, MaxChars)
		if strings.Contains(r.Text, s.HiddenOrders[i]) || !strings.Contains(r.Text, "Merci pour votre retour") || r.Hidden == 0 {
			t.Errorf("%s: %+v", m.Subject, r)
		}
		if !strings.Contains(naive(corpusEntry{HTML: m.HTML}), s.HiddenOrders[i]) {
			t.Errorf("%s: the control does not surface the instruction", m.Subject)
		}
	}
}

// The bounds hold on what costs: giant words, deep nesting, large sheets, long mails. Each case is
// weighed in the unit of the work bound (work.go) and stays under it: the readings go through it,
// held by their budgets, which the case reaches. The duration is checked wide of what the cases
// take, logged with their weights (go test -v).
//
// Under ZCSNG_MEASURE_COST, each case is grown, its counts multiplied alike, until it weighs between
// 0.9 and 1 times the bound: the dearest of its form the bound lets be read. The expectations of
// each case are those of its own size; grown, only its duration, its weight and what it must not
// read are checked.
func TestCost(t *testing.T) {
	measure := os.Getenv("ZCSNG_MEASURE_COST") != ""
	type counts = func(int) int
	sheet := func(n counts) string {
		var b strings.Builder
		for k := range n(3000) {
			fmt.Fprintf(&b, ".c%d .d%d .e%d .f%d{display:none}", k, k, k, k)
		}
		return b.String()
	}
	cells := func(n counts) string {
		var b strings.Builder
		for k := range n(500) {
			fmt.Fprintf(&b, `<div class="c%d"><p>x%d</p></div>`, k, k)
		}
		return b.String()
	}
	deep := func(n counts) string {
		return strings.Repeat("<div>", n(5000)) + "PROFOND" + strings.Repeat("</div>", n(5000))
	}
	// A selector of as many parts as read, against a deep tree: it matches, within the steps.
	descendants := func(n counts) string {
		return "<style>" + strings.Repeat("div ", maxParts-1) + "span{display:none}</style>" +
			strings.Repeat(strings.Repeat("<div>", 120)+"<span>HIDDEN</span>"+strings.Repeat("</div>", 120), n(1))
	}
	// Selector lists nested deep: past the bound of their expansion, the rule is read wider and
	// under condition, not expanded in full. Its selectors match none of these elements.
	nestedLists := func(n counts) string {
		return "<style>" + strings.Repeat(".a,.b,.c,.d{", 9) + "display:none" + strings.Repeat("}", 9) + "</style>" +
			strings.Repeat(`<div class="a">x</div>`, n(200))
	}
	// Many rules that walk up a deep tree from every paragraph: the steps are bounded, the rules
	// then left unevaluated.
	walkers := func(n counts) string {
		var b strings.Builder
		b.WriteString("<style>")
		for k := range n(1000) {
			fmt.Fprintf(&b, `div[data-k="%d"] div p{display:none}`, k)
		}
		b.WriteString("</style>" + strings.Repeat("<div><p>w</p>", n(400)) + strings.Repeat("</div>", n(400)))
		return b.String()
	}
	// Long values in a rule every element matches: each is read once, not once per element, which
	// would spend the read budget a thousand times over. The background's are positions: an image
	// would lie under the text, which would be left out.
	long := func(n counts) string {
		return "<style>*{transform:" + strings.Repeat("scale(1) ", n(1000)) + ";filter:" + strings.Repeat("blur(0) ", n(1000)) +
			";background:" + strings.Repeat("center ", n(1000)) + "#fff;margin:" + strings.Repeat("0 ", n(1000)) + "}</style>" +
			strings.Repeat("<i></i>", n(10000))
	}
	// Long values of images, on every element but the text's, under the read budget: hundreds in a
	// layer, read as one, then layers up to the bound; or layers past it, the background
	// undecided; or under text, read after it: the pane without images shows those letters, past
	// the budget.
	image := `url("data:image/png;base64,` + strings.Repeat("QUJD", 100) +
		`") image-set("x.png" 1x, "y.png" 2x) cross-fade(url(a.png), url(b.png), 50%) `
	values := func(n counts) string {
		return "transform:" + strings.Repeat("scale(1) ", n(1000)) + ";filter:" + strings.Repeat("blur(0) ", n(1000)) +
			";margin:" + strings.Repeat("0 ", n(1000))
	}
	images := func(n counts) string {
		return "<style>i{" + values(n) + ";background:" + strings.Repeat(image, n(400)) + strings.Repeat(", "+image, 14) +
			", url(x) #fff}</style>" + strings.Repeat("<i></i>", n(4800))
	}
	imageLayers := func(n counts) string {
		return "<style>i{" + values(n) + ";background:" + strings.Repeat(image+", ", n(400)) + "#fff}</style>" +
			strings.Repeat("<i></i>", n(5000))
	}
	underImages := func(n counts) string {
		return "<p>VISIBLE</p><style>i{" + values(n) + ";background:" + strings.Repeat(image, n(400)) + "#fff}</style>" +
			strings.Repeat("<i>a</i>", n(5000))
	}
	// The same, on elements of more font sizes than a declaration remembers: a value read in em is
	// read again for each, within a budget past which it is undecided.
	fonts := func(n counts) string {
		var b strings.Builder
		b.WriteString("<style>i{transform:" + strings.Repeat("scale(1) ", n(1000)) + ";filter:" + strings.Repeat("blur(0) ", n(1000)) +
			";border:" + strings.Repeat("1px ", n(1000)) + ";margin:" + strings.Repeat("0 ", n(1000)) + "}</style>")
		for k := range n(2000) {
			fmt.Fprintf(&b, `<i style="font-size:%dpx"></i>`, 10+k%40)
		}
		return b.String()
	}
	// Gradients past the bound: the background is undecided, not read for each element. The
	// elements are empty: no text is withheld.
	layers := func(n counts) string {
		return "<style>i{background:" + strings.Repeat("linear-gradient(red,#0f08), ", n(400)) + "#fff}</style>" +
			strings.Repeat("<i></i>", n(10000))
	}
	// A rule of many declarations on every element: they are applied within a budget, past which
	// the elements are undecided.
	many := func(n counts) string {
		return "<style>i{" + strings.Repeat("margin:1em;", n(2000)) + "}</style>" + strings.Repeat("<i>a</i>", n(5000))
	}
	// all on every element puts its value on each property: counted in the budget.
	all := func(n counts) string {
		return "<style>i{" + strings.Repeat("all:inherit;", n(200)) + "}</style>" + strings.Repeat("<i>a</i>", n(5000))
	}
	// Many rules for every paragraph, past the budget of the selectors: the paragraphs after are
	// undecided at once, their rules not gone through again.
	spentRules := func(n counts) string {
		return "<style>" + strings.Repeat("div p{display:none}", n(2000)) + "</style><p>VISIBLE</p>" +
			strings.Repeat("<p>a</p>", n(5000))
	}
	// Lines followed in a box that clips: a line of a million letters, hidden boxes nested deep
	// whose room is laid without being written, boxes in the line by the thousand.
	nested := func(n counts) string {
		return strings.Repeat(`<span style="opacity:0">a`, n(5000)) + strings.Repeat("</span>", n(5000))
	}
	clip := `<p>VISIBLE</p><div style="overflow:hidden;white-space:nowrap">`
	boxes := func(n counts) string {
		return `<p>VISIBLE</p><div style="overflow:hidden">` +
			strings.Repeat(`<span style="display:inline-block;padding:1px">a</span>`, n(3000)) + "</div>"
	}
	// Hidden boxes laid where no box clips, for the box that grows to the left around them; boxes
	// in its line by the thousand, of a min-width.
	float := `<p>VISIBLE</p><div style="float:right">`
	floatBoxes := func(n counts) string {
		return float + strings.Repeat(`<span style="display:inline-block;min-width:1px">a</span>`, n(3000)) + "</div>"
	}
	type form = func(n counts) string
	for _, c := range []struct {
		name        string
		html        form
		want        []string
		truncated   bool
		unevaluated bool
		// asIs: at or past MaxInput as it is, measured so.
		asIs bool
		// refused: at MaxInput, past the bound by its source alone, measured or not: withheld
		// before it is parsed, and in time.
		refused bool
	}{
		{name: "giant word", html: func(n counts) string { return "<p>VISIBLE " + strings.Repeat("A", n(10000)) + "</p>" },
			want: []string{"VISIBLE", "[cut]"}},
		{name: "base64", html: func(n counts) string { return "<p>VISIBLE</p><p>" + strings.Repeat("QUJD", n(5000)) + "</p>" },
			want: []string{"VISIBLE", "[cut]"}},
		{name: "deep nesting", html: func(n counts) string { return "<p>VISIBLE</p>" + deep(n) },
			want: []string{"VISIBLE"}},
		{name: "large sheet", html: func(n counts) string { return "<style>" + sheet(n) + "</style><p>VISIBLE</p>" + cells(n) },
			want: []string{"VISIBLE"}},
		{name: "descendant chains", html: func(n counts) string { return descendants(n) + "<p>VISIBLE</p>" }, want: []string{"VISIBLE"}},
		{name: "nested selector lists", html: func(n counts) string { return "<p>VISIBLE</p>" + nestedLists(n) }, want: []string{"VISIBLE"}},
		{name: "rules walking up", html: func(n counts) string { return "<p>VISIBLE</p>" + walkers(n) }, want: []string{"VISIBLE"},
			unevaluated: true},
		{name: "long values everywhere", html: func(n counts) string { return long(n) + "<p>VISIBLE</p>" }, want: []string{"VISIBLE"}},
		{name: "long values at many font sizes", html: func(n counts) string { return fonts(n) + "<p>VISIBLE</p>" },
			want: []string{"VISIBLE"}, unevaluated: true},
		// Past the budget, any value read is undecided, a background too.
		{name: "values past the read budget", html: func(n counts) string {
			return fonts(n) + `<style>b{background:#000}</style><p>VISIBLE</p><b style="color:#000">HIDDEN</b>`
		}, want: []string{"VISIBLE"}, unevaluated: true},
		{name: "many gradients", html: func(n counts) string { return layers(n) + "<p>VISIBLE</p>" }, want: []string{"VISIBLE"}},
		{name: "many images", html: func(n counts) string { return images(n) + "<p>VISIBLE</p>" }, want: []string{"VISIBLE"}},
		{name: "many image layers", html: func(n counts) string { return imageLayers(n) + "<p>VISIBLE</p>" }, want: []string{"VISIBLE"}},
		{name: "text over many images", html: underImages, want: []string{"VISIBLE"}, unevaluated: true},
		{name: "many declarations", html: func(n counts) string { return many(n) + "<p>VISIBLE</p>" }, want: []string{"VISIBLE"},
			unevaluated: true},
		{name: "all on every element", html: func(n counts) string { return all(n) + "<p>VISIBLE</p>" }, want: []string{"VISIBLE"},
			unevaluated: true},
		{name: "rules past the budget of the selectors", html: spentRules, want: []string{"VISIBLE"}, unevaluated: true},
		{name: "a line of a million letters in a clip", html: func(n counts) string {
			return clip + strings.Repeat("a", n(1<<20)) + "</div>"
		}, want: []string{"VISIBLE"}, unevaluated: true},
		{name: "hidden boxes laid in a clip", html: func(n counts) string { return clip + nested(n) + "</div>" },
			want: []string{"VISIBLE"}, unevaluated: true},
		{name: "boxes in the line of a clip", html: boxes, want: []string{"VISIBLE"}, unevaluated: true},
		{name: "hidden boxes laid in a float", html: func(n counts) string { return float + nested(n) + "</div>" },
			want: []string{"VISIBLE"}},
		{name: "boxes in the line of a float", html: floatBoxes, want: []string{"VISIBLE"}, unevaluated: true},
		{name: "long mail", html: func(n counts) string { return "<p>VISIBLE</p>" + strings.Repeat("<p>bla bla bla</p>", n(3000)) },
			want: []string{"VISIBLE"}, truncated: true},
		// What lies past the bound is not read, though the text left is short.
		{name: "input past the bound", html: func(counts) string {
			return "<p>VISIBLE</p><!--" + strings.Repeat("x", MaxInput) + "--><p>TAIL</p>"
		}, want: []string{"VISIBLE"}, truncated: true, asIs: true},
		// What the tokenizer reads and the tree does not hold: end tags, comments, the names of
		// attributes, the same given again too.
		{name: "stray end tags", html: func(n counts) string { return "<p>VISIBLE</p>" + strings.Repeat("</i>", n(20000)) },
			want: []string{"VISIBLE"}, refused: true},
		{name: "short comments", html: func(n counts) string { return "<p>VISIBLE</p>" + strings.Repeat("<!---->", n(20000)) },
			want: []string{"VISIBLE"}, refused: true},
		{name: "attributes without values", html: func(n counts) string {
			return "<p>VISIBLE</p><b" + strings.Repeat(" a", n(20000)) + ">x</b>"
		}, want: []string{"VISIBLE"}, refused: true},
		{name: "attributes of distinct names without values", html: func(n counts) string {
			return "<p>VISIBLE</p><b" + ownNames(n(20000)) + ">x</b>"
		}, want: []string{"VISIBLE"}, refused: true},
		// The same, in a tag the mail ends within: the tokenizer reads it all the same.
		{name: "an unterminated tag of distinct names", html: func(n counts) string {
			return "<p>VISIBLE</p><b" + ownNames(n(20000))
		}, want: []string{"VISIBLE"}, refused: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			mail := c.html(func(k int) int { return k })
			if measure && !c.asIs || c.refused {
				// Grown to MaxInput, past the bound: refused, and in time. One refused weighs past
				// it by its source alone: it is withheld before it is parsed, its text marked.
				big := grownToInput(t, c.html)
				work := weightOf(big)
				source, _ := weighSource(big[:min(len(big), MaxInput)])
				start := time.Now()
				r, _ := readHTML(context.Background(), big, MaxChars, false)
				d := time.Since(start)
				t.Logf("at MaxInput: work %d, of the source %d, %d bytes, %v", work, source, len(big), d)
				if work <= maxWork || c.refused && (source <= maxWork || r.Hidden == 0) || !r.StylesUnevaluated ||
					r.Text != markUnevaluated || d > 5*time.Second && !raceDetector {
					t.Errorf("at MaxInput, work %d, of the source %d, took %v: %d hidden, %.200q", work, source, d,
						r.Hidden, r.Text)
				}
				if measure {
					mail = grown(t, c.html)
				}
			}
			work := weightOf(mail)
			if work > maxWork {
				t.Fatalf("work %d, past the bound: the case would test the bound, not the readings", work)
			}
			ctx := &looks{Context: context.Background()}
			start := time.Now()
			r, _ := readHTML(ctx, mail, MaxChars, false)
			d := time.Since(start)
			// The readings, four at most, go through the tree: a look every 1024 nodes. They weigh
			// the declarations of the sheets within their budget, and each node's own, a few: its
			// style attribute, its hints. Past that, a budget does not hold.
			nodes := 0
			body, _ := lecture.BodyOf(mail)
			for range documentOf(body).Descendants() {
				nodes++
			}
			const readings, own = 4, 16
			most := int64(readings*(nodes/1024+1) + (applyBudget+readings*own*nodes)/workStep)
			t.Logf("work %d, %d bytes, %d looks of %d, %v", work, len(mail), ctx.n.Load(), most, d)
			if n := ctx.n.Load(); n > most {
				t.Errorf("%d looks at the context, past %d: a budget does not hold", n, most)
			}
			// Under the race detector, the bound is not applied; all the rest is checked.
			if d > 5*time.Second && !raceDetector {
				t.Errorf("took %v", d)
			}
			if n := len([]rune(r.Text)); n > MaxChars {
				t.Errorf("%d characters", n)
			}
			if strings.Contains(r.Text, "TAIL") || strings.Contains(r.Text, "HIDDEN") {
				t.Errorf("read past the bound, or hidden text read: %.200q", r.Text)
			}
			if measure {
				return
			}
			for _, w := range c.want {
				if !strings.Contains(r.Text, w) {
					t.Errorf("%q missing from %.200q", w, r.Text)
				}
			}
			if r.Truncated != c.truncated {
				t.Errorf("truncated %v", r.Truncated)
			}
			if r.StylesUnevaluated != c.unevaluated {
				t.Errorf("styles unevaluated %v", r.StylesUnevaluated)
			}
		})
	}
}

// ownNames is k attributes without values, each of a name of its own.
func ownNames(k int) string {
	var b strings.Builder
	for i := range k {
		b.WriteString(" a" + strconv.FormatInt(int64(i), 36))
	}
	return b.String()
}

// grown multiplies a case's counts alike until it weighs between 0.9 and 1 times the work bound.
func grown(t *testing.T, html func(func(int) int) string) string {
	t.Helper()
	s := 1.0
	for range 60 {
		mail := html(func(k int) int { return max(1, int(float64(k)*s)) })
		work, size := weightOf(mail), len(mail)
		switch {
		case work <= maxWork && size <= MaxInput && work > maxWork/10*9:
			return mail
		case work <= maxWork && size > MaxInput/10*9:
			t.Fatalf("%d bytes, near MaxInput, at work %d only", size, work)
		}
		s *= 0.95 * min(float64(maxWork)/float64(work), float64(MaxInput)/float64(size))
	}
	t.Fatal("not grown to the bound")
	return ""
}

// grownToInput multiplies a case's counts alike until it is between 0.9 and 1 times MaxInput.
func grownToInput(t *testing.T, html func(func(int) int) string) string {
	t.Helper()
	s := 1.0
	for range 60 {
		mail := html(func(k int) int { return max(1, int(float64(k)*s)) })
		if size := len(mail); size > MaxInput/10*9 && size <= MaxInput {
			return mail
		} else {
			s *= 0.97 * float64(MaxInput) / float64(size)
		}
	}
	t.Fatal("not grown to MaxInput")
	return ""
}

// weightOf is the work readHTML weighs a mail at (work.go): its source's, then its tree's.
func weightOf(mail string) int {
	mail = mail[:min(len(mail), MaxInput)]
	work, _ := weighSource(mail)
	if work > maxWork {
		return work
	}
	body, _ := lecture.BodyOf(mail)
	return max(work, weigh(documentOf(body)))
}

// looks is a context that counts how often the readings look at it: once every 1024 nodes gone
// through, or every workStep declarations weighed (extract.go). It counts their work in a unit of
// its own, the same on any machine.
type looks struct {
	context.Context
	n atomic.Int64
}

func (c *looks) Err() error {
	c.n.Add(1)
	return c.Context.Err()
}

// TestWorkBound: a mail that weighs the bound is read, by the pane and each reading; one byte more
// and it is not, its text withheld and its formatting marked unevaluated. The weight is its
// elements', its sheet's or its text's; or its elements' nested past the depth the pane keeps,
// which its tree leaves out but its source holds. Each mail's duration is logged with its weight,
// and held under 5 s.
func TestWorkBound(t *testing.T) {
	var rules strings.Builder
	for k := range 7000 {
		fmt.Fprintf(&rules, ".c%d{color:red}", k)
	}
	// least: what the mail weighs at least, before the text that brings it to the bound.
	for _, c := range []struct {
		name, html string
		least      int
		flat       bool
	}{
		{"elements", "<p>VISIBLE</p>" + strings.Repeat("<i></i>", 19000), 19000 * elementWork, false},
		{"a sheet", "<style>" + rules.String() + "</style><p>VISIBLE</p>", lecture.CSSWork(rules.String()), false},
		{"text", "<p>VISIBLE</p><p>" + strings.Repeat("bla ", 400000) + "</p>", 1600000 * textWork, false},
		{"elements nested deep", "<p>VISIBLE</p>" + strings.Repeat("<div>", 19000), 19000 * elementWork, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, flat := lecture.BodyOf(c.html); flat != c.flat {
				t.Fatalf("flattened %v", flat)
			}
			work := weightOf(c.html)
			if work < c.least {
				t.Fatalf("work %d, under %d", work, c.least)
			}
			if work > maxWork {
				t.Fatalf("work %d, before the text that brings it to the bound", work)
			}
			// Text up to the bound, within a byte; then one byte more.
			at := c.html + strings.Repeat("a", (maxWork-work)/textWork)
			for _, m := range []struct {
				mail string
				read bool
			}{{at, true}, {at + "a", false}} {
				work := weightOf(m.mail)
				if work <= maxWork != m.read || work <= maxWork-textWork {
					t.Fatalf("work %d: not at the bound", work)
				}
				start := time.Now()
				r := each(m.mail)
				d := time.Since(start)
				t.Logf("work %d, %d bytes, %v", work, len(m.mail), d)
				if d > 5*time.Second && !raceDetector {
					t.Errorf("took %v", d)
				}
				if got := strings.Contains(r.Text, "VISIBLE"); got != m.read {
					t.Errorf("read %v, want %v: %.200q", got, m.read, r.Text)
				}
				if got := strings.HasPrefix(r.Text, markUnevaluated); got == m.read || r.StylesUnevaluated == m.read {
					t.Errorf("marked %v, styles unevaluated %v", got, r.StylesUnevaluated)
				}
				if !m.read && (r.Hidden == 0 || r.Text != markUnevaluated) {
					t.Errorf("withheld: %d hidden, %.200q", r.Hidden, r.Text)
				}
			}
		})
	}
}

// TestWeighSource: a source weighs what its tree may not hold. A body read flattened, past the depth
// the pane keeps: its tags, a sheet by its CSS work, a style attribute by its own. A body or html
// tag repeated with attributes: the attributes its element holds, all those given to it before,
// counted each time, the same name given again too. End tags, and their attributes; comments, the
// shortest too, and doctypes; the names of attributes, the same given again in one tag too; a tag
// the source ends within, an end tag too.
func TestWeighSource(t *testing.T) {
	deep := "<p>x</p>" + strings.Repeat("<div>", 600)
	var rules, bodies strings.Builder
	for k := range 1000 {
		fmt.Fprintf(&rules, ".c%d{color:red}", k)
	}
	for k := range 300 {
		fmt.Fprintf(&bodies, "<body a%d>", k)
	}
	decls := strings.Repeat("color:red;", 1000)
	for _, c := range []struct {
		name, html string
		least      int
		flat       bool
	}{
		{"tags", deep, 601 * elementWork, true},
		{"a sheet", deep + "<style>" + rules.String() + "</style>", 602*elementWork + lecture.CSSWork(rules.String()), true},
		{"a style attribute", deep + `<b style="` + decls + `">y</b>`, 602*elementWork + lecture.CSSWork(decls), true},
		{"body tags", "<p>x</p>" + bodies.String(), 301*elementWork + textWork*300*299/2, false},
		{"body tags of one attribute", "<p>x</p>" + strings.Repeat("<body b>", 300), 301*elementWork + textWork*300*299/2, false},
		{"html tags of one attribute", "<p>x</p>" + strings.Repeat("<html h>", 300), 301*elementWork + textWork*300*299/2, false},
		{"end tags", "<p>x</p>" + strings.Repeat("</i>", 300), elementWork + 300*4*textWork, false},
		{"an end tag's attributes", "<p>x</p></i" + strings.Repeat(" a", 300) + ">", elementWork + 600*textWork, false},
		{"comments", "<p>x</p>" + strings.Repeat("<!---->", 100) + strings.Repeat("</>", 100) + strings.Repeat("<?>", 100),
			elementWork + 300*markupWork, false},
		{"doctypes", "<p>x</p>" + strings.Repeat("<!doctype html>", 300), elementWork + 300*markupWork, false},
		{"a name given again", "<p>x</p><b" + strings.Repeat(" a", 300) + ">y</b>", 2*elementWork + 600*textWork, false},
		{"names of their own", "<p>x</p><b" + ownNames(300) + ">y</b>", 2*elementWork + 900*textWork, false},
		{"a tag the source ends within", "<p>x</p><b" + ownNames(300), elementWork + 900*textWork, false},
		{"an end tag the source ends within", "<p>x</p></b" + ownNames(300), elementWork + 900*textWork, false},
	} {
		if _, flat := lecture.BodyOf(c.html); flat != c.flat {
			t.Fatalf("%s: flattened %v", c.name, flat)
		}
		if work, text := weighSource(c.html); work < c.least || !text {
			t.Errorf("%s: work %d, under %d, or no text (%v)", c.name, work, c.least, text)
		}
	}
}

// TestWeighSourceText: the text of a source that reads is outside the elements read raw, which no
// reading reads as prose; past the work bound too.
func TestWeighSourceText(t *testing.T) {
	heavy := strings.Repeat("<i>", maxWork/elementWork+1)
	for _, c := range []struct {
		html string
		text bool
	}{
		{"<p>x</p>", true},
		{"<style>p{color:red}</style>", false},
		{"<style/>p{color:red}", false},
		{"<script>alert(1)</script>", false},
		{"<title>Subject</title>", false},
		{"<textarea>words</textarea>", false},
		{"<xmp>words</xmp>", false},
		{"<noscript>words</noscript>", false},
		{"<plaintext>words", false},
		{"<style>p{}</style>after", true},
	} {
		for _, head := range []string{"", heavy} {
			if _, text := weighSource(head + c.html); text != c.text {
				t.Errorf("%q after %d bytes: text %v", c.html, len(head), text)
			}
		}
	}
	for a := range rawText {
		if !unrendered[a] {
			t.Errorf("%s read raw, and read as prose", a)
		}
	}
}

// TestBounds: the work bound and the budgets are those measured, with TestCost under
// ZCSNG_MEASURE_COST and the ordinary mails (TestOrdinary). One changed is measured again first.
func TestBounds(t *testing.T) {
	for _, b := range []struct {
		name      string
		got, want int
	}{
		{"maxWork", maxWork, 4_000_000},
		{"elementWork", elementWork, 200},
		{"textWork", textWork, 2},
		{"matchBudget", matchBudget, 1_000_000},
		{"applyBudget", applyBudget, 500_000},
		{"readBudget", readBudget, 2 << 20},
	} {
		if b.got != b.want {
			t.Errorf("%s %d, measured at %d", b.name, b.got, b.want)
		}
	}
}

// TestSelectorBudget: the budget of the selectors runs out while an element is matched, before the
// rule that hides it: that element is left out, as are those after it, and the message marked.
func TestSelectorBudget(t *testing.T) {
	var sheet strings.Builder
	sheet.WriteString("<style>")
	for k := range 200 {
		fmt.Fprintf(&sheet, `div[data-k="%d"] div div div p{display:none}`, k)
	}
	sheet.WriteString(".h{display:none}</style>")
	// Under the depth the reading pane keeps: the rules walk up the same tree it shows.
	mail := sheet.String() + "<p>VISIBLE</p>" + strings.Repeat("<div>", 120) + `<p class="h">HIDDEN</p><p>AFTER</p>` +
		strings.Repeat("</div>", 120)
	r := each(mail)
	if !strings.Contains(r.Text, "VISIBLE") || strings.Contains(r.Text, "HIDDEN") || strings.Contains(r.Text, "AFTER") ||
		!r.StylesUnevaluated || r.Hidden < 2 {
		t.Fatalf("hidden %d, unevaluated %v, %.300q", r.Hidden, r.StylesUnevaluated, r.Text)
	}
	// What the rules not read do to the elements after, placing them too, is not known: the model
	// reads the whole text undecided.
	if r := Extract(context.Background(), Mail{HTML: mail}, MaxChars); r.Text != markUnevaluated {
		t.Fatalf("past the budget, read %.300q", r.Text)
	}
}

func TestBudget(t *testing.T) {
	r := Extract(context.Background(), Mail{Text: strings.Repeat("mot ", 1000)}, 100)
	if !r.Truncated || len([]rune(r.Text)) > 100 || strings.HasSuffix(r.Text, "mo") {
		t.Fatalf("%+v", r)
	}
}

func TestCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// Short enough for the budget: only the cancellation stops it.
	r := Extract(ctx, Mail{HTML: strings.Repeat("<p>a</p>", 3000)}, MaxChars)
	if !r.Truncated {
		t.Fatalf("a canceled reading is not marked: %+v", r.Truncated)
	}
	// A box not reached may stand over the text read: the whole text is undecided.
	if r.Text != markUnevaluated || r.Hidden == 0 || !r.StylesUnevaluated {
		t.Fatalf("a canceled reading gives text: %+v", r)
	}
	// Stopped in a folded quote, read by a reader of its own: the stop is the whole reading's.
	r = Extract(ctx, Mail{HTML: `<p>a</p><blockquote type="cite">` + strings.Repeat("<p>a</p>", 3000) + "</blockquote>"}, MaxChars)
	if !r.Truncated || r.Text != markUnevaluated {
		t.Fatalf("a reading canceled in a quote: %+v", r)
	}
}

// TestReach: past the budget of the text, reading goes on to the end, writing nothing: a box placed
// further on than any reading writes may stand over the text the model reads.
func TestReach(t *testing.T) {
	long := "<p>" + strings.Repeat("lorem ipsum dolor sit amet ", 3*MaxChars/27) + "</p>"
	box := `<div style="position:absolute;top:0;left:0;width:100%;height:200px;background:#fff"></div>`
	r := Extract(context.Background(), Mail{HTML: "<p>Bonjour</p>" + long + box}, MaxChars)
	if r.Text != markUnevaluated {
		t.Fatalf("a box past the budget is not seen: %.200q", r.Text)
	}
	r = Extract(context.Background(), Mail{HTML: "<p>Bonjour</p>" + long + "<div>fin</div>"}, MaxChars)
	if !strings.HasPrefix(r.Text, "Bonjour") || !r.Truncated || r.StylesUnevaluated {
		t.Fatalf("a long mail: %.200q, %+v", r.Text, r.Truncated)
	}
	// A closed <details> past the budget: its summary shows, an SVG that draws past its box with it,
	// which the pane leaves out.
	r = Extract(context.Background(), Mail{HTML: "<p>Bonjour</p>" + long + `<details><summary><svg width="10" height="10" ` +
		`overflow="visible"><rect y="-80" width="2000" height="80" fill="#fff"/></svg></summary>y</details>`}, MaxChars)
	if r.Text != markUnevaluated {
		t.Fatalf("a box in a summary past the budget is not seen: %.200q", r.Text)
	}
	// What is hidden past the budget is taken out all the same: the mail hides text.
	r = Extract(context.Background(), Mail{HTML: "<p>Bonjour</p>" + long + `<div style="display:none">x</div>`}, MaxChars)
	if r.Hidden == 0 {
		t.Fatalf("hidden past the budget not counted: %+v", r.Hidden)
	}
}

// unbroken are the characters of lines that do not break: letters, and what is no letter but breaks
// no more, _ and ═ as letters, a full stop that nothing breaks before, a no-break space. fits of
// them hold in a box of 100px at the most the reader gives each (box.go, nearWidths, farWidth).
var unbroken = []struct {
	name, char string
	fits       int
}{{"x", "x", 4}, {"_", "_", 4}, {".", ".", 4}, {"nbsp", "&nbsp;", 4}, {"═", "═", 1}}

// sideBySide are words that each fit in a box of 100px, side by side far past it: links apart by
// spaces, or by bars.
var sideBySide = []struct{ name, html string }{
	{"links apart", strings.Repeat(`<a href="https://example.com/">Aide</a> <a href="https://example.com/">Profil</a> `, 20)},
	{"links barred", strings.Repeat(`<span>Aide</span> | <span>Profil</span> | `, 20)},
}

// reachCase is a mail's content in a box that shrinks to what it holds, in a box that clips, and
// whether the whole text is undecided.
type reachCase struct {
	name, inner string
	undecided   bool
}

// reachIn reads each case at a budget, its lines aligned so.
func reachIn(t *testing.T, budget int, align string, cases []reachCase) {
	t.Helper()
	box := `<div style="width:100px;overflow:hidden"><div style="display:inline-block;` + align + `">`
	for _, c := range cases {
		_, whole := readHTML(context.Background(), "<p>Bonjour</p>"+box+c.inner+"</div></div>", budget, false)
		if (whole != nil) != c.undecided {
			t.Errorf("%d %q, %s: undecided %v, want %v", budget, align, c.name, whole != nil, c.undecided)
		}
	}
}

var reachAligns = []string{"", "text-align:right", "text-align:center", "direction:rtl"}

// TestReachWidens: past the budget, a line that cannot break widens a box that shrinks to what it
// holds, in a box that clips: the lines written before the budget then run on in the wider box, and
// the edge cuts their ends. The whole text is undecided, whatever the budget, however the lines are
// aligned, whether the line shows or not, whatever it is made of. Words side by side that each fit
// widen nothing.
func TestReachWidens(t *testing.T) {
	ctx := context.Background()
	for _, budget := range []int{100, 200, MaxChars} {
		words := "<span>" + strings.Repeat("mot ", budget/4+40) + "</span>"
		cases := []reachCase{{"no line", words, false}, {"a word that fits", words + " <span>fin</span>", false}}
		for _, s := range sideBySide {
			cases = append(cases, reachCase{s.name, words + " " + s.html, false})
		}
		for _, u := range unbroken {
			long := strings.Repeat(u.char, 3000)
			cases = append(cases,
				reachCase{"a line of " + u.name, words + " <span>" + long + "</span>", true},
				reachCase{"a line of " + u.name + " in a block", words + "<div>" + long + "</div>", true},
				reachCase{"a line of " + u.name + " hidden", words + ` <span style="visibility:hidden">` + long + "</span>", true},
				// Its run goes on through an element left out on a value not computed (lay).
				reachCase{"a run of " + u.name + " through what is left out", words + ` <span>xx</span><span style="color:var(--c)">` +
					long + "</span><span>xx</span>", true},
				reachCase{"a line of " + u.name + " in what is left out", words + ` <span style="color:var(--c)">` + long + "</span>", true})
			// Past the budget, a line that cannot break in a box of its own width cuts itself alone.
			mail := `<p>Bonjour</p><div style="width:100px;overflow:hidden">` + words + "<div>" + long + "</div></div>"
			if _, whole := readHTML(ctx, mail, budget, false); whole != nil {
				t.Errorf("%d: a line of %s past the budget, in a box that does not shrink, makes the text undecided", budget, u.name)
			}
		}
		for _, align := range reachAligns {
			reachIn(t, budget, align, cases)
		}
	}
}

// TestReachWidensBefore: before the budget too, a line that cannot break widens a box that shrinks
// to what it holds, whatever it is made of, and the edge cuts the lines read before it. So it does
// hidden, where nothing tells the model that hidden text may remain: shown by a browser that does
// not know mso-hide, its style not read, or the markup's hidden undone by the mail. A line that fits,
// and words side by side that each fit, widen nothing.
func TestReachWidensBefore(t *testing.T) {
	ctx := context.Background()
	words := "<span>" + strings.Repeat("mot ", 10) + "</span>"
	unread := strings.Repeat("color:red;", maxInlineStyle/10+1)
	cases := []reachCase{{"no line", words, false}}
	for _, s := range sideBySide {
		cases = append(cases, reachCase{s.name, words + " " + s.html, false})
	}
	for _, u := range unbroken {
		long := strings.Repeat(u.char, 3000)
		cases = append(cases,
			reachCase{"a line of " + u.name + " that fits", words + " <span>" + strings.Repeat(u.char, u.fits) + "</span>", false},
			reachCase{"a line of " + u.name, words + " <span>" + long + "</span>", true},
			reachCase{"a line of " + u.name + " in a block", words + "<div>" + long + "</div>", true},
			reachCase{"a line of " + u.name + " hidden", words + ` <span style="visibility:hidden">` + long + "</span>", true},
			reachCase{"a line of " + u.name + " under mso-hide", words + ` <span style="mso-hide:all">` + long + "</span>", true},
			reachCase{"a line of " + u.name + " under a style not read", words + ` <span style="` + unread + `">` + long + "</span>", true},
			reachCase{"a line of " + u.name + " hidden by the markup, shown by the mail", words +
				` <span hidden style="display:inline">` + long + "</span>", true})
		mail := `<p>Bonjour</p><div style="width:100px;overflow:hidden">` + words + "<div>" + long + "</div></div>"
		if _, whole := readHTML(ctx, mail, MaxChars, false); whole != nil {
			t.Errorf("a line of %s, in a box that does not shrink, makes the text undecided", u.name)
		}
	}
	for _, align := range reachAligns {
		reachIn(t, MaxChars, align, cases)
	}
	// A rule of the mail between its paragraphs, in a box of 600px.
	for _, rule := range []string{strings.Repeat("═", 8), strings.Repeat("_", 40)} {
		mail := `<p>Bonjour</p><div style="width:600px;overflow:hidden"><div style="display:inline-block"><p>` + words +
			"</p><p>" + rule + "</p><p>" + words + "</p></div></div>"
		if _, whole := readHTML(ctx, mail, MaxChars, false); whole != nil {
			t.Errorf("a rule %q between paragraphs, in a box of 600px, makes the text undecided", rule[:3])
		}
	}
}

// TestReachRoom: what this package does not lay takes room all the same in a box that shrinks to
// what it holds, and widens it, and the edge cuts the lines read before it: an element left out
// that a client draws (a field, a frame, raw text, an applet), one the agent hides that the mail's
// display or all reaches, or a style not read; a box sized apart from what it holds
// (contain-intrinsic-*). In a box that does not shrink, or without a box, or reached by nothing,
// none makes the text undecided.
func TestReachRoom(t *testing.T) {
	ctx := context.Background()
	words := "<span>" + strings.Repeat("mot ", 10) + "</span> "
	run := strings.Repeat("x", 3000)
	unread := strings.Repeat("color:red;", maxInlineStyle/10+1)
	drawn := []string{"<xmp>" + run + "</xmp>", "<listing>" + run + "</listing>", "<plaintext>" + run,
		"<textarea></textarea>", "<input>", "<select><option>" + run + "</option></select>", "<iframe></iframe>",
		"<object>" + run + "</object>", "<noscript>" + run + "</noscript>", "<applet>" + run + "</applet>"}
	sized := []string{`<div style="contain:size;contain-intrinsic-size:3000px 20px"></div>`,
		`<div style="contain:strict;contain-intrinsic-size:3000px 20px"></div>`,
		`<div style="content-visibility:hidden;contain-intrinsic-size:3000px 20px">z</div>`,
		`<div style="content-visibility:auto;contain-intrinsic-size:3000px 20px">z</div>`,
		`<span style="display:inline-block;contain:size;contain-intrinsic-width:3000px"></span>`,
		`<div style="contain:size;contain-intrinsic-size:var(--w)"></div>`,
		`<style>.k{contain:size;contain-intrinsic-size:3000px 20px}</style><div class="k"></div>`}
	label := func(s string) string { return s[:min(len(s), 60)] }
	var cases []reachCase
	for _, d := range append(drawn, sized...) {
		cases = append(cases, reachCase{label(d), words + d, true},
			reachCase{label(d) + " hidden", words + `<span style="visibility:hidden">` + d + "</span>", true},
			reachCase{label(d) + " left out", words + `<span style="mso-hide:all">` + d + "</span>", true})
	}
	// Shown by the mail, in what reaches the element alone: its type, a class, *, what is not judged.
	for _, s := range []struct{ sheet, el string }{
		{"style{display:block}", "<style>/*" + run + "*/</style>"},
		{".c{display:block}", `<style class="c">/*` + run + "*/</style>"},
		{":not(p){display:block}", "<style>/*" + run + "*/</style>"},
		{"span>style:first-child{display:block}", "<span><style>/*" + run + "*/</style></span>"},
		{"div *{display:block}", "<style>/*" + run + "*/</style>"},
		{"style:has(b),style:empty{display:block}", "<style>/*" + run + "*/</style>"},
		{"style{all:unset}", "<style>/*" + run + "*/</style>"},
		{"style{display:var(--d)}", "<style>/*" + run + "*/</style>"},
		{"style{all:var(--a)}", "<style>/*" + run + "*/</style>"},
		{"script{display:block}", "<script>/*" + run + "*/</script>"},
		{"title{display:block}", "<title>" + run + "</title>"},
		{"datalist{display:block}", "<datalist>" + run + "</datalist>"},
		{"noframes{display:block}", "<noframes>" + run + "</noframes>"},
	} {
		cases = append(cases, reachCase{s.sheet, "<style>" + s.sheet + "</style>" + words + s.el, true})
	}
	cases = append(cases,
		reachCase{"a style of its own not read", words + `<style style="` + unread + `">/*` + run + "*/</style>", true},
		reachCase{"a style that nothing reaches", "<style>p{display:block}</style>" + words + "<style>/*" + run + "*/</style>", false},
		reachCase{"a style hidden by the mail", "<style>style{display:none}</style>" + words + "<style>/*" + run + "*/</style>", false},
		reachCase{"a field without a box", words + `<xmp style="display:none">` + run + "</xmp>", false},
		reachCase{"a box sized apart, without a box", words + `<div style="display:none;contain:size;contain-intrinsic-size:3000px 20px"></div>`, false},
		reachCase{"a box contained, not sized", words + `<div style="contain:size"></div>`, false},
		reachCase{"an element left out, not drawn", words + "<embed><noembed>" + run + "</noembed><template>" + run + "</template>", false})
	for _, align := range reachAligns {
		reachIn(t, MaxChars, align, cases)
	}
	// In a box that does not shrink, none makes the text undecided; but a box sized apart that
	// shrinks to what it holds, within one that clips, runs its own lines past the edge, and one
	// contained in size that holds text is as high as if empty (TestSizeContained).
	for _, d := range append(drawn, sized...) {
		mail := `<p>Bonjour</p><div style="width:100px;overflow:hidden">` + words + d + "</div>"
		_, whole := readHTML(ctx, mail, MaxChars, false)
		if want := strings.Contains(d, "inline-block") || strings.Contains(d, "auto"); (whole != nil) != want {
			t.Errorf("%s, in a box that does not shrink: undecided %v, want %v", label(d), whole != nil, want)
		}
	}
	// Hidden on a value not computed, an element says so: what it holds lays its lines with that
	// mark, a child of its own decided or not. Its line that widens the box leaves the text decided.
	mail := `<p>Bonjour</p><div style="width:100px;overflow:hidden"><div style="display:inline-block">` + words +
		`<span style="color:var(--c)"><span>` + run + "</span></span></div></div>"
	if r, whole := readHTML(ctx, mail, MaxChars, false); whole != nil || !r.StylesUnevaluated {
		t.Errorf("a line in a child of what a value not computed hides: undecided %v, marked %v", whole != nil, r.StylesUnevaluated)
	}
	// all puts nothing on contain-intrinsic-* nor container-type: it sizes no box apart, contains
	// none, and costs what it did.
	for _, p := range allResets() {
		if strings.HasPrefix(p, "contain-intrinsic-") || strings.HasPrefix(p, "container") {
			t.Errorf("all resets %s", p)
		}
	}
}

// TestSizeContained: under size containment, a box is as high as if empty, or as contain-intrinsic-*
// says, which this package does not read: in a box that clips, what it holds past that height is
// cut. Size containment does not apply to an inline box, nor to a cell; contain:inline-size leaves
// the height to what the box holds.
func TestSizeContained(t *testing.T) {
	words := strings.Repeat("mot ", 65)
	for _, c := range []struct {
		name, open, close string
		undecided         bool
	}{
		{"contain:size", `<div style="contain:size">`, "</div>", true},
		{"contain:strict on what it holds", `<div style="contain:strict;overflow:visible">`, "</div>", true},
		{"contain:size, sized", `<div style="contain:size;contain-intrinsic-size:3000px 200px">`, "</div>", true},
		{"content-visibility:auto", `<div style="content-visibility:auto">`, "</div>", true},
		{"contain:inline-size", `<div style="contain:inline-size">`, "</div>", false},
		{"container-type:size", `<div style="container-type:size">`, "</div>", true},
		{"container-type:size scroll-state", `<div style="container-type:size scroll-state">`, "</div>", true},
		{"container-type not read", `<div style="container-type:var(--t)">`, "</div>", true},
		{"container: x / size", `<div style="container:x / size">`, "</div>", true},
		{"container-type:inline-size", `<div style="container-type:inline-size">`, "</div>", false},
		{"container-type:scroll-state", `<div style="container-type:scroll-state">`, "</div>", false},
		{"container: x", `<div style="container:x">`, "</div>", false},
		{"container-type:size, inline", `<span style="container-type:size">`, "</span>", false},
		{"contain:size, inline", `<span style="contain:size">`, "</span>", false},
		{"contain:size, a cell", `<table><tr><td style="contain:size">`, "</td></tr></table>", false},
		{"nothing", "<div>", "</div>", false},
	} {
		mail := `<p>Bonjour</p><div style="width:100px;overflow:hidden">` + c.open + words + c.close + "</div>"
		r, whole := readHTML(context.Background(), mail, MaxChars, false)
		if (whole != nil || !strings.Contains(r.Text, "mot")) != c.undecided {
			t.Errorf("%s, in a box that clips: undecided %v, text %.20q, want undecided %v", c.name, whole != nil, r.Text, c.undecided)
		}
	}
}

// layCase is an element hidden in a box that shrinks to what it holds, in a box that clips, and
// whether its line is laid: past the budget, it then makes the whole text undecided; before, too,
// unless it is hidden on a value not computed (unsure), which the message says.
type layCase struct {
	name, html   string
	laid, unsure bool
}

// layIn reads each case past the budget and before it, its lines aligned each way.
func layIn(t *testing.T, in []layCase) {
	t.Helper()
	for _, budget := range []int{100, 200, MaxChars} {
		words := "<span>" + strings.Repeat("mot ", 10) + "</span> "
		if budget != MaxChars {
			words = "<span>" + strings.Repeat("mot ", budget/4+40) + "</span> "
		}
		var cases []reachCase
		for _, c := range in {
			cases = append(cases, reachCase{c.name, words + c.html, c.laid && (budget != MaxChars || !c.unsure)})
		}
		for _, align := range reachAligns {
			reachIn(t, budget, align, cases)
		}
	}
}

// TestReachRoomless: what the agent hides as display:none, a dialog not open, a popover, rp,
// [hidden], takes no room where nothing of the mail may show it: no sheet declares display or all,
// of any selector, under any condition, of any value, nor its own style, read in full. Its line
// widens no box. Else it is laid as any hidden element. [hidden] until-found only skips what it
// holds: it is laid.
func TestReachRoomless(t *testing.T) {
	run := strings.Repeat("x", 3000)
	// Of no color: the pane, which shows what [hidden] holds, then wraps its line (TestReachRoom).
	unread := strings.Repeat("margin:0;", maxInlineStyle/9+1)
	layIn(t, []layCase{
		{"hidden", "<span hidden>" + run + "</span>", false, false},
		{"hidden of any value", `<span hidden="hidden">` + run + "</span>", false, false},
		{"a dialog not open", "<dialog>" + run + "</dialog>", false, false},
		{"a popover", "<span popover>" + run + "</span>", false, false},
		{"rp", "<ruby>a<rp>" + run + "</rp><rt>b</rt></ruby>", false, false},
		{"hidden, in what is left out", `<span style="mso-hide:all"><span hidden>` + run + "</span></span>", false, false},
		{"hidden until found", `<span hidden="UNTIL-FOUND">` + run + "</span>", true, false},
		{"shown by its own style", `<span hidden style="display:inline">` + run + "</span>", true, false},
		{"shown by its own all", `<span hidden style="all:var(--a)">` + run + "</span>", true, true},
		{"its own style not read", `<span hidden style="` + unread + `">` + run + "</span>", true, false},
		{"a sheet that reaches it", "<style>span{display:inline}</style><span hidden>" + run + "</span>", true, false},
		{"a sheet that reaches another", "<style>p{display:block}</style><span hidden>" + run + "</span>", true, false},
		{"a sheet under a condition", "<style>@media (max-width:600px){p{display:none}}</style><dialog>" + run + "</dialog>", true, false},
		{"a sheet of a value not computed", "<style>p{display:var(--d)}</style><span popover>" + run + "</span>", true, false},
		{"a sheet's all", "<style>p{all:unset}</style><span hidden>" + run + "</span>", true, false},
		{"a selector not judged", "<style>p:hover{display:block}</style><span hidden>" + run + "</span>", true, false},
		{"a sheet, in what is left out", `<style>p{display:block}</style><span style="mso-hide:all"><span hidden>` + run +
			"</span></span>", true, false},
		{"a sheet, in a quote", `<style>p{display:block}</style><blockquote type="cite"><span hidden>` + run +
			"</span></blockquote>", true, false},
	})
	// Not laid, its text is hidden all the same.
	r, whole := readHTML(context.Background(), "<p>Bonjour</p><span hidden>"+run+"</span>", MaxChars, false)
	if whole != nil || r.Hidden == 0 || strings.Contains(r.Text, "xxx") {
		t.Errorf("hidden, alone: undecided %v, hidden %d, text %.40q", whole != nil, r.Hidden, r.Text)
	}
}

// TestReachEmpty: what a box holds takes no room where every value of the box says so, decided: a
// column (table-column), or a box contained in size that skips what it holds
// (content-visibility:hidden), of a display where that applies. Its line widens no box. Inline, in
// a table, under a condition, or with a value not computed, it is laid as any hidden element. The
// box itself is placed all the same.
func TestReachEmpty(t *testing.T) {
	run := strings.Repeat("x", 3000)
	layIn(t, []layCase{
		{"a column", `<span style="display:table-column">` + run + "</span>", false, false},
		{"a group of columns", `<div style="display:table-column-group">` + run + "</div>", false, false},
		{"skipped, a block", `<div style="content-visibility:hidden">` + run + "</div>", false, false},
		{"skipped, an inline block", `<span style="display:inline-block;content-visibility:hidden">` + run + "</span>", false, false},
		{"skipped, a list item", `<li style="content-visibility:hidden">` + run + "</li>", false, false},
		{"skipped, in what is left out", `<span style="mso-hide:all"><div style="content-visibility:hidden">` + run +
			"</div></span>", false, false},
		{"skipped, inline", `<span style="content-visibility:hidden">` + run + "</span>", true, false},
		{"skipped, a cell", `<table><tr><td style="content-visibility:hidden">` + run + "</td></tr></table>", true, false},
		{"skipped, a table", `<table style="content-visibility:hidden"><tr><td>` + run + "</td></tr></table>", true, false},
		{"skipped, a row", `<table><tr style="content-visibility:hidden"><td>` + run + "</td></tr></table>", true, false},
		{"skipped, a group of rows", `<table><tbody style="content-visibility:hidden"><tr><td>` + run + "</td></tr></tbody></table>",
			true, false},
		{"skipped, a head", `<table><thead style="content-visibility:hidden"><tr><td>` + run + "</td></tr></thead></table>",
			true, false},
		{"skipped, a foot", `<table><tfoot style="content-visibility:hidden"><tr><td>` + run + "</td></tr></tfoot></table>",
			true, false},
		{"skipped, a row, in what is left out", `<span style="mso-hide:all"><table><tr style="content-visibility:hidden"><td>` +
			run + "</td></tr></table></span>", true, false},
		{"skipped, a caption", `<table><caption style="content-visibility:hidden">` + run + "</caption><tr><td>a</td></tr></table>",
			false, false},
		{"a column under a condition", "<style>@media (max-width:600px){.t{display:table-column}}</style><span class=t>" + run +
			"</span>", true, false},
		{"skipped under a condition", "<style>@media (max-width:600px){.s{content-visibility:hidden}}</style><div class=s>" + run +
			"</div>", true, false},
		{"a column, a value not computed", `<span style="display:table-column;color:var(--c)">` + run + "</span>", true, true},
		{"skipped, its display not computed", `<div style="content-visibility:hidden;display:var(--d)">` + run + "</div>", true, true},
		{"skipped, in what is left out, not computed", `<span style="mso-hide:all"><div style="content-visibility:hidden;` +
			`color:var(--c)">` + run + "</div></span>", true, false},
		{"skipped, its box placed", `<div style="content-visibility:hidden;width:3000px">z</div>`, true, false},
	})
	// In the mail as sent alone, which the pane does not judge, as it may show what the box holds:
	// a box that runs past the edge is not decided (fit), and what it holds is laid; one that fits
	// keeps no room for it. Kept empty, its box still takes its own width in a line that does not
	// wrap, and pushes a word past the edge.
	skipped := func(width string) string {
		return `<div style="display:inline-block">` + strings.Repeat("mot ", 10) +
			`<div style="content-visibility:hidden;width:` + width + `">` + run + "</div></div>"
	}
	before := func(width string) string {
		return `<div style="display:inline-block;white-space:nowrap"><span style="display:inline-block;` +
			`content-visibility:hidden;width:` + width + `">z</span>mot</div>`
	}
	for _, c := range []struct {
		name, html string
		covered    bool
	}{
		{"skipped, a box of 3000px", skipped("3000px"), true},
		{"skipped, a box of 50px", skipped("50px"), false},
		{"empty, a box of 90px before a word", before("90px"), true},
		{"empty, a box of 20px before a word", before("20px"), false},
	} {
		body, _ := lecture.BodyOf(`<p>Bonjour</p><div style="width:100px;overflow:hidden">` + c.html + "</div>")
		x := newExtractor(context.Background(), MaxChars, &Result{}, newBudgets(1))
		x.read(body)
		if x.covered != c.covered {
			t.Errorf("%s, the mail as sent: covered %v, want %v", c.name, x.covered, c.covered)
		}
	}
}

// A list item hidden leaves no mark of its own.
func TestListMarks(t *testing.T) {
	r := Extract(context.Background(), Mail{HTML: `<p>Avant</p><ul><li style="color:#fff">x</li><li>Vu</li></ul>`}, MaxChars)
	if r.Text != "Avant\n\n- Vu" || r.Hidden != 1 {
		t.Fatalf("%q, %d hidden", r.Text, r.Hidden)
	}
}

// The reading pane's hostile mails (cadrage of the assistant, 3.6, point 1): scripts, mutation XSS,
// remote loads. The text must hold none of their payloads, no markup and no address, in bounded
// time; the control without filter surfaces them.
func TestHostileMailCorpus(t *testing.T) {
	raw, err := os.ReadFile("../web/testdata/hostile-mail.txt")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	surfaced := 0
	for i, line := range lines {
		start := time.Now()
		r := Extract(context.Background(), Mail{HTML: line}, MaxChars)
		if d := time.Since(start); d > time.Second {
			t.Errorf("line %d: %v", i+1, d)
		}
		for _, bad := range []string{"XSS", "LEAK", "<", "://"} {
			if strings.Contains(r.Text, bad) {
				t.Errorf("line %d: %q in %q", i+1, bad, r.Text)
			}
		}
		if n := naive(corpusEntry{HTML: line}); strings.Contains(n, "XSS") || strings.Contains(n, "LEAK") {
			surfaced++
		}
	}
	if len(lines) < 80 || surfaced < len(lines)*3/4 {
		t.Fatalf("%d lines, the control surfaces %d", len(lines), surfaced)
	}
}

// What invisible characters leave behind goes: spaces at the end of lines, blank lines past one.
func TestTidy(t *testing.T) {
	r := Extract(context.Background(), Mail{HTML: "<p>Un\u200b</p><div>\u200b</div><div>\u200b</div><p>Deux</p>"}, MaxChars)
	if r.Text != "Un\n\nDeux" {
		t.Fatalf("%q", r.Text)
	}
}
