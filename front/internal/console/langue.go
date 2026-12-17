// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The language of a request is the account's (zimbraPrefLocale, the effective one, read with the identity
// at sign-in), then the browser's (Accept-Language), then English. The sign-in page, which no account
// reaches yet, has the browser's alone.

// otherwiseLanguage is the language of a request that names none we have: English, "". The tests of the
// pages set it to "fr" once, in TestMain, so that what they read in French is still read in French; a test
// of the English default sets it back.
var otherwiseLanguage = ""

// languageOf is the language for an account's preference and a browser's Accept-Language header.
func languageOf(pref, acceptLanguage string) *i18n.Lang {
	names := append([]string{pref}, i18n.AcceptLanguage(acceptLanguage)...)
	return i18n.Choose(append(names, otherwiseLanguage)...)
}

// withLanguage gives each request the language its browser asks for.
func (s *Server) withLanguage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(i18n.With(r.Context(), languageOf("", r.Header.Get("Accept-Language")))))
	})
}

// lang is the language of r. A request that no middleware reached has the browser's.
func lang(r *http.Request) *i18n.Lang {
	if l, ok := i18n.Of(r.Context()); ok {
		return l
	}
	return languageOf("", r.Header.Get("Accept-Language"))
}
