// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Renewing an application's access: the same path as connecting one (connectees_creer.go), the
// password then a fresh code of the second factor. The gateway moves the end of the grant to that
// many days from now, and nothing else: what the application may do and see stays, its token too,
// so that the application has nothing to redo. The new end replaces the old one, even when it comes
// sooner.
//
// Renewing is offered for a live grant only, under the same conditions as connecting one: the door
// open for the account, the second factor active with its application passwords. A grant that can
// no longer serve is not renewed: the visit of the card removes it.

// RenewGrantView is the page that renews a grant: the new lifetime and the password, then the code.
type RenewGrantView struct {
	SettingsHeader
	ID, Name, Expires string // the grant, and its end so far
	Days              string // the new lifetime, in days from today
	Code              bool   // the password was right: the code remains
	Max               int    // the longest lifetime, in days: the domain's ceiling, or grantMaxDays
	AsksCode          bool   // a code will be asked after the password: none for an access of an account without a second factor
}

// What a renewal that does not happen says.
var (
	renewGone           = i18n.Mark("This application no longer has access to your mailbox: there is nothing to renew.")
	renewNotLive        = i18n.Mark("This access can no longer be used, and cannot be renewed. For the application to read your mailbox again, connect it again.")
	renewDoorClosed     = i18n.Mark("Your administrator has closed this access for your account: it cannot be renewed.")
	renewBusy           = i18n.Mark("Another request is under way for your account. Try again in a moment.")
	renewNoSecondFactor = i18n.Mark("To renew this access, turn on two-factor authentication first: this gateway does not renew, without it, an access made with an application password.")
	renewOverCeiling    = i18n.Mark("This lifetime exceeds the longest your administrator allows for your domain. Choose a shorter one.")
	renewFailed         = i18n.Mark("The renewal could not be done. The end date of the access is the one the list of connected applications shows; try again later.")
	renewLost           = i18n.Mark("The renewal may have gone through: its answer did not arrive. The end date of the access is the one the list of connected applications shows; try again if needed.")
)

// renewAgain are the refusals of the gateway after which the form is shown again, with what to do.
var renewAgain = map[string]string{
	refusedBusy:               renewBusy,
	refusedProvisionalExpired: connectExpired,
	refusedPasswordExpired:    connectPasswordToChange,
	refusedCodeNeeded:         connectNoCode,
	refusedTwoFactorSetup:     connectNoSecondFactor,
	refusedOverCeiling:        renewOverCeiling,
}

// renewEnded are the refusals after which there is nothing to renew: the page of the settings says
// why.
var renewEnded = map[string]string{
	refusedGrantNotFound:  renewGone,
	refusedNotLive:        renewNotLive,
	refusedNoSecondFactor: renewNoSecondFactor,
	refusedDoorClosed:     renewDoorClosed,
}

// renewTarget is the grant to renew: the account may connect applications, and the gateway lists
// the grant, live, among the account's. Otherwise it answered why, and forgot the provisional token
// the browser may hold.
func (s *Server) renewTarget(w http.ResponseWriter, r *http.Request, id string) (g gatewayGrant, max int, ok bool) {
	grants, ok := s.mayConnect(w, r)
	if !ok {
		return gatewayGrant{}, 0, false
	}
	i := slices.IndexFunc(grants.Grants, func(g gatewayGrant) bool { return g.ID == id })
	switch {
	case i < 0:
		s.endSecond(w, r, renewGone)
		return gatewayGrant{}, 0, false
	case grants.Grants[i].State != grantLive:
		s.endSecond(w, r, renewNotLive)
		return gatewayGrant{}, 0, false
	}
	return grants.Grants[i], grants.MaxDays, true
}

// renewPage shows the form, or the page of the code.
func (s *Server) renewPage(w http.ResponseWriter, r *http.Request, g gatewayGrant, days string, code bool, problem string, status, max int) {
	v := RenewGrantView{ID: g.ID, Name: g.Name, Expires: g.Expires.In(s.store.Timezone(r.Context())).Format(lang(r).T("2006-01-02|date layout")),
		Days: days, Code: code, Max: ceilingOr(max), AsksCode: !(g.Credential == credentialMCP && s.noSecondFactor(w, r))}
	v.SettingsHeader = s.settingsHeader(w, r, "securite")
	v.Error = lang(r).Say(problem)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	s.render(w, r, "connectees-renouveler", v)
}

// renewNew is the form.
func (s *Server) renewNew(w http.ResponseWriter, r *http.Request) {
	g, max, ok := s.renewTarget(w, r, r.URL.Query().Get("id"))
	if !ok {
		return
	}
	s.renewPage(w, r, g, strconv.Itoa(min(grantDays, ceilingOr(max))), false, "", http.StatusOK, max)
}

// renewPassword takes the new lifetime and the password: the first step of a login, as for a
// creation.
func (s *Server) renewPassword(w http.ResponseWriter, r *http.Request) {
	if !s.securityForm(w, r) {
		return
	}
	g, max, ok := s.renewTarget(w, r, r.PostFormValue("id"))
	if !ok {
		return
	}
	days := strings.TrimSpace(r.PostFormValue("jours"))
	if _, problem := readDays(lang(r), days); problem != "" {
		s.renewPage(w, r, g, days, false, problem, http.StatusUnprocessableEntity, max)
		return
	}
	again := func(problem string, status int) { s.renewPage(w, r, g, days, false, problem, status, max) }
	if g.Credential == credentialMCP && s.noSecondFactor(w, r) {
		// No second factor, no code to wait for: the gateway makes the login with the password typed now.
		step, ok := s.directStep(w, r, again)
		if !ok {
			return
		}
		n, _ := readDays(lang(r), days)
		s.renewWith(w, r, g, days, max, gatewayRenewRequest{Password: r.PostFormValue("motdepasse"), ID: g.ID, Days: n}, step)
		return
	}
	if s.firstStep(w, r, again) {
		s.renewPage(w, r, g, days, true, "", http.StatusOK, max)
	}
}

// renewCode takes the code, and hands it to the gateway with the provisional token: the gateway
// makes the second step and moves the end of the grant.
func (s *Server) renewCode(w http.ResponseWriter, r *http.Request) {
	if !s.securityForm(w, r) {
		return
	}
	g, max, ok := s.renewTarget(w, r, r.PostFormValue("id"))
	if !ok {
		return
	}
	days := strings.TrimSpace(r.PostFormValue("jours"))
	n, problem := readDays(lang(r), days)
	if problem != "" {
		s.dropGrantSecond(w, r)
		s.renewPage(w, r, g, days, false, problem, http.StatusUnprocessableEntity, max)
		return
	}
	step, ok := s.takeCode(w, r, func(code bool, problem string, status int) { s.renewPage(w, r, g, days, code, problem, status, max) })
	if !ok {
		return
	}
	s.renewWith(w, r, g, days, max, gatewayRenewRequest{Early: step.early, Code: step.code, ID: g.ID, Days: n}, step)
}

// renewWith asks the gateway to move the end of the grant, with the step the request took (the
// provisional token and the code, or the password alone), and answers.
func (s *Server) renewWith(w http.ResponseWriter, r *http.Request, g gatewayGrant, days string, max int, q gatewayRenewRequest, step codeStep) {
	renewed, err := s.gatewayRenew(r, q)
	refused := refusalCode(err)
	switch {
	case err == nil && (renewed.ID != g.ID || renewed.Expires.IsZero()):
		s.log.Warn("connected applications: renewal without a usable answer", "grant", g.ID)
		s.endSecond(w, r, renewLost)
		return
	case err == nil:
	case errors.Is(err, mail.ErrSession):
		// The gateway refuses the session before it sends the code. The sign-in that follows ends
		// the session, the provisional token with it.
		s.logins.Release(step.addr, step.limited)
		s.failure(w, r, err)
		return
	case refused == refusedCode:
		// The attempt stays counted: Zimbra judged the code. The provisional token still serves.
		s.log.Info("connected applications: code refused", "ip", step.addr.String())
		s.renewPage(w, r, g, days, true, wrongCode, http.StatusUnauthorized, max)
		return
	case refused == refusedPasswordRefused:
		s.log.Info("connected applications: password refused", "ip", step.addr.String())
		s.renewPage(w, r, g, days, false, wrongPassword, http.StatusUnauthorized, max)
		return
	case renewAgain[refused] != "":
		s.logins.Release(step.addr, step.limited)
		s.dropGrantSecond(w, r)
		s.renewPage(w, r, g, days, false, renewAgain[refused], http.StatusUnprocessableEntity, max)
		return
	case renewEnded[refused] != "":
		s.logins.Release(step.addr, step.limited)
		s.endSecond(w, r, renewEnded[refused])
		return
	case refused != "":
		s.log.Warn("connected applications: renewal refused", "grant", g.ID, "err", err)
		s.endSecond(w, r, renewFailed)
		return
	default:
		s.log.Warn("connected applications: renewal without a usable answer", "grant", g.ID, "err", err)
		s.endSecond(w, r, renewLost)
		return
	}
	s.logins.Succeeded(step.addr, step.limited)
	s.dropGrantSecond(w, r)
	s.log.Info("connected applications: grant renewed", "grant", g.ID)
	http.Redirect(w, r, s.prefix+"/reglages/securite?ok=application-renouvelee", http.StatusSeeOther)
}
