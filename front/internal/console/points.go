// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The point of a server, on the list of the servers and on its own page: green, orange or red, from the state of
// its services as the monitoring host last read them (GetServiceStatus, the reading of the services page: the
// console makes no other). Words always stand beside the point; colour is never alone.

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// pointsWait: how long a page waits for the reading; past it the points say the state is unknown.
const pointsWait = 5 * time.Second

// The states of a point, which are its CSS classes.
const (
	pointUp      = "up"      // green: what is enabled runs
	pointUnknown = "unknown" // orange: no reading, or an old one
	pointDown    = "down"    // red: a service is stopped
)

// pointView is what the template "point" draws.
type pointView struct {
	State  string // pointUp, pointUnknown or pointDown
	Text   string // beside the point
	Detail string // which services, or why: on hover, for screen readers, and in full on the server's page
}

// oldReading: the reading of a service is too old to say anything of it.
func oldReading(now time.Time, st admin.ServiceState) bool {
	return !st.At.IsZero() && now.Sub(st.At) > staleAfter
}

// servicePoints reads the services once and returns what gives the point of a server. A reading refused, failed or
// too long leaves the points unknown: the page does not fail for it.
func (s *Server) servicePoints(ctx context.Context, se *session, l *i18n.Lang) func(sv admin.Server) pointView {
	var states []admin.ServiceState
	if se.reach.Services() {
		ctx, cancel := context.WithTimeout(ctx, pointsWait)
		defer cancel()
		var err error
		if states, err = s.dir.ServiceStatus(ctx); err != nil {
			s.log.Warn("service state, for the points of the servers", "err", err)
			states = nil
		}
	}
	now := s.now()
	return func(sv admin.Server) pointView {
		var rows []admin.ServiceState
		for _, st := range states {
			if serverNamed(sv, st.Server) {
				rows = append(rows, st)
			}
		}
		return pointOf(l, now, rows, sv.Attrs.All(servicesAttr), sv.Attrs.All("zimbraServiceInstalled"))
	}
}

// pointOf is the point of a server from the readings of its services. An old reading is neither "running" nor
// "stopped". Zimbra stops reading a service that is disabled and its last line stays: an old line counts only when
// its service is enabled, and a stop does not count when the service is installed and not enabled. What the directory
// does not list (zmconfigd) always counts. An enabled service without a line is not reported: Zimbra does not read them all.
func pointOf(l *i18n.Lang, now time.Time, rows []admin.ServiceState, enabled, installed []string) pointView {
	var down, old []string
	var latest time.Time
	for _, st := range rows {
		name := cmp.Or(l.T(serviceLabels[st.Service]), st.Service)
		switch {
		case oldReading(now, st):
			if slices.Contains(enabled, st.Service) {
				old = append(old, name)
			}
		case !st.Up && (slices.Contains(enabled, st.Service) || !slices.Contains(installed, st.Service)):
			down = append(down, name)
		}
		if st.At.After(latest) {
			latest = st.At
		}
	}
	slices.Sort(down)
	slices.Sort(old)
	switch {
	case len(down) > 0:
		return pointView{pointDown, l.Nf(len(down), "%d stopped", "%d stopped|plural"),
			l.Tf("Services stopped: %s", strings.Join(down, ", "))}
	case latest.IsZero():
		return pointView{pointUnknown, l.T("state unknown"), l.T("No reading of the services of this server.")}
	case now.Sub(latest) > staleAfter:
		return pointView{pointUnknown, l.T("state unknown"),
			l.Tf("The last reading of its services is %d min old.", int(now.Sub(latest)/time.Minute))}
	case len(old) > 0:
		return pointView{pointUnknown, l.T("state unknown"),
			l.Tf("Services whose reading is old: %s", strings.Join(old, ", "))}
	}
	return pointView{State: pointUp, Text: l.T("all running")}
}

// hereView is the server that answers the console, for the pages where it changes what the administrator sees.
type hereView struct {
	Name   string // "" when the console does not know it
	Others bool   // the directory has other servers, or the console cannot tell
	Imapd  bool   // one of them runs imapd, or the console cannot tell
}

// here reads it from the servers the administrator may list.
func (s *Server) here(ctx context.Context, se *session) hereView {
	s.mu.Lock()
	host := s.host
	s.mu.Unlock()
	if se.reach.Servers() {
		if all, err := s.dir.Servers(ctx); err != nil {
			s.log.Warn("servers unreadable, to name the one that answers", "err", err)
		} else if len(all) > 0 {
			return s.hereAmong(all)
		}
	}
	return hereView{Name: host, Others: true, Imapd: true}
}

func (s *Server) hereAmong(all []admin.Server) hereView {
	v := hereView{Others: len(all) > 1, Imapd: slices.ContainsFunc(all, runsImapd)}
	for _, x := range all {
		if own, known := s.ownServer(x, all, nil); own && known {
			v.Name = x.Name
		}
	}
	return v
}
