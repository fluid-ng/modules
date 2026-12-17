// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	netmail "net/mail"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The most a message is redirected to at once.
const redirectMax = 20

// redirect sends a message again as it is, its sender kept, to the addresses given (Classic's
// « Rediriger », BounceMsg). The page asks first, naming them: confirme says it did.
func (s *Server) redirect(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	to, refusal := redirectRecipients(lang(r), r.PostFormValue("a"))
	if refusal == "" && r.PostFormValue("confirme") != "1" {
		refusal = lang(r).T("Confirm the redirection.")
	}
	if refusal != "" {
		http.Error(w, refusal, http.StatusUnprocessableEntity)
		return
	}
	if err := s.store.Redirect(r.Context(), r.PathValue("msg"), to); err != nil {
		s.failure(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// redirectRecipients reads the addresses, separated by commas, semicolons or rows; « Nom
// <adresse> » is read too. It says what is wrong, in words for the page.
func redirectRecipients(l *i18n.Lang, v string) ([]mail.Address, string) {
	var out []mail.Address
	for _, f := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ';' || r == '\n' || r == '\r' }) {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		a, err := netmail.ParseAddress(f)
		if err != nil || !strings.Contains(a.Address[strings.LastIndexByte(a.Address, '@')+1:], ".") {
			return nil, l.Tf("Unreadable address: %s", f)
		}
		out = append(out, mail.Address{Name: a.Name, Email: a.Address})
	}
	switch {
	case len(out) == 0:
		return nil, l.T("Give at least one address.")
	case len(out) > redirectMax:
		return nil, l.T("Twenty addresses at most.")
	}
	return out, ""
}
