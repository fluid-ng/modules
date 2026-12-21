// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"errors"
	"net/http"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// alertLine is one alert in progress: what is wrong, since when when the core says it.
type alertLine struct {
	What  string
	Since *string
}

// accountAlert is an alert of an account in progress, in words for the page.
type accountAlert struct {
	Account, Address, What string
	Events                 int
	FirstAt, LastAt, Until *string
	Prefixes               string
}

var alertKinds = map[string]string{
	"password_locked": i18n.Mark("The password is locked after wrong attempts."),
	"address_locked":  i18n.Mark("Sign-ins from the client addresses are locked."),
	"factor_blocked":  i18n.Mark("The second factor is blocked after wrong codes."),
}

// accountAlertsOf puts the alerts of /alerts in words: a kind the console does not know is shown as the core says it.
func accountAlertsOf(l *i18n.Lang, al AlertList) []accountAlert {
	var out []accountAlert
	for _, e := range al.Alerts {
		a := accountAlert{Account: e.Account, Address: e.Address, Events: e.Events, FirstAt: e.FirstAt, LastAt: e.LastAt, Until: e.Until,
			Prefixes: strings.Join(e.Prefixes, ", ")}
		if a.What = e.Kind; alertKinds[e.Kind] != "" {
			a.What = l.T(alertKinds[e.Kind])
		}
		out = append(out, a)
	}
	return out
}

// homeView is the home page: the state of the server as the core says it, and its units as systemd does. Each part
// fails on its own: the other is shown.
type homeView struct {
	Status        *Status
	Alerts        []alertLine // what the core's alerts say is wrong now: the core not serving, the servers that are down
	StatusError   string
	AccountAlerts []accountAlert // the locks and the blocked accounts in progress, as /alerts says them
	AlertsMore    bool
	AlertsPartial bool
	AlertsErr     string
	NoAlerts      bool // the core does not know /alerts (an older core): the section is left out
	Services      []ServiceLine
	ServiceErr    string

	// A delegate has no state of the server nor units to read (the service keeps them to the administrators of the server):
	// its home is its domains, as the service lists them.
	Delegate   bool
	Domains    []DomainLine
	DomainsErr string
}

func (s *Server) homePage(w http.ResponseWriter, r *http.Request, se *session) {
	l := lang(r)
	who := s.caller(r, se)
	v := homeView{}
	if isDelegate(r) {
		v.Delegate = true
		if list, err := s.admin.Domains(r.Context(), who, "", 0); err != nil {
			if isToken(err) {
				s.expired(w, r, se)
				return
			}
			v.DomainsErr = sentence(l, err)
		} else {
			v.Domains = list.Domains
		}
		if !s.readAlerts(w, r, se, who, &v) {
			return
		}
		s.render(w, r, se, http.StatusOK, "accueil", view{Title: "Home", Section: "accueil", Data: v})
		return
	}
	if !s.readAlerts(w, r, se, who, &v) {
		return
	}
	if st, err := s.core.Status(r.Context(), who.IP, who.Token); err != nil {
		if isToken(err) {
			s.expired(w, r, se)
			return
		}
		v.StatusError = sentence(l, err)
	} else {
		v.Status = &st
		v.Alerts = alertsOf(l, st)
	}
	if sv, err := s.admin.Services(r.Context(), who); err != nil {
		if isToken(err) {
			s.expired(w, r, se)
			return
		}
		v.ServiceErr = sentence(l, err)
	} else {
		v.Services = sv.Services
	}
	s.render(w, r, se, http.StatusOK, "accueil", view{Title: "Home", Section: "accueil", Data: v})
}

// alertsOf reads the alerts in progress off the state of the server: the core that does not serve, and each server the
// alerts watch that is down, with the date its state began when the core says it.
func alertsOf(l *i18n.Lang, st Status) []alertLine {
	var out []alertLine
	if !st.Serving.OK {
		out = append(out, alertLine{What: strings.TrimSpace(l.T("The core is not serving.") + " " + st.Serving.Reason)})
	}
	for _, sv := range st.Servers {
		if !sv.Down {
			continue
		}
		out = append(out, alertLine{What: l.Tf("%s is down.", sv.Name), Since: sv.Since})
	}
	return out
}

// readAlerts reads the alerts of accounts in progress into the home: a failure is told in the page, and a token the core refuses
// ends the session (the page is then answered: false, and the caller leaves it).
func (s *Server) readAlerts(w http.ResponseWriter, r *http.Request, se *session, who Caller, v *homeView) bool {
	al, err := s.core.Alerts(r.Context(), who.IP, who.Token, "")
	if err != nil {
		if isToken(err) {
			s.expired(w, r, se)
			return false
		}
		var rf *Refusal
		if errors.As(err, &rf) && rf.Status == http.StatusNotFound {
			v.NoAlerts = true
			return true
		}
		v.AlertsErr = sentence(lang(r), err)
		return true
	}
	v.AccountAlerts = accountAlertsOf(lang(r), al)
	v.AlertsMore, v.AlertsPartial = al.More, al.Partial
	return true
}
