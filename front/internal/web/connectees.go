// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The « Applications connectées » card of the security settings: the grants of the account, from
// the gateway (passerelle.go), each with what it can still do and a button to remove it.
//
// The card shows when the administrator lets the account connect applications, or when the account
// holds grants, door open or not: closing and removing must always stay possible, and a user must
// see what has access to the mailbox. It shows too, door closed and no grant, while an application
// password of the gateway's that no grant holds is left, older than leftoverGrace, as a closure by
// the administrator leaves them: it opens IMAP and POP, and the visit removes it.
//
// Its states. The administrator lets the account in (allowed): its domain is open, and the account
// not closed. Then, without the second factor and its application passwords, the card says what is
// missing, with a link to the second factor's card. With them, until its user activates MCP, a
// switch: activating gives no application access, each one gets its token afterwards. Activated, the
// list and the creation; and deactivating, which removes the access of every application, and which
// activating again does not give back. A deactivation stays possible whatever the door.
//
// Removal at the visit. What can no longer serve does not stay: a dead grant, one past its end, one
// whose application password is gone from the account, and an application password of the
// gateway's (« MCP — … ») that no grant holds, older than leftoverGrace. The page that shows them
// does not remove them: a GET only reads. Once loaded, it asks, by a POST with its CSRF token, which
// reads both lists again, acts only when both were read whole, and only removes. Removing twice
// removes nothing more. Without JavaScript, a button does the same. When that POST cannot act, the
// list stays as it is, a line says why, and nothing asks again by itself.

// ConnectedView is the card.
type ConnectedView struct {
	CSRF        string
	Unavailable bool // the gateway could not be read
	Door        bool // the administrator lets the account connect applications
	Rows        []ConnectedRow
	// Visit: something can no longer serve, and both lists were read whole: once loaded, the page
	// asks to remove it. Never set on what a removal answers: nothing asks again by itself.
	Visit   bool
	Removed []string // what this visit removed, a sentence each
	Problem string   // why this visit did not remove all it should have
	Retry   bool     // what it could not remove: a button offers to try again
	// Create: the account may connect an application, door open and second factor active with its
	// application passwords. Otherwise, door open, CreateBlocked says why it may not.
	Create        bool
	CreateBlocked string
	// Allowed: the administrator lets the account activate MCP. Activate: allowed, not active, and
	// the second factor ready: the switch shows; not ready, CreateBlocked says why. SecondFactor:
	// what is missing is the second factor, whose card a link opens. Deactivate: MCP is active.
	Allowed, Activate, SecondFactor, Deactivate bool
}

// ConnectedRow is one grant. Renew: it is live, and the account may renew it.
type ConnectedRow struct {
	ID, Name, Created, State, Used string
	Renew                          bool
}

// access is what the account has given out: the gateway's grants, then its application passwords.
type access struct {
	grants    gatewayGrants
	grantsErr error              // the gateway could not be read (errGateway)
	apps      []mail.AppPassword // the application passwords
	secrets   []mail.AppPassword // the MCP secrets, by their names, when they were read
	appsWhole bool               // the application passwords were read
	// secretsWhole: the MCP secrets were read, which is done as soon as a grant holds one or the gateway makes them.
	secretsWhole bool
}

// whole says whether the list of the grant's kind was read: nothing is judged from a list that was not.
func (a access) whole(g gatewayGrant) bool {
	if g.holdsSecret() {
		return a.secretsWhole
	}
	return a.appsWhole
}

// present says which names the account holds: of its MCP secrets, or of its application passwords.
func (a access) present(secret bool) map[string]bool {
	out := map[string]bool{}
	list := a.apps
	if secret {
		list = a.secrets
	}
	for _, p := range list {
		out[p.Name] = true
	}
	return out
}

// holdsSecret says whether a grant holds an MCP secret.
func (g gatewayGrant) holdsSecret() bool { return g.Credential == credentialMCP }

// removal is one thing a visit removes: a grant, with the reason the gateway is given, or an
// application password of the gateway's alone.
type removal struct {
	grant      *gatewayGrant
	reason     string
	appPresent bool // the grant's application password was in the account's list
	app        mail.AppPassword
	secret     bool // the app of a removal without a grant is an MCP secret
}

// stale says what can no longer serve, from the two lists read whole, the gateway's first. Read in
// that order, a creation between the two shows its application password without its grant, which
// the grace spares; read the other way, it would show the grant without its password, and remove a
// grant just given.
func stale(a access, now time.Time) []removal {
	if a.grantsErr != nil || !a.grants.Complete || !a.appsWhole && !a.secretsWhole {
		return nil
	}
	// Each grant is judged by the list of its own kind, and holds the name in that list only: an application password of a
	// secret grant's name is nobody's.
	presentApp, presentSecret := a.present(false), a.present(true)
	heldApp, heldSecret := map[string]bool{}, map[string]bool{}
	var out []removal
	for i := range a.grants.Grants {
		g := &a.grants.Grants[i]
		present, held := presentApp, heldApp
		if g.holdsSecret() {
			present, held = presentSecret, heldSecret
		}
		held[g.AppPassword] = true
		if !a.whole(*g) {
			continue
		}
		if reason := staleReason(*g, present); reason != "" {
			out = append(out, removal{grant: g, reason: reason, appPresent: present[g.AppPassword]})
		}
	}
	for _, p := range a.apps {
		if a.appsWhole && strings.HasPrefix(p.Name, mcpPrefix) && !heldApp[p.Name] && !recent(p.Created, now) {
			out = append(out, removal{app: p})
		}
	}
	for _, p := range a.secrets {
		if a.secretsWhole && strings.HasPrefix(p.Name, mcpPrefix) && !heldSecret[p.Name] && !recent(p.Created, now) {
			out = append(out, removal{app: p, secret: true})
		}
	}
	return out
}

// staleReason is why a grant can no longer serve, or "". A grant whose application password is not
// named as the gateway names them is not judged by it.
func staleReason(g gatewayGrant, present map[string]bool) string {
	switch {
	case g.State == grantDead:
		return reasonDead
	case g.State == grantExpired:
		return reasonExpired
	case g.State == grantLive && strings.HasPrefix(g.AppPassword, mcpPrefix) && !present[g.AppPassword]:
		return reasonAppPasswordGone
	}
	return ""
}

// recent says whether an application password may be a creation in the middle of its writing:
// created less than leftoverGrace ago, or at a date that cannot be read or is still to come (its
// age is then below zero).
func recent(created, now time.Time) bool {
	return created.UnixMilli() <= 0 || now.Sub(created) < leftoverGrace
}

// grantsOf reads the gateway's list, when the front has one. A session refused is the caller's to
// answer; any other failure is kept in the access, for the card to say so.
func (s *Server) grantsOf(r *http.Request, a *access) error {
	if s.gateway == nil {
		return nil
	}
	a.grants, a.grantsErr = s.gatewayGrantsOf(r)
	if errors.Is(a.grantsErr, mail.ErrSession) {
		return a.grantsErr
	}
	if a.grantsErr != nil {
		s.log.Warn("connected applications: list unreadable", "err", a.grantsErr)
	}
	return nil
}

// connectedView is the card, or nil when it does not show. Without the gateway, the access is empty,
// door closed and no grant: no card. state is the account's second factor.
func (s *Server) connectedView(r *http.Request, a access, state mail.TwoFactor, csrf string) *ConnectedView {
	v := &ConnectedView{CSRF: csrf}
	if a.grantsErr != nil {
		v.Unavailable = true
		return v
	}
	left := stale(a, s.now())
	g := a.grants
	if !g.Allowed && !g.Door && len(g.Grants) == 0 && len(left) == 0 {
		return nil
	}
	// A gateway of the first format says nothing of the activation: its door open is all it lets.
	v.Door, v.Allowed, v.Deactivate = g.Door, g.Allowed || g.Door, g.Active
	switch blocked := createBlocked(state, g.Credential == credentialMCP); {
	case v.Door:
		v.CreateBlocked, v.Create = blocked, blocked == ""
	case v.Allowed && !g.Active:
		v.CreateBlocked, v.Activate = blocked, blocked == ""
	}
	v.SecondFactor = v.CreateBlocked == connectNoSecondFactor
	loc := s.store.Timezone(r.Context())
	presentApp, presentSecret := a.present(false), a.present(true)
	for _, g := range a.grants.Grants {
		present := presentApp
		if g.holdsSecret() {
			present = presentSecret
		}
		v.Rows = append(v.Rows, connectedRow(lang(r), g, a.whole(g), present, loc, v.Create))
	}
	v.Visit = len(left) > 0
	return v
}

// connectedRow is a grant as the card shows it. renew: the account may renew a live grant.
func connectedRow(l *i18n.Lang, g gatewayGrant, whole bool, present map[string]bool, loc *time.Location, renew bool) ConnectedRow {
	row := ConnectedRow{ID: g.ID, Name: g.Name, Created: dayText(l, g.Created.In(loc))}
	switch {
	case g.State == grantDead:
		row.State = l.Tf("Stopped: %s", deadCause(l, g.Dead, g.holdsSecret()))
	case g.State == grantExpired:
		row.State = l.Tf("Expired on %s", dayText(l, g.Expires.In(loc)))
	case g.State != grantLive:
		row.State = l.T("Unknown state")
	case whole && staleReason(g, present) == reasonAppPasswordGone && g.Credential == credentialMCP:
		row.State = l.T("Can no longer be used: its MCP secret was removed from the account (password change, or two-factor authentication turned on); connect the application again")
	case whole && staleReason(g, present) == reasonAppPasswordGone:
		row.State = l.T("Can no longer be used: its application password was removed from the account")
	default:
		row.State = l.Tf("Can read your mailbox until %s", dayText(l, g.Expires.In(loc)))
		row.Renew = renew
		row.Used = l.T("never used|grant")
		if g.LastUsed != nil {
			row.Used = l.Tf("used on %s at %s", dayText(l, g.LastUsed.In(loc)), g.LastUsed.In(loc).Format("15:04"))
			if g.LastFrom != "" {
				row.Used = l.Tf("%s from %s", row.Used, g.LastFrom)
			}
		}
	}
	return row
}

// deadCause is why a grant stopped, in the user's words: what it held was a secret MCP or an
// application password.
func deadCause(l *i18n.Lang, dead string, secret bool) string {
	switch {
	case dead == deadRefused && secret:
		return l.T("the mail server refused its MCP secret or your account")
	case dead == deadRefused:
		return l.T("the mail server refused its application password or your account")
	case dead == deadOtherAccount && secret:
		return l.T("its MCP secret opened another account than yours")
	case dead == deadOtherAccount:
		return l.T("its application password opened another account than yours")
	case dead == deadBeforeActivation:
		return l.T("it is not part of the current MCP activation on your account")
	}
	return l.T("the mail server refused it")
}

// removedText says what a removal took away, and why.
func removedText(l *i18n.Lang, m removal, loc *time.Location) string {
	if m.grant == nil {
		return l.Tf("The application password “%s”, created on %s, that no grant held. "+
			"If it had been created by hand under this name, for a mail client, that client will have to receive a new one.",
			m.app.Name, dayText(l, m.app.Created.In(loc)))
	}
	g := m.grant
	var cause string
	switch m.reason {
	case reasonExpired:
		cause = l.Tf("its expiry had passed, on %s", dayText(l, g.Expires.In(loc)))
	case reasonAppPasswordGone:
		cause = l.Tf("its application password, “%s”, had been removed from the account", g.AppPassword)
		if g.Credential == credentialMCP {
			cause = l.Tf("its MCP secret, “%s”, had been removed from the account (password change, or two-factor authentication turned on)", g.AppPassword)
		}
	default:
		cause = deadCause(l, g.Dead, g.holdsSecret())
	}
	return l.Tf("“%s”, created on %s. Its access could no longer be used: %s. The application that held it no longer reads your mailbox.",
		g.Name, dayText(l, g.Created.In(loc)), cause)
}

// The lines of a visit that removed nothing, or not all.
var (
	visitExpired     = i18n.Mark("Nothing was removed: this page has expired. Reload it.")
	visitUnavailable = i18n.Mark("Nothing was removed: the connected applications service is not answering. Try again later.")
	visitIncomplete  = i18n.Mark("Nothing was removed: a grant could not be read, and the list does not allow judging.")
	visitNoSecrets   = i18n.Mark("Nothing was removed: the list of your MCP secrets could not be read.")
	visitNoApps      = i18n.Mark("Nothing was removed: the list of your application passwords could not be read.")
	visitMailbox     = i18n.Mark("Nothing was removed: the mail server did not answer. Try again later.")
	visitPartial     = i18n.Mark("Part of it could not be removed for now.")
	appLeftBehind    = i18n.Mark(" Its application password, now unusable, could not be removed from the account; it will be at a later visit to this page.")
)

// connectedVisit removes what can no longer serve, from both lists read again, then answers the
// card as it is now. From the page, by htmx, a visit that cannot act changes only its line, and the
// list stays as the page showed it.
func (s *Server) connectedVisit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	fromPage := r.Header.Get("HX-Request") == "true"
	if !verifyCSRF(r) {
		if fromPage {
			s.visitLine(w, r, visitExpired)
			return
		}
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	if s.gateway == nil {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	var a access
	if err := s.grantsOf(r, &a); err != nil {
		s.failure(w, r, err)
		return
	}
	switch {
	case a.grantsErr != nil:
		s.visitRefused(w, r, visitUnavailable)
		return
	case !a.grants.Complete:
		s.visitRefused(w, r, visitIncomplete)
		return
	}
	twoFactor, err := s.store.TwoFactor(ctx)
	switch {
	case errors.Is(err, mail.ErrSession):
		s.failure(w, r, err)
		return
	case err != nil:
		s.log.Warn("connected applications: two-factor state unreadable", "err", err)
		s.visitRefused(w, r, visitMailbox)
		return
	}
	if twoFactor.Enabled && twoFactor.AppPasswords {
		a.apps, err = s.store.AppPasswords(ctx)
		switch {
		case errors.Is(err, mail.ErrSession):
			s.failure(w, r, err)
			return
		case err != nil:
			s.log.Warn("connected applications: application passwords unreadable", "err", err)
			s.visitRefused(w, r, visitNoApps)
			return
		}
		a.appsWhole = true
	}
	switch err := s.addSecrets(ctx, &a); {
	case errors.Is(err, mail.ErrSession):
		s.failure(w, r, err)
		return
	case err != nil:
		s.log.Error("connected applications: MCP secrets unreadable", "err", err)
		s.visitRefused(w, r, visitNoSecrets)
		return
	}
	loc := s.store.Timezone(ctx)
	var removed []string
	failed := 0
	gone := map[string]bool{}
	for _, m := range stale(a, s.now()) {
		text, ok, err := s.remove(r, m, loc)
		if errors.Is(err, mail.ErrSession) {
			s.failure(w, r, err)
			return
		}
		if !ok {
			failed++
			continue
		}
		if m.grant != nil {
			gone[m.grant.ID] = true
		}
		if text != "" {
			removed = append(removed, text)
		}
	}
	var left []gatewayGrant
	for _, g := range a.grants.Grants {
		if !gone[g.ID] {
			left = append(left, g)
		}
	}
	a.grants.Grants = left
	csrf := tokenCSRF(w, r)
	v := s.connectedView(r, a, twoFactor, csrf)
	if v == nil { // door closed, and nothing left: the card stays for what it says
		v = &ConnectedView{CSRF: csrf}
	}
	v.Visit, v.Removed = false, removed
	if failed > 0 {
		v.Problem, v.Retry = visitPartial, true
	}
	if fromPage {
		s.render(w, r, "applications-connectees", v)
		return
	}
	page, ok := s.viewSettings(w, r, "securite")
	if !ok {
		return
	}
	page.Security.Connected = v
	s.render(w, r, "reglages", page)
}

// remove takes one thing away. ok false: it could not, and stays for another visit. A grant someone
// else removed meanwhile is gone too: ok, with nothing to say.
func (s *Server) remove(r *http.Request, m removal, loc *time.Location) (text string, ok bool, err error) {
	ctx := r.Context()
	if m.grant == nil {
		if err := s.revokeCredential(ctx, m.app.Name, m.secret); err != nil {
			s.log.Error("connected applications: access without a grant not removed", "secret", m.secret, "err", err)
			return "", false, err
		}
		s.log.Info("connected applications: application password without a grant removed")
		return removedText(lang(r), m, loc), true, nil
	}
	answer, err := s.gatewayRevoke(r, m.grant.ID, m.reason)
	if err != nil {
		s.log.Warn("connected applications: grant not removed", "grant", m.grant.ID, "err", err)
		return "", false, err
	}
	if !answer.Removed {
		return "", true, nil
	}
	s.log.Info("connected applications: grant removed at the visit", "grant", m.grant.ID, "reason", m.reason)
	text = removedText(lang(r), m, loc)
	// Its application password, if the account still had it: the one the gateway names, under the
	// gateway's prefix only, and the one the list showed.
	if m.appPresent && answer.AppPassword == m.grant.AppPassword && strings.HasPrefix(answer.AppPassword, mcpPrefix) {
		if err := s.revokeCredential(ctx, answer.AppPassword, answer.Credential == credentialMCP); err != nil {
			s.log.Error("connected applications: application password not removed", "grant", m.grant.ID, "err", err)
			text += lang(r).T(appLeftBehind)
		}
	}
	return text, true, nil
}

// visitRefused answers a visit that removed nothing: the line alone from the page, the settings
// with that line otherwise.
func (s *Server) visitRefused(w http.ResponseWriter, r *http.Request, line string) {
	if r.Header.Get("HX-Request") == "true" {
		s.visitLine(w, r, line)
		return
	}
	s.refusedSecurity(w, r, line)
}

// visitLine puts the line in place of the one that announced the removal, and leaves the rest of the
// card as the page showed it.
func (s *Server) visitLine(w http.ResponseWriter, r *http.Request, line string) {
	w.Header().Set("HX-Retarget", "#connectees-visite")
	w.Header().Set("HX-Reswap", "outerHTML")
	s.render(w, r, "connectees-ligne", line)
}

// What an activation or a deactivation that does not happen says, and what a deactivation leaves.
var (
	activateUnavailable   = i18n.Mark("The connected applications service is not answering: MCP access is not turned on. Try again in a moment.")
	deactivateUnavailable = i18n.Mark("The connected applications service could not turn MCP access off completely: some of the accesses may already be removed. Try again in a moment.")
	mcpLeftBehind         = i18n.Mark(" An application password, now unusable, could not be removed from the account; it will be at a later visit to this page.")
)

// connectedActivate activates MCP for the account. The gateway does not see the second factor:
// the webmail asks Zimbra, and an account that cannot connect an application does not activate.
func (s *Server) connectedActivate(w http.ResponseWriter, r *http.Request) {
	if !s.securityForm(w, r) {
		return
	}
	if s.gateway == nil {
		http.NotFound(w, r)
		return
	}
	state, err := s.store.TwoFactor(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	secret := false // a gateway that cannot be read is judged by the stricter rule: its call fails by itself
	if grants, gerr := s.gatewayGrantsOf(r); gerr == nil {
		secret = grants.Credential == credentialMCP
	}
	if why := createBlocked(state, secret); why != "" {
		s.refusedSecurity(w, r, why)
		return
	}
	_, err = s.gatewayActivate(r, true)
	switch {
	case errors.Is(err, mail.ErrSession):
		s.failure(w, r, err)
		return
	case refusalCode(err) == refusedDoorClosed:
		s.refusedSecurity(w, r, connectDoorClosed)
		return
	case err != nil:
		s.log.Warn("connected applications: cannot turn MCP on", "err", err)
		s.refusedSecurity(w, r, activateUnavailable)
		return
	}
	s.log.Info("connected applications: MCP turned on")
	http.Redirect(w, r, s.prefix+"/reglages/securite?ok=mcp-active", http.StatusSeeOther)
}

// connectedDeactivate deactivates MCP for the account, which revokes every grant, then removes from
// the account the application passwords the gateway names. A deactivation stopped half way says so:
// what it revoked stays revoked, and their application passwords, which its refusal names, are
// removed all the same.
func (s *Server) connectedDeactivate(w http.ResponseWriter, r *http.Request) {
	if !s.securityForm(w, r) {
		return
	}
	if s.gateway == nil {
		http.NotFound(w, r)
		return
	}
	answer, err := s.gatewayActivate(r, false)
	switch {
	case errors.Is(err, mail.ErrSession):
		s.failure(w, r, err)
		return
	case err != nil:
		s.log.Warn("connected applications: cannot turn MCP off", "err", err)
		why := deactivateUnavailable
		apps, secrets := refusedAppPasswords(err)
		if s.revokeAppPasswords(r, apps, secrets) > 0 {
			why += lang(r).T(mcpLeftBehind)
		}
		s.refusedSecurity(w, r, why)
		return
	}
	s.log.Info("connected applications: MCP turned off", "grants", len(answer.AppPasswords)+len(answer.Secrets))
	done := "mcp-desactive"
	if s.revokeAppPasswords(r, answer.AppPasswords, answer.Secrets) > 0 {
		done = "mcp-desactive-reste"
	}
	http.Redirect(w, r, s.prefix+"/reglages/securite?ok="+done, http.StatusSeeOther)
}

// revokeAppPasswords removes from the account the application passwords and the MCP secrets the
// gateway names, under its prefix only, and says how many stayed. Without the second factor, there
// are no application passwords: Zimbra removes them with it. The secrets are removed in all cases.
func (s *Server) revokeAppPasswords(r *http.Request, names, secrets []string) (left int) {
	var mine, mineSecrets []string
	for _, name := range names {
		if strings.HasPrefix(name, mcpPrefix) {
			mine = append(mine, name)
		}
	}
	for _, name := range secrets {
		if strings.HasPrefix(name, mcpPrefix) {
			mineSecrets = append(mineSecrets, name)
		}
	}
	if len(mine)+len(mineSecrets) == 0 {
		return 0
	}
	ctx := r.Context()
	for _, name := range mineSecrets {
		if err := s.revokeCredential(ctx, name, true); err != nil {
			s.log.Error("connected applications: MCP secret not removed", "err", err)
			left++
		}
	}
	if len(mine) == 0 {
		return left
	}
	state, err := s.store.TwoFactor(ctx)
	switch {
	case err != nil:
		s.log.Warn("connected applications: two-factor state unreadable", "err", err)
		return left + len(mine)
	case !state.Enabled:
		return left
	}
	for _, name := range mine {
		if err := s.revokeCredential(ctx, name, false); err != nil {
			s.log.Error("connected applications: application password not removed", "err", err)
			left++
		}
	}
	return left
}

// revokeCredential removes from the account what a grant held: its MCP secret, or its application
// password.
func (s *Server) revokeCredential(ctx context.Context, name string, secret bool) error {
	if secret {
		_, err := s.store.RevokeMcpSecret(ctx, name)
		return err
	}
	return s.store.RevokeAppPassword(ctx, name)
}

// addSecrets reads the account's MCP secrets as soon as the gateway makes its grants with them, or a grant it lists holds one
// (a gateway turned back to the application passwords still has grants that hold a secret): a grant is judged against the list of
// its own kind, and against none that was not read.
func (s *Server) addSecrets(ctx context.Context, a *access) error {
	if a.grants.Credential != credentialMCP && !slices.ContainsFunc(a.grants.Grants, gatewayGrant.holdsSecret) {
		return nil // no secret to judge a grant by, and none the gateway makes
	}
	secrets, err := s.store.McpSecrets(ctx)
	if err != nil {
		return err
	}
	for _, sec := range secrets {
		a.secrets = append(a.secrets, mail.AppPassword{Name: sec.Name, Created: sec.Created, LastUsed: sec.LastUsed})
	}
	a.secretsWhole = true
	return nil
}

// connectedRevoke removes a grant the user chose, then its application password in the account.
func (s *Server) connectedRevoke(w http.ResponseWriter, r *http.Request) {
	if !s.securityForm(w, r) {
		return
	}
	if s.gateway == nil {
		http.NotFound(w, r)
		return
	}
	id := r.PostFormValue("id")
	if id == "" || len(id) > 64 {
		s.badRequest(w, r, i18n.Mark("Unknown grant."))
		return
	}
	answer, err := s.gatewayRevoke(r, id, reasonRequested)
	switch {
	case errors.Is(err, mail.ErrSession):
		s.failure(w, r, err)
		return
	case err != nil:
		s.log.Warn("connected applications: cannot remove", "grant", id, "err", err)
		s.refusedSecurity(w, r, i18n.Mark("The connected applications service is not answering: nothing is removed. Try again in a moment."))
		return
	case !answer.Removed:
		http.Redirect(w, r, s.prefix+"/reglages/securite?ok=application-deja-retiree", http.StatusSeeOther)
		return
	}
	s.log.Info("connected applications: grant removed", "grant", id)
	done := "application-retiree"
	if strings.HasPrefix(answer.AppPassword, mcpPrefix) {
		if err := s.revokeCredential(r.Context(), answer.AppPassword, answer.Credential == credentialMCP); err != nil {
			s.log.Error("connected applications: access not removed from the account", "grant", id, "err", err)
			done = "application-retiree-reste"
		}
	}
	http.Redirect(w, r, s.prefix+"/reglages/securite?ok="+done, http.StatusSeeOther)
}
