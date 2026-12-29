// SPDX-License-Identifier: AGPL-3.0-or-later

// Package i18n translates what the program says. The source is written in English and the English
// text is the key: T("Wrong password") returns the text itself in English and its translation in
// every other language that has one. A language is one data file, locales/<code>.json (key to
// translation), embedded in the binary: adding a language is adding a file, without touching the
// code. A key a file does not have falls back to English, so a half-translated file is usable.
//
// A Lang is a value, not a setting of the process: a command takes its own once at start, the
// interface takes one for each request, and what goes out in a mail takes the writer's.
//
// Where the interface's language comes from: the profile (zimbraPrefLocale), then Accept-Language, then
// English; Choose(profile, AcceptLanguage(header)...). zimbraPrefLocale is inherited from the class of
// service, and cannot be set on a domain: to put a whole domain in French, set it on the domain's default
// class of service, or on its accounts' class. The interface does not read zimbraLocale. An English profile
// ("en_US") is a choice, and wins over the browser.
//
// Translations are untrusted text. Callers show them as text (never as template.HTML or
// innerHTML), and a translation must carry the same verbs as its key (the tests check it).
package i18n

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

//go:embed locales/*.json
var files embed.FS

// contextSep separates a key from its context: T("New|message") and T("New|folder") are two keys
// whose English text is "New". Without a translation the part before the last separator is returned.
const contextSep = "|"

// Lang is a language: its code and its table. The zero value, and a nil *Lang, are English.
type Lang struct {
	code  string
	table map[string]string
}

// English is the language of the source: it has no table.
var English = &Lang{code: "en"}

var langs = load()

func load() map[string]*Lang {
	out := map[string]*Lang{"en": English}
	entries, err := files.ReadDir("locales")
	if err != nil {
		panic("i18n: " + err.Error())
	}
	for _, e := range entries {
		code := strings.TrimSuffix(e.Name(), ".json")
		if code == e.Name() || code != normalize(code) || code == "" {
			panic("i18n: bad locale file name " + e.Name())
		}
		raw, err := files.ReadFile("locales/" + e.Name())
		if err != nil {
			panic("i18n: " + err.Error())
		}
		t := map[string]string{}
		if err := json.Unmarshal(raw, &t); err != nil {
			panic("i18n: " + e.Name() + ": " + err.Error())
		}
		if code == "en" {
			continue // English is the source: a file named en.json is parsed, so it must be valid, and then ignored
		}
		out[code] = &Lang{code: code, table: t}
	}
	return out
}

// Code is the language's code, lower case, such as "fr" or "pt-br".
func (l *Lang) Code() string {
	if l == nil || l.code == "" {
		return "en"
	}
	return l.code
}

// T is the translation of key, or its English text.
func (l *Lang) T(key string) string {
	if l != nil {
		if s, ok := l.table[key]; ok && s != "" {
			return s
		}
	}
	if i := strings.LastIndex(key, contextSep); i > 0 {
		return key[:i]
	}
	return key
}

// Say is the translation of s when s is a key of the table, and s itself otherwise: it is for the paths
// that take both a key and a text already made (with what a person typed in it), which T would cut at
// a "|".
func (l *Lang) Say(s string) string {
	if l != nil {
		if t, ok := l.table[s]; ok && t != "" {
			return t
		}
	}
	return s
}

// Tf is T followed by fmt.Sprintf. The translation has the verbs of the key.
func (l *Lang) Tf(key string, a ...any) string {
	return fmt.Sprintf(l.T(key), a...)
}

// N is the translation of one or of other, whichever the language's rule picks for n: n > 1 for
// French and Portuguese (0 is singular), n != 1 for the others, English included. The count is
// not written in the text: N(n, "%d failure", "%d failures") is for Tf-style keys, see Nf.
func (l *Lang) N(n int, one, other string) string {
	if l.plural(n) == 0 {
		return l.T(one)
	}
	return l.T(other)
}

// Nf is N followed by fmt.Sprintf with n as its only argument.
func (l *Lang) Nf(n int, one, other string) string {
	return fmt.Sprintf(l.N(n, one, other), n)
}

func (l *Lang) plural(n int) int {
	switch l.Code() {
	case "fr", "pt", "pt-br":
		if n > 1 || n < -1 {
			return 1
		}
		return 0
	}
	if n != 1 {
		return 1
	}
	return 0
}

// Available is the codes of the languages that can be chosen, English first, the others in order.
func Available() []string {
	out := make([]string, 0, len(langs))
	for c := range langs {
		if c != "en" && !hidden(c) {
			out = append(out, c)
		}
	}
	sort.Strings(out)
	return append([]string{"en"}, out...)
}

// All is the codes of every language that has a file, drafts included, English first, the others in order.
func All() []string {
	out := make([]string, 0, len(langs))
	for c := range langs {
		if c != "en" {
			out = append(out, c)
		}
	}
	sort.Strings(out)
	return append([]string{"en"}, out...)
}

// Get is the language of exactly this code, a draft included: for a place that offers the drafts by its
// own rule. Everything that chooses a language from what a browser or an account says uses Lookup.
func Get(code string) (l *Lang, ok bool) {
	l, ok = langs[code]
	return l, ok
}

// names is each language's name in itself: a name is never translated, a reader who cannot read the
// page finds their own.
var names = map[string]string{"en": "English", "fr": "Français", "de": "Deutsch", "it": "Italiano", "es": "Español"}

// Name is the name of the language of this code, in that language, or the code itself.
func Name(code string) string {
	if n, ok := names[code]; ok {
		return n
	}
	return code
}

// normalize lower-cases a locale name and reads "_" as "-"; the result is "" when the value is not a
// locale name: too long, or anything else than letters, digits and "-". The value is looked up in a
// table, never used as a path.
func normalize(v string) string {
	v = strings.ToLower(strings.TrimSpace(strings.ReplaceAll(v, "_", "-")))
	if v == "" || len(v) > 35 {
		return ""
	}
	for _, r := range v {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return ""
		}
	}
	return v
}

// Lookup is the language for a locale name such as "fr_CA" or "en-US": the exact file first, then the
// language alone. Any English counts as present, with or without a file. ok is false when no language
// of ours matches, or when the name is not a locale name.
func Lookup(name string) (l *Lang, ok bool) {
	n := normalize(name)
	if n == "" {
		return nil, false
	}
	if l, ok := langs[n]; ok && !hidden(n) {
		return l, true
	}
	base, _, _ := strings.Cut(n, "-")
	if l, ok := langs[base]; ok && !hidden(base) {
		return l, true
	}
	return nil, false
}

// Choose is the first of the names that is a language of ours, or English: the chain "the profile,
// then Accept-Language, then English" is Choose(profile, FromAcceptLanguage...). Empty names are skipped.
func Choose(names ...string) *Lang {
	for _, n := range names {
		if l, ok := Lookup(n); ok {
			return l
		}
	}
	return English
}

const (
	maxHeader  = 1024
	maxEntries = 20
)

// AcceptLanguage is the language names of an Accept-Language header, best first (q-values, stable
// for equal ones). "*", q=0, a malformed entry and anything beyond the bounds are dropped.
func AcceptLanguage(h string) []string {
	if len(h) > maxHeader {
		h = h[:maxHeader]
	}
	type entry struct {
		name string
		q    float64
	}
	var es []entry
	for _, part := range strings.Split(h, ",") {
		if len(es) == maxEntries {
			break
		}
		name, params, _ := strings.Cut(part, ";")
		name = strings.TrimSpace(name)
		if name == "" || name == "*" || normalize(name) == "" {
			continue
		}
		q := 1.0
		if p := strings.TrimSpace(params); p != "" {
			k, v, _ := strings.Cut(p, "=")
			if strings.TrimSpace(k) != "q" {
				continue
			}
			f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil || f < 0 || f > 1 {
				continue
			}
			q = f
		}
		if q > 0 {
			es = append(es, entry{name, q})
		}
	}
	sort.SliceStable(es, func(i, j int) bool { return es[i].q > es[j].q })
	var out []string
	for _, e := range es {
		out = append(out, e.name)
	}
	return out
}

type ctxKey struct{}

// With returns ctx carrying l: the request's language, for the code that has no other way to be given it.
func With(ctx context.Context, l *Lang) context.Context {
	return context.WithValue(ctx, ctxKey{}, l)
}

// Of is the language ctx carries; ok is false when it carries none.
func Of(ctx context.Context) (l *Lang, ok bool) {
	l, ok = ctx.Value(ctxKey{}).(*Lang)
	return l, ok && l != nil
}

// From is the language ctx carries, or English.
func From(ctx context.Context) *Lang {
	if l, ok := ctx.Value(ctxKey{}).(*Lang); ok && l != nil {
		return l
	}
	return English
}

// Mark is the key it is given: it says that a table of the sources holds a text that T translates when the
// table is shown, so that the guard sees the key, and the French file keeps its translation.
func Mark(key string) string { return key }
