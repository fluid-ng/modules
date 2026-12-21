// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// Roles (docs/admin/conception.md, § 3.2): giving a role is adding an account to an admin group,
// taking it away is removing it; creating a role is creating the group, marked zimbraIsAdminGroup,
// then granting it the rights of one of the roles of the conception. Each goes through the second
// confirmation, as an action on rights does: a role carries rights. The server judges each request.

import (
	"cmp"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// memberFields and roleFields are the fields of the forms, the only ones the confirmation carries.
var (
	memberFields = []string{"role", "membre", "retour"}
	roleFields   = []string{"adresse", "nom", "description", "modele", "domaine"}
)

// modelGrant is a right of a role model, on the global grant or on the role's domain.
type modelGrant struct{ TargetType, Right string }

// roleModel is one of the roles of conception § 3.2, as rights to grant to a new role.
type roleModel struct {
	Name, Label string
	Grants      []modelGrant
}

// roleModels: the queues (mailQueueRights, on the servers) stay apart, as the conception says; the
// classes of service of a domain administrator are granted afterwards, on each class.
var roleModels = []roleModel{
	{"aucun", i18n.Mark("No right for now"), nil},
	{"admin-domaine", i18n.Mark("Domain admin"), []modelGrant{{admin.TargetDomain, "domainAdminRights"}, {admin.TargetGlobal, "domainAdminZimletRights"},
		{admin.TargetDomain, "set.account.zimbraTwoFactorAuthEnabled"}, {admin.TargetDomain, "set.account.zimbraTwoFactorAuthSecret"},
		{admin.TargetDomain, "set.account.zimbraTwoFactorAuthScratchCodes"}, {admin.TargetDomain, "set.account.zimbraAppSpecificPassword"},
		{admin.TargetDomain, "set.account.zimbraTwoFactorAuthTrustedDevices"}}},
	{"assistance", i18n.Mark("Support"), []modelGrant{{admin.TargetDomain, "setAccountPassword"}, {admin.TargetDomain, "listAccount"},
		{admin.TargetDomain, "getAccountInfo"}, {admin.TargetDomain, "set.account.zimbraAccountStatus"},
		{admin.TargetDomain, "set.account.zimbraPasswordMustChange"}}},
	{"listes", i18n.Mark("Lists"), []modelGrant{{admin.TargetDomain, "domainAdminDistributionListRights"}}},
	{"supervision", i18n.Mark("Monitoring"), []modelGrant{{admin.TargetGlobal, "getServerStats"}, {admin.TargetGlobal, "getServiceStatus"},
		{admin.TargetGlobal, "listServer"}}},
}

// roleModelsIn are the models with their names in the language l.
func roleModelsIn(l *i18n.Lang) []roleModel {
	out := slices.Clone(roleModels)
	for i := range out {
		out[i].Label = l.T(out[i].Label)
	}
	return out
}

func roleModelNamed(name string) (roleModel, bool) {
	i := slices.IndexFunc(roleModels, func(m roleModel) bool { return m.Name == name })
	if i < 0 {
		return roleModel{}, false
	}
	return roleModels[i], true
}

// Rights says the model's rights in short, for the form.
func (m roleModel) Rights() string { return m.RightsIn(i18n.Choose("fr")) }

// RightsIn is Rights in the language l.
func (m roleModel) RightsIn(l *i18n.Lang) string {
	var out []string
	for _, g := range m.Grants {
		where := l.T("the domain")
		if g.TargetType == admin.TargetGlobal {
			where = l.T("global")
		}
		out = append(out, g.Right+" ("+where+")")
	}
	return strings.Join(out, ", ")
}

// validAddress: one @, something on each side, no space.
func validAddress(a string) bool {
	return strings.Count(a, "@") == 1 && !strings.HasPrefix(a, "@") && !strings.HasSuffix(a, "@") && !strings.ContainsAny(a, " \t\r\n/")
}

func domainPart(a string) string {
	_, d, _ := strings.Cut(a, "@")
	return d
}

// --- Creating a role ---

type roleInput struct{ Address, Display, Description, Model, Domain string }

func roleInputFrom(r *http.Request) roleInput {
	return roleInput{Address: strings.ToLower(strings.TrimSpace(r.PostFormValue("adresse"))), Display: strings.TrimSpace(r.PostFormValue("nom")),
		Description: strings.TrimSpace(r.PostFormValue("description")), Model: r.PostFormValue("modele"),
		Domain: strings.ToLower(strings.TrimSpace(r.PostFormValue("domaine")))}
}

type newRoleView struct {
	Input  roleInput
	Models []roleModel
	Fresh  int
}

func (s *Server) newRolePage(w http.ResponseWriter, r *http.Request, se *session) {
	s.renderNewRole(w, r, se, http.StatusOK, nil, roleInput{Model: "aucun"})
}

func (s *Server) renderNewRole(w http.ResponseWriter, r *http.Request, se *session, status int, pb *problem, in roleInput) {
	s.render(w, r, se, status, "nouveau-role", page{Section: "administrateurs", Title: "New role", Problem: pb,
		Data: newRoleView{Input: in, Models: roleModelsIn(lang(r)), Fresh: s.fresh(se)}})
}

// roleAttrs: a role is an admin group, hidden from the address book, that receives no mail.
func (in roleInput) attrs() admin.Attrs {
	a := admin.Attrs{"zimbraIsAdminGroup": {"TRUE"}, "zimbraHideInGal": {"TRUE"}, "zimbraMailStatus": {"disabled"}}
	if in.Display != "" {
		a.Set("displayName", in.Display)
	}
	if in.Description != "" {
		a.Set("description", in.Description)
	}
	return a
}

func (s *Server) createRole(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	in := roleInputFrom(r)
	again := func(status int, pb *problem) { s.renderNewRole(w, r, se, status, pb, in) }
	m, ok := roleModelNamed(in.Model)
	switch {
	case !validAddress(in.Address):
		again(http.StatusBadRequest, &problem{lang(r).T("Give the full address of the role, for example support@domain."), ""})
		return
	case !ok:
		again(http.StatusBadRequest, &problem{lang(r).T("Choose a model of rights."), ""})
		return
	}
	domain := cmp.Or(in.Domain, domainPart(in.Address))
	var grants []admin.Grant
	for _, mg := range m.Grants {
		g := admin.Grant{TargetType: mg.TargetType, GranteeType: admin.GranteeGroup, Grantee: in.Address, Right: mg.Right}
		if mg.TargetType == admin.TargetDomain {
			g.Target = domain
		}
		grants = append(grants, g)
	}
	// The domain of the rights is read before anything is created: a role without its rights is
	// worth avoiding.
	if slices.ContainsFunc(grants, func(g admin.Grant) bool { return g.TargetType == admin.TargetDomain }) {
		if _, err := s.dir.Domain(ctx, domain); err != nil {
			if errors.Is(err, admin.ErrNotFound) {
				again(http.StatusBadRequest, &problem{lang(r).Tf("Domain %s not found: the rights of the model apply to it.", domain), ""})
				return
			}
			if status, pb, ok := s.fail(w, r, se, err); ok {
				again(status, pb)
			}
			return
		}
	}
	summary := lang(r).Tf("Create the role %s: a group of administrators, hidden from the address book, which receives no mail", in.Address)
	if len(grants) == 0 {
		summary += lang(r).T(", with no right for now.")
	} else {
		var said []string
		for _, g := range grants {
			where := lang(r).T("at the global level")
			if g.TargetType == admin.TargetDomain {
				where = lang(r).Tf("on the domain %s", g.Target)
			}
			said = append(said, lang(r).Tf("“%s” %s", cmp.Or(rightLabelIn(lang(r), g.Right), g.Right), where))
		}
		summary += lang(r).Tf(", with %s.", strings.Join(said, ", "))
	}
	if !s.secondConfirmation(w, r, se, confirmable{Section: "administrateurs", Back: s.prefix + "/administrateurs", Fields: roleFields}, summary) {
		return
	}
	attrs := in.attrs()
	planned := masked(attrs)
	var rights []string
	for _, g := range grants {
		rights = append(rights, g.Right+"@"+cmp.Or(g.Target, "global"))
	}
	if len(rights) > 0 {
		planned["droits"] = rights
	}
	who := &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated}
	// The intention says the group and the rights to come, before the server is asked.
	act, err := s.audit.Begin(Event{ID: admin.RequestID(ctx), Admin: who, Session: sessionHash(se.id), IP: se.ip, Agent: agent(r),
		Action: "role.create", SOAP: []string{"CreateDistributionList"}, Target: &Target{Type: "dl", Name: in.Address}, After: planned})
	if err != nil {
		s.auditDown(w, r, se, "administrateurs", err)
		return
	}
	g, err := s.dir.CreateGroup(ctx, in.Address, attrs)
	if err != nil {
		act.End(err, nil)
		if errors.Is(err, admin.ErrExists) {
			again(http.StatusConflict, &problem{lang(r).T("This address is already taken, by an account, an alias or a list."), ""})
			return
		}
		if status, pb, ok := s.fail(w, r, se, err); ok {
			again(status, pb)
		}
		return
	}
	act.base.Target.ID = g.ID
	act.End(nil, masked(g.Attrs))
	page := s.prefix + "/roles/" + url.PathEscape(g.Name)
	var done []string
	for _, gr := range grants {
		what := map[string]any{"beneficiaire": gr.Grantee, "type": gr.GranteeType, "droit": gr.Right}
		ga, err := s.audit.Begin(Event{ID: admin.RequestID(ctx), Admin: who, Session: sessionHash(se.id), IP: se.ip, Agent: agent(r),
			Action: "right.grant", SOAP: []string{"GrantRight"}, Target: &Target{Type: gr.TargetType, Name: gr.Target}, After: what})
		if err != nil {
			s.auditDown(w, r, se, "administrateurs", err)
			return
		}
		err = s.dir.GrantRight(ctx, gr)
		ga.End(err, what)
		if err != nil {
			status, pb, ok := s.fail(w, r, se, err)
			if !ok {
				return
			}
			if gp := grantRefusal(lang(r), err); gp != nil {
				pb = gp
			}
			msg := lang(r).Tf("Role %s created, but the server refused “%s”: %s The following rights were not sent.", g.Name, gr.Right, pb.Message)
			if len(done) > 0 {
				msg += " " + lang(r).Tf("Granted rights: %s.", strings.Join(done, ", "))
			}
			s.renderRole(w, r, se, g.Name, status, &problem{msg, pb.Detail})
			return
		}
		done = append(done, gr.Right)
	}
	msg := lang(r).Tf("Role %s created.", g.Name)
	if len(done) > 0 {
		msg = lang(r).Tf("Role %s created, with %s.", g.Name, strings.Join(done, ", "))
	}
	s.done(w, r, se, msg, page)
}

// --- Giving and taking a role ---

func (s *Server) giveRole(w http.ResponseWriter, r *http.Request, se *session) {
	s.changeMember(w, r, se, true)
}

func (s *Server) takeRole(w http.ResponseWriter, r *http.Request, se *session) {
	s.changeMember(w, r, se, false)
}

// changeMember adds an account to a role, or removes it. The members are accounts: the console
// does not nest groups. A dynamic group takes its members from a query, which the console leaves.
func (s *Server) changeMember(w http.ResponseWriter, r *http.Request, se *session, give bool) {
	ctx := r.Context()
	role := strings.ToLower(strings.TrimSpace(r.PostFormValue("role")))
	member := strings.ToLower(strings.TrimSpace(r.PostFormValue("membre")))
	fromSheet := r.PostFormValue("retour") == "fiche" && validAddress(member)
	again := func(status int, pb *problem) {
		if fromSheet {
			s.renderAdmin(w, r, se, member, status, pb)
			return
		}
		s.renderRole(w, r, se, role, status, pb)
	}
	g, err := s.dir.Group(ctx, role)
	if err != nil {
		s.notFound(w, r, se, "administrateurs", err)
		return
	}
	role = g.Name
	switch {
	case g.Dynamic:
		again(http.StatusBadRequest, &problem{lang(r).T("Dynamic group: its members come from a query, which the console does not change."), ""})
		return
	case !validAddress(member):
		again(http.StatusBadRequest, &problem{lang(r).T("Give the full address of the account."), ""})
		return
	}
	a, err := s.dir.Account(ctx, member)
	if err != nil {
		if errors.Is(err, admin.ErrNotFound) {
			fromSheet = false
			again(http.StatusNotFound, &problem{lang(r).T("No account at this address: a role is given to an account."), ""})
			return
		}
		if status, pb, ok := s.fail(w, r, se, err); ok {
			again(status, pb)
		}
		return
	}
	member = a.Name
	back := s.prefix + "/roles/" + url.PathEscape(g.Name)
	if fromSheet {
		back = s.prefix + "/administrateurs/" + url.PathEscape(a.Name)
	}
	isMember := slices.Contains(g.Members, member)
	if !g.Hidden && give == isMember {
		if give {
			s.done(w, r, se, lang(r).Tf("%s already has the role %s.", a.Name, g.Name), back)
		} else {
			s.done(w, r, se, lang(r).Tf("%s does not have the role %s.", a.Name, g.Name), back)
		}
		return
	}
	row := adminRowOf(*a)
	var summary, action, soap, done string
	if give {
		summary = lang(r).Tf("Give the role %s to %s: they will hold the rights of the role.", g.Name, a.Name)
		if !row.Global && !row.Delegated {
			summary += " " + lang(r).Tf("%s is not a delegated administrator: the role will give them nothing until they are named.", a.Name)
		}
		if !g.AdminGroup() {
			summary += " " + lang(r).Tf("%s is not marked as an administrators group: its rights are suspended.", g.Name)
		}
		action, soap, done = "role.give", "AddDistributionListMember", lang(r).Tf("%s has the role %s.", a.Name, g.Name)
	} else {
		summary = lang(r).Tf("Take the role %s away from %s: they lose the rights they held through this role.", g.Name, a.Name)
		action, soap, done = "role.remove", "RemoveDistributionListMember", lang(r).Tf("%s no longer has the role %s.", a.Name, g.Name)
	}
	if !s.secondConfirmation(w, r, se, confirmable{Section: "administrateurs", Back: back, Fields: memberFields}, summary) {
		return
	}
	var before map[string]any
	if !g.Hidden {
		before = map[string]any{"membres": g.Members}
	}
	// The intention says the member and the members before, before the server is asked.
	act, err := s.audit.Begin(Event{ID: admin.RequestID(ctx), Admin: &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated}, Session: sessionHash(se.id),
		IP: se.ip, Agent: agent(r), Action: action, SOAP: []string{soap}, Target: &Target{Type: "dl", ID: g.ID, Name: g.Name},
		Before: before, After: map[string]any{"membre": a.Name}})
	if err != nil {
		s.auditDown(w, r, se, "administrateurs", err)
		return
	}
	if give {
		err = s.dir.AddGroupMembers(ctx, g.ID, []string{a.Name})
	} else {
		err = s.dir.RemoveGroupMembers(ctx, g.ID, []string{a.Name})
	}
	result := map[string]any{"membre": a.Name}
	if err == nil {
		if ng, err := s.dir.Group(ctx, g.Name); err == nil && !ng.Hidden {
			result["membres"] = ng.Members
		}
	}
	act.End(err, result)
	if err != nil {
		if !give && errors.Is(err, admin.ErrNotFound) {
			again(http.StatusNotFound, &problem{lang(r).Tf("%s no longer has this role: the list changed in the meantime.", a.Name), ""})
			return
		}
		if status, pb, ok := s.fail(w, r, se, err); ok {
			again(status, pb)
		}
		return
	}
	s.done(w, r, se, done, back)
}
