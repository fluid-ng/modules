// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"context"
	"errors"
	"html/template"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/marque"
)

const accountsPerPage = 50

// --- Form fields ---

type kind int

const (
	text kind = iota
	choice
	megabytes // shown in MB, stored in bytes; empty: unset, inherited
	boolean
	integer
	lifetime // a Zimbra duration: 30d, 12h…
)

// field ties a form input to an attribute.
type field struct {
	form, attr string
	kind       kind
	choices    []string
}

// fromForm reads the fields the form says it sent (« champs ») and the administrator may set. A
// field the form did not offer is left alone: a disabled input is not posted, and its absence must
// not unset anything.
func fromForm(r *http.Request, fields []field, rg admin.Rights) (admin.Attrs, []string, error) {
	_ = r.ParseForm()
	offered := map[string]bool{}
	for _, f := range strings.Fields(strings.Join(r.PostForm["champs"], " ")) { // a form may offer some fields in a second list
		offered[f] = true
	}
	next := admin.Attrs{}
	var names []string
	for _, f := range fields {
		if !offered[f.form] || !rg.CanSet(f.attr) {
			continue
		}
		v := strings.TrimSpace(r.PostFormValue(f.form))
		switch f.kind {
		case choice:
			if v != "" && !slices.Contains(f.choices, v) {
				return nil, nil, errors.New(lang(r).Tf("unexpected value for %s", f.form))
			}
		case megabytes:
			if v != "" {
				n, err := strconv.ParseInt(v, 10, 64)
				if err != nil || n < 0 || n > 1<<30 {
					return nil, nil, errors.New(lang(r).Tf("%s: a number of megabytes, 0 for unlimited", f.form))
				}
				v = strconv.FormatInt(n<<20, 10)
			}
		case boolean:
			if v == "on" || v == "1" || v == "TRUE" {
				v = "TRUE"
			} else {
				v = "FALSE"
			}
		case integer:
			if v != "" {
				if n, err := strconv.Atoi(v); err != nil || n < 0 {
					return nil, nil, errors.New(lang(r).Tf("%s: a positive whole number", f.form))
				}
			}
		case lifetime:
			if v != "" && !validLifetime(v) {
				return nil, nil, errors.New(lang(r).Tf("%s: a duration such as 30d, 12h or 90m", f.form))
			}
		}
		if v == "" {
			next[f.attr] = nil
		} else {
			next[f.attr] = []string{v}
		}
		names = append(names, f.attr)
	}
	return next, names, nil
}

// changesFrom compares the form with the current attributes. An unchecked box over an attribute
// that is not set changes nothing: Zimbra reads an absent boolean as FALSE, and writing FALSE
// would only add a line to the directory and to the audit log.
func changesFrom(cur, next admin.Attrs, names []string, fields []field) admin.Attrs {
	changes := admin.Changes(cur, next, names...)
	for _, f := range fields {
		if f.kind == boolean && len(cur[f.attr]) == 0 && changes.Get(f.attr) == "FALSE" {
			delete(changes, f.attr)
		}
	}
	return changes
}

func validLifetime(v string) bool {
	if len(v) < 2 {
		return false
	}
	n, unit := v[:len(v)-1], v[len(v)-1]
	_, err := strconv.Atoi(n)
	return err == nil && strings.IndexByte("dhms", unit) >= 0
}

// --- Domains ---

var domainStatuses = []string{"active", "maintenance", "locked", "closed", "suspended", "shutdown"}

func domainFields(cosIDs []string) []field {
	return []field{
		{"description", "description", text, nil},
		{"etat", "zimbraDomainStatus", choice, domainStatuses},
		{"cosdefaut", "zimbraDomainDefaultCOSId", choice, cosIDs},
		{"maxcomptes", "zimbraDomainMaxAccounts", integer, nil},
		{"quotatotal", "zimbraDomainAggregateQuota", megabytes, nil},
	}
}

type domainsView struct {
	Domains   []admin.Domain
	CanCreate bool
	// SelfSigned: the console's server, when it serves a self-signed certificate and the Let's
	// Encrypt agent is there to replace it; the page says so, discreetly, with the link.
	SelfSigned string
	SelfLink   string
	// SelfPending: the certificate is not read yet; the page asks for the notice.
	SelfPending bool
}

func (s *Server) domainsPage(w http.ResponseWriter, r *http.Request, se *session) {
	ds, err := s.dir.Domains(r.Context())
	if err != nil {
		s.notFound(w, r, se, "domaines", err)
		return
	}
	slices.SortFunc(ds, func(a, b admin.Domain) int { return strings.Compare(a.Name, b.Name) })
	rg := s.rights(r.Context(), se, admin.TargetGlobal, "")
	v := domainsView{Domains: ds, CanCreate: rg.Can("createTopDomain")}
	wait, cancel := s.patience(r)
	defer cancel()
	if v.SelfSigned, v.SelfPending = s.selfSignedNotice(wait, r, se); v.SelfSigned != "" {
		v.SelfLink = s.selfSignedLink(v.SelfSigned)
	}
	s.render(w, r, se, http.StatusOK, "domaines", page{Section: "domaines", Title: "Domains", Data: v})
}

type newDomainView struct {
	Name, Description, DefaultCOS string
	COS                           []admin.COS
}

func (s *Server) newDomainPage(w http.ResponseWriter, r *http.Request, se *session) {
	cos, _ := s.dir.AllCOS(r.Context())
	s.render(w, r, se, http.StatusOK, "nouveau-domaine", page{Section: "domaines", Title: "New domain", Data: newDomainView{COS: cos}})
}

func (s *Server) createDomain(w http.ResponseWriter, r *http.Request, se *session) {
	cos, _ := s.dir.AllCOS(r.Context())
	v := newDomainView{Name: strings.ToLower(strings.TrimSpace(r.PostFormValue("nom"))),
		Description: strings.TrimSpace(r.PostFormValue("description")), DefaultCOS: r.PostFormValue("cosdefaut"), COS: cos}
	again := func(status int, pb *problem) {
		s.render(w, r, se, status, "nouveau-domaine", page{Section: "domaines", Title: "New domain", Problem: pb, Data: v})
	}
	if v.Name == "" {
		again(http.StatusBadRequest, &problem{"Give the name of the domain.", ""})
		return
	}
	attrs := admin.Attrs{}
	if v.Description != "" {
		attrs.Set("description", v.Description)
	}
	if v.DefaultCOS != "" {
		if !slices.ContainsFunc(cos, func(c admin.COS) bool { return c.ID == v.DefaultCOS }) {
			again(http.StatusBadRequest, &problem{"Unknown class of service.", ""})
			return
		}
		attrs.Set("zimbraDomainDefaultCOSId", v.DefaultCOS)
	}
	act, err := s.begin(r, se, "domain.create", []string{"CreateDomain"}, &Target{Type: "domain", Name: v.Name}, nil)
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	d, err := s.dir.CreateDomain(r.Context(), v.Name, attrs)
	if d != nil {
		act.base.Target.ID = d.ID
		act.End(nil, masked(attrs))
	} else {
		act.End(err, nil)
	}
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			again(status, pb)
		}
		return
	}
	s.done(w, r, se, lang(r).Tf("Domain %s created.", d.Name), s.prefix+"/domaines/"+url.PathEscape(d.Name))
}

type domainView struct {
	Domain *admin.Domain
	EAS    bool // fluid-ng-eas is there: the page links to the remote wipe option
	// MailCheck: the agent is there, and the card on how the mail is received loads after the page.
	MailCheck bool
	Rights    admin.Rights
	COS       []admin.COS
	COSNames  map[string]string
	// The default class is one the server does not list to this administrator: they cannot give it,
	// and the screen shows it read-only, rather than a list that would change it on the next save.
	DefaultCOSLocked bool
	Accounts         admin.AccountPage
	Query            string
	PageNo           int
	Pages            int
}

func cosNames(cos []admin.COS) map[string]string {
	m := make(map[string]string, len(cos))
	for _, c := range cos {
		m[c.ID] = c.Name
	}
	return m
}

func cosIDs(cos []admin.COS) []string {
	ids := make([]string, 0, len(cos))
	for _, c := range cos {
		ids = append(ids, c.ID)
	}
	return ids
}

func (s *Server) domainView(r *http.Request, se *session, d *admin.Domain) (domainView, error) {
	ctx := r.Context()
	v := domainView{Domain: d, Rights: s.rights(ctx, se, admin.TargetDomain, d.Name), Query: strings.TrimSpace(r.URL.Query().Get("q")),
		EAS: s.easThere(), MailCheck: s.acme != nil && s.acme.Available()}
	v.COS, _ = s.dir.AllCOS(ctx)
	v.COSNames = cosNames(v.COS)
	cur := d.Attrs.Get("zimbraDomainDefaultCOSId")
	v.DefaultCOSLocked = cur != "" && v.COSNames[cur] == ""
	v.PageNo, _ = strconv.Atoi(r.URL.Query().Get("page"))
	v.PageNo = max(1, v.PageNo)
	var err error
	v.Accounts, err = s.dir.Accounts(ctx, d.Name, v.Query, (v.PageNo-1)*accountsPerPage, accountsPerPage)
	v.Pages = max(1, (v.Accounts.Total+accountsPerPage-1)/accountsPerPage)
	return v, err
}

// domainFor is the domain an address names, as the viewer reaches it: a delegated administrator
// reaches only the domains its list of domains shows, and any other is not found: its page, its
// forms, its devices. A global administrator reaches every domain.
func (s *Server) domainFor(ctx context.Context, se *session, name string) (*admin.Domain, error) {
	d, err := s.dir.Domain(ctx, name)
	if err != nil || se.who.Global {
		return d, err
	}
	ds, err := s.dir.Domains(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(ds, func(x admin.Domain) bool { return strings.EqualFold(x.Name, d.Name) }) {
		return nil, admin.ErrNotFound
	}
	return d, nil
}

func (s *Server) domainPage(w http.ResponseWriter, r *http.Request, se *session) {
	d, err := s.domainFor(r.Context(), se, r.PathValue("domaine"))
	if err != nil {
		s.notFound(w, r, se, "domaines", err)
		return
	}
	v, err := s.domainView(r, se, d)
	if err != nil {
		s.notFound(w, r, se, "domaines", err)
		return
	}
	if r.Header.Get("HX-Request") == "true" {
		// The live search pushes its own address: without an empty « ?q= » once the field is cleared.
		u := s.prefix + "/domaines/" + url.PathEscape(d.Name)
		q := url.Values{}
		if v.Query != "" {
			q.Set("q", v.Query)
		}
		if v.PageNo > 1 {
			q.Set("page", strconv.Itoa(v.PageNo))
		}
		if len(q) > 0 {
			u += "?" + q.Encode()
		}
		w.Header().Set("HX-Push-Url", u)
	}
	s.render(w, r, se, http.StatusOK, "domaine", page{Section: "domaines", Title: d.Name, Data: v})
}

func (s *Server) modifyDomain(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	d, err := s.domainFor(ctx, se, r.PathValue("domaine"))
	if err != nil {
		s.notFound(w, r, se, "domaines", err)
		return
	}
	v, _ := s.domainView(r, se, d)
	again := func(status int, pb *problem) {
		s.render(w, r, se, status, "domaine", page{Section: "domaines", Title: d.Name, Problem: pb, Data: v})
	}
	fields := domainFields(cosIDs(v.COS))
	if v.DefaultCOSLocked {
		fields = slices.DeleteFunc(fields, func(f field) bool { return f.form == "cosdefaut" })
	}
	next, names, err := fromForm(r, fields, v.Rights)
	if err != nil {
		again(http.StatusBadRequest, &problem{err.Error(), ""})
		return
	}
	changes := changesFrom(d.Attrs, next, names, fields)
	target := s.prefix + "/domaines/" + url.PathEscape(d.Name)
	if len(changes) == 0 {
		s.done(w, r, se, "Nothing to save.", target)
		return
	}
	act, err := s.begin(r, se, "domain.modify", []string{"ModifyDomain"}, &Target{Type: "domain", ID: d.ID, Name: d.Name}, before(d.Attrs, changes))
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	nd, err := s.dir.ModifyDomain(ctx, d.ID, changes)
	act.End(err, after(nd, changes))
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			shown := *d
			shown.Attrs = typed(d.Attrs, next)
			v.Domain = &shown
			again(status, pb)
		}
		return
	}
	s.done(w, r, se, "Domain saved.", target)
}

// typed shows again what the administrator typed, over the current attributes, after a refusal:
// the form must not lose the input.
func typed(cur, next admin.Attrs) admin.Attrs {
	out := cur.Clone()
	for n, v := range next {
		if len(v) == 0 {
			delete(out, n)
		} else {
			out[n] = v
		}
	}
	return out
}

// before keeps, of the current attributes, those that are about to change. An object read
// without its attributes (nil) says nothing of them: nil, unknown, rather than every one absent.
func before(cur admin.Attrs, changes admin.Attrs) admin.Attrs {
	if cur == nil {
		return nil
	}
	out := admin.Attrs{}
	for n := range changes {
		out[n] = cur[n]
	}
	return out
}

// after reads, in what the server returned, the attributes that were sent.
func after(obj any, changes admin.Attrs) map[string]any {
	var attrs admin.Attrs
	switch o := obj.(type) {
	case *admin.Domain:
		if o != nil {
			attrs = o.Attrs
		}
	case *admin.Account:
		if o != nil {
			attrs = o.Attrs
		}
	case *admin.COS:
		if o != nil {
			attrs = o.Attrs
		}
	case *admin.Server:
		if o != nil {
			attrs = o.Attrs
		}
	case *admin.Config:
		if o != nil {
			attrs = o.Attrs
		}
	case *admin.Group:
		if o != nil {
			attrs = o.Attrs
		}
	}
	if attrs == nil {
		return nil
	}
	return masked(before(attrs, changes))
}

// --- Accounts ---

var accountStatuses = []string{"active", "locked", "closed", "maintenance", "lockout", "pending"}

func accountFields(cosIDs []string) []field {
	return []field{
		{"nomaffiche", "displayName", text, nil},
		{"prenom", "givenName", text, nil},
		{"nom", "sn", text, nil},
		{"description", "description", text, nil},
		{"etat", "zimbraAccountStatus", choice, accountStatuses},
		{"cos", "zimbraCOSId", choice, cosIDs},
		{"quota", "zimbraMailQuota", megabytes, nil},
		{"doitchanger", "zimbraPasswordMustChange", boolean, nil},
	}
}

type newAccountView struct {
	Domain                      *admin.Domain
	Rights                      admin.Rights
	COS                         []admin.COS
	Local, Display, Given, Last string
	COSID                       string
	MustChange                  bool
}

func (s *Server) newAccountPage(w http.ResponseWriter, r *http.Request, se *session) {
	d, err := s.domainFor(r.Context(), se, r.PathValue("domaine"))
	if err != nil {
		s.notFound(w, r, se, "domaines", err)
		return
	}
	cos, _ := s.dir.AllCOS(r.Context())
	s.render(w, r, se, http.StatusOK, "nouveau-compte", page{Section: "domaines", Title: "New account",
		Data: newAccountView{Domain: d, COS: cos, MustChange: true, Rights: s.rights(r.Context(), se, admin.TargetDomain, d.Name)}})
}

func (s *Server) createAccount(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	d, err := s.domainFor(ctx, se, r.PathValue("domaine"))
	if err != nil {
		s.notFound(w, r, se, "domaines", err)
		return
	}
	cos, _ := s.dir.AllCOS(ctx)
	v := newAccountView{Domain: d, COS: cos, Rights: s.rights(ctx, se, admin.TargetDomain, d.Name),
		Local:   strings.ToLower(strings.TrimSpace(r.PostFormValue("adresse"))),
		Display: strings.TrimSpace(r.PostFormValue("nomaffiche")), Given: strings.TrimSpace(r.PostFormValue("prenom")),
		Last: strings.TrimSpace(r.PostFormValue("nom")), COSID: r.PostFormValue("cos"), MustChange: r.PostFormValue("doitchanger") == "on"}
	again := func(status int, pb *problem) {
		s.render(w, r, se, status, "nouveau-compte", page{Section: "domaines", Title: "New account", Problem: pb, Data: v})
	}
	if v.Local == "" || strings.ContainsAny(v.Local, "@ \t") {
		again(http.StatusBadRequest, &problem{"Give the part of the address before the @, without a space.", ""})
		return
	}
	if v.COSID != "" && !slices.Contains(cosIDs(cos), v.COSID) {
		again(http.StatusBadRequest, &problem{"Unknown class of service.", ""})
		return
	}
	attrs := admin.Attrs{}
	for k, val := range map[string]string{"displayName": v.Display, "givenName": v.Given, "sn": v.Last, "zimbraCOSId": v.COSID} {
		if val != "" {
			attrs.Set(k, val)
		}
	}
	if v.MustChange {
		attrs.Set("zimbraPasswordMustChange", "TRUE")
	}
	name := v.Local + "@" + d.Name
	password := r.PostFormValue("motdepasse")
	logged := masked(attrs)
	if password != "" {
		if logged == nil {
			logged = map[string]any{}
		}
		logged["motdepasse"] = "set"
	}
	act, err := s.begin(r, se, "account.create", []string{"CreateAccount"}, &Target{Type: "account", Name: name}, nil)
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	a, err := s.dir.CreateAccount(ctx, name, password, attrs)
	if a != nil {
		act.base.Target.ID = a.ID
		act.End(nil, logged)
	} else {
		act.End(err, nil)
	}
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			again(status, pb)
		}
		return
	}
	s.done(w, r, se, lang(r).Tf("Account %s created.", a.Name), s.prefix+"/comptes/"+url.PathEscape(a.Name))
}

type accountView struct {
	Account    *admin.Account
	EAS        bool // fluid-ng-eas is there: the page links to the account's devices
	GW         bool // the gateway's socket is there and the administrator is a global one: the page links to the account's MCP
	Domain     string
	Rights     admin.Rights
	COS        []admin.COS
	COSNames   map[string]string
	DefaultCOS string // the domain's, when the account has none of its own
	COSLocked  bool   // its class is one the server does not list to this administrator, as for a domain
	Self       bool   // the session's own account: neither deleted nor renamed from here
	Forwarding forwardingView
	TwoFactor  twoFactorView
	MCPTokens  int             // the account's MCP accesses by application password, live or not: closing its application passwords revokes them all (not those by MCP secret)
	MCPLive    int             // those of them that serve now
	MCPKnown   bool            // the gateway is there and counted them
	GWPresent  bool            // the gateway's socket is there, whoever looks: an administrator who is not global is told who revokes
	Auth       []tfSettingView // the second factor and the application passwords: the account's own values over its class's
	ActiveSync activeSyncView
	EWS        ewsView
	EWSOffered bool // the Exchange program is installed and Zimbra carries its flag: otherwise the card shows only a setting already open
}

// accountShown is the view of the account's page: accountView, and the number of live MCP accesses the card of the application
// passwords announces. Only the page that shows it asks the gateway, and within a bound: the other gestures that read the view
// do not.
func (s *Server) accountShown(r *http.Request, se *session, a *admin.Account) accountView {
	v := s.accountView(r, se, a)
	v.GWPresent = s.gwThere()
	if v.Auth != nil && slices.ContainsFunc(v.Auth, func(t tfSettingView) bool { return t.Can && t.Key == "app-passwords" }) {
		v.MCPTokens, v.MCPLive, _, v.MCPKnown = s.mcpTokensOf(r, se, a)
	}
	return v
}

func (s *Server) accountView(r *http.Request, se *session, a *admin.Account) accountView {
	ctx := r.Context()
	_, dom, _ := strings.Cut(a.Name, "@")
	v := accountView{Account: a, Domain: dom, Rights: s.rights(ctx, se, admin.TargetAccount, a.Name), EAS: s.easThere(),
		GW: mcpAdmin(se) && s.gwThere(), Self: a.ID == se.who.ID}
	v.COS, _ = s.dir.AllCOS(ctx)
	v.COSNames = cosNames(v.COS)
	cur := a.Attrs.Get("zimbraCOSId")
	v.COSLocked = cur != "" && v.COSNames[cur] == ""
	defaultID, domainRead := "", false
	if d, err := s.dir.Domain(ctx, dom); err == nil {
		defaultID, domainRead = d.Attrs.Get("zimbraDomainDefaultCOSId"), true
		v.DefaultCOS = v.COSNames[defaultID]
	}
	v.Forwarding = newForwardingView(a, v.Rights, classForwarding(lang(r), a, v.COS, defaultID))
	class, known := classSetting(a, v.COS, defaultID, domainRead, mobileSync)
	v.ActiveSync = newActiveSyncView(a, v.Rights, class, known)
	classEws, knownEws := classSetting(a, v.COS, defaultID, domainRead, ewsEnabled)
	v.EWS = newOpeningView(a, v.Rights, ewsEnabled, classEws, knownEws)
	v.EWSOffered = s.ewsOffered()
	required := a.Attrs.Get("zimbraFeatureTwoFactorAuthRequired")
	if required == "" {
		required = classValue(a, v.COS, defaultID, "zimbraFeatureTwoFactorAuthRequired")
	}
	v.TwoFactor = s.twoFactorView(r, se, a, v.Rights, strings.EqualFold(required, "TRUE"))
	v.Auth = newTFSettings(lang(r), a, v.Rights, v.COS, defaultID, domainRead)
	return v
}

func (s *Server) accountPage(w http.ResponseWriter, r *http.Request, se *session) {
	a, err := s.dir.Account(r.Context(), r.PathValue("compte"))
	if err != nil {
		s.notFound(w, r, se, "domaines", asAbsent(err))
		return
	}
	s.readRecord(r, se, "account.view", &Target{Type: "account", ID: a.ID, Name: a.Name})
	s.render(w, r, se, http.StatusOK, "compte", page{Section: "domaines", Title: a.Name, Data: s.accountShown(r, se, a)})
}

// accountAgain renders the account page again, after a failure, from the server's current state
// with, over it, what the administrator had typed (nil: nothing).
func (s *Server) accountAgain(w http.ResponseWriter, r *http.Request, se *session, a *admin.Account, status int, pb *problem, input admin.Attrs) {
	if fresh, err := s.dir.Account(r.Context(), a.Name); err == nil {
		a = fresh
	}
	if input != nil {
		shown := *a
		shown.Attrs = typed(a.Attrs, input)
		a = &shown
	}
	s.render(w, r, se, status, "compte", page{Section: "domaines", Title: a.Name, Problem: pb, Data: s.accountShown(r, se, a)})
}

func (s *Server) modifyAccount(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	a, err := s.dir.Account(ctx, r.PathValue("compte"))
	if err != nil {
		s.notFound(w, r, se, "domaines", asAbsent(err))
		return
	}
	v := s.accountView(r, se, a)
	fields := accountFields(cosIDs(v.COS))
	if v.COSLocked {
		fields = slices.DeleteFunc(fields, func(f field) bool { return f.form == "cos" })
	}
	next, names, err := fromForm(r, fields, v.Rights)
	if err != nil {
		s.accountAgain(w, r, se, a, http.StatusBadRequest, &problem{err.Error(), ""}, nil)
		return
	}
	changes := changesFrom(a.Attrs, next, names, fields)
	target := s.prefix + "/comptes/" + url.PathEscape(a.Name)
	if len(changes) == 0 {
		s.done(w, r, se, "Nothing to save.", target)
		return
	}
	if s.adminAccount(r, se, a) {
		carried := []string{"champs"}
		for _, f := range fields {
			carried = append(carried, f.form)
		}
		if !s.secondConfirmation(w, r, se, confirmable{Section: "domaines", Back: target, Fields: carried},
			lang(r).Tf("Change the account of the administrator %s: %s.", a.Name, strings.Join(slices.Sorted(maps.Keys(changes)), ", "))) {
			return
		}
	}
	act, err := s.begin(r, se, "account.modify", []string{"ModifyAccount"}, &Target{Type: "account", ID: a.ID, Name: a.Name}, before(a.Attrs, changes))
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	na, err := s.dir.ModifyAccount(ctx, a.ID, changes)
	act.End(err, after(na, changes))
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.accountAgain(w, r, se, a, status, pb, next)
		}
		return
	}
	s.done(w, r, se, "Account saved.", target)
}

func (s *Server) setPassword(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	a, err := s.dir.Account(ctx, r.PathValue("compte"))
	if err != nil {
		s.notFound(w, r, se, "domaines", asAbsent(err))
		return
	}
	target := s.prefix + "/comptes/" + url.PathEscape(a.Name)
	if s.adminAccount(r, se, a) && !s.confirmedAdmin(w, r, se, a, target) {
		return
	}
	password := r.PostFormValue("motdepasse")
	if password == "" || password != r.PostFormValue("confirmation") {
		s.accountAgain(w, r, se, a, http.StatusBadRequest, &problem{"The two entries of the password differ, or are empty.", ""}, nil)
		return
	}
	// The server's identifier says whose password it is, however the address was written (alias, case). Changing their own ends the
	// administrator's token: nothing can be asked of the server after it, and « must change » would close the console to them.
	own := a.ID == se.who.ID
	mustChange := !own && r.PostFormValue("doitchanger") == "on"
	t := &Target{Type: "account", ID: a.ID, Name: a.Name}
	soap := []string{"SetPassword"}
	if mustChange {
		soap = append(soap, "ModifyAccount")
	}
	act, err := s.begin(r, se, "account.password", soap, t, nil)
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	err = s.dir.SetPassword(ctx, a.ID, password)
	if err == nil && mustChange {
		_, err = s.dir.ModifyAccount(ctx, a.ID, admin.Attrs{"zimbraPasswordMustChange": {"TRUE"}})
	}
	res := map[string]any{"motdepasse": "changed"}
	if mustChange {
		res["zimbraPasswordMustChange"] = "TRUE"
	}
	if err != nil {
		res = nil
	}
	act.End(err, res)
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.accountAgain(w, r, se, a, status, pb, nil)
		}
		return
	}
	if own {
		s.ownPasswordChanged(w, r, se)
		return
	}
	message := i18n.Mark("Password changed.")
	if mustChange {
		message = i18n.Mark("Password changed; it must be changed at the next sign-in.")
	}
	s.done(w, r, se, message, target)
}

// confirmedAdmin guards the password of an administrator's account. The confirmation form names the
// administrator's own password « motdepasse », like the new one here: it is asked first, alone,
// and carries nothing of the action. Once it is given, the new password is typed again, within the
// five minutes the confirmation lasts; the console never echoes it into a page.
func (s *Server) confirmedAdmin(w http.ResponseWriter, r *http.Request, se *session, a *admin.Account, target string) bool {
	c := confirmable{Section: "domaines", Back: target}
	summary := lang(r).Tf("Change the password of the administrator %s.", a.Name)
	if r.PostFormValue("confirmer") != "" {
		if status, message := s.reconfirm(r, se); status != 0 {
			s.renderConfirm(w, r, se, c, status, summary, message)
			return false
		}
		s.done(w, r, se, lang(r).Tf("Identity confirmed. Type the new password of %s again: the console did not keep it.", a.Name), target)
		return false
	}
	if s.fresh(se) == 0 {
		s.renderConfirm(w, r, se, c, http.StatusOK, summary, "")
		return false
	}
	return true
}

// adminAccount tells whether the account is an administrator's, global or delegated, or may be one:
// when the session cannot read its two flags, the console asks as if it were.
func (s *Server) adminAccount(r *http.Request, se *session, a *admin.Account) bool {
	flags := []string{"zimbraIsAdminAccount", "zimbraIsDelegatedAdminAccount"}
	for _, f := range flags {
		if strings.EqualFold(a.Attrs.Get(f), "TRUE") {
			return true
		}
	}
	if se.who.Global {
		return false
	}
	rg := s.rights(r.Context(), se, admin.TargetAccount, a.Name)
	if !rg.Known {
		return true
	}
	for _, f := range flags {
		if !rg.GetAll && !rg.SetAll && !rg.Get[f] && !rg.Set[f] {
			return true
		}
	}
	return false
}

func (s *Server) addAlias(w http.ResponseWriter, r *http.Request, se *session) {
	s.alias(w, r, se, true)
}

func (s *Server) removeAlias(w http.ResponseWriter, r *http.Request, se *session) {
	s.alias(w, r, se, false)
}

func (s *Server) alias(w http.ResponseWriter, r *http.Request, se *session, add bool) {
	ctx := r.Context()
	a, err := s.dir.Account(ctx, r.PathValue("compte"))
	if err != nil {
		s.notFound(w, r, se, "domaines", asAbsent(err))
		return
	}
	alias := strings.ToLower(strings.TrimSpace(r.PostFormValue("alias")))
	if !add && !slices.Contains(a.Attrs.All("zimbraMailAlias"), alias) {
		s.accountAgain(w, r, se, a, http.StatusNotFound, &problem{"This alias is no longer on the account.", ""}, nil)
		return
	}
	if add && (strings.Count(alias, "@") != 1 || strings.ContainsAny(alias, " \t") || strings.HasPrefix(alias, "@") || strings.HasSuffix(alias, "@")) {
		s.accountAgain(w, r, se, a, http.StatusBadRequest, &problem{"Give a full address, like firstname@domain.", ""}, nil)
		return
	}
	action, soap := "account.alias.add", "AddAccountAlias"
	if !add {
		action, soap = "account.alias.remove", "RemoveAccountAlias"
	}
	act, err := s.begin(r, se, action, []string{soap}, &Target{Type: "account", ID: a.ID, Name: a.Name}, nil)
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	if add {
		err = s.dir.AddAlias(ctx, a.ID, alias)
	} else {
		err = s.dir.RemoveAlias(ctx, a.ID, alias)
	}
	act.End(err, map[string]any{"alias": alias})
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.accountAgain(w, r, se, a, status, pb, nil)
		}
		return
	}
	message := lang(r).Tf("Alias %s added.", alias)
	if !add {
		message = lang(r).Tf("Alias %s removed.", alias)
	}
	s.done(w, r, se, message, s.prefix+"/comptes/"+url.PathEscape(a.Name))
}

// --- Classes of service ---

func cosFields() []field {
	return []field{
		{"description", "description", text, nil},
		{"quota", "zimbraMailQuota", megabytes, nil},
		{"longueurmin", "zimbraPasswordMinLength", integer, nil},
		{"agemax", "zimbraPasswordMaxAge", integer, nil},
		{"verrouillage", "zimbraPasswordLockoutEnabled", boolean, nil},
		{"agenda", "zimbraFeatureCalendarEnabled", boolean, nil},
		{"contacts", "zimbraFeatureContactsEnabled", boolean, nil},
		{"porte-documents", "zimbraFeatureBriefcasesEnabled", boolean, nil},
		{"taches", "zimbraFeatureTasksEnabled", boolean, nil},
		{"activesync", mobileSync, boolean, nil},
		{"ews", ewsEnabled, boolean, nil},
		{"2fa-disponible", "zimbraFeatureTwoFactorAuthAvailable", boolean, nil},
		{"2fa-exigee", "zimbraFeatureTwoFactorAuthRequired", boolean, nil},
		{"app-passwords", tfAppPass, boolean, nil},
		{"corbeille", "zimbraDumpsterEnabled", boolean, nil},
		{"corbeille-duree", "zimbraMailDumpsterLifetime", lifetime, nil},
	}
}

// cosGuarded: the password policy, the second factor and ActiveSync of a class of service.
// Weakening them for a whole class must not pass without the code, nor opening an access by
// password to all its accounts: a change goes through the second confirmation, as the security
// settings of the global configuration do.
var cosGuarded = map[string]string{
	"zimbraPasswordMinLength": i18n.Mark("minimum length of the password"), "zimbraPasswordMaxAge": i18n.Mark("life of the password"),
	"zimbraPasswordLockoutEnabled":        i18n.Mark("lockout after failures"),
	"zimbraFeatureTwoFactorAuthAvailable": i18n.Mark("two-factor authentication offered"), "zimbraFeatureTwoFactorAuthRequired": i18n.Mark("two-factor authentication required"),
	mobileSync: "ActiveSync", ewsEnabled: "Exchange (EWS)",
}

// cosGuardedChanges says the guarded changes, as the confirmation summarises them.
func cosGuardedChanges(l *i18n.Lang, cur, changes admin.Attrs) []string {
	var out []string
	for _, attr := range slices.Sorted(maps.Keys(changes)) {
		label, ok := cosGuarded[attr]
		if attr == tfAppPass {
			label, ok = i18n.Mark("application passwords"), true // translated below with the others, by l.T(label)
		}
		if !ok {
			continue
		}
		word := func(v string) string {
			switch v {
			case "":
				return l.T("not set")
			case "TRUE":
				return l.T("yes")
			case "FALSE":
				return l.T("no")
			}
			return v
		}
		out = append(out, l.Tf("%s: %s → %s", l.T(label), word(cur.Get(attr)), word(changes.Get(attr))))
	}
	return out
}

// cosFormFields: the fields of the class's form, the only ones the confirmation carries.
func cosFormFields() []string {
	out := []string{"champs"}
	for _, f := range cosFields() {
		out = append(out, f.form)
	}
	return out
}

type cosListView struct {
	COS     []admin.COS
	CanCopy bool
	Source  string
	Name    string
}

func (s *Server) cosListPage(w http.ResponseWriter, r *http.Request, se *session) {
	cos, err := s.dir.AllCOS(r.Context())
	if err != nil {
		s.notFound(w, r, se, "cos", err)
		return
	}
	rg := s.rights(r.Context(), se, admin.TargetGlobal, "")
	s.render(w, r, se, http.StatusOK, "cos-liste", page{Section: "cos", Title: "Classes of service",
		Data: cosListView{COS: cos, CanCopy: rg.Can("createCos"), Source: "default"}})
}

func (s *Server) copyCOS(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	cos, _ := s.dir.AllCOS(ctx)
	v := cosListView{COS: cos, CanCopy: true, Source: r.PostFormValue("source"),
		Name: strings.ToLower(strings.TrimSpace(r.PostFormValue("nom")))}
	again := func(status int, pb *problem) {
		s.render(w, r, se, status, "cos-liste", page{Section: "cos", Title: "Classes of service", Problem: pb, Data: v})
	}
	if v.Name == "" || !slices.ContainsFunc(cos, func(c admin.COS) bool { return c.Name == v.Source }) {
		again(http.StatusBadRequest, &problem{"Choose the class to copy, and the name of the new one.", ""})
		return
	}
	act, err := s.begin(r, se, "cos.copy", []string{"CopyCos"}, &Target{Type: "cos", Name: v.Name}, nil)
	if err != nil {
		s.auditDown(w, r, se, "cos", err)
		return
	}
	c, err := s.dir.CopyCOS(ctx, v.Source, v.Name)
	if c != nil {
		act.base.Target.ID = c.ID
		act.End(nil, map[string]any{"source": v.Source})
	} else {
		act.End(err, nil)
	}
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			again(status, pb)
		}
		return
	}
	s.done(w, r, se, lang(r).Tf("Class %s created, a copy of %s.", c.Name, v.Source), s.prefix+"/cos/"+url.PathEscape(c.Name))
}

type cosView struct {
	COS    *admin.COS
	Rights admin.Rights
	// MCPKind is the kind of credential the gateway gives its new accesses, "" when not known: the help of the application passwords
	// speaks of the MCP only for a gateway that makes its accesses with one.
	EWSOffered bool // Exchange is offered on this server: the case of the setting is there, or the class already has it open
	MCPKind    string
}

func (s *Server) cosPage(w http.ResponseWriter, r *http.Request, se *session) {
	c, err := s.dir.COS(r.Context(), r.PathValue("cos"))
	if err != nil {
		s.notFound(w, r, se, "cos", err)
		return
	}
	s.render(w, r, se, http.StatusOK, "cos", page{Section: "cos", Title: c.Name,
		Data: cosView{COS: c, Rights: s.rights(r.Context(), se, admin.TargetCOS, c.Name), MCPKind: s.mcpKind(r, se), EWSOffered: s.ewsOffered()}})
}

func (s *Server) modifyCOS(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	c, err := s.dir.COS(ctx, r.PathValue("cos"))
	if err != nil {
		s.notFound(w, r, se, "cos", err)
		return
	}
	v := cosView{COS: c, Rights: s.rights(ctx, se, admin.TargetCOS, c.Name)}
	var input admin.Attrs
	again := func(status int, pb *problem) {
		if fresh, err := s.dir.COS(ctx, c.Name); err == nil {
			v.COS = fresh
		}
		if input != nil {
			shown := *v.COS
			shown.Attrs = typed(v.COS.Attrs, input)
			v.COS = &shown
		}
		s.render(w, r, se, status, "cos", page{Section: "cos", Title: c.Name, Problem: pb, Data: v})
	}
	fields := cosFields()
	next, names, err := fromForm(r, fields, v.Rights)
	if err != nil {
		again(http.StatusBadRequest, &problem{err.Error(), ""})
		return
	}
	changes := changesFrom(c.Attrs, next, names, fields)
	target := s.prefix + "/cos/" + url.PathEscape(c.Name)
	if len(changes) == 0 {
		s.done(w, r, se, "Nothing to save.", target)
		return
	}
	if guarded := cosGuardedChanges(lang(r), c.Attrs, changes); len(guarded) > 0 {
		summary := lang(r).Tf("Change the class of service %s: %s.", c.Name, strings.Join(guarded, ", "))
		if !s.secondConfirmation(w, r, se, confirmable{Section: "cos", Back: target, Fields: cosFormFields()}, summary) {
			return
		}
	}
	act, err := s.begin(r, se, "cos.modify", []string{"ModifyCos"}, &Target{Type: "cos", ID: c.ID, Name: c.Name}, before(c.Attrs, changes))
	if err != nil {
		s.auditDown(w, r, se, "cos", err)
		return
	}
	nc, err := s.dir.ModifyCOS(ctx, c.ID, changes)
	act.End(err, after(nc, changes))
	if err != nil {
		input = next
		if status, pb, ok := s.fail(w, r, se, err); ok {
			again(status, pb)
		}
		return
	}
	s.done(w, r, se, "Class of service saved.", target)
}

// --- Template functions ---

func (s *Server) funcs(l *i18n.Lang) template.FuncMap {
	return template.FuncMap{
		"p":      func(path string) string { return s.prefix + path },
		"marque": marque.HTML,
		// The words of the Let's Encrypt pages that depend on a value: a window, an environment.
		"windowWords": func(w acmeadmin.Window) string { return windowWordsIn(l, w) },
		"envWord":     func(env string) string { return envWord(l, env) },
		"carte": func(g groupView, action, csrf string) groupCard {
			return groupCard{groupView: g, Action: action, CSRF: csrf, L: l}
		},
		"volume": func(t int) string {
			switch t {
			case 1:
				return l.T("messages")
			case 2:
				return l.T("messages, secondary")
			case 10:
				return "index"
			}
			return strconv.Itoa(t)
		},
		"seg": func(v string) string { return url.PathEscape(v) },
		// motACME and empreinte: the Let's Encrypt page (letsencrypt.go).
		"motACME":   func(v string) string { return acmeWordIn(l, v) },
		"empreinte": shortPrint,
		// The agent's codes and texts, said for an administrator (letsencrypt_words.go).
		"reasonWords":  func(v string) string { return reasonWordsIn(l, v) },
		"failureWords": failureWords,
		"agentDetail":  agentDetail,
		"mo": func(bytes string) string {
			if bytes == "" {
				return ""
			}
			n, err := strconv.ParseInt(bytes, 10, 64)
			if err != nil {
				return bytes
			}
			return strconv.FormatInt(n>>20, 10)
		},
		"quota": func(bytes string) string {
			if bytes == "" {
				return l.T("by the class")
			}
			n, err := strconv.ParseInt(bytes, 10, 64)
			if err != nil {
				return bytes
			}
			if n == 0 {
				return l.T("unlimited")
			}
			if n >= 1<<30 && n%(1<<30) == 0 {
				return l.Tf("%d GB", n>>30)
			}
			return l.Tf("%d MB", n>>20)
		},
		"taille": func(n int64) string {
			switch {
			case n >= 1<<20:
				return l.Tf("%s MB", strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64))
			case n >= 1<<10:
				return l.Tf("%d KB", n>>10)
			}
			return l.Tf("%d B", n)
		},
		"tfShow": tfAuthShow,
		// fraicheur says whether the password and a code will be asked again: n is the minutes left of the last
		// confirmation, 0 when it is over.
		"fraicheur": func(n int) string {
			if n > 0 {
				return l.Tf("Your last code is less than 5 minutes old: nothing will be asked again for %d more min.", n)
			}
			return l.T("Your password will be asked again, and a code if your account has a second factor.")
		},
		"heure": func(t time.Time) string {
			if t.IsZero() {
				return ""
			}
			return t.Local().Format("02/01/2006 15:04")
		},
		"date": func(v string) string {
			t, err := time.Parse("20060102150405Z", v)
			if err != nil {
				return ""
			}
			return t.Local().Format("02/01/2006 15:04")
		},
		"etatLot": func(v string) string {
			return l.T(map[string]string{stWaiting: i18n.Mark("waiting"), stDone: i18n.Mark("deleted"), stRefused: i18n.Mark("refused"), stError: i18n.Mark("error"),
				stNotTried: i18n.Mark("not tried"), stGone: i18n.Mark("not found")}[v])
		},
		"qualiteAdmin": func(v string) string {
			return l.T(map[string]string{qualityGlobal: i18n.Mark("global admin"), qualityDelegated: i18n.Mark("delegated admin")}[v])
		},
		"genreEntree": func(v string) string {
			return l.T(map[string]string{admin.EntryAccount: i18n.Mark("account"), admin.EntryResource: i18n.Mark("resource"), admin.EntryGroup: i18n.Mark("list"),
				admin.EntryAlias: i18n.Mark("alias"), kindDomain: i18n.Mark("domain")}[v])
		},
		"etatCompte": func(v string) string {
			return l.T(map[string]string{"active": i18n.Mark("Active"), "locked": i18n.Mark("Locked"), "closed": i18n.Mark("Closed"), "maintenance": i18n.Mark("Maintenance"),
				"lockout": i18n.Mark("Blocked (failures)"), "pending": i18n.Mark("Pending"), "": i18n.Mark("Active")}[v])
		},
		"etatDomaine": func(v string) string {
			return l.T(map[string]string{"active": i18n.Mark("Active"), "maintenance": i18n.Mark("Maintenance"), "locked": i18n.Mark("Locked"), "closed": i18n.Mark("Closed"),
				"suspended": i18n.Mark("Suspended"), "shutdown": i18n.Mark("Stopped"), "": i18n.Mark("Active")}[v])
		},
		"etatsCompte":  func() []string { return accountStatuses },
		"etatsDomaine": func() []string { return domainStatuses },
		"vrai":         func(a admin.Attrs, n string) bool { return a.Bool(n) },
		"champs": func(rg admin.Rights, pairs ...string) string {
			// pairs: form name, attribute, form name, attribute…
			var out []string
			for i := 0; i+1 < len(pairs); i += 2 {
				if rg.CanSet(pairs[i+1]) {
					out = append(out, pairs[i])
				}
			}
			return strings.Join(out, " ")
		},
		"plus1":  func(i int) int { return i + 1 },
		"moins1": func(i int) int { return i - 1 },
		"q": func(q string) string {
			if q == "" {
				return ""
			}
			return "&q=" + url.QueryEscape(q)
		},
	}
}
