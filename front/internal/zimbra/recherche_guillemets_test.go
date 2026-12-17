// SPDX-License-Identifier: AGPL-3.0-or-later
package zimbra

import (
	"regexp"
	"strings"
	"testing"
)

// quotedTerm is Zimbra's QUOTED_TERM (index/query/parser Parser.jj): a quote, then escaped quotes or
// anything but a quote or a line break, then a quote; its lexer takes the longest such term.
var quotedTerm = func() *regexp.Regexp {
	r := regexp.MustCompile(`^"(?:\\"|[^\n"])*"`)
	r.Longest()
	return r
}()

// zimbraReads is what Zimbra reads of the quoted term a query starts with (QueryParser.toString):
// the term, its quotes taken off, « \" » turned into « " »; and what the query has left after it.
func zimbraReads(query string) (string, string, bool) {
	m := quotedTerm.FindString(query)
	if m == "" {
		return "", query, false
	}
	return strings.ReplaceAll(m[1:len(m)-1], `\"`, `"`), query[len(m):], true
}

// A value goes to the server as itself: quotes escaped, backslashes as they are (no backslash escapes
// another there). One ending with a backslash reads right when nothing quoted follows it.
func TestQuotationMarks(t *testing.T) {
	for _, v := range []string{`Projet "Alpha"`, `a\b`, `a\"b`, `\\serveur\partage`, `fin\`, `"`, `\"`, `x\\`, `déjà vu`, ``} {
		q := quotationMarks(v)
		got, rest, ok := zimbraReads(q)
		if !ok || got != v || rest != "" {
			t.Errorf("%q : écrit %s, lu %q (reste %q)", v, q, got, rest)
		}
		if got, rest, _ := zimbraReads(q + " is:unread"); got != v || rest != " is:unread" {
			t.Errorf("%q suivi d'un terme sans guillemets : lu %q, reste %q", v, got, rest)
		}
	}
	if got := quotationMarks(`a\b "c"`); got != `"a\b \"c\""` {
		t.Errorf("écrit %s", got)
	}
	// Why such a value goes last: a quote after it, and the lexer takes it all in.
	if got, _, _ := zimbraReads(quotationMarks(`fin\`) + ` tag:"x"`); got == `fin\` {
		t.Error("le lexeur long d'abord devrait avaler la suite : l'ordre des termes n'aurait plus d'importance")
	}
}

// A contact search: the notebook first, the words typed last, a backslash in them kept as it is.
func TestQueryAddressBookWordsLast(t *testing.T) {
	q, err := queryAddressBook("7", `Cabinet A\B fin\`)
	if err != nil || q != `inid:7 contact:"Cabinet A\B fin\"` {
		t.Fatalf("%s %v", q, err)
	}
	words := q[strings.Index(q, `"`):]
	if got, rest, _ := zimbraReads(words); got != `Cabinet A\B fin\` || rest != "" {
		t.Errorf("lu %q, reste %q", got, rest)
	}
}
