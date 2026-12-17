// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// Supervision (docs/admin/conception.md, § 4, slice 3): the state of the services, as the
// monitoring host of Zimbra reads it every two minutes (zmstatuslog). The console reads that
// reading, it does not make another: GetServiceStatus.

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// serviceLabels say what the services of a Zimbra server do.
var serviceLabels = map[string]string{
	"mailbox": i18n.Mark("Mailboxes (mailboxd)"), "mta": i18n.Mark("Sending and receiving (Postfix)"), "proxy": i18n.Mark("Proxy (nginx)"),
	"ldap": i18n.Mark("Directory (LDAP)"), "logger": i18n.Mark("Log and monitoring"), "stats": i18n.Mark("Statistics"), "memcached": i18n.Mark("Cache (memcached)"),
	"spell": i18n.Mark("Spell checker"), "amavis": i18n.Mark("Content filter (amavis)"), "antivirus": i18n.Mark("Antivirus (ClamAV)"),
	"antispam": i18n.Mark("Antispam (SpamAssassin)"), "opendkim": i18n.Mark("DKIM signature"), "snmp": i18n.Mark("SNMP"), "zmconfigd": i18n.Mark("Configuration (zmconfigd)"),
	"dnscache": i18n.Mark("DNS cache"), "cbpolicyd": i18n.Mark("Sending policy (cbpolicyd)"), "service": i18n.Mark("Web services"), "zimbra": i18n.Mark("Classic webmail"),
	"zimbraAdmin": i18n.Mark("Classic console"), "zimlet": i18n.Mark("Zimlets"), "imapd": i18n.Mark("IMAP"),
}

// staleAfter: a reading older than this says that the reading itself stopped.
const staleAfter = 10 * time.Minute

type serviceRow struct {
	admin.ServiceState
	Label string
	Stale bool
}

type serverServices struct {
	Name     string
	Services []serviceRow
	Down     int
	// Silent is how many minutes ago the latest reading of the host was made, when that is older
	// than staleAfter: the reading stopped, which says nothing of the services themselves.
	Silent int
	At     time.Time // the latest reading of the host
}

type servicesView struct {
	Servers []serverServices // the hosts of the directory (or all of them when it cannot be read)
	// Apart holds the hosts of the readings that no server of the directory bears the name of.
	// They are shown, with their lines, and counted in nothing.
	Apart  []serverServices
	Down   int
	Silent int       // the longest silence of a host of the directory, in minutes
	At     time.Time // the latest reading
}

func (s *Server) servicesPage(w http.ResponseWriter, r *http.Request, se *session) {
	states, err := s.dir.ServiceStatus(r.Context())
	var refused *admin.Refused
	var invalid *admin.Invalid
	switch {
	case err == nil:
	case errors.Is(err, admin.ErrSession), errors.As(err, &refused), errors.As(err, &invalid), errors.Is(err, admin.ErrNotFound):
		s.notFound(w, r, se, "services", err)
		return
	default:
		// Most often zimbraLogHostname unset, or the logger not running on that host: the server
		// says which.
		s.log.Warn("service state", "err", err)
		s.render(w, r, se, http.StatusBadGateway, "services", page{Section: "services", Title: "Services",
			Problem: &problem{lang(r).T("The server could not read the state of the services."), err.Error()}, Data: servicesView{}})
		return
	}
	v := servicesView{}
	now := s.now()
	absent := s.absentFrom(r.Context(), se)
	byServer := map[string]*serverServices{}
	for _, st := range states {
		sv := byServer[st.Server]
		if sv == nil {
			sv = &serverServices{Name: st.Server}
			byServer[st.Server] = sv
		}
		row := serviceRow{ServiceState: st, Label: lang(r).T(serviceLabels[st.Service]), Stale: !st.At.IsZero() && now.Sub(st.At) > staleAfter}
		// An old reading says "we do not know", not "stopped".
		if !st.Up && !row.Stale {
			sv.Down++
		}
		if st.At.After(sv.At) {
			sv.At = st.At
		}
		sv.Services = append(sv.Services, row)
	}
	for _, sv := range byServer {
		// The stopped ones first: they are what the page is opened for.
		slices.SortFunc(sv.Services, func(a, b serviceRow) int {
			if a.Up != b.Up {
				if !a.Up {
					return -1
				}
				return 1
			}
			return strings.Compare(a.Service, b.Service)
		})
		if !sv.At.IsZero() && now.Sub(sv.At) > staleAfter {
			sv.Silent = int(now.Sub(sv.At) / time.Minute)
		}
		if absent(sv.Name) {
			v.Apart = append(v.Apart, *sv)
			continue
		}
		v.Silent = max(v.Silent, sv.Silent)
		v.Down += sv.Down
		if sv.At.After(v.At) {
			v.At = sv.At
		}
		v.Servers = append(v.Servers, *sv)
	}
	slices.SortFunc(v.Servers, func(a, b serverServices) int {
		return cmp.Or(cmp.Compare(b.Down, a.Down), strings.Compare(a.Name, b.Name))
	})
	slices.SortFunc(v.Apart, func(a, b serverServices) int { return strings.Compare(a.Name, b.Name) })
	s.render(w, r, se, http.StatusOK, "services", page{Section: "services", Title: "Services", Data: v})
}

// absentFrom returns what says whether no server of the directory bears a host's name. The list of
// servers is only the quick way: it holds the servers the administrator may list, which can be
// fewer than the ones whose services he reads, so a host missing from it is asked for by name,
// and only a "no such server" answer sets it apart. Without the right to list servers, or when
// the answer says anything else, the host stays where it is and only the age of its reading
// filters.
func (s *Server) absentFrom(ctx context.Context, se *session) func(host string) bool {
	if !se.reach.Servers() {
		return func(string) bool { return false }
	}
	listed := map[string]bool{}
	if list, err := s.dir.Servers(ctx); err != nil {
		s.log.Warn("servers unreadable, each host is asked by its name", "err", err)
	} else {
		for _, x := range list {
			listed[strings.ToLower(x.Name)] = true
		}
	}
	asked := map[string]bool{}
	return func(host string) bool {
		key := strings.ToLower(host)
		if listed[key] {
			return false
		}
		if gone, ok := asked[key]; ok {
			return gone
		}
		_, err := s.dir.Server(ctx, host)
		asked[key] = errors.Is(err, admin.ErrNotFound)
		return asked[key]
	}
}
