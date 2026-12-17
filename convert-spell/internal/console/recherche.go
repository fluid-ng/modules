// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// searchLimit is how many accounts the search page shows; the server is asked for one more, to say
// that there are more.
const searchLimit = 100

// searchMin is the shortest text searched: one letter would name most of the directory.
const searchMin = 2

type searchView struct {
	Query    string
	Accounts []admin.Account
	TooShort bool
	More     bool
	Limit    int
}

// searchPage looks for an account in the whole directory: by address, display name, login name or
// alias, the words of Classic's search by name (nameFilter, with the text escaped). The call goes out
// with the administrator's own token, and the server lists only what that token may list; a delegated
// administrator's answer is kept to the domains its own list shows, whatever the server returned.
// "Too many" is said from what the server answered, before that keeping.
func (s *Server) searchPage(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	v := searchView{Query: q, Limit: searchLimit}
	if q == "" || utf8.RuneCountInString(q) < searchMin {
		v.TooShort = q != ""
		s.renderSearch(w, r, se, statusFor(q != ""), nil, v)
		return
	}
	p, err := s.dir.Accounts(ctx, "", q, 0, searchLimit+1)
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.renderSearch(w, r, se, status, pb, v)
		}
		return
	}
	v.More = p.More || len(p.Accounts) > searchLimit
	got := p.Accounts
	if !se.who.Global {
		ds, err := s.dir.Domains(ctx)
		if err != nil {
			if status, pb, ok := s.fail(w, r, se, err); ok {
				s.renderSearch(w, r, se, status, pb, v)
			}
			return
		}
		mine := map[string]bool{}
		for _, d := range ds {
			mine[strings.ToLower(d.Name)] = true
		}
		kept := got[:0:0]
		for _, a := range got {
			if mine[strings.ToLower(domainPart(a.Name))] {
				kept = append(kept, a)
			}
		}
		got = kept
	}
	if len(got) > searchLimit {
		got = got[:searchLimit]
	}
	v.Accounts = got
	s.renderSearch(w, r, se, http.StatusOK, nil, v)
}

// renderSearch draws the search page, with the problem to show if there is one.
func (s *Server) renderSearch(w http.ResponseWriter, r *http.Request, se *session, status int, pb *problem, v searchView) {
	s.render(w, r, se, status, "recherche", page{Section: "domaines", Title: lang(r).T("Search the directory"), Problem: pb, Data: v})
}

// statusFor is 400 for a text too short to search, and 200 for the empty page that asks for one.
func statusFor(tooShort bool) int {
	if tooShort {
		return http.StatusBadRequest
	}
	return http.StatusOK
}
