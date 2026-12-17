// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The screens of the first tranche: the domains, their accounts, an account, the search, the administrators, the journal
// and the settings. Every gesture goes through gesture(): the five that ask a fresh proof wait for it in the session, and
// where each goes back to is built here from the route, never taken from the form.

var coreID = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// idOf is the identifier of the route, or "" when it is not one the core makes: it is put into addresses afterwards.
func idOf(r *http.Request, name string) string {
	if v := r.PathValue(name); coreID.MatchString(v) {
		return v
	}
	return ""
}

func (s *Server) notFound(w http.ResponseWriter, r *http.Request, se *session) {
	s.render(w, r, se, http.StatusNotFound, "erreur", view{Title: i18n.Mark("Not found"), Section: "domaines",
		Data: errorView{Message: lang(r).T(RefusalText("not_found"))}})
}

type errorView struct{ Message string }

// failed shows a failure of a reading: an ended session goes to the sign-in, a thing that is not there is a 404, the
// rest is said.
func (s *Server) failed(w http.ResponseWriter, r *http.Request, se *session, section string, err error) {
	var rf *Refusal
	switch {
	case isToken(err):
		s.expired(w, r, se)
	case errors.As(err, &rf) && rf.Code == "not_found":
		s.notFound(w, r, se)
	default:
		s.log.Info("a reading failed", "err", err)
		status, title := http.StatusBadGateway, i18n.Mark("The server did not answer")
		if errors.As(err, &rf) && rf.Status >= 400 && rf.Status < 500 {
			// The server answered, and said no: the page says what it is, not that nothing came back.
			status, title = rf.Status, i18n.Mark("The server refused")
			if rf.Code == "alias_domain" {
				title = i18n.Mark("This domain is an alias")
			}
		}
		s.render(w, r, se, status, "erreur", view{Title: title, Section: section,
			Data: errorView{Message: sentence(lang(r), err)}})
	}
}

func (s *Server) routesTranche1(mux *http.ServeMux) {
	p := s.prefix
	mux.HandleFunc("GET "+p+"/domaines", s.require(s.domainsPage))
	mux.HandleFunc("GET "+p+"/domaines/nouveau", s.require(s.serverOnly(s.newDomainPage)))
	mux.HandleFunc("POST "+p+"/domaines", s.require(s.serverOnly(s.createDomain)))
	mux.HandleFunc("GET "+p+"/domaines/{id}", s.require(s.domainPage))
	mux.HandleFunc("POST "+p+"/domaines/{id}/contact", s.require(s.serverOnly(s.domainContact)))
	mux.HandleFunc("POST "+p+"/domaines/{id}/fermer", s.require(s.serverOnly(s.domainClose)))
	mux.HandleFunc("POST "+p+"/domaines/{id}/rouvrir", s.require(s.serverOnly(s.domainReopen)))
	mux.HandleFunc("POST "+p+"/domaines/{id}/comptes", s.require(s.createAccount))
	mux.HandleFunc("GET "+p+"/comptes/{id}", s.require(s.accountPage))
	mux.HandleFunc("POST "+p+"/comptes/{id}/nom", s.require(s.accountName))
	mux.HandleFunc("POST "+p+"/comptes/{id}/mot-de-passe", s.require(s.accountPassword))
	mux.HandleFunc("POST "+p+"/comptes/{id}/verrouiller", s.require(s.accountLock))
	mux.HandleFunc("POST "+p+"/comptes/{id}/deverrouiller", s.require(s.accountUnlock))
	mux.HandleFunc("POST "+p+"/comptes/{id}/facteur", s.require(s.accountFactor))
	mux.HandleFunc("POST "+p+"/comptes/{id}/fermer", s.require(s.accountClose))
	mux.HandleFunc("POST "+p+"/comptes/{id}/rouvrir", s.require(s.accountReopen))
	mux.HandleFunc("POST "+p+"/comptes/{id}/limite", s.require(s.serverOnly(s.accountQuota)))
	mux.HandleFunc("POST "+p+"/comptes/{id}/alias", s.require(s.aliasAdd))
	mux.HandleFunc("POST "+p+"/comptes/{id}/alias/retirer", s.require(s.aliasRemove))
	mux.HandleFunc("GET "+p+"/recherche", s.require(s.searchPage))
	mux.HandleFunc("GET "+p+"/administrateurs", s.require(s.serverOnly(s.adminsPage)))
	mux.HandleFunc("GET "+p+"/journal", s.require(s.journalPage))
	mux.HandleFunc("GET "+p+"/reglages", s.require(s.serverOnly(s.settingsPage)))
	mux.HandleFunc("GET "+p+"/reglages/sauvegardes", s.require(s.serverOnly(s.backupsPage)))
	mux.HandleFunc("POST "+p+"/reglages/sauvegardes/retention", s.require(s.serverOnly(s.retentionSet)))
	mux.HandleFunc("GET "+p+"/reglages/magasin", s.require(s.serverOnly(s.storePage)))
	s.routesBackups(mux)
	mux.HandleFunc("POST "+p+"/reglages/magasin/age", s.require(s.serverOnly(s.coldDaysSet)))
}

// --- domains ---

type domainsView struct {
	Domains []DomainLine
	Next    string
	After   string
}

func (s *Server) domainsPage(w http.ResponseWriter, r *http.Request, se *session) {
	after := r.URL.Query().Get("after")
	list, err := s.admin.Domains(r.Context(), s.caller(r, se), after, 0)
	if err != nil {
		s.failed(w, r, se, "domaines", err)
		return
	}
	v := domainsView{Domains: list.Domains, After: after}
	if list.Next != nil {
		v.Next = *list.Next
	}
	s.render(w, r, se, http.StatusOK, "domaines", view{Title: i18n.Mark("Domains"), Section: "domaines", Data: v})
}

func (s *Server) newDomainPage(w http.ResponseWriter, r *http.Request, se *session) {
	s.render(w, r, se, http.StatusOK, "domaine-nouveau", view{Title: i18n.Mark("New domain"), Section: "domaines", Data: struct{ Name, Contact string }{}})
}

func (s *Server) createDomain(w http.ResponseWriter, r *http.Request, se *session) {
	name, contact := strings.TrimSpace(r.PostFormValue("nom")), strings.TrimSpace(r.PostFormValue("contact"))
	d, err := s.admin.CreateDomain(r.Context(), s.caller(r, se), name, contact)
	if err != nil {
		if isToken(err) {
			s.expired(w, r, se)
			return
		}
		s.render(w, r, se, statusOfAdmin(err), "domaine-nouveau", view{Title: i18n.Mark("New domain"), Section: "domaines",
			Error: sentence(lang(r), err), Data: struct{ Name, Contact string }{name, contact}})
		return
	}
	s.setFlash(se, lang(r).Tf("The domain %s is created.", d.Domain))
	http.Redirect(w, r, s.prefix+"/domaines/"+url.PathEscape(d.ID), http.StatusSeeOther)
}

// statusOfAdmin is the status a refusal of zcsng-admin is shown with: its own when it is the administrator's to fix.
func statusOfAdmin(err error) int {
	var rf *Refusal
	if errors.As(err, &rf) && rf.Status >= 400 && rf.Status < 500 {
		return rf.Status
	}
	return http.StatusBadGateway
}

type domainView struct {
	Domain   DomainDocument
	Accounts []AccountLine
	Next     string
	After    string
	Closed   bool
	Draft    map[string]string    // a refused creation of an account, but its password
	Usage    map[string]UsageLine // what the accounts' mail takes, by account; nil when the core did not say
}

func (s *Server) domainPage(w http.ResponseWriter, r *http.Request, se *session) {
	id := idOf(r, "id")
	if id == "" {
		s.notFound(w, r, se)
		return
	}
	who := s.caller(r, se)
	d, err := s.admin.Domain(r.Context(), who, id)
	if err != nil {
		s.failed(w, r, se, "domaines", err)
		return
	}
	after := r.URL.Query().Get("after")
	accounts, err := s.admin.Accounts(r.Context(), who, id, after, 0)
	v := domainView{Domain: d, Closed: d.Status == "closed", After: after}
	s.mu.Lock()
	if se.draftOf == id && se.draft["kind"] != "list" { // given back to the domain it was typed for, once; a list's is the lists page's
		v.Draft, se.draft = se.draft, nil
	}
	s.mu.Unlock()
	if err != nil {
		if isToken(err) {
			s.expired(w, r, se)
			return
		}
		// The domain is shown, its accounts say why they are not.
		s.render(w, r, se, http.StatusOK, "domaine", view{Title: d.Domain, Section: "domaines", Error: sentence(lang(r), err), Data: v})
		return
	}
	v.Accounts = accounts.Accounts
	v.Usage = s.usageOf(r.Context(), who, id, after)
	if accounts.Next != nil {
		v.Next = *accounts.Next
	}
	s.render(w, r, se, http.StatusOK, "domaine", view{Title: d.Domain, Section: "domaines", Data: v})
}

func (s *Server) domainBack(id string) string { return s.prefix + "/domaines/" + url.PathEscape(id) }

func (s *Server) domainContact(w http.ResponseWriter, r *http.Request, se *session) {
	id := idOf(r, "id")
	if id == "" {
		s.notFound(w, r, se)
		return
	}
	address := strings.TrimSpace(r.PostFormValue("contact"))
	l := lang(r)
	s.gesture(w, r, se, s.domainBack(id), "", func(ctx context.Context, who Caller) (string, error) {
		_, err := s.admin.SetDomainContact(ctx, who, id, address)
		if err != nil {
			return "", err
		}
		if address == "" {
			return l.T("The contact of the contract is cleared."), nil
		}
		return l.T("The contact of the contract is set."), nil
	})
}

var msgNothingChanged = i18n.Mark("Nothing changed for %s: it was so already.")

var (
	proofClose  = i18n.Mark("To close this, give your password and a code again.")
	proofReopen = i18n.Mark("To reopen this, give your password and a code again.")
	proofFactor = i18n.Mark("To reset this second factor, give your password and a code again.")
	proofPass   = i18n.Mark("To set this password, give your password and a code again.")
)

func (s *Server) domainClose(w http.ResponseWriter, r *http.Request, se *session) {
	id := idOf(r, "id")
	if id == "" {
		s.notFound(w, r, se)
		return
	}
	l := lang(r)
	s.gesture(w, r, se, s.domainBack(id), proofClose, func(ctx context.Context, who Caller) (string, error) {
		d, err := s.admin.CloseDomain(ctx, who, id)
		if err != nil {
			return "", err
		}
		if !d.Changed {
			return l.Tf(msgNothingChanged, d.Domain), nil
		}
		return l.Tf("The domain %s is closed: it is erased when its month is over, unless it is reopened.", d.Domain), nil
	})
}

func (s *Server) domainReopen(w http.ResponseWriter, r *http.Request, se *session) {
	id := idOf(r, "id")
	if id == "" {
		s.notFound(w, r, se)
		return
	}
	l := lang(r)
	s.gesture(w, r, se, s.domainBack(id), proofReopen, func(ctx context.Context, who Caller) (string, error) {
		d, err := s.admin.ReopenDomain(ctx, who, id)
		if err != nil {
			return "", err
		}
		if !d.Changed {
			return l.Tf(msgNothingChanged, d.Domain), nil
		}
		return l.Tf("The domain %s is open again.", d.Domain), nil
	})
}

// --- accounts ---

func (s *Server) createAccount(w http.ResponseWriter, r *http.Request, se *session) {
	id := idOf(r, "id")
	if id == "" {
		s.notFound(w, r, se)
		return
	}
	typed, name, password := strings.TrimSpace(r.PostFormValue("adresse")), strings.TrimSpace(r.PostFormValue("nom")), r.PostFormValue("motdepasse")
	who := s.caller(r, se)
	address, err := s.addressIn(r.Context(), who, id, typed)
	var a AccountDocument
	if err == nil {
		a, err = s.admin.CreateAccount(r.Context(), who, address, name, password)
	}
	if err != nil {
		if isToken(err) {
			s.expired(w, r, se)
			return
		}
		// The password is not given back: the form comes back with the rest.
		s.mu.Lock()
		se.draft, se.draftOf = map[string]string{"address": typed, "name": name}, id
		s.mu.Unlock()
		s.setFlash(se, "!"+sentence(lang(r), err))
		http.Redirect(w, r, s.domainBack(id), http.StatusSeeOther)
		return
	}
	s.setFlash(se, lang(r).Tf("The account %s is created.", a.Address))
	http.Redirect(w, r, s.prefix+"/comptes/"+url.PathEscape(a.ID), http.StatusSeeOther)
}

type accountView struct {
	A                              AccountDocument
	CanLock                        bool
	CanUnlock, CanClose, CanReopen bool
	AskState                       bool       // a closed account that kept no state: reopening asks which
	Usage                          *UsageLine // what its mail takes and the limit that holds; nil when the core did not say
	DelegateOf                     []delegation
	OtherDelegations               int // delegations a delegate looking at the account may not name
}

func (s *Server) accountPage(w http.ResponseWriter, r *http.Request, se *session) {
	id := idOf(r, "id")
	if id == "" {
		s.notFound(w, r, se)
		return
	}
	a, err := s.admin.Account(r.Context(), s.caller(r, se), id)
	if err != nil {
		s.failed(w, r, se, "domaines", err)
		return
	}
	v := accountView{A: a, CanLock: a.Status == StatusActive, CanUnlock: a.Status == StatusLocked,
		CanClose: a.Status != StatusClosed && !a.Admin, CanReopen: a.Status == StatusClosed, AskState: a.Status == StatusClosed && a.ClosedFrom == nil}
	v.Usage = s.usageOfAccount(r.Context(), s.caller(r, se), a.Domain, a.ID)
	v.DelegateOf, v.OtherDelegations = s.delegationsOf(r, s.caller(r, se), a.DelegateOf)
	title := a.Address
	if title == "" {
		title = a.ID
	}
	s.render(w, r, se, http.StatusOK, "compte", view{Title: title, Section: "domaines", Data: v})
}

func (s *Server) accountBack(id string) string { return s.prefix + "/comptes/" + url.PathEscape(id) }

// accountGesture runs a gesture of an account, with the message it says on success.
func (s *Server) accountGesture(w http.ResponseWriter, r *http.Request, se *session, label, done string,
	do func(ctx context.Context, who Caller, id string) (AccountDocument, error)) {
	id := idOf(r, "id")
	if id == "" {
		s.notFound(w, r, se)
		return
	}
	l := lang(r)
	s.gesture(w, r, se, s.accountBack(id), label, func(ctx context.Context, who Caller) (string, error) {
		a, err := do(ctx, who, id)
		if err != nil {
			return "", err
		}
		if !a.Changed {
			// The state was there already: the service says so, and so does the page.
			return l.Tf(msgNothingChanged, a.Address), nil
		}
		return l.Tf(done, a.Address), nil
	})
}

func (s *Server) accountName(w http.ResponseWriter, r *http.Request, se *session) {
	name := strings.TrimSpace(r.PostFormValue("nom"))
	s.accountGesture(w, r, se, "", i18n.Mark("The name of %s is changed."), func(ctx context.Context, who Caller, id string) (AccountDocument, error) {
		return s.admin.SetAccountName(ctx, who, id, name)
	})
}

// accountPassword: the new password goes to the gesture in memory, and nowhere else (see pendingGesture).
func (s *Server) accountPassword(w http.ResponseWriter, r *http.Request, se *session) {
	password := r.PostFormValue("motdepasse")
	s.accountGesture(w, r, se, proofPass, i18n.Mark("The password of %s is set: its sessions end."), func(ctx context.Context, who Caller, id string) (AccountDocument, error) {
		return s.admin.SetPassword(ctx, who, id, password)
	})
}

func (s *Server) accountLock(w http.ResponseWriter, r *http.Request, se *session) {
	s.accountGesture(w, r, se, "", i18n.Mark("The account %s is locked."), func(ctx context.Context, who Caller, id string) (AccountDocument, error) {
		return s.admin.LockAccount(ctx, who, id)
	})
}

func (s *Server) accountUnlock(w http.ResponseWriter, r *http.Request, se *session) {
	s.accountGesture(w, r, se, "", i18n.Mark("The account %s is active again."), func(ctx context.Context, who Caller, id string) (AccountDocument, error) {
		return s.admin.UnlockAccount(ctx, who, id)
	})
}

func (s *Server) accountFactor(w http.ResponseWriter, r *http.Request, se *session) {
	s.accountGesture(w, r, se, proofFactor, i18n.Mark("The second factor of %s is removed: its sessions end."), func(ctx context.Context, who Caller, id string) (AccountDocument, error) {
		return s.admin.ResetFactor(ctx, who, id)
	})
}

func (s *Server) accountClose(w http.ResponseWriter, r *http.Request, se *session) {
	s.accountGesture(w, r, se, proofClose, i18n.Mark("The account %s is closed."), func(ctx context.Context, who Caller, id string) (AccountDocument, error) {
		return s.admin.CloseAccount(ctx, who, id)
	})
}

func (s *Server) accountReopen(w http.ResponseWriter, r *http.Request, se *session) {
	as := r.PostFormValue("etat")
	if as != "" && as != StatusActive && as != StatusLocked {
		as = ""
	}
	s.accountGesture(w, r, se, "", i18n.Mark("The account %s is open again."), func(ctx context.Context, who Caller, id string) (AccountDocument, error) {
		return s.admin.ReopenAccount(ctx, who, id, as)
	})
}

func (s *Server) aliasAdd(w http.ResponseWriter, r *http.Request, se *session) {
	typed := r.PostFormValue("adresse")
	s.accountGesture(w, r, se, "", i18n.Mark("The address %s is added."), func(ctx context.Context, who Caller, id string) (AccountDocument, error) {
		// The domain is the account's own: the account says it.
		own, err := s.admin.Account(ctx, who, id)
		if err != nil {
			return AccountDocument{}, err
		}
		address, err := s.addressIn(ctx, who, own.Domain, typed)
		if err != nil {
			return AccountDocument{}, err
		}
		a, err := s.admin.AddAlias(ctx, who, id, address)
		a.Address = address // the message names the address added
		return a, err
	})
}

func (s *Server) aliasRemove(w http.ResponseWriter, r *http.Request, se *session) {
	address := strings.TrimSpace(r.PostFormValue("adresse"))
	s.accountGesture(w, r, se, "", i18n.Mark("The address %s is removed."), func(ctx context.Context, who Caller, id string) (AccountDocument, error) {
		a, err := s.admin.RemoveAlias(ctx, who, id, address)
		a.Address = address
		return a, err
	})
}

// --- search, administrators, journal, settings ---

type searchView struct {
	Q     string
	Lines []SearchLine
	Done  bool
}

func (s *Server) searchPage(w http.ResponseWriter, r *http.Request, se *session) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	v := searchView{Q: q}
	if q != "" {
		list, err := s.admin.Search(r.Context(), s.caller(r, se), q, 0)
		if err != nil {
			s.failed(w, r, se, "recherche", err)
			return
		}
		v.Lines, v.Done = list.Addresses, true
	}
	s.render(w, r, se, http.StatusOK, "recherche", view{Title: i18n.Mark("Search an account"), Section: "recherche", Data: v})
}

func (s *Server) adminsPage(w http.ResponseWriter, r *http.Request, se *session) {
	list, err := s.admin.Admins(r.Context(), s.caller(r, se))
	if err != nil {
		s.failed(w, r, se, "administrateurs", err)
		return
	}
	s.render(w, r, se, http.StatusOK, "administrateurs", view{Title: i18n.Mark("Administrators"), Section: "administrateurs", Data: list.Admins})
}

type journalView struct {
	Lines []JournalLine
	Next  string
}

func (s *Server) journalPage(w http.ResponseWriter, r *http.Request, se *session) {
	list, err := s.admin.Journal(r.Context(), s.caller(r, se), r.URL.Query().Get("after"), 0)
	if err != nil {
		s.failed(w, r, se, "journal", err)
		return
	}
	v := journalView{Lines: list.Lines}
	if list.Next != nil {
		v.Next = *list.Next
	}
	s.render(w, r, se, http.StatusOK, "journal", view{Title: i18n.Mark("Journal"), Section: "journal", Data: v})
}

func (s *Server) settingsPage(w http.ResponseWriter, r *http.Request, se *session) {
	st, err := s.admin.Settings(r.Context(), s.caller(r, se))
	if err != nil {
		s.failed(w, r, se, "reglages", err)
		return
	}
	s.render(w, r, se, http.StatusOK, "reglages", view{Title: i18n.Mark("Settings"), Section: "reglages", Data: st})
}
