// SPDX-License-Identifier: AGPL-3.0-or-later

package sieverules

import (
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Marker is the first line of a script the webmail writes; Version is its number.
const Marker = "# fluid-ng:rules 1"

var ruleMarker = regexp.MustCompile(`^# rule:\[(.*)\]\s*$`)

// Item is a block of the top level of a script: a rule the screen represents, or a block it does not (Raw, kept to the character).
type Item struct {
	// Name is the rule's name, from the comment « # rule:[Name] » before it; empty when it has none.
	Name string
	// Rule is the rule, when the block is one that the screen represents and writes back as it was.
	Rule *mail.Rule
	// Raw is the text of a block that is not represented, from its first word to its last character: an if with its elsif and else,
	// or a command alone.
	Raw string
	// Comments are the comments that stand before the block, other than its name: they are written again before it.
	Comments []string
	// Source is the text of a block read as a rule, with the rank of its rule as it was read: a rule that is not changed is written as it
	// was, comments inside the block included; one that is changed is written in the form the screen writes.
	Source string
	orig   *mail.Rule
}

// Script is a script as the webmail reads it.
type Script struct {
	// Requires are the capabilities the script declares, each once, in the order they come.
	Requires []string
	// Head are the comments of the require commands, other than the marker: written again after it.
	Head  []string
	Items []Item
	// Tail is what follows the last command (comments), written again after it.
	Tail string
}

// Read reads a script. A script that does not read as Sieve is an ErrSyntax: the caller keeps it as it is.
func Read(src string) (Script, error) {
	cmds, err := Commands(src)
	if err != nil {
		return Script{}, err
	}
	var s Script
	enc := false
	// The capabilities come first: a string is read with them (encoded-character).
	for _, c := range cmds {
		if c.Name == "require" {
			for _, a := range c.Args {
				for _, r := range a.Strs {
					if !slices.Contains(s.Requires, r) {
						s.Requires = append(s.Requires, r)
					}
				}
			}
		}
	}
	enc = slices.Contains(s.Requires, "encoded-character")
	last := 0
	for i := 0; i < len(cmds); i++ {
		c := cmds[i]
		last = c.End
		if c.Name == "require" {
			for j, cm := range c.Comments {
				if !(i == 0 && j == 0 && strings.TrimRight(cm, " \t\r") == Marker) {
					s.Head = append(s.Head, cm)
				}
			}
			continue
		}
		it := Item{}
		for j, cm := range c.Comments {
			switch {
			case i == 0 && j == 0 && strings.TrimRight(cm, " \t\r") == Marker:
			case ruleMarker.MatchString(cm) && it.Name == "":
				it.Name = ruleMarker.FindStringSubmatch(cm)[1]
			default:
				it.Comments = append(it.Comments, cm)
			}
		}
		end := c.End
		chain := c.Name == "if"
		for chain && i+1 < len(cmds) && (cmds[i+1].Name == "elsif" || cmds[i+1].Name == "else") {
			i++
			end, last = cmds[i].End, cmds[i].End
		}
		raw := src[c.Start:end]
		if end == c.End && c.Name == "if" {
			if r, ok := recognize(c, raw, enc); ok {
				cp := r
				cp.Conditions = slices.Clone(r.Conditions) // the copy shares nothing with the rule: a change made in place is seen
				it.Rule, it.Source, it.orig = &r, raw, &cp
				s.Items = append(s.Items, it)
				continue
			}
		}
		it.Raw = raw
		s.Items = append(s.Items, it)
	}
	s.Tail = strings.TrimSpace(src[last:])
	return s, nil
}

// Write writes a script: the marker, the require of what the rules use and what the script declared, then each block.
func Write(s Script) (string, error) {
	enc := slices.Contains(s.Requires, "encoded-character")
	var body strings.Builder
	used := map[string]bool{}
	for _, it := range s.Items {
		for _, cm := range it.Comments {
			body.WriteString(cm + "\n")
		}
		if it.Name != "" {
			if strings.ContainsAny(it.Name, "\r\n") {
				return "", errors.New("sieverules: a name on one line")
			}
			body.WriteString("# rule:[" + it.Name + "]\n")
		}
		if it.Rule != nil {
			text, err := render(*it.Rule, enc, used)
			if err != nil {
				return "", err
			}
			if it.orig != nil && reflect.DeepEqual(*it.Rule, *it.orig) {
				text = it.Source
			}
			body.WriteString(text + "\n")
		} else {
			body.WriteString(it.Raw + "\n")
		}
		body.WriteString("\n")
	}
	var out strings.Builder
	out.WriteString(Marker + "\n")
	for _, cm := range s.Head {
		out.WriteString(cm + "\n")
	}
	reqs := append([]string(nil), s.Requires...)
	for _, r := range []string{"fileinto", "mailbox", "imap4flags", "body"} {
		if used[r] && !slices.Contains(reqs, r) {
			reqs = append(reqs, r)
		}
	}
	if len(reqs) > 0 {
		q := make([]string, len(reqs))
		for i, r := range reqs {
			q[i] = `"` + r + `"`
		}
		out.WriteString("require [" + strings.Join(q, ", ") + "];\n\n")
	}
	out.WriteString(body.String())
	if s.Tail != "" {
		out.WriteString(s.Tail + "\n")
	}
	return out.String(), nil
}

// quote writes a string; a value with a line end or a NUL is no value of a rule.
func quote(v string, enc bool) (string, error) {
	if strings.ContainsAny(v, "\x00\r\n") {
		return "", errors.New("sieverules: a value on one line, without NUL")
	}
	v = strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v)
	if enc {
		v = strings.ReplaceAll(v, "${", "${hex:24}{")
	}
	return `"` + v + `"`, nil
}

func unquote(v string, enc bool) string {
	if enc {
		return strings.ReplaceAll(v, "${hex:24}{", "${")
	}
	return v
}

// patternOf is the string of a « matches » comparison for what a person typed: * and ? are wildcards, a backslash is itself.
func patternOf(v string) string { return strings.ReplaceAll(v, `\`, `\\`) }

// valueOfPattern reads a pattern back; one that escapes a wildcard is not the screen's.
func valueOfPattern(s string) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		if i+1 >= len(s) || s[i+1] != '\\' {
			return "", false
		}
		b.WriteByte('\\')
		i++
	}
	return b.String(), true
}

var (
	fieldHeaders = map[string][]string{mail.FieldFrom: {"from"}, mail.FieldTo: {"to"}, mail.FieldCc: {"cc"}, mail.FieldToOrCc: {"to", "cc"}}
	matchTag     = map[string]string{mail.CompContains: ":contains", mail.CompIs: ":is", mail.CompPattern: ":matches"}
)

// ErrNotOffered is a condition or an action the core's Sieve has no word for, or the screen no way to write.
var ErrNotOffered = errors.New("sieverules: not a condition or an action the rules write")

func list(items []string, enc bool) (string, error) {
	out := make([]string, len(items))
	for i, s := range items {
		q, err := quote(s, enc)
		if err != nil {
			return "", err
		}
		out[i] = q
	}
	if len(out) == 1 {
		return out[0], nil
	}
	return "[" + strings.Join(out, ", ") + "]", nil
}

// condition writes a condition as a test.
func condition(c mail.Condition, enc bool, used map[string]bool) (string, error) {
	var t string
	cmp := ""
	switch c.Field {
	case mail.FieldFrom, mail.FieldTo, mail.FieldCc, mail.FieldToOrCc:
		names, _ := list(fieldHeaders[c.Field], enc)
		m, ok := matchTag[c.Comparison]
		if !ok {
			return "", fmt.Errorf("%w: %s %s", ErrNotOffered, c.Field, c.Comparison)
		}
		v := c.Value
		if c.Comparison == mail.CompPattern {
			v = patternOf(v)
		}
		qv, err := quote(v, enc)
		if err != nil {
			return "", err
		}
		part := ""
		switch c.Part {
		case mail.PartDomain:
			part = " :domain"
		case mail.PartLocal:
			part = " :localpart"
		case "":
		default:
			return "", fmt.Errorf("%w: part %s", ErrNotOffered, c.Part)
		}
		t = "address" + comparator(c.LetterCase) + part + " " + m + " " + names + " " + qv
	case mail.FieldSubject, mail.FieldHeader:
		name := "subject"
		if c.Field == mail.FieldHeader {
			name = c.Header
		}
		qn, err := quote(name, enc)
		if err != nil {
			return "", err
		}
		if c.Comparison == mail.CompExists {
			t = "exists " + qn
			break
		}
		m, ok := matchTag[c.Comparison]
		if !ok || name == "" {
			return "", fmt.Errorf("%w: %s %s", ErrNotOffered, c.Field, c.Comparison)
		}
		v := c.Value
		if c.Comparison == mail.CompPattern {
			v = patternOf(v)
		}
		qv, err := quote(v, enc)
		if err != nil {
			return "", err
		}
		t = "header" + comparator(c.LetterCase) + " " + m + " " + qn + " " + qv
	case mail.FieldBody:
		if c.Comparison != mail.CompContains {
			return "", fmt.Errorf("%w: body %s", ErrNotOffered, c.Comparison)
		}
		qv, err := quote(c.Value, enc)
		if err != nil {
			return "", err
		}
		used["body"] = true
		t = "body :text" + comparator(c.LetterCase) + " :contains " + qv
	case mail.FieldSize:
		switch c.Comparison {
		case mail.CompPlus:
			cmp = ":over"
		case mail.CompMinus:
			cmp = ":under"
		default:
			return "", fmt.Errorf("%w: size %s", ErrNotOffered, c.Comparison)
		}
		if _, ok := numberValue(c.Value); !ok || strings.TrimSpace(c.Value) != c.Value || c.Value == "" {
			return "", fmt.Errorf("%w: size %q", ErrNotOffered, c.Value)
		}
		t = "size " + cmp + " " + c.Value
	case mail.FieldExchange:
		switch c.Comparison {
		case mail.CompList:
			t = `exists "List-Id"`
		case mail.CompBulk:
			t = `header :is "Precedence" "bulk"`
		default:
			return "", fmt.Errorf("%w: exchange %s", ErrNotOffered, c.Comparison)
		}
	case mail.FieldReceipt:
		if c.Comparison != mail.CompExists {
			return "", fmt.Errorf("%w: receipt %s", ErrNotOffered, c.Comparison)
		}
		t = `header :contains "Content-Type" "report-type=disposition-notification"`
	default:
		return "", fmt.Errorf("%w: %s", ErrNotOffered, c.Field)
	}
	if c.Except {
		return "not " + t, nil
	}
	return t, nil
}

func comparator(letterCase bool) string {
	if letterCase {
		return ` :comparator "i;octet"`
	}
	return ""
}

// render writes a rule as an if block; used collects the capabilities it needs.
func render(r mail.Rule, enc bool, used map[string]bool) (string, error) {
	if r.Redirect != "" || r.HighPriority {
		return "", fmt.Errorf("%w: redirect and high priority", ErrNotOffered)
	}
	var tests []string
	for _, c := range r.Conditions {
		t, err := condition(c, enc, used)
		if err != nil {
			return "", err
		}
		tests = append(tests, t)
	}
	var test string
	switch {
	case len(tests) == 0:
		test = "true"
	case len(tests) == 1:
		test = tests[0]
	case r.All:
		test = "allof (" + strings.Join(tests, ", ") + ")"
	default:
		test = "anyof (" + strings.Join(tests, ", ") + ")"
	}
	if !r.Active {
		test = "allof (false, " + test + ")"
	}
	var flags []string
	if r.Flagged {
		flags = append(flags, `\Flagged`)
	}
	if r.Read {
		flags = append(flags, `\Seen`)
	}
	if r.Tag != "" {
		flags = append(flags, r.Tag)
	}
	var acts []string
	// The marks come first, as addflag: the flags of a message are one variable, and a fileinto or a keep without :flags takes it whole (RFC 5232,
	// 5): this rule's marks and those of the rules that ran before, in each folder the message goes to. A :flags would replace it, and the marks
	// of an earlier rule would be lost.
	if len(flags) > 0 {
		l, err := listAlways(flags, enc)
		if err != nil {
			return "", err
		}
		used["imap4flags"] = true
		acts = append(acts, "addflag "+l+";")
	}
	if r.Folder != "" {
		qf, err := quote(r.Folder, enc)
		if err != nil {
			return "", err
		}
		used["fileinto"], used["mailbox"] = true, true
		acts = append(acts, "fileinto :create "+qf+";")
	}
	if r.Keep {
		acts = append(acts, "keep;")
	}
	if r.Delete {
		acts = append(acts, "discard;")
	}
	if r.Stop {
		acts = append(acts, "stop;")
	}
	var b strings.Builder
	b.WriteString("if " + test + " {\n")
	for _, a := range acts {
		b.WriteString("    " + a + "\n")
	}
	b.WriteString("}")
	return b.String(), nil
}

// listAlways writes a list of strings, between brackets even for one or none.
func listAlways(items []string, enc bool) (string, error) {
	out := make([]string, len(items))
	for i, s := range items {
		q, err := quote(s, enc)
		if err != nil {
			return "", err
		}
		out[i] = q
	}
	return "[" + strings.Join(out, ", ") + "]", nil
}

// recognize reads an if block as a rule; ok only if the rule written back is the same tokens as the block: whatever the screen would
// write differently stays a block that is not touched.
func recognize(c Command, raw string, enc bool) (mail.Rule, bool) {
	r := mail.Rule{Active: true, All: true}
	if c.Test == nil || len(c.Args) != 0 {
		return r, false
	}
	test := c.Test
	if test.Name == "allof" && len(test.Tests) == 2 && test.Tests[0].Name == "false" && len(test.Tests[0].Args) == 0 && len(test.Tests[0].Tests) == 0 {
		r.Active = false
		test = test.Tests[1]
	}
	switch test.Name {
	case "true":
		if len(test.Args) != 0 || len(test.Tests) != 0 {
			return r, false
		}
	case "allof", "anyof":
		if len(test.Args) != 0 || len(test.Tests) < 2 {
			return r, false
		}
		r.All = test.Name == "allof"
		for _, t := range test.Tests {
			cond, ok := readCondition(t, enc)
			if !ok {
				return r, false
			}
			r.Conditions = append(r.Conditions, cond)
		}
	default:
		cond, ok := readCondition(test, enc)
		if !ok {
			return r, false
		}
		r.Conditions = append(r.Conditions, cond)
	}
	if !readActions(c.Block, &r, enc) {
		return r, false
	}
	back, err := render(r, enc, map[string]bool{})
	if err != nil || !sameTokens(raw, back) {
		return r, false
	}
	return r, true
}

type tagArgs struct {
	comparator, part, match, transform string
	numbers                            []string
	strs                               [][]string
	flags                              []string
	hasFlags, create                   bool
	over, under                        bool
}

func readArgs(args []Arg) (tagArgs, bool) {
	var t tagArgs
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a.kind == 't':
			switch a.Tag {
			case "comparator":
				if i+1 >= len(args) || args[i+1].kind != 's' || len(args[i+1].Strs) != 1 {
					return t, false
				}
				t.comparator = args[i+1].Strs[0]
				i++
			case "localpart", "domain", "all":
				t.part = a.Tag
			case "is", "contains", "matches":
				t.match = a.Tag
			case "text", "raw", "content":
				t.transform = a.Tag
			case "over":
				t.over = true
			case "under":
				t.under = true
			case "create":
				t.create = true
			case "flags":
				if i+1 >= len(args) || args[i+1].kind != 's' {
					return t, false
				}
				t.hasFlags, t.flags = true, args[i+1].Strs
				i++
			default:
				return t, false
			}
		case a.kind == 'n':
			t.numbers = append(t.numbers, a.Number)
		default:
			t.strs = append(t.strs, a.Strs)
		}
	}
	return t, true
}

func readCondition(t *Test, enc bool) (mail.Condition, bool) {
	var c mail.Condition
	if t.Name == "not" {
		if len(t.Tests) != 1 || len(t.Args) != 0 || t.Tests[0].Name == "not" {
			return c, false
		}
		c, ok := readCondition(t.Tests[0], enc)
		c.Except = true
		return c, ok
	}
	if len(t.Tests) != 0 {
		return c, false
	}
	a, ok := readArgs(t.Args)
	if !ok {
		return c, false
	}
	switch a.comparator {
	case "":
	case "i;octet":
		c.LetterCase = true
	default:
		return c, false
	}
	value := func(s string, pattern bool) (string, bool) {
		s = unquote(s, enc)
		if pattern {
			return valueOfPattern(s)
		}
		return s, true
	}
	comp := func() (string, bool) {
		switch a.match {
		case "", "is":
			return mail.CompIs, true
		case "contains":
			return mail.CompContains, true
		case "matches":
			return mail.CompPattern, true
		}
		return "", false
	}
	switch t.Name {
	case "address":
		if len(a.strs) != 2 || len(a.strs[1]) != 1 || len(a.numbers) != 0 {
			return c, false
		}
		names := make([]string, len(a.strs[0]))
		for i, n := range a.strs[0] {
			names[i] = strings.ToLower(unquote(n, enc))
		}
		found := false
		for f, h := range fieldHeaders {
			if slices.Equal(h, names) {
				c.Field, found = f, true
			}
		}
		cc, ok := comp()
		if !found || !ok {
			return c, false
		}
		c.Comparison = cc
		switch a.part {
		case "domain":
			c.Part = mail.PartDomain
		case "localpart":
			c.Part = mail.PartLocal
		case "all":
			return c, false
		}
		c.Value, ok = value(a.strs[1][0], cc == mail.CompPattern)
		return c, ok
	case "header":
		if len(a.strs) != 2 || len(a.strs[0]) != 1 || len(a.strs[1]) != 1 || len(a.numbers) != 0 {
			return c, false
		}
		name := unquote(a.strs[0][0], enc)
		cc, ok := comp()
		if !ok {
			return c, false
		}
		switch {
		case strings.EqualFold(name, "Precedence") && cc == mail.CompIs && a.strs[1][0] == "bulk" && !c.LetterCase:
			c.Field, c.Comparison = mail.FieldExchange, mail.CompBulk
			return c, true
		case strings.EqualFold(name, "Content-Type") && cc == mail.CompContains && a.strs[1][0] == "report-type=disposition-notification" && !c.LetterCase:
			c.Field, c.Comparison = mail.FieldReceipt, mail.CompExists
			return c, true
		case strings.EqualFold(name, "subject"):
			c.Field = mail.FieldSubject
		default:
			c.Field, c.Header = mail.FieldHeader, name
		}
		c.Comparison = cc
		c.Value, ok = value(a.strs[1][0], cc == mail.CompPattern)
		return c, ok
	case "exists":
		if len(a.strs) != 1 || len(a.strs[0]) != 1 || len(a.numbers) != 0 || a.comparator != "" || a.match != "" {
			return c, false
		}
		name := unquote(a.strs[0][0], enc)
		switch {
		case strings.EqualFold(name, "List-Id"):
			c.Field, c.Comparison = mail.FieldExchange, mail.CompList
		case strings.EqualFold(name, "subject"):
			c.Field, c.Comparison = mail.FieldSubject, mail.CompExists
		default:
			c.Field, c.Comparison, c.Header = mail.FieldHeader, mail.CompExists, name
		}
		return c, true
	case "body":
		if len(a.strs) != 1 || len(a.strs[0]) != 1 || a.transform != "text" || a.match != "contains" {
			return c, false
		}
		c.Field, c.Comparison = mail.FieldBody, mail.CompContains
		c.Value = unquote(a.strs[0][0], enc)
		return c, true
	case "size":
		if len(a.numbers) != 1 || len(a.strs) != 0 || a.over == a.under {
			return c, false
		}
		c.Field, c.Value = mail.FieldSize, a.numbers[0]
		c.Comparison = mail.CompMinus
		if a.over {
			c.Comparison = mail.CompPlus
		}
		return c, true
	}
	return c, false
}

func readActions(block []Command, r *mail.Rule, enc bool) bool {
	var flags []string
	seen := false // a fileinto, a keep, a discard or a stop came: the marks are before them
	for n, c := range block {
		if len(c.Block) != 0 || c.Test != nil {
			return false
		}
		a, ok := readArgs(c.Args)
		if !ok || a.hasFlags {
			return false
		}
		switch c.Name {
		case "addflag":
			if n != 0 || len(a.strs) != 1 || a.create || seen {
				return false
			}
			flags = a.strs[0]
		case "fileinto":
			if len(a.strs) != 1 || len(a.strs[0]) != 1 || !a.create || r.Folder != "" || r.Keep {
				return false
			}
			r.Folder, seen = unquote(a.strs[0][0], enc), true
		case "keep":
			if len(a.strs) != 0 || a.create || r.Keep {
				return false
			}
			r.Keep, seen = true, true
		case "discard":
			r.Delete, seen = true, true
		case "stop":
			r.Stop, seen = true, true
		default:
			return false
		}
	}
	for _, f := range flags {
		f = unquote(f, enc)
		switch {
		case strings.EqualFold(f, `\Flagged`):
			r.Flagged = true
		case strings.EqualFold(f, `\Seen`):
			r.Read = true
		case r.Tag == "" && f != "" && !strings.HasPrefix(f, `\`):
			r.Tag = f
		default:
			return false
		}
	}
	return true
}

// sameTokens says whether two texts are the same tokens, whatever the white space and the comments between them.
func sameTokens(a, b string) bool {
	la, lb := lexer{src: a, line: 1}, lexer{src: b, line: 1}
	for {
		ta, _, ea := la.next()
		tb, _, eb := lb.next()
		if ea != nil || eb != nil {
			return false
		}
		if ta.kind != tb.kind || ta.text != tb.text {
			return false
		}
		if ta.kind == tokEOF {
			return true
		}
	}
}
