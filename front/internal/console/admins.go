// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// Administrators and roles (docs/admin/conception.md, § 3.2, slice 2): who is an administrator, the
// roles (admin groups) and their members, the grants an administrator holds, and what the server
// would let them do on a target. Naming a delegated administrator, or taking the quality away, goes
// through the second confirmation, as an action on rights does: it opens or closes a door to the
// rights already granted. The server judges each request; the console asks only what it shows.

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// adminFields are the fields of the naming forms, the only ones the confirmation carries.
var adminFields = []string{"compte", "exiger_2fa", "retour"}

// adminRow is an administrator as the lists show them.
type adminRow struct {
	admin.Account
	Global    bool
	Delegated bool
	System    bool
	TwoFactor bool // enabled by the account
	Required  bool // required by the server
}

func adminRowOf(a admin.Account) adminRow {
	return adminRow{Account: a, Global: a.Attrs.Bool("zimbraIsAdminAccount"), Delegated: a.Attrs.Bool("zimbraIsDelegatedAdminAccount"),
		System: a.Attrs.Bool("zimbraIsSystemAccount"), TwoFactor: a.Attrs.Bool("zimbraTwoFactorAuthEnabled"),
		Required: a.Attrs.Bool("zimbraFeatureTwoFactorAuthRequired")}
}

// part turns the error of one part of a page into what that part shows; the rest of the page is
// still worth showing. ok is false when the session is gone.
func (s *Server) part(w http.ResponseWriter, r *http.Request, se *session, err error) (*problem, bool) {
	status, pb, ok := s.fail(w, r, se, err)
	if ok && status == http.StatusForbidden {
		pb.Message = lang(r).T("The server does not show you this part: you lack a right.")
	}
	return pb, ok
}

// --- The list ---

type adminsView struct {
	Admins     []adminRow
	Roles      []admin.Group
	RolesError *problem
	Require2FA bool // offer to require the second factor: global administrators only
	Input      string
	Fresh      int
}

func (s *Server) adminsPage(w http.ResponseWriter, r *http.Request, se *session) {
	s.renderAdmins(w, r, se, http.StatusOK, nil, "")
}

func (s *Server) renderAdmins(w http.ResponseWriter, r *http.Request, se *session, status int, pb *problem, input string) {
	ctx := r.Context()
	admins, err := s.dir.Admins(ctx)
	if err != nil {
		s.notFound(w, r, se, "administrateurs", err)
		return
	}
	v := adminsView{Require2FA: se.who.Global, Input: input, Fresh: s.fresh(se)}
	for _, a := range admins {
		v.Admins = append(v.Admins, adminRowOf(a))
	}
	if v.Roles, err = s.dir.AdminGroups(ctx); err != nil {
		var ok bool
		if v.RolesError, ok = s.part(w, r, se, err); !ok {
			return
		}
	}
	s.render(w, r, se, status, "administrateurs", page{Section: "administrateurs", Title: "Administrators", Problem: pb, Data: v})
}

// --- An administrator ---

// heldGrant is a grant an administrator holds, said with its target.
type heldGrant struct {
	admin.Grant
	Label     string
	Via       string // the role it comes from; "" when held directly
	Where     string
	TargetURL string // the screen of rights of the target
}

func (s *Server) heldGrants(l *i18n.Lang, grants []admin.Grant, holder string) []heldGrant {
	order := map[string]int{admin.TargetGlobal: 0, admin.TargetDomain: 1, admin.TargetCOS: 2}
	slices.SortFunc(grants, func(a, b admin.Grant) int {
		return cmp.Or(cmp.Compare(order[a.TargetType], order[b.TargetType]), strings.Compare(a.Target, b.Target),
			strings.Compare(a.Right, b.Right), strings.Compare(a.Grantee, b.Grantee))
	})
	out := make([]heldGrant, 0, len(grants))
	for _, g := range grants {
		h := heldGrant{Grant: g, Label: rightLabelIn(l, g.Right)}
		if !strings.EqualFold(g.Grantee, holder) {
			h.Via = g.Grantee
		}
		if t, ok := s.rightsTarget(l, g.TargetType, g.Target); ok {
			h.TargetURL = t.URL
		}
		switch g.TargetType {
		case admin.TargetGlobal:
			h.Where = l.T("global")
		case admin.TargetDomain:
			h.Where = l.Tf("domain %s", g.Target)
		case admin.TargetCOS:
			h.Where = l.Tf("class %s", g.Target)
		default:
			h.Where = g.TargetType + " " + g.Target
		}
		out = append(out, h)
	}
	return out
}

// effectiveView is what the server would let an administrator do on one target.
type effectiveView struct {
	Where   string
	All     bool // a global administrator: the server checks nothing
	Presets []rightChoice
	SetAll  bool
	Attrs   []string
}

func effectiveOf(l *i18n.Lang, rg admin.Rights, where string) *effectiveView {
	v := &effectiveView{Where: where, All: rg.Presets["*"], SetAll: rg.SetAll}
	for p := range rg.Presets {
		if p != "*" {
			v.Presets = append(v.Presets, rightChoice{Name: p, Label: rightLabelIn(l, p)})
		}
	}
	slices.SortFunc(v.Presets, func(a, b rightChoice) int { return strings.Compare(a.Name, b.Name) })
	for a := range rg.Set {
		v.Attrs = append(v.Attrs, a)
	}
	slices.Sort(v.Attrs)
	return v
}

type adminView struct {
	adminRow
	Self        bool
	Roles       []admin.Membership // the admin groups among the account's groups
	Lists       int                // the other groups
	Offered     []admin.Group      // the roles that can be given: those the server lists, not held yet
	RolesError  *problem
	Grants      []heldGrant
	GrantsError *problem
	EffType     string
	EffTarget   string
	Effective   *effectiveView
	EffError    *problem
	Require2FA  bool
	Fresh       int
	Exposure    *exposureView // rights beyond its domain, while others administer it
	Domains     []adminDomain // the domains it administers, read in its grants
	MoreDomains []string      // the domains a global administrator may add
	Classes     *classesView  // a delegated administrator's classes of service and quota ceiling
	Reach       *reachView
}

// classesView: the card « Classes et plafond » of a delegated administrator's sheet. The form is a
// global administrator's.
type classesView struct {
	Held    []string
	Ceiling string // in words
	Choices []classChoice
	Form    struct {
		Ceiling string
		NoLimit bool
	}
}

// adminTarget reads the target asked for the effective rights.
func adminTarget(r *http.Request) (typ, name string, asked bool) {
	q := r.URL.Query()
	typ, name = q.Get("cible_type"), strings.TrimSpace(q.Get("cible"))
	return typ, name, q.Has("cible_type")
}

func (s *Server) adminPage(w http.ResponseWriter, r *http.Request, se *session) {
	s.renderAdmin(w, r, se, r.PathValue("compte"), http.StatusOK, nil)
}

func (s *Server) renderAdmin(w http.ResponseWriter, r *http.Request, se *session, name string, status int, pb *problem) {
	ctx := r.Context()
	a, err := s.dir.Account(ctx, name)
	if err != nil {
		s.notFound(w, r, se, "administrateurs", asAbsent(err))
		return
	}
	v := adminView{adminRow: adminRowOf(*a), Self: a.ID == se.who.ID, Require2FA: se.who.Global, Fresh: s.fresh(se)}
	var ok bool
	if ms, err := s.dir.Memberships(ctx, a.Name); err != nil {
		if v.RolesError, ok = s.part(w, r, se, err); !ok {
			return
		}
	} else {
		for _, m := range ms {
			if m.AdminGroup {
				v.Roles = append(v.Roles, m)
			} else {
				v.Lists++
			}
		}
	}
	if v.RolesError == nil {
		// The roles the server lists, but the console does not ask twice: a refusal here leaves
		// only the form out.
		if roles, err := s.dir.AdminGroups(ctx); err == nil {
			for _, g := range roles {
				if !g.Dynamic && !slices.ContainsFunc(v.Roles, func(m admin.Membership) bool { return m.Name == g.Name }) {
					v.Offered = append(v.Offered, g)
				}
			}
		}
	}
	if grants, err := s.dir.GranteeGrants(ctx, admin.GranteeAccount, a.Name, true); err != nil {
		if v.GrantsError, ok = s.part(w, r, se, err); !ok {
			return
		}
	} else {
		v.Grants = s.heldGrants(lang(r), grants, a.Name)
		if !v.Global {
			v.Exposure = s.exposure(ctx, a.Name, grants)
			v.Domains = administered(grants, a.Name)
		}
		if held := classNamesOf(heldClasses(grants, a.Name)); !v.Global && (v.Delegated || len(held) > 0 || a.Attrs.Get(ceilingAttr) != "") {
			v.Classes = s.classesOf(ctx, se, a, held)
			v.Reach = newReach(lang(r), held, a.Attrs.Get(ceilingAttr))
		}
		if se.who.Global && !v.Global && !v.System {
			// A refusal here leaves only the form out, as for the roles.
			if domains, err := s.dir.Domains(ctx); err == nil {
				for _, d := range domains {
					n := strings.ToLower(d.Name)
					if !slices.ContainsFunc(v.Domains, func(x adminDomain) bool { return x.Name == n }) {
						v.MoreDomains = append(v.MoreDomains, n)
					}
				}
			}
		}
	}
	typ, target, asked := adminTarget(r)
	v.EffType, v.EffTarget = cmp.Or(typ, admin.TargetDomain), target
	if asked && !v.Global {
		t, valid := s.rightsTarget(lang(r), typ, target)
		switch {
		case !valid:
			v.EffError = &problem{lang(r).T("Choose a domain, a class of service, or the global level, and give its name."), ""}
		default:
			rg, err := s.dir.EffectiveRightsOf(ctx, a.Name, typ, target)
			if err != nil {
				if v.EffError, ok = s.part(w, r, se, err); !ok {
					return
				}
				break
			}
			v.Effective = effectiveOf(lang(r), rg, t.Where)
		}
	}
	s.readRecord(r, se, "administrator.view", &Target{Type: "account", ID: a.ID, Name: a.Name})
	s.render(w, r, se, status, "administrateur", page{Section: "administrateurs", Title: a.Name, Problem: pb, Data: v})
}

// classesOf: the card of the classes and the ceiling. A refusal to list the classes leaves only the
// form out.
func (s *Server) classesOf(ctx context.Context, se *session, a *admin.Account, held []string) *classesView {
	cur := a.Attrs.Get(ceilingAttr)
	v := &classesView{Held: held, Ceiling: ceilingWords(i18n.From(ctx), cur)}
	if !se.who.Global {
		return v
	}
	all, err := s.dir.AllCOS(ctx)
	if err != nil {
		return v
	}
	var defaults map[string][]string
	if domains, err := s.dir.Domains(ctx); err == nil {
		defaults = classDefaults(domains, all)
	}
	v.Choices = classChoices(i18n.From(ctx), all, defaults, held)
	switch n, err := strconv.ParseInt(cur, 10, 64); {
	case cur == "0":
		v.Form.NoLimit = true
	case err == nil && n > 0:
		v.Form.Ceiling = strconv.FormatInt(max(n>>20, 1), 10)
	}
	return v
}

// --- A role ---

type roleView struct {
	Group       *admin.Group
	Grants      []heldGrant
	GrantsError *problem
	Fresh       int
	Member      string // what was typed in « Donner ce rôle à », shown again after a refusal
}

func (s *Server) rolePage(w http.ResponseWriter, r *http.Request, se *session) {
	s.renderRole(w, r, se, r.PathValue("groupe"), http.StatusOK, nil)
}

func (s *Server) renderRole(w http.ResponseWriter, r *http.Request, se *session, name string, status int, pb *problem) {
	ctx := r.Context()
	g, err := s.dir.Group(ctx, name)
	if err != nil {
		s.notFound(w, r, se, "administrateurs", err)
		return
	}
	if r.Method == http.MethodGet {
		s.readRecord(r, se, "role.view", &Target{Type: "dl", ID: g.ID, Name: g.Name})
	}
	slices.Sort(g.Members)
	v := roleView{Group: g, Fresh: s.fresh(se)}
	if pb != nil && r.Method == http.MethodPost {
		v.Member = strings.TrimSpace(r.PostFormValue("membre"))
	}
	if grants, err := s.dir.GranteeGrants(ctx, admin.GranteeGroup, g.Name, false); err != nil {
		var ok bool
		if v.GrantsError, ok = s.part(w, r, se, err); !ok {
			return
		}
	} else {
		v.Grants = s.heldGrants(lang(r), grants, g.Name)
	}
	s.render(w, r, se, status, "role", page{Section: "administrateurs", Title: g.Name, Problem: pb, Data: v})
}

// --- Naming ---

func (s *Server) nameAdmin(w http.ResponseWriter, r *http.Request, se *session) {
	s.changeAdmin(w, r, se, true)
}

func (s *Server) removeAdmin(w http.ResponseWriter, r *http.Request, se *session) {
	s.changeAdmin(w, r, se, false)
}

// changeAdmin names a delegated administrator, or takes the quality away (zimbraIsDelegatedAdminAccount).
// A global administrator may also require the second factor in the same request, as conception § 2.2
// asks of every administrator account; a delegated one cannot set that attribute, and the server
// would refuse the whole request. The console never names a global administrator. Taking the quality
// away also revokes the classes of service it holds and clears its quota ceiling (delegue_classes.go):
// the classes first, each with its own audit event, then the flag and the ceiling in one request. Only a
// global administrator sets them, and only one takes them away: the gesture is refused to another while
// the account holds any, rather than leave them behind.
func (s *Server) changeAdmin(w http.ResponseWriter, r *http.Request, se *session, naming bool) {
	ctx := r.Context()
	name := strings.ToLower(strings.TrimSpace(r.PostFormValue("compte")))
	fromSheet := r.PostFormValue("retour") == "fiche"
	again := func(status int, pb *problem) {
		if fromSheet && name != "" {
			s.renderAdmin(w, r, se, name, status, pb)
			return
		}
		s.renderAdmins(w, r, se, status, pb, name)
	}
	if strings.Count(name, "@") != 1 || strings.HasPrefix(name, "@") || strings.HasSuffix(name, "@") || strings.ContainsAny(name, " \t\r\n/") {
		fromSheet = false
		again(http.StatusBadRequest, &problem{lang(r).T("Give the full address of the account."), ""})
		return
	}
	a, err := s.dir.Account(ctx, name)
	if err != nil {
		fromSheet = false
		if errors.Is(err, admin.ErrNotFound) {
			again(http.StatusNotFound, &problem{lang(r).T("No account at this address."), ""})
			return
		}
		if status, pb, ok := s.fail(w, r, se, err); ok {
			again(status, pb)
		}
		return
	}
	row := adminRowOf(*a)
	sheet := s.prefix + "/administrateurs/" + url.PathEscape(a.Name)
	changes := admin.Attrs{}
	var summary, action, done string
	var classes []admin.Grant // taking the quality away: the classes it holds, revoked first
	switch {
	case row.Global:
		again(http.StatusBadRequest, &problem{lang(r).Tf("%s is a global administrator: the console does not change this status.", a.Name), ""})
		return
	case naming && row.Delegated:
		s.done(w, r, se, lang(r).Tf("%s is already a delegated administrator.", a.Name), sheet)
		return
	case !naming && !row.Delegated:
		s.done(w, r, se, lang(r).Tf("%s is not a delegated administrator.", a.Name), sheet)
		return
	case naming:
		changes.Set("zimbraIsDelegatedAdminAccount", "TRUE")
		summary = lang(r).Tf("Name %s delegated administrator", a.Name)
		if r.PostFormValue("exiger_2fa") != "" && !row.Required {
			changes.Set("zimbraFeatureTwoFactorAuthRequired", "TRUE")
			if !a.Attrs.Bool("zimbraFeatureTwoFactorAuthAvailable") {
				changes.Set("zimbraFeatureTwoFactorAuthAvailable", "TRUE")
			}
			summary += lang(r).T(", and require their second factor")
		}
		summary += ". " + lang(r).T("They will hold no right until one is granted to them, directly or through a role.")
		if held, err := s.dir.GranteeGrants(ctx, admin.GranteeAccount, a.Name, true); err == nil {
			if e := s.exposure(ctx, a.Name, held); e != nil {
				summary += " " + lang(r).T("Warning:") + " " + e.Text()
			}
		}
		action, done = "administrator.name", lang(r).Tf("%s is a delegated administrator.", a.Name)
	default:
		onlyGlobal := &problem{lang(r).Tf("%s may hold classes of service or a quota ceiling, which only a global administrator takes away: taking away the status comes down to them, so as to leave nothing behind.", a.Name), ""}
		held, err := s.dir.GranteeGrants(ctx, admin.GranteeAccount, a.Name, false)
		var refused *admin.Refused
		switch {
		case errors.As(err, &refused) && !se.who.Global:
			// What it holds cannot be read: it may hold classes.
			again(http.StatusForbidden, onlyGlobal)
			return
		case err != nil:
			if status, pb, ok := s.fail(w, r, se, err); ok {
				again(status, pb)
			}
			return
		}
		classes = heldClasses(held, a.Name)
		ceiling := a.Attrs.Get(ceilingAttr)
		if (len(classes) > 0 || ceiling != "") && !se.who.Global {
			again(http.StatusForbidden, onlyGlobal)
			return
		}
		changes.Set("zimbraIsDelegatedAdminAccount", "FALSE")
		summary = lang(r).Tf("Take away from %s the status of delegated administrator.", a.Name)
		if len(classes) > 0 {
			summary += " " + lang(r).Tf("Revoke from them %s on %s.", rightWords(lang(r), classRight), strings.Join(classNamesOf(classes), ", "))
		}
		if ceiling != "" {
			changes[ceilingAttr] = nil
			summary += " " + lang(r).T("Remove their quota ceiling.")
		}
		summary += " " + lang(r).T("Their other rights stay granted but suspended: they come back if they are named again.")
		if a.ID == se.who.ID {
			summary += " " + lang(r).T("This is your own account: you will no longer be able to enter the console.")
		}
		action, done = "administrator.remove", lang(r).Tf("%s is no longer a delegated administrator.", a.Name)
	}
	back := sheet
	if !fromSheet {
		back = s.prefix + "/administrateurs"
	}
	if !s.secondConfirmation(w, r, se, confirmable{Section: "administrateurs", Back: back, Fields: adminFields}, summary) {
		return
	}
	if steps := classSteps(lang(r), a.Name, nil, classes, true); len(steps) > 0 {
		i, status, pb, ok := s.runSteps(w, r, se, steps, delegateInput{Account: a.Name}, a, "")
		switch {
		case !ok:
			return
		case i == 0:
			again(status, &problem{lang(r).Tf("Nothing is done: %s", pb.Message), pb.Detail})
			return
		case i > 0:
			again(status, &problem{lang(r).Tf("The removal stopped at class %d, refused: %s The classes removed before stay removed; they remain a delegated administrator.", i+1, pb.Message), pb.Detail})
			return
		}
	}
	// The intention says which flags change, before the server is asked.
	act, err := s.begin(r, se, action, []string{"ModifyAccount"}, &Target{Type: "account", ID: a.ID, Name: a.Name}, before(a.Attrs, changes))
	if err != nil {
		s.auditDown(w, r, se, "administrateurs", err)
		return
	}
	na, err := s.dir.ModifyAccount(ctx, a.ID, changes)
	act.End(err, after(na, changes))
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			again(status, pb)
		}
		return
	}
	s.done(w, r, se, done, sheet)
}
