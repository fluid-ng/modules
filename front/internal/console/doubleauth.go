// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The second factor and the application passwords of an account: three settings of the account,
// each over its class of service's. A gateway that makes its accesses with an application password needs both the second factor and
// the application passwords of the account: an access is created in the webmail with the user's code, and the gateway logs in with
// the application password. A gateway that makes them with an MCP secret needs neither, and the application passwords do not carry
// its accesses: the page asks the gateway which it is, and says nothing of the MCP when it does not know. Weakening the second factor, in either
// direction of « required », and opening the application passwords, go through the second confirmation; closing the application
// passwords may cut accesses, which the card says first, with their number when the gateway is there to count them.

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/gateway/wire"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

const (
	tfAvailable = "zimbraFeatureTwoFactorAuthAvailable"
	tfRequired  = "zimbraFeatureTwoFactorAuthRequired"
	tfAppPass   = "zimbraFeatureAppSpecificPasswordsEnabled"
)

// tfSettings are the three settings, by the key their form sends.
var tfSettings = []struct{ Key, Attr string }{
	{"offered", tfAvailable},
	{"required", tfRequired},
	{"app-passwords", tfAppPass},
}

// tfLabel is a setting's name, in the administrator's language.
func tfLabel(lg *i18n.Lang, key string) string {
	switch key {
	case "offered":
		return lg.T("Two-factor authentication offered")
	case "required":
		return lg.T("Two-factor authentication required")
	}
	return lg.T("Application passwords")
}

// tfSettingView is one setting on the card: the account's own value over its class's.
type tfSettingView struct {
	Key, Attr, Label string
	Can              bool   // the administrator may set it on the account
	Own              string // "", TRUE or FALSE
	Class            string // TRUE or FALSE, unset being FALSE; "" when the console cannot read the class
	Words            string // the setting as the card and the summaries say it
	ClassWords       string // the class's value, in words; "" when it is not known
}

func (v tfSettingView) effective() string {
	if v.Own != "" {
		return v.Own
	}
	return v.Class
}

// On: the account has it, as far as the console can tell; Off: it has not.
func (v tfSettingView) On() bool  { return v.effective() == "TRUE" }
func (v tfSettingView) Off() bool { return v.effective() == "FALSE" }

func tfWords(lg *i18n.Lang, v string) string {
	switch v {
	case "TRUE":
		return lg.T("yes")
	case "FALSE":
		return lg.T("no")
	}
	return ""
}

// say writes the setting in words from its own value and its class's: yes or no when the account has one, else what it inherits. A setting
// whose own value changes says it again, or the summary and the message of a change repeat the old one.
func (v *tfSettingView) say(lg *i18n.Lang) {
	v.ClassWords = tfWords(lg, v.Class)
	switch {
	case v.Own != "":
		v.Words = tfWords(lg, v.Own)
	case v.ClassWords != "":
		v.Words = lg.Tf("inherited from the class (%s)", v.ClassWords)
	default:
		v.Words = lg.T("inherited from the class")
	}
}

func newTFSettings(lg *i18n.Lang, a *admin.Account, rg admin.Rights, cos []admin.COS, domainDefault string, domainRead bool) []tfSettingView {
	var out []tfSettingView
	for _, s := range tfSettings {
		v := tfSettingView{Key: s.Key, Attr: s.Attr, Label: tfLabel(lg, s.Key), Can: rg.CanSet(s.Attr), Own: strings.ToUpper(strings.TrimSpace(a.Attrs.Get(s.Attr)))}
		if v.Own != "TRUE" && v.Own != "FALSE" {
			v.Own = ""
		}
		if class, known := classSetting(a, cos, domainDefault, domainRead, s.Attr); known {
			v.Class = "FALSE"
			if strings.EqualFold(strings.TrimSpace(class), "TRUE") {
				v.Class = "TRUE"
			}
		}
		v.say(lg)
		out = append(out, v)
	}
	return out
}

// tfSetting finds a setting of the card by its key.
func tfSetting(views []tfSettingView, key string) (tfSettingView, bool) {
	i := slices.IndexFunc(views, func(v tfSettingView) bool { return v.Key == key })
	if i < 0 {
		return tfSettingView{}, false
	}
	return views[i], true
}

// tfAuthShow: the card appears to whom may change a setting, or when a setting has a value to say.
func tfAuthShow(views []tfSettingView) bool {
	return slices.ContainsFunc(views, func(v tfSettingView) bool { return v.Can || v.effective() != "" })
}

// mcpRevokeTime bounds the revocation of an account's MCP accesses by the closing of its application passwords.
var mcpRevokeTime = 20 * time.Second

// mcpCountTime bounds the count of an account's MCP accesses, as the health of the gateway is bounded: a variable for the tests only.
var mcpCountTime = 3 * time.Second

// mcpTokensOf counts the MCP accesses of an account that hold an application password, live or held or ended: closing the
// application passwords revokes every one, and the number announced, checked and revoked is that one. The accesses that hold an MCP
// secret are counted apart (secrets): closing the application passwords leaves them, whatever the kind the gateway gives its new
// accesses now. live is those that serve now. ok is false when the gateway is not there, the administrator is not a global one, or the count
// is not known.
func (s *Server) mcpTokensOf(r *http.Request, se *session, a *admin.Account) (total, live, secrets int, ok bool) {
	if !mcpAdmin(se) || !s.gwThere() {
		return 0, 0, 0, false
	}
	// A gateway that does not answer holds nothing back: the count is then not known, and the page says what it can without it.
	ctx, stop := context.WithTimeout(r.Context(), mcpCountTime)
	defer stop()
	l, err := s.gw.List(ctx, s.gwCaller(ctx, se))
	if err != nil {
		return 0, 0, 0, false
	}
	for _, g := range l.Grants {
		if g.Account == a.ID && g.Credential == wire.CredentialMCP {
			secrets++
		}
		if g.Account == a.ID && g.Credential != wire.CredentialMCP {
			total++
			if g.Live {
				live++
			}
		}
	}
	return total, live, secrets, true
}

// What the console knows of the MCP when the application passwords of an account are closed: nothing to say when there is no gateway,
// who revokes when the administrator is not a global one, the count when the gateway answers, and that it did not when it is silent.
const (
	mcpAbsent    = "absent"
	mcpNotGlobal = "not_global"
	mcpCounted   = "counted"
	mcpMute      = "mute"
)

// setTwoFactorSetting sets one of the three settings of the account, or gives it back to its class.
func (s *Server) setTwoFactorSetting(w http.ResponseWriter, r *http.Request, se *session) {
	ctx, lg := r.Context(), lang(r)
	a, err := s.dir.Account(ctx, r.PathValue("account"))
	if err != nil {
		s.notFound(w, r, se, sectionDomains, asAbsent(err))
		return
	}
	v := s.accountView(r, se, a)
	cur, ok := tfSetting(v.Auth, r.PostFormValue("setting"))
	if !ok {
		s.accountAgain(w, r, se, a, http.StatusBadRequest, &problem{lg.T("Unknown setting."), ""}, nil)
		return
	}
	if !cur.Can {
		s.accountAgain(w, r, se, a, http.StatusForbidden, &problem{lg.Tf("Your rights do not allow you to change this setting for this account: it takes, on the account, the right to set %s.", cur.Attr), ""}, nil)
		return
	}
	want := strings.TrimSpace(r.PostFormValue("value"))
	if want != "" && want != "TRUE" && want != "FALSE" {
		s.accountAgain(w, r, se, a, http.StatusBadRequest, &problem{lg.T("Unexpected value."), ""}, nil)
		return
	}
	target := s.prefix + "/comptes/" + url.PathEscape(a.Name)
	if want == cur.Own {
		s.done(w, r, se, lg.T("Nothing to save."), target)
		return
	}
	next := cur
	next.Own = want
	next.say(lg)
	changes := admin.Attrs{cur.Attr: nil}
	if want != "" {
		changes[cur.Attr] = []string{want}
	}
	// What weakens, or opens an access by password, asks the code: « required » in both directions (it is the one a user cannot
	// leave), the second factor no longer proposed, the application passwords opened or closed.
	var confirm, closes bool
	var summary string
	mcpN, side, mcpSecrets := 0, mcpAbsent, 0
	switch cur.Key {
	case "required":
		confirm = true
		summary = lg.Tf("Two-factor authentication required for %s: %s → %s.", a.Name, cur.Words, next.Words)
	case "offered":
		confirm = !cur.Off() && next.Off()
		summary = lg.Tf("Two-factor authentication offered to %s: %s → %s.", a.Name, cur.Words, next.Words) + " " +
			s.offeredNote(r, se, lg)
	case "app-passwords":
		opens := !cur.On() && !next.Off()
		closes = !cur.Off() && next.Off()
		confirm = opens || closes
		summary = lg.Tf("Application passwords of %s: %s → %s.", a.Name, cur.Words, next.Words)
		if opens {
			summary += " " + lg.T("Software will be able to connect to this account by an application password.")
		}
		if closes {
			switch {
			case !s.gwThere():
				side = mcpAbsent
			case !mcpAdmin(se):
				side = mcpNotGlobal
			default:
				var known bool
				var total int
				total, _, mcpSecrets, known = s.mcpTokensOf(r, se, a)
				side, mcpN = mcpMute, total
				if known {
					side = mcpCounted
				}
			}
			if side == mcpCounted && mcpN > 0 && r.PostFormValue("expected") != strconv.Itoa(mcpN) {
				s.accountAgain(w, r, se, a, http.StatusConflict, &problem{lg.Tf("Closing the application passwords revokes the MCP accesses of this account (%s): the page did not announce that many. "+
					"Read the account again and start over.", lg.Nf(mcpN, "%d access", "%d accesses")), ""}, nil)
				return
			}
			switch side {
			case mcpAbsent:
				summary += " " + lg.T("Closing prevents new connections by application password (mail software, devices); sessions already open last a while.")
			case mcpNotGlobal:
				summary += " " + lg.T("The MCP accesses of the account, if it has any, are not revoked by this gesture: a global administrator revokes them on the MCP page of the account. Closing prevents new connections by application password (mail software, devices); sessions already open last a while.")
			case mcpCounted:
				if mcpN > 0 {
					summary += " " + lg.Tf("This revokes the MCP accesses of the account (%s) at once, then prevents new connections by application password (mail software, devices); sessions already open last a while.", lg.Nf(mcpN, "%d access", "%d accesses"))
				} else {
					if se.who.Delegated && !se.who.Global && mcpSecrets == 0 {
						summary += " " + lg.T("No MCP access that your rights let you see is to be revoked. Closing prevents new connections by application password (mail software, devices); sessions already open last a while.")
					} else if mcpSecrets > 0 {
						summary += " " + lg.T("The account has no MCP access by application password to revoke. Closing prevents new connections by application password (mail software, devices); sessions already open last a while.")
					} else {
						summary += " " + lg.T("The account has no MCP access to revoke. Closing prevents new connections by application password (mail software, devices); sessions already open last a while.")
					}
				}
			default:
				summary += " " + lg.T("The gateway does not answer: this gesture does not revoke the MCP accesses of the account, which are to be finished on its MCP page. Closing prevents new connections by application password (mail software, devices); sessions already open last a while. An MCP access that serves during the closure is refused for good; the others resume when the application passwords are opened again.")
			}
			if side != mcpAbsent && (side != mcpCounted || mcpSecrets > 0) {
				// An access made with an MCP secret does not rest on the application passwords: closing them leaves it serving.
				// Said when the account has one, and when the gateway cannot be asked: whatever the kind it makes its new ones with.
				summary += " " + lg.T("MCP accesses made with an MCP secret keep serving: to cut them, change the account's password or revoke its MCP accesses.")
			}
		}
		if confirm {
			summary += " " + lg.T("Closing erases no application password, and opening them again makes every one serve again: removing one is done in the user's webmail (connected applications).")
		}
	}
	if confirm || s.adminAccount(r, se, a) {
		if !s.secondConfirmation(w, r, se, confirmable{Section: sectionDomains, Back: target, Fields: []string{"setting", "value", "expected"}}, summary) {
			return
		}
	}
	act, err := s.begin(r, se, "account.two-factor-settings", []string{"ModifyAccount"}, &Target{Type: "account", ID: a.ID, Name: a.Name},
		before(a.Attrs, admin.Attrs{cur.Attr: nil}))
	if err != nil {
		s.auditDown(w, r, se, sectionDomains, err)
		return
	}
	// Closing the application passwords revokes first the account's MCP accesses, through the gateway, then closes: a closure is
	// never held back, so a gateway that does not answer leaves them, and the message says so.
	revoked, mcpFailed := 0, false
	if closes && side == mcpCounted && mcpN > 0 {
		rctx, stop := context.WithTimeout(ctx, mcpRevokeTime)
		ans, rerr := s.gw.Revoke(rctx, s.gwCaller(rctx, se), wire.RevokeBody{Account: a.Name, Credential: wire.CredentialAppPassword})
		stop()
		if rerr != nil {
			mcpFailed = true
		}
		revoked = len(ans.Revoked)
	}
	na, err := s.dir.ModifyAccount(ctx, a.ID, changes)
	done := after(na, admin.Attrs{cur.Attr: nil})
	if closes && side != mcpAbsent {
		if done == nil {
			done = map[string]any{}
		}
		// One trace for each case: the gateway's silence is a failure only when it was asked, and an administrator who is not global
		// was never going to revoke.
		switch {
		case side == mcpNotGlobal:
			done["mcp_revocation"] = "not_global"
		case side == mcpMute || mcpFailed:
			done["mcp_revocation"] = "failed"
		default:
			done["mcp_revocation"], done["mcp_accesses_revoked"] = "done", revoked
		}
	}
	act.End(err, done)
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			if revoked > 0 && pb != nil {
				pb.Message += " " + lg.Nf(revoked, "%d MCP access of the account was revoked first.", "%d MCP accesses of the account were revoked first.")
			}
			s.accountAgain(w, r, se, a, status, pb, changes)
		}
		return
	}
	msg := lg.Tf("%s of %s: %s.", cur.Label, a.Name, next.Words)
	switch {
	case closes && (side == mcpMute || mcpFailed):
		msg += " " + lg.T("The gateway did not answer: the MCP accesses of the account were not revoked; finish on its MCP page.")
	case closes && revoked > 0:
		msg += " " + lg.Nf(revoked, "%d MCP access revoked.", "%d MCP accesses revoked.")
	}
	s.done(w, r, se, msg, target)
}

// offeredNote is what is said of the MCP when the second factor is no longer offered to an account: only a gateway that makes its
// accesses with an application password needs it, and only that gateway is told so.
func (s *Server) offeredNote(r *http.Request, se *session, lg *i18n.Lang) string {
	if s.mcpKind(r, se) == wire.CredentialAppPassword {
		return lg.T("Without it, the account can no longer set it up, nor create MCP accesses.")
	}
	return lg.T("Without it, the account can no longer set it up.")
}
