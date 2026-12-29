// SPDX-License-Identifier: AGPL-3.0-or-later

package i18n

import (
	"fmt"
	"html/template"
)

// Funcs is the template functions bound to l: {{t "Open"}}, {{tf "%d found" .N}}, {{n .N "one" "other"}},
// {{nf .N "%d failure" "%d failures"}}. Because they are bound to a language, they work everywhere in a
// template (inside range, with and sub-templates called with other data), where a .Lang field would not.
func (l *Lang) Funcs() template.FuncMap {
	return template.FuncMap{"t": l.T, "tf": l.Tf, "n": l.N, "nf": l.Nf}
}

// Set is one parsed set of templates for each language we have, English included.
type Set struct {
	by map[string]*template.Template
}

// NewSet parses the templates once for each language: parse is given that language's functions, and adds
// its own before parsing.
func NewSet(parse func(funcs template.FuncMap) (*template.Template, error)) (*Set, error) {
	s := &Set{by: map[string]*template.Template{}}
	for _, code := range Available() {
		l, _ := Lookup(code)
		t, err := parse(l.Funcs())
		if err != nil {
			return nil, fmt.Errorf("i18n: templates for %s: %w", code, err)
		}
		s.by[code] = t
	}
	return s, nil
}

// NewSetLang is NewSet for a parse that needs the language itself, not only its template functions: it
// builds the functions that say a word of the interface (a right, a day) for that language.
// Drafts have their set too, for a place that offers them by its own rule (Get).
func NewSetLang(parse func(l *Lang) (*template.Template, error)) (*Set, error) {
	s := &Set{by: map[string]*template.Template{}}
	for _, code := range All() {
		l, _ := Get(code)
		t, err := parse(l)
		if err != nil {
			return nil, fmt.Errorf("i18n: templates for %s: %w", code, err)
		}
		s.by[code] = t
	}
	return s, nil
}

// For is the templates of l, or the English ones when l has none.
func (s *Set) For(l *Lang) *template.Template {
	if t, ok := s.by[l.Code()]; ok {
		return t
	}
	return s.by["en"]
}
