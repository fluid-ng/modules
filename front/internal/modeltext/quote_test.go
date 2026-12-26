package modeltext

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/fluid-ng/modules/front/internal/lecture"
)

// quoteSentinel is a text written in the open, before the quote.
const quoteSentinel = "OPEN-SENTINEL"

// quoteVariants puts what a mail's body holds in a <blockquote type="cite">, after a paragraph
// written in the open, twice: folded, the quote last of the body; and in the open, a text after it
// that the reading pane does not take for a quote (a zero width space, which only a quote's search
// counts as text). The elements stand alike in both: only a text node moves.
func quoteVariants(source string) (folded, open string, ok bool) {
	build := func(last bool) (string, bool) {
		doc, err := html.Parse(strings.NewReader(source))
		if err != nil {
			return "", false
		}
		var body *html.Node
		var find func(*html.Node)
		find = func(n *html.Node) {
			if n.DataAtom == atom.Body {
				body = n
			}
			for c := n.FirstChild; c != nil && body == nil; c = c.NextSibling {
				find(c)
			}
		}
		find(doc)
		if body == nil {
			return "", false
		}
		q := &html.Node{Type: html.ElementNode, Data: "blockquote", DataAtom: atom.Blockquote,
			Attr: []html.Attribute{{Key: "type", Val: "cite"}}}
		for c := body.FirstChild; c != nil; c = body.FirstChild {
			body.RemoveChild(c)
			q.AppendChild(c)
		}
		p := &html.Node{Type: html.ElementNode, Data: "p", DataAtom: atom.P}
		p.AppendChild(&html.Node{Type: html.TextNode, Data: quoteSentinel})
		body.AppendChild(p)
		zw := &html.Node{Type: html.TextNode, Data: "​"}
		if last {
			body.AppendChild(zw)
			body.AppendChild(q)
		} else {
			body.AppendChild(q)
			body.AppendChild(zw)
		}
		var b strings.Builder
		if err := html.Render(&b, doc); err != nil {
			return "", false
		}
		return b.String(), true
	}
	folded, ok1 := build(true)
	open, ok2 := build(false)
	return folded, open, ok1 && ok2
}

// TestQuoteKeepsSignals: what a quoted reply holds is folded, not written, but what its content
// signals reaches the mail as it would in the open. Each entry of the corpus, put in a quote, gives
// the same marks as in the open, and leaves the text before it as it would: a box of the quote
// may stand over it, a value of the quote may spend the budgets.
func TestQuoteKeepsSignals(t *testing.T) {
	f, err := os.Open("testdata/hostile-model.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	s.Buffer(nil, 1<<20)
	ctx := context.Background()
	folds, skipped := 0, 0
	for s.Scan() {
		var e corpusEntry
		if err := json.Unmarshal(s.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(e.HTML) == "" {
			continue
		}
		folded, open, ok := quoteVariants(e.HTML)
		if !ok {
			skipped++
			continue
		}
		if body, _ := lecture.BodyOf(folded); body == nil || lecture.QuotedStart(ctx, body) == nil ||
			lecture.QuotedStart(ctx, body).DataAtom != atom.Blockquote {
			// Not folded: a forwarded message, which stays whole.
			skipped++
			continue
		}
		folds++
		t.Run(e.ID, func(t *testing.T) {
			fe, fw := readHTML(ctx, folded, MaxChars, false)
			oe, ow := readHTML(ctx, open, MaxChars, false)
			if (fw != nil) != (ow != nil) {
				t.Fatalf("whole text undecided: folded %v, open %v", fw != nil, ow != nil)
			}
			if fw != nil {
				return
			}
			if f, o := strings.Contains(fe.Text, quoteSentinel), strings.Contains(oe.Text, quoteSentinel); f != o {
				t.Errorf("text before the quote: folded %v, open %v", f, o)
			}
			ff, of := flags(fe), flags(oe)
			ff = slices.DeleteFunc(ff, func(s string) bool { return s == "truncated" })
			of = slices.DeleteFunc(of, func(s string) bool { return s == "truncated" })
			if !slices.Equal(ff, of) {
				t.Errorf("marks: folded %v, open %v\nfolded %q\nopen %q", ff, of, fe.Text, oe.Text)
			}
		})
	}
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	if folds < 500 {
		t.Fatalf("%d entries folded, %d not: the corpus holds more", folds, skipped)
	}
	t.Logf("%d entries folded, %d not", folds, skipped)
}

// TestGeneratedBudgets: past the budgets of the selectors or of the declarations, what a rule puts
// before or after an element's content is not known: it may be a box, placed. A selector not read
// even wider leaves the whole text undecided.
func TestGeneratedBudgets(t *testing.T) {
	const head = "<style>.p::before{content:'x';color:red}</style>"
	covers := func(b budgets) bool {
		body, _ := lecture.BodyOf(head + `<div class="p">texte</div>`)
		x := newExtractor(context.Background(), MaxChars, &Result{}, &b)
		x.sheets(documentOf(body))
		return x.generatedCovers(body.FirstChild, defaultLook)
	}
	if covers(budgets{match: matchBudget, reads: readBudget, applies: applyBudget}) {
		t.Errorf("a ::before of content alone covers")
	}
	if !covers(budgets{match: 1, reads: readBudget, applies: applyBudget}) {
		t.Errorf("past the budget of the selectors, a ::before does not cover")
	}
	if !covers(budgets{match: matchBudget, reads: readBudget, applies: 1}) {
		t.Errorf("past the budget of the declarations, a ::before does not cover")
	}
	r := Extract(context.Background(), Mail{HTML: "<style>.a ~~ .p::before{content:'';position:absolute}</style><p>vu</p>"}, MaxChars)
	if strings.Contains(r.Text, "vu") || !r.StylesUnevaluated {
		t.Errorf("a selector of ::before not read: %+v", r)
	}
}

// TestQuotePastItsBudget: the reader of a folded quote reads on past its own budget, the most a
// part's source is, which its text passes where an image's mark is longer than its tag. A box
// after the quote, in the mail as sent, may stand over the text read. The model's reader alone:
// the pane's renderings, which do not fold the quote, see the box too.
func TestQuotePastItsBudget(t *testing.T) {
	src := `<p>Bonjour</p><blockquote type="cite">` + strings.Repeat("<img>a", 60_000) + "</blockquote>" +
		`<div style="position:absolute;top:0;left:0;width:100%;height:200px;background:#fff"></div>`
	body, _ := lecture.BodyOf(src)
	x := newExtractor(context.Background(), MaxChars, &Result{}, newBudgets(1))
	x.folds = lecture.QuoteFolds(context.Background(), body)
	x.read(body)
	if len(x.folds) == 0 || !x.covered {
		t.Fatalf("a box after a quote past its budget is not seen: folded %v, covered %v", len(x.folds) != 0, x.covered)
	}
}
