// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The language of a request is the account's (zimbraPrefLocale, its class of service's when it has none
// of its own), then the browser's (Accept-Language), then English. The first of them that is a language
// we have wins. A page that no session reaches, the sign-in page among them, has the browser's alone.

// otherwiseLanguage is the language of a request that names none we have: English, "". The tests of the
// pages set it to "fr" once, in TestMain, so that what they read in French is still read in French; a test
// of the English default sets it back.
var otherwiseLanguage = ""

// languageOf is the language for an account's preference and a browser's Accept-Language header.
func languageOf(pref, acceptLanguage string) *i18n.Lang {
	names := append([]string{pref}, i18n.AcceptLanguage(acceptLanguage)...)
	return i18n.Choose(append(names, otherwiseLanguage)...)
}

// withLanguage gives each request the language its browser asks for: require adds the account's.
func (s *Server) withLanguage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(i18n.With(r.Context(), languageOf("", r.Header.Get("Accept-Language")))))
	})
}

// accountLanguage is ctx with the language of the session's account, when the source tells it. It
// comes after the token is in ctx. A failure keeps the browser's language: the page has other calls
// that say the session is over, and this one is not what a page waits for.
func (s *Server) accountLanguage(ctx context.Context, r *http.Request) context.Context {
	src, ok := s.store.(interface {
		Locale(context.Context) (string, error)
	})
	if !ok {
		return ctx
	}
	pref, err := src.Locale(ctx)
	if err != nil || pref == "" {
		return ctx
	}
	return i18n.With(ctx, languageOf(pref, r.Header.Get("Accept-Language")))
}

// dayText is the day of t as the language writes it: 04/10/2026 in French, 2026-10-04 elsewhere.
func dayText(l *i18n.Lang, t time.Time) string {
	return t.Format(l.T("2006-01-02|date layout"))
}

// lang is the language of r. A request that no middleware reached (a handler called on its own) has
// the browser's.
func lang(r *http.Request) *i18n.Lang {
	if l, ok := i18n.Of(r.Context()); ok {
		return l
	}
	return languageOf("", r.Header.Get("Accept-Language"))
}

// languageNames is each language's name in itself, as the setting lists them: a name is never
// translated, a reader who cannot read the page finds their own.
var languageNames = map[string]string{"en": "English", "fr": "Français"}

// languageCodes is the languages the catalogue has, English first.
func languageCodes() []string { return i18n.Available() }

// LanguageChoice is a language of the setting.
type LanguageChoice struct {
	Code, Label string
	Selected    bool
}

// languageChoices lists the catalogue's languages, with the one the account has selected: the language
// its value names ("fr_CA" is French), or the page's own when it has none. A value the catalogue lacks
// ("de") is listed as it is, selected, so that saving the form leaves it as it is.
func languageChoices(l *i18n.Lang, pref string) []LanguageChoice {
	have, known := i18n.Lookup(pref)
	if pref == "" {
		have, known = l, true
	}
	var out []LanguageChoice
	for _, c := range languageCodes() {
		out = append(out, LanguageChoice{Code: c, Label: languageNames[c], Selected: known && have.Code() == c})
	}
	if !known {
		out = append(out, LanguageChoice{Code: pref, Label: l.Tf("%s (not in this interface)", pref), Selected: true})
	}
	return out
}

// sameLanguage says whether the language a form names is the one the account's value already means.
func sameLanguage(pref, code string) bool {
	if pref == "" {
		return false
	}
	have, ok := i18n.Lookup(pref)
	want, ok2 := i18n.Lookup(code)
	return pref == code || (ok && ok2 && have.Code() == want.Code())
}
