// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// How the mail of a domain is received (docs/admin/courrier-recu.md): DKIM, SPF, DMARC and the reverse name,
// on the domain's page. The agent asks DNS and has the key made; the console says it in words. Nothing here
// stops anything: a card that fails leaves the page whole.

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mailcheck"
)

// madeFor: how long a key made here stands in for a directory that still answers without it. mailboxd keeps
// a domain 15 minutes (ldap_cache_domain_maxage); the agent empties that cache, but another server may not
// have answered it.
const madeFor = 20 * time.Minute

type madeKey struct {
	record mailcheck.Record
	at     time.Time
}

var keyUnread = i18n.Mark("The key of this domain is not shown to you, or its public record does not read: this line is not checked.")

type mailCheckRow struct {
	Title    string
	Point    pointView
	Says     string
	Do       string
	Record   *mailcheck.Record // to publish
	Found    []string
	Internal bool
	Make     bool // the key may be made here
}

type mailCheckView struct {
	Domain  string
	Rows    []mailCheckRow
	Problem *problem
}

// canChangeDomain: the administrator holds modifyDomain. Rights that could not be read are a no.
func (s *Server) canChangeDomain(ctx context.Context, se *session, name string) bool {
	rg := s.rights(ctx, se, admin.TargetDomain, name)
	return rg.Known && rg.SetAll
}

// dkimOf is the public record of the domain's key: the directory's, or the one made here a moment ago.
// unread: there is a key whose record does not read, or the administrator may not see whether there is one.
func (s *Server) dkimOf(se *session, d *admin.Domain) (key mailcheck.Record, unread bool) {
	if sel := d.Attrs.Get("DKIMSelector"); sel != "" {
		r, err := mailcheck.ParseZone(d.Attrs.Get("DKIMPublicKey"), sel, d.Name)
		return r, err != nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if k, ok := se.dkim[d.Name]; ok && s.now().Sub(k.at) < madeFor {
		return k.record, false
	}
	return mailcheck.Record{}, slices.ContainsFunc(d.Denied, func(n string) bool {
		return strings.EqualFold(n, "DKIMSelector") || strings.EqualFold(n, "DKIMPublicKey")
	})
}

// mailCheckFragment: GET …/mail-check, the card alone for htmx, or in a page for a browser without JavaScript.
func (s *Server) mailCheckFragment(w http.ResponseWriter, r *http.Request, se *session) {
	show := func(v mailCheckView) {
		if r.Header.Get("HX-Request") == "true" {
			s.renderFragment(w, r, se, "mail-check", v)
			return
		}
		s.render(w, r, se, http.StatusOK, "mail-check-page", page{Section: "domaines", Title: v.Domain, Data: v})
	}
	var d *admin.Domain
	if !wholePage(w, func() bool {
		var err error
		if d, err = s.domainFor(r.Context(), se, r.PathValue("domaine")); err != nil {
			s.notFound(w, r, se, "domaines", err)
			return false
		}
		return true
	}) {
		return
	}
	l := lang(r)
	v := mailCheckView{Domain: d.Name}
	if s.acme == nil || !s.acme.Available() {
		v.Problem = &problem{l.T("The agent that asks the DNS does not run on this server: nothing is checked."), ""}
		show(v)
		return
	}
	if !mailcheck.Domain(d.Name) {
		v.Problem = &problem{l.T("The name of this domain cannot be published in the DNS: nothing is checked."), ""}
		show(v)
		return
	}
	key, unread := s.dkimOf(se, d)
	rep, err := s.acme.MailChecks(r.Context(), s.acmeCaller(se), d.Name, key)
	switch {
	case err == nil:
	case acmeadmin.ReasonOf(err) == acmeadmin.ReasonSession:
		wholePage(w, func() bool { s.expired(w, r, se); return false })
		return
	case acmeadmin.ReasonOf(err) == acmeadmin.ReasonRight:
		v.Problem = &problem{l.T("These checks are done with the rights on the server's certificates, which you do not hold: ask the administrator of the server."), ""}
		show(v)
		return
	default:
		_, pb, _ := acmeProblem(l, err, "")
		v.Problem = &problem{l.T("The checks could not be done. The mail is not affected."), strings.TrimSpace(pb.Message + " " + agentDetail(pb.Detail))}
		show(v)
		return
	}
	relay, signs := s.outgoing(r.Context(), se, rep.Server)
	may := s.canChangeDomain(r.Context(), se, d.Name)
	v.Rows = mailCheckRows(l, d.Name, rep, key, unread, relay, signs, may)
	show(v)
}

// outgoing reads, of the server the checks are about, the relay its mail leaves by, and whether it signs. What
// the administrator may not read changes nothing: no relay, and it signs.
func (s *Server) outgoing(ctx context.Context, se *session, name string) (relay string, signs bool) {
	if !se.reach.Servers() {
		return "", true
	}
	sv, err := s.dir.Server(ctx, name)
	if err != nil {
		return "", true
	}
	attrs := sv.Effective
	if attrs == nil {
		attrs = sv.Attrs
	}
	services := attrs.All(servicesAttr)
	return strings.Join(attrs.All("zimbraMtaRelayHost"), ", "), !slices.Contains(services, "mta") || slices.Contains(services, "opendkim")
}

func mailCheckPoint(l *i18n.Lang, state string) pointView {
	switch state {
	case mailcheck.StateOK:
		return pointView{State: pointUp, Text: l.T("good|mail check")}
	case mailcheck.StateTodo:
		return pointView{State: pointDown, Text: l.T("to do|mail check")}
	}
	return pointView{State: pointUnknown, Text: l.T("not checked|mail check")}
}

func mailCheckRows(l *i18n.Lang, domain string, rep mailcheck.Report, key mailcheck.Record, unread bool, relay string, signs, may bool) []mailCheckRow {
	silent := l.T("The DNS did not answer. Check again in a moment.")
	row := func(title string, c mailcheck.Check) mailCheckRow {
		return mailCheckRow{Title: title, Point: mailCheckPoint(l, c.State), Found: c.Found, Internal: c.Internal}
	}
	rows := []mailCheckRow{dkimRow(l, row(l.T("Signature (DKIM)"), rep.DKIM), rep.DKIM.Code, key, unread, signs, may, silent)}

	for _, c := range rep.SPF {
		x := row(l.T("Who may send (SPF)"), c)
		switch {
		case relay != "" && c.Code != mailcheck.CodeAbsent && c.Code != mailcheck.CodeSeveral && c.Code != mailcheck.CodeUnreadable:
			x.Point = mailCheckPoint(l, mailcheck.StateUnknown)
			x.Says = l.Tf("The mail leaves by the relay %s, whose address is the one that counts: not judged here.", relay)
		default:
			x.Says, x.Do = spfWords(l, c, silent)
		}
		if c.Code == mailcheck.CodeAbsent {
			x.Record = &mailcheck.Record{Name: domain, Value: spfFor(rep.SPF, relay)}
		}
		rows = append(rows, x)
	}

	x := row(l.T("Rule of the domain (DMARC)"), rep.DMARC)
	switch rep.DMARC.Code {
	case mailcheck.CodeOK:
		x.Says = l.T("The domain publishes its rule.")
	case mailcheck.CodeParent:
		x.Says = l.Tf("The rule of %s covers this domain.", rep.DMARC.At)
	case mailcheck.CodeAbsent:
		x.Says = l.T("No rule is published for this domain, nor above it.")
		x.Do = l.T("publish this record with the host of your DNS. p=none refuses nothing; once your mail has passed for a few weeks, p=quarantine asks to set aside what pretends to be you.")
		x.Record = &mailcheck.Record{Name: "_dmarc." + domain, Value: "v=DMARC1; p=none"}
	case mailcheck.CodeSeveral:
		x.Says = l.T("Several rules are published: receivers then ignore them all.")
		x.Do = l.Tf("keep only one record at %s.", "_dmarc."+domain)
	case mailcheck.CodeUnreadable:
		x.Says = l.T("The rule published does not say p=none, p=quarantine or p=reject, or does not read.")
		x.Do = l.Tf("correct the record at %s.", "_dmarc."+domain)
	default:
		x.Says = silent
	}
	rows = append(rows, x)

	for _, c := range rep.Reverse {
		x := row(l.T("Reverse name of the address"), c)
		ask := l.Tf("have the reverse name (PTR) of %s set to %s. This is done with the host of the server, who owns the address, not in your DNS.", c.Address, rep.Server)
		switch {
		case relay != "":
			x.Point = mailCheckPoint(l, mailcheck.StateUnknown)
			x.Says = l.Tf("The mail leaves by the relay %s, whose address is the one that counts: not judged here.", relay)
		case c.Code == mailcheck.CodeOK:
			x.Says = l.Tf("%s gives %s, the name of the server.", c.Address, rep.Server)
		case c.Code == mailcheck.CodeAbsent:
			x.Says, x.Do = l.Tf("%s has no reverse name.", c.Address), ask
		case c.Code == mailcheck.CodeOther:
			x.Says, x.Do = l.Tf("%s gives another name than %s, the name of the server.", c.Address, rep.Server), ask
		case c.Code == mailcheck.CodeNoAddress:
			x.Says = l.Tf("The name of the server, %s, has no public address in the DNS: there is nothing to judge from.", rep.Server)
		default:
			x.Says = silent
		}
		rows = append(rows, x)
	}
	return rows
}

func dkimRow(l *i18n.Lang, x mailCheckRow, code string, key mailcheck.Record, unread, signs, may bool, silent string) mailCheckRow {
	publish := l.T("publish this record with the host of your DNS.")
	if key != (mailcheck.Record{}) {
		x.Record = &key
	}
	switch {
	case unread:
		x.Point = mailCheckPoint(l, mailcheck.StateUnknown)
		x.Says = l.T(keyUnread)
		return x
	case code == mailcheck.CodeNoKey:
		x.Says = l.T("The domain has no key: its mail leaves without a signature.")
		if may {
			x.Make = true
			x.Do = l.T("create the key, then publish the record the console will show.")
		} else {
			x.Do = l.T("ask the administrator of the server to create the key.")
		}
	case code == mailcheck.CodeOK:
		x.Says = l.T("The key published is the one of the domain.")
	case code == mailcheck.CodeAbsent:
		x.Says, x.Do = l.T("The domain has a key, but it is not published, or not yet."), publish
	case code == mailcheck.CodeOther:
		x.Says, x.Do = l.T("The key published is not the one of the domain: the signature is refused."), l.T("replace the value published by this one.")
	case code == mailcheck.CodeRevoked:
		x.Says, x.Do = l.T("The key is published as revoked (p= is empty)."), l.T("replace the value published by this one.")
	case code == mailcheck.CodeSeveral:
		x.Says, x.Do = l.T("Several records are published under this name, where only one counts."), l.T("keep only this one.")
	case code == mailcheck.CodeUnreadable:
		x.Says, x.Do = l.T("The record published does not read as a key."), l.T("replace the value published by this one.")
	default:
		x.Says = silent
	}
	if !signs {
		x.Point = mailCheckPoint(l, mailcheck.StateTodo)
		x.Says += " " + l.T("The signature service (opendkim) is not enabled on this server: nothing is signed.")
	}
	return x
}

func spfWords(l *i18n.Lang, c mailcheck.Check, silent string) (says, do string) {
	switch c.Code {
	case mailcheck.CodeOK:
		return l.Tf("The domain lets %s send for it.", c.Address), ""
	case mailcheck.CodeAbsent:
		return l.T("The domain does not say who may send for it."),
			l.T("publish this record with the host of your DNS. It lets the server named by the MX and this one send; if another service sends for the domain too, add to this same line what it asks for.")
	case mailcheck.CodeSeveral:
		return l.T("Several records begin with v=spf1: receivers refuse them all."), l.T("put them together in a single one.")
	case mailcheck.CodeUnreadable:
		return l.T("The record, or one it includes, does not read: receivers ignore it."), l.T("correct it with the host of your DNS.")
	case mailcheck.CodeNotCovered:
		return l.Tf("The record does not let %s send.", c.Address), l.Tf("add ip4 or ip6 with this address, or mx, before the last term: for instance %s.", spfTermFor(c.Address))
	case mailcheck.CodeOpen:
		return l.T("The record lets the whole Internet send for the domain (all without a sign, or +all)."), l.T("end it with ~all.")
	case mailcheck.CodeTooMany:
		return l.T("The record asks for more than ten lookups: receivers give up."), l.T("take out the include you no longer use.")
	case mailcheck.CodeMacro:
		return l.T("The record depends on each message, or on names without an answer: it cannot be judged here."), ""
	case mailcheck.CodeNoAddress:
		return l.T("The name of the server has no public address in the DNS: there is nothing to judge from."), ""
	}
	return silent, ""
}

// spfFor is the record to publish for a domain that has none: the server of the MX, and the addresses of this
// one, which another server may stand before. By a relay, those addresses are not the ones that count.
func spfFor(checks []mailcheck.Check, relay string) string {
	out := "v=spf1 mx"
	for _, c := range checks {
		if relay == "" && c.Address != "" {
			out += " " + spfTermFor(c.Address)
		}
	}
	return out + " ~all"
}

func spfTermFor(address string) string {
	if strings.Contains(address, ":") {
		return "ip6:" + address
	}
	return "ip4:" + address
}

// makeDKIM: POST …/dkim. The rights on the domain are asked again here: the page is not a proof.
func (s *Server) makeDKIM(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	d, err := s.domainFor(ctx, se, r.PathValue("domaine"))
	if err != nil {
		s.notFound(w, r, se, "domaines", err)
		return
	}
	l := lang(r)
	refuse := func(status int, title string, pb *problem) {
		s.render(w, r, se, status, "erreur", page{Section: "domaines", Title: title, Problem: pb})
	}
	back := s.prefix + "/domaines/" + url.PathEscape(d.Name)
	switch key, unread := s.dkimOf(se, d); {
	case s.acme == nil || !s.acme.Available():
		refuse(http.StatusServiceUnavailable, "Error", &problem{l.T("The agent that creates the key does not run on this server."), ""})
		return
	case !s.canChangeDomain(ctx, se, d.Name):
		refuse(http.StatusForbidden, "Access denied", &problem{l.T("Your rights do not allow it: creating the key asks for the right to modify the domain."), ""})
		return
	case !mailcheck.Domain(d.Name):
		refuse(http.StatusBadRequest, "Error", &problem{l.T("The name of this domain cannot be published in the DNS: nothing is checked."), ""})
		return
	case unread:
		refuse(http.StatusConflict, "Error", &problem{l.T(keyUnread), ""})
		return
	case key != (mailcheck.Record{}):
		s.done(w, r, se, l.T("The domain has a DKIM key already: nothing was changed."), back+"#mail-check")
		return
	}
	if !s.secondConfirmation(w, r, se, confirmable{Section: "domaines", Back: back, Wait: i18n.Mark("Creating the key… Wait for the agent's answer.")},
		l.Tf("Create the DKIM key of %s. The server signs its mail at once; until you publish the record that the console will show, those who receive it cannot check the signature.", d.Name)) {
		return
	}
	act, err := s.begin(r, se, acmeadmin.ActionDKIM, nil, &Target{Type: "domain", ID: d.ID, Name: d.Name}, nil)
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	k, command, err := s.acme.MakeDKIM(ctx, s.acmeCaller(se), d.Name)
	var after map[string]any
	if err == nil {
		after = map[string]any{"selecteur": k.Selector, "creee": k.Created}
	}
	act.End(err, commandAfter(command, after))
	if err != nil {
		status, pb, _ := acmeProblem(l, err, s.here(ctx, se).Name)
		if status == http.StatusUnauthorized {
			s.expired(w, r, se)
			return
		}
		refuse(status, "Error", &problem{pb.Message, strings.TrimSpace(agentDetail(pb.Detail) + " " +
			l.T("The page of the domain says whether it has a key: look at it before asking again."))})
		return
	}
	if rec, err := mailcheck.ParseZone(k.Record, k.Selector, d.Name); err == nil {
		s.mu.Lock()
		if se.dkim == nil {
			se.dkim = map[string]madeKey{}
		}
		se.dkim[d.Name] = madeKey{rec, s.now()}
		s.mu.Unlock()
	}
	msg := l.T("DKIM key created: its record to publish is below.")
	if !k.Created {
		msg = l.T("The domain has a DKIM key already: nothing was changed.")
	}
	s.done(w, r, se, msg, back+"#mail-check")
}
