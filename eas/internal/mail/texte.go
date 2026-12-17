package mail

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	separatorParagraphs = regexp.MustCompile(`\n[ \t]*\n+`)
	// startQuote: what opens a quoted reply in plain text.
	// headerExcerpt: quote marks and forward rule, at the head of a snippet.
	headerExcerpt = regexp.MustCompile(`(?i)^\s*(>+|[-_=]{2,}\s*(mail transféré|message transféré|forwarded message|mail original|message d'origine|message original|original message)\s*[-_=]{2,}:?)\s*`)
	// quotesInternal: consecutive > characters, where Zimbra glued back the lines of a quote.
	// An isolated > stays: it may be a real sign (« prix > 10 »).
	quotesInternal = regexp.MustCompile(`(\s+>+){2,}\s+|\s+>{2,}\s+`)
	startQuote     = regexp.MustCompile(`(?i)^\s*(>|-{2,}\s*(mail original|message d'origine|original message)\s*-{2,}|(le|on)\s.{4,160}\s(a écrit|wrote)\s*:\s*$)`)
)

// Excerpt makes the start of a message readable in a list: Zimbra returns the first
// characters of the body, including quote marks and the rule of a forward. What
// follows these marks stays: it is the start of the content.
func Excerpt(s string) string {
	for {
		after := headerExcerpt.ReplaceAllString(s, "")
		if after == s {
			break
		}
		s = after
	}
	return strings.TrimSpace(quotesInternal.ReplaceAllString(s, " "))
}

// Split splits a plain-text body into paragraphs, and sets the quoted part aside. To
// message made only of quotes stays whole: there would be nothing else to read.
func Split(text string) (body, quoted []string) {
	rows := strings.Split(strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n")), "\n")
	coupe := len(rows)
	for i, l := range rows {
		if startQuote.MatchString(l) {
			coupe = i
			break
		}
	}
	body = paragraphs(strings.Join(rows[:coupe], "\n"))
	if len(body) == 0 {
		return paragraphs(strings.Join(rows, "\n")), nil
	}
	return body, paragraphs(strings.Join(rows[coupe:], "\n"))
}

var dateFrench = regexp.MustCompile(`^(\d{1,2})/(\d{1,2})(?:/(\d{2}|\d{4}))?$`)

// ReadDate understands a search date: 12/11/2026, 12/11, 2026-11-12, aujourd'hui, hier.
func ReadDate(v string, now time.Time) (time.Time, bool) {
	day := func(a int, m time.Month, j int) time.Time {
		return time.Date(a, m, j, 0, 0, 0, 0, now.Location())
	}
	a, m, j := now.Date()
	switch strings.ToLower(v) {
	case "aujourd'hui", "aujourd’hui", "auj":
		return day(a, m, j), true
	case "hier":
		return day(a, m, j-1), true
	}
	if t, err := time.ParseInLocation("2006-01-02", v, now.Location()); err == nil {
		return t, true
	}
	r := dateFrench.FindStringSubmatch(v)
	if r == nil {
		return time.Time{}, false
	}
	nj, _ := strconv.Atoi(r[1])
	nm, _ := strconv.Atoi(r[2])
	na := a
	if r[3] != "" {
		na, _ = strconv.Atoi(r[3])
		if na < 100 {
			na += 2000
		}
	}
	if nm < 1 || nm > 12 || nj < 1 || nj > 31 {
		return time.Time{}, false
	}
	return day(na, time.Month(nm), nj), true
}

func paragraphs(text string) []string {
	var out []string
	for _, p := range separatorParagraphs.Split(strings.TrimSpace(text), -1) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
