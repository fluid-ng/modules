// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The certificates (docs/admin/conception.md, § 4, slice 3), read only for now: what each server
// has deployed for ldap, mailboxd, mta and proxy, as zmcertmgr reads it there (GetCertRequest, run
// by the server through its RemoteManager; the console has no shell). The chain is not read: no
// request of FOSS returns it, and the console reaches no server but its mailboxd. A certificate
// that expires within soonDays is said, as the monitoring alerts do (5, 10 and 20 days). The
// commercial certificate of the console's own server is deployed from commercial.go.

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

const soonDays = 20

var certServiceLabels = map[string]string{
	"ldap": i18n.Mark("Directory (LDAP)"), "mailboxd": i18n.Mark("Mailboxes (mailboxd)"), "mta": i18n.Mark("Sending and receiving (Postfix)"), "proxy": i18n.Mark("Proxy (nginx)"),
}

type certRow struct {
	admin.Certificate
	Label string
	Days  int // calendar days left, as the date of expiry shown reads; negative once expired
}

// daysLeft counts the calendar days from now to the expiry, in the zone the console shows dates
// in: a certificate that expires tonight expires today, one that ends the day after tomorrow in two
// days. Once past, -1, even an hour after.
func daysLeft(now, expiry time.Time) int {
	if expiry.Before(now) {
		return -1
	}
	day := func(t time.Time) time.Time {
		y, m, d := t.In(time.Local).Date()
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	}
	return int(day(expiry).Sub(day(now)).Hours() / 24)
}

// Badge is the class of the state's badge.
func (c certRow) Badge() string {
	switch {
	case c.Days < 0:
		return "closed"
	case c.Days <= soonDays:
		return "locked"
	}
	return "actif"
}

// WordsIn says the state, in the language l.
func (c certRow) WordsIn(l *i18n.Lang) string {
	switch {
	case c.Days < 0:
		return l.T("expired")
	case c.Days == 0:
		return l.T("expires today")
	case c.Days == 1:
		return l.T("expires tomorrow")
	case c.Days <= soonDays:
		return l.Tf("expires in %d days", c.Days)
	}
	return l.Tf("valid for %d days", c.Days)
}

// inServiceCert is one certificate a server serves, and the services that serve it.
type inServiceCert struct {
	certRow
	Services []string
}

// inService groups the certificates of one server: one row for each certificate, with the labels of
// its services, in the order zmcertmgr gives them.
func inService(l *i18n.Lang, certs []admin.Certificate, now time.Time) []inServiceCert {
	var out []inServiceCert
	for _, c := range certs {
		label := cmp.Or(l.T(certServiceLabels[c.Service]), c.Service)
		i := slices.IndexFunc(out, func(o inServiceCert) bool { return sameCert(o.Certificate, c) })
		if i < 0 {
			out = append(out, inServiceCert{certRow: certRow{Certificate: c, Label: label, Days: daysLeft(now, c.Expiry)}})
			i = len(out) - 1
		}
		out[i].Services = append(out[i].Services, label)
	}
	return out
}

// sameCert: zmcertmgr gives no fingerprint. A certificate is told by its subject, its issuer, its
// names and its validity.
func sameCert(a, b admin.Certificate) bool {
	return a.Subject == b.Subject && a.Issuer == b.Issuer && slices.Equal(a.Names, b.Names) &&
		a.NotBefore.Equal(b.NotBefore) && a.Expiry.Equal(b.Expiry)
}

type certServer struct {
	Name  string
	Own   bool // the server the console talks to: the commercial certificate is deployed from here
	Certs []certRow
	Error *problem
	// Imapd: the server runs imapd. GetCertRequest does not read imapd's certificate (GetCert.java
	// reads ldap, mailboxd, mta and proxy, a fixed list), which zmcertmgr deploys on every server,
	// imapd enabled or not: every card says so, and this one adds that it is the certificate of its IMAP.
	Imapd bool
	// Reading: its certificates are not read yet.
	Reading bool
}

func runsImapd(sv admin.Server) bool {
	return slices.Contains(sv.Attrs["zimbraServiceEnabled"], "imapd") || slices.Contains(sv.Effective["zimbraServiceEnabled"], "imapd")
}

type certsView struct {
	Servers       []certServer
	Soon, Expired int
	// Pending: a server has not answered yet; the page asks for the list again, which waits.
	Pending bool
	// ACME: the console is given the Let's Encrypt agent; its page is offered on the card of its server.
	ACME bool
	Here hereView
}

func (s *Server) certificatesPage(w http.ResponseWriter, r *http.Request, se *session) {
	servers, ok := s.certificateServers(w, r, se)
	if !ok {
		return
	}
	wait, cancel := s.patience(r)
	defer cancel()
	if v, ok := s.certificatesList(wait, w, r, se, servers); ok {
		s.render(w, r, se, http.StatusOK, "certificats", page{Section: "certificats", Title: "Certificates", Data: v})
	}
}

// certificateServers reads the servers of the list; when it cannot, the answer is given.
func (s *Server) certificateServers(w http.ResponseWriter, r *http.Request, se *session) ([]admin.Server, bool) {
	servers, err := s.dir.Servers(r.Context())
	if err != nil {
		s.notFound(w, r, se, "certificats", err)
		return nil, false
	}
	return servers, true
}

// certificatesList reads the certificates of the servers, as far as wait lets it. It is false when
// the session is gone. The readings are forgotten only once all are shown: until then the fragment
// joins them, the ones that ended included.
func (s *Server) certificatesList(wait context.Context, w http.ResponseWriter, r *http.Request, se *session, servers []admin.Server) (certsView, bool) {
	slices.SortFunc(servers, func(a, b admin.Server) int { return strings.Compare(a.Name, b.Name) })
	v := certsView{ACME: s.acme != nil, Here: s.hereAmong(servers)}
	// zmcertmgr runs on each server, four times: the servers are read together.
	reads := make([]*certReading, len(servers))
	for i, sv := range servers {
		reads[i] = s.readCertificates(r, se, sv.ID)
	}
	read := make([]bool, len(servers))
	for i, c := range reads {
		read[i] = c.ready(wait)
		v.Pending = v.Pending || !read[i]
	}
	now := s.now()
	for i, sv := range servers {
		cs := certServer{Name: sv.Name, Imapd: runsImapd(sv), Reading: !read[i]}
		own, known := s.ownServer(sv, servers, nil)
		cs.Own = own && known
		var certs []admin.Certificate
		if read[i] {
			certs = reads[i].certs
			if err := reads[i].err; err != nil {
				var ok bool
				if cs.Error, ok = s.part(w, r, se, err); !ok {
					return v, false
				}
				certs = nil
			}
		}
		for _, c := range certs {
			row := certRow{Certificate: c, Label: lang(r).T(certServiceLabels[c.Service]), Days: daysLeft(now, c.Expiry)}
			switch {
			case row.Days < 0:
				v.Expired++
			case row.Days <= soonDays:
				v.Soon++
			}
			cs.Certs = append(cs.Certs, row)
		}
		v.Servers = append(v.Servers, cs)
	}
	if !v.Pending {
		for i, sv := range servers {
			s.shown(se, sv.ID, reads[i])
		}
	}
	return v, true
}
