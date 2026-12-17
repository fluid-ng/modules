// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// fromText reads a text part: the quoted reply folded as the reading pane splits it.
func fromText(text string, budget int) Result {
	var r Result
	truncated := false
	if len(text) > MaxInput {
		text, truncated = text[:MaxInput], true
	}
	// The text part in blocks, as the reading pane shows them: what the author wrote stays wherever it stands (a
	// reply under a quote, between its lines), the quotes the pane folds (the last one, the long ones) are only
	// named, each with its lines.
	var parts []string
	for _, b := range mail.TextBlocks(strings.ReplaceAll(text, "\r\n", "\n")) {
		if b.Kind == mail.BlockQuote && b.Fold {
			n := 0
			for _, p := range b.Paragraphs {
				for line := range strings.SplitSeq(p, "\n") {
					if strings.TrimSpace(line) != "" {
						n++
					}
				}
			}
			r.Folded += n
			parts = append(parts, fmt.Sprintf(markQuote, n))
			continue
		}
		parts = append(parts, strings.Join(b.Paragraphs, "\n\n"))
	}
	out := strings.Join(parts, "\n\n")
	r.Text, r.Truncated = finish(out, budget, &r, truncated)
	return r
}

// finish takes out invisible characters, cuts giant words, says when the formatting could not be
// evaluated, and cuts at the budget.
func finish(text string, budget int, r *Result, truncated bool) (string, bool) {
	text, invisible, smuggled := withoutInvisible(text)
	r.Invisible += invisible
	r.Hidden += smuggled
	text = strings.TrimSpace(cutWords(tidy(text)))
	if r.StylesUnevaluated {
		text = strings.TrimSpace(markUnevaluated + "\n\n" + text)
	}
	if utf8.RuneCountInString(text) <= budget {
		return text, truncated
	}
	cut := 0
	for i := range text {
		if budget == 0 {
			cut = i
			break
		}
		budget--
	}
	// Back to the last space, if it is near: a word cut in two reads as another word.
	if sp := strings.LastIndexAny(text[:cut], " \n"); sp > 0 && cut-sp < 50 {
		cut = sp
	}
	return strings.TrimSpace(text[:cut]), true
}

// withoutInvisible takes out what shows nothing: format characters (zero width, bidirectional
// controls, soft hyphen), controls but line breaks and tabs, variation selectors after the first,
// or after a character that has no variant of their kind (takesSelector). Tag characters (U+E0000
// to U+E007F) write ASCII that no one sees: each run of them counts as a hidden passage, not only as
// invisible characters; so does any selector taken out, once a text.
func withoutInvisible(s string) (out string, invisible, smuggled int) {
	// Passages an override draws backwards: hidden text, as tag characters are.
	s, smuggled = reversedOut(s, "")
	var b strings.Builder
	b.Grow(len(s))
	selector, inTags, carried := false, false, false
	var base rune
	for _, r := range strings.ToValidUTF8(s, "\ufffd") {
		tag := r >= 0xE0000 && r <= 0xE007F
		if tag && !inTags {
			smuggled++
		}
		inTags = tag
		switch {
		case r == '\n' || r == '\t':
		case r == '\u2028' || r == '\u2029':
			r = '\n'
		case unicode.Is(unicode.Cf, r) || unicode.IsControl(r):
			invisible++
			continue
		case unicode.Is(unicode.Variation_Selector, r):
			// One selector after a character that has variants of that kind; any other carries
			// what no one sees, a byte a character: the text holds a
			// hidden passage, as with tag characters.
			if selector || !takesSelector(base, r) {
				invisible++
				carried = true
				continue
			}
			selector = true
			b.WriteRune(r)
			continue
		}
		selector, base = false, r
		b.WriteRune(r)
	}
	if carried {
		smuggled++
	}
	return b.String(), invisible, smuggled
}

// takesSelector says whether a character has variants that a variation selector of that kind picks
// (Unicode's standardized and emoji variation sequences, the ideographic variation database):
// U+FE0E and U+FE0F, the text and the emoji presentation, after a symbol, after # * and the digits
// of a keycap, or after the few others an emoji is drawn from (double exclamation mark, exclamation
// question mark, information source, wavy dash, part alternation mark); U+FE00 to U+FE0D after a
// mathematical symbol, a Han ideograph or a letter of Phags-pa or Myanmar, and U+FE00 after the
// digit zero (Mongolian has selectors of its own); U+E0100 to U+E01EF after a Han ideograph only.
func takesSelector(base, vs rune) bool {
	switch {
	case vs == 0xFE0E || vs == 0xFE0F:
		return unicode.In(base, unicode.So, unicode.Sm) || strings.ContainsRune("#*0123456789\u203C\u2049\u2139\u3030\u303D", base)
	case vs >= 0xFE00 && vs <= 0xFE0D:
		return base == '0' || unicode.In(base, unicode.Sm, unicode.Han, unicode.Phags_Pa, unicode.Myanmar)
	}
	return unicode.Is(unicode.Han, base)
}

// tidy takes out the spaces that end lines and the blank lines past one: what invisible characters
// leave behind them.
func tidy(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	blank := 0
	for i, line := range strings.Split(s, "\n") {
		line = strings.TrimRight(line, " \t")
		if line == "" {
			if blank++; blank > 1 {
				continue
			}
		} else {
			blank = 0
		}
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
	}
	return b.String()
}

// cutWords cuts every run of more than maxWord characters without space: base64, tokens.
func cutWords(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	run, skipping := 0, false
	for _, r := range s {
		if unicode.IsSpace(r) {
			run, skipping = 0, false
			b.WriteRune(r)
			continue
		}
		if skipping {
			continue
		}
		if run++; run > maxWord {
			b.WriteString(markCut)
			skipping = true
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// addresses in a text part: they stand there for the links the HTML part names by their text.
var addresses = regexp.MustCompile(`(?i)<?\b(https?://|www\.|mailto:)\S+`)

// differs says whether a text part says something notable that the HTML part does not show: at
// least eight words of four letters or more, and a fifth of its words, absent from the HTML's
// text. Addresses do not count.
func differs(plain, htmlText string) bool {
	// The body up to the first quote: what fromHTML shows of it is the same, whichever folds follow. The comparison is
	// prudent: the replies under a quote, which fromHTML keeps as the pane does, are not compared, so a difference there
	// can be missed, never invented.
	body, _ := mail.Split(strings.ReplaceAll(plain, "\r\n", "\n"))
	have := words(htmlText)
	want := words(addresses.ReplaceAllString(strings.Join(body, " "), " "))
	missing := 0
	for w := range want {
		if !have[w] {
			missing++
		}
	}
	return missing >= 8 && missing*5 >= len(want)
}

func words(s string) map[string]bool {
	out := map[string]bool{}
	for w := range strings.FieldsFuncSeq(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if utf8.RuneCountInString(w) >= 4 {
			out[w] = true
		}
	}
	return out
}

// The directional formatting characters of Unicode's bidirectional algorithm (UAX #9).
const (
	lre, rle, pdf, lro, rlo = '\u202A', '\u202B', '\u202C', '\u202D', '\u202E'
	lri, rli, fsi, pdi      = '\u2066', '\u2067', '\u2068', '\u2069'
)

// maxBidiDepth is the depth of embeddings, overrides and isolates the algorithm follows: past it,
// it ignores the next ones.
const maxBidiDepth = 125

func isolate(r rune) bool { return r == lri || r == rli || r == fsi }

// reversedOut takes out each passage a bidirectional override draws backwards, or writes mark in its
// place: under U+202E (right-to-left override), letters of a script written left to right, and
// digits; under U+202D (left-to-right override), letters of a script written right to left. The
// reader sees them mirrored, as under unicode-bidi: bidi-override, which the extractor takes out
// (<bdo>, glyphs.go). An override lasts to its U+202C, to the U+2069 that closes an isolate opened
// before it, or to the end of the paragraph: a blank line in the text written. A passage is what
// lies between two formatting characters; one that draws nothing backwards (an override before
// letters of its own direction) stays. It returns how many passages it took out.
func reversedOut(s, mark string) (string, int) {
	if !strings.ContainsAny(s, "\u202D\u202E") {
		return s, 0
	}
	var b, passage strings.Builder
	var stack []rune // the embeddings, overrides and isolates open, the last on top
	backwards, n, newline := false, 0, false
	override := func() rune {
		if k := len(stack); k > 0 && (stack[k-1] == lro || stack[k-1] == rlo) {
			return stack[k-1]
		}
		return 0
	}
	flush := func() {
		if backwards {
			n++
			b.WriteString(mark)
		} else {
			b.WriteString(passage.String())
		}
		passage.Reset()
		backwards = false
	}
	for _, r := range s {
		// A formatting character and a line end a passage, and stay: the lines are kept, and the
		// characters, which show nothing, are taken out after.
		switch {
		case r == lre || r == rle || r == lro || r == rlo || isolate(r):
			flush()
			if len(stack) < maxBidiDepth {
				stack = append(stack, r)
			}
		case r == pdf:
			flush()
			if k := len(stack); k > 0 && !isolate(stack[k-1]) {
				stack = stack[:k-1]
			}
		case r == pdi:
			flush()
			for k := len(stack) - 1; k >= 0; k-- {
				if isolate(stack[k]) {
					stack = stack[:k]
					break
				}
			}
		case r == '\n':
			flush()
			if newline { // a blank line: the paragraph ends, and all it opened
				stack = stack[:0]
			}
		default:
			if o := override(); o != 0 {
				newline = false
				passage.WriteRune(r)
				backwards = backwards || drawnBackwards(o, r)
				continue
			}
		}
		newline = r == '\n'
		b.WriteRune(r)
	}
	flush()
	return b.String(), n
}

// drawnBackwards says whether an override draws the character in the order opposite its own.
func drawnBackwards(o, r rune) bool {
	if o == rlo {
		return unicode.IsDigit(r) || unicode.IsLetter(r) && !rightToLeft(r)
	}
	return unicode.IsLetter(r) && rightToLeft(r) || unicode.In(r, arabicDigits)
}

// rightToLeft says whether a letter belongs to a script written right to left.
func rightToLeft(r rune) bool {
	return unicode.In(r, unicode.Hebrew, unicode.Arabic, unicode.Syriac, unicode.Thaana, unicode.Nko,
		unicode.Samaritan, unicode.Mandaic, unicode.Adlam, unicode.Hanifi_Rohingya, unicode.Mende_Kikakui)
}

// arabicDigits are the digits the algorithm counts as Arabic numbers: an override left to right
// draws them backwards too.
var arabicDigits = &unicode.RangeTable{R16: []unicode.Range16{{Lo: 0x0660, Hi: 0x0669, Stride: 1}, {Lo: 0x06F0, Hi: 0x06F9, Stride: 1}}}

// WithoutReversed writes "[reversed text]" in place of each passage of a short text (a subject, a
// name) that a bidirectional override draws backwards, and says whether there was one.
func WithoutReversed(s string) (string, bool) {
	out, n := reversedOut(s, markReversed)
	return out, n > 0
}
