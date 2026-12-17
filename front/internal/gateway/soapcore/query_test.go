// SPDX-License-Identifier: AGPL-3.0-or-later

package soapcore

import (
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
)

// lexZimbra splits a query as Zimbra's lexer does for what matters here (Parser.jj): a quoted term
// runs from a double quote to the next one that is not escaped by a backslash, and may not hold a
// line feed. It returns the text outside the quoted terms, each one replaced by Q, and the
// contents of the quoted terms. ok is false where Zimbra would fail: an unterminated term.
func lexZimbra(q string) (outside string, quoted []string, ok bool) {
	var b strings.Builder
	for i := 0; i < len(q); {
		if q[i] != '"' {
			b.WriteByte(q[i])
			i++
			continue
		}
		j := i + 1
		for {
			if j >= len(q) || q[j] == '\n' {
				return "", nil, false
			}
			if q[j] == '\\' && j+1 < len(q) && q[j+1] == '"' {
				j += 2
				continue
			}
			if q[j] == '"' {
				break
			}
			j++
		}
		quoted = append(quoted, q[i+1:j])
		b.WriteString("Q")
		i = j + 1
	}
	return b.String(), quoted, true
}

// skeleton is what may stand outside the quoted terms: the builder's own words, the dates and
// the identifiers it writes.
var skeleton = regexp.MustCompile(`^(?:\(|\)|OR|Q|from:Q|tocc:Q|subject:Q|after:[0-9]+|before:[0-9]+|-?has:attachment|is:(?:unread|read|flagged|unflagged)|-?underid:[0-9]+|inid:[0-9]+|tag:Q)$`)

// checkQuery proves a written query safe: Zimbra lexes it; outside the quoted terms stand only the
// builder's words; the perimeter, written from the query's own identifiers, closes it as is.
func checkQuery(t *testing.T, q core.Query, tag, got string) {
	t.Helper()
	outside, quoted, ok := lexZimbra(got)
	if !ok {
		t.Fatalf("Zimbra would not lex %q", got)
	}
	for _, w := range strings.Fields(strings.NewReplacer("(", " ( ", ")", " ) ").Replace(outside)) {
		if !skeleton.MatchString(w) {
			t.Fatalf("%q outside the quotes in %q", w, got)
		}
	}
	for _, v := range quoted {
		if strings.ContainsAny(v, "\"\\*\n") || v == "" || strings.TrimSpace(v) != v {
			t.Fatalf("quoted term %q in %q", v, got)
		}
	}
	if strings.Count(outside, "(") != strings.Count(outside, ")") {
		t.Fatalf("parentheses: %q", got)
	}
	tail := perimeterOf(q, tag)
	if !strings.HasSuffix(got, tail) {
		t.Fatalf("the perimeter %q does not close %q", tail, got)
	}
	if head := strings.TrimSuffix(got, tail); head != "" && (!strings.HasPrefix(head, "(") || !strings.HasSuffix(head, ") ")) {
		t.Fatalf("the client's part is not one group: %q", head)
	}
}

// perimeterOf writes the perimeter again, independently of the builder.
func perimeterOf(q core.Query, tag string) string {
	var under []string
	for _, id := range q.In {
		under = append(under, "underid:"+id)
	}
	for _, id := range q.Alone {
		under = append(under, "inid:"+id)
	}
	s := under[0]
	if len(under) > 1 {
		s = "(" + strings.Join(under, " OR ") + ")"
	}
	for _, id := range q.Exclude {
		s += " -underid:" + id
	}
	if tag != "" {
		s += ` tag:"` + tag + `"`
	}
	return s
}

func yes() *bool { b := true; return &b }
func no() *bool  { b := false; return &b }

func TestBuildQuery(t *testing.T) {
	in := []string{"2", "257"}
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	// The label's name, as Search found it for q.TagID.
	tags := map[string]string{"perimeter whole": "partagé avec l'IA", "a label with a comma": "a,b"}
	for name, c := range map[string]struct {
		q    core.Query
		want string
	}{
		"perimeter alone": {core.Query{In: []string{"2"}}, `underid:2`},
		"perimeter whole": {core.Query{In: in, Exclude: []string{"300"}, TagID: "64"},
			`(underid:2 OR underid:257) -underid:300 tag:"partagé avec l'IA"`},
		"a label with a comma": {core.Query{In: in, TagID: "64"}, `(underid:2 OR underid:257) tag:"a,b"`},
		// A folder a share is mounted under: searched alone, its other subfolders on their own.
		"folders alone": {core.Query{In: []string{"2", "259"}, Alone: []string{"257"}, Exclude: []string{"300"}},
			`(underid:2 OR underid:259 OR inid:257) -underid:300`},
		"one folder alone": {core.Query{Alone: []string{"257"}}, `inid:257`},
		"every field": {core.Query{Text: "facture  janvier", From: "Julie Martin", To: "a@example.test",
			Subject: "Re: devis", HasAttachment: yes(), Unread: no(), Flagged: yes(), In: in},
			`("facture" "janvier" from:"Julie Martin" tocc:"a@example.test" subject:"Re:" subject:"devis" has:attachment is:read is:flagged) (underid:2 OR underid:257)`},
		"no attachment, unflagged": {core.Query{HasAttachment: no(), Unread: yes(), Flagged: no(), In: in},
			`(-has:attachment is:unread is:unflagged) (underid:2 OR underid:257)`},
		// after:N keeps N+1000 on, before:N keeps what is before N.
		"dates on the second": {core.Query{After: at("2026-11-01T00:00:00Z"), Before: at("2026-11-02T00:00:00Z"), In: in},
			`(after:1793491199000 before:1793577600000) (underid:2 OR underid:257)`},
		"dates within a second": {core.Query{After: at("2026-11-01T00:00:00.001Z"), Before: at("2026-11-02T00:00:00.001Z"), In: in},
			`(after:1793491200000 before:1793577601000) (underid:2 OR underid:257)`},
		"after 1970 only":   {core.Query{After: at("1970-01-01T00:00:00.5Z"), In: in}, `(underid:2 OR underid:257)`},
		"after before 1970": {core.Query{After: at("1960-01-01T00:00:00Z"), In: in}, `(underid:2 OR underid:257)`},
		// What would leave a quoted term, or call an operator, stays text.
		"breaking out": {core.Query{Text: `x") OR (in:junk`, From: `a\`, To: "b\" OR is:anywhere \"", Subject: "x*", In: in},
			`("x" ")" "OR" "(in:junk" from:"a" tocc:"b OR is:anywhere" subject:"x") (underid:2 OR underid:257)`},
		"a star alone": {core.Query{Text: "x", Subject: "*", In: in}, ""},
		"operators as text": {core.Query{Text: `in:junk is:anywhere underid:4 OR NOT`, In: in},
			`("in:junk" "is:anywhere" "underid:4" "OR" "NOT") (underid:2 OR underid:257)`},
		"backslash then quote": {core.Query{Text: `a\" OR in:junk "b`, From: "c\nd", In: in},
			`("a" "OR" "in:junk" "b" from:"c d") (underid:2 OR underid:257)`},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := buildQuery(c.q, tags[name])
			if c.want == "" {
				if !errors.Is(err, errNothing) {
					t.Fatalf("got %q, %v; want nothing", got, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
			checkQuery(t, c.q, tags[name], got)
		})
	}
}

// A field the cleaning empties matches nothing: dropping it would widen the search.
func TestEmptiedFieldMatchesNothing(t *testing.T) {
	for _, q := range []core.Query{
		{Text: `"`, In: []string{"2"}},
		{From: `\\`, In: []string{"2"}},
		{To: "*", In: []string{"2"}},
		{Subject: "\x00\t", In: []string{"2"}},
		{Before: time.UnixMilli(0), In: []string{"2"}},
		{Before: time.Date(1960, 1, 1, 0, 0, 0, 0, time.UTC), In: []string{"2"}},
	} {
		if got, err := buildQuery(q, ""); !errors.Is(err, errNothing) {
			t.Errorf("%+v: %q, %v", q, got, err)
		}
	}
}

// The perimeter comes from the tree and the grant. Whatever does not look like it is refused,
// never repaired: the user root, which lifts Junk and Trash, among them.
func TestPerimeterRefused(t *testing.T) {
	labelled := core.Query{In: []string{"2"}, TagID: "64"}
	for name, c := range map[string]struct {
		q   core.Query
		tag string
	}{
		"no In":                    {q: core.Query{Text: "x"}},
		"user root":                {q: core.Query{In: []string{"1"}}},
		"user root alone":          {q: core.Query{Alone: []string{"1"}}},
		"root excluded":            {q: core.Query{In: []string{"2"}, Exclude: []string{"1"}}},
		"a share's folder":         {q: core.Query{In: []string{"2", "8a1f2c3d-0000-4000-8000-0123456789ab:257"}}},
		"a share's folder alone":   {q: core.Query{In: []string{"2"}, Alone: []string{"8a1f2c3d-0000-4000-8000-0123456789ab:257"}}},
		"a share's folder cut":     {q: core.Query{In: []string{"2"}, Exclude: []string{"8a1f2c3d-0000-4000-8000-0123456789ab:257"}}},
		"not an id alone":          {q: core.Query{In: []string{"2"}, Alone: []string{"2 OR in:junk"}}},
		"not an id":                {q: core.Query{In: []string{"2 OR in:junk"}}},
		"quoted id":                {q: core.Query{In: []string{`"2"`}}},
		"bad remote":               {q: core.Query{In: []string{"abc:2"}}},
		"exclude junk":             {q: core.Query{In: []string{"2"}, Exclude: []string{"in:junk"}}},
		"tag quote":                {labelled, `a" OR in:junk "`},
		"tag backslash":            {labelled, `a\`},
		"tag star":                 {labelled, "a*"},
		"tag blank":                {labelled, " "},
		"tag leading space":        {labelled, " a"},
		"tag newline":              {labelled, "a\nb"},
		"a label without its name": {q: labelled},
		"a name without a label":   {core.Query{In: []string{"2"}}, "a"},
	} {
		if got, err := buildQuery(c.q, c.tag); !errors.Is(err, errQuery) {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}

func TestCeilSecond(t *testing.T) {
	for ms, want := range map[int64]int64{0: 0, 1: 1000, 999: 1000, 1000: 1000, 1001: 2000, -1: 0, -999: 0, -1000: -1000, -1001: -1000} {
		if got := ceilSecond(time.UnixMilli(ms)); got != want {
			t.Errorf("%d: %d, want %d", ms, got, want)
		}
	}
}

func FuzzBuildQuery(f *testing.F) {
	for _, s := range []string{"", "x", `x") OR (in:junk`, `a\`, `\"`, "*", "in:junk", "a\nb", "é\u202e", "\xff", "OR"} {
		f.Add(s, s, s, s, int64(1762041600123), int64(-5), uint8(7), s)
	}
	f.Fuzz(func(t *testing.T, text, from, to, subject string, after, before int64, flags uint8, tag string) {
		q := core.Query{Text: text, From: from, To: to, Subject: subject, In: []string{"2", "257"}, Exclude: []string{"300"}}
		label := ""
		if after != 0 {
			q.After = time.UnixMilli(after)
		}
		if before != 0 {
			q.Before = time.UnixMilli(before)
		}
		bools := []**bool{&q.HasAttachment, &q.Unread, &q.Flagged}
		for i, b := range bools {
			switch flags >> (2 * i) & 3 {
			case 1:
				*b = yes()
			case 2:
				*b = no()
			}
		}
		if flags&0x40 != 0 && tag != "" {
			q.TagID, label = "64", tag
		}
		if flags&0x80 != 0 {
			q.Alone = []string{"259"}
		}
		got, err := buildQuery(q, label)
		switch {
		case errors.Is(err, errNothing):
			return
		case errors.Is(err, errQuery):
			if label == "" || quotable(label) {
				t.Fatalf("refused: %+v %q", q, label)
			}
			return
		case err != nil:
			t.Fatal(err)
		}
		if !utf8.ValidString(got) {
			t.Fatalf("invalid UTF-8: %q", got)
		}
		checkQuery(t, q, label, got)
	})
}
