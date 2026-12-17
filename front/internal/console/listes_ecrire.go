// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// Who can write to a list. The right is sendToDistList, a user right allowed by default
// (zimbra-user-rights.xml): without any grant of it, anyone writes to the list. The server reads its
// grants on the list, on the lists that contain it, on its domain, then on the global configuration
// (CheckPresetRight.check); once it has seen one, a sender no grant allows is refused, so that a
// refusal alone closes the list to everyone. The milter applies them, at each recipient
// (MilterHandler); without it (zimbraMilterServerEnabled, FALSE by default), they have no effect.
// What the console cannot read is never taken for « no grant ».

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

const sendRight = "sendToDistList"

// senderRule is one grant of sendToDistList that decides for the list, in words.
type senderRule struct {
	admin.Grant
	Who   string // the grantee
	From  string // where the grant is held; "" on the list itself
	Place string // the same, as a place named in a sentence; "" on the list itself
}

// sendersView is the card « Who can write ». Problem: the grants of the list itself could not be
// read, and the card says nothing else. Unread: the other places whose grants could not be read.
type sendersView struct {
	Rules   []senderRule
	Unread  []string
	Problem *problem
	// MilterOff: the mail servers that do not apply the rules. MilterKnown: every mail server the
	// console lists was read, and there is at least one.
	MilterOff   []string
	MilterKnown bool
}

// Open: every place read, and no grant anywhere: anyone can write, the outside included.
func (v sendersView) Open() bool { return v.Problem == nil && len(v.Unread) == 0 && len(v.Rules) == 0 }

// Unknown: the places whose grants could not be read, in one line.
func (v sendersView) Unknown() string { return strings.Join(v.Unread, ", ") }

// Off: the mail servers whose milter is off, in one line.
func (v sendersView) Off() string { return strings.Join(v.MilterOff, ", ") }

// elsewhere: the places other than the list that hold rules, in one line.
func (v sendersView) elsewhere() string {
	var out []string
	for _, x := range v.Rules {
		if x.Place != "" && !slices.Contains(out, x.Place) {
			out = append(out, x.Place)
		}
	}
	return strings.Join(out, ", ")
}

// senderWho says a grantee in words. A grantee type the console does not know is said as the
// server gives it.
func senderWho(lg *i18n.Lang, g *admin.Group, gr admin.Grant) string {
	switch gr.GranteeType {
	case admin.GranteeAccount:
		return gr.Grantee
	case admin.GranteeGroup:
		if gr.GranteeID == g.ID || strings.EqualFold(gr.Grantee, g.Name) {
			return lg.T("the members of the list")
		}
		return lg.Tf("the members of %s", gr.Grantee)
	case admin.GranteeDomain:
		return lg.Tf("the accounts of the domain %s", gr.Grantee)
	case admin.GranteeAll:
		return lg.T("any account of this server")
	case admin.GranteePublic:
		return lg.T("anyone, the outside included")
	case admin.GranteeExtDomain:
		return lg.Tf("the outside domain %s", gr.Grantee)
	case admin.GranteeEmail:
		return lg.Tf("the address %s", gr.Grantee)
	}
	return lg.Tf("%s (grantee of type %s)", gr.Grantee, gr.GranteeType)
}

// readSenders reads the rules: the grants of the right on the list, on the lists that contain it
// (parents, as GroupMemberships gave them, or its error), on its domain and on the global
// configuration. It returns false when the session is gone and the answer is written.
func (s *Server) readSenders(w http.ResponseWriter, r *http.Request, se *session, g *admin.Group, parents []admin.Membership, parentsErr error) (sendersView, bool) {
	ctx := r.Context()
	lg := lang(r)
	var v sendersView
	gone := func(err error) bool {
		if errors.Is(err, admin.ErrSession) {
			s.expired(w, r, se)
			return true
		}
		return false
	}
	add := func(gs []admin.Grant, from, place string) {
		for _, gr := range gs {
			if gr.Right == sendRight {
				v.Rules = append(v.Rules, senderRule{Grant: gr, Who: senderWho(lg, g, gr), From: from, Place: place})
			}
		}
	}
	own, err := s.dir.Grants(ctx, admin.TargetDL, g.Name)
	if err != nil {
		pb, ok := s.part(w, r, se, err)
		if !ok {
			return v, false
		}
		var refused *admin.Refused
		if errors.As(err, &refused) {
			pb.Message = lg.T("The server does not show you who can write to this list.")
		}
		v.Problem = pb
		return v, true
	}
	add(own, "", "")
	if parentsErr != nil {
		if gone(parentsErr) {
			return v, false
		}
		v.Unread = append(v.Unread, lg.T("the lists that contain it"))
	}
	for _, p := range parents {
		gs, err := s.dir.Grants(ctx, admin.TargetDL, p.Name)
		if gone(err) {
			return v, false
		}
		if err != nil {
			v.Unread = append(v.Unread, p.Name)
			continue
		}
		add(gs, lg.Tf("from the list %s", p.Name), lg.Tf("the list %s", p.Name))
	}
	if gs, err := s.dir.Grants(ctx, admin.TargetDomain, domainPart(g.Name)); gone(err) {
		return v, false
	} else if err != nil {
		v.Unread = append(v.Unread, lg.T("the domain"))
	} else {
		add(gs, lg.T("from the domain"), lg.T("the domain"))
	}
	if gs, err := s.dir.Grants(ctx, admin.TargetGlobal, ""); gone(err) {
		return v, false
	} else if err != nil {
		v.Unread = append(v.Unread, lg.T("the global configuration"))
	} else {
		add(gs, lg.T("from the global configuration"), lg.T("the global configuration"))
	}
	return v, true
}

// readMilter reads zimbraMilterServerEnabled as each mail server runs with it (the global
// configuration applied). A server the console cannot read, or whose value it does not see, leaves
// the milter unknown; so does a list of mail servers it cannot read, or an empty one (a delegated
// administrator lists none). It returns false when the session is gone and the answer is written.
func (s *Server) readMilter(w http.ResponseWriter, r *http.Request, se *session, v *sendersView) bool {
	ctx := r.Context()
	names, err := s.dir.MailServers(ctx)
	if errors.Is(err, admin.ErrSession) {
		s.expired(w, r, se)
		return false
	}
	if err != nil || len(names) == 0 {
		return true
	}
	known := true
	for _, name := range names {
		sv, err := s.dir.Server(ctx, name)
		if errors.Is(err, admin.ErrSession) {
			s.expired(w, r, se)
			return false
		}
		if err != nil {
			known = false
			continue
		}
		switch strings.ToUpper(sv.Effective.Get("zimbraMilterServerEnabled")) {
		case "TRUE":
		case "FALSE":
			v.MilterOff = append(v.MilterOff, name)
		default:
			known = false
		}
	}
	v.MilterKnown = known
	return true
}

// --- The gestures: adding and removing a rule ---

// sendersNow reads the rules again for a gesture, as the page reads them, the milter aside.
func (s *Server) sendersNow(w http.ResponseWriter, r *http.Request, se *session, g *admin.Group) (sendersView, bool) {
	parents, err := s.dir.GroupMemberships(r.Context(), g.Name)
	if errors.Is(err, admin.ErrSession) {
		s.expired(w, r, se)
		return sendersView{}, false
	}
	return s.readSenders(w, r, se, g, parents, err)
}

// nameless: the grantee types without a name, all and pub; the console matches them by type alone.
func nameless(granteeType string) bool {
	return granteeType == admin.GranteeAll || granteeType == admin.GranteePublic
}

// sameSender: the same right, grantee and refusal or allowance.
func sameSender(a, b admin.Grant) bool {
	return a.Right == b.Right && a.GranteeType == b.GranteeType && a.Deny == b.Deny &&
		(nameless(a.GranteeType) || strings.EqualFold(a.Grantee, b.Grantee))
}

// addressGrantee says what an address is (c3): an account of this server (usr), else a list (grp),
// else, when both readings say plainly that it is neither (NO_SUCH_ACCOUNT, then
// NO_SUCH_DISTRIBUTION_LIST), an outside address (email). Any other answer, a refusal first, is the
// error: the console does not guess.
func (s *Server) addressGrantee(ctx context.Context, addr string) (string, string, error) {
	a, err := s.dir.Account(ctx, addr)
	if err == nil {
		return admin.GranteeAccount, a.Name, nil
	}
	if !errors.Is(err, admin.ErrNotFound) {
		return "", "", err
	}
	l, err := s.dir.GroupMembers(ctx, addr, 0, 1)
	if err == nil {
		return admin.GranteeGroup, l.Name, nil
	}
	if !errors.Is(err, admin.ErrNotFound) {
		return "", "", err
	}
	return admin.GranteeEmail, addr, nil
}

// domainGrantee: a domain of this server (dom), else, when the server says plainly it has none of
// that name, an outside domain (edom). Any other answer is the error.
func (s *Server) domainGrantee(ctx context.Context, name string) (string, string, error) {
	d, err := s.dir.Domain(ctx, name)
	if err == nil {
		return admin.GranteeDomain, d.Name, nil
	}
	if !errors.Is(err, admin.ErrNotFound) {
		return "", "", err
	}
	return admin.GranteeExtDomain, name, nil
}

// validDomainName: a name with a dot inside, without @, space or slash.
func validDomainName(d string) bool {
	return strings.Contains(d, ".") && !strings.HasPrefix(d, ".") && !strings.HasSuffix(d, ".") && !strings.ContainsAny(d, "@ \t\r\n/")
}

// senderFields: what the effect page carries to the gesture.
var senderFields = []string{"id", "qui", "valeur", "refuser"}

// effectView is the page that says what a rule changes before it is set: one click, no code, for
// the right gives no administration power.
type effectView struct {
	Action  string
	Summary []string
	Back    string
	Fields  [][2]string
}

func senderAudit(gr admin.Grant) map[string]any {
	return map[string]any{"type": gr.GranteeType, "beneficiaire": gr.Grantee, "refus": gr.Deny}
}

// addListSender sets a rule of who can write to the list. The rules are read again first: the
// same rule twice sends nothing; on a list without any rule read (open, or that the console cannot
// read whole), the rule goes through the effect page, unless it allows anyone (n1), which changes
// nothing for the senders. The server judges whether the administrator may grant it.
func (s *Server) addListSender(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	g, ok := s.listForPost(w, r, se)
	if !ok {
		return
	}
	lg := lang(r)
	back := s.prefix + "/listes/" + url.PathEscape(g.Name)
	value := strings.ToLower(strings.TrimSpace(r.PostFormValue("valeur")))
	gr := admin.Grant{TargetType: admin.TargetDL, Target: g.Name, Right: sendRight, Deny: r.PostFormValue("refuser") == "on"}
	var err error
	switch r.PostFormValue("qui") {
	case "adresse":
		if !validAddress(value) {
			s.listAgain(w, r, se, g.Name, http.StatusBadRequest, &problem{"Give a full address, like firstname@domain.", ""})
			return
		}
		gr.GranteeType, gr.Grantee, err = s.addressGrantee(ctx, value)
	case "membres":
		gr.GranteeType, gr.Grantee = admin.GranteeGroup, g.Name
	case "domaine":
		if !validDomainName(value) {
			s.listAgain(w, r, se, g.Name, http.StatusBadRequest, &problem{"Give a domain name, like example.com.", ""})
			return
		}
		gr.GranteeType, gr.Grantee, err = s.domainGrantee(ctx, value)
	case "comptes":
		gr.GranteeType = admin.GranteeAll
	case "public":
		gr.GranteeType = admin.GranteePublic
	default:
		s.listAgain(w, r, se, g.Name, http.StatusBadRequest, &problem{"Choose who the rule is for.", ""})
		return
	}
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			pb.Message = lg.Tf("The console cannot tell what %s is: nothing was done.", value)
			s.listAgain(w, r, se, g.Name, status, pb)
		}
		return
	}
	cur, ok := s.sendersNow(w, r, se, g)
	if !ok {
		return
	}
	if slices.ContainsFunc(cur.Rules, func(x senderRule) bool { return x.Place == "" && sameSender(x.Grant, gr) }) {
		s.done(w, r, se, "This rule is already on the list.", back)
		return
	}
	if len(cur.Rules) == 0 && (gr.Deny || gr.GranteeType != admin.GranteePublic) && r.PostFormValue("effet") == "" {
		who := senderWho(lg, g, gr)
		var says []string
		if gr.Deny {
			says = append(says, lg.Tf("Refuse: %s.", who),
				lg.T("This refusal alone closes the list to everyone: once a rule exists, a sender no rule allows is refused."))
		} else {
			says = append(says, lg.Tf("Allow to write: %s.", who),
				lg.T("From now on, the list only accepts mail from the senders a rule allows; any other is refused."))
			if gr.GranteeType == admin.GranteeAll {
				says = append(says, lg.T("Senders outside this server can no longer write to it."))
			}
		}
		if cur.Problem != nil {
			says = append(says, lg.T("The server does not show you who can write to this list: the console cannot tell what this rule changes."))
		} else if len(cur.Unread) > 0 {
			says = append(says, lg.Tf("The console cannot read everything: other rules may apply (%s).", cur.Unknown()))
		}
		var fields [][2]string
		for _, n := range senderFields {
			if v := r.PostFormValue(n); v != "" {
				fields = append(fields, [2]string{n, v})
			}
		}
		s.render(w, r, se, http.StatusOK, "effet", page{Section: "domaines", Title: "Confirm the rule",
			Data: effectView{Action: r.URL.Path, Summary: says, Back: back, Fields: fields}})
		return
	}
	act, err := s.begin(r, se, "list.sender.add", []string{"GrantRight"}, &Target{Type: "dl", ID: g.ID, Name: g.Name}, nil)
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	err = s.dir.GrantRight(ctx, gr)
	act.End(err, senderAudit(gr))
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.listAgain(w, r, se, g.Name, status, pb)
		}
		return
	}
	s.done(w, r, se, "Rule added.", back)
}

// removeListSender removes a rule of the list, found again among its grants with the modifiers
// read: RevokeRight matches them. The message says what remains: rules held elsewhere, what the
// console cannot read, or a list open again to anyone.
func (s *Server) removeListSender(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	g, ok := s.listForPost(w, r, se)
	if !ok {
		return
	}
	lg := lang(r)
	back := s.prefix + "/listes/" + url.PathEscape(g.Name)
	want := admin.Grant{Right: sendRight, GranteeType: r.PostFormValue("type"),
		Grantee: strings.ToLower(strings.TrimSpace(r.PostFormValue("beneficiaire"))), Deny: r.PostFormValue("refus") == "1"}
	own, err := s.dir.Grants(ctx, admin.TargetDL, g.Name)
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.listAgain(w, r, se, g.Name, status, pb)
		}
		return
	}
	i := slices.IndexFunc(own, func(x admin.Grant) bool { return sameSender(x, want) })
	if i < 0 {
		s.listAgain(w, r, se, g.Name, http.StatusNotFound, &problem{"This rule is no longer on the list.", ""})
		return
	}
	gr := own[i]
	gr.TargetType, gr.Target = admin.TargetDL, g.Name
	act, err := s.begin(r, se, "list.sender.remove", []string{"RevokeRight"}, &Target{Type: "dl", ID: g.ID, Name: g.Name}, nil)
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	err = s.dir.RevokeRight(ctx, gr)
	act.End(err, senderAudit(gr))
	if err != nil {
		if errors.Is(err, admin.ErrNotFound) {
			s.listAgain(w, r, se, g.Name, http.StatusNotFound, &problem{"This rule is no longer on the list.", ""})
			return
		}
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.listAgain(w, r, se, g.Name, status, pb)
		}
		return
	}
	cur, ok := s.sendersNow(w, r, se, g)
	if !ok {
		return
	}
	message := lg.T("Rule removed.")
	switch {
	case cur.Open():
		message = lg.T("Rule removed: anyone can write to this list again, the outside included.")
	case !slices.ContainsFunc(cur.Rules, func(x senderRule) bool { return x.Place == "" }):
		if places := cur.elsewhere(); places != "" {
			message += " " + lg.Tf("Rules held elsewhere still apply (%s).", places)
		}
		if len(cur.Unread) > 0 {
			message += " " + lg.Tf("The console cannot read everything: other rules may apply (%s).", cur.Unknown())
		}
	}
	s.done(w, r, se, message, back)
}
