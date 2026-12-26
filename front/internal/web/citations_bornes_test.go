// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/lecture"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Two shapes a sender can mail to make the front work: blocks side by side, each of which looked at
// all those after it; blocks nested, each level of which read the next one through.
var heavyBodies = map[string]string{
	"citations côte à côte": "<p>bonjour</p>" + strings.Repeat("<blockquote></blockquote>", 80_000) + "<p>x</p>",
	"div de p imbriqués": strings.Repeat("<div><blockquote></blockquote>", 400) + strings.Repeat("<p></p>", 40_000) +
		"<p>x</p>" + strings.Repeat("</div>", 400),
	// The shape found in review: unclosed <p>, all in one <div> beside the blockquotes (7.5 s at 1 MB before).
	"div de p ouverts": "<p>bonjour</p>" + strings.Repeat("<blockquote></blockquote>", 20_971) + "<div>" +
		strings.Repeat("<p>", 174_762) + "</div><p>x</p>",
}

// bound is d, the time a cost may take, stretched under the race detector, which makes the same work
// many times slower. Ten times d stays far below what an unbounded input would take, so it still
// catches a bound that no longer holds.
func bound(d time.Duration) time.Duration {
	if raceDetector {
		return 10 * d
	}
	return d
}

// within fails the test if f takes longer than bound(d).
func within(t *testing.T, name string, d time.Duration, f func()) {
	t.Helper()
	d = bound(d)
	done := make(chan struct{})
	go func() { f(); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s : plus de %v", name, d)
	}
}

// Reading such a body costs a time in proportion to it, and the search a number of nodes too.
func TestQuoteSearchIsLinear(t *testing.T) {
	for name, body := range heavyBodies {
		within(t, name, 3*time.Second, func() { lecture.ForReading(context.Background(), body, mail.Highlight{}, nil) })
		parsed := lecture.ParseBody(body)
		q := lecture.NewQuoteSearch(context.Background(), lecture.QuoteBudget)
		q.Search(parsed)
		if spent := lecture.QuoteBudget - q.Left; spent > 4*len(body)/7 {
			t.Errorf("%s : %d nœuds parcourus pour %d octets", name, spent, len(body))
		}
	}
}

// Answering it, too: the quote, and signatures side by side, each of which walked its siblings.
func TestQuoteForReplyIsLinear(t *testing.T) {
	// The original marks the signatures; the filtered source no longer does (signaturesFound).
	var marked, unmarked strings.Builder
	// Marked, a signature is several units of the bound of the parser: past 50 000 of them it is reached, 40 000 are under it.
	for i := range 40_000 {
		fmt.Fprintf(&marked, `<div class="gmail_signature">Signature %d</div>`, i)
		fmt.Fprintf(&unmarked, `<div>Signature %d</div>`, i)
	}
	source, original := "<p>bonjour</p>"+unmarked.String(), "<p>bonjour</p>"+marked.String()
	var got string
	within(t, "signatures côte à côte", 3*time.Second, func() { got = trimQuote(context.Background(), source, original) })
	if strings.Contains(got, "Signature") {
		t.Error("signatures restées")
	}
	for name, body := range heavyBodies {
		within(t, "réponse, "+name, 3*time.Second, func() { trimQuote(context.Background(), body, "") })
	}
}

// A quote with nothing to read in it, and nothing after it at its level, is still the quote.
func TestQuoteWithoutText(t *testing.T) {
	got := lecture.ForReading(context.Background(), `<p>Ma réponse.</p><div><blockquote><img src="cid:x"></blockquote></div>`, mail.Highlight{}, nil)
	if !strings.Contains(got, "<details") {
		t.Errorf("citation sans texte non repliée : %s", got)
	}
}

// Beyond the budget, or once the reader is gone, nothing is folded.
func TestQuoteSearchStops(t *testing.T) {
	body := "<p>Ma réponse.</p>" + strings.Repeat("<p></p>", 10_000) + "<blockquote><p>La question.</p></blockquote>"
	if lecture.QuotedStartWithin(context.Background(), lecture.ParseBody(body), lecture.QuoteBudget) == nil {
		t.Fatal("citation non trouvée")
	}
	if lecture.QuotedStartWithin(context.Background(), lecture.ParseBody(body), 100) != nil {
		t.Error("budget dépassé, citation trouvée quand même")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := lecture.ForReading(ctx, body, mail.Highlight{}, nil); strings.Contains(got, "<details") {
		t.Error("lecteur parti, citation repliée quand même")
	}
}
