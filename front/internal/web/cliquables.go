// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"html/template"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The numbers and dates of a message read become links, as Classic's phone and date zimlets
// (com_zimbra_phone, com_zimbra_date) make them: a number calls through tel:, and through nothing
// else; a date opens, in the agenda, the form of a new event at that date, filled from the mail,
// which saves nothing by itself. Only text is read, once sanitized (clean): no attribute is written
// again, and what a link of the mail says stays as it is.
//
// The cost is bounded: past maxDetectedText bytes of text read, or maxDetected links made, the
// rest of a long mail stays as it came (TestDetectionBounded, BenchmarkDetection).
const (
	maxDetectedText = 256 << 10
	maxDetected     = 200
)

// detection finds the numbers and dates of one message, within what is left of its bounds.
type detection struct {
	ref time.Time // the message's date: a date written without its year is the closest to it
	// event is the address of a new event's form, at a day (2006-01-02), at an hour (15:04) or
	// at none; nil, dates are not links.
	event func(day, hour string) string
	l     *i18n.Lang // the language of the page, for the titles of the links
	text  int        // bytes of text still read
	links int        // links still made
}

// readMessage is a message of the thread a reading shows, its numbers and dates as links.
func (s *Server) readMessage(l *i18n.Lang, folder, conv, search string, m mail.Message) MessageView {
	v := viewMessage(s.prefix+"/d/"+url.PathEscape(folder)+"/m/"+url.PathEscape(conv), search, m)
	v.detect = s.detection(l, m, folder, conv)
	return v
}

// detection reads a message of conv, in folder: a date opens the form of an event filled from it.
func (s *Server) detection(l *i18n.Lang, m mail.Message, folder, conv string) *detection {
	ref := m.Date
	if ref.IsZero() {
		ref = s.now()
	}
	return &detection{l: l, ref: ref, text: maxDetectedText, links: maxDetected, event: func(day, hour string) string {
		q := url.Values{"d": {day}, "fil": {folder}, "conv": {conv}}
		if hour != "" {
			q.Set("debut", day+"T"+hour)
		}
		return s.prefix + "/agenda?" + q.Encode()
	}}
}

// detected is a number or a date in a text: where it lies, where its link leads.
type detected struct {
	start, end int
	href       string
	date       bool
}

// Separators of the groups of a number: space, non-breaking space, dot, hyphen.
const phoneSep = `[ .\-\x{A0}]`

var (
	// A French number (0 then nine digits, in pairs or not) or an international one (+, its
	// country, an optional (0), then groups): what Classic's phone zimlet reads, for this country.
	phonePattern = regexp.MustCompile(`\+[1-9]\d{0,2}(?:` + phoneSep + `?\(0\))?(?:` + phoneSep + `?\d{1,4}){2,7}|0[1-9](?:` + phoneSep + `?\d{2}){4}`)
	// 12/11/2026, 12.11.2026, 12-11-2026, day first as written in French; 2026-11-12.
	dateDigits = regexp.MustCompile(`\b(\d{1,2})([/.\-])(\d{1,2})([/.\-])(\d{4})\b|\b(\d{4})-(\d{2})-(\d{2})\b`)
	// [jeudi] 12 novembre [2026], 1er mai.
	dateWords = regexp.MustCompile(`(?i)\b(?:(?:lundi|mardi|mercredi|jeudi|vendredi|samedi|dimanche|monday|tuesday|wednesday|thursday|friday|saturday|sunday)[ \x{A0}]+)?(1er|\d{1,2})[ \x{A0}]+` +
		`(janvier|f[ée]vrier|mars|avril|mai|juin|juillet|ao[ûu]t|septembre|octobre|novembre|d[ée]cembre|january|february|march|april|may|june|july|august|september|october|november|december)\b(?:[ \x{A0}]+(\d{4})\b)?`)
	// The hour right after a date: « à 14 h », « 14h30 », « à 9 heures », « , 9:15 ».
	dateHour = regexp.MustCompile(`(?i)^[ \x{A0}]*,?[ \x{A0}]*(?:(?:à|a|vers|at)[ \x{A0}]+)?([01]?\d|2[0-3])(?:[ \x{A0}]?h(?:eures?)?(?:[ \x{A0}]?([0-5]\d))?|:([0-5]\d))\b`)
)

var months = map[string]time.Month{"janvier": time.January, "fevrier": time.February, "février": time.February, "mars": time.March,
	"avril": time.April, "mai": time.May, "juin": time.June, "juillet": time.July, "aout": time.August, "août": time.August,
	"septembre": time.September, "octobre": time.October, "novembre": time.November, "decembre": time.December, "décembre": time.December,
	"january": time.January, "february": time.February, "march": time.March, "april": time.April, "may": time.May, "june": time.June,
	"july": time.July, "august": time.August, "september": time.September, "october": time.October, "november": time.November, "december": time.December}

// find returns the numbers and dates of a text, in order and apart, within the bounds left.
func (d *detection) find(text string) []detected {
	if d == nil || d.text <= 0 || d.links <= 0 {
		return nil
	}
	if len(text) > d.text {
		text = text[:d.text]
	}
	d.text -= len(text)
	if !strings.ContainsAny(text, "0123456789") {
		return nil
	}
	var all []detected
	for _, m := range phonePattern.FindAllStringIndex(text, -1) {
		if href, ok := phoneLink(text, m[0], m[1]); ok {
			all = append(all, detected{start: m[0], end: m[1], href: href})
		}
	}
	if d.event != nil {
		all = append(all, d.dates(text)...)
	}
	// A date and a number over the same text (« 06-12-2026 12 h »): the first one in the text, then
	// the longer, the date with its hour.
	slices.SortFunc(all, func(a, b detected) int { return cmp.Or(a.start-b.start, b.end-a.end) })
	var out []detected
	for _, f := range all {
		if len(out) > 0 && f.start < out[len(out)-1].end {
			continue
		}
		if d.links == 0 {
			break
		}
		out = append(out, f)
		d.links--
	}
	return out
}

// phoneLink is the tel: address of a number read between start and end, unless the text around
// makes it something else: a part of a longer number, of a word, of a reference.
func phoneLink(text string, start, end int) (string, bool) {
	before, size := utf8.DecodeLastRuneInString(text[:start])
	if size > 0 && (wordRune(before) || strings.ContainsRune("+/-_", before)) {
		return "", false
	}
	// 2.0612345678: the decimals of a number.
	if prior, _ := utf8.DecodeLastRuneInString(text[:start-size]); strings.ContainsRune(".,", before) && prior >= '0' && prior <= '9' {
		return "", false
	}
	if continues(text[end:]) {
		return "", false
	}
	n := text[start:end]
	international := n[0] == '+'
	n = strings.Replace(n, "(0)", "", 1)
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, n)
	if international {
		if len(digits) < 8 || len(digits) > 15 {
			return "", false
		}
		return "tel:+" + digits, true
	}
	return "tel:" + digits, true
}

// continues says whether what follows a number or a date carries it on: a letter or a digit, or a
// separator then a digit.
func continues(after string) bool {
	r, size := utf8.DecodeRuneInString(after)
	if size == 0 {
		return false
	}
	if wordRune(r) {
		return true
	}
	if strings.ContainsRune(" .-/ :", r) {
		next, _ := utf8.DecodeRuneInString(after[size:])
		return next >= '0' && next <= '9'
	}
	return false
}

func wordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// dates finds the dates of a text, each with the hour that follows it, if any.
func (d *detection) dates(text string) []detected {
	var out []detected
	add := func(start, end int, day time.Time) {
		if day.Year() < 1970 || day.Year() > 2100 {
			return
		}
		hour := ""
		if h := dateHour.FindStringSubmatchIndex(text[end:]); h != nil {
			hh, _ := strconv.Atoi(text[end+h[2] : end+h[3]])
			mm := 0
			for _, g := range [][2]int{{h[4], h[5]}, {h[6], h[7]}} {
				if g[0] >= 0 {
					mm, _ = strconv.Atoi(text[end+g[0] : end+g[1]])
				}
			}
			hour, end = time.Date(2000, 1, 1, hh, mm, 0, 0, time.UTC).Format("15:04"), end+h[1]
		}
		if continues(text[end:]) {
			return
		}
		out = append(out, detected{start: start, end: end, href: d.event(day.Format("2006-01-02"), hour), date: true})
	}
	for _, m := range dateDigits.FindAllStringSubmatchIndex(text, -1) {
		g := func(i int) int { n, _ := strconv.Atoi(text[m[2*i]:m[2*i+1]]); return n }
		var day time.Time
		var ok bool
		if m[2] >= 0 {
			if text[m[4]:m[5]] != text[m[8]:m[9]] {
				continue // 12/11-2026: not one way of writing a date
			}
			day, ok = calendarDay(g(5), time.Month(g(3)), g(1), d.ref.Location())
		} else {
			day, ok = calendarDay(g(6), time.Month(g(7)), g(8), d.ref.Location())
		}
		if before, _ := utf8.DecodeLastRuneInString(text[:m[0]]); ok && (m[0] == 0 || !strings.ContainsRune("/.-", before)) {
			add(m[0], m[1], day)
		}
	}
	for _, m := range dateWords.FindAllStringSubmatchIndex(text, -1) {
		n := 1
		if word := text[m[2]:m[3]]; !strings.EqualFold(word, "1er") {
			n, _ = strconv.Atoi(word)
		}
		month := months[strings.ToLower(text[m[4]:m[5]])]
		var day time.Time
		var ok bool
		if m[6] >= 0 {
			y, _ := strconv.Atoi(text[m[6]:m[7]])
			day, ok = calendarDay(y, month, n, d.ref.Location())
		} else {
			day, ok = d.closest(month, n)
		}
		if ok {
			add(m[0], m[1], day)
		}
	}
	return out
}

// calendarDay is the day y-m-d, if it exists.
func calendarDay(y int, m time.Month, d int, loc *time.Location) (time.Time, bool) {
	t := time.Date(y, m, d, 0, 0, 0, 0, loc)
	return t, t.Year() == y && t.Month() == m && t.Day() == d
}

// closest is the day of a date written without its year: the one nearest the message's date, as a
// mail of December speaks of 5 January to come and one of November of 3 November gone.
func (d *detection) closest(m time.Month, n int) (time.Time, bool) {
	var best time.Time
	for y := d.ref.Year() - 1; y <= d.ref.Year()+1; y++ {
		t, ok := calendarDay(y, m, n, d.ref.Location())
		if ok && (best.IsZero() || t.Sub(d.ref).Abs() < best.Sub(d.ref).Abs()) {
			best = t
		}
	}
	return best, !best.IsZero()
}

// linkDetected makes links of the numbers and dates in the text of a sanitized body, outside its
// links. It says whether it made one.
func linkDetected(l *i18n.Lang, body *html.Node, d *detection) bool {
	if d == nil {
		return false
	}
	var texts []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.DataAtom {
			case atom.A, atom.Style, atom.Script, atom.Title, atom.Textarea, atom.Summary:
				return
			}
		}
		if n.Type == html.TextNode {
			texts = append(texts, n)
		}
		for e := n.FirstChild; e != nil; e = e.NextSibling {
			walk(e)
		}
	}
	walk(body)
	made := false
	for _, n := range texts {
		found := d.find(n.Data)
		if len(found) == 0 {
			continue
		}
		parent, text, last := n.Parent, n.Data, 0
		for _, f := range found {
			parent.InsertBefore(&html.Node{Type: html.TextNode, Data: text[last:f.start]}, n)
			a := &html.Node{Type: html.ElementNode, Data: "a", DataAtom: atom.A, Attr: f.attributes(l)}
			a.AppendChild(&html.Node{Type: html.TextNode, Data: text[f.start:f.end]})
			parent.InsertBefore(a, n)
			last = f.end
		}
		parent.InsertBefore(&html.Node{Type: html.TextNode, Data: text[last:]}, n)
		parent.RemoveChild(n)
		made = true
	}
	return made
}

// attributes of a detected link. A date opens the agenda elsewhere, the mail staying open.
func (f detected) attributes(l *i18n.Lang) []html.Attribute {
	if f.date {
		return []html.Attribute{{Key: "href", Val: f.href}, {Key: "target", Val: "_blank"}, {Key: "rel", Val: "noopener"},
			{Key: "data-date"}, {Key: "title", Val: l.T("Create an appointment on this date")}}
	}
	return []html.Attribute{{Key: "href", Val: f.href}, {Key: "data-tel"}, {Key: "title", Val: l.T("Call this number")}}
}

// linkText is a plain text paragraph, escaped, its numbers and dates as links and h's words in
// <mark>.
func linkText(d *detection, h mail.Highlight, text string) template.HTML {
	found := d.find(text)
	if len(found) == 0 {
		return markText(h, text)
	}
	var b strings.Builder
	last := 0
	for _, f := range found {
		b.WriteString(string(markText(h, text[last:f.start])))
		b.WriteString("<a")
		for _, a := range f.attributes(d.l) {
			b.WriteString(" " + a.Key)
			if a.Val != "" {
				b.WriteString(`="` + template.HTMLEscapeString(a.Val) + `"`)
			}
		}
		b.WriteString(">" + string(markText(h, text[f.start:f.end])) + "</a>")
		last = f.end
	}
	b.WriteString(string(markText(h, text[last:])))
	return template.HTML(b.String())
}
