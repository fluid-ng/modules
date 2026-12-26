// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The renewal of the agent's certificate (docs/admin/certificats.md, § 6.5): its card on the
// Let's Encrypt page, and the change of its mode. « Passer en automatique », « Passer à la main »,
// and « Laisser » in a drift all go by POST …/letsencrypt/mode. The console reads the record first,
// to refuse what the agent would refuse and to say what changes; the agent checks it all again.

import (
	"net/http"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/admin"
)

// Renewal: the record of the agent's certificate; nil without one, or without the state.
func (v acmeView) Renewal() *acmeadmin.Renewal {
	if v.State == nil {
		return nil
	}
	return v.State.Renewal
}

// RenewalAlert: its automatic renewal fails, within 7 days of its end; the top of the page says it.
func (v acmeView) RenewalAlert() bool {
	r := v.Renewal()
	return r != nil && r.Alert(v.Now)
}

// RenewalExpired: the agent's certificate has ended.
func (v acmeView) RenewalExpired() bool {
	r := v.Renewal()
	return r != nil && !v.Now.Before(r.NotAfter)
}

// DuePassed: the due date of its renewal has passed.
func (v acmeView) DuePassed() bool {
	r := v.Renewal()
	return r != nil && !v.Now.Before(r.Due)
}

// RenewalMessage: why the last renewal failed, while failures are counted: the message of the last
// operation when it is that renewal, otherwise the detail of the last line that ended one in error.
func (v acmeView) RenewalMessage() string {
	r := v.Renewal()
	if r == nil || r.Failures == 0 {
		return ""
	}
	if op := v.State.Operation; op != nil && acmeadmin.ActionOf(op.Action) == acmeadmin.ActionRenew && !op.Ended.IsZero() {
		if op.Result == "ok" {
			return ""
		}
		if op.Message != "" {
			return op.Message
		}
	}
	for _, e := range v.Events {
		if acmeadmin.ActionOf(e.Action) == acmeadmin.ActionRenew && acmeadmin.WordOf(e.Step) == "end" {
			if e.Result == "ok" {
				return ""
			}
			return e.Detail
		}
	}
	return ""
}

// dateHour: a date and an hour, in the server's time, as the page writes them.
func dateHour(t time.Time) string { return t.Local().Format("02/01/2006 15:04") }

// letsEncryptMode: POST …/letsencrypt/mode.
func (s *Server) letsEncryptMode(w http.ResponseWriter, r *http.Request, se *session) {
	sv, ok := s.letsEncryptServer(w, r, se)
	if !ok {
		return
	}
	lg := lang(r)
	v := acmeView{Server: sv.Name, Form: acmeForm{Env: acmeadmin.EnvProduction, KeyBits: 2048}}
	refuse := func(pb *problem, status int) {
		v.ModeProblem, v.Status = pb, status
		s.showLetsEncrypt(w, r, se, sv, v)
	}
	mode := acmeadmin.WordOf(r.PostFormValue("mode"))
	if mode != acmeadmin.ModeAuto && mode != acmeadmin.ModeManual {
		refuse(&problem{lg.T("The renewal is automatic or by hand."), ""}, http.StatusBadRequest)
		return
	}
	if !s.acme.Available() {
		s.showLetsEncrypt(w, r, se, sv, v)
		return
	}
	// The record, read again: the page shows it again with a refusal, and the confirmation says it.
	// A reading that fails is journaled by the page, which reads again; one refused as a whole, here.
	st, err := s.acme.State(r.Context(), s.acmeCaller(se))
	if err != nil {
		if _, _, whole := acmeProblem(lang(r), err, sv.Name); whole {
			s.refusedReading(r, se, "certificate.state", serverTarget(sv), err)
			s.acmeWhole(w, r, se, sv, err)
			return
		}
		status, pb, _ := acmeProblem(lang(r), err, sv.Name)
		refuse(pb, status)
		return
	}
	rec := st.Renewal
	switch {
	case rec == nil:
		refuse(&problem{lg.T("No certificate of the agent is registered: the mode is chosen at the order."), ""},
			http.StatusConflict)
		return
	case rec.Mode == mode:
		refuse(&problem{lg.Tf("The renewal of the agent's certificate is already %s.", acmeWordIn(lg, mode)), ""}, http.StatusConflict)
		return
	case mode == acmeadmin.ModeAuto && rec.Stopped():
		refuse(&problem{lg.T("This certificate is no longer renewed: port 443 serves another one, or it is withdrawn. Order again."), ""}, http.StatusConflict)
		return
	}
	// which: the agent's certificate, after "the certificate".
	which := lg.Tf("of the agent on %s, %s, which expires on %s", sv.Name, shortPrint(rec.Cert), dateHour(rec.NotAfter))
	if !s.now().Before(rec.NotAfter) {
		which = lg.Tf("of the agent on %s, %s, expired on %s", sv.Name, shortPrint(rec.Cert), dateHour(rec.NotAfter))
	}
	var text, done string
	if mode == acmeadmin.ModeAuto {
		text = lg.Tf("Switch the renewal of the certificate %s to automatic. The agent will renew it alone, from %s, with the names that the rule keeps that day, without the names unchecked; LDAP and mailboxd will restart in the window.", which, dateHour(rec.Due))
		done = lg.Tf("Automatic renewal, from %s.", dateHour(rec.Due))
		if !s.now().Before(rec.Due) {
			text += " " + lg.T("The due date has passed: the renewal starts within the minute.")
			done = lg.T("Automatic renewal: the due date has passed, it starts within the minute. The top of this page will follow it.")
		}
	} else {
		text = lg.Tf("Switch the renewal of the certificate %s to by hand. The agent will no longer renew it: an administrator will, through the checks then “Renew”, from %s.", which, dateHour(rec.Due))
		if rec.Drift != nil {
			text = lg.Tf("Leave the certificate %s: port 443 serves another one, %s, and the automatic renewal is suspended. The agent's certificate goes to by hand: the agent will no longer renew it.", which, shortPrint(rec.Drift.Cert))
		}
		done = lg.T("Renewal by hand.")
	}
	if !s.secondConfirmation(w, r, se, confirmable{Section: "certificats", Back: s.letsEncryptURL(sv),
		Fields: []string{"mode"}}, text) {
		return
	}
	act, err := s.begin(r, se, acmeadmin.ActionMode, nil, serverTarget(sv),
		admin.Attrs{"mode": {rec.Mode}, "empreinte": {rec.Cert}})
	if err != nil {
		s.auditDown(w, r, se, "certificats", err)
		return
	}
	_, command, err := s.acme.SetMode(r.Context(), s.acmeCaller(se), mode)
	var after map[string]any
	if err == nil {
		after = map[string]any{"mode": mode}
	}
	act.End(err, commandAfter(command, after))
	if err != nil {
		if s.acmeWhole(w, r, se, sv, err) {
			return
		}
		status, pb, _ := acmeProblem(lang(r), err, sv.Name)
		refuse(pb, status)
		return
	}
	s.done(w, r, se, done, s.letsEncryptURL(sv))
}
