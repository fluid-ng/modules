// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// « Retirer » (docs/admin/certificats.md, § 6.7): a page apart, reached from the Let's Encrypt page,
// that shows what each choice would put in service: a previous set the gestures keep, or a
// self-signed certificate of the names deployed. Each reading runs the gesture etat under the lock
// of the actions, so the Let's Encrypt page does not read it at each view. The withdrawal reads it
// again, refuses what the console can refuse before asking anything, then the second confirmation,
// the audit, and the agent, whose etat decides after its 202.

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// noPrevious: what the page says when the gestures keep no previous set (§ 4.4).
var noPrevious = i18n.Mark("No previous one is kept. If the earlier certificate was a self-signed one, going back to it means setting a new self-signed one with the same names: choice 2.")

// acmeWithdrawView: the page of the withdrawal.
type acmeWithdrawView struct {
	Server, Back string
	// Absent: the agent's socket is not there.
	Absent bool
	// Certs: what the agent's etat read; ReadError, why there is nothing to show.
	Certs     *acmeadmin.Certificates
	ReadError *problem
	Now       time.Time
	// The self-signed certificate as it was asked.
	Days, KeyBits int
	// Problem: what refused a withdrawal; Choice, the card it stays in (acmeadmin.ToPrevious or
	// acmeadmin.ToSelf), and Fingerprint, the previous set it was for.
	Problem     *problem
	Choice      string
	Fingerprint string
}

// acmePrevious: a previous set, and why it cannot be put back; Why is empty when it can.
type acmePrevious struct {
	acmeadmin.Cert
	Why string
}

// Previous: the previous sets the agent listed, each with why revenir would refuse it.
func (v acmeWithdrawView) Previous() []acmePrevious {
	if v.Certs == nil {
		return nil
	}
	out := make([]acmePrevious, 0, len(v.Certs.Previous))
	for _, p := range v.Certs.Previous {
		ap := acmePrevious{Cert: p}
		if !acmeadmin.Revertible(p, v.Now) {
			ap.Why = i18n.Mark("It ends in less than 7 days: the agent would refuse to put it back.")
		}
		out = append(out, ap)
	}
	return out
}

// NoPrevious is the key of the sentence of § 4.4, when the gestures keep no previous set: the template
// translates it.
func (acmeWithdrawView) NoPrevious() string { return noPrevious }

// KeySizes, SelfDays and SelfKeyBits: what the form of the self-signed certificate shows.
func (acmeWithdrawView) KeySizes() []int { return acmeadmin.KeySizes }
func (v acmeWithdrawView) SelfDays() int {
	if v.Days == 0 {
		return acmeadmin.SelfDays
	}
	return v.Days
}
func (v acmeWithdrawView) SelfKeyBits() int {
	if v.KeyBits == 0 {
		return 2048
	}
	return v.KeyBits
}

func (s *Server) letsEncryptWithdrawURL(sv *admin.Server) string {
	return s.prefix + "/certificats/" + url.PathEscape(sv.Name) + "/letsencrypt/retirer"
}

// renderWithdraw shows the page with the status given, or that of its reading.
func (s *Server) renderWithdraw(w http.ResponseWriter, r *http.Request, se *session, v acmeWithdrawView, status int) {
	if status == 0 {
		status = http.StatusOK
	}
	s.render(w, r, se, status, "certificat-letsencrypt-retirer", page{Section: "certificats", Title: "Withdraw", Data: v})
}

// readWithdraw reads what a withdrawal would put. A reading the agent refuses, or that fails, is
// journaled, as for the Let's Encrypt page; one it gives is not. It returns false when the request
// is over: the session gone, or a right missing.
func (s *Server) readWithdraw(w http.ResponseWriter, r *http.Request, se *session, sv *admin.Server, v *acmeWithdrawView) (int, bool) {
	cs, err := s.acme.Certificates(r.Context(), s.acmeCaller(se))
	if err != nil {
		s.refusedReading(r, se, "certificate.state", serverTarget(sv), err)
		if s.acmeWhole(w, r, se, sv, err) {
			return 0, false
		}
		status, pb, _ := acmeProblem(lang(r), err, sv.Name)
		v.ReadError = pb
		return status, true
	}
	v.Certs = &cs
	return http.StatusOK, true
}

// letsEncryptWithdrawPage: GET …/letsencrypt/retirer.
func (s *Server) letsEncryptWithdrawPage(w http.ResponseWriter, r *http.Request, se *session) {
	sv, ok := s.letsEncryptServer(w, r, se)
	if !ok {
		return
	}
	v := acmeWithdrawView{Server: sv.Name, Back: s.letsEncryptURL(sv), Now: s.now()}
	if !s.acme.Available() {
		v.Absent = true
		s.renderWithdraw(w, r, se, v, http.StatusOK)
		return
	}
	status, ok := s.readWithdraw(w, r, se, sv, &v)
	if !ok {
		return
	}
	s.renderWithdraw(w, r, se, v, status)
}

// letsEncryptWithdraw: POST …/letsencrypt/retirer.
func (s *Server) letsEncryptWithdraw(w http.ResponseWriter, r *http.Request, se *session) {
	sv, ok := s.letsEncryptServer(w, r, se)
	if !ok {
		return
	}
	v := acmeWithdrawView{Server: sv.Name, Back: s.letsEncryptURL(sv), Now: s.now(), Choice: acmeadmin.WordOf(r.PostFormValue("vers"))}
	refuse := func(pb *problem, status int) {
		v.Problem = pb
		s.renderWithdraw(w, r, se, v, status)
	}
	if !s.acme.Available() {
		v.Absent = true
		s.renderWithdraw(w, r, se, v, http.StatusOK)
		return
	}
	// The console reads again what the withdrawal would put: the page shows it again with a refusal,
	// and the confirmation says it.
	status, ok := s.readWithdraw(w, r, se, sv, &v)
	if !ok {
		return
	}
	if v.Certs == nil {
		s.renderWithdraw(w, r, se, v, status)
		return
	}
	cs := *v.Certs
	lg := lang(r)
	deployed := lg.T("the deployed certificate")
	if d := cs.Deployed; d != nil {
		deployed += ", " + shortPrint(d.Fingerprint) + ","
	}
	var (
		req    acmeadmin.PutRequest
		before admin.Attrs
		fields []string
		text   string
	)
	if v.Choice == acmeadmin.ToPrevious {
		fp := r.PostFormValue("empreinte")
		v.Fingerprint = fp
		var prev *acmeadmin.Cert
		for i := range cs.Previous {
			if cs.Previous[i].Fingerprint == fp {
				prev = &cs.Previous[i]
			}
		}
		if prev == nil {
			refuse(&problem{lg.T("This previous one is not among those the agent keeps: the page shows those it keeps."), ""},
				http.StatusConflict)
			return
		}
		if !acmeadmin.Revertible(*prev, v.Now) {
			refuse(&problem{lg.T("This previous one ends in less than 7 days: the agent would refuse to put it back."), ""}, http.StatusConflict)
			return
		}
		req = acmeadmin.PutRequest{To: acmeadmin.ToPrevious, Fingerprint: fp}
		fields = []string{"vers", "empreinte"}
		before = admin.Attrs{"vers": {acmeadmin.ToPrevious}, "empreinte": {fp}}
		text = lg.Tf("Put back in service on %s the previous %s, issued by %s, until %s, names (%d): %s. It replaces %s kept as the previous one. The proxy and the MTA take it at once; LDAP and mailboxd at their restart, in the window. The withdrawn certificate is not revoked.",
			sv.Name, shortPrint(prev.Fingerprint), prev.Issuer, prev.NotAfter.Local().Format("02/01/2006 15:04"),
			len(prev.Names), strings.Join(prev.Names, ", "), deployed)
	} else if v.Choice == acmeadmin.ToSelf {
		days, bits, pb := selfSize(lang(r), r.PostFormValue("jours"), r.PostFormValue("taille"))
		v.Days, v.KeyBits = days, bits
		if pb != nil {
			refuse(pb, http.StatusBadRequest)
			return
		}
		if cs.Self.Message != "" {
			refuse(&problem{lg.T("The names of the deployed certificate do not suit a self-signed one: nothing is done."), cs.Self.Message},
				http.StatusConflict)
			return
		}
		req = acmeadmin.PutRequest{To: acmeadmin.ToSelf, Days: days, KeyBits: bits}
		fields = []string{"vers", "jours", "taille"}
		before = admin.Attrs{"vers": {acmeadmin.ToSelf}, "jours": {strconv.Itoa(days)}, "taille": {strconv.Itoa(bits)}}
		text = lg.Tf("Set on %s a new self-signed certificate, signed by Zimbra's authority, with the names of the deployed certificate (%d): %s; for %d days, RSA key of %d bits. It replaces %s kept as the previous one. The proxy and the MTA take it at once; LDAP and mailboxd at their restart, in the window. Browsers do not recognise it: they warn whoever opens the webmail. The withdrawn certificate is not revoked.", sv.Name, len(cs.Self.Names), strings.Join(cs.Self.Names, ", "), days, bits, deployed)
	} else {
		refuse(&problem{lg.T("Choose the previous one or the self-signed one."), ""}, http.StatusBadRequest)
		return
	}
	if !s.secondConfirmation(w, r, se, confirmable{Section: "certificats", Back: s.letsEncryptWithdrawURL(sv), Fields: fields, Wait: lang(r).T(waitWithdraw)},
		text) {
		return
	}
	act, err := s.begin(r, se, acmeadmin.ActionWithdraw, nil, serverTarget(sv), before)
	if err != nil {
		s.auditDown(w, r, se, "certificats", err)
		return
	}
	_, command, err := s.acme.Put(r.Context(), s.acmeCaller(se), acmeadmin.ActionWithdraw, req)
	act.End(err, commandAfter(command, nil))
	s.dropCertReadings(sv.ID)
	if err != nil {
		if s.acmeWhole(w, r, se, sv, err) {
			return
		}
		status, pb := withdrawProblem(lang(r), err, sv.Name)
		refuse(pb, status)
		return
	}
	s.done(w, r, se, putDone[acmeadmin.ActionWithdraw], s.letsEncryptURL(sv))
}

// withdrawProblem says a refusal of the withdrawal in its words: the names and the previous set
// are those of the withdrawal, not of an order.
func withdrawProblem(l *i18n.Lang, err error, server string) (int, *problem) {
	status, pb, _ := acmeProblem(l, err, server)
	msg := acmeadmin.MessageOf(err)
	switch acmeadmin.ReasonOf(err) {
	case acmeadmin.ReasonNames:
		pb = &problem{l.T("The names of the deployed certificate do not suit a self-signed one: nothing is done."), msg}
	case acmeadmin.ReasonPrevious:
		status, pb = http.StatusConflict, &problem{l.T("This previous one is not among those the agent keeps: nothing is done."), msg}
	}
	return status, pb
}
