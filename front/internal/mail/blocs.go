// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"regexp"
	"strings"
	"unicode"
)

// Kinds of a Block.
const (
	BlockText  = "texte"
	BlockQuote = "citation"
	BlockFoot  = "pied" // a signature, or the foot of a mailing list: shown muted, outside the quotes
)

// foldAfter: a quote of more lines than this folds where it stands, when a reply follows it.
const foldAfter = 5

// Block is a run of a plain-text body: what its author wrote, what they quote, or the foot of the message.
// A reply under a quote, or between its lines, stays where it was written.
type Block struct {
	Kind       string
	Paragraphs []string
	Lines      int  // non blank lines of a quote
	Fold       bool // a quote shown folded: the last one, or a long one with a reply after it
	Last       bool // the quote nothing follows but a foot: « Texte cité », as the whole quoted part was before
}

var (
	quoteLine = spaces(`^\s*>`)
	// attribution, on one line or joined from two or three: « Le … a écrit : », « On … wrote: », mutt's
	// « On …, X wrote a message of N lines which said: ».
	attribution = spaces(`(?i)^\s*(le|on)\s.{4,300}\s(a\s+écrit|wrote)(\s+a message of \d+ lines? which said)?\s*:\s*$`)
	// forwardRule: Zimbra's mark of the original message, which quotes what follows without « > ».
	forwardRule = spaces(`(?i)^\s*-{2,}\s*(mail original|message d'origine|original message)\s*-{2,}\s*$`)
	// listRule: the rule that opens the foot of a list (mailman's underscores, a line of dashes).
	listRule = regexp.MustCompile(`^\s*[-_=]{8,}\s*$`)
	// listMark: what a foot of a list holds, an address or a link; it takes two such lines (mailman's foot has the
	// address of the list and the link to its page, or two addresses): a rule followed by plain sentences, one of
	// them with an address or a link, is not a foot.
	listMark = regexp.MustCompile(`@|://`)
	sigRule  = regexp.MustCompile(`^--\s?$`)
)

var (
	// outlookRule: the line of underscores Outlook on the web writes above the header of the message it quotes.
	outlookRule = spaces(`^\s*_{8,}\s*$`)
	// outlookFrom and outlookSent: the first two fields of that header, in French and in English.
	outlookFrom = spaces(`(?i)^\s*(de|from)\s*:`)
	outlookSent = spaces(`(?i)^\s*(envoyé|sent|date)\s*:`)
)

// outlookHeaderAt says whether rows[i] opens the header block of a message Outlook on the web quotes without any « > »:
// a line of underscores, then « De : » and, within six lines, « Envoyé : » (« From: », « Sent: »). All that follows is the
// quoted message, as the HTML part folds it after « divRplyFwdMsg ».
func outlookHeaderAt(rows []string, i int) bool {
	if !outlookRule.MatchString(rows[i]) {
		return false
	}
	j := i + 1
	for j < len(rows) && strings.TrimSpace(rows[j]) == "" {
		j++
	}
	if j >= len(rows) || !outlookFrom.MatchString(rows[j]) {
		return false
	}
	for k := j + 1; k < len(rows) && k <= j+6; k++ {
		if outlookSent.MatchString(rows[k]) {
			return true
		}
	}
	return false
}

// attributionAt tells how many lines, from rows[i], make an attribution line (1 to 3), or 0. An attribution starts
// at the last line it can be read from: « Le rapport est prêt. » above « Le 3 nov. 2026, Marc a écrit : » is a reply,
// not the start of the attribution.
func attributionAt(rows []string, i int) int {
	for n := 1; n <= 3 && i+n <= len(rows); n++ {
		if strings.TrimSpace(rows[i+n-1]) == "" {
			return 0
		}
		// An attribution ends on « : »: the pattern is run for those lines only.
		if !strings.HasSuffix(strings.TrimRightFunc(rows[i+n-1], unicode.IsSpace), ":") || !attribution.MatchString(strings.Join(rows[i:i+n], " ")) {
			continue
		}
		for j := i + 1; j < i+n; j++ {
			if attribution.MatchString(strings.Join(rows[j:i+n], " ")) {
				return 0
			}
		}
		return n
	}
	return 0
}

// TextBlocks reads a plain-text body in blocks: text, quote, text… A quote opens at a quoted line, with the attribution
// above it (up to three lines); a forward rule or an attribution followed by nothing quoted opens a quote that runs
// to the end. The text after the last quote loses its foot (signature, list rule and what follows it). The last
// quote, when nothing follows it but a foot, is folded; so is a long one with a reply after it. A message made
// only of quotes (and a foot) stays whole, as text. One pass over the lines, whatever their number.
func TextBlocks(text string) []Block {
	rows := strings.Split(strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n")), "\n")
	// next[i]: the first non blank row from i on (len(rows) when none), so that a blank row is judged once.
	next := make([]int, len(rows)+1)
	next[len(rows)] = len(rows)
	for i := len(rows) - 1; i >= 0; i-- {
		next[i] = next[i+1]
		if strings.TrimSpace(rows[i]) != "" {
			next[i] = i
		}
	}
	// inQuote: row j is quoted, or blank inside a quote (the next non blank row is quoted).
	inQuote := func(j int) bool {
		if quoteLine.MatchString(rows[j]) {
			return true
		}
		k := next[j]
		return strings.TrimSpace(rows[j]) == "" && k < len(rows) && quoteLine.MatchString(rows[k])
	}
	type run struct {
		quote bool
		rows  []string
		head  int // the lines of the attribution, which are not quoted lines
	}
	var runs []run
	add := func(quote bool, r []string, head int) {
		if n := len(runs); n > 0 && runs[n-1].quote == quote {
			runs[n-1].rows = append(runs[n-1].rows, r...)
			runs[n-1].head += head
			return
		}
		runs = append(runs, run{quote, append([]string(nil), r...), head})
	}
	for i := 0; i < len(rows); {
		n := attributionAt(rows, i)
		after := next[i+n]
		switch {
		case n > 0 && after < len(rows) && quoteLine.MatchString(rows[after]):
			j := after
			for j < len(rows) && inQuote(j) {
				j++
			}
			add(true, rows[i:j], n)
			i = j
		case n > 0 || forwardRule.MatchString(rows[i]) || outlookHeaderAt(rows, i):
			add(true, rows[i:], n)
			i = len(rows)
		case quoteLine.MatchString(rows[i]):
			j := i
			for j < len(rows) && inQuote(j) {
				j++
			}
			add(true, rows[i:j], 0)
			i = j
		default:
			j := i + 1
			for j < len(rows) && !quoteLine.MatchString(rows[j]) && attributionAt(rows, j) == 0 && !forwardRule.MatchString(rows[j]) && !outlookHeaderAt(rows, j) {
				j++
			}
			add(false, rows[i:j], 0)
			i = j
		}
	}
	// The foot of the last text run: cut before judging whether there is any text.
	var foot []string
	if n := len(runs); n > 0 && !runs[n-1].quote {
		runs[n-1].rows, foot = splitFoot(runs[n-1].rows)
	}
	hasText := false
	for _, r := range runs {
		hasText = hasText || (!r.quote && strings.TrimSpace(strings.Join(r.rows, "")) != "")
	}
	if !hasText {
		return []Block{{Kind: BlockText, Paragraphs: paragraphs(strings.Join(rows, "\n"))}}
	}
	last := -1
	for i, r := range runs {
		if r.quote {
			last = i
		}
	}
	var out []Block
	for i, r := range runs {
		ps := paragraphs(strings.Join(r.rows, "\n"))
		if len(ps) == 0 {
			continue
		}
		if !r.quote {
			out = append(out, Block{Kind: BlockText, Paragraphs: ps})
			continue
		}
		lines := -r.head
		for _, l := range r.rows {
			if strings.TrimSpace(l) != "" {
				lines++
			}
		}
		b := Block{Kind: BlockQuote, Paragraphs: ps, Lines: lines}
		// The last quote: no reply after it, a foot at most.
		if i == last && (i == len(runs)-1 || (i == len(runs)-2 && len(paragraphs(strings.Join(runs[i+1].rows, "\n"))) == 0)) {
			b.Fold, b.Last = true, true
		} else if lines > foldAfter {
			b.Fold = true
		}
		out = append(out, b)
	}
	if len(foot) > 0 {
		out = append(out, Block{Kind: BlockFoot, Paragraphs: paragraphs(strings.Join(foot, "\n"))})
	}
	return out
}

// splitFoot cuts the foot off the end of the rows of the last text: the signature (a « -- » line, up to the end,
// fifteen lines at most), or the foot of a list: the last rule of dashes with at most six lines after it, two of them
// holding an address or a link.
func splitFoot(rows []string) (body, foot []string) {
	cut := len(rows)
	for i, l := range rows {
		if sigRule.MatchString(l) && len(rows)-i <= 15 {
			cut = i
			break
		}
	}
	for i := cut - 1; i >= 0; i-- {
		if !listRule.MatchString(rows[i]) {
			continue
		}
		after, marked := 0, 0
		for _, l := range rows[i+1 : cut] {
			if strings.TrimSpace(l) != "" {
				after++
				if listMark.MatchString(l) {
					marked++
				}
			}
		}
		if after <= 6 && marked >= 2 {
			cut = i
		}
		break
	}
	return rows[:cut], rows[cut:]
}
