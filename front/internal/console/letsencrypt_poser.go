// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The other actions of the Let's Encrypt page (docs/admin/certificats.md, § 6.8 to § 6.10): the
// window of the restarts, « Maintenant », « Recharger » and a self-signed certificate. Each refuses
// what the console can refuse before asking anything, then the second confirmation, the audit, and
// the agent. A refusal stays in the card of its action.

import (
	"cmp"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// acmeWindowForm: the window as it was sent, with what refused it.
type acmeWindowForm struct {
	// Sent: Hour and Hours are what was sent; otherwise the form shows the agent's window.
	Sent        bool
	Hour, Hours int
	Problem     *problem
}

// acmeSelfForm: the self-signed certificate as it was asked, with what refused it.
type acmeSelfForm struct {
	// Names: as typed, one a line.
	Names   string
	Days    int
	KeyBits int
	Problem *problem
}

// WindowShown: the window the form shows: as sent, or the agent's, or the default.
func (v acmeView) WindowShown() acmeadmin.Window {
	switch {
	case v.WindowForm.Sent:
		return acmeadmin.Window{Hour: v.WindowForm.Hour, Hours: v.WindowForm.Hours}
	case v.State != nil:
		return v.State.Window
	}
	return acmeadmin.Window{Hour: 3, Hours: 1}
}

// StartHours and Durations: what the form of the window offers.
func (acmeView) StartHours() []int {
	out := make([]int, 24)
	for i := range out {
		out[i] = i
	}
	return out
}

func (acmeView) Durations() []int {
	out := make([]int, acmeadmin.MaxWindowHours)
	for i := range out {
		out[i] = i + 1
	}
	return out
}

// SelfDays and SelfKeyBits: the life and the key size the form shows.
func (v acmeView) SelfDays() int    { return cmp.Or(v.SelfForm.Days, acmeadmin.SelfDays) }
func (v acmeView) SelfKeyBits() int { return cmp.Or(v.SelfForm.KeyBits, 2048) }

// Restarting: the operation under way restarts LDAP and mailboxd. The page does not follow it:
// while mailboxd restarts, neither Zimbra nor the agent answer the page, and a follow-up would end
// on an error without saying how the restart ended.
func (v acmeView) Restarting() bool {
	return v.Running() && acmeadmin.ActionOf(v.State.Operation.Action) == acmeadmin.ActionRestart
}

// Following: the page reads itself again every 2 s, until the operation ends.
func (v acmeView) Following() bool { return v.Running() && !v.Restarting() }

// windowWordsIn says a window of the restarts, in the server's time, in the language l.
func windowWordsIn(l *i18n.Lang, w acmeadmin.Window) string {
	return l.Tf("every day from %02d:00 to %02d:00, server time", w.Hour, (w.Hour+w.Hours)%24)
}

// putDone: the message once the agent took the action.
var putDone = map[string]string{
	acmeadmin.ActionRestart:  i18n.Mark("Restart of LDAP and mailboxd started. The console does not answer for about a minute: reload this page afterwards, which will tell the end."),
	acmeadmin.ActionReload:   i18n.Mark("Reload of the proxy and the MTA started. The top of this page says where it stands."),
	acmeadmin.ActionSelf:     i18n.Mark("Self-signed certificate started. The top of this page says where it stands."),
	acmeadmin.ActionWithdraw: i18n.Mark("Withdrawal started. The agent first reads what is in service, and decides: the top of this page says where it stands, or why it refused."),
}

// letsEncryptWindow: POST …/letsencrypt/fenetre.
func (s *Server) letsEncryptWindow(w http.ResponseWriter, r *http.Request, se *session) {
	sv, ok := s.letsEncryptServer(w, r, se)
	if !ok {
		return
	}
	lg := lang(r)
	v := acmeView{Server: sv.Name, Form: acmeForm{Env: acmeadmin.EnvProduction, KeyBits: 2048}}
	hour, errHour := strconv.Atoi(r.PostFormValue("heure"))
	hours, errHours := strconv.Atoi(r.PostFormValue("duree"))
	win := acmeadmin.Window{Hour: hour, Hours: hours}
	var pb *problem
	if errHour != nil || errHours != nil {
		pb = &problem{lg.T("The start and the length of the window are numbers of hours."), ""}
	} else if err := win.Check(); err != nil {
		v.WindowForm.Sent, v.WindowForm.Hour, v.WindowForm.Hours = true, hour, hours
		pb = &problem{lg.Tf("The window starts from 0 to 23 h and lasts from 1 to %d h.", acmeadmin.MaxWindowHours), ""}
	}
	if pb != nil {
		v.WindowForm.Problem, v.Status = pb, http.StatusBadRequest
		s.showLetsEncrypt(w, r, se, sv, v)
		return
	}
	v.WindowForm.Sent, v.WindowForm.Hour, v.WindowForm.Hours = true, hour, hours
	if !s.acme.Available() {
		s.showLetsEncrypt(w, r, se, sv, v)
		return
	}
	text := lg.Tf("Change the window of the restarts of LDAP and mailboxd on %s: %s. They restart together there, and the service is cut for about a minute. A restart that is waiting will be done in the next one.", sv.Name, windowWordsIn(lg, win))
	if !s.secondConfirmation(w, r, se, confirmable{Section: "certificats", Back: s.letsEncryptURL(sv),
		Fields: []string{"heure", "duree"}}, text) {
		return
	}
	act, err := s.begin(r, se, acmeadmin.ActionWindow, nil, serverTarget(sv),
		admin.Attrs{"heure": {strconv.Itoa(hour)}, "duree": {strconv.Itoa(hours)}})
	if err != nil {
		s.auditDown(w, r, se, "certificats", err)
		return
	}
	_, command, err := s.acme.SetWindow(r.Context(), s.acmeCaller(se), win)
	act.End(err, commandAfter(command, nil))
	if err != nil {
		if s.acmeWhole(w, r, se, sv, err) {
			return
		}
		status, pb, _ := acmeProblem(lang(r), err, sv.Name)
		v.WindowForm.Problem, v.Status = pb, status
		s.showLetsEncrypt(w, r, se, sv, v)
		return
	}
	s.done(w, r, se, lg.Tf("Restart window: %s.", windowWordsIn(lg, win)), s.letsEncryptURL(sv))
}

// letsEncryptPut: POST …/letsencrypt/redemarrer, …/recharger and …/autosigne, the actions the
// agent runs in the background.
func (s *Server) letsEncryptPut(action string) func(http.ResponseWriter, *http.Request, *session) {
	return func(w http.ResponseWriter, r *http.Request, se *session) {
		sv, ok := s.letsEncryptServer(w, r, se)
		if !ok {
			return
		}
		v := acmeView{Server: sv.Name, Form: acmeForm{Env: acmeadmin.EnvProduction, KeyBits: 2048}}
		// card puts a refusal in the card of the action.
		card := func(pb *problem, status int) {
			switch action {
			case acmeadmin.ActionRestart:
				v.RestartProblem = pb
			case acmeadmin.ActionReload:
				v.ReloadProblem = pb
			default:
				v.SelfForm.Problem = pb
			}
			v.Status = status
		}
		var (
			req    acmeadmin.PutRequest
			before admin.Attrs
			fields []string
			text   string
		)
		switch action {
		case acmeadmin.ActionRestart:
			text = lang(r).Tf("Restart LDAP, then mailboxd, on %s now, outside the window. The service is cut for about a minute: the webmail, the mail clients that go through mailboxd, and this console. They then serve the deployed certificate.", sv.Name)
		case acmeadmin.ActionReload:
			text = lang(r).Tf("Reload the proxy and the MTA on %s: zmproxyctl reload, then postfix reload, by the agent, without a cut. They then serve the deployed certificate. LDAP and mailboxd, if they still serve another certificate, wait for the window.", sv.Name)
		default:
			typed := strings.Join(r.PostForm["noms"], "\n")
			v.SelfForm.Names = typed
			names, pb := typedNames(lang(r), typed)
			days, bits, sizePb := selfSize(lang(r), r.PostFormValue("jours"), r.PostFormValue("taille"))
			v.SelfForm.Days, v.SelfForm.KeyBits = days, bits
			if pb == nil {
				pb = sizePb
			}
			names = selfNames(sv.Name, names)
			req = acmeadmin.PutRequest{Names: names, Days: days, KeyBits: bits}
			if pb == nil && len(names) > acmeadmin.MaxNames {
				pb = &problem{lang(r).Tf("At most %d names, the server's included: that is what a certificate carries.", acmeadmin.MaxNames), ""}
			}
			if pb == nil {
				if err := req.Fits(); err != nil {
					pb = &problem{lang(r).T("Too many names for a request to the agent: remove some."), err.Error()}
				}
			}
			if pb != nil {
				card(pb, http.StatusBadRequest)
				s.showLetsEncrypt(w, r, se, sv, v)
				return
			}
			// The names go through the confirmation one a value, as they are read again.
			r.PostForm["noms"] = names
			fields = []string{"noms", "jours", "taille"}
			before = admin.Attrs{"noms": names, "jours": {strconv.Itoa(days)}, "taille": {strconv.Itoa(bits)}}
			text = lang(r).Tf("Set on %s a self-signed certificate, signed by Zimbra's authority, for %d days, RSA key of %d bits, names (%d): %s. It replaces the certificate in service; a commercial set in service is kept as the previous one. The proxy and the MTA take it at once; LDAP and mailboxd at their restart, in the window. Browsers do not recognise it: they warn whoever opens the webmail.",
				sv.Name, days, bits, len(names), strings.Join(names, ", "))
		}
		if !s.acme.Available() {
			s.showLetsEncrypt(w, r, se, sv, v)
			return
		}
		if !s.secondConfirmation(w, r, se, confirmable{Section: "certificats", Back: s.letsEncryptURL(sv), Fields: fields, Wait: lang(r).T(putWait[action])}, text) {
			return
		}
		act, err := s.begin(r, se, action, nil, serverTarget(sv), before)
		if err != nil {
			s.auditDown(w, r, se, "certificats", err)
			return
		}
		_, command, err := s.acme.Put(r.Context(), s.acmeCaller(se), action, req)
		act.End(err, commandAfter(command, nil))
		s.dropCertReadings(sv.ID)
		if err != nil {
			if s.acmeWhole(w, r, se, sv, err) {
				return
			}
			status, pb, _ := acmeProblem(lang(r), err, sv.Name)
			card(pb, status)
			s.showLetsEncrypt(w, r, se, sv, v)
			return
		}
		s.done(w, r, se, putDone[action], s.letsEncryptURL(sv))
	}
}

// selfSize reads the life and the key size of a self-signed certificate: empty is the default.
func selfSize(l *i18n.Lang, days, bits string) (int, int, *problem) {
	d, b := acmeadmin.SelfDays, 2048
	var err error
	if days = strings.TrimSpace(days); days != "" {
		if d, err = strconv.Atoi(days); err != nil || d < 1 || d > acmeadmin.MaxSelfDays {
			return 0, 0, &problem{l.Tf("The life of a self-signed certificate goes from 1 to %d days.", acmeadmin.MaxSelfDays), ""}
		}
	}
	if bits = strings.TrimSpace(bits); bits != "" {
		if b, err = strconv.Atoi(bits); err != nil || !slices.Contains(acmeadmin.KeySizes, b) {
			return d, 0, &problem{l.T("The key size is 2048, 3072 or 4096 bits."), ""}
		}
	}
	return d, b, nil
}

// selfNames: the server's name first, then the other names, as the agent will put them.
func selfNames(server string, others []string) []string {
	names := []string{strings.ToLower(server)}
	for _, n := range others {
		if n != names[0] {
			names = append(names, n)
		}
	}
	return names
}
