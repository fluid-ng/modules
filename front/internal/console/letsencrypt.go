// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The Let's Encrypt agent of the console's server, fluid-ng-admin-acme (docs/admin/certificats.md).
// The agent judges every request: the console passes the administrator's own token, and the agent
// asks Zimbra who holds it and checks their rights on the server by CheckRight. The console shows
// what the agent says, and keeps nothing of it.

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// UseACME gives the console the agent's interface. Without it, the console has no Let's Encrypt
// page; with it and its socket not there, the page says so.
func (s *Server) UseACME(a acmeadmin.Service) { s.acme = a }

func (s *Server) acmeCaller(se *session) acmeadmin.Caller { return acmeadmin.Caller{Token: se.token} }

// acmeProblem says an error of the agent in words, on the server named server. whole tells a refusal
// that is the page's (a right, or the session the agent no longer takes) from an error that stays in
// its block.
func acmeProblem(l *i18n.Lang, err error, server string) (status int, pb *problem, whole bool) {
	if errors.Is(err, context.DeadlineExceeded) {
		return http.StatusGatewayTimeout, &problem{l.T("The Let's Encrypt agent did not answer in time. Try again in a moment."), ""}, false
	}
	msg := acmeadmin.MessageOf(err)
	switch acmeadmin.ReasonOf(err) {
	case acmeadmin.ReasonSession:
		return http.StatusUnauthorized, nil, true
	case acmeadmin.ReasonRight:
		what := l.T("a right")
		if right := acmeadmin.RightOf(err); right != "" {
			what = l.Tf("the right %s", right)
		}
		return http.StatusForbidden, &problem{l.Tf("Your rights do not allow it: the Let's Encrypt agent asks for %s on the server %s.", what, server), ""}, true
	case acmeadmin.ReasonZimbra:
		return http.StatusBadGateway, &problem{l.T("The Let's Encrypt agent could not check your rights with Zimbra. Try again in a moment."), msg}, false
	case acmeadmin.ReasonRequest:
		return http.StatusBadRequest, &problem{l.T("The Let's Encrypt agent refused the request as malformed."), msg}, false
	case acmeadmin.ReasonState:
		return http.StatusInternalServerError, &problem{l.T("The Let's Encrypt agent does not read its state."), msg}, false
	case acmeadmin.ReasonRead:
		return http.StatusInternalServerError, &problem{l.T("The Let's Encrypt agent does not read its journal: its events are not shown."), msg}, false
	case acmeadmin.ReasonJournal:
		return http.StatusServiceUnavailable, &problem{l.T("The Let's Encrypt agent's journal can no longer be written: the agent stops, and does nothing more until it is restarted."), msg}, false
	case acmeadmin.ReasonUnreachable:
		return http.StatusServiceUnavailable, &problem{l.T("The Let's Encrypt agent does not answer on its socket: \"systemctl status fluid-ng-admin-acme\" says whether it runs."), ""}, false
	case acmeadmin.ReasonBusy:
		return http.StatusConflict, &problem{l.T("Another action of the Let's Encrypt agent is in progress: wait for its end, which the page shows, then try again."), msg}, false
	case acmeadmin.ReasonNoAccount:
		return http.StatusConflict, &problem{l.T("No Let's Encrypt account is registered for this environment: first accept its terms, on the account page."), msg}, false
	case acmeadmin.ReasonTerms:
		return http.StatusConflict, &problem{l.T("Let's Encrypt's terms have changed since they were shown: read the current ones, then accept them."), msg}, false
	case acmeadmin.ReasonNames:
		return http.StatusConflict, &problem{l.T("The server's name does not pass the names rule: no certificate can be ordered."), msg}, false
	case acmeadmin.ReasonRoute:
		return http.StatusConflict, &problem{l.T("The challenge route is missing: the local probe of the server's name fails, and no certificate can be ordered."), msg}, false
	case acmeadmin.ReasonSummary:
		return http.StatusConflict, &problem{l.T("This summary is no longer in the agent: expired, replaced by other checks, already used, or lost at a restart of the agent. Do the checks again."), msg}, false
	case acmeadmin.ReasonLimit:
		return http.StatusConflict, &problem{l.T("The limit of certificates for these names is reached."), msg}, false
	case acmeadmin.ReasonMode:
		return http.StatusConflict, &problem{l.T("The Let's Encrypt agent does not set this mode on its certificate."), msg}, false
	case acmeadmin.ReasonACME:
		return http.StatusBadGateway, &problem{l.T("The Let's Encrypt directory did not answer, or refused."), msg}, false
	case acmeadmin.ReasonChallenges:
		return http.StatusServiceUnavailable, &problem{l.T("The challenge server is already serving too many: try again in a few minutes."), msg}, false
	case acmeadmin.ReasonGestures:
		return http.StatusBadGateway, &problem{l.T("A gesture of the Let's Encrypt agent failed."), msg}, false
	}
	return http.StatusBadGateway, &problem{l.T("The Let's Encrypt agent answered in a way the console does not read."), msg}, false
}

// --- The page ---

type acmeView struct {
	Server string
	// Absent: the agent's socket is not there.
	Absent      bool
	State       *acmeadmin.State
	StateError  *problem
	Events      []acmeadmin.Event
	Unread      int
	EventsError *problem
	// Form is the form of the controls, as it was sent, with what refused it.
	Form acmeForm
	// Kept: the summary of the controls the session keeps, for an order; nil without one.
	Kept *acmeadmin.Summary
	// The forms of the other actions, each with what refused it, and the status of the page then.
	WindowForm     acmeWindowForm
	SelfForm       acmeSelfForm
	RestartProblem *problem
	ReloadProblem  *problem
	// ModeProblem: what refused a change of the mode, in the card of the renewal.
	ModeProblem *problem
	Status      int
	// Now: when the page was read, for the due date, the end and the alert of the renewal.
	Now time.Time
	// InService: the certificates the server serves today, read as the Certificates page reads them,
	// without the agent; InServiceError when that reading failed. Not read for the follow of the page.
	InService      []inServiceCert
	InServiceError *problem
	// ProxyHTTPS: the proxy's effective mode is https. Nothing listens on port 80, and Let's Encrypt
	// cannot validate by HTTP-01: neither the controls nor an order are offered. A mode the console
	// cannot read blocks nothing: the agent's probe of the route stays the guard.
	ProxyHTTPS bool
}

// proxyInHTTPS: the proxy of sv serves https alone, in the value it runs with, the global one when
// the server has none of its own.
func proxyInHTTPS(sv *admin.Server) bool {
	return sv.Effective.Get("zimbraReverseProxyMailMode") == "https"
}

// Running: the last operation has no end yet; the page follows it.
func (v acmeView) Running() bool {
	return v.State != nil && v.State.Operation != nil && v.State.Operation.Ended.IsZero()
}

// viewWords are the views of the DNS the agent names, said by the page in its language (certificats.html).
var viewWords = []string{i18n.Mark("public|DNS view"), i18n.Mark("internal only|DNS view")}

// acmeWords: the actions, steps and results of the agent, in words; what is not here shows as it
// is.
var acmeWords = map[string]string{
	"agent.start":               i18n.Mark("agent start"),
	"agent.stop":                i18n.Mark("agent stop"),
	"certificate.state":         i18n.Mark("reading"),
	"certificate.window":        i18n.Mark("window"),
	"certificate.acme.account":  i18n.Mark("account"),
	"certificate.acme.checks":   i18n.Mark("checks"),
	"certificate.acme.try":      i18n.Mark("dry run"),
	"certificate.acme.obtain":   i18n.Mark("obtain"),
	"certificate.acme.renew":    i18n.Mark("renew"),
	"certificate.acme.mode":     i18n.Mark("mode"),
	"certificate.acme.withdraw": i18n.Mark("withdrawal"),
	"certificate.self_signed":   i18n.Mark("self-signed"),
	"certificate.reload":        i18n.Mark("reload"),
	"certificate.restart":       i18n.Mark("restart"),

	"etat":         i18n.Mark("state"),
	"cle":          i18n.Mark("key"),
	"defi":         i18n.Mark("challenge"),
	"chaine":       i18n.Mark("chain"),
	"deploiement":  i18n.Mark("deployment"),
	"attente":      i18n.Mark("wait for the window"),
	"verification": i18n.Mark("verification"),
	"autosigne":    i18n.Mark("self-signed"),
	"redemarrage":  i18n.Mark("restart"),
	"derive":       i18n.Mark("drift"),
	"choix":        i18n.Mark("choice of names"),

	"automatique": i18n.Mark("automatic"),
	"manuel":      i18n.Mark("by hand"),

	"refuse": i18n.Mark("refused"),
}

// acmeWordIn says a state of the ACME agent in the language l.
func acmeWordIn(l *i18n.Lang, v string) string {
	if w, ok := acmeWords[acmeadmin.ActionOf(v)]; ok {
		return l.T(w)
	}
	return v
}

// shortPrint is the start of a fingerprint, as the page shows it; the whole is in its title.
func shortPrint(fp string) string {
	if len(fp) > 16 {
		return fp[:16] + "…"
	}
	return fp
}

// letsEncryptServer: the pages of the agent exist when the console has it, and only for the
// console's own server, where it runs.
func (s *Server) letsEncryptServer(w http.ResponseWriter, r *http.Request, se *session) (*admin.Server, bool) {
	if s.acme == nil {
		s.render(w, r, se, http.StatusNotFound, "erreur", page{Section: "certificats", Title: "Not found", Problem: &problem{
			lang(r).T("The console is not linked to the Let's Encrypt agent (-acme)."), ""}})
		return nil, false
	}
	return s.ownServerPage(w, r, se, "Let's Encrypt", func(name string) string {
		return lang(r).Tf("The Let's Encrypt agent acts only on the server where it runs, the one the console talks to. For %s, use the console of that server.", name)
	}, i18n.Mark("The console does not know which server it talks to (-zimbra-name): it shows the Let's Encrypt agent of no server."))
}

func (s *Server) letsEncryptPage(w http.ResponseWriter, r *http.Request, se *session) {
	sv, ok := s.letsEncryptServer(w, r, se)
	if !ok {
		return
	}
	s.showLetsEncrypt(w, r, se, sv, acmeView{Server: sv.Name, Form: acmeForm{Env: acmeadmin.EnvProduction, KeyBits: 2048}})
}

// showLetsEncrypt renders the page, or says that the agent does not run.
func (s *Server) showLetsEncrypt(w http.ResponseWriter, r *http.Request, se *session, sv *admin.Server, v acmeView) {
	if !s.acme.Available() {
		v.Absent = true
		s.render(w, r, se, http.StatusOK, "certificat-letsencrypt", page{Section: "certificats", Title: "Let's Encrypt", Data: v})
		return
	}
	s.renderLetsEncrypt(w, r, se, sv, v)
}

// renderLetsEncrypt reads the state and the journal together, and the certificates in service. A
// reading the agent refuses, or that fails, is journaled once for the page; one it gives is not, as
// the page is read again while an action runs. The follow of the page, every 2 s, shows only #suivi:
// it does not read the certificates, four zmcertmgr on the server each time.
func (s *Server) renderLetsEncrypt(w http.ResponseWriter, r *http.Request, se *session, sv *admin.Server, v acmeView) {
	ctx := r.Context()
	caller := s.acmeCaller(se)
	var (
		st           acmeadmin.State
		ev           acmeadmin.Events
		certs        []admin.Certificate
		stErr, evErr error
		certErr      error
		wg           sync.WaitGroup
		follow       = r.Header.Get("HX-Target") == "suivi"
	)
	wg.Add(2)
	go func() { defer wg.Done(); st, stErr = s.acme.State(ctx, caller) }()
	go func() { defer wg.Done(); ev, evErr = s.acme.Events(ctx, caller) }()
	if !follow {
		wg.Go(func() { certs, certErr = s.dir.Certificates(ctx, sv.ID) })
	}
	wg.Wait()

	if err := cmp.Or(stErr, evErr); err != nil {
		s.refusedReading(r, se, "certificate.state", &Target{Type: "server", ID: sv.ID, Name: sv.Name}, err)
	}
	for _, err := range []error{stErr, evErr} {
		if err == nil {
			continue
		}
		if status, pb, whole := acmeProblem(lang(r), err, sv.Name); whole {
			if status == http.StatusUnauthorized {
				s.expired(w, r, se)
			} else {
				s.render(w, r, se, status, "erreur", page{Section: "certificats", Title: "Access denied", Problem: pb})
			}
			return
		}
	}
	status := cmp.Or(v.Form.Status, v.Status, http.StatusOK)
	if stErr != nil {
		code, pb, _ := acmeProblem(lang(r), stErr, sv.Name)
		v.StateError = pb
		if status == http.StatusOK {
			status = code
		}
	} else {
		v.State = &st
	}
	if evErr != nil {
		code, pb, _ := acmeProblem(lang(r), evErr, sv.Name)
		v.EventsError = pb
		if status == http.StatusOK {
			status = code
		}
	} else {
		v.Events, v.Unread = ev.List, ev.Unread
	}
	if certErr != nil {
		var ok bool
		if v.InServiceError, ok = s.part(w, r, se, certErr); !ok {
			return
		}
	}
	v.Kept = s.keptSummary(se)
	v.Now = s.now()
	if !follow {
		v.InService = inService(lang(r), certs, v.Now)
	}
	v.ProxyHTTPS = proxyInHTTPS(sv)
	s.render(w, r, se, status, "certificat-letsencrypt", page{Section: "certificats", Title: "Let's Encrypt", Data: v})
}
