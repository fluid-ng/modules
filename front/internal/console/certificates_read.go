// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The reading of the certificates, which zmcertmgr makes four times on the server and which takes
// many seconds on a real machine, goes on in the background: a page waits certReadWait for it, and
// past that shows « Reading the certificates… », which htmx replaces by the fragment that waits for
// the end. One reading runs for a sign-in and a server, whoever joins it, and it is forgotten once
// shown: the console keeps no certificate it could show after a command changed it.

import (
	"context"
	"net/http"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
)

const (
	// certReadWait: how long a page waits before it shows without the certificates.
	certReadWait = 700 * time.Millisecond
	// certReadTimeout bounds a reading, whoever waits for it.
	certReadTimeout = 2 * time.Minute
	// certReadKept: how long a reading that ended and that nothing showed yet may still be joined,
	// by the fragment that is on its way.
	certReadKept = 30 * time.Second
)

// certReading is one reading of the certificates of a server. certs and err are set before done is
// closed; ended is guarded by Server.mu.
type certReading struct {
	done  chan struct{}
	certs []admin.Certificate
	err   error
	ended time.Time
}

// readCertificates joins the reading under way for this sign-in and this server, or starts one. It
// goes on when the request that started it ends.
func (s *Server) readCertificates(r *http.Request, se *session, serverID string) *certReading {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := se.certReads[serverID]; c != nil && (c.ended.IsZero() || s.now().Sub(c.ended) < certReadKept) {
		return c
	}
	c := &certReading{done: make(chan struct{})}
	if se.certReads == nil {
		se.certReads = map[string]*certReading{}
	}
	se.certReads[serverID] = c
	// The values stay (the token, the client's address, the request's id), not the end of the request.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), certReadTimeout)
	go func() {
		defer cancel()
		c.certs, c.err = s.dir.Certificates(ctx, serverID)
		s.mu.Lock()
		c.ended = s.now()
		s.mu.Unlock()
		close(c.done)
	}()
	return c
}

// patience is how long the page of r waits for its readings: certWait, or as long as the request
// lasts when the page is asked with « wait », the link of a browser without JavaScript.
func (s *Server) patience(r *http.Request) (context.Context, context.CancelFunc) {
	if r.URL.Query().Has("wait") {
		return context.WithCancel(r.Context())
	}
	return context.WithTimeout(r.Context(), s.certWait)
}

// ready waits for the end of the reading until ctx ends, and tells whether it ended.
func (c *certReading) ready(ctx context.Context) bool {
	select {
	case <-c.done:
		return true
	default:
	}
	select {
	case <-c.done:
		return true
	case <-ctx.Done():
		return false
	}
}

// shown forgets a reading that a page shows.
func (s *Server) shown(se *session, serverID string, c *certReading) {
	s.mu.Lock()
	if se.certReads[serverID] == c {
		delete(se.certReads, serverID)
	}
	s.mu.Unlock()
}

// dropCertReadings forgets the readings of a server, of every sign-in, after a command that may
// change its certificate.
func (s *Server) dropCertReadings(serverID string) {
	s.mu.Lock()
	for _, se := range s.sessions {
		delete(se.certReads, serverID)
		// Nor what the domains page last read: a certificate may just have changed.
		se.selfSigned = selfSignedRead{}
	}
	s.mu.Unlock()
}

// --- The fragments ---

// renderFragment renders a part of a page, which htmx puts in place: without the menu, and without
// taking the message that waits for the next page.
func (s *Server) renderFragment(w http.ResponseWriter, r *http.Request, se *session, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	p := page{CSRF: s.sessionCSRF(se), Prefix: s.prefix, L: lang(r), Data: data}
	if err := s.tpl.For(lang(r)).ExecuteTemplate(w, name, p); err != nil {
		s.log.Error("template", "name", name, "err", err)
	}
}

// wholePage runs a check that answers with a page of its own when it refuses: for a fragment, htmx
// puts that page in place of the whole, not in the card.
func wholePage(w http.ResponseWriter, check func() bool) bool {
	w.Header().Set("HX-Retarget", "body")
	w.Header().Set("HX-Reswap", "innerHTML")
	if !check() {
		return false
	}
	w.Header().Del("HX-Retarget")
	w.Header().Del("HX-Reswap")
	return true
}

// letsEncryptFragment is letsEncryptServer for a fragment of its page.
func (s *Server) letsEncryptFragment(w http.ResponseWriter, r *http.Request, se *session) (sv *admin.Server, ok bool) {
	ok = wholePage(w, func() bool {
		sv, ok = s.letsEncryptServer(w, r, se)
		return ok
	})
	return sv, ok
}

// certificatesFragment: GET …/certificats/lecture, the list once every server has answered.
func (s *Server) certificatesFragment(w http.ResponseWriter, r *http.Request, se *session) {
	var servers []admin.Server
	if !wholePage(w, func() (ok bool) {
		servers, ok = s.certificateServers(w, r, se)
		return ok
	}) {
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	if v, ok := s.certificatesList(ctx, w, r, se, servers); ok && !v.Pending {
		s.renderFragment(w, r, se, "certificates-list", v)
	}
}

// letsEncryptCertificates: GET …/letsencrypt/certificats, the cards of the Let's Encrypt page that
// depend on the certificates in service.
func (s *Server) letsEncryptCertificates(w http.ResponseWriter, r *http.Request, se *session) {
	sv, ok := s.letsEncryptFragment(w, r, se)
	if !ok {
		return
	}
	c := s.readCertificates(r, se, sv.ID)
	if !c.ready(r.Context()) {
		return
	}
	s.shown(se, sv.ID, c)
	v := acmeView{Server: sv.Name, ProxyHTTPS: proxyInHTTPS(sv)}
	if !s.inServiceFrom(w, r, se, &v, c) {
		return
	}
	s.renderFragment(w, r, se, "certificate-letsencrypt-service", v)
}

// inServiceFrom fills the view from a reading that ended. It is false when the session is gone.
func (s *Server) inServiceFrom(w http.ResponseWriter, r *http.Request, se *session, v *acmeView, c *certReading) bool {
	if c.err != nil {
		var ok bool
		v.InServiceError, ok = s.part(w, r, se, c.err)
		return ok
	}
	v.InService = inService(lang(r), c.certs, s.now())
	v.SelfSigned = !v.ProxyHTTPS && s.acmeThere() && selfSignedServed(c.certs)
	return true
}

// selfSignedFragment: GET …/certificats/autosigne, the notice of the home page, when its reading
// was longer than the page.
func (s *Server) selfSignedFragment(w http.ResponseWriter, r *http.Request, se *session) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	v := domainsView{}
	if v.SelfSigned, _ = s.selfSignedNotice(ctx, r, se); v.SelfSigned != "" {
		v.SelfLink = s.selfSignedLink(v.SelfSigned)
	}
	s.renderFragment(w, r, se, "certificate-self-signed-notice", v)
}

// replacedFragment: GET …/commercial/remplace, the certificate a deployment replaces, on the
// summary before it, when its reading was longer than the page.
func (s *Server) replacedFragment(w http.ResponseWriter, r *http.Request, se *session) {
	var sv *admin.Server
	if !wholePage(w, func() (ok bool) {
		sv, ok = s.ownServerOnly(w, r, se)
		return ok
	}) {
		return
	}
	c := s.readCertificates(r, se, sv.ID)
	if !c.ready(r.Context()) {
		return
	}
	s.shown(se, sv.ID, c)
	v := deployRecapView{Server: sv.Name}
	if c.err == nil {
		v.Current = mailboxdCert(c.certs)
	} else if _, ok := s.part(w, r, se, c.err); !ok {
		return
	}
	s.renderFragment(w, r, se, "certificate-replaced", v)
}

// mailboxdCert is the certificate of mailboxd among those of a server, nil without one.
func mailboxdCert(certs []admin.Certificate) *admin.Certificate {
	var out *admin.Certificate
	for i := range certs {
		if certs[i].Service == "mailboxd" {
			out = &certs[i]
		}
	}
	return out
}
