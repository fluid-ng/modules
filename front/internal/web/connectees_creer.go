// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"errors"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Connecting an application: the user fills a form and gives the password, then a code of the
// second factor. The webmail makes the first step of a login, with the password and without the
// browser's trusted device, so that the code is truly asked: Zimbra answers a provisional token,
// which opens no session. The webmail hands that token, the code and the form to the gateway, which
// makes the second step itself, writes the grant with the session born of it, closes that session,
// and answers the grant's token, once. The password never reaches the gateway, and the webmail
// never holds the session of the second step.
//
// Between the password and the code, the provisional token waits in a cookie of its own, for less
// time than Zimbra keeps it. The form travels in the page's hidden fields: nothing in it is
// secret, and the gateway checks it all again.
//
// Creating is offered only when the door is open for the account, and the second factor is active
// with its application passwords: Zimbra accepts an application password on no other account.

const (
	cookieGrantSecond = "front_mcp_second"
	grantSecondAge    = 5 * 60 // the reauthentication of less than five minutes
)

// The periods a form may ask.
const (
	periodWindow = "fenetre" // the last days
	periodSince  = "depuis"  // from a date
)

// GrantForm is what the user asks for an application, as typed.
type GrantForm struct {
	Name        string
	Search      bool
	Read        bool
	Only        bool     // only the folders checked; otherwise all the mail
	Folders     []string // their paths
	Label       string   // "": any
	Period      string   // "", periodWindow or periodSince
	Window      string   // days
	Since       string   // YYYY-MM-DD
	Days        string   // the lifetime, in days
	AllowedFrom string   // "": anywhere
}

// readGrantForm reads the form, as the page or its hidden fields send it.
func readGrantForm(r *http.Request) GrantForm {
	_ = r.ParseForm() // a body too large leaves the form empty, which the checks refuse
	v := r.PostForm
	return GrantForm{
		Name:        strings.TrimSpace(v.Get("nom")),
		Search:      v.Get("chercher") == "1",
		Read:        v.Get("lire") == "1",
		Only:        v.Get("perimetre") == "dossiers",
		Folders:     v["dossier"],
		Label:       v.Get("etiquette"),
		Period:      v.Get("periode"),
		Window:      strings.TrimSpace(v.Get("fenetre")),
		Since:       strings.TrimSpace(v.Get("depuis")),
		Days:        strings.TrimSpace(v.Get("jours")),
		AllowedFrom: strings.TrimSpace(v.Get("reseau")),
	}
}

// request checks the form as the gateway will, and makes its request. problem: what to fix, in the
// user's words; the request is then empty.
func (f GrantForm) request(l *i18n.Lang) (gatewayCreateRequest, string) {
	var q gatewayCreateRequest
	if n := utf8.RuneCountInString(f.Name); n == 0 || n > grantMaxName || !printable(f.Name) {
		return gatewayCreateRequest{}, l.Tf("Give the application a name of %d characters at most.", grantMaxName)
	}
	q.Name = f.Name
	if f.Search {
		q.Scopes = append(q.Scopes, scopeSearch)
	}
	if f.Read {
		q.Scopes = append(q.Scopes, scopeRead)
	}
	if len(q.Scopes) == 0 {
		return gatewayCreateRequest{}, l.T("Tick what the application may do: search, read, or both.")
	}
	if f.Only {
		for _, path := range f.Folders {
			if path = strings.Trim(path, "/"); path != "" {
				q.Folders = append(q.Folders, path)
			}
		}
		if len(q.Folders) == 0 {
			return gatewayCreateRequest{}, l.T("Tick at least one folder, or open all the mail to it.")
		}
	}
	q.Label = f.Label
	switch f.Period {
	case "":
	case periodWindow:
		days, err := strconv.Atoi(f.Window)
		if err != nil || days < 1 || days > grantMaxWindow {
			return gatewayCreateRequest{}, l.Tf("Give the period in days, from 1 to %d.", grantMaxWindow)
		}
		q.WindowDays = days
	case periodSince:
		if _, err := time.Parse(time.DateOnly, f.Since); err != nil {
			return gatewayCreateRequest{}, l.T("Give the start date of the period.")
		}
		q.Since = f.Since
	default:
		return gatewayCreateRequest{}, l.T("Choose the period.")
	}
	days, problem := readDays(l, f.Days)
	if problem != "" {
		return gatewayCreateRequest{}, problem
	}
	q.Days = days
	if f.AllowedFrom != "" {
		if !allowedShaped(f.AllowedFrom) {
			return gatewayCreateRequest{}, l.T("Give an IP address (192.0.2.7) or a network (192.0.2.0/24), or leave the box empty.")
		}
		q.AllowedFrom = f.AllowedFrom
	}
	return q, ""
}

// readDays reads the lifetime of a grant, in days from now. problem: what to fix, in the user's
// words.
func readDays(l *i18n.Lang, s string) (int, string) {
	days, err := strconv.Atoi(s)
	if err != nil || days < 1 || days > grantMaxDays {
		return 0, l.Tf("Give a lifetime from 1 to %d days.", grantMaxDays)
	}
	return days, ""
}

// allowedShaped says whether the gateway takes s as the network a token may come from: an address
// without a zone, or a network, an IPv4 one written in IPv6 keeping at least the 96 bits of its form.
func allowedShaped(s string) bool {
	if a, err := netip.ParseAddr(s); err == nil {
		return a.Zone() == ""
	}
	p, err := netip.ParsePrefix(s)
	return err == nil && (!p.Addr().Is4In6() || p.Bits() >= 96)
}

// printable: letters, marks, numbers, punctuation, symbols and the plain space only, as the gateway
// wants a grant's name. Invalid UTF-8 reads as U+FFFD, which is refused with it.
func printable(s string) bool {
	for _, r := range s {
		if r == utf8.RuneError || !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// Summary says in a line what the form gives, on the page of the code.
func (f GrantForm) Summary(l *i18n.Lang) string {
	var what string
	switch {
	case f.Search && f.Read:
		what = l.T("search and read")
	case f.Search:
		what = l.T("search")
	default:
		what = l.T("read|verb")
	}
	where := l.T("all the mail, except Junk and Trash")
	if f.Only {
		where = l.Nf(len(f.Folders), "%d folder chosen", "%d folders chosen")
	}
	if f.Label != "" {
		where += l.Tf(", the messages labelled “%s”", f.Label)
	}
	switch f.Period {
	case periodWindow:
		where += l.Tf(", the last %s days", f.Window)
	case periodSince:
		if d, err := time.Parse(time.DateOnly, f.Since); err == nil {
			where += l.Tf(", since %s", dayText(l, d))
		}
	}
	line := l.Tf("%s; %s; for %s days", what, where, f.Days)
	if f.AllowedFrom != "" {
		line = l.Tf("%s; only from %s", line, f.AllowedFrom)
	}
	return line + "."
}

// NewGrantView is the page that connects an application: the form, then the code.
type NewGrantView struct {
	SettingsHeader
	Form    GrantForm
	Folders []GrantFolder
	Labels  []string
	Code    bool   // the password was right: the code remains
	Summary string // what the form gives, in a line, for the page of the code
	Max     int    // the longest lifetime, in days: the domain's ceiling, or grantMaxDays
	// AsksCode: a code will be asked once the password is right. An account without a second factor has none to give:
	// the access is made with the password alone.
	AsksCode bool
}

// GrantFolder is a folder of mail the form offers.
type GrantFolder struct {
	Path, Name string
	Checked    bool
}

// GrantTokenView shows the token of a new grant, for the only time.
type GrantTokenView struct {
	SettingsHeader
	Name, Token, Expires string
}

// What a creation that does not happen says.
var (
	connectUnavailable      = i18n.Mark("The connected applications service is not answering. Try again later.")
	connectDoorClosed       = i18n.Mark("Your administrator has not opened this access for your account: no application can be connected to it.")
	connectNoSecondFactor   = i18n.Mark("To connect an application, turn on two-factor authentication first.")
	connectNotActive        = i18n.Mark("To connect an application, turn on MCP access first, in the Connected applications card.")
	connectNoAppPasswords   = i18n.Mark("Your administrator has not opened application passwords for your account: no application can be connected to it.")
	connectNoPassword       = i18n.Mark("Enter your password.")
	connectNoCode           = i18n.Mark("Enter the code.")
	connectExpired          = i18n.Mark("This request has expired. Enter your password again.")
	connectPasswordToChange = i18n.Mark("Your password must be changed before you go on.")
	connectMailbox          = i18n.Mark("The mail server is not answering. Try again in a moment.")
	connectBusy             = i18n.Mark("Another request is under way for your account, or a creation under this name was just attempted. Wait a few minutes, or choose another name.")
	connectNameTaken        = i18n.Mark("A connected application already has this name. Choose another.")
	connectFolderNotFound   = i18n.Mark("One of the chosen folders no longer exists. Check the list.")
	connectFolderOutside    = i18n.Mark("One of the chosen folders cannot be opened to an application: trash, junk, or a folder without mail.")
	connectPerimeterEmpty   = i18n.Mark("This choice leaves no mail folder.")
	connectLabelNotFound    = i18n.Mark("This label no longer exists. Choose another.")
	connectLabelSearch      = i18n.Mark("This label's name cannot be used in a search. Rename it, or choose another.")
	connectTooMany          = i18n.Mark("You have reached the maximum number of application passwords. Revoke one first.")
	connectInvalid          = i18n.Mark("The request was refused. Check the form.")
	connectOverCeiling      = i18n.Mark("This lifetime exceeds the longest your administrator allows for your domain. Choose a shorter one.")
	connectTooLarge         = i18n.Mark("Too many folders chosen for one application. Open all the mail to it, or choose fewer.")
)

// connectRefusals are the refusals of the gateway after which the form is shown again, with what to
// fix: none of them wrote a grant.
var connectRefusals = map[string]string{
	refusedBusy:                connectBusy,
	refusedNameTaken:           connectNameTaken,
	refusedFolderNotFound:      connectFolderNotFound,
	refusedFolderOutside:       connectFolderOutside,
	refusedPerimeterEmpty:      connectPerimeterEmpty,
	refusedLabelNotFound:       connectLabelNotFound,
	refusedLabelUnsearchable:   connectLabelSearch,
	refusedTooManyAppPasswords: connectTooMany,
	refusedNoSecondFactor:      connectNoSecondFactor,
	refusedTwoFactorSetup:      connectNoSecondFactor,
	refusedCodeNeeded:          connectNoCode,
	refusedInvalid:             connectInvalid,
	refusedOverCeiling:         connectOverCeiling,
	refusedProvisionalExpired:  connectExpired,
	refusedPasswordExpired:     connectPasswordToChange,
}

// connectPartial is a creation the gateway says failed: it may have created the application
// password before, and been unable to remove it.
func connectPartial(l *i18n.Lang, name string) string {
	return l.Tf("The creation may have partly gone through. An unusable application password “%s%s” may remain; "+
		"it will remove itself at a later visit to this page, within a few minutes.", mcpPrefix, name)
}

// connectLost is a creation whose answer did not come: the grant may exist, its token lost.
func connectLost(l *i18n.Lang, name string) string {
	return l.Tf("The creation may have partly gone through. If “%s” appears in the list of connected applications, "+
		"remove it: its token could not be shown to you. An unusable application password “%s%s” may also remain; "+
		"it will remove itself at a later visit to this page, within a few minutes.", name, mcpPrefix, name)
}

// mayConnect says whether the account may connect an application, or renew one: the door open for
// it, and the second factor active with its application passwords. It answers the gateway's list.
// Otherwise it answered why, and forgot the provisional token the browser may hold: nothing
// follows it.
func (s *Server) mayConnect(w http.ResponseWriter, r *http.Request) (gatewayGrants, bool) {
	if s.gateway == nil || s.auth == nil {
		http.NotFound(w, r)
		return gatewayGrants{}, false
	}
	grants, err := s.gatewayGrantsOf(r)
	switch {
	case errors.Is(err, mail.ErrSession):
		s.failure(w, r, err)
		return gatewayGrants{}, false
	case err != nil:
		s.log.Warn("connected applications: list unreadable", "err", err)
		s.endSecond(w, r, connectUnavailable)
		return gatewayGrants{}, false
	case !grants.Door && grants.Allowed && !grants.Active:
		s.endSecond(w, r, connectNotActive)
		return gatewayGrants{}, false
	case !grants.Door:
		s.endSecond(w, r, connectDoorClosed)
		return gatewayGrants{}, false
	}
	state, err := s.store.TwoFactor(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return gatewayGrants{}, false
	}
	if why := createBlocked(state, grants.Credential == credentialMCP); why != "" {
		s.endSecond(w, r, why)
		return gatewayGrants{}, false
	}
	return grants, true
}

// endSecond answers the page of the settings with why the account cannot go on, and forgets the
// provisional token the browser may hold.
func (s *Server) endSecond(w http.ResponseWriter, r *http.Request, why string) {
	s.dropGrantSecond(w, r)
	s.refusedSecurity(w, r, why)
}

// createBlocked is why the second factor does not let the account connect an application, or "". A
// gateway whose grants hold an MCP secret (secret) asks neither the second factor nor the class of
// service's application passwords.
func createBlocked(state mail.TwoFactor, secret bool) string {
	if secret {
		return ""
	}
	switch {
	case !state.Enabled:
		return connectNoSecondFactor
	case !state.AppPasswords:
		return connectNoAppPasswords
	}
	return ""
}

// connectNew is the form.
func (s *Server) connectNew(w http.ResponseWriter, r *http.Request) {
	grants, ok := s.mayConnect(w, r)
	if !ok {
		return
	}
	s.grantPage(w, r, GrantForm{Search: true, Read: true, Days: strconv.Itoa(min(grantDays, ceilingOr(grants.MaxDays)))}, false, "", http.StatusOK, grants.MaxDays)
}

// grantPage shows the form, or the page of the code, with the folders and the labels to choose from.
func (s *Server) grantPage(w http.ResponseWriter, r *http.Request, f GrantForm, code bool, problem string, status, max int) {
	v := NewGrantView{Form: f, Code: code, Max: ceilingOr(max), AsksCode: !s.noSecondFactor(w, r)}
	if !code {
		all, err := s.store.Folders(r.Context())
		if err != nil {
			s.failure(w, r, err)
			return
		}
		checked := map[string]bool{}
		for _, path := range f.Folders {
			checked[path] = true
		}
		for _, d := range all {
			switch {
			case d.IsTag:
				v.Labels = append(v.Labels, d.Name)
			case d.View == "" && d.Path != "" && !d.Share && !d.Trash && d.Icon != "junk" && d.Icon != "trash":
				v.Folders = append(v.Folders, GrantFolder{Path: d.Path, Name: d.Name, Checked: checked[d.Path]})
			}
		}
	}
	v.SettingsHeader = s.settingsHeader(w, r, "securite")
	v.Error = lang(r).Say(problem)
	if code {
		v.Summary = f.Summary(lang(r))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	s.render(w, r, "connectees-nouvelle", v)
}

// connectPassword takes the password: the first step of a login, without the trusted device. The
// provisional token it gives waits for the code in its cookie.
func (s *Server) connectPassword(w http.ResponseWriter, r *http.Request) {
	if !s.securityForm(w, r) {
		return
	}
	grants, ok := s.mayConnect(w, r)
	if !ok {
		return
	}
	f := readGrantForm(r)
	if _, problem := f.request(lang(r)); problem != "" {
		s.grantPage(w, r, f, false, problem, http.StatusUnprocessableEntity, grants.MaxDays)
		return
	}
	again := func(problem string, status int) { s.grantPage(w, r, f, false, problem, status, grants.MaxDays) }
	if grants.Credential == credentialMCP && s.noSecondFactor(w, r) {
		// An account without a second factor has no code to wait for: the gateway makes the login
		// itself, with the password typed now, and writes the grant.
		step, ok := s.directStep(w, r, again)
		if !ok {
			return
		}
		q, _ := f.request(lang(r))
		q.Password = r.PostFormValue("motdepasse")
		s.createWith(w, r, f, q, step)
		return
	}
	if s.firstStep(w, r, again) {
		s.grantPage(w, r, f, true, "", http.StatusOK, grants.MaxDays)
	}
}

// noSecondFactor says whether the account has no second factor. A state that cannot be read counts
// as it having one: the usual way, which asks the code, then judges.
func (s *Server) noSecondFactor(w http.ResponseWriter, r *http.Request) bool {
	state, err := s.store.TwoFactor(r.Context())
	return err == nil && !state.Enabled
}

// directStep reserves the attempt of a creation by the password alone: no provisional token, no
// code. ok false: it answered.
func (s *Server) directStep(w http.ResponseWriter, r *http.Request, again func(problem string, status int)) (codeStep, bool) {
	if r.PostFormValue("motdepasse") == "" {
		again(connectNoPassword, http.StatusUnprocessableEntity)
		return codeStep{}, false
	}
	ctx := r.Context()
	identity, err := s.store.Identity(ctx)
	if err != nil {
		s.failure(w, r, err)
		return codeStep{}, false
	}
	addr := s.clientAddr(r)
	if !addr.IsValid() {
		s.refusedSecurity(w, r, connectUnavailable)
		return codeStep{}, false
	}
	s.learnName(identity.Account, mail.Token(ctx))
	limited := s.limitName(identity.Account)
	if wait := s.logins.Reserve(addr, limited); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		again(tooManyTries(lang(r), wait), http.StatusTooManyRequests)
		return codeStep{}, false
	}
	return codeStep{addr: addr, limited: limited}, true
}

// firstStep makes the first step of a login with the password the form carries, without the
// browser's trusted device, so that the code is truly asked. ok: the provisional token waits for the
// code in its cookie. Otherwise it answered: again shows the form with what to fix, or the page of
// the settings says why the account cannot go on.
func (s *Server) firstStep(w http.ResponseWriter, r *http.Request, again func(problem string, status int)) bool {
	password := r.PostFormValue("motdepasse")
	if password == "" {
		again(connectNoPassword, http.StatusUnprocessableEntity)
		return false
	}
	ctx := r.Context()
	identity, err := s.store.Identity(ctx)
	if err != nil {
		s.failure(w, r, err)
		return false
	}
	addr := s.clientAddr(r)
	s.learnName(identity.Account, mail.Token(ctx)) // the account's own name counts with it
	limited := s.limitName(identity.Account)
	if wait := s.logins.Reserve(addr, limited); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		again(tooManyTries(lang(r), wait), http.StatusTooManyRequests)
		return false
	}
	token, err := s.auth.Login(ctx, identity.Account, password, mail.Device{})
	var second *mail.SecondFactor
	var reset *mail.PasswordReset
	switch {
	case errors.As(err, &second):
		// Each code takes an attempt of its own: this one tested a right password.
		s.logins.Release(addr, limited)
		s.setCookie(w, r, cookieGrantSecond, second.Token, grantSecondAge)
		return true
	case errors.Is(err, mail.ErrCredentials):
		s.log.Info("connected applications: password refused", "ip", addr.String())
		again(wrongPassword, http.StatusUnauthorized)
	case errors.Is(err, mail.ErrPasswordExpired) || errors.As(err, &reset):
		s.logins.Release(addr, limited)
		again(connectPasswordToChange, http.StatusForbidden)
	case errors.Is(err, mail.ErrTwoFactorSetup):
		s.logins.Release(addr, limited)
		s.refusedSecurity(w, r, connectNoSecondFactor)
	case err != nil:
		s.releaseIfUnsent(r, addr, identity.Account, err)
		s.log.Warn("connected applications: password not verified", "err", err)
		again(connectMailbox, http.StatusBadGateway)
	default:
		// A session without a code: the account no longer has the second factor. That session has
		// no reason to stay.
		_ = s.auth.Logout(ctx, token)
		s.logins.Release(addr, limited)
		s.refusedSecurity(w, r, connectNoSecondFactor)
	}
	return false
}

// connectCode takes the code, and hands it to the gateway with the provisional token and the form:
// the gateway makes the second step, writes the grant, and answers its token, shown once.
func (s *Server) connectCode(w http.ResponseWriter, r *http.Request) {
	if !s.securityForm(w, r) {
		return
	}
	if s.gateway == nil {
		http.NotFound(w, r)
		return
	}
	f := readGrantForm(r)
	q, problem := f.request(lang(r))
	if problem != "" {
		s.dropGrantSecond(w, r)
		s.grantPage(w, r, f, false, problem, http.StatusUnprocessableEntity, 0)
		return
	}
	step, ok := s.takeCode(w, r, func(code bool, problem string, status int) { s.grantPage(w, r, f, code, problem, status, 0) })
	if !ok {
		return
	}
	q.Early, q.Code = step.early, step.code
	s.createWith(w, r, f, q, step)
}

// createWith asks the gateway for the grant, with the step the request took (the provisional token
// and the code, or the password alone), and answers: the token, shown once, or what to fix.
func (s *Server) createWith(w http.ResponseWriter, r *http.Request, f GrantForm, q gatewayCreateRequest, step codeStep) {
	created, err := s.gatewayCreate(r, q)
	refused := refusalCode(err)
	switch {
	case err == nil && (created.ID == "" || created.Token == ""):
		s.log.Warn("connected applications: creation without a token in the answer")
		s.dropGrantSecond(w, r)
		s.refusedSecurity(w, r, connectLost(lang(r), f.Name))
		return
	case err == nil:
	case errors.Is(err, mail.ErrSession):
		// The gateway refuses the session before it sends the code. The sign-in that follows ends
		// the session, the provisional token with it.
		s.logins.Release(step.addr, step.limited)
		s.failure(w, r, err)
		return
	case errors.Is(err, errGatewayTooLarge):
		s.logins.Release(step.addr, step.limited)
		s.dropGrantSecond(w, r)
		s.grantPage(w, r, f, false, connectTooLarge, http.StatusUnprocessableEntity, 0)
		return
	case refused == refusedCode:
		// The attempt stays counted: Zimbra judged the code. The provisional token still serves.
		s.log.Info("connected applications: code refused", "ip", step.addr.String())
		s.grantPage(w, r, f, true, wrongCode, http.StatusUnauthorized, 0)
		return
	case refused == refusedPasswordRefused:
		// The attempt stays counted: Zimbra judged the password.
		s.log.Info("connected applications: password refused", "ip", step.addr.String())
		s.grantPage(w, r, f, false, wrongPassword, http.StatusUnauthorized, 0)
		return
	case refused == refusedDoorClosed:
		s.logins.Release(step.addr, step.limited)
		s.dropGrantSecond(w, r)
		s.refusedSecurity(w, r, connectDoorClosed)
		return
	case connectRefusals[refused] != "":
		s.logins.Release(step.addr, step.limited)
		s.dropGrantSecond(w, r)
		// The code step reads no list: only a refusal for the length asks for the ceiling, to say it on the form.
		max := 0
		if refused == refusedOverCeiling {
			max = s.grantCeiling(r)
		}
		s.grantPage(w, r, f, false, connectRefusals[refused], http.StatusUnprocessableEntity, max)
		return
	case refused != "":
		s.log.Warn("connected applications: creation refused", "err", err)
		s.dropGrantSecond(w, r)
		s.refusedSecurity(w, r, connectPartial(lang(r), f.Name))
		return
	default:
		s.log.Warn("connected applications: creation without a usable answer", "err", err)
		s.dropGrantSecond(w, r)
		s.refusedSecurity(w, r, connectLost(lang(r), f.Name))
		return
	}
	s.logins.Succeeded(step.addr, step.limited)
	s.dropGrantSecond(w, r)
	s.log.Info("connected applications: grant created", "grant", created.ID)
	v := GrantTokenView{SettingsHeader: s.settingsHeader(w, r, "securite"), Name: created.Name, Token: created.Token,
		Expires: created.Expires.In(s.store.Timezone(r.Context())).Format(lang(r).T("2006-01-02|date layout"))}
	w.Header().Set("Cache-Control", "no-store") // the token is shown once: no copy stays behind
	s.render(w, r, "connectees-jeton", v)
}

// codeStep is the step of the code: the provisional token and the code the request carries, and
// the attempt they take, under the browser's address and the account's name.
type codeStep struct {
	early, code string
	addr        netip.Addr
	limited     string
}

// takeCode reads the step of the code and reserves its attempt. ok false: it answered; again shows
// the page that asks for what is missing, the password (code false) or the code.
func (s *Server) takeCode(w http.ResponseWriter, r *http.Request, again func(code bool, problem string, status int)) (codeStep, bool) {
	early, err := r.Cookie(cookieGrantSecond)
	if err != nil || early.Value == "" {
		again(false, connectExpired, http.StatusUnauthorized)
		return codeStep{}, false
	}
	code := oneCode(r)
	if code == "" {
		again(true, connectNoCode, http.StatusUnprocessableEntity)
		return codeStep{}, false
	}
	if !codeShaped(code) {
		// The gateway would refuse the request, and the password would be asked again.
		again(true, wrongCode, http.StatusUnprocessableEntity)
		return codeStep{}, false
	}
	ctx := r.Context()
	identity, err := s.store.Identity(ctx)
	if err != nil {
		s.failure(w, r, err)
		return codeStep{}, false
	}
	addr := s.clientAddr(r)
	if !addr.IsValid() {
		// The gateway requires the browser's address: it would not be asked.
		s.refusedSecurity(w, r, connectUnavailable)
		return codeStep{}, false
	}
	s.learnName(identity.Account, mail.Token(ctx)) // the account's own name counts with it
	limited := s.limitName(identity.Account)
	if wait := s.logins.Reserve(addr, limited); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		again(true, tooManyTries(lang(r), wait), http.StatusTooManyRequests)
		return codeStep{}, false
	}
	return codeStep{early: early.Value, code: code, addr: addr, limited: limited}, true
}

// codeShaped says whether the gateway takes code as a code: letters and digits, gatewayMaxCode at
// most.
func codeShaped(code string) bool {
	if len(code) > gatewayMaxCode {
		return false
	}
	for i := 0; i < len(code); i++ {
		if c := code[i]; !('0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z') {
			return false
		}
	}
	return true
}

// dropGrantSecond forgets the provisional token, if this browser holds one.
func (s *Server) dropGrantSecond(w http.ResponseWriter, r *http.Request) {
	if _, err := r.Cookie(cookieGrantSecond); err == nil {
		s.setCookie(w, r, cookieGrantSecond, "", -1)
	}
}
