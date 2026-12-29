// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"net/http"
	"reflect"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// A page is a template and the type of what it reads. The handle ties the two: show takes the data of the handle's type, and the compiler refuses
// another; the test of typage_test.go reads every template against the type of its handle, so that a field that is absent or renamed fails
// the suite, not a page of the console at run time.

// pageView is what a template receives: the frame of every page, and the data of this one.
type pageView[D any] struct {
	L        *i18n.Lang
	Prefix   string
	CSRF     string
	Title    string
	Section  string
	Who      Identity
	Delegate bool // the caller administers some domains and not the server: the menu is shorter
	Factor   bool // the sign-in went through a second factor: a proof again asks its code too
	Flash    string
	Error    string
	Refresh  int // seconds after which the page reads itself again, 0: it does not
	Data     D
}

// handle is the handle of a template: its name, and the type of its data.
type handle[D any] struct{ name string }

// pageType is what the test reads of a handle: the template and the type it receives as its dot.
type pageType struct {
	name string
	dot  reflect.Type
}

// pages lists every handle, in the order they were made.
var pages []pageType

func newPage[D any](name string) handle[D] {
	pages = append(pages, pageType{name: name, dot: reflect.TypeFor[pageView[D]]()})
	return handle[D]{name: name}
}

// opts is what a page says of itself: its title (in English, said in the language of the page), the section of the menu it belongs to, a
// problem to show above, and the delay after which it reads itself again.
type opts struct {
	Title, Section, Error string
	Refresh               int
}

// The pages of the console.
var (
	pgHome        = newPage[homeView]("accueil")
	pgSignIn      = newPage[signInView]("connexion")
	pgCodes       = newPage[signInView]("codes")
	pgProof       = newPage[proofView]("preuve")
	pgError       = newPage[errorView]("erreur")
	pgDomains     = newPage[domainsView]("domaines")
	pgNewDomain   = newPage[newDomainView]("domaine-nouveau")
	pgDomain      = newPage[domainView]("domaine")
	pgAccount     = newPage[accountView]("compte")
	pgSearch      = newPage[searchView]("recherche")
	pgAdmins      = newPage[[]AdminLine]("administrateurs")
	pgJournal     = newPage[journalView]("journal")
	pgSettings    = newPage[SettingsShown]("reglages")
	pgBackups     = newPage[backupsView]("sauvegardes")
	pgStore       = newPage[storeView]("magasin")
	pgMove        = newPage[moveView]("deplacement")
	tplConfirm    = newPage[confirmView]("confirmer")
	tplDelegates  = newPage[delegatesView]("delegues")
	tplLists      = newPage[listsView]("listes")
	tplList       = newPage[listView]("liste")
	tplListDelete = newPage[listDeleteView]("liste-supprimer")
)

// newDomainView is the form of a new domain: what was typed, given back when the creation is refused.
type newDomainView struct{ Name, Contact string }

// show draws a page: the frame (the language, the forms' key and the identity of the sign-in, the message it keeps for once) around the data.
func show[D any](s *Server, w http.ResponseWriter, r *http.Request, se *session, status int, h handle[D], data D, o opts) {
	l := lang(r)
	p := pageView[D]{L: l, Prefix: s.prefix, Title: l.T(o.Title), Section: o.Section, Error: o.Error, Refresh: o.Refresh, Data: data, Delegate: isDelegate(r)}
	if p.Error != "" {
		p.Error = l.T(p.Error)
	}
	if se != nil {
		s.mu.Lock()
		p.CSRF, p.Who, p.Factor = se.csrf, se.who, se.factor
		p.Flash, se.flash = se.flash, ""
		s.mu.Unlock()
		// A message that starts with "!" is a problem, already in the language of the page.
		if strings.HasPrefix(p.Flash, "!") {
			p.Error, p.Flash = p.Flash[1:], ""
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.tpl.For(l).ExecuteTemplate(w, h.name, p); err != nil {
		s.log.Error("template", "name", h.name, "err", err)
	}
}
