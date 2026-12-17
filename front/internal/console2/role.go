// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"context"
	"net/http"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The role of the caller (contract 1.2): an administrator of the server, or a delegate of some domains. The console asks
// the service who the caller is at every page and keeps nothing of the answer: a right that is taken away shows on the
// next page. What the console hides from a delegate is a convenience; the service refuses it all the same (forbidden).

type meKey struct{}

// meOf is who the page's request is for, as the service said it at the start of the page.
func meOf(r *http.Request) Me {
	m, _ := r.Context().Value(meKey{}).(Me)
	return m
}

func isDelegate(r *http.Request) bool { return meOf(r).Role == RoleDelegate }

// withMe asks the service who the caller is. A refusal "token" is an ended session; any other failure leaves the page the
// menu of an administrator of the server, whose gestures the service refuses to a delegate all the same.
func (s *Server) withMe(r *http.Request, se *session) (*http.Request, error) {
	me, err := s.admin.Me(r.Context(), s.caller(r, se))
	if err != nil {
		if isToken(err) {
			return r, err
		}
		s.log.Info("who the caller is was not read", "err", err)
		me = Me{}
	}
	return r.WithContext(context.WithValue(r.Context(), meKey{}, me)), nil
}

// serverOnly keeps a page to the administrators of the server: to a delegate it says forbidden, without asking the
// service.
func (s *Server) serverOnly(h func(http.ResponseWriter, *http.Request, *session)) func(http.ResponseWriter, *http.Request, *session) {
	return func(w http.ResponseWriter, r *http.Request, se *session) {
		if isDelegate(r) {
			s.forbidden(w, r, se)
			return
		}
		h(w, r, se)
	}
}

func (s *Server) forbidden(w http.ResponseWriter, r *http.Request, se *session) {
	s.render(w, r, se, http.StatusForbidden, "erreur", view{Title: i18n.Mark("Not allowed"), Section: secDomains,
		Data: errorView{Message: lang(r).T(RefusalText("forbidden"))}})
}

// msgNothingToAdminister is what a sign-in says when the service has no token for the account: it signs in at the core,
// and administers nothing here (a delegate none of whose domains is active, an administrator whose account is closed).
var msgNothingToAdminister = i18n.Mark("This account has nothing to administer here.")

// errLocalOnly is what a form says when it asked for the part of an address before the "@" and got more, or nothing.
var errLocalOnly = i18n.New("Give the part before the @ alone: the domain is fixed.")

// addressIn makes the address a form asked for: the part typed, in the domain the page is of (named by the service, by
// its id). A part with an "@" or a blank is refused here, before any call that would make an address of another domain.
func (s *Server) addressIn(ctx context.Context, who Caller, domainID, typed string) (string, error) {
	local := strings.TrimSpace(typed)
	if local == "" || strings.ContainsAny(local, "@ \t\r\n") {
		return "", errLocalOnly
	}
	d, err := s.admin.Domain(ctx, who, domainID)
	if err != nil {
		return "", err
	}
	return local + "@" + d.Domain, nil
}

// domainOfAddress is what follows the last "@" of an address: the domain a page of an account or a list is of.
func domainOfAddress(address string) string {
	return address[strings.LastIndex(address, "@")+1:]
}
