// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// « Obtain a certificate »: the path that leads an administrator of a fresh server from its
// self-signed certificate to a Let's Encrypt one, in one go. It is a path, not a new gesture: the
// account (when there is none), the controls and the order are the gestures of the Let's Encrypt
// page, each with its own audit lines, and the agent judges each one as it always does. What the
// path changes is that the second confirmation is asked once, at « Continue », and that the account
// and the controls then pass inside confirmWindow; the order, on the summary, asks again only if the
// administrator has taken longer than that.

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// acmeStartView is the first screen of the path.
type acmeStartView struct {
	Server, Back string
	Absent       bool
	ProxyHTTPS   bool
	// Form: what was sent, with what refused it.
	Form acmeForm
	// Contact: as typed; empty by default, Let's Encrypt asks for none.
	Contact string
	// Terms: the terms to accept when no account is registered yet for the environment; "" otherwise.
	Terms    string
	Accepted bool
	// Fresh: the minutes left before the password is asked again; 0 when it will be, at « Continue ».
	Fresh int
}

func (s *Server) startURL(sv *admin.Server) string { return s.letsEncryptURL(sv) + "/obtenir" }

func (s *Server) startView(se *session, sv *admin.Server) acmeStartView {
	return acmeStartView{Server: sv.Name, Back: s.letsEncryptURL(sv), ProxyHTTPS: proxyInHTTPS(sv), Fresh: s.fresh(se),
		Form: acmeForm{Env: acmeadmin.EnvProduction, KeyBits: 2048}}
}

func (s *Server) renderStart(w http.ResponseWriter, r *http.Request, se *session, v acmeStartView, status int) {
	s.render(w, r, se, status, "certificat-letsencrypt-obtenir", page{Section: "certificats", Title: "Obtain a certificate", Data: v})
}

// letsEncryptStartPage: GET …/letsencrypt/obtenir. The account of the production environment is read,
// to show its terms when there is none: the only reading the first screen asks of the agent.
func (s *Server) letsEncryptStartPage(w http.ResponseWriter, r *http.Request, se *session) {
	sv, ok := s.letsEncryptServer(w, r, se)
	if !ok {
		return
	}
	v := s.startView(se, sv)
	if !s.acme.Available() {
		v.Absent = true
		s.renderStart(w, r, se, v, http.StatusOK)
		return
	}
	status := http.StatusOK
	if !v.ProxyHTTPS {
		a, err := s.acme.Account(r.Context(), s.acmeCaller(se), v.Form.Env)
		if err != nil {
			s.refusedReading(r, se, "certificate.state", serverTarget(sv), err)
			if s.acmeWhole(w, r, se, sv, err) {
				return
			}
			v.Form.Status, v.Form.Problem, _ = acmeProblem(lang(r), err, sv.Name)
			status = v.Form.Status
		} else if !a.Registered {
			v.Terms = a.TermsNow
		}
	}
	s.renderStart(w, r, se, v, status)
}

// letsEncryptStart: POST …/letsencrypt/obtenir, « Continue ». What the console can refuse, it refuses
// before asking anything; then the second confirmation, once, with what is going to be done; then
// the account when there is none, the controls, and the summary, in the same request.
func (s *Server) letsEncryptStart(w http.ResponseWriter, r *http.Request, se *session) {
	sv, ok := s.letsEncryptServer(w, r, se)
	if !ok {
		return
	}
	lg := lang(r)
	s.markRun(se, time.Time{})
	bits, _ := strconv.Atoi(r.PostFormValue("taille"))
	contact := strings.TrimSpace(r.PostFormValue("contact"))
	v := s.startView(se, sv)
	v.Form = acmeForm{Env: acmeadmin.EnvProduction, KeyBits: bits, Names: r.PostFormValue("noms")}
	if env := acmeadmin.WordOf(r.PostFormValue("environnement")); env != "" {
		v.Form.Env = env
	}
	v.Contact, v.Accepted = contact, r.PostFormValue("accepte") != ""
	names, pb := typedNames(lg, v.Form.Names)
	req := acmeadmin.ControlsRequest{Env: v.Form.Env, Names: names, KeyBits: bits}
	switch {
	case v.ProxyHTTPS:
		pb = &problem{lg.T("The Zimbra proxy is in https mode: nothing listens on port 80, and Let's Encrypt cannot validate this server's names."), ""}
	case !acmeadmin.Env(v.Form.Env):
		pb = &problem{lg.T("Unknown environment: production or test."), ""}
	case !slices.Contains(acmeadmin.KeySizes, bits):
		pb = &problem{lg.T("Key size: 2048, 3072 or 4096."), ""}
	case pb == nil && !contactOK(contact):
		pb = &problem{lg.T("The contact is a single address, without a name: cert@example.com, for example. It is optional."), ""}
	case pb == nil:
		if err := req.Fits(); err != nil {
			pb = &problem{lg.T("Too many names, or too long, for a request to the agent."), err.Error()}
		}
	}
	if pb != nil {
		v.Form.Problem, v.Form.Status = pb, http.StatusBadRequest
		s.renderStart(w, r, se, v, http.StatusBadRequest)
		return
	}
	if !s.acme.Available() {
		v.Absent = true
		s.renderStart(w, r, se, v, http.StatusOK)
		return
	}

	// The account of the environment: when there is none, its terms, accepted on this screen.
	a, err := s.acme.Account(r.Context(), s.acmeCaller(se), v.Form.Env)
	if err != nil {
		s.refusedReading(r, se, "certificate.state", serverTarget(sv), err)
		if s.acmeWhole(w, r, se, sv, err) {
			return
		}
		v.Form.Status, v.Form.Problem, _ = acmeProblem(lg, err, sv.Name)
		s.renderStart(w, r, se, v, v.Form.Status)
		return
	}
	var terms string
	if !a.Registered {
		sent := acmeadmin.TermsURL(r.PostFormValue("conditions"))
		v.Terms = a.TermsNow
		status := http.StatusOK
		switch {
		case a.TermsNow == "":
			v.Terms, status = "", http.StatusConflict
			v.Form.Problem = &problem{lg.T("Let's Encrypt's directory gives no terms: the agent registers no account without them."), ""}
		case !v.Accepted && sent == "":
			// First time on the screen for this environment: the terms, to read.
		case sent != a.TermsNow:
			v.Accepted, status = false, http.StatusConflict
			v.Form.Problem = &problem{lg.T("Let's Encrypt's terms have changed since they were shown: read the current ones, then accept them."), ""}
		case !v.Accepted:
			status = http.StatusBadRequest
			v.Form.Problem = &problem{lg.T("Tick the box: the agent only registers an account on terms that an administrator has accepted."), ""}
		default:
			terms = sent
		}
		if terms == "" {
			v.Form.Status = status
			s.renderStart(w, r, se, v, status)
			return
		}
	}

	// The one confirmation of the path.
	shown := append([]string{sv.Name}, names...)
	summary := lg.Tf("Obtain a Let's Encrypt certificate (%s) for %s: the console checks the names, shows what it found, and asks you to confirm the order.", envWord(lg, v.Form.Env), strings.Join(shown, ", "))
	if terms != "" {
		summary += " " + lg.Tf("A Let's Encrypt account is registered first, on the terms %s, contact: %s.", terms, contactWord(lg, contact))
	}
	if !s.secondConfirmation(w, r, se, confirmable{Section: "certificats", Back: s.letsEncryptURL(sv),
		Fields: []string{"environnement", "taille", "noms", "contact", "conditions", "accepte"}, Wait: lg.T(waitChecks), Steps: s.letsEncryptURL(sv) + "/etapes"}, summary) {
		return
	}
	s.markRun(se, s.now())

	if terms != "" {
		stop, err := s.auditedRegister(w, r, se, sv, acmeadmin.Registration{Env: v.Form.Env, Terms: terms, Contact: contact})
		if stop {
			return
		}
		if err != nil {
			if s.acmeWhole(w, r, se, sv, err) {
				return
			}
			status, pb, _ := acmeProblem(lg, err, sv.Name)
			v.Form.Problem, v.Form.Status = pb, status
			if acmeadmin.ReasonOf(err) == acmeadmin.ReasonTerms {
				// The terms of the moment: to read before accepting them again.
				v.Accepted = false
				v.Terms = a.TermsNow
				var e *acmeadmin.Error
				if errors.As(err, &e) && e.Terms != "" {
					v.Terms = e.Terms
				}
			}
			s.renderStart(w, r, se, v, status)
			return
		}
	}

	sum, stop, err := s.auditedControls(w, r, se, sv, req)
	if stop {
		return
	}
	if err != nil {
		if s.acmeWhole(w, r, se, sv, err) {
			return
		}
		status, pb, _ := acmeProblem(lg, err, sv.Name)
		s.addRouteCause(r, sv, err, pb)
		v.Form.Problem, v.Form.Status = pb, status
		v.Terms = ""
		s.renderStart(w, r, se, v, status)
		return
	}
	s.keepSummary(se, sum)
	s.renderRecap(w, r, se, acmeRecapView{Server: sv.Name, Back: s.letsEncryptURL(sv), Summary: sum, Chosen: proposedOf(sum)},
		http.StatusOK)
}

// contactWord: the contact as the confirmation says it.
func contactWord(l *i18n.Lang, contact string) string {
	if contact == "" {
		return l.T("none")
	}
	return contact
}

// --- The certificate served is self-signed ---

// selfSignedTTL: how long the console keeps, for an administrator, what it read of the certificate served, for the notice
// of the home page, which does not read four zmcertmgr at each visit.
const selfSignedTTL = 5 * time.Minute

// selfSignedCert: the certificate is the one Zimbra makes for itself: its subject is its issuer, or its
// issuer is the authority of Zimbra's installation.
func selfSignedCert(c admin.Certificate) bool {
	norm := func(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), "") }
	if subj := norm(c.Subject); subj != "" && subj == norm(c.Issuer) {
		return true
	}
	return strings.Contains(strings.ToLower(c.Issuer), "zimbra collaboration server")
}

// selfSignedServed: what the server serves to browsers is self-signed. The proxy's certificate says
// it, when the server lists one; otherwise all those it lists.
func selfSignedServed(certs []admin.Certificate) bool {
	var served []admin.Certificate
	for _, c := range certs {
		if c.Service == "proxy" {
			served = append(served, c)
		}
	}
	if len(served) == 0 {
		served = certs
	}
	if len(served) == 0 {
		return false
	}
	for _, c := range served {
		if !selfSignedCert(c) {
			return false
		}
	}
	return true
}

// selfSignedRead: what the console last read, for an administrator, of the certificate its server serves.
type selfSignedRead struct {
	at     time.Time
	server string // the server's name when its certificate is self-signed; "" otherwise or unknown
}

// selfSignedNotice returns the name of the console's own server when it serves a self-signed
// certificate and the console has the agent that can replace it; "" when it does not, or when it
// could not be read. The reading is the administrator's own, and what it says is kept for
// selfSignedTTL: a right the administrator lacks only leaves the notice out. pending: the reading is
// longer than wait lets the page be; the page asks for the notice again.
func (s *Server) selfSignedNotice(wait context.Context, r *http.Request, se *session) (server string, pending bool) {
	if !s.acmeThere() {
		return "", false
	}
	s.mu.Lock()
	host, kept := s.host, se.selfSigned
	s.mu.Unlock()
	if host == "" {
		return "", false
	}
	now := s.now()
	if !kept.at.IsZero() && now.Sub(kept.at) < selfSignedTTL {
		return kept.server, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	name := ""
	if all, err := s.dir.Servers(ctx); err == nil {
		for _, sv := range all {
			if !serverNamed(sv, host) {
				continue
			}
			c := s.readCertificates(r, se, sv.ID)
			if !c.ready(wait) {
				return "", true
			}
			s.shown(se, sv.ID, c)
			if c.err == nil && selfSignedServed(c.certs) {
				name = sv.Name
			}
			break
		}
	}
	s.mu.Lock()
	se.selfSigned = selfSignedRead{at: now, server: name}
	s.mu.Unlock()
	return name, false
}

// selfSignedLink: the page of the Let's Encrypt agent of a server.
func (s *Server) selfSignedLink(name string) string {
	return s.prefix + "/certificats/" + url.PathEscape(name) + "/letsencrypt"
}

// --- The end of an order ---

// The top of the page, under its title, says what the agent is doing and how it ended: the
// operation under way, then the card of the end of an order, or of its failure.

// otherEndShown: how long the end of an action that is not an order stays at the top.
const otherEndShown = 10 * time.Minute

// operation is the last operation the agent's state gives, nil without one.
func (v acmeView) operation() *acmeadmin.Operation {
	if v.State == nil {
		return nil
	}
	return v.State.Operation
}

// endedOrder is the last operation when it is an order that ended, « Obtain » or « Renew ».
func (v acmeView) endedOrder() *acmeadmin.Operation {
	op := v.operation()
	if op == nil || op.Ended.IsZero() {
		return nil
	}
	if act := acmeadmin.ActionOf(op.Action); act != acmeadmin.ActionObtain && act != acmeadmin.ActionRenew {
		return nil
	}
	return op
}

// OrderDone: the card that says what serves the certificate now, and what will at the restart. It
// also shows when the certificate is in place but not reloaded everywhere (OrderUnserved), and
// then offers to redo the reload.
func (v acmeView) OrderDone() bool {
	op := v.endedOrder()
	return op != nil && (op.Result == "ok" || v.OrderUnserved())
}

// OrderUnserved: the order put the certificate in place and nothing was put back, but the reload
// did not finish (the agent stops at that step), or the check found a port still serving another
// one.
func (v acmeView) OrderUnserved() bool {
	op := v.endedOrder()
	return op != nil && op.Result != "ok" && op.Cert != "" && op.Rollback == nil &&
		(op.Reason == acmeadmin.ReasonCheck || acmeadmin.WordOf(op.Step) == "reload")
}

// OrderFailed: an order that ended otherwise.
func (v acmeView) OrderFailed() bool {
	op := v.endedOrder()
	return op != nil && op.Result != "ok" && !v.OrderUnserved()
}

// OtherEnded: another action that ended a moment ago.
func (v acmeView) OtherEnded() bool {
	op := v.operation()
	return op != nil && !op.Ended.IsZero() && v.endedOrder() == nil && v.Now.Sub(op.Ended) < otherEndShown
}

// RolledBackTo is what a failed deployment put back, or tried to: "previous" or "self-signed".
func (v acmeView) RolledBackTo() string {
	if op := v.operation(); op != nil && op.Rollback != nil {
		return acmeadmin.WordOf(op.Rollback.To)
	}
	return ""
}

// StepLines are the lines of the journal of the operation under way, the oldest first.
func (v acmeView) StepLines() []acmeadmin.Event {
	op := v.operation()
	if op == nil || op.Command == "" {
		return nil
	}
	var out []acmeadmin.Event
	for _, e := range slices.Backward(v.Events) {
		if e.Command == op.Command {
			out = append(out, e)
		}
	}
	return out
}

// PortsChecked: the check after the reload saw ports.
func (v acmeView) PortsChecked() bool { return len(v.ServedPorts())+len(v.UnservedPorts()) > 0 }

// Renewed: the order that ended was a renewal.
func (v acmeView) Renewed() bool {
	return v.State != nil && v.State.Operation != nil && acmeadmin.ActionOf(v.State.Operation.Action) == acmeadmin.ActionRenew
}

// ServedPorts: the ports the agent found serving the new certificate.
func (v acmeView) ServedPorts() []int { return v.portsWhere(true) }

// UnservedPorts: the ports the agent found serving another certificate, or none.
func (v acmeView) UnservedPorts() []acmeadmin.Checked {
	var out []acmeadmin.Checked
	if v.State != nil && v.State.Operation != nil {
		for _, p := range v.State.Operation.Ports {
			if !p.OK && !p.Skipped {
				out = append(out, p)
			}
		}
	}
	return out
}

func (v acmeView) portsWhere(ok bool) []int {
	var out []int
	if v.State != nil && v.State.Operation != nil {
		for _, p := range v.State.Operation.Ports {
			if p.OK == ok && !p.Skipped {
				out = append(out, p.Port)
			}
		}
	}
	return out
}
