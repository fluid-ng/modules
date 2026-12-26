// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The screen of rights (docs/admin/conception.md, § 3 and § 2.3): who holds which right on a
// target (the global grant, a domain, a class of service), and the grants and revocations. The
// server judges each of them; the console adds one requirement of its own, which only restricts: a
// second confirmation of the password and the code when the last code is more than confirmWindow
// old. Zimbra checks them as at sign-in, in two steps: with the token in hand, a code alone would
// prove nothing (service/admin/Auth.java ignores twoFactorCode with a full token).

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// confirmWindow: how long a code given to the server allows actions on rights.
const confirmWindow = 5 * time.Minute

// destroyWindow: once the password and a code were given to a confirmation, the destructive
// gestures (deleting, wiping a device) do not ask them again for this long; the sign-in does not
// open it, and using it does not lengthen it (conception § 4.3).
const destroyWindow = 15 * time.Minute

// rightChoice is a right the grant form offers, with what it allows in words.
type rightChoice struct{ Name, Label string }

// rightChoices: the usual rights of the roles of conception § 3.2, by target type: the first list of the
// form. Any other right the server declares is chosen in its catalogue (« Autre droit… »), never typed.
// A right on one attribute (set.account.…) is not offered: it comes with a role's model, and the table
// of grants shows it.
var rightChoices = map[string][]rightChoice{
	admin.TargetDomain: {
		{"domainAdminRights", i18n.Mark("Domain admin: accounts, aliases, lists, resources")},
		{"domainAdminDistributionListRights", i18n.Mark("Distribution lists")},
		{"createAccount", i18n.Mark("Create accounts")},
		{"setAccountPassword", i18n.Mark("Change passwords")},
		{"listAccount", i18n.Mark("List accounts")},
		// getAccountInfo finds an account by its name (GetAccountInfo, the harvest defence), without its
		// attributes: GetAccount needs at least one readable attribute, as getAccount gives them all.
		{"getAccountInfo", i18n.Mark("Find an account by its name (without its attributes)")},
		{"getAccount", i18n.Mark("Read the account records")},
		{"viewGrants", i18n.Mark("See the granted rights")},
	},
	admin.TargetCOS: {
		{"domainAdminCosRights", i18n.Mark("See and assign this class (domain admin)")},
		{"assignCos", i18n.Mark("Assign this class to accounts")},
		{"viewGrants", i18n.Mark("See the granted rights")},
	},
	admin.TargetGlobal: {
		{"getServerStats", i18n.Mark("Server statistics (monitoring)")},
		{"getServiceStatus", i18n.Mark("Service status (monitoring)")},
		{"listServer", i18n.Mark("List of servers (monitoring)")},
		{"domainAdminZimletRights", i18n.Mark("Zimlets of the domain admins")},
		{"viewGrants", i18n.Mark("See the granted rights")},
	},
}

// attrRightLabels: the rights on one attribute that the models grant, in words, for the table.
var attrRightLabels = map[string]string{
	"set.account.zimbraAccountStatus":      i18n.Mark("Change the status of the accounts"),
	"set.account.zimbraPasswordMustChange": i18n.Mark("Require a password change"),
}

// rightLabelIn names a right in the language l.
func rightLabelIn(l *i18n.Lang, name string) string {
	for _, list := range rightChoices {
		for _, c := range list {
			if c.Name == name {
				return l.T(c.Label)
			}
		}
	}
	if w, ok := attrRightLabels[name]; ok {
		return l.T(w)
	}
	return ""
}

// rightChoicesIn are the choices of a target type with their words in the language l.
func rightChoicesIn(l *i18n.Lang, typ string) []rightChoice {
	var out []rightChoice
	for _, c := range rightChoices[typ] {
		out = append(out, rightChoice{c.Name, l.T(c.Label)})
	}
	return out
}

// usualRight tells whether a right is in the first list for a target type.
func usualRight(targetType, name string) bool {
	return slices.ContainsFunc(rightChoices[targetType], func(c rightChoice) bool { return c.Name == name })
}

// unaccent folds a text for the search of the catalogue: lower case, without the accents of French.
var unaccent = strings.NewReplacer("à", "a", "â", "a", "ä", "a", "é", "e", "è", "e", "ê", "e", "ë", "e", "î", "i", "ï", "i",
	"ô", "o", "ö", "o", "ù", "u", "û", "u", "ü", "u", "ç", "c", "œ", "oe", "æ", "ae")

func fold(s string) string { return unaccent.Replace(strings.ToLower(s)) }

// matching keeps the rights of the catalogue whose name or description holds every word of the
// search, accents and case aside.
func matching(cat []admin.RightInfo, search string) []admin.RightInfo {
	words := strings.Fields(fold(search))
	if len(words) == 0 {
		return cat
	}
	var out []admin.RightInfo
	for _, r := range cat {
		text := fold(r.Name + " " + r.Desc)
		if !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(text, w) }) {
			out = append(out, r)
		}
	}
	return out
}

var granteeLabels = map[string]string{
	admin.GranteeAccount: i18n.Mark("account"), admin.GranteeGroup: i18n.Mark("group"), "dom": i18n.Mark("domain"), "egp": i18n.Mark("external group"),
	"all": i18n.Mark("all accounts"), "pub": i18n.Mark("public"), "gst": i18n.Mark("guest"), "key": i18n.Mark("access key"), "email": i18n.Mark("address"),
}

// granteeLabelIn names a kind of grantee in the language l.
func granteeLabelIn(l *i18n.Lang, t string) string {
	if w, ok := granteeLabels[t]; ok {
		return l.T(w)
	}
	return t
}

// rightsTarget is what a screen of rights is about.
type rightsTarget struct {
	Type    string
	Name    string
	Title   string
	Where   string // « sur le domaine x », for the sentences
	Back    string // the object's page; "" for the global grant
	Section string
	URL     string // the screen itself
}

func (s *Server) rightsTarget(l *i18n.Lang, typ, name string) (rightsTarget, bool) {
	switch typ {
	case admin.TargetGlobal:
		return rightsTarget{Type: typ, Title: l.T("Global rights"), Where: l.T("at the global level, for all the domains"),
			Section: "droits", URL: s.prefix + "/droits"}, true
	case admin.TargetDomain:
		if name == "" {
			break
		}
		back := s.prefix + "/domaines/" + url.PathEscape(name)
		return rightsTarget{Type: typ, Name: name, Title: l.Tf("Rights on %s", name), Where: l.Tf("on the domain %s", name), Back: back,
			Section: "domaines", URL: back + "/droits"}, true
	case admin.TargetCOS:
		if name == "" {
			break
		}
		back := s.prefix + "/cos/" + url.PathEscape(name)
		return rightsTarget{Type: typ, Name: name, Title: l.Tf("Rights on the class %s", name), Where: l.Tf("on the class of service %s", name),
			Back: back, Section: "cos", URL: back + "/droits"}, true
	}
	return rightsTarget{}, false
}

// grantInput is a form of rights as sent: shown again after a refusal, and carried through the
// confirmation as hidden fields. Never a password. Other is the right chosen in the server's
// catalogue, for « autre ».
type grantInput struct {
	TargetType, Target, Grantee, GranteeType, Right, Other string
	Deny, CanDelegate, SubDomain                           bool
	Search                                                 string // the search of the catalogue, from the address only
}

// grantFields are the names of those fields, the only ones the confirmation carries.
var grantFields = []string{"cible_type", "cible", "beneficiaire", "type_beneficiaire", "droit", "droit_autre", "refus",
	"delegation", "sousdomaines"}

func grantInputFrom(r *http.Request) grantInput {
	on := func(n string) bool { return r.PostFormValue(n) != "" }
	return grantInput{TargetType: r.PostFormValue("cible_type"), Target: strings.TrimSpace(r.PostFormValue("cible")),
		Grantee: strings.TrimSpace(r.PostFormValue("beneficiaire")), GranteeType: r.PostFormValue("type_beneficiaire"),
		Right: r.PostFormValue("droit"), Other: strings.TrimSpace(r.PostFormValue("droit_autre")),
		Deny: on("refus"), CanDelegate: on("delegation"), SubDomain: on("sousdomaines")}
}

var (
	rightName   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9.]{1,127}$`)
	granteeType = regexp.MustCompile(`^[a-z]{2,5}$`)
)

// toGrant checks the form. A grant goes to an administrator or an admin group only, and only a
// global administrator passes on the right to delegate (conception § 3.2). A revocation takes the
// grant as the server listed it, whoever holds it.
func (in grantInput) toGrant(l *i18n.Lang, global, granting bool) (admin.Grant, *problem) {
	right := in.Right
	if right == "autre" {
		right = in.Other
	}
	g := admin.Grant{TargetType: in.TargetType, Target: in.Target, GranteeType: in.GranteeType,
		Grantee: strings.ToLower(in.Grantee), Right: right, Deny: in.Deny, CanDelegate: in.CanDelegate, SubDomain: in.SubDomain}
	switch {
	case granting && g.GranteeType != admin.GranteeAccount && g.GranteeType != admin.GranteeGroup,
		!granting && !granteeType.MatchString(g.GranteeType):
		return g, &problem{l.T("Choose a delegated administrator or a group of administrators."), ""}
	case granting && (strings.Count(g.Grantee, "@") != 1 || strings.HasPrefix(g.Grantee, "@") || strings.HasSuffix(g.Grantee, "@") ||
		strings.ContainsAny(g.Grantee, " \t\r\n")):
		return g, &problem{l.T("Give the full address of the administrator or of the group."), ""}
	case !rightName.MatchString(right):
		return g, &problem{l.T("Choose a right from the list."), ""}
	case granting && g.CanDelegate && !global:
		return g, &problem{l.T("Only a global administrator can give the right to delegate."), ""}
	case granting && g.SubDomain:
		return g, &problem{l.T("The console grants no right on subdomains."), ""}
	}
	return g, nil
}

// describe says a grant in words, for the confirmation and the messages.
func describe(l *i18n.Lang, g admin.Grant) string {
	right := g.Right
	if w := rightLabelIn(l, g.Right); w != "" {
		right = w + " (" + g.Right + ")"
	}
	who := g.Grantee
	if who == "" {
		who = granteeLabelIn(l, g.GranteeType)
	}
	s := l.Tf("“%s” for %s", right, who)
	if g.Deny {
		s = l.Tf("the explicit refusal of %s", s)
	}
	if g.CanDelegate {
		s += l.T(", with the right to delegate it")
	}
	return s
}

// grantRow is a line of the table.
type grantRow struct {
	admin.Grant
	Label string
	Who   string
}

type rightsView struct {
	Target   rightsTarget
	Grants   []grantRow
	Choices  []rightChoice
	Delegate bool // offer the right to delegate: global administrators only
	Input    grantInput
	Fresh    int // minutes left before a confirmation is asked again; 0: it will be asked
	// TwoFactorGaps: on a domain, to a global administrator, who holds domainAdminRights without the
	// five rights of the second factor.
	TwoFactorGaps []twoFactorGap
	// Globals: on the global grant, to a global administrator, the global administrators. They hold
	// every right by their quality, none granted one by one, so the table of grants never shows them.
	// GlobalsError: what the list shows when it could not be read; the rest of the page stands.
	Globals      []adminRow
	GlobalsError *problem
	// Catalog: to a global administrator, the rights the server declares for the target type, those
	// that answer Input.Search; CatalogTotal counts them all. CatalogError: what the second list says
	// when the catalogue could not be read; the usual rights stay.
	Catalog      []admin.RightInfo
	CatalogTotal int
	CatalogError *problem
}

// msgNoCatalog: the catalogue could not be read.
var msgNoCatalog = i18n.Mark("The server's list of rights cannot be read: only the usual rights can be granted for now.")

// maxSearch bounds the search of the catalogue.
const maxSearch = 100

func (s *Server) rightsGlobal(w http.ResponseWriter, r *http.Request, se *session) {
	s.rightsShow(w, r, se, admin.TargetGlobal, "")
}

func (s *Server) rightsDomain(w http.ResponseWriter, r *http.Request, se *session) {
	s.rightsShow(w, r, se, admin.TargetDomain, r.PathValue("domaine"))
}

func (s *Server) rightsCOS(w http.ResponseWriter, r *http.Request, se *session) {
	s.rightsShow(w, r, se, admin.TargetCOS, r.PathValue("cos"))
}

// rightsShow: « ?droit=autre&chercher=… » is the search of the catalogue without JavaScript.
func (s *Server) rightsShow(w http.ResponseWriter, r *http.Request, se *session, typ, name string) {
	t, _ := s.rightsTarget(lang(r), typ, name)
	in := grantInput{GranteeType: admin.GranteeAccount, Search: searchOf(r)}
	if in.Search != "" || r.URL.Query().Get("droit") == "autre" {
		in.Right = "autre"
	}
	s.renderRights(w, r, se, t, http.StatusOK, nil, in)
}

func searchOf(r *http.Request) string {
	q := strings.TrimSpace(r.URL.Query().Get("chercher"))
	if len(q) > maxSearch {
		q = strings.ToValidUTF8(q[:maxSearch], "")
	}
	return q
}

// rightsCatalog answers the live search of the catalogue with the second list alone. It records
// nothing: the catalogue is the server's list of rights, not an entry of the directory. Without
// htmx, the search is the screen of rights itself.
func (s *Server) rightsCatalog(w http.ResponseWriter, r *http.Request, se *session) {
	q := r.URL.Query()
	t, ok := s.rightsTarget(lang(r), q.Get("cible_type"), q.Get("cible"))
	if !ok {
		http.Error(w, lang(r).T("unknown target"), http.StatusBadRequest)
		return
	}
	search := searchOf(r)
	if r.Header.Get("HX-Request") != "true" {
		http.Redirect(w, r, t.URL+"?"+url.Values{"droit": {"autre"}, "chercher": {search}}.Encode(), http.StatusSeeOther)
		return
	}
	if !se.who.Global {
		http.Error(w, lang(r).T("reserved to global administrators"), http.StatusForbidden)
		return
	}
	v := rightsView{Target: t, Input: grantInput{Right: "autre", Search: search}}
	if !s.catalog(w, r, se, &v) {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tpl.For(lang(r)).ExecuteTemplate(w, "catalogue", v); err != nil {
		s.log.Error("template", "name", "catalogue", "err", err)
	}
}

// catalog reads the server's catalogue for the second list. Its error is the list's own: the rest of
// the form stands. It returns false when the session is gone.
func (s *Server) catalog(w http.ResponseWriter, r *http.Request, se *session, v *rightsView) bool {
	cat, err := s.dir.RightCatalog(r.Context(), v.Target.Type)
	switch {
	case errors.Is(err, admin.ErrSession):
		s.expired(w, r, se)
		return false
	case err != nil:
		s.log.Warn("server rights list unreadable", "err", err)
		v.CatalogError = &problem{lang(r).T(msgNoCatalog), ""}
		return true
	}
	v.CatalogTotal = len(cat)
	v.Catalog = matching(cat, v.Input.Search)
	return true
}

// declared checks a right to grant that is not in the first list against the catalogue the server
// gives for the target type now: the form offers nothing else. It returns the problem to show, or
// false when the session is gone.
func (s *Server) declared(w http.ResponseWriter, r *http.Request, se *session, targetType, right string) (*problem, bool) {
	cat, err := s.dir.RightCatalog(r.Context(), targetType)
	switch {
	case errors.Is(err, admin.ErrSession):
		s.expired(w, r, se)
		return nil, false
	case err != nil:
		s.log.Warn("server rights list unreadable", "err", err)
		return &problem{lang(r).T(msgNoCatalog), ""}, true
	case !slices.ContainsFunc(cat, func(x admin.RightInfo) bool { return x.Name == right }):
		return &problem{lang(r).T("This right is not in the server's list."), ""}, true
	}
	return nil, true
}

func (s *Server) renderRights(w http.ResponseWriter, r *http.Request, se *session, t rightsTarget, status int, pb *problem, in grantInput) {
	grants, err := s.dir.Grants(r.Context(), t.Type, t.Name)
	if err != nil && pb != nil {
		// The answer to the action comes first: a delegated administrator may be refused the list
		// (viewGrants) as well as the grant.
		s.render(w, r, se, status, "erreur", page{Section: t.Section, Title: t.Title, Problem: pb})
		return
	}
	if err != nil {
		s.notFound(w, r, se, t.Section, err)
		return
	}
	if r.Method == http.MethodGet {
		s.readRecord(r, se, "rights.view", &Target{Type: t.Type, Name: t.Name})
	}
	slices.SortFunc(grants, func(a, b admin.Grant) int {
		return cmp.Or(strings.Compare(a.Grantee, b.Grantee), strings.Compare(a.Right, b.Right))
	})
	rows := make([]grantRow, 0, len(grants))
	for _, g := range grants {
		rows = append(rows, grantRow{Grant: g, Label: rightLabelIn(lang(r), g.Right), Who: granteeLabelIn(lang(r), g.GranteeType)})
	}
	in.TargetType, in.Target = t.Type, t.Name
	v := rightsView{Target: t, Grants: rows, Choices: rightChoicesIn(lang(r), t.Type), Delegate: se.who.Global, Input: in, Fresh: s.fresh(se)}
	if t.Type == admin.TargetDomain && se.who.Global {
		v.TwoFactorGaps = twoFactorGaps(lang(r), grants)
	}
	if t.Type == admin.TargetGlobal && se.who.Global {
		var ok bool
		if v.Globals, v.GlobalsError, ok = s.globalAdmins(w, r, se); !ok {
			return
		}
	}
	if se.who.Global && !s.catalog(w, r, se, &v) {
		return
	}
	s.render(w, r, se, status, "droits", page{Section: t.Section, Title: t.Title, Problem: pb, Data: v})
}

// globalAdmins lists the global administrators, for the screen of global rights. An error is the
// list's own (part): the grants are still shown. ok is false when the session is gone.
func (s *Server) globalAdmins(w http.ResponseWriter, r *http.Request, se *session) ([]adminRow, *problem, bool) {
	admins, err := s.dir.Admins(r.Context())
	if err != nil {
		pb, ok := s.part(w, r, se, err)
		return nil, pb, ok
	}
	var out []adminRow
	for _, a := range admins {
		if row := adminRowOf(a); row.Global {
			out = append(out, row)
		}
	}
	return out, nil, true
}

func (s *Server) grantRight(w http.ResponseWriter, r *http.Request, se *session) {
	s.changeGrant(w, r, se, true)
}

func (s *Server) revokeRight(w http.ResponseWriter, r *http.Request, se *session) {
	s.changeGrant(w, r, se, false)
}

func (s *Server) changeGrant(w http.ResponseWriter, r *http.Request, se *session, granting bool) {
	in := grantInputFrom(r)
	t, ok := s.rightsTarget(lang(r), in.TargetType, in.Target)
	if !ok {
		http.Error(w, lang(r).T("unknown target"), http.StatusBadRequest)
		return
	}
	fresh := grantInput{GranteeType: admin.GranteeAccount}
	g, pb := in.toGrant(lang(r), se.who.Global, granting)
	if pb == nil && granting && !usualRight(t.Type, g.Right) {
		var ok bool
		if pb, ok = s.declared(w, r, se, t.Type, g.Right); !ok {
			return
		}
	}
	if pb != nil {
		if !granting {
			in = fresh
		}
		s.renderRights(w, r, se, t, http.StatusBadRequest, pb, in)
		return
	}
	summary := lang(r).Tf("Grant %s, %s.", describe(lang(r), g), t.Where)
	action, soap, done := "right.grant", "GrantRight", lang(r).Tf("Granted: %s.", describe(lang(r), g))
	if !granting {
		summary = lang(r).Tf("Revoke %s, %s.", describe(lang(r), g), t.Where)
		action, soap, done = "right.revoke", "RevokeRight", lang(r).Tf("Revoked: %s.", describe(lang(r), g))
	}
	if !s.secondConfirmation(w, r, se, confirmable{Section: t.Section, Back: cmp.Or(t.URL, s.prefix+"/domaines"), Fields: grantFields}, summary) {
		return
	}
	ctx := r.Context()
	what := map[string]any{"beneficiaire": g.Grantee, "type": g.GranteeType, "droit": g.Right}
	if g.Deny {
		what["refus"] = true
	}
	if g.CanDelegate {
		what["delegation"] = true
	}
	if g.SubDomain {
		what["sous_domaines"] = true
	}
	// The intention says what is to be granted or revoked, before the server is asked.
	act, err := s.audit.Begin(Event{ID: admin.RequestID(ctx), Admin: &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated},
		Session: sessionHash(se.id), IP: se.ip, Agent: agent(r), Action: action, SOAP: []string{soap},
		Target: &Target{Type: t.Type, Name: t.Name}, After: what})
	if err != nil {
		s.auditDown(w, r, se, t.Section, err)
		return
	}
	if granting {
		err = s.dir.GrantRight(ctx, g)
	} else {
		err = s.dir.RevokeRight(ctx, g)
	}
	act.End(err, what)
	if err != nil {
		if !granting {
			in = fresh
		}
		if !granting && errors.Is(err, admin.ErrNotFound) {
			s.renderRights(w, r, se, t, http.StatusNotFound, &problem{lang(r).T("This right is no longer granted: the list changed in the meantime."), ""}, in)
			return
		}
		if pb := grantRefusal(lang(r), err); pb != nil {
			s.renderRights(w, r, se, t, http.StatusBadRequest, pb, in)
			return
		}
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.renderRights(w, r, se, t, status, pb, in)
		}
		return
	}
	s.done(w, r, se, done, t.URL)
}

// grantRefusal puts the usual refusals of RightCommand (zm-mailbox, accesscontrol) in words; the
// server's own wording stays as the detail. nil for any other error.
func grantRefusal(l *i18n.Lang, err error) *problem {
	var inv *admin.Invalid
	if !errors.As(err, &inv) {
		return nil
	}
	var message string
	switch r := inv.Reason; {
	case inv.Code == "account.NO_SUCH_RIGHT":
		message = l.T("This right does not exist: check its name, capitals included.")
	case strings.Contains(r, "must be a delegated admin account or admin group"):
		message = l.T("The grantee must be a delegated administrator or a group of administrators: an ordinary account, or a global administrator, receives no administration right.")
	case strings.Contains(r, "cannot be granted on a"):
		message = l.T("This right cannot be granted here: it applies to another type of object.")
	case strings.Contains(r, "cannot find grantee"):
		message = l.T("Grantee not found: check the address, and whether it is an account or a group.")
	default:
		return nil
	}
	return &problem{message, inv.Reason}
}

// --- Second confirmation ---

// confirmable is an action that asks for the second confirmation: an action on rights, or on who is
// an administrator.
type confirmable struct {
	Section string
	Back    string   // where « Annuler » goes
	Fields  []string // the action's own form fields, carried through the confirmation
	Always  bool     // a destructive gesture: its own window, that the sign-in does not open (reauthenticated)
	// Wait: for an action that takes a while, what the confirmation says is under way once sent.
	Wait string
	// Steps: where the steps of the action are read while it runs, when it has some.
	Steps string
}

// fresh: the minutes left before a confirmation is asked again; 0 when it will be asked.
func (s *Server) fresh(se *session) int {
	s.mu.Lock()
	left := confirmWindow - s.now().Sub(se.confirmed)
	s.mu.Unlock()
	if left <= 0 {
		return 0
	}
	return int(left.Minutes()) + 1
}

// confirmView is the form asked before such an action. It carries the action's own fields as
// hidden inputs: never the password, which the console does not keep.
type confirmView struct {
	Action   string
	Always   bool
	Summary  string
	Account  string
	Back     string
	Error    string
	DemoCode string
	Fields   [][2]string
	Wait     string
	Steps    string
}

// secondConfirmation tells whether the action may go on. When the last code is too old, or when
// a confirmation was just sent, it asks the server, and answers itself when it must ask again.
func (s *Server) secondConfirmation(w http.ResponseWriter, r *http.Request, se *session, c confirmable, summary string) bool {
	if r.PostFormValue("confirmer") == "" {
		s.mu.Lock()
		fresh := s.now().Sub(se.confirmed) <= confirmWindow
		s.mu.Unlock()
		if fresh {
			return true
		}
		s.renderConfirm(w, r, se, c, http.StatusOK, summary, "")
		return false
	}
	status, message := s.reconfirm(r, se)
	if status == 0 {
		return true
	}
	s.renderConfirm(w, r, se, c, status, summary, message)
	return false
}

// reauthenticated asks the password and a code before what cannot be undone: deleting, wiping a
// device. Given to a confirmation less than destroyWindow ago, they are not asked again; the code of
// the sign-in does not count. The action goes on in the request that brings the code.
func (s *Server) reauthenticated(w http.ResponseWriter, r *http.Request, se *session, c confirmable, summary string) bool {
	c.Always = true
	if r.PostFormValue("confirmer") == "" {
		s.mu.Lock()
		open := !se.reauth.IsZero() && s.now().Sub(se.reauth) <= destroyWindow
		s.mu.Unlock()
		if open {
			return true
		}
		s.renderConfirm(w, r, se, c, http.StatusOK, summary, "")
		return false
	}
	status, message := s.reconfirm(r, se)
	if status == 0 {
		return true
	}
	s.renderConfirm(w, r, se, c, status, summary, message)
	return false
}

func (s *Server) renderConfirm(w http.ResponseWriter, r *http.Request, se *session, c confirmable, status int, summary, message string) {
	// Every value of a field, in order: the names of a Let's Encrypt order come as several boxes.
	var fields [][2]string
	for _, n := range c.Fields {
		_ = r.PostFormValue(n)
		for _, v := range r.PostForm[n] {
			if v != "" {
				fields = append(fields, [2]string{n, v})
			}
		}
	}
	s.render(w, r, se, status, "confirmer", page{Section: c.Section, Title: "Confirm", Data: confirmView{
		Action: r.URL.Path, Always: c.Always, Summary: summary, Account: se.who.Name, Back: c.Back, Error: message,
		DemoCode: s.demoCode(), Fields: fields, Wait: c.Wait, Steps: c.Steps}})
}

// reconfirm signs the administrator in again, in two steps, then lets go of the new token: only
// the result counts. It returns 0 when the server accepted the password and the code of the very
// account of the session, or the status and the message to show.
func (s *Server) reconfirm(r *http.Request, se *session) (int, string) {
	password := r.PostFormValue("motdepasse")
	code := strings.Join(strings.Fields(r.PostFormValue("code")), "")
	if password == "" || code == "" && s.requireSecondFactor {
		return http.StatusBadRequest, lang(r).T("Give your password, and the code if your account has a second factor.")
	}
	name := se.who.Name
	addr := s.clientAddr(r)
	if wait := s.logins.Reserve(addr, name); wait > 0 {
		s.confirmRecord(r, se, "refuse", "too many attempts")
		return http.StatusTooManyRequests, lang(r).Tf("Too many attempts. Try again in %d minutes.", int(wait.Minutes())+1)
	}
	ctx := r.Context()
	token, err := s.dir.Login(ctx, name, password)
	var second *admin.SecondFactor
	switch {
	case err == nil && !s.requireSecondFactor:
		// No second factor on this account, and the console does not require one: the password is the proof.
		return s.confirmed(r, se, ctx, addr, name, token, true)
	case err == nil:
		// The account has no second factor any more: the server opened a session on the password.
		s.dir.Logout(ctx, token)
		s.confirmRecord(r, se, "refuse", "no second factor")
		return http.StatusForbidden, lang(r).T(msgNoSecond)
	case errors.As(err, &second):
		if code == "" {
			s.logins.Release(addr, name) // asked, not tried
			return http.StatusBadRequest, lang(r).T("Give your password, and the code if your account has a second factor.")
		}
	case errors.Is(err, admin.ErrCredentials):
		s.confirmRecord(r, se, "refuse", "password refused")
		return http.StatusUnauthorized, lang(r).T("Wrong password or code.")
	case errors.Is(err, admin.ErrPasswordExpired):
		s.confirmRecord(r, se, "refuse", "password expired")
		return http.StatusForbidden, lang(r).T(msgExpired)
	default:
		s.logins.Release(addr, name)
		s.log.Warn("confirmation failed", "err", err)
		return http.StatusBadGateway, lang(r).T(msgUnreachable)
	}
	full, err := s.dir.LoginCode(ctx, name, second.Token, code)
	switch {
	case errors.Is(err, admin.ErrCredentials), errors.Is(err, admin.ErrSession):
		s.confirmRecord(r, se, "refuse", "code refused")
		return http.StatusUnauthorized, lang(r).T("Wrong password or code.")
	case err != nil:
		s.logins.Release(addr, name)
		s.log.Warn("confirmation failed", "err", err)
		return http.StatusBadGateway, lang(r).T(msgUnreachable)
	}
	return s.confirmed(r, se, ctx, addr, name, full, false)
}

// confirmed ends a confirmation Zimbra accepted: the token it opened is let go, only the account counts, and it must be the
// session's own. passwordOnly: no code was given (the account has none, and the console does not require one): then the
// account must be known not to be a technical one, as at sign-in.
func (s *Server) confirmed(r *http.Request, se *session, ctx context.Context, addr netip.Addr, name, token string, passwordOnly bool) (int, string) {
	who, err := s.dir.Whoami(admin.WithToken(ctx, token))
	s.dir.Logout(ctx, token)
	if err != nil {
		s.log.Warn("confirmation: identity not found", "err", err)
		return http.StatusBadGateway, lang(r).T(msgUnreachable)
	}
	if who.ID != se.who.ID {
		s.confirmRecord(r, se, "refuse", "other account: "+who.Name)
		return http.StatusForbidden, lang(r).T("This is not the account of the session.")
	}
	if passwordOnly && (who.System || !who.SystemRead) {
		s.confirmRecord(r, se, "refuse", "without a second factor, system attribute unread or true")
		if who.System {
			return http.StatusForbidden, lang(r).T(msgSystem)
		}
		return http.StatusForbidden, lang(r).T(msgUnreadAttr)
	}
	s.logins.Succeeded(addr, name)
	s.mu.Lock()
	se.confirmed = s.now()
	se.reauth = se.confirmed
	s.mu.Unlock()
	s.confirmRecord(r, se, "ok", signInDetail(passwordOnly))
	return 0, ""
}

func (s *Server) confirmRecord(r *http.Request, se *session, result, why string) {
	if err := s.audit.Record(Event{ID: admin.RequestID(r.Context()), Admin: &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated},
		Session: sessionHash(se.id), IP: se.ip, Agent: agent(r), Action: "confirmation", Result: result, Detail: why}); err != nil {
		s.log.Error("audit journal", "err", err)
	}
}
