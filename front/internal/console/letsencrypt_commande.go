// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// An order on the summary of the controls (docs/admin/certificats.md, § 6.2 to § 6.4): the dry run,
// "Obtenir" or "Renouveler". The console keeps the summary in the session, so that the second
// confirmation says what the agent proposed, and refuses a name it did not; the agent checks it all
// again, answers at once, and runs the order in the background, which the page follows.

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// orderActions: the field action of the form, and the agent's action.
var orderActions = map[string]string{
	"essai": acmeadmin.ActionTry, "obtenir": acmeadmin.ActionObtain, "renouveler": acmeadmin.ActionRenew,
}

// summaryGone: the summary the console no longer keeps.
var summaryGone = i18n.Mark("This summary is no longer kept: it lasts 10 min, serves one order, and other checks replace it. Do the checks again.")

// keepSummary keeps the summary of controls that succeeded, in place of the one before.
func (s *Server) keepSummary(se *session, sum acmeadmin.Summary) {
	s.mu.Lock()
	se.acmeSummary = &sum
	s.mu.Unlock()
}

// keptSummary: the summary kept, nil once it expired.
func (s *Server) keptSummary(se *session) *acmeadmin.Summary {
	s.mu.Lock()
	defer s.mu.Unlock()
	if k := se.acmeSummary; k != nil && !s.now().Before(k.Expires) {
		se.acmeSummary = nil
	}
	return se.acmeSummary
}

// forgetSummary forgets the summary id, and not one that other controls kept since.
func (s *Server) forgetSummary(se *session, id string) {
	s.mu.Lock()
	if se.acmeSummary != nil && se.acmeSummary.ID == id {
		se.acmeSummary = nil
	}
	s.mu.Unlock()
}

// proposedOf: the names the summary proposes, in its order, the server's first.
func proposedOf(sum acmeadmin.Summary) []string {
	var out []string
	for _, n := range sum.Names {
		if n.Proposed {
			out = append(out, n.Name)
		}
	}
	return out
}

// chosenNames reads the names checked: in lower case, each one the summary proposes, the server's
// always, in the order of the summary.
func chosenNames(l *i18n.Lang, sum acmeadmin.Summary, checked []string) ([]string, *problem) {
	proposed := proposedOf(sum)
	if len(proposed) == 0 {
		return nil, &problem{l.T("The checks propose no name: nothing can be ordered."), ""}
	}
	want := map[string]bool{proposed[0]: true}
	for _, n := range checked {
		k := strings.ToLower(strings.TrimSpace(n))
		if !slices.Contains(proposed, k) {
			return nil, &problem{l.Tf("“%.100s” is not a name that the checks propose.", n), ""}
		}
		want[k] = true
	}
	var out []string
	for _, n := range proposed {
		if want[n] {
			out = append(out, n)
		}
	}
	return out, nil
}

// issuerEnv: the environment of Let's Encrypt that the issuer's organization names, read in its
// distinguished name as the gesture etat gives it (escapes included); "" for any other issuer.
func issuerEnv(dn string) string {
	for _, o := range dnValues(dn, "O") {
		switch o {
		case "Let's Encrypt":
			return acmeadmin.EnvProduction
		case "(STAGING) Let's Encrypt":
			return acmeadmin.EnvTry
		}
	}
	return ""
}

// dnValues: the values of the attribute typ in a distinguished name, unescaped. A separator after a
// backslash is part of a value.
func dnValues(dn, typ string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if k, v, ok := strings.Cut(cur.String(), "="); ok && k == typ {
			out = append(out, v)
		}
		cur.Reset()
	}
	for i := 0; i < len(dn); i++ {
		switch c := dn[i]; {
		case c == '\\' && i+1 < len(dn):
			i++
			cur.WriteByte(dn[i])
		case c == ',' || c == '+':
			flush()
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return out
}

// Required is the server's name, always in the certificate; Optional, the other names proposed.
func (v acmeRecapView) Required() string {
	if p := proposedOf(v.Summary); len(p) > 0 {
		return p[0]
	}
	return ""
}

func (v acmeRecapView) Optional() []string {
	if p := proposedOf(v.Summary); len(p) > 1 {
		return p[1:]
	}
	return nil
}

// IsChosen: the name is checked.
func (v acmeRecapView) IsChosen(n string) bool { return slices.Contains(v.Chosen, n) }

// Renewable: the certificate deployed is Let's Encrypt's, in the environment of the summary. Only
// then is « Renouveler » offered, in place of « Obtenir » (§ 6.4).
func (v acmeRecapView) Renewable() bool {
	in := v.Summary.Installed
	return in != nil && in.Deployed != nil && issuerEnv(in.Deployed.Issuer) == v.Summary.Env
}

func (s *Server) renderRecap(w http.ResponseWriter, r *http.Request, se *session, v acmeRecapView, status int) {
	v.Fresh = s.fresh(se)
	s.render(w, r, se, status, "certificat-letsencrypt-recap", page{Section: "certificats", Title: "Summary", Data: v})
}

// letsEncryptRecap: GET …/letsencrypt/recapitulatif, the summary kept in the session, all its names
// checked, without asking the agent: after a dry run, or a page left. Without one, the controls.
func (s *Server) letsEncryptRecap(w http.ResponseWriter, r *http.Request, se *session) {
	sv, ok := s.letsEncryptServer(w, r, se)
	if !ok {
		return
	}
	sum := s.keptSummary(se)
	if sum == nil {
		v := acmeView{Server: sv.Name, Form: acmeForm{Env: acmeadmin.EnvProduction, KeyBits: 2048}}
		v.Form.Problem, v.Form.Status = &problem{lang(r).T(summaryGone), ""}, http.StatusConflict
		s.showLetsEncrypt(w, r, se, sv, v)
		return
	}
	s.renderRecap(w, r, se, acmeRecapView{Server: sv.Name, Back: s.letsEncryptURL(sv), Summary: *sum, Chosen: proposedOf(*sum)},
		http.StatusOK)
}

// modeSummary: what the second confirmation of "Obtenir" or "Renouveler" says of the mode.
var modeSummary = map[string]string{
	acmeadmin.ModeAuto:   i18n.Mark("Automatic renewal: the agent will renew it alone, from 2/3 of its life, with the names that the rule keeps that day, without the names unchecked here."),
	acmeadmin.ModeManual: i18n.Mark("Renewal by hand: the agent will not renew it; an administrator will, through the checks then “Renew”."),
}

// orderSummary is what the second confirmation says, from the summary the console kept.
func orderSummary(l *i18n.Lang, sv *admin.Server, sum acmeadmin.Summary, action, env, mode string, names []string) string {
	list := l.Tf("RSA key of %d bits, names (%d): %s.", sum.KeyBits, len(names), strings.Join(names, ", "))
	if action == acmeadmin.ActionTry {
		return l.Tf("Dry run of a Let's Encrypt certificate for %s, in the test environment, %s Nothing is deployed: the test certificate is thrown away.", sv.Name, list)
	}
	verb := l.T("Obtain")
	if action == acmeadmin.ActionRenew {
		verb = l.T("Renew")
	}
	b := l.Tf("%s a Let's Encrypt certificate (%s) for %s, %s", verb, envWord(l, env), sv.Name, list)
	if env == acmeadmin.EnvTry {
		b += " " + l.T("A test certificate is recognised by no browser: it is deployed all the same.")
	}
	if in := sum.Installed; in != nil {
		if d := in.Deployed; d != nil {
			b += " " + l.Tf("It replaces the deployed certificate, %s, kept as the previous one.", shortPrint(d.Fingerprint))
			if action == acmeadmin.ActionRenew {
				b += " " + changedNames(l, *d, names)
			}
		}
		if c := in.Commercial; c != nil && !c.KeyMatches {
			b += " " + l.T("A commercial request is waiting for an authority: the deployment loses it.")
		}
	}
	b += " " + l.Tf("The proxy and the MTA take it at once; LDAP and mailboxd at their restart, in the window (%s).", windowWordsIn(l, sum.Window))
	if sum.NowFirst {
		b += " " + l.T("The certificate they still serve expires before the next window: their restart will be proposed at once.")
	}
	if m, ok := modeSummary[mode]; ok {
		b += " " + l.T(m)
	}
	return b
}

// changedNames: the names chosen that the certificate deployed does not carry, and its names that
// are not chosen, without case.
func changedNames(l *i18n.Lang, d acmeadmin.Cert, names []string) string {
	var in, out []string
	deployed := make([]string, len(d.Names))
	for i, n := range d.Names {
		deployed[i] = strings.ToLower(n)
	}
	for _, n := range names {
		if !slices.Contains(deployed, strings.ToLower(n)) {
			in = append(in, n)
		}
	}
	for _, n := range deployed {
		if !slices.ContainsFunc(names, func(c string) bool { return strings.ToLower(c) == n }) {
			out = append(out, n)
		}
	}
	words := func(list []string) string {
		if len(list) == 0 {
			return l.T("none")
		}
		return strings.Join(list, ", ")
	}
	t := l.Tf("Names that come in: %s; that go out: %s.", words(in), words(out))
	if d.OtherNames > 0 {
		t += " " + l.T("The deployed certificate carries other names, which the agent does not list.")
	}
	return t
}

// orderDone: the message once the agent took the order.
var orderDone = map[string]string{
	acmeadmin.ActionTry:    i18n.Mark("Dry run started. The top of this page says where it stands."),
	acmeadmin.ActionObtain: i18n.Mark("Order started. The top of this page says where it stands."),
	acmeadmin.ActionRenew:  i18n.Mark("Renewal started. The top of this page says where it stands."),
}

// letsEncryptOrder: POST …/letsencrypt/commande. What the console can refuse, it refuses before
// asking anything; then the second confirmation, the audit, and the agent.
func (s *Server) letsEncryptOrder(w http.ResponseWriter, r *http.Request, se *session) {
	sv, ok := s.letsEncryptServer(w, r, se)
	if !ok {
		return
	}
	controls := acmeView{Server: sv.Name, Form: acmeForm{Env: acmeadmin.EnvProduction, KeyBits: 2048}}
	action, known := orderActions[r.PostFormValue("action")]
	if !known {
		controls.Form.Problem, controls.Form.Status = &problem{lang(r).T("Unknown action: trial, obtain or renew."), ""}, http.StatusBadRequest
		s.showLetsEncrypt(w, r, se, sv, controls)
		return
	}
	sum := s.keptSummary(se)
	if sum == nil || sum.ID != r.PostFormValue("recapitulatif") {
		controls.Form.Problem, controls.Form.Status = &problem{lang(r).T(summaryGone), ""}, http.StatusConflict
		s.showLetsEncrypt(w, r, se, sv, controls)
		return
	}
	controls.Form.Env, controls.Form.KeyBits = sum.Env, sum.KeyBits
	mode := acmeadmin.WordOf(r.PostFormValue("mode"))
	v := acmeRecapView{Server: sv.Name, Back: s.letsEncryptURL(sv), Summary: *sum, Chosen: r.PostForm["noms"], Mode: mode}
	names, pb := chosenNames(lang(r), *sum, r.PostForm["noms"])
	req := acmeadmin.OrderRequest{Summary: sum.ID, Names: names}
	if action != acmeadmin.ActionTry {
		// The mode of its renewal, which the form checks automatic by default (§ 6.5); the dry run,
		// which deploys nothing, takes none.
		req.Mode = mode
	} else {
		mode = ""
	}
	switch {
	case pb != nil:
	case action != acmeadmin.ActionTry && mode != acmeadmin.ModeAuto && mode != acmeadmin.ModeManual:
		pb = &problem{lang(r).T("The renewal of this certificate is automatic or by hand: choose one of the two."), ""}
	case action == acmeadmin.ActionRenew && !v.Renewable():
		pb = &problem{lang(r).T("“Renew” only applies to a Let's Encrypt certificate in service, of the environment of the summary: “Obtain” is what is needed."), ""}
	default:
		if err := req.Fits(); err != nil {
			pb = &problem{lang(r).T("Too many names chosen for a request to the agent: uncheck some."), err.Error()}
		}
	}
	if pb != nil {
		v.Problem = pb
		s.renderRecap(w, r, se, v, http.StatusBadRequest)
		return
	}
	v.Chosen = names
	if !s.acme.Available() {
		s.showLetsEncrypt(w, r, se, sv, controls)
		return
	}
	env := sum.Env
	if action == acmeadmin.ActionTry {
		env = acmeadmin.EnvTry
	}
	if !s.secondConfirmation(w, r, se, confirmable{Section: "certificats", Back: v.Back,
		Fields: []string{"action", "recapitulatif", "noms", "mode"}, Wait: lang(r).T(waitOrder)}, orderSummary(lang(r), sv, *sum, action, env, mode, names)) {
		return
	}
	before := admin.Attrs{"environnement": {env}, "taille": {strconv.Itoa(sum.KeyBits)}, "recapitulatif": {sum.ID}, "noms": names}
	if mode != "" {
		before["mode"] = []string{mode}
	}
	if in := sum.Installed; action != acmeadmin.ActionTry && in != nil && in.Deployed != nil {
		// The fingerprint after is the agent's, in the fin line of its journal: the console learns it
		// only once the order ends.
		before["empreinte_avant"] = []string{in.Deployed.Fingerprint}
	}
	act, err := s.begin(r, se, action, nil, serverTarget(sv), before)
	if err != nil {
		s.auditDown(w, r, se, "certificats", err)
		return
	}
	_, command, err := s.acme.Order(r.Context(), s.acmeCaller(se), action, req)
	act.End(err, commandAfter(command, nil))
	s.dropCertReadings(sv.ID)
	if err != nil {
		if s.acmeWhole(w, r, se, sv, err) {
			return
		}
		status, pb, _ := acmeProblem(lang(r), err, sv.Name)
		switch acmeadmin.ReasonOf(err) {
		case acmeadmin.ReasonSummary:
			s.forgetSummary(se, sum.ID)
			controls.Form.Problem, controls.Form.Status = pb, status
			s.showLetsEncrypt(w, r, se, sv, controls)
			return
		case acmeadmin.ReasonNoAccount:
			v.NoAccount = env
		}
		v.Problem = pb
		s.renderRecap(w, r, se, v, status)
		return
	}
	if action != acmeadmin.ActionTry {
		s.forgetSummary(se, sum.ID)
	}
	s.done(w, r, se, orderDone[action], s.letsEncryptURL(sv))
}
