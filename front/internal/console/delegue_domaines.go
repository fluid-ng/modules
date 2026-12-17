// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The domains of a delegated administrator (docs/admin/console.md). The sheet lists the domains where
// the account holds domainAdminRights, by a role or directly. « Ajouter un domaine » is the gesture of
// a new delegated administrator, on this account, for one domain. « Retirer » takes the account out
// of the role of that domain, when the role administers that domain and nothing beyond it (the rule
// of the reused role), and revokes the model's rights the account holds directly on the domain. A
// role that covers more is never touched, nor one the account holds through another group: the page
// says so. The account stays a delegated administrator with no domain left; the sheet then says so,
// and offers to take the quality away. As for the gesture, a recap always shows, and is the only
// confirmation.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// adminDomain is a domain an account administers, and by what.
type adminDomain struct {
	Name  string
	Roles []string // the roles it holds domainAdminRights by
	Self  bool     // held directly too
}

// administered: the domains where the grants give domainAdminRights, granted, sorted by name.
func administered(grants []admin.Grant, account string) []adminDomain {
	var out []adminDomain
	for _, g := range grants {
		if g.TargetType != admin.TargetDomain || g.Right != "domainAdminRights" || g.Deny {
			continue
		}
		name := strings.ToLower(g.Target)
		i := slices.IndexFunc(out, func(d adminDomain) bool { return d.Name == name })
		if i < 0 {
			out = append(out, adminDomain{Name: name})
			i = len(out) - 1
		}
		switch {
		case g.GranteeType == admin.GranteeAccount && strings.EqualFold(g.Grantee, account):
			out[i].Self = true
		case !slices.Contains(out[i].Roles, g.Grantee):
			out[i].Roles = append(out[i].Roles, g.Grantee)
		}
	}
	for i := range out {
		slices.Sort(out[i].Roles)
	}
	slices.SortFunc(out, func(a, b adminDomain) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// changePlan: what a gesture on the sheet of a delegated administrator does, said before.
type changePlan struct {
	account *admin.Account
	domain  string // a removal's
	steps   []delegateStep
	notes   []string
	keeps   bool       // a removal: it still administers the domain after, by a role the console does not touch
	left    []string   // a removal: the domains it administers after
	reach   *reachView // the card « Hors de portée », for the classes
	sum     string
}

// seal sums the plan: the input, each step and each note.
func (p *changePlan) seal(input string) {
	h := sha256.New()
	fmt.Fprintf(h, "%s\n", input)
	for _, st := range p.steps {
		fmt.Fprintf(h, "%q %q\n", st.Action, st.Text)
	}
	for _, n := range p.notes {
		fmt.Fprintf(h, "%q\n", n)
	}
	p.sum = hex.EncodeToString(h.Sum(nil))
}

// planRemoval reads what taking the domain away would do, and asks nothing to change. It returns a
// *delegateStop when there is nothing the console can do, or the directory's error.
func (s *Server) planRemoval(ctx context.Context, account, domain string) (*changePlan, error) {
	l := i18n.From(ctx)
	domain = strings.ToLower(strings.TrimSpace(domain))
	if !validAddress(account) || domain == "" {
		return nil, &delegateStop{http.StatusBadRequest, l.T("Give the account and the domain.")}
	}
	a, err := s.dir.Account(ctx, account)
	if errors.Is(err, admin.ErrNotFound) {
		return nil, &delegateStop{http.StatusNotFound, l.T("No account at this address.")}
	}
	if err != nil {
		return nil, err
	}
	if adminRowOf(*a).Global {
		return nil, &delegateStop{http.StatusBadRequest, l.Tf("%s is a global administrator: they hold every right, and the console does not change this status.", a.Name)}
	}
	held, err := s.dir.GranteeGrants(ctx, admin.GranteeAccount, a.Name, true)
	if err != nil {
		return nil, err
	}
	doms := administered(held, a.Name)
	i := slices.IndexFunc(doms, func(d adminDomain) bool { return d.Name == domain })
	if i < 0 {
		return nil, &delegateStop{http.StatusNotFound, l.Tf("%s does not administer %s: nothing to take away.", a.Name, domain)}
	}
	d := doms[i]
	p := &changePlan{account: a, domain: domain}
	m := domainModel()
	if d.Self {
		var kept []string
		for _, g := range held {
			if g.GranteeType != admin.GranteeAccount || !strings.EqualFold(g.Grantee, a.Name) || g.TargetType != admin.TargetDomain ||
				!strings.EqualFold(g.Target, domain) || g.Deny {
				continue
			}
			if !slices.Contains(m.Grants, modelGrant{admin.TargetDomain, g.Right}) {
				kept = append(kept, g.Right)
				continue
			}
			p.steps = append(p.steps, delegateStep{Action: "right.revoke", grant: g, Text: l.Tf("Revoke their direct right %s %s.", rightWords(l, g.Right), grantWhere(l, g))})
		}
		if len(kept) > 0 {
			p.notes = append(p.notes, l.Tf("They keep their other direct rights on %s (%s): they do not come from the “Domain admin” model. Remove them on the rights screen of the domain, if that is what you want.", domain, strings.Join(kept, ", ")))
		}
	}
	if len(d.Roles) > 0 {
		ms, err := s.dir.Memberships(ctx, a.Name)
		if err != nil {
			return nil, err
		}
		for _, role := range d.Roles {
			j := slices.IndexFunc(ms, func(m admin.Membership) bool { return strings.EqualFold(m.Name, role) && m.Via == "" })
			if j < 0 {
				p.keeps = true
				p.notes = append(p.notes, l.Tf("They hold %s through the role %s, by way of another group: the console does not touch it, and they keep this domain through this role.", domain, role))
				continue
			}
			grp, err := s.dir.Group(ctx, role)
			if err != nil {
				return nil, err
			}
			if grp.Dynamic {
				p.keeps = true
				p.notes = append(p.notes, l.Tf("They hold %s through the role %s, a dynamic group: its members come from a query, which the console does not change. They keep this domain through this role.", domain, grp.Name))
				continue
			}
			rheld, err := s.dir.GranteeGrants(ctx, admin.GranteeGroup, grp.Name, true)
			if err != nil {
				return nil, err
			}
			if out := beyondDomain(l, rheld, domain, m); len(out) > 0 {
				p.keeps = true
				p.notes = append(p.notes, l.Tf("The role %s also holds %s: it does more than administer %s, and the console does not touch it. They keep %s through this role; take this role away from them on their sheet, if that is what you want.", grp.Name, strings.Join(out, ", "), domain, domain))
				continue
			}
			p.steps = append(p.steps, delegateStep{Action: "role.remove", Text: l.Tf("Take away from them the role %s, which administers %s.", grp.Name, domain),
				role: grp.Name, roleID: grp.ID, members: grp.Members, hidden: grp.Hidden})
		}
	}
	if len(p.steps) == 0 {
		return nil, &delegateStop{http.StatusConflict, l.Tf("Nothing the console can take away: %s", strings.Join(p.notes, " "))}
	}
	for _, o := range doms {
		if o.Name != domain || p.keeps {
			p.left = append(p.left, o.Name)
		}
	}
	if len(p.left) == 0 {
		// Its classes and its ceiling serve its domains only: nothing stays behind.
		revokes := revokeAll(l, a, held)
		p.steps = append(p.steps, revokes...)
		note := l.T("They will no longer administer any domain.")
		if len(revokes) > 0 {
			note += " " + l.T("Their classes of service and quota ceiling are taken away too.")
		}
		if adminRowOf(*a).Delegated {
			note += " " + l.T("They remain a delegated administrator: “Take away the status”, on their sheet, if that is what you want.")
		}
		p.notes = append(p.notes, note)
	}
	p.seal(fmt.Sprintf("%q %q", a.Name, domain))
	return p, nil
}

// --- Pages ---

// gesture: how the recap of a change presents itself, and where it posts.
type gesture struct {
	Title  string
	Action string // under the prefix
	Button string
	Fields [][2]string // the gesture's own fields, carried as they came
}

type changesView struct {
	gesture
	Account  string
	Steps    []delegateStep
	Notes    []string
	Sum      string
	Ask      bool
	Me       string
	DemoCode string
	Ran      bool
	Sheet    string
	Reach    *reachView
}

func (s *Server) renderChanges(w http.ResponseWriter, r *http.Request, se *session, status int, pb *problem, p *changePlan, g gesture, ran bool) {
	v := changesView{gesture: g, Account: p.account.Name, Steps: p.steps, Notes: p.notes, Sum: p.sum, Ask: s.fresh(se) == 0,
		Me: se.who.Name, DemoCode: s.demoCode(), Ran: ran, Sheet: s.prefix + "/administrateurs/" + url.PathEscape(p.account.Name), Reach: p.reach}
	s.render(w, r, se, status, "delegue-changements", page{Section: "administrateurs", Title: g.Title, Problem: pb, Data: v})
}

// changeStopped: back to the sheet, with why nothing can be done.
func (s *Server) changeStopped(w http.ResponseWriter, r *http.Request, se *session, account string, err error) {
	var st *delegateStop
	switch {
	case errors.As(err, &st) && validAddress(account):
		s.renderAdmin(w, r, se, account, st.status, &problem{st.message, ""})
	case errors.As(err, &st):
		s.renderAdmins(w, r, se, st.status, &problem{st.message, ""}, "")
	default:
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.renderAdmins(w, r, se, status, pb, "")
		}
	}
}

// runChanges runs a change: the plan read again must be the recap's, the administrator confirms when
// the window is closed, then the steps run up to the first refusal. It returns false when the page is
// written already: the recap again, or what is done.
func (s *Server) runChanges(w http.ResponseWriter, r *http.Request, se *session, p *changePlan, g gesture) bool {
	if p.sum != r.PostFormValue("plan") {
		s.renderChanges(w, r, se, http.StatusConflict, &problem{lang(r).T("The situation changed since the recap: here are the steps, read again. Read them again before confirming."), ""}, p, g, false)
		return false
	}
	if s.fresh(se) == 0 {
		if r.PostFormValue("confirmer") == "" {
			s.renderChanges(w, r, se, http.StatusOK, &problem{lang(r).T("Your last code is more than 5 minutes old: give your password again, and a code if your account has a second factor."), ""}, p, g, false)
			return false
		}
		if status, message := s.reconfirm(r, se); status != 0 {
			s.renderChanges(w, r, se, status, &problem{message, ""}, p, g, false)
			return false
		}
	}
	i, status, pb, ok := s.runSteps(w, r, se, p.steps, delegateInput{Account: p.account.Name}, p.account, "")
	switch {
	case !ok:
		return false
	case i == 0:
		s.renderChanges(w, r, se, status, &problem{lang(r).Tf("Nothing is done: %s", pb.Message), pb.Detail}, p, g, false)
		return false
	case i > 0:
		s.renderChanges(w, r, se, status, stoppedAt(lang(r), i, pb), p, g, true)
		return false
	}
	return true
}

func removalInput(r *http.Request) (account, domain string) {
	return strings.ToLower(strings.TrimSpace(r.PostFormValue("compte"))), strings.ToLower(strings.TrimSpace(r.PostFormValue("domaine")))
}

func removalGesture(l *i18n.Lang, p *changePlan) gesture {
	return gesture{Title: l.Tf("Take %s away from %s", p.domain, p.account.Name), Action: "/administrateurs/domaines/retirer/confirmer", Button: l.T("Take away"),
		Fields: [][2]string{{"compte", p.account.Name}, {"domaine", p.domain}}}
}

// removalRecapPage: « Retirer » on the sheet, the recap.
func (s *Server) removalRecapPage(w http.ResponseWriter, r *http.Request, se *session) {
	if !s.globalOnly(w, r, se, onlyGlobalRemove) {
		return
	}
	account, domain := removalInput(r)
	p, err := s.planRemoval(r.Context(), account, domain)
	if err != nil {
		s.changeStopped(w, r, se, account, err)
		return
	}
	s.renderChanges(w, r, se, http.StatusOK, nil, p, removalGesture(lang(r), p), false)
}

// removeDomain runs the removal.
func (s *Server) removeDomain(w http.ResponseWriter, r *http.Request, se *session) {
	if !s.globalOnly(w, r, se, onlyGlobalRemove) {
		return
	}
	account, domain := removalInput(r)
	p, err := s.planRemoval(r.Context(), account, domain)
	if err != nil {
		s.changeStopped(w, r, se, account, err)
		return
	}
	if !s.runChanges(w, r, se, p, removalGesture(lang(r), p)) {
		return
	}
	msg := lang(r).Tf("%s no longer administers %s.", p.account.Name, p.domain)
	switch {
	case p.keeps:
		msg = lang(r).Tf("Done. %s still administers %s, through a role the console does not touch: see their sheet.", p.account.Name, p.domain)
	case len(p.left) == 0 && adminRowOf(*p.account).Delegated:
		msg += " " + lang(r).T("They no longer administer any domain, and remain a delegated administrator.")
	}
	s.done(w, r, se, msg, s.prefix+"/administrateurs/"+url.PathEscape(p.account.Name))
}
