// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// A delegated administrator in one gesture (docs/admin/console.md): an account, existing or created,
// named delegated administrator, then given for each domain chosen the role of that domain's
// administrator: reused when the domain has one, created otherwise (admin-domaine@domain) with the
// rights of the model « Admin de domaine ». The recap is the only confirmation: it always shows, says
// each step to come, and asks the password and a code of the administrator when the last code is more
// than confirmWindow old. The initial password of a new account is typed on the recap itself, and never
// travels in a hidden field; the audit says only that it is set. Each step keeps its own audit event,
// under the same request. At the first refusal everything stops, and the page says what is done and
// what is not: nothing is undone on its own. Reserved to global administrators: the gesture creates
// roles and grants a combination, which a delegated administrator could do only with canDelegate. The
// form comes in two passes: the domains, then the classes of service and the quota ceiling, filled
// after them (delegue_classes.go); the classes ticked are what the account holds after.

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

const (
	kindExisting = "existant"
	kindNew      = "nouveau"

	stepDone    = "done"
	stepRefused = "refused"
	stepNotDone = "not done"
)

// stepWords are the states of a step, said by the page in its language (the template says t of the state).
var stepWords = []string{i18n.Mark("done"), i18n.Mark("refused"), i18n.Mark("not done")}

// delegateInput is what the form says. The recap carries it in hidden fields, with the plan's sum.
type delegateInput struct {
	Kind       string // kindExisting or kindNew
	Account    string
	Display    string // a new account's
	COSID      string // a new account's; "" for the domain's
	Domains    []string
	Require2FA bool
	MustChange bool     // a new account's
	Classes    []string // the classes it may give, by name
	Ceiling    string   // its quota ceiling, in MB as typed; "" for none
	NoLimit    bool     // « sans limite », ticked by the administrator
	Seen       string   // the domains the classes and the ceiling were filled for
}

func delegateInputFrom(r *http.Request) delegateInput {
	in := delegateInput{Kind: r.PostFormValue("type_compte"), Account: strings.ToLower(strings.TrimSpace(r.PostFormValue("compte"))),
		Display: strings.TrimSpace(r.PostFormValue("nom")), COSID: r.PostFormValue("cos"),
		Require2FA: r.PostFormValue("exiger_2fa") != "", MustChange: r.PostFormValue("doitchanger") != "",
		Classes: classesFrom(r), Ceiling: strings.TrimSpace(r.PostFormValue("plafond")), NoLimit: r.PostFormValue("sans_limite") != "",
		Seen: strings.TrimSpace(r.PostFormValue("domaines_vus"))}
	for _, d := range r.PostForm["domaines"] {
		d = strings.ToLower(strings.TrimSpace(d))
		if d != "" && !slices.Contains(in.Domains, d) {
			in.Domains = append(in.Domains, d)
		}
	}
	slices.Sort(in.Domains)
	if in.Kind != kindNew {
		in.Display, in.COSID, in.MustChange = "", "", false
	}
	return in
}

// delegateStop is why the gesture cannot go on, said before anything is done.
type delegateStop struct {
	status  int
	message string
}

func (e *delegateStop) Error() string { return e.message }

// delegateStep is one step of the gesture: its audit action, and what it does, in words.
type delegateStep struct {
	Action string // account.create, administrator.name, role.create, right.grant, role.give, administrator.ceiling…
	Text   string
	State  string // once run: stepDone, stepRefused, stepNotDone

	attrs   admin.Attrs // account.create, administrator.name, administrator.ceiling, role.create
	grant   admin.Grant // right.grant
	role    string      // role.create, role.give
	roleID  string      // role.give, a reused role
	members []string    // role.give: the members before, unless hidden
	hidden  bool
	rights  []string // role.create: the rights to come, for the intention
}

type delegatePlan struct {
	account *admin.Account // nil for a new account
	steps   []delegateStep
	notes   []string
	reach   *reachView
	sum     string
}

// domainModel: the role a delegated administrator receives on each of his domains.
func domainModel() roleModel {
	m, _ := roleModelNamed("admin-domaine")
	return m
}

// modelGrants: the model's grants for a role of a domain.
func modelGrants(m roleModel, domain, role string) []admin.Grant {
	var out []admin.Grant
	for _, mg := range m.Grants {
		g := admin.Grant{TargetType: mg.TargetType, GranteeType: admin.GranteeGroup, Grantee: role, Right: mg.Right}
		if mg.TargetType == admin.TargetDomain {
			g.Target = domain
		}
		out = append(out, g)
	}
	return out
}

func grantWhere(l *i18n.Lang, g admin.Grant) string {
	switch g.TargetType {
	case admin.TargetGlobal:
		return l.T("at the global level")
	case admin.TargetDomain:
		return l.Tf("on the domain %s", g.Target)
	case admin.TargetCOS:
		return l.Tf("on the class %s", g.Target)
	}
	return strings.TrimSpace(l.T("on") + " " + g.TargetType + " " + g.Target)
}

// entryTargets: the entries of a domain, which belong to it by their address.
var entryTargets = map[string]bool{"account": true, "calresource": true, "dl": true, "group": true}

// beyondDomain: the grants of a role that make it more than an administrator of the domain, in words.
// Within the domain are a grant on the domain itself (not its subdomains), on one of its entries, and
// on the global grant the model's own rights, granted. A right the role may delegate goes beyond.
func beyondDomain(l *i18n.Lang, held []admin.Grant, domain string, m roleModel) []string {
	var out []string
	for _, g := range held {
		var within bool
		switch {
		case g.CanDelegate:
		case g.TargetType == admin.TargetDomain:
			within = strings.EqualFold(g.Target, domain) && !g.SubDomain
		case g.TargetType == admin.TargetGlobal:
			within = !g.Deny && slices.Contains(m.Grants, modelGrant{admin.TargetGlobal, g.Right})
		case entryTargets[g.TargetType]:
			within = strings.EqualFold(domainPart(g.Target), domain)
		}
		if within {
			continue
		}
		w := g.Right + " " + grantWhere(l, g)
		switch {
		case g.CanDelegate:
			w += l.T(", which they can delegate")
		case g.SubDomain:
			w += " " + l.T("and its subdomains")
		case g.Deny:
			w += " " + l.T("(refusal)")
		}
		if !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

// rightWords: a right, with what it allows when the console has words for it.
func rightWords(l *i18n.Lang, right string) string {
	if w := rightLabelIn(l, right); w != "" {
		return l.Tf("“%s” (%s)", w, right)
	}
	return l.Tf("“%s”", right)
}

func sameModelGrant(h, g admin.Grant) bool {
	return h.TargetType == g.TargetType && strings.EqualFold(h.Target, g.Target) && h.Right == g.Right
}

// delegateChanges: the flags the naming sets on the account (a nil account: one to create).
func delegateChanges(a *admin.Account, require bool) admin.Attrs {
	has := func(n string) bool { return a != nil && a.Attrs.Bool(n) }
	changes := admin.Attrs{}
	if !has("zimbraIsDelegatedAdminAccount") {
		changes.Set("zimbraIsDelegatedAdminAccount", "TRUE")
	}
	if require && !has("zimbraFeatureTwoFactorAuthRequired") {
		changes.Set("zimbraFeatureTwoFactorAuthRequired", "TRUE")
		if !has("zimbraFeatureTwoFactorAuthAvailable") {
			changes.Set("zimbraFeatureTwoFactorAuthAvailable", "TRUE")
		}
	}
	return changes
}

// planDelegate reads what the gesture would do, and asks nothing to change. It returns a
// *delegateStop when the gesture cannot go on, or the directory's error.
func (s *Server) planDelegate(ctx context.Context, in delegateInput) (*delegatePlan, error) {
	l := i18n.From(ctx)
	switch {
	case in.Kind != kindExisting && in.Kind != kindNew:
		return nil, &delegateStop{http.StatusBadRequest, l.T("Choose an existing account or a new account.")}
	case !validAddress(in.Account):
		return nil, &delegateStop{http.StatusBadRequest, l.T("Give the full address of the account.")}
	case len(in.Domains) == 0:
		return nil, &delegateStop{http.StatusBadRequest, l.T("Tick at least one domain to administer.")}
	}
	ceiling, err := ceilingFrom(l, in.Ceiling, in.NoLimit)
	if err != nil {
		return nil, err
	}
	domains, err := s.dir.Domains(ctx)
	if err != nil {
		return nil, err
	}
	all, err := s.dir.AllCOS(ctx)
	if err != nil {
		return nil, err
	}
	if err := knownClasses(l, all, in.Classes); err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, d := range domains {
		known[strings.ToLower(d.Name)] = true
	}
	for _, d := range in.Domains {
		if !known[d] {
			return nil, &delegateStop{http.StatusBadRequest, l.Tf("Domain %s not found.", d)}
		}
	}
	a, err := s.dir.Account(ctx, in.Account)
	switch {
	case err == nil && in.Kind == kindNew:
		return nil, &delegateStop{http.StatusConflict, l.T("An account already exists at this address: choose “Existing account”.")}
	case errors.Is(err, admin.ErrNotFound) && in.Kind == kindExisting:
		return nil, &delegateStop{http.StatusNotFound, l.T("No account at this address: choose “New account” to create it.")}
	case err != nil && !errors.Is(err, admin.ErrNotFound):
		return nil, err
	}
	p := &delegatePlan{}
	var held []admin.Grant // what the account will hold: today's grants, and its roles' to come
	if in.Kind == kindNew {
		if !known[domainPart(in.Account)] {
			return nil, &delegateStop{http.StatusBadRequest, l.Tf("The domain of the address, %s, does not exist: create it first.", domainPart(in.Account))}
		}
		cosName := l.T("that of the domain")
		if in.COSID != "" {
			i := slices.IndexFunc(all, func(c admin.COS) bool { return c.ID == in.COSID })
			if i < 0 {
				return nil, &delegateStop{http.StatusBadRequest, l.T("Unknown class of service.")}
			}
			cosName = all[i].Name
		}
		attrs := admin.Attrs{}
		text := l.Tf("Create the account %s", in.Account)
		if in.Display != "" {
			attrs.Set("displayName", in.Display)
			text += l.Tf(", display name “%s”", in.Display)
		}
		if in.COSID != "" {
			attrs.Set("zimbraCOSId", in.COSID)
		}
		text += l.Tf(", class of service: %s", cosName)
		if in.MustChange {
			attrs.Set("zimbraPasswordMustChange", "TRUE")
			text += l.T(", password to change at the first sign-in")
		}
		p.steps = append(p.steps, delegateStep{Action: "account.create", Text: text + ".", attrs: attrs})
	} else {
		row := adminRowOf(*a)
		switch {
		case row.Global:
			return nil, &delegateStop{http.StatusBadRequest, l.Tf("%s is a global administrator: they already hold every right, and the console does not change this status.", a.Name)}
		case row.System:
			return nil, &delegateStop{http.StatusBadRequest, l.Tf("%s is a technical account: the console does not make it a delegated administrator.", a.Name)}
		case row.Delegated:
			p.notes = append(p.notes, l.Tf("%s is already a delegated administrator: they keep the rights they hold.", a.Name))
		}
		p.account = a
		in.Account = a.Name
		if held, err = s.dir.GranteeGrants(ctx, admin.GranteeAccount, a.Name, true); err != nil {
			return nil, err
		}
	}
	if changes := delegateChanges(a, in.Require2FA); len(changes) > 0 {
		text := l.Tf("Name %s delegated administrator", in.Account)
		if changes.Get("zimbraIsDelegatedAdminAccount") == "" {
			text = l.Tf("Require the second factor of %s", in.Account)
		} else if changes.Get("zimbraFeatureTwoFactorAuthRequired") != "" {
			text += l.T(", and require their second factor")
		}
		p.steps = append(p.steps, delegateStep{Action: "administrator.name", Text: text + ".", attrs: changes})
	}
	if !in.Require2FA && (a == nil || (!a.Attrs.Bool("zimbraFeatureTwoFactorAuthRequired") && !a.Attrs.Bool("zimbraTwoFactorAuthEnabled"))) {
		if s.requireSecondFactor {
			p.notes = append(p.notes, l.T("Their second factor is not required: the console will refuse them entry until they have activated one."))
		} else {
			p.notes = append(p.notes, l.T("Their second factor is not required by the console or by the server: they enter with their password alone, until one is required of them."))
		}
	}
	m := domainModel()
	for _, d := range in.Domains {
		steps, notes, err := s.planDomain(ctx, d, in.Account, m)
		if err != nil {
			return nil, err
		}
		p.steps = append(p.steps, steps...)
		p.notes = append(p.notes, notes...)
		held = append(held, modelGrants(m, d, "admin-domaine@"+d)...)
	}
	// The form shows the classes it holds ticked: the classes ticked are what it holds after, as on its sheet.
	p.steps = append(p.steps, classSteps(l, in.Account, in.Classes, heldClasses(held, in.Account), true)...)
	if st := ceilingStep(l, a, ceiling); st != nil {
		p.steps = append(p.steps, *st)
	}
	p.notes = append(p.notes, classNotes(l, in.Classes, ceiling, classDefaults(domains, all), in.Domains)...)
	if e := s.exposure(ctx, in.Account, held); e != nil {
		p.notes = append(p.notes, l.T("Warning:")+" "+e.Text())
	}
	p.reach = newReach(l, in.Classes, ceiling)
	h := sha256.New()
	fmt.Fprintf(h, "%q %q %q %q %q %t %t %q %q\n", in.Kind, in.Account, in.Display, in.COSID, in.Domains, in.Require2FA, in.MustChange,
		in.Classes, ceiling)
	for _, st := range p.steps {
		fmt.Fprintf(h, "%q %q\n", st.Action, st.Text)
	}
	for _, n := range p.notes {
		fmt.Fprintf(h, "%q\n", n)
	}
	p.sum = hex.EncodeToString(h.Sum(nil))
	return p, nil
}

// planDomain: the steps that give the account the role of one domain. The role of the domain is a
// static admin group that holds domainAdminRights on it, granted, and nothing beyond the domain
// (beyondDomain, read on its grants and on those of the groups it belongs to). One: it is reused,
// given the model's rights it lacks. Several: admin-domaine@domain among them, or the gesture stops
// and names them. None: admin-domaine@domain is created, unless its address is taken.
func (s *Server) planDomain(ctx context.Context, domain, account string, m roleModel) ([]delegateStep, []string, error) {
	l := i18n.From(ctx)
	grants, err := s.dir.Grants(ctx, admin.TargetDomain, domain)
	if err != nil {
		return nil, nil, err
	}
	var notes []string
	var qualified []*admin.Group
	heldBy := map[string][]admin.Grant{}
	seen := map[string]bool{}
	for _, g := range grants {
		name := strings.ToLower(g.Grantee)
		if g.GranteeType != admin.GranteeGroup || g.Right != "domainAdminRights" || g.Deny || seen[name] {
			continue
		}
		seen[name] = true
		grp, err := s.dir.Group(ctx, name)
		if errors.Is(err, admin.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		switch {
		case grp.Dynamic:
			notes = append(notes, l.Tf("The group %s holds domainAdminRights on %s, but it is dynamic: its members come from a query, which the console does not change. It is not reused.", grp.Name, domain))
			continue
		case !grp.AdminGroup():
			notes = append(notes, l.Tf("The group %s holds domainAdminRights on %s, but it is not marked as an administrators group: its rights are suspended. It is not reused.", grp.Name, domain))
			continue
		}
		held, err := s.dir.GranteeGrants(ctx, admin.GranteeGroup, grp.Name, true)
		if err != nil {
			return nil, nil, err
		}
		if out := beyondDomain(l, held, domain, m); len(out) > 0 {
			notes = append(notes, l.Tf("The role %s holds domainAdminRights on %s, but also %s: it would do more than administer %s. It is not reused.", grp.Name, domain, strings.Join(out, ", "), domain))
			continue
		}
		heldBy[grp.Name] = held
		qualified = append(qualified, grp)
	}
	address := "admin-domaine@" + domain
	var role *admin.Group
	switch len(qualified) {
	case 0:
	case 1:
		role = qualified[0]
	default:
		i := slices.IndexFunc(qualified, func(g *admin.Group) bool { return strings.EqualFold(g.Name, address) })
		if i < 0 {
			var names []string
			for _, g := range qualified {
				names = append(names, g.Name)
			}
			return nil, nil, &delegateStop{http.StatusConflict, l.Tf("Several roles administer %s (%s), and none is %s: the console does not choose. Give one of them from the account's sheet, or do not tick this domain.", domain, strings.Join(names, ", "), address)}
		}
		role = qualified[i]
	}
	if role == nil {
		return s.planNewRole(ctx, domain, account, address, m, notes)
	}
	held := heldBy[role.Name]
	var steps []delegateStep
	for _, g := range modelGrants(m, domain, role.Name) {
		switch {
		case slices.ContainsFunc(held, func(h admin.Grant) bool { return h.Deny && sameModelGrant(h, g) }):
			return nil, nil, &delegateStop{http.StatusConflict, l.Tf("The role %s explicitly refuses “%s” %s: the console does not change a refusal. Remove it on the rights screen, then start again.", role.Name, g.Right, grantWhere(l, g))}
		case !slices.ContainsFunc(held, func(h admin.Grant) bool { return !h.Deny && sameModelGrant(h, g) }):
			steps = append(steps, delegateStep{Action: "right.grant", grant: g, Text: l.Tf("Add to the role %s %s %s, a right of the model that it lacks.", role.Name, rightWords(l, g.Right), grantWhere(l, g))})
		}
	}
	member := slices.Contains(role.Members, account)
	if len(steps) > 0 {
		// Sorted: the members come in the order the server lists them, and the note enters the sum of
		// the plan, which the confirmation compares with a second reading.
		others := slices.DeleteFunc(slices.Clone(role.Members), func(n string) bool { return n == account })
		slices.Sort(others)
		switch {
		case role.Hidden:
			notes = append(notes, l.Tf("The other members of the role %s also receive the added rights.", role.Name))
		case len(others) > 0:
			notes = append(notes, l.Tf("The other members of the role %s (%s) also receive the added rights.", role.Name, strings.Join(others, ", ")))
		}
	}
	if member {
		notes = append(notes, l.Tf("%s already has the role %s, which administers %s.", account, role.Name, domain))
		return steps, notes, nil
	}
	steps = append(steps, delegateStep{Action: "role.give", Text: l.Tf("Give them the role %s, which already administers %s.", role.Name, domain),
		role: role.Name, roleID: role.ID, members: role.Members, hidden: role.Hidden})
	return steps, notes, nil
}

// planNewRole: the domain has no role to reuse; admin-domaine@domain is created, unless an account
// or another group holds the address.
func (s *Server) planNewRole(ctx context.Context, domain, account, address string, m roleModel, notes []string) ([]delegateStep, []string, error) {
	l := i18n.From(ctx)
	if _, err := s.dir.Account(ctx, address); err == nil {
		return nil, nil, &delegateStop{http.StatusConflict, l.Tf("The address %s, that of the role to create for %s, is taken by an account. Free it, or create the role of this domain under another name (“New role”).", address, domain)}
	} else if !errors.Is(err, admin.ErrNotFound) {
		return nil, nil, err
	}
	if _, err := s.dir.Group(ctx, address); err == nil {
		return nil, nil, &delegateStop{http.StatusConflict, l.Tf("The address %s, that of the role to create for %s, is taken by a group that is not a role of this domain that the console can give. Look at that group, or do not tick this domain.", address, domain)}
	} else if !errors.Is(err, admin.ErrNotFound) {
		return nil, nil, err
	}
	in := roleInput{Address: address, Display: l.Tf("Domain admin %s", domain)}
	var rights []string
	var grants []delegateStep
	for _, g := range modelGrants(m, domain, address) {
		rights = append(rights, g.Right+"@"+cmp.Or(g.Target, "global"))
		grants = append(grants, delegateStep{Action: "right.grant", grant: g, Text: l.Tf("Grant to the role %s %s.", rightWords(l, g.Right), grantWhere(l, g))})
	}
	steps := []delegateStep{{Action: "role.create", Text: l.Tf("Create the role %s (“%s”): a group of administrators, hidden from the address book, which receives no mail.", address, in.Display), role: address, attrs: in.attrs(), rights: rights}}
	steps = append(steps, grants...)
	steps = append(steps, delegateStep{Action: "role.give", Text: l.Tf("Give them the role %s.", address), role: address, members: []string{}})
	return steps, notes, nil
}

// prefillClasses fills the classes and the ceiling after the domains checked: the classes it holds,
// and the default class of each domain, are added to those checked; an empty ceiling becomes the one
// it holds, or else the largest quota of the classes, left empty when one of them has no limit.
// « Sans limite » is never ticked unless it holds it already.
func (s *Server) prefillClasses(ctx context.Context, in *delegateInput) error {
	domains, err := s.dir.Domains(ctx)
	if err != nil {
		return err
	}
	all, err := s.dir.AllCOS(ctx)
	if err != nil {
		return err
	}
	var a *admin.Account
	classes := slices.Clone(in.Classes)
	if in.Kind == kindExisting && validAddress(in.Account) {
		if acc, err := s.dir.Account(ctx, in.Account); err == nil && !adminRowOf(*acc).Global {
			a = acc
			if held, err := s.dir.GranteeGrants(ctx, admin.GranteeAccount, acc.Name, false); err == nil {
				classes = append(classes, classNamesOf(heldClasses(held, acc.Name))...)
			}
		}
	}
	for c, ds := range classDefaults(domains, all) {
		for _, d := range in.Domains {
			if slices.Contains(ds, d) {
				classes = append(classes, c)
			}
		}
	}
	in.Classes = nil
	for _, c := range all {
		if containsFold(classes, c.Name) {
			in.Classes = append(in.Classes, c.Name)
		}
	}
	if in.Ceiling == "" && !in.NoLimit {
		cur := ""
		if a != nil {
			cur = a.Attrs.Get(ceilingAttr)
		}
		n, err := strconv.ParseInt(cur, 10, 64)
		switch {
		case cur == "":
			in.Ceiling = largestQuota(all, in.Classes)
		case err == nil && n == 0:
			in.NoLimit = true // it holds it already: the box says so, and stays the administrator's to untick
		case err == nil && n > 0:
			in.Ceiling = strconv.FormatInt(max(n>>20, 1), 10)
		}
	}
	in.Seen = strings.Join(in.Domains, " ")
	return nil
}

// --- Pages ---

// The refusals of globalOnly.
var (
	onlyGlobalCreate  = i18n.Mark("Creating a delegated administrator in one gesture is reserved to global administrators: the path creates roles and grants them rights.")
	onlyGlobalRemove  = i18n.Mark("Taking a domain away from a delegated administrator is reserved to global administrators, like giving it.")
	onlyGlobalClasses = i18n.Mark("The classes of service and the quota ceiling of a delegated administrator are the business of global administrators.")
)

// globalOnly: the gesture is the global administrators'. The others have no link to it, and the
// console answers them here, before asking the server anything.
func (s *Server) globalOnly(w http.ResponseWriter, r *http.Request, se *session, message string) bool {
	if se.who.Global {
		return true
	}
	s.render(w, r, se, http.StatusForbidden, "erreur", page{Section: "administrateurs", Title: "Access denied",
		Problem: &problem{lang(r).T(message), ""}})
	return false
}

type domainChoice struct {
	Name    string
	Checked bool
}

type delegateFormView struct {
	Input     delegateInput
	Domains   []domainChoice
	COS       []admin.COS
	Classes   []classChoice // once the domains are known
	Prefilled bool          // the classes and the ceiling were just filled after the domains
	Model     string
	Fresh     int
}

func (s *Server) newDelegatePage(w http.ResponseWriter, r *http.Request, se *session) {
	if !s.globalOnly(w, r, se, onlyGlobalCreate) {
		return
	}
	s.renderDelegateForm(w, r, se, http.StatusOK, nil, delegateInput{Kind: kindExisting, Require2FA: s.requireSecondFactor, MustChange: true})
}

func (s *Server) renderDelegateForm(w http.ResponseWriter, r *http.Request, se *session, status int, pb *problem, in delegateInput) {
	s.renderDelegateFormFilled(w, r, se, status, pb, in, false)
}

func (s *Server) renderDelegateFormFilled(w http.ResponseWriter, r *http.Request, se *session, status int, pb *problem, in delegateInput, filled bool) {
	ctx := r.Context()
	domains, err := s.dir.Domains(ctx)
	if err != nil {
		s.notFound(w, r, se, "administrateurs", err)
		return
	}
	cos, _ := s.dir.AllCOS(ctx)
	v := delegateFormView{Input: in, COS: cos, Model: domainModel().RightsIn(lang(r)), Fresh: s.fresh(se), Prefilled: filled}
	if in.Seen != "" {
		v.Classes = classChoices(i18n.From(ctx), cos, classDefaults(domains, cos), in.Classes)
	}
	for _, d := range domains {
		v.Domains = append(v.Domains, domainChoice{Name: d.Name, Checked: slices.Contains(in.Domains, strings.ToLower(d.Name))})
	}
	s.render(w, r, se, status, "nouveau-delegue", page{Section: "administrateurs", Title: "New delegated administrator", Problem: pb, Data: v})
}

type delegateRecapView struct {
	Input    delegateInput
	Reach    *reachView
	New      bool
	Steps    []delegateStep
	Notes    []string
	Sum      string
	Ask      bool // the window is closed: the administrator's password and a code
	Me       string
	DemoCode string
	Ran      bool   // the steps ran, up to a refusal: the page says what is done
	Sheet    string // the account's sheet, once it exists
}

func (s *Server) renderDelegateRecap(w http.ResponseWriter, r *http.Request, se *session, status int, pb *problem, in delegateInput, p *delegatePlan, ran bool) {
	v := delegateRecapView{Input: in, Reach: p.reach, New: in.Kind == kindNew, Steps: p.steps, Notes: p.notes, Sum: p.sum, Ask: s.fresh(se) == 0,
		Me: se.who.Name, DemoCode: s.demoCode(), Ran: ran}
	if ran {
		// The steps ran past the first: the account exists.
		v.Sheet = s.prefix + "/administrateurs/" + url.PathEscape(in.Account)
	}
	s.render(w, r, se, status, "nouveau-delegue-recap", page{Section: "administrateurs", Title: "New delegated administrator", Problem: pb, Data: v})
}

// delegateStopped shows the form again, with why the gesture cannot go on.
func (s *Server) delegateStopped(w http.ResponseWriter, r *http.Request, se *session, in delegateInput, err error) {
	var st *delegateStop
	if errors.As(err, &st) {
		s.renderDelegateForm(w, r, se, st.status, &problem{st.message, ""}, in)
		return
	}
	if status, pb, ok := s.fail(w, r, se, err); ok {
		s.renderDelegateForm(w, r, se, status, pb, in)
	}
}

// nothingToDo: the account already administers the domains, by their roles.
func (s *Server) nothingToDo(w http.ResponseWriter, r *http.Request, se *session, in delegateInput) {
	s.done(w, r, se, lang(r).Tf("%s already administers %s: nothing to do.", in.Account, strings.Join(in.Domains, ", ")),
		s.prefix+"/administrateurs/"+url.PathEscape(in.Account))
}

// delegateRecapPage: the form sent, the recap; « Modifier » on the recap, the form again.
func (s *Server) delegateRecapPage(w http.ResponseWriter, r *http.Request, se *session) {
	if !s.globalOnly(w, r, se, onlyGlobalCreate) {
		return
	}
	in := delegateInputFrom(r)
	if r.PostFormValue("modifier") != "" {
		s.renderDelegateForm(w, r, se, http.StatusOK, nil, in)
		return
	}
	if len(in.Domains) > 0 && in.Seen != strings.Join(in.Domains, " ") {
		// The classes and the ceiling follow the domains: the form shows them, filled, to check.
		if err := s.prefillClasses(r.Context(), &in); err != nil {
			s.delegateStopped(w, r, se, in, err)
			return
		}
		s.renderDelegateFormFilled(w, r, se, http.StatusOK, nil, in, true)
		return
	}
	p, err := s.planDelegate(r.Context(), in)
	if err != nil {
		s.delegateStopped(w, r, se, in, err)
		return
	}
	if p.account != nil {
		in.Account = p.account.Name
	}
	if len(p.steps) == 0 {
		s.nothingToDo(w, r, se, in)
		return
	}
	s.renderDelegateRecap(w, r, se, http.StatusOK, nil, in, p, false)
}

// createDelegate runs the gesture. The plan is read again: when it is no longer the recap's, the
// recap shows again, read anew. Then the new account's password, then the administrator's
// confirmation when the window is closed, then the steps.
func (s *Server) createDelegate(w http.ResponseWriter, r *http.Request, se *session) {
	if !s.globalOnly(w, r, se, onlyGlobalCreate) {
		return
	}
	in := delegateInputFrom(r)
	p, err := s.planDelegate(r.Context(), in)
	if err != nil {
		s.delegateStopped(w, r, se, in, err)
		return
	}
	if p.account != nil {
		in.Account = p.account.Name
	}
	if len(p.steps) == 0 {
		s.nothingToDo(w, r, se, in)
		return
	}
	again := func(status int, message string) {
		s.renderDelegateRecap(w, r, se, status, &problem{message, ""}, in, p, false)
	}
	if p.sum != r.PostFormValue("plan") {
		again(http.StatusConflict, lang(r).T("The situation changed since the recap: here are the steps, read again. Read them again before confirming."))
		return
	}
	var password string
	if in.Kind == kindNew {
		password = r.PostFormValue("motdepasse_compte")
		switch {
		case password == "":
			again(http.StatusBadRequest, lang(r).T("Give the initial password of the new account twice."))
			return
		case password != r.PostFormValue("motdepasse_compte2"):
			again(http.StatusBadRequest, lang(r).T("The two entries of the new account's password differ."))
			return
		}
	}
	if s.fresh(se) == 0 {
		if r.PostFormValue("confirmer") == "" {
			again(http.StatusOK, lang(r).T("Your last code is more than 5 minutes old: give your password again, and a code if your account has a second factor."))
			return
		}
		if status, message := s.reconfirm(r, se); status != 0 {
			again(status, message)
			return
		}
	}
	s.runDelegate(w, r, se, in, p, password)
}

// errAuditDown: the intention of a step could not be written; the console does not act.
type errAuditDown struct{ err error }

func (e errAuditDown) Error() string { return e.err.Error() }

// runSteps runs the steps in order, and stops at the first refusal. It returns the index of the step
// refused, or -1 when every step is done, and what the page says of the refusal; ok is false when
// the response is written already (the session is gone).
func (s *Server) runSteps(w http.ResponseWriter, r *http.Request, se *session, steps []delegateStep, in delegateInput, acc *admin.Account, password string) (stopped, status int, pb *problem, ok bool) {
	roleIDs := map[string]string{}
	for i := range steps {
		st := &steps[i]
		err := s.runStep(r, se, st, in, &acc, roleIDs, password)
		if err == nil {
			st.State = stepDone
			continue
		}
		var down errAuditDown
		audit := errors.As(err, &down)
		st.State = stepRefused
		if audit {
			st.State = stepNotDone
		}
		for j := i + 1; j < len(steps); j++ {
			steps[j].State = stepNotDone
		}
		if audit {
			s.log.Error("audit journal unavailable, action refused", "err", down.err)
			return i, http.StatusServiceUnavailable, &problem{lang(r).T("The audit journal cannot be written: the console does not act without a trace. Tell the operator."), ""}, true
		}
		if status, pb, ok = s.fail(w, r, se, err); !ok {
			return i, 0, nil, false
		}
		if st.Action == "right.grant" || st.Action == "right.revoke" {
			if gp := grantRefusal(lang(r), err); gp != nil {
				pb = gp
			}
		}
		return i, status, pb, true
	}
	return -1, 0, nil, true
}

// stoppedAt: what the page says when the steps stopped past the first.
func stoppedAt(l *i18n.Lang, i int, pb *problem) *problem {
	return &problem{l.Tf("The path stopped at step %d, refused: %s The steps done before stay done; nothing is undone.", i+1, pb.Message), pb.Detail}
}

// runDelegate runs the steps in order, and stops at the first refusal.
func (s *Server) runDelegate(w http.ResponseWriter, r *http.Request, se *session, in delegateInput, p *delegatePlan, password string) {
	i, status, pb, ok := s.runSteps(w, r, se, p.steps, in, p.account, password)
	switch {
	case !ok:
		return
	case i == 0:
		// Nothing is done: the recap stays, to try again.
		s.renderDelegateRecap(w, r, se, status, &problem{lang(r).Tf("Nothing is done: %s", pb.Message), pb.Detail}, in, p, false)
		return
	case i > 0:
		s.renderDelegateRecap(w, r, se, status, stoppedAt(lang(r), i, pb), in, p, true)
		return
	}
	msg := lang(r).Tf("%s is a delegated administrator of %s.", in.Account, strings.Join(in.Domains, ", "))
	if p.account != nil && adminRowOf(*p.account).Delegated {
		msg = lang(r).Tf("%s administers %s.", in.Account, strings.Join(in.Domains, ", "))
	}
	if in.Kind == kindNew {
		msg += " " + lang(r).T("To enter the console, they first activate their second factor in the webmail.")
	}
	s.done(w, r, se, msg, s.prefix+"/administrateurs/"+url.PathEscape(in.Account))
}

// runStep runs one step, with its audit event, as its own form does.
func (s *Server) runStep(r *http.Request, se *session, st *delegateStep, in delegateInput, acc **admin.Account, roleIDs map[string]string, password string) error {
	ctx := r.Context()
	intent := func(action, soap string, t *Target, before, after map[string]any) (*Act, error) {
		act, err := s.audit.Begin(Event{ID: admin.RequestID(ctx), Admin: &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated}, Session: sessionHash(se.id),
			IP: se.ip, Agent: agent(r), Action: action, SOAP: []string{soap}, Target: t, Before: before, After: after})
		if err != nil {
			return nil, errAuditDown{err}
		}
		return act, nil
	}
	switch st.Action {
	case "account.create":
		logged := masked(st.attrs)
		if logged == nil {
			logged = map[string]any{}
		}
		logged["motdepasse"] = "set"
		act, err := intent("account.create", "CreateAccount", &Target{Type: "account", Name: in.Account}, nil, nil)
		if err != nil {
			return err
		}
		a, err := s.dir.CreateAccount(ctx, in.Account, password, st.attrs)
		if err != nil {
			act.End(err, nil)
			return err
		}
		act.base.Target.ID = a.ID
		act.End(nil, logged)
		*acc = a
	case "administrator.name", "administrator.ceiling":
		a := *acc
		act, err := intent(st.Action, "ModifyAccount", &Target{Type: "account", ID: a.ID, Name: a.Name}, masked(before(a.Attrs, st.attrs)), nil)
		if err != nil {
			return err
		}
		na, err := s.dir.ModifyAccount(ctx, a.ID, st.attrs)
		act.End(err, after(na, st.attrs))
		if err != nil {
			return err
		}
		*acc = na
	case "role.create":
		planned := masked(st.attrs)
		planned["droits"] = st.rights
		act, err := intent("role.create", "CreateDistributionList", &Target{Type: "dl", Name: st.role}, nil, planned)
		if err != nil {
			return err
		}
		g, err := s.dir.CreateGroup(ctx, st.role, st.attrs)
		if err != nil {
			act.End(err, nil)
			return err
		}
		act.base.Target.ID = g.ID
		act.End(nil, masked(g.Attrs))
		roleIDs[st.role] = g.ID
	case "right.grant":
		g := st.grant
		what := map[string]any{"beneficiaire": g.Grantee, "type": g.GranteeType, "droit": g.Right}
		act, err := intent("right.grant", "GrantRight", &Target{Type: g.TargetType, Name: g.Target}, nil, what)
		if err != nil {
			return err
		}
		err = s.dir.GrantRight(ctx, g)
		act.End(err, what)
		return err
	case "right.revoke":
		g := st.grant
		what := map[string]any{"beneficiaire": g.Grantee, "type": g.GranteeType, "droit": g.Right}
		if g.CanDelegate {
			what["delegation"] = true
		}
		if g.SubDomain {
			what["sous_domaines"] = true
		}
		act, err := intent("right.revoke", "RevokeRight", &Target{Type: g.TargetType, Name: g.Target}, nil, what)
		if err != nil {
			return err
		}
		err = s.dir.RevokeRight(ctx, g)
		act.End(err, what)
		return err
	case "role.give", "role.remove":
		a := *acc
		id := cmp.Or(st.roleID, roleIDs[st.role])
		var before map[string]any
		if !st.hidden {
			before = map[string]any{"membres": st.members}
		}
		soap := "AddDistributionListMember"
		if st.Action == "role.remove" {
			soap = "RemoveDistributionListMember"
		}
		act, err := intent(st.Action, soap, &Target{Type: "dl", ID: id, Name: st.role}, before, map[string]any{"membre": a.Name})
		if err != nil {
			return err
		}
		if st.Action == "role.remove" {
			err = s.dir.RemoveGroupMembers(ctx, id, []string{a.Name})
		} else {
			err = s.dir.AddGroupMembers(ctx, id, []string{a.Name})
		}
		result := map[string]any{"membre": a.Name}
		if err == nil {
			if ng, gerr := s.dir.Group(ctx, st.role); gerr == nil && !ng.Hidden {
				result["membres"] = ng.Members
			}
		}
		act.End(err, result)
		return err
	}
	return nil
}
