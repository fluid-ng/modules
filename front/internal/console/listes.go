// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The distribution lists of a domain: the lists of a domain, and the page of one list. A
// role (zimbraIsAdminGroup) has its own page, /roles; a list whose flag the server keeps back is
// shown, never changed. The rights of a role reach the members of a list that belongs to it, even
// through another list (LdapProvisioning.setupGroupedEntryCacheData): the page of a list names the
// roles above it, and adding a member to such a list asks the second confirmation.

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/admin"
)

const (
	listsPerPage   = 50
	membersPerPage = 100
)

// --- The lists of a domain ---

type listsView struct {
	Domain *admin.Domain
	Rights admin.Rights // on the domain: createDistributionList
	Query  string
	Lists  admin.GroupPage
	PageNo int
	Pages  int
	// Address and Display: what the creation form sent, shown again after a refusal.
	Address string
	Display string
}

func (s *Server) listsPageView(r *http.Request, se *session, d *admin.Domain) (listsView, error) {
	ctx := r.Context()
	v := listsView{Domain: d, Rights: s.rights(ctx, se, admin.TargetDomain, d.Name), Query: strings.TrimSpace(r.URL.Query().Get("q"))}
	v.PageNo, _ = strconv.Atoi(r.URL.Query().Get("page"))
	v.PageNo = max(1, v.PageNo)
	var err error
	v.Lists, err = s.dir.Groups(ctx, d.Name, v.Query, (v.PageNo-1)*listsPerPage, listsPerPage)
	v.Pages = max(1, (v.Lists.Total+listsPerPage-1)/listsPerPage)
	return v, err
}

func (s *Server) listsPage(w http.ResponseWriter, r *http.Request, se *session) {
	d, err := s.domainFor(r.Context(), se, r.PathValue("domaine"))
	if err != nil {
		s.notFound(w, r, se, "domaines", err)
		return
	}
	v, err := s.listsPageView(r, se, d)
	if err != nil {
		s.notFound(w, r, se, "domaines", err)
		return
	}
	if r.Header.Get("HX-Request") == "true" {
		u := s.prefix + "/domaines/" + url.PathEscape(d.Name) + "/listes"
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
	s.render(w, r, se, http.StatusOK, "listes", page{Section: "domaines", Title: d.Name, Data: v})
}

// createList creates a list from the address and the display name the form gives: nothing else,
// zimbraIsAdminGroup least of all (a role is made under Administrators).
func (s *Server) createList(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	d, err := s.domainFor(ctx, se, r.PathValue("domaine"))
	if err != nil {
		s.notFound(w, r, se, "domaines", err)
		return
	}
	local := strings.ToLower(strings.TrimSpace(r.PostFormValue("adresse")))
	display := strings.TrimSpace(r.PostFormValue("nomaffiche"))
	again := func(status int, pb *problem) {
		v, err := s.listsPageView(r, se, d)
		if err != nil {
			s.notFound(w, r, se, "domaines", err)
			return
		}
		v.Address, v.Display = local, display
		s.render(w, r, se, status, "listes", page{Section: "domaines", Title: d.Name, Problem: pb, Data: v})
	}
	if local == "" || strings.ContainsAny(local, "@ \t\r\n/") {
		again(http.StatusBadRequest, &problem{"Give the part of the address before the @, without a space.", ""})
		return
	}
	attrs := admin.Attrs{}
	if display != "" {
		attrs.Set("displayName", display)
	}
	name := local + "@" + d.Name
	act, err := s.begin(r, se, "list.create", []string{"CreateDistributionList"}, &Target{Type: "dl", Name: name}, nil)
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	g, err := s.dir.CreateGroup(ctx, name, attrs)
	if g != nil {
		act.base.Target.ID = g.ID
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
	s.done(w, r, se, lang(r).Tf("List %s created.", g.Name), s.prefix+"/listes/"+url.PathEscape(g.Name))
}

// --- One list ---

type listView struct {
	Group  *admin.Group // with one page of its members
	Domain string
	Rights admin.Rights // on the list
	// Unsure: the session cannot tell whether the group is a role (the server keeps
	// zimbraIsAdminGroup back, or the rights say it may not read it); the console changes nothing.
	Unsure bool
	// Roles: the roles the list belongs to, even through another list, and the groups that may be
	// one (Unsure). Their rights reach every member of the list.
	Roles      []admin.Membership
	RolesError *problem
	// Nested: the members of this page that are lists. NestedError: the console could not tell.
	Nested      map[string]bool
	NestedError *problem
	PageNo      int
	Pages       int
	// Senders: who can write to the list.
	Senders sendersView
}

// Editable: the page offers the gestures; a group that may be a role, or a dynamic group, has none.
func (v listView) Editable() bool { return !v.Unsure && !v.Group.Dynamic && !v.Group.AdminGroup() }

// flagHidden tells whether the session cannot read zimbraIsAdminGroup on the group: the server kept
// it back (pd), or, for an administrator who is not global, the rights are unknown or do not cover
// it. Such a group may be a role, as adminAccount asks for an account.
func flagHidden(se *session, g *admin.Group, rg admin.Rights) bool {
	if g.RoleUnknown() {
		return true
	}
	if se.who.Global {
		return false
	}
	return !rg.Known || (!rg.GetAll && !rg.Get["zimbraIsAdminGroup"])
}

// listMembers reads the page asked; beyond the last (members removed meanwhile), the last page.
func (s *Server) listMembers(r *http.Request, name string, pageNo int) (*admin.Group, int, error) {
	ctx := r.Context()
	g, err := s.dir.GroupMembers(ctx, name, (pageNo-1)*membersPerPage, membersPerPage)
	var invalid *admin.Invalid
	if pageNo > 1 && errors.As(err, &invalid) {
		if g, err = s.dir.GroupMembers(ctx, name, 0, 1); err != nil {
			return nil, 0, err
		}
		pageNo = max(1, (g.Total+membersPerPage-1)/membersPerPage)
		g, err = s.dir.GroupMembers(ctx, name, (pageNo-1)*membersPerPage, membersPerPage)
	}
	return g, pageNo, err
}

// listRoles: the roles above the list, and the groups above it that may be one.
func (s *Server) listRoles(r *http.Request, name string) ([]admin.Membership, error) {
	ms, err := s.dir.GroupMemberships(r.Context(), name)
	if err != nil {
		return nil, err
	}
	return rolesAmong(ms), nil
}

// rolesAmong: the roles among the groups above a list, and those that may be one.
func rolesAmong(ms []admin.Membership) []admin.Membership {
	var out []admin.Membership
	for _, m := range ms {
		if m.AdminGroup || m.Unsure {
			out = append(out, m)
		}
	}
	return out
}

// listPageView builds the page of a list from one page of its members. It returns false when the
// session is gone and the answer is written.
func (s *Server) listPageView(w http.ResponseWriter, r *http.Request, se *session, g *admin.Group, pageNo int) (listView, bool) {
	ctx := r.Context()
	_, dom, _ := strings.Cut(g.Name, "@")
	v := listView{Group: g, Domain: dom, Rights: s.rights(ctx, se, admin.TargetDL, g.Name), PageNo: pageNo,
		Pages: max(1, (g.Total+membersPerPage-1)/membersPerPage)}
	v.Unsure = !g.AdminGroup() && flagHidden(se, g, v.Rights)
	var ok bool
	// The groups above the list, read once: the roles among them, and the lists whose grants of
	// sendToDistList reach it.
	parents, parentsErr := s.dir.GroupMemberships(ctx, g.Name)
	if parentsErr != nil {
		if v.RolesError, ok = s.part(w, r, se, parentsErr); !ok {
			return v, false
		}
	} else {
		v.Roles = rolesAmong(parents)
	}
	if len(g.Members) > 0 {
		if among, err := s.dir.GroupsAmong(ctx, g.Members); err != nil {
			if v.NestedError, ok = s.part(w, r, se, err); !ok {
				return v, false
			}
		} else {
			v.Nested = map[string]bool{}
			for _, a := range among {
				v.Nested[a] = true
			}
		}
	}
	if v.Senders, ok = s.readSenders(w, r, se, g, parents, parentsErr); !ok {
		return v, false
	}
	if v.Senders.Problem == nil && !s.readMilter(w, r, se, &v.Senders) {
		return v, false
	}
	return v, true
}

func (s *Server) listPage(w http.ResponseWriter, r *http.Request, se *session) {
	pageNo, _ := strconv.Atoi(r.URL.Query().Get("page"))
	g, pageNo, err := s.listMembers(r, r.PathValue("liste"), max(1, pageNo))
	if err != nil {
		s.notFound(w, r, se, "domaines", err)
		return
	}
	if g.AdminGroup() {
		http.Redirect(w, r, s.prefix+"/roles/"+url.PathEscape(g.Name), http.StatusSeeOther)
		return
	}
	s.readRecord(r, se, "list.view", &Target{Type: "dl", ID: g.ID, Name: g.Name})
	v, ok := s.listPageView(w, r, se, g, pageNo)
	if !ok {
		return
	}
	s.render(w, r, se, http.StatusOK, "liste", page{Section: "domaines", Title: g.Name, Data: v})
}

// listAgain shows the page of the list again, its first page of members, with the problem.
func (s *Server) listAgain(w http.ResponseWriter, r *http.Request, se *session, name string, status int, pb *problem) {
	g, pageNo, err := s.listMembers(r, name, 1)
	if err != nil {
		s.notFound(w, r, se, "domaines", err)
		return
	}
	v, ok := s.listPageView(w, r, se, g, pageNo)
	if !ok {
		return
	}
	s.render(w, r, se, status, "liste", page{Section: "domaines", Title: g.Name, Problem: pb, Data: v})
}

// --- The gestures on a list ---

// listForPost reads again the list a form acts on, by its name, and stops, sending nothing, when it
// is a role or may be one (r1: its page is under Administrators), when it is a dynamic group (its
// members come from a query), or when it is no longer the list the page showed: the form carries
// its id, and a list deleted, created again or renamed meanwhile has another.
func (s *Server) listForPost(w http.ResponseWriter, r *http.Request, se *session) (*admin.Group, bool) {
	ctx := r.Context()
	g, err := s.dir.GroupMembers(ctx, r.PathValue("liste"), 0, 1)
	if err != nil {
		s.notFound(w, r, se, "domaines", err)
		return nil, false
	}
	if g.AdminGroup() || flagHidden(se, g, s.rights(ctx, se, admin.TargetDL, g.Name)) {
		s.render(w, r, se, http.StatusForbidden, "erreur", page{Section: "domaines", Title: "Access denied",
			Problem: &problem{"This group is a role, or may be one: the console does not change it from the page of the lists.", ""}})
		return nil, false
	}
	if g.Dynamic {
		s.listAgain(w, r, se, g.Name, http.StatusBadRequest, &problem{"Dynamic group: its members come from a query, which the console does not change.", ""})
		return nil, false
	}
	if id := r.PostFormValue("id"); id == "" || id != g.ID {
		s.listAgain(w, r, se, g.Name, http.StatusConflict, &problem{"This list changed in the meantime: nothing was done. Read the page again.", ""})
		return nil, false
	}
	return g, true
}

var listPolicies = []string{"ACCEPT", "APPROVAL", "REJECT"}

// listFields: the settings the page shows. zimbraIsAdminGroup is not among them, and never sent.
func listFields() []field {
	return []field{
		{"nomaffiche", "displayName", text, nil},
		{"description", "description", text, nil},
		{"courrier", "zimbraMailStatus", choice, []string{"enabled", "disabled"}},
		{"cacher", "zimbraHideInGal", boolean, nil},
		{"abonnement", "zimbraDistributionListSubscriptionPolicy", choice, listPolicies},
		{"desabonnement", "zimbraDistributionListUnsubscriptionPolicy", choice, listPolicies},
	}
}

func (s *Server) modifyList(w http.ResponseWriter, r *http.Request, se *session) {
	g, ok := s.listForPost(w, r, se)
	if !ok {
		return
	}
	fields := listFields()
	next, names, err := fromForm(r, fields, s.rights(r.Context(), se, admin.TargetDL, g.Name))
	if err != nil {
		s.listAgain(w, r, se, g.Name, http.StatusBadRequest, &problem{err.Error(), ""})
		return
	}
	changes := changesFrom(g.Attrs, next, names, fields)
	target := s.prefix + "/listes/" + url.PathEscape(g.Name)
	if len(changes) == 0 {
		s.done(w, r, se, "Nothing to save.", target)
		return
	}
	act, err := s.begin(r, se, "list.modify", []string{"ModifyDistributionList"}, &Target{Type: "dl", ID: g.ID, Name: g.Name}, before(g.Attrs, changes))
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	ng, err := s.dir.ModifyGroup(r.Context(), g.ID, changes)
	act.End(err, after(ng, changes))
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.listAgain(w, r, se, g.Name, status, pb)
		}
		return
	}
	s.done(w, r, se, "List saved.", target)
}

// listAddresses reads the addresses of a form, one per line (or separated by commas or spaces),
// in lower case and once each.
func listAddresses(v string) []string {
	var out []string
	for _, a := range strings.FieldsFunc(v, func(c rune) bool { return c == ',' || c == ';' || c == ' ' || c == '\t' || c == '\r' || c == '\n' }) {
		a = strings.ToLower(a)
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}

func roleNames(roles []admin.Membership) string {
	var names []string
	for _, m := range roles {
		names = append(names, m.Name)
	}
	return strings.Join(names, ", ")
}

// listMemberFields: what the confirmation carries to the gesture.
var listMemberFields = []string{"id", "membres"}

// addListMembers adds addresses, inside or outside the domain, but no list: the console does not
// nest lists. To a list that belongs to a role, or may, it asks the second confirmation first.
func (s *Server) addListMembers(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	g, ok := s.listForPost(w, r, se)
	if !ok {
		return
	}
	addrs := listAddresses(r.PostFormValue("membres"))
	if len(addrs) == 0 {
		s.listAgain(w, r, se, g.Name, http.StatusBadRequest, &problem{"Give at least one address.", ""})
		return
	}
	for _, a := range addrs {
		if !validAddress(a) {
			s.listAgain(w, r, se, g.Name, http.StatusBadRequest, &problem{lang(r).Tf("Not a valid address: %s", a), ""})
			return
		}
	}
	lists, err := s.dir.GroupsAmong(ctx, addrs)
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.listAgain(w, r, se, g.Name, status, pb)
		}
		return
	}
	if len(lists) > 0 {
		s.listAgain(w, r, se, g.Name, http.StatusBadRequest, &problem{lang(r).Tf("The console does not nest lists: %s is a list.", lists[0]), ""})
		return
	}
	roles, err := s.listRoles(r, g.Name)
	if err != nil || len(roles) > 0 {
		summary := lang(r).Tf("Add to %s: %s.", g.Name, strings.Join(addrs, ", "))
		if err != nil {
			summary += " " + lang(r).T("The console could not read the roles this list belongs to: it asks as if it belonged to one.")
		} else {
			summary += " " + lang(r).Tf("This list belongs to the roles %s: its members hold their rights, as long as they are delegated administrators.", roleNames(roles))
		}
		back := s.prefix + "/listes/" + url.PathEscape(g.Name)
		if !s.secondConfirmation(w, r, se, confirmable{Section: "domaines", Back: back, Fields: listMemberFields}, summary) {
			return
		}
	}
	act, err := s.begin(r, se, "list.member.add", []string{"AddDistributionListMember"}, &Target{Type: "dl", ID: g.ID, Name: g.Name}, nil)
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	err = s.dir.AddGroupMembers(ctx, g.ID, addrs)
	act.End(err, map[string]any{"membres": addrs})
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.listAgain(w, r, se, g.Name, status, pb)
		}
		return
	}
	s.done(w, r, se, lang(r).Tf("Members added to %s.", g.Name), s.prefix+"/listes/"+url.PathEscape(g.Name))
}

// removeListMembers removes the members ticked. A list among them was nested elsewhere: the
// console does not change nesting, and leaves it.
func (s *Server) removeListMembers(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	g, ok := s.listForPost(w, r, se)
	if !ok {
		return
	}
	var addrs []string
	for _, a := range r.PostForm["membre"] {
		if a = strings.ToLower(strings.TrimSpace(a)); a != "" && !slices.Contains(addrs, a) {
			addrs = append(addrs, a)
		}
	}
	if len(addrs) == 0 {
		s.listAgain(w, r, se, g.Name, http.StatusBadRequest, &problem{"Choose the members to remove.", ""})
		return
	}
	lists, err := s.dir.GroupsAmong(ctx, addrs)
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.listAgain(w, r, se, g.Name, status, pb)
		}
		return
	}
	if len(lists) > 0 {
		s.listAgain(w, r, se, g.Name, http.StatusBadRequest, &problem{lang(r).Tf("The console does not change the nesting of lists: %s is a list.", lists[0]), ""})
		return
	}
	act, err := s.begin(r, se, "list.member.remove", []string{"RemoveDistributionListMember"}, &Target{Type: "dl", ID: g.ID, Name: g.Name}, nil)
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	err = s.dir.RemoveGroupMembers(ctx, g.ID, addrs)
	act.End(err, map[string]any{"membres": addrs})
	if err != nil {
		// The server removes nothing when one of them is no longer a member (NO_SUCH_MEMBER,
		// LdapProvisioning.removeDistributionListMembers).
		if errors.Is(err, admin.ErrNotFound) {
			s.listAgain(w, r, se, g.Name, http.StatusNotFound, &problem{"A member to remove is no longer on the list: nothing was removed.", ""})
			return
		}
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.listAgain(w, r, se, g.Name, status, pb)
		}
		return
	}
	s.done(w, r, se, lang(r).Tf("Members removed from %s.", g.Name), s.prefix+"/listes/"+url.PathEscape(g.Name))
}

func (s *Server) addListAlias(w http.ResponseWriter, r *http.Request, se *session) {
	s.listAlias(w, r, se, true)
}

func (s *Server) removeListAlias(w http.ResponseWriter, r *http.Request, se *session) {
	s.listAlias(w, r, se, false)
}

func (s *Server) listAlias(w http.ResponseWriter, r *http.Request, se *session, add bool) {
	ctx := r.Context()
	g, ok := s.listForPost(w, r, se)
	if !ok {
		return
	}
	alias := strings.ToLower(strings.TrimSpace(r.PostFormValue("alias")))
	if !add && !slices.Contains(g.Aliases(), alias) {
		s.listAgain(w, r, se, g.Name, http.StatusNotFound, &problem{"This alias is no longer on the list.", ""})
		return
	}
	if add && !validAddress(alias) {
		s.listAgain(w, r, se, g.Name, http.StatusBadRequest, &problem{"Give a full address, like firstname@domain.", ""})
		return
	}
	action, soap := "list.alias.add", "AddDistributionListAlias"
	if !add {
		action, soap = "list.alias.remove", "RemoveDistributionListAlias"
	}
	act, err := s.begin(r, se, action, []string{soap}, &Target{Type: "dl", ID: g.ID, Name: g.Name}, nil)
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	if add {
		err = s.dir.AddGroupAlias(ctx, g.ID, alias)
	} else {
		err = s.dir.RemoveGroupAlias(ctx, g.ID, alias)
	}
	act.End(err, map[string]any{"alias": alias})
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.listAgain(w, r, se, g.Name, status, pb)
		}
		return
	}
	message := lang(r).Tf("Alias %s added.", alias)
	if !add {
		message = lang(r).Tf("Alias %s removed.", alias)
	}
	s.done(w, r, se, message, s.prefix+"/listes/"+url.PathEscape(g.Name))
}

// listOwnerFields: what the confirmation carries to the gesture.
var listOwnerFields = []string{"id", "proprietaire"}

func (s *Server) addListOwner(w http.ResponseWriter, r *http.Request, se *session) {
	s.listOwner(w, r, se, true)
}

func (s *Server) removeListOwner(w http.ResponseWriter, r *http.Request, se *session) {
	s.listOwner(w, r, se, false)
}

// listOwner gives ownDistList on the list to an account or a list (GrantRight, usr or grp), or
// takes it back. An owner holds a right: the second confirmation, always, with the roles the list
// belongs to named. The server judges whether the administrator may grant it.
func (s *Server) listOwner(w http.ResponseWriter, r *http.Request, se *session, add bool) {
	ctx := r.Context()
	g, ok := s.listForPost(w, r, se)
	if !ok {
		return
	}
	owner := strings.ToLower(strings.TrimSpace(r.PostFormValue("proprietaire")))
	back := s.prefix + "/listes/" + url.PathEscape(g.Name)
	isOwner := func(o admin.Owner) bool { return strings.EqualFold(o.Name, owner) }
	var granteeType string
	if add {
		if !validAddress(owner) {
			s.listAgain(w, r, se, g.Name, http.StatusBadRequest, &problem{"Give a full address, like firstname@domain.", ""})
			return
		}
		if slices.ContainsFunc(g.Owners, isOwner) {
			s.done(w, r, se, lang(r).Tf("%s is already an owner of %s.", owner, g.Name), back)
			return
		}
		lists, err := s.dir.GroupsAmong(ctx, []string{owner})
		if err != nil {
			if status, pb, ok := s.fail(w, r, se, err); ok {
				s.listAgain(w, r, se, g.Name, status, pb)
			}
			return
		}
		granteeType = admin.GranteeAccount
		if len(lists) > 0 {
			granteeType = admin.GranteeGroup
		}
	} else {
		i := slices.IndexFunc(g.Owners, isOwner)
		if i < 0 {
			s.listAgain(w, r, se, g.Name, http.StatusNotFound, &problem{"This owner is no longer on the list.", ""})
			return
		}
		owner, granteeType = g.Owners[i].Name, g.Owners[i].Type
	}
	summary := lang(r).Tf("Make %s an owner of %s.", owner, g.Name)
	if !add {
		summary = lang(r).Tf("Take %s off the owners of %s.", owner, g.Name)
	}
	if roles, err := s.listRoles(r, g.Name); err != nil {
		summary += " " + lang(r).T("The console could not read the roles this list belongs to.")
	} else if len(roles) > 0 {
		summary += " " + lang(r).Tf("This list belongs to the roles %s.", roleNames(roles))
	}
	if !s.secondConfirmation(w, r, se, confirmable{Section: "domaines", Back: back, Fields: listOwnerFields}, summary) {
		return
	}
	grant := admin.Grant{TargetType: admin.TargetDL, Target: g.Name, GranteeType: granteeType, Grantee: owner, Right: "ownDistList"}
	action, soap := "list.owner.add", "GrantRight"
	if !add {
		action, soap = "list.owner.remove", "RevokeRight"
	}
	act, err := s.begin(r, se, action, []string{soap}, &Target{Type: "dl", ID: g.ID, Name: g.Name}, nil)
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	if add {
		err = s.dir.GrantRight(ctx, grant)
	} else {
		err = s.dir.RevokeRight(ctx, grant)
	}
	act.End(err, map[string]any{"proprietaire": owner, "type": granteeType})
	if err != nil {
		if !add && errors.Is(err, admin.ErrNotFound) {
			s.listAgain(w, r, se, g.Name, http.StatusNotFound, &problem{"This owner is no longer on the list.", ""})
			return
		}
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.listAgain(w, r, se, g.Name, status, pb)
		}
		return
	}
	message := lang(r).Tf("%s is now an owner of %s.", owner, g.Name)
	if !add {
		message = lang(r).Tf("%s is no longer an owner of %s.", owner, g.Name)
	}
	s.done(w, r, se, message, back)
}

// listRenameFields: what the confirmation carries to the gesture.
var listRenameFields = []string{"id", "adresse", "garder"}

// renameList gives a list a new address; its id, members, owners and aliases stay
// (LdapProvisioning.renameGroup). Unless the administrator unticked it, the old address stays an
// alias: without it, mail sent to it is refused. The alias is a second gesture, with its own lines
// in the journal, as for an account (rename.go). A list that belongs to a role, or may, asks the
// second confirmation first.
func (s *Server) renameList(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	g, ok := s.listForPost(w, r, se)
	if !ok {
		return
	}
	lg := lang(r)
	name := strings.ToLower(strings.TrimSpace(r.PostFormValue("adresse")))
	keep := r.PostFormValue("garder") == "on"
	switch {
	case !validAddress(name):
		s.listAgain(w, r, se, g.Name, http.StatusBadRequest, &problem{"Give the full new address, like firstname@domain.", ""})
		return
	case name == g.Name:
		s.listAgain(w, r, se, g.Name, http.StatusBadRequest, &problem{"This is already the address of the list.", ""})
		return
	}
	if _, err := s.dir.Domain(ctx, domainPart(name)); errors.Is(err, admin.ErrNotFound) {
		s.listAgain(w, r, se, g.Name, http.StatusNotFound, &problem{lg.Tf("The domain %s does not exist: create it first.", domainPart(name)), ""})
		return
	}
	back := s.prefix + "/listes/" + url.PathEscape(g.Name)
	if roles, err := s.listRoles(r, g.Name); err != nil || len(roles) > 0 {
		summary := lg.Tf("Rename the list %s to %s.", g.Name, name) + " " + lg.T("The old address will no longer receive mail.")
		if keep {
			summary = lg.Tf("Rename the list %s to %s.", g.Name, name) + " " + lg.T("The old address stays an alias of the list.")
		}
		if err != nil {
			summary += " " + lg.T("The console could not read the roles this list belongs to: it asks as if it belonged to one.")
		} else {
			summary += " " + lg.Tf("This list belongs to the roles %s.", roleNames(roles))
		}
		if !s.secondConfirmation(w, r, se, confirmable{Section: "domaines", Back: back, Fields: listRenameFields}, summary) {
			return
		}
	}
	act, err := s.begin(r, se, "list.rename", []string{"RenameDistributionList"}, &Target{Type: "dl", ID: g.ID, Name: g.Name}, admin.Attrs{"adresse": {g.Name}})
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	ng, err := s.dir.RenameGroup(ctx, g.ID, name)
	var res map[string]any
	if err == nil {
		res = map[string]any{"adresse": ng.Name}
	}
	act.End(err, res)
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.listAgain(w, r, se, g.Name, status, pb)
		}
		return
	}
	target := s.prefix + "/listes/" + url.PathEscape(ng.Name)
	if !keep {
		s.done(w, r, se, lg.Tf("List renamed to %s. The old address, %s, no longer receives mail.", ng.Name, g.Name), target)
		return
	}
	act, err = s.begin(r, se, "list.alias.add", []string{"AddDistributionListAlias"}, &Target{Type: "dl", ID: ng.ID, Name: ng.Name}, nil)
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	err = s.dir.AddGroupAlias(ctx, ng.ID, g.Name)
	act.End(err, map[string]any{"alias": g.Name})
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			pb.Message = lg.Tf("List renamed to %s, but the old address did not become an alias: %s", ng.Name, pb.Message)
			s.listAgain(w, r, se, ng.Name, status, pb)
		}
		return
	}
	s.done(w, r, se, lg.Tf("List renamed to %s. The old address, %s, stays an alias.", ng.Name, g.Name), target)
}

// deleteList deletes a list and its aliases, with no way back: the password and a code first
// (reauthenticated). Its members stay; the groups it belonged to lose it, and the grants it held
// go (LdapProvisioning.deleteDistributionList).
func (s *Server) deleteList(w http.ResponseWriter, r *http.Request, se *session) {
	g, ok := s.listForPost(w, r, se)
	if !ok {
		return
	}
	lg := lang(r)
	aliases := g.Aliases()
	summary := lg.Tf("Delete the list %s, with no way back. Its members stay.", g.Name)
	if len(aliases) > 0 {
		summary += " " + lg.Tf("Its aliases go with it: %s.", strings.Join(aliases, ", "))
	}
	if roles, err := s.listRoles(r, g.Name); err != nil {
		summary += " " + lg.T("The console could not read the roles this list belongs to.")
	} else if len(roles) > 0 {
		summary += " " + lg.Tf("This list belongs to the roles %s.", roleNames(roles))
	}
	back := s.prefix + "/listes/" + url.PathEscape(g.Name)
	if !s.reauthenticated(w, r, se, confirmable{Section: "domaines", Back: back, Fields: []string{"id"}}, summary) {
		return
	}
	before := admin.Attrs{}
	if len(aliases) > 0 {
		before["zimbraMailAlias"] = aliases
	}
	act, err := s.begin(r, se, "list.delete", []string{"DeleteDistributionList"}, &Target{Type: "dl", ID: g.ID, Name: g.Name}, before)
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	err = s.dir.DeleteGroup(r.Context(), g.ID)
	act.End(err, nil)
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.listAgain(w, r, se, g.Name, status, pb)
		}
		return
	}
	s.done(w, r, se, lg.Tf("List %s deleted.", g.Name), s.prefix+"/domaines/"+url.PathEscape(domainPart(g.Name))+"/listes")
}
