// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// Resetting an account's second factor: the first recourse of a user who lost their phone. The
// console only resets (ClearTwoFactorAuthData): it never sets a secret nor enables the second
// factor, and sends neither DisableTwoFactorAuth nor ModifyAccount on these attributes.

const tfaEnabled = "zimbraTwoFactorAuthEnabled"

// twoFactorData: what remains of a second factor. GetAccount says that each exists, never its value.
var twoFactorData = []struct{ Attr, Label string }{
	{"zimbraTwoFactorAuthSecret", i18n.Mark("a secret")},
	{"zimbraTwoFactorAuthScratchCodes", i18n.Mark("backup codes")},
	{"zimbraAppSpecificPassword", i18n.Mark("application passwords|held")},
	{"zimbraTwoFactorAuthTrustedDevices", i18n.Mark("trusted devices")},
}

// twoFactorRights: the rights ClearTwoFactorAuthData asks for, one per attribute it changes; the
// model « Admin de domaine » grants them on the domain.
var twoFactorRights = []string{"set.account.zimbraTwoFactorAuthEnabled", "set.account.zimbraTwoFactorAuthSecret",
	"set.account.zimbraTwoFactorAuthScratchCodes", "set.account.zimbraAppSpecificPassword",
	"set.account.zimbraTwoFactorAuthTrustedDevices"}

type twoFactorView struct {
	Enabled  bool
	Present  []string // what remains, in words
	Can      bool     // the administrator holds the five rights on the account
	Refusal  string   // why the console does not offer it, though the rights are held
	Required bool     // the account or its class demands the second factor
}

// Show: the card appears when there is something to reset, to whom holds the rights.
func (v twoFactorView) Show() bool { return v.Can && (v.Enabled || len(v.Present) > 0) }

func twoFactorPresent(a admin.Attrs) (labels, attrs []string) {
	for _, d := range twoFactorData {
		if a.Get(d.Attr) != "" {
			labels = append(labels, d.Label)
			attrs = append(attrs, d.Attr)
		}
	}
	return labels, attrs
}

func canClearTwoFactor(rg admin.Rights) bool {
	for _, r := range twoFactorRights {
		if !rg.CanSet(strings.TrimPrefix(r, "set.account.")) {
			return false
		}
	}
	return true
}

func (s *Server) twoFactorView(r *http.Request, se *session, a *admin.Account, rg admin.Rights, required bool) twoFactorView {
	v := twoFactorView{Enabled: a.Attrs.Bool(tfaEnabled), Can: canClearTwoFactor(rg), Required: required}
	present, _ := twoFactorPresent(a.Attrs)
	for _, p := range present {
		v.Present = append(v.Present, lang(r).T(p))
	}
	if !v.Show() {
		return v
	}
	switch {
	case a.ID == se.who.ID:
		v.Refusal = lang(r).T("Your own second factor is managed in the webmail.")
	case !se.who.Global && s.adminAccount(r, se, a):
		v.Refusal = lang(r).T("This is the account of an administrator: only a global administrator resets their second factor. Resetting it, then changing the password, would be taking their place, with their rights.")
	}
	return v
}

// twoFactorState: what the journal keeps, before and after: the state, and which data exist.
func twoFactorState(a admin.Attrs) map[string]any {
	_, present := twoFactorPresent(a)
	if present == nil {
		present = []string{}
	}
	state := "FALSE"
	if a.Bool(tfaEnabled) {
		state = "TRUE"
	}
	return map[string]any{tfaEnabled: state, "donnees": present}
}

// destroyLeft: the minutes left of the window of the destructive gestures; 0 when it is closed.
func (s *Server) destroyLeft(se *session) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if left := destroyWindow - s.now().Sub(se.reauth); !se.reauth.IsZero() && left > 0 {
		return int(left.Minutes()) + 1
	}
	return 0
}

type twoFactorRecapView struct {
	Account   *admin.Account
	Domain    string
	TwoFactor twoFactorView
	Window    int
}

func (s *Server) clearTwoFactor(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	a, err := s.dir.Account(ctx, r.PathValue("compte"))
	if err != nil {
		s.notFound(w, r, se, "domaines", asAbsent(err))
		return
	}
	v := s.accountView(r, se, a)
	tf := v.TwoFactor
	target := s.prefix + "/comptes/" + url.PathEscape(a.Name)
	switch {
	case !tf.Can:
		s.accountAgain(w, r, se, a, http.StatusForbidden, &problem{lang(r).Tf("Resetting the second factor requires, on this account, the right to set each of these attributes: %s. A global administrator adds them from the rights of the domain.", strings.Join(twoFactorRights, ", ")), ""}, nil)
		return
	case !tf.Enabled && len(tf.Present) == 0:
		s.done(w, r, se, lang(r).T("This account has no second factor: nothing to reset."), target)
		return
	case tf.Refusal != "":
		s.accountAgain(w, r, se, a, http.StatusForbidden, &problem{tf.Refusal, ""}, nil)
		return
	}
	if r.PostFormValue("certain") == "" {
		s.render(w, r, se, http.StatusOK, "second-facteur-recap", page{Section: "domaines", Title: "Reset the second factor",
			Data: twoFactorRecapView{Account: a, Domain: v.Domain, TwoFactor: tf, Window: s.destroyLeft(se)}})
		return
	}
	summary := lang(r).Tf("Reset the second factor of %s: it is turned off; its secret, backup codes, application passwords and trusted devices are erased.", a.Name)
	if !s.reauthenticated(w, r, se, confirmable{Section: "domaines", Back: target, Fields: []string{"certain"}}, summary) {
		return
	}
	// The intention says the state and which data exist, never a value.
	act, err := s.audit.Begin(Event{ID: admin.RequestID(ctx), Admin: &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated}, Session: sessionHash(se.id),
		IP: se.ip, Agent: agent(r), Action: "account.second_factor.reset", SOAP: []string{"ClearTwoFactorAuthData"},
		Target: &Target{Type: "account", ID: a.ID, Name: a.Name}, Before: twoFactorState(a.Attrs)})
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	err = s.dir.ClearTwoFactorAuth(ctx, a.ID)
	var res map[string]any
	if err == nil {
		res = map[string]any{"resultat": "reset"}
		if na, rerr := s.dir.Account(ctx, a.Name); rerr == nil {
			res = twoFactorState(na.Attrs)
		}
	}
	act.End(err, res)
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.accountAgain(w, r, se, a, status, pb, nil)
		}
		return
	}
	s.done(w, r, se, lang(r).Tf("Second factor of %s reset. Their open sessions stay open: “Sessions and lock” closes them.", a.Name), target)
}

// --- The five rights, for the roles made before the model granted them ---

// twoFactorGap: a grantee that holds domainAdminRights on the domain, without some of the five
// rights of the second factor. A right explicitly refused is not offered again.
type twoFactorGap struct {
	Grantee, GranteeType, Who string
	Missing                   []string
}

func twoFactorGaps(l *i18n.Lang, grants []admin.Grant) []twoFactorGap {
	type key struct{ t, g string }
	held, denied := map[key]map[string]bool{}, map[key]map[string]bool{}
	names := map[key]string{}
	var order []key
	for _, g := range grants {
		k := key{g.GranteeType, strings.ToLower(g.Grantee)}
		if held[k] == nil {
			held[k], denied[k], names[k] = map[string]bool{}, map[string]bool{}, g.Grantee
			order = append(order, k)
		}
		if g.Deny {
			denied[k][g.Right] = true
		} else {
			held[k][g.Right] = true
		}
	}
	var out []twoFactorGap
	for _, k := range order {
		if !held[k]["domainAdminRights"] || denied[k]["domainAdminRights"] || k.g == "" {
			continue
		}
		var missing []string
		for _, r := range twoFactorRights {
			if !held[k][r] && !denied[k][r] {
				missing = append(missing, r)
			}
		}
		if len(missing) > 0 {
			out = append(out, twoFactorGap{Grantee: names[k], GranteeType: k.t, Who: granteeLabelIn(l, k.t), Missing: missing})
		}
	}
	return out
}

// addTwoFactorRights grants, on a domain, what a grantee lacks of the five rights: a global
// administrator's gesture, after the second confirmation; one right.grant per right.
func (s *Server) addTwoFactorRights(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	t, ok := s.rightsTarget(lang(r), admin.TargetDomain, r.PathValue("domaine"))
	if !ok {
		http.Error(w, lang(r).T("unknown target"), http.StatusBadRequest)
		return
	}
	fresh := grantInput{GranteeType: admin.GranteeAccount}
	if !se.who.Global {
		s.renderRights(w, r, se, t, http.StatusForbidden, &problem{"Only a global administrator adds these rights.", ""}, fresh)
		return
	}
	grants, err := s.dir.Grants(ctx, t.Type, t.Name)
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.renderRights(w, r, se, t, status, pb, fresh)
		}
		return
	}
	who, typ := strings.TrimSpace(r.PostFormValue("beneficiaire")), r.PostFormValue("type_beneficiaire")
	gaps := twoFactorGaps(lang(r), grants)
	i := slices.IndexFunc(gaps, func(g twoFactorGap) bool { return g.GranteeType == typ && strings.EqualFold(g.Grantee, who) })
	if i < 0 {
		s.done(w, r, se, lang(r).Tf("Nothing to add: %s already holds these rights on %s, or no longer has domainAdminRights there.", who, t.Name), t.URL)
		return
	}
	gap := gaps[i]
	summary := lang(r).Tf("Add to %s, %s, the reset of the second factor: %s.", gap.Grantee, t.Where, strings.Join(gap.Missing, ", "))
	if !s.secondConfirmation(w, r, se, confirmable{Section: t.Section, Back: t.URL, Fields: []string{"beneficiaire", "type_beneficiaire"}}, summary) {
		return
	}
	var done []string
	for _, right := range gap.Missing {
		g := admin.Grant{TargetType: t.Type, Target: t.Name, GranteeType: gap.GranteeType, Grantee: gap.Grantee, Right: right}
		what := map[string]any{"beneficiaire": g.Grantee, "type": g.GranteeType, "droit": g.Right}
		act, err := s.audit.Begin(Event{ID: admin.RequestID(ctx), Admin: &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated}, Session: sessionHash(se.id),
			IP: se.ip, Agent: agent(r), Action: "right.grant", SOAP: []string{"GrantRight"}, Target: &Target{Type: t.Type, Name: t.Name}, After: what})
		if err != nil {
			s.auditDown(w, r, se, t.Section, err)
			return
		}
		err = s.dir.GrantRight(ctx, g)
		act.End(err, what)
		if err != nil {
			status, pb, ok := s.fail(w, r, se, err)
			if !ok {
				return
			}
			if gp := grantRefusal(lang(r), err); gp != nil {
				pb = gp
			}
			msg := lang(r).Tf("The server refused “%s”: %s The following rights were not sent.", right, pb.Message)
			if len(done) > 0 {
				msg += " " + lang(r).Tf("Granted rights: %s.", strings.Join(done, ", "))
			}
			s.renderRights(w, r, se, t, status, &problem{msg, pb.Detail}, fresh)
			return
		}
		done = append(done, right)
	}
	s.done(w, r, se, lang(r).Tf("Granted to %s, %s: the reset of the second factor (%s).", gap.Grantee, t.Where, strings.Join(done, ", ")), t.URL)
}
