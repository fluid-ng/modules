// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The classes of service and the quota ceiling of a delegated administrator (docs/admin/console.md).
// The delegated administrator receives domainAdminCosRights on each class chosen, on its own account
// and not on a role: the choice is made for one administrator, and the role of a domain is shared by
// its administrators. The combination is getCos, listCos and assignCos, and the console uses the three:
// the class of an account and the default class of a domain (assignCos), the list of classes (listCos),
// and the settings of a class, read on the screens of sessions and forwarding (getCos). The ceiling is
// zimbraDomainAdminMaxMailQuota on its account, which only a global administrator sets: with none, it
// changes no quota; with N, it gives a quota of less than N; with 0, any quota, no limit included. 0 is
// set only when the global administrator ticks « sans limite » themselves. Taking a class away, the last
// domain, or the quality revokes the class rights and clears the ceiling: nothing stays behind.

import (
	"context"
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
	classRight   = "domainAdminCosRights"
	ceilingAttr  = "zimbraDomainAdminMaxMailQuota"
	maxCeilingMB = 1 << 30
)

// outOfReach: what an administrator of a domain does not set, by family, as the server answered a
// delegated administrator on a test machine (its rights against a global administrator's, on an account
// and on a domain, and the attributes it was refused). The global administrator keeps the first; the
// second, nobody delegates. The card says them in the gesture and on the sheet.
var outOfReach = struct{ Kept, Never []string }{
	Kept: []string{
		i18n.Mark("the state of the domain, its maximum number of accounts and its total quota (zimbraDomainStatus, zimbraDomainMaxAccounts, zimbraDomainAggregateQuota);"),
		i18n.Mark("part of the security settings of an account: mobile devices, allowed IP addresses, application passwords, password reset;"),
		i18n.Mark("the antispam and the antivirus;"),
		i18n.Mark("the filters imposed by the administrator, and the capabilities of Sieve;"),
		i18n.Mark("the limits that weigh on the shared server;"),
		i18n.Mark("the preferences and features of the mailboxes: the class of service sets them;"),
		i18n.Mark("the features that Fluid-NG does not serve (chat, video, voice…), and other settings of the server."),
	},
	Never: []string{
		i18n.Mark("the flags of global administrator or system account, and the rights themselves;"),
		i18n.Mark("its own quota ceiling, and the requirement of its second factor;"),
		i18n.Mark("where a mailbox lives: server, transport, index;"),
		i18n.Mark("part of the addresses of an account: its main address, the catch-all, the archiving, sending under any address;"),
		i18n.Mark("the secrets, and the state the server keeps;"),
		i18n.Mark("who signs in as whom: authentication mechanisms, LDAP, SAML, pre-authentication;"),
		i18n.Mark("the directories and services outside the domain;"),
		i18n.Mark("the settings of a class of service: it is shared between the domains."),
	},
}

// reachView: the card « Hors de portée », with what this delegated administrator holds.
type reachView struct {
	Kept, Never []string
	Classes     []string
	Ceiling     string // in words
}

func newReach(l *i18n.Lang, classes []string, ceiling string) *reachView {
	words := func(list []string) []string {
		out := make([]string, len(list))
		for i, w := range list {
			out[i] = l.T(w)
		}
		return out
	}
	return &reachView{Kept: words(outOfReach.Kept), Never: words(outOfReach.Never), Classes: classes, Ceiling: ceilingWords(l, ceiling)}
}

// heldClasses: the grants of domainAdminCosRights the account holds directly, sorted by class.
func heldClasses(grants []admin.Grant, account string) []admin.Grant {
	var out []admin.Grant
	for _, g := range grants {
		if g.TargetType == admin.TargetCOS && g.Right == classRight && !g.Deny && g.GranteeType == admin.GranteeAccount &&
			strings.EqualFold(g.Grantee, account) {
			out = append(out, g)
		}
	}
	slices.SortFunc(out, func(a, b admin.Grant) int {
		return strings.Compare(strings.ToLower(a.Target), strings.ToLower(b.Target))
	})
	return out
}

func classNamesOf(gs []admin.Grant) []string {
	out := make([]string, 0, len(gs))
	for _, g := range gs {
		if !slices.ContainsFunc(out, func(n string) bool { return strings.EqualFold(n, g.Target) }) {
			out = append(out, g.Target)
		}
	}
	return out
}

func containsFold(list []string, s string) bool {
	return slices.ContainsFunc(list, func(x string) bool { return strings.EqualFold(x, s) })
}

// sizeWords: a size in bytes, in words.
func sizeWords(l *i18n.Lang, bytes int64) string {
	if bytes >= 1<<30 && bytes%(1<<30) == 0 {
		return l.Tf("%d GB", bytes>>30)
	}
	return l.Tf("%d MB", bytes>>20)
}

// ceilingWords: what a ceiling allows, in words.
func ceilingWords(l *i18n.Lang, ceiling string) string {
	switch ceiling {
	case "":
		return l.T("none: they cannot change the quota of any account")
	case "0":
		return l.T("no limit: they can give an account any quota, no limit included")
	}
	n, err := strconv.ParseInt(ceiling, 10, 64)
	if err != nil {
		return ceiling
	}
	return l.Tf("%s: they can give an account a quota of less than %s", sizeWords(l, n), sizeWords(l, n))
}

// ceilingFrom reads the ceiling the form asks: "" for none, "0" for no limit, bytes otherwise.
func ceilingFrom(l *i18n.Lang, mb string, noLimit bool) (string, error) {
	mb = strings.TrimSpace(mb)
	switch {
	case noLimit && mb != "":
		return "", &delegateStop{http.StatusBadRequest, l.T("Give a quota ceiling, or tick “no limit”, but not both.")}
	case noLimit:
		return "0", nil
	case mb == "":
		return "", nil
	}
	n, err := strconv.ParseInt(mb, 10, 64)
	if err != nil || n <= 0 || n > maxCeilingMB {
		return "", &delegateStop{http.StatusBadRequest, l.T("The quota ceiling is a number of megabytes greater than 0. The server reads 0 as “no limit”: tick that box, if that is what you want.")}
	}
	return strconv.FormatInt(n<<20, 10), nil
}

// ceilingStep: the step that sets the account's ceiling to what is asked, or nil when it is already.
func ceilingStep(l *i18n.Lang, a *admin.Account, want string) *delegateStep {
	cur := ""
	if a != nil {
		cur = a.Attrs.Get(ceilingAttr)
	}
	if want == cur {
		return nil
	}
	attrs := admin.Attrs{ceilingAttr: nil}
	text := l.T("Remove their quota ceiling: they will no longer be able to change the quota of an account.")
	if want != "" {
		attrs.Set(ceilingAttr, want)
		text = l.Tf("Set their quota ceiling, %s.", ceilingWords(l, want))
	}
	return &delegateStep{Action: "administrator.ceiling", Text: text, attrs: attrs}
}

// classSteps: grant domainAdminCosRights on the classes wanted that the account lacks, and, with
// revoke, take it back on the classes held that are not wanted, as the server reports the grant.
func classSteps(l *i18n.Lang, account string, want []string, held []admin.Grant, revoke bool) []delegateStep {
	var steps []delegateStep
	for _, c := range want {
		if slices.ContainsFunc(held, func(g admin.Grant) bool { return strings.EqualFold(g.Target, c) }) {
			continue
		}
		g := admin.Grant{TargetType: admin.TargetCOS, Target: c, GranteeType: admin.GranteeAccount, Grantee: account, Right: classRight}
		steps = append(steps, delegateStep{Action: "right.grant", grant: g, Text: l.Tf("Grant them %s on the class %s: they will be able to give it to an account, and make it the default class of one of their domains.", rightWords(l, classRight), c)})
	}
	if revoke {
		for _, g := range held {
			if !containsFold(want, g.Target) {
				steps = append(steps, delegateStep{Action: "right.revoke", grant: g, Text: l.Tf("Revoke from them %s on the class %s.", rightWords(l, classRight), g.Target)})
			}
		}
	}
	return steps
}

// revokeAll: the steps that leave nothing of the classes and the ceiling on the account.
func revokeAll(l *i18n.Lang, a *admin.Account, held []admin.Grant) []delegateStep {
	steps := classSteps(l, a.Name, nil, heldClasses(held, a.Name), true)
	if st := ceilingStep(l, a, ""); st != nil {
		steps = append(steps, *st)
	}
	return steps
}

// classNotes: what the choice of classes and ceiling means, said on the recap.
func classNotes(l *i18n.Lang, want []string, ceiling string, defaults map[string][]string, domains []string) []string {
	var notes []string
	if len(want) == 0 {
		notes = append(notes, l.T("No class of service: they will be able to give none to an account, nor change the default class of a domain."))
	}
	for _, d := range domains {
		for c, ds := range defaults {
			if slices.Contains(ds, d) && !containsFold(want, c) {
				notes = append(notes, l.Tf("The default class of %s, %s, is not among theirs: they will not be able to give it to an account.", d, c))
			}
		}
	}
	if ceiling == "" {
		notes = append(notes, l.T("No quota ceiling: they will not be able to change the quota of any account."))
	}
	return notes
}

// classDefaults: the domains each class is the default of; a domain without one has the class named
// default.
func classDefaults(domains []admin.Domain, all []admin.COS) map[string][]string {
	out := map[string][]string{}
	for _, d := range domains {
		id := d.Attrs.Get("zimbraDomainDefaultCOSId")
		i := slices.IndexFunc(all, func(c admin.COS) bool { return (id != "" && c.ID == id) || (id == "" && c.Name == "default") })
		if i >= 0 {
			out[all[i].Name] = append(out[all[i].Name], strings.ToLower(d.Name))
		}
	}
	return out
}

// classChoice is a class as the forms offer it.
type classChoice struct {
	Name     string
	Quota    string // in words
	Defaults []string
	Checked  bool
}

func classChoices(l *i18n.Lang, all []admin.COS, defaults map[string][]string, checked []string) []classChoice {
	out := make([]classChoice, 0, len(all))
	for _, c := range all {
		q := l.T("quota with no limit")
		if n, err := strconv.ParseInt(c.Attrs.Get("zimbraMailQuota"), 10, 64); err == nil && n > 0 {
			q = l.Tf("quota %s", sizeWords(l, n))
		}
		out = append(out, classChoice{Name: c.Name, Quota: q, Defaults: defaults[c.Name], Checked: containsFold(checked, c.Name)})
	}
	return out
}

// largestQuota: the largest quota of the classes, in MB, or "" when one of them has no limit.
func largestQuota(all []admin.COS, classes []string) string {
	var top int64
	for _, c := range all {
		if !containsFold(classes, c.Name) {
			continue
		}
		n, err := strconv.ParseInt(c.Attrs.Get("zimbraMailQuota"), 10, 64)
		if err != nil || n <= 0 {
			return ""
		}
		top = max(top, n)
	}
	if top == 0 {
		return ""
	}
	return strconv.FormatInt(top>>20, 10)
}

// knownClasses checks that each class asked is one of the server's.
func knownClasses(l *i18n.Lang, all []admin.COS, asked []string) error {
	for _, c := range asked {
		if !slices.ContainsFunc(all, func(x admin.COS) bool { return strings.EqualFold(x.Name, c) }) {
			return &delegateStop{http.StatusBadRequest, l.Tf("Class of service %s not found.", c)}
		}
	}
	return nil
}

func classesFrom(r *http.Request) []string {
	var out []string
	for _, c := range r.PostForm["classes"] {
		if c = strings.TrimSpace(c); c != "" && !containsFold(out, c) {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	return out
}

// --- The sheet: change the classes and the ceiling ---

// planClasses reads what changing the classes and the ceiling of a delegated administrator would do.
func (s *Server) planClasses(ctx context.Context, account string, want []string, mb string, noLimit bool) (*changePlan, error) {
	l := i18n.From(ctx)
	if !validAddress(account) {
		return nil, &delegateStop{http.StatusBadRequest, l.T("Give the full address of the account.")}
	}
	a, err := s.dir.Account(ctx, account)
	if errors.Is(err, admin.ErrNotFound) {
		return nil, &delegateStop{http.StatusNotFound, l.T("No account at this address.")}
	}
	if err != nil {
		return nil, err
	}
	row := adminRowOf(*a)
	switch {
	case row.Global:
		return nil, &delegateStop{http.StatusBadRequest, l.Tf("%s is a global administrator: they hold every right, and the console does not change this status.", a.Name)}
	case !row.Delegated:
		return nil, &delegateStop{http.StatusBadRequest, l.Tf("%s is not a delegated administrator: name them first.", a.Name)}
	}
	ceiling, err := ceilingFrom(l, mb, noLimit)
	if err != nil {
		return nil, err
	}
	all, err := s.dir.AllCOS(ctx)
	if err != nil {
		return nil, err
	}
	if err := knownClasses(l, all, want); err != nil {
		return nil, err
	}
	held, err := s.dir.GranteeGrants(ctx, admin.GranteeAccount, a.Name, false)
	if err != nil {
		return nil, err
	}
	p := &changePlan{account: a, steps: classSteps(l, a.Name, want, heldClasses(held, a.Name), true)}
	if st := ceilingStep(l, a, ceiling); st != nil {
		p.steps = append(p.steps, *st)
	}
	p.notes = classNotes(l, want, ceiling, nil, nil)
	p.reach = newReach(l, want, ceiling)
	p.seal(fmt.Sprintf("%q %q %q", a.Name, want, ceiling))
	return p, nil
}

func classesInput(r *http.Request) (account string, classes []string, mb string, noLimit bool) {
	return strings.ToLower(strings.TrimSpace(r.PostFormValue("compte"))), classesFrom(r), strings.TrimSpace(r.PostFormValue("plafond")),
		r.PostFormValue("sans_limite") != ""
}

func classesFields(r *http.Request) [][2]string {
	account, classes, mb, noLimit := classesInput(r)
	fields := [][2]string{{"compte", account}}
	for _, c := range classes {
		fields = append(fields, [2]string{"classes", c})
	}
	if mb != "" {
		fields = append(fields, [2]string{"plafond", mb})
	}
	if noLimit {
		fields = append(fields, [2]string{"sans_limite", "1"})
	}
	return fields
}

// classesRecapPage: the classes form of the sheet sent, the recap.
func (s *Server) classesRecapPage(w http.ResponseWriter, r *http.Request, se *session) {
	if !s.globalOnly(w, r, se, onlyGlobalClasses) {
		return
	}
	account, classes, mb, noLimit := classesInput(r)
	p, err := s.planClasses(r.Context(), account, classes, mb, noLimit)
	if err != nil {
		s.changeStopped(w, r, se, account, err)
		return
	}
	if len(p.steps) == 0 {
		s.done(w, r, se, lang(r).T("Nothing to change."), s.prefix+"/administrateurs/"+url.PathEscape(p.account.Name))
		return
	}
	s.renderChanges(w, r, se, http.StatusOK, nil, p, classesGesture(r), false)
}

// changeClasses runs the change, as removeDomain does.
func (s *Server) changeClasses(w http.ResponseWriter, r *http.Request, se *session) {
	if !s.globalOnly(w, r, se, onlyGlobalClasses) {
		return
	}
	account, classes, mb, noLimit := classesInput(r)
	p, err := s.planClasses(r.Context(), account, classes, mb, noLimit)
	if err != nil {
		s.changeStopped(w, r, se, account, err)
		return
	}
	if len(p.steps) == 0 {
		s.done(w, r, se, lang(r).T("Nothing to change."), s.prefix+"/administrateurs/"+url.PathEscape(p.account.Name))
		return
	}
	if !s.runChanges(w, r, se, p, classesGesture(r)) {
		return
	}
	s.done(w, r, se, lang(r).Tf("Classes and ceiling of %s saved.", p.account.Name), s.prefix+"/administrateurs/"+url.PathEscape(p.account.Name))
}

func classesGesture(r *http.Request) gesture {
	l := lang(r)
	return gesture{Title: l.T("Classes and ceiling"), Action: "/administrateurs/classes/confirmer", Button: l.T("Confirm"), Fields: classesFields(r)}
}
