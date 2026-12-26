// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The account of an environment, and the controls before an order (docs/admin/certificats.md,
// § 6.1 and § 6.3). The agent judges each request with the administrator's token; the console
// checks what it sends, asks the second confirmation before the account, and writes the audit.

import (
	"errors"
	"net/http"
	"net/mail"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// maxName: a DNS name, at most.
const maxName = 253

// envWords: the environments, in words.
var envWords = map[string]string{acmeadmin.EnvProduction: i18n.Mark("production"), acmeadmin.EnvTry: i18n.Mark("test")}

// envWord is the word of an environment in the language l.
func envWord(l *i18n.Lang, env string) string { return l.T(envWords[env]) }

func (s *Server) letsEncryptURL(sv *admin.Server) string {
	return s.prefix + "/certificats/" + url.PathEscape(sv.Name) + "/letsencrypt"
}

func serverTarget(sv *admin.Server) *Target { return &Target{Type: "server", ID: sv.ID, Name: sv.Name} }

// acmeWhole ends a request the agent refused as a whole: the session it no longer takes, or a
// right missing. It returns false when the error is not one of those.
func (s *Server) acmeWhole(w http.ResponseWriter, r *http.Request, se *session, sv *admin.Server, err error) bool {
	status, pb, whole := acmeProblem(lang(r), err, sv.Name)
	if !whole {
		return false
	}
	if status == http.StatusUnauthorized {
		s.expired(w, r, se)
	} else {
		s.render(w, r, se, status, "erreur", page{Section: "certificats", Title: "Access denied", Problem: pb})
	}
	return true
}

// --- The account ---

type acmeAccountView struct {
	Server, Env, Back string
	Absent            bool
	Account           *acmeadmin.Account
	// Terms: the terms of the moment the form offers; Contact, what was sent: nothing is proposed.
	Terms, Contact string
	Accepted       bool
	Problem        *problem
	Fresh          int
}

func (s *Server) accountURL(sv *admin.Server, env string) string {
	return s.letsEncryptURL(sv) + "/compte?environnement=" + url.QueryEscape(env)
}

// accountEnv reads the environment of a request about the account, or answers 400.
func (s *Server) accountEnv(w http.ResponseWriter, r *http.Request, se *session, env string) bool {
	if acmeadmin.Env(env) {
		return true
	}
	s.render(w, r, se, http.StatusBadRequest, "erreur", page{Section: "certificats", Title: "Let's Encrypt account",
		Problem: &problem{"Unknown environment: production or trial.", ""}})
	return false
}

// letsEncryptAccount: GET …/letsencrypt/compte?environnement=… An account not registered yet comes
// with the terms of the moment, which the agent reads in the directory: only this page asks it.
func (s *Server) letsEncryptAccount(w http.ResponseWriter, r *http.Request, se *session) {
	sv, ok := s.letsEncryptServer(w, r, se)
	if !ok {
		return
	}
	env := acmeadmin.WordOf(r.URL.Query().Get("environnement"))
	if !s.accountEnv(w, r, se, env) {
		return
	}
	v := acmeAccountView{Server: sv.Name, Env: env, Back: s.letsEncryptURL(sv), Fresh: s.fresh(se)}
	s.renderAccount(w, r, se, sv, v, http.StatusOK)
}

// renderAccount reads the account and renders its page. A reading the agent refuses, or that
// fails, is journaled; one it gives is not.
func (s *Server) renderAccount(w http.ResponseWriter, r *http.Request, se *session, sv *admin.Server, v acmeAccountView, status int) {
	if !s.acme.Available() {
		v.Absent = true
		s.render(w, r, se, http.StatusOK, "certificat-letsencrypt-compte", page{Section: "certificats", Title: "Let's Encrypt account",
			Data: v})
		return
	}
	a, err := s.acme.Account(r.Context(), s.acmeCaller(se), v.Env)
	if err != nil {
		s.refusedReading(r, se, "certificate.state", serverTarget(sv), err)
		if s.acmeWhole(w, r, se, sv, err) {
			return
		}
		code, pb, _ := acmeProblem(lang(r), err, sv.Name)
		if v.Problem == nil {
			v.Problem, status = pb, code
		}
	} else {
		v.Account = &a
		if v.Terms == "" {
			v.Terms = a.TermsNow
		}
	}
	s.render(w, r, se, status, "certificat-letsencrypt-compte", page{Section: "certificats", Title: "Let's Encrypt account", Data: v})
}

// contactOK: no address, or one address without a name.
func contactOK(c string) bool {
	if c == "" {
		return true
	}
	a, err := mail.ParseAddress(c)
	return err == nil && a.Name == "" && a.Address == c && len(c) <= 254 && !strings.ContainsAny(c, " ,;<>?&")
}

// letsEncryptRegister: POST …/letsencrypt/compte, after the second confirmation.
func (s *Server) letsEncryptRegister(w http.ResponseWriter, r *http.Request, se *session) {
	sv, ok := s.letsEncryptServer(w, r, se)
	if !ok {
		return
	}
	env := acmeadmin.WordOf(r.PostFormValue("environnement"))
	if !s.accountEnv(w, r, se, env) {
		return
	}
	back := s.accountURL(sv, env)
	terms := acmeadmin.TermsURL(r.PostFormValue("conditions"))
	contact := strings.TrimSpace(r.PostFormValue("contact"))
	v := acmeAccountView{Server: sv.Name, Env: env, Back: s.letsEncryptURL(sv), Terms: terms, Contact: contact,
		Accepted: r.PostFormValue("accepte") != "", Fresh: s.fresh(se)}
	switch {
	case terms == "":
		v.Problem = &problem{lang(r).T("The terms are not an https address that the console recognises: read the account again."), ""}
	case r.PostFormValue("accepte") == "":
		v.Problem = &problem{lang(r).T("Tick the box: the agent only registers an account on terms that an administrator has accepted."), ""}
	case !contactOK(contact):
		v.Problem = &problem{lang(r).T("The contact is a single address, without a name: cert@example.com, for example. It is optional."), ""}
	}
	if v.Problem != nil {
		s.renderAccount(w, r, se, sv, v, http.StatusBadRequest)
		return
	}
	if !s.acme.Available() {
		s.renderAccount(w, r, se, sv, v, http.StatusOK)
		return
	}
	shown := contact
	if shown == "" {
		shown = lang(r).T("none")
	}
	summary := lang(r).Tf("Register a Let's Encrypt account (%s) for %s, on the terms %s, contact: %s.", envWord(lang(r), env), sv.Name, terms, shown)
	if !s.secondConfirmation(w, r, se, confirmable{Section: "certificats", Back: back,
		Fields: []string{"environnement", "conditions", "contact", "accepte"}, Wait: lang(r).T(waitAccount)}, summary) {
		return
	}
	stop, err := s.auditedRegister(w, r, se, sv, acmeadmin.Registration{Env: env, Terms: terms, Contact: contact})
	if stop {
		return
	}
	if err != nil {
		if s.acmeWhole(w, r, se, sv, err) {
			return
		}
		status, pb, _ := acmeProblem(lang(r), err, sv.Name)
		v.Problem = pb
		if acmeadmin.ReasonOf(err) == acmeadmin.ReasonTerms {
			// The terms of the moment, unchecked: the administrator reads them before accepting.
			var e *acmeadmin.Error
			if errors.As(err, &e) {
				v.Terms = e.Terms
			}
			v.Accepted = false
		}
		s.renderAccount(w, r, se, sv, v, status)
		return
	}
	s.done(w, r, se, lang(r).Tf("Let's Encrypt account (%s) registered for %s.", envWord(lang(r), env), sv.Name), back)
}

// auditedRegister registers the account with the agent, between the audit's intention and its
// result. stop tells that the audit could not be written: the answer is given, and nothing was
// asked of the agent.
func (s *Server) auditedRegister(w http.ResponseWriter, r *http.Request, se *session, sv *admin.Server, reg acmeadmin.Registration) (stop bool, err error) {
	act, err := s.begin(r, se, "certificate.acme.account", nil, serverTarget(sv),
		admin.Attrs{"environnement": {reg.Env}, "conditions": {reg.Terms}, "contact": {reg.Contact}})
	if err != nil {
		s.auditDown(w, r, se, "certificats", err)
		return true, nil
	}
	_, command, err := s.acme.Register(r.Context(), s.acmeCaller(se), reg)
	act.End(err, commandAfter(command, nil))
	return false, err
}

// commandAfter: what the audit keeps after an action of the agent, with the agent's id of the
// request, which its journal's lines carry.
func commandAfter(command string, more map[string]any) map[string]any {
	if command == "" && len(more) == 0 {
		return nil
	}
	out := map[string]any{}
	for k, v := range more {
		out[k] = v
	}
	if command != "" {
		out["commande"] = command
	}
	return out
}

// --- The controls ---

// acmeForm is the form of the controls.
type acmeForm struct {
	Env     string
	KeyBits int
	// Names: as typed, one a line.
	Names   string
	Problem *problem
	Status  int
	// NoAccount: the agent refused for want of an account in Env; the page links to it.
	NoAccount bool
}

// KeySizes: what the form offers.
func (acmeForm) KeySizes() []int { return acmeadmin.KeySizes }

// typedNames reads the names typed: separated by ends of lines, spaces or commas, in lower case,
// each once. It does not judge them: the agent's rule does.
func typedNames(l *i18n.Lang, text string) ([]string, *problem) {
	fields := strings.FieldsFunc(text, func(r rune) bool { return unicode.IsSpace(r) || r == ',' || r == ';' })
	var out []string
	for _, f := range fields {
		n := strings.ToLower(strings.TrimSuffix(f, "."))
		if n == "" {
			continue
		}
		if len(n) > maxName || strings.IndexFunc(n, func(r rune) bool { return r < 0x21 || r == 0x7f || r > 0x7e }) >= 0 {
			return nil, &problem{l.Tf("A name is at most %d characters, in letters without accents, digits, dots and hyphens: accented names are written in their xn-- form.", maxName), ""}
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	if len(out) > acmeadmin.MaxNames {
		return nil, &problem{l.Tf("At most %d names: that is what a certificate carries.", acmeadmin.MaxNames), ""}
	}
	return out, nil
}

// auditedControls runs the controls with the agent, between the audit's intention and its result.
// stop tells that the audit could not be written: the answer is given, and nothing was asked.
func (s *Server) auditedControls(w http.ResponseWriter, r *http.Request, se *session, sv *admin.Server, req acmeadmin.ControlsRequest) (sum acmeadmin.Summary, stop bool, err error) {
	act, err := s.begin(r, se, "certificate.acme.checks", nil, serverTarget(sv),
		admin.Attrs{"environnement": {req.Env}, "taille": {strconv.Itoa(req.KeyBits)}, "noms": req.Names})
	if err != nil {
		s.auditDown(w, r, se, "certificats", err)
		return sum, true, nil
	}
	sum, command, err := s.acme.Controls(r.Context(), s.acmeCaller(se), req)
	var after map[string]any
	if err == nil {
		after = map[string]any{"recapitulatif": sum.ID, "noms_proposes": proposedOf(sum)}
	}
	act.End(err, commandAfter(command, after))
	return sum, false, err
}

// addRouteCause adds to the problem of a missing challenge route what the proxy's mode says.
func (s *Server) addRouteCause(r *http.Request, sv *admin.Server, err error, pb *problem) {
	if pb != nil && acmeadmin.ReasonOf(err) == acmeadmin.ReasonRoute && proxyInHTTPS(sv) {
		pb.Message += " " + lang(r).T("Cause: the Zimbra proxy is in https mode, and nothing listens on port 80.")
	}
}

type acmeRecapView struct {
	Server, Back string
	Summary      acmeadmin.Summary
	// Chosen: the names checked for the order; all those proposed, at first.
	Chosen []string
	// Mode: the mode of the renewal as sent; automatic is checked when it is not "manuel".
	Mode string
	// Problem: what refused the order; NoAccount, the environment whose account it lacks.
	Problem   *problem
	NoAccount string
	// Fresh: the minutes left before the order asks for the password again; 0 when it will.
	Fresh int
}

// Proposed: the names the agent proposes.
func (v acmeRecapView) Proposed() int { return len(proposedOf(v.Summary)) }

// letsEncryptControls: POST …/letsencrypt/controles. The controls change nothing: no second
// confirmation, as their summary is what the order confirms. They ask the public DNS and serve
// probes: they are written to the audit.
func (s *Server) letsEncryptControls(w http.ResponseWriter, r *http.Request, se *session) {
	sv, ok := s.letsEncryptServer(w, r, se)
	if !ok {
		return
	}
	s.markRun(se, time.Time{})
	bits, _ := strconv.Atoi(r.PostFormValue("taille"))
	f := acmeForm{Env: acmeadmin.WordOf(r.PostFormValue("environnement")), KeyBits: bits, Names: r.PostFormValue("noms")}
	v := acmeView{Server: sv.Name, Form: f}
	names, pb := typedNames(lang(r), f.Names)
	req := acmeadmin.ControlsRequest{Env: f.Env, Names: names, KeyBits: bits}
	switch {
	case !acmeadmin.Env(f.Env):
		pb = &problem{lang(r).T("Unknown environment: production or test."), ""}
	case !slices.Contains(acmeadmin.KeySizes, bits):
		pb = &problem{lang(r).T("Key size: 2048, 3072 or 4096."), ""}
	case pb == nil:
		if err := req.Fits(); err != nil {
			pb = &problem{lang(r).T("Too many names, or too long, for a request to the agent."), err.Error()}
		}
	}
	if pb != nil {
		v.Form.Problem, v.Form.Status = pb, http.StatusBadRequest
		s.showLetsEncrypt(w, r, se, sv, v)
		return
	}
	if !s.acme.Available() {
		s.showLetsEncrypt(w, r, se, sv, v)
		return
	}
	s.markRun(se, s.now())
	sum, stop, err := s.auditedControls(w, r, se, sv, req)
	if stop {
		return
	}
	if err != nil {
		if s.acmeWhole(w, r, se, sv, err) {
			return
		}
		v.Form.Status, v.Form.Problem, _ = acmeProblem(lang(r), err, sv.Name)
		v.Form.NoAccount = acmeadmin.ReasonOf(err) == acmeadmin.ReasonNoAccount
		s.addRouteCause(r, sv, err, v.Form.Problem)
		s.showLetsEncrypt(w, r, se, sv, v)
		return
	}
	s.keepSummary(se, sum)
	s.renderRecap(w, r, se, acmeRecapView{Server: sv.Name, Back: s.letsEncryptURL(sv), Summary: sum, Chosen: proposedOf(sum)},
		http.StatusOK)
}
