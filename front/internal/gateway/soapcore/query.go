// SPDX-License-Identifier: AGPL-3.0-or-later

package soapcore

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
)

// errNothing says a search can match nothing: a field that held only characters a value may not
// carry, or an upper date bound before 1970. The search returns an empty page without asking
// mailboxd. Dropping the field instead would widen the search.
var errNothing = errors.New("soapcore: the search matches nothing")

// errQuery is a query the builder refuses to write: a defect of the caller, never of the client,
// since the tools hand over only checked identifiers, and Search the label's name only once it
// knows it can be quoted.
var errQuery = errors.New("soapcore: query not written")

// localID is a Zimbra item identifier in the account: a number. An item of a mounted share has
// « account UUID:number » instead.
var localID = regexp.MustCompile(`^[0-9]{1,10}$`)

// validID is the only identifier soapcore takes or gives: the account's own. A share's item is
// never returned, read, nor named in a query (trial 14j).
func validID(id string) bool { return localID.MatchString(id) }

// buildQuery writes a structured search in Zimbra's search language:
//
//	(<the client's fields>) (underid:2 OR underid:257 OR inid:258) -underid:300 tag:"label"
//
// tag is the current name of the label q.TagID names, "" for none.
//
// Zimbra's lexer reads a quoted term as text, never as an operator, and takes \" inside it as an
// escaped quote; it has no escape for the backslash itself (Parser.jj, QUOTED_TERM), so a value
// ending in a backslash would run on into what follows and turn the rest of the query into
// operators. Escaping is therefore not used at all: in a client's value, double quotes,
// backslashes, asterisks (wildcards, costly) and control characters become spaces before the
// value is quoted. Nothing a client writes can end a quoted term. The tokenizer would have split
// the words there anyway.
//
// Dates go out in milliseconds, the only form that does not depend on the account's language.
// Zimbra keeps dates to the second, and reads after:N as « from N+1000 on » and before:N as
// « before N » (DateQuery): the bounds are rounded up to the second, then written so that After
// is included and Before is not, as core.Query says.
func buildQuery(q core.Query, tag string) (string, error) {
	var client []string
	add := func(field, prefix string, split bool) error {
		if field == "" {
			return nil
		}
		v := cleanValue(field)
		var terms []string
		if split {
			terms = strings.Fields(v)
		} else if v = strings.Join(strings.Fields(v), " "); v != "" {
			terms = []string{v}
		}
		if len(terms) == 0 {
			return errNothing
		}
		for _, t := range terms {
			client = append(client, prefix+`"`+t+`"`)
		}
		return nil
	}
	if err := errors.Join(add(q.Text, "", true), add(q.From, "from:", false), add(q.To, "tocc:", false),
		add(q.Subject, "subject:", true)); err != nil {
		return "", errNothing
	}
	if !q.After.IsZero() {
		// after:N keeps N+1000 on: N is the bound, rounded up to the second, less one second. Below
		// 1970 there is no bound to write, and a negative number would read as a relative date.
		if n := ceilSecond(q.After) - 1000; n > 0 {
			client = append(client, "after:"+strconv.FormatInt(n, 10))
		}
	}
	if !q.Before.IsZero() {
		n := ceilSecond(q.Before)
		if n <= 0 {
			return "", errNothing
		}
		client = append(client, "before:"+strconv.FormatInt(n, 10))
	}
	client = appendChoice(client, q.HasAttachment, "has:attachment", "-has:attachment")
	client = appendChoice(client, q.Unread, "is:unread", "is:read")
	client = appendChoice(client, q.Flagged, "is:flagged", "is:unflagged")

	// The perimeter: identifiers from the folder tree and the grant's label, never a client's text.
	if len(q.In)+len(q.Alone) == 0 {
		return "", errQuery
	}
	var under []string
	for _, f := range []struct {
		ids []string
		op  string
	}{{q.In, "underid:"}, {q.Alone, "inid:"}} {
		for _, id := range f.ids {
			t, ok := folderTerm(f.op, id)
			if !ok {
				return "", errQuery
			}
			under = append(under, t)
		}
	}
	var perimeter []string
	if len(under) == 1 {
		perimeter = append(perimeter, under[0])
	} else {
		perimeter = append(perimeter, "("+strings.Join(under, " OR ")+")")
	}
	for _, id := range q.Exclude {
		t, ok := folderTerm("underid:", id)
		if !ok {
			return "", errQuery
		}
		perimeter = append(perimeter, "-"+t)
	}
	if (tag != "") != (q.TagID != "") {
		return "", errQuery
	}
	if tag != "" {
		if !quotable(tag) {
			return "", errQuery
		}
		perimeter = append(perimeter, `tag:"`+tag+`"`)
	}
	if len(client) == 0 {
		return strings.Join(perimeter, " "), nil
	}
	return "(" + strings.Join(client, " ") + ") " + strings.Join(perimeter, " "), nil
}

func appendChoice(terms []string, b *bool, yes, no string) []string {
	switch {
	case b == nil:
		return terms
	case *b:
		return append(terms, yes)
	}
	return append(terms, no)
}

// folderTerm is op, underid: for a folder and its subfolders or inid: for the folder alone, with a
// local identifier. A share's identifier is refused: searching a share is never asked for. The
// user root (1) is refused too: Zimbra reads underid:1 as « any folder », which lifts its own
// exclusion of Junk and Trash (InQuery).
func folderTerm(op, id string) (string, bool) {
	if id == "1" || !validID(id) {
		return "", false
	}
	return op + id, true
}

// cleanValue turns into a space what may not stand inside a quoted term.
func cleanValue(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '"' || r == '\\' || r == '*' || unicode.IsControl(r) || r == unicode.ReplacementChar {
			return ' '
		}
		return r
	}, s)
}

// quotable says whether a label's name can be quoted as it is. It is never altered: a name changed
// by the builder would be another label's.
func quotable(s string) bool {
	return s != "" && s == cleanValue(s) && s == strings.TrimSpace(s)
}

// ceilSecond is t in milliseconds, rounded up to the second.
func ceilSecond(t time.Time) int64 {
	ms := t.UnixMilli()
	if r := ms % 1000; r > 0 {
		ms += 1000 - r
	} else if r < 0 {
		ms -= r
	}
	return ms
}
