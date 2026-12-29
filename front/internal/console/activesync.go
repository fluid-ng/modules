// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// ActiveSync for an account: its own setting, over its class of service's. fluid-ng-eas lets a device
// in only when the account's value, its own or its class's, is TRUE; an attribute set nowhere is
// FALSE. Opening it opens an access by password: it goes through the second confirmation. Closing it
// does not, except on an administrator's account, as every change there.

const mobileSync = "zimbraFeatureMobileSyncEnabled"

// mobileSyncAttrs: what the journal holds, before and after.
var mobileSyncAttrs = admin.Attrs{mobileSync: nil}

// activeSyncView: the card on the account page, and what the devices page says.
type activeSyncView struct {
	Can   bool   // the administrator may set it on the account
	Own   string // the account's own value: "", TRUE or FALSE
	Class string // its class's: TRUE or FALSE, unset being FALSE; "" when the console cannot read the class
}

func (v activeSyncView) effective() string {
	if v.Own != "" {
		return v.Own
	}
	return v.Class
}

// Open: the account may sync, as far as the console can tell.
func (v activeSyncView) Open() bool { return v.effective() == "TRUE" }

// Closed: the account may not.
func (v activeSyncView) Closed() bool { return v.effective() == "FALSE" }

// ByClass: the account has no setting of its own.
func (v activeSyncView) ByClass() bool { return v.Own == "" }

// Show: the card appears to whom may change it, or when it has something to say.
func (v activeSyncView) Show() bool { return v.Can || v.effective() != "" }

// ClassWordsIn says the class's value in the language l; "" when it is not known.
func (v activeSyncView) ClassWordsIn(l *i18n.Lang) string { return openWordsIn(l, v.Class) }

// WordsIn says the setting in the language l, as the card and the summaries do.
func (v activeSyncView) WordsIn(l *i18n.Lang) string {
	if v.Own != "" {
		return openWordsIn(l, v.Own)
	}
	if c := openWordsIn(l, v.Class); c != "" {
		return l.Tf("inherited from the class (%s)", c)
	}
	return l.T("inherited from the class")
}

func openWordsIn(l *i18n.Lang, v string) string {
	switch v {
	case "TRUE":
		return l.T("open")
	case "FALSE":
		return l.T("closed")
	}
	return ""
}

// classSetting reads an attribute in the class of service the account falls under: its own, or its
// domain's default, or « default ». known is false when the console cannot read that class: not
// listed to this administrator, or the domain not read when the account has no class of its own.
func classSetting(a *admin.Account, cos []admin.COS, domainDefault string, domainRead bool, attr string) (value string, known bool) {
	id := a.Attrs.Get("zimbraCOSId")
	if id == "" && !domainRead {
		return "", false
	}
	if id == "" {
		id = domainDefault
	}
	for _, c := range cos {
		if (id != "" && c.ID == id) || (id == "" && c.Name == "default") {
			return c.Attrs.Get(attr), true
		}
	}
	return "", false
}

func newActiveSyncView(a *admin.Account, rg admin.Rights, class string, classKnown bool) activeSyncView {
	return newOpeningView(a, rg, mobileSync, class, classKnown)
}

// newOpeningView: the setting of an account for an attribute that opens an access, ActiveSync's or Exchange's.
func newOpeningView(a *admin.Account, rg admin.Rights, attr, class string, classKnown bool) activeSyncView {
	v := activeSyncView{Can: rg.CanSet(attr), Own: strings.ToUpper(strings.TrimSpace(a.Attrs.Get(attr)))}
	if v.Own != "TRUE" && v.Own != "FALSE" {
		v.Own = ""
	}
	if classKnown {
		v.Class = "FALSE"
		if strings.EqualFold(strings.TrimSpace(class), "TRUE") {
			v.Class = "TRUE"
		}
	}
	return v
}

// activeSyncOf: the setting of an account, for a page that has not read its class (the devices page).
func (s *Server) activeSyncOf(ctx context.Context, a *admin.Account, rg admin.Rights) activeSyncView {
	cos, _ := s.dir.AllCOS(ctx)
	defaultID, read := "", false
	if d, err := s.dir.Domain(ctx, domainPart(a.Name)); err == nil {
		defaultID, read = d.Attrs.Get("zimbraDomainDefaultCOSId"), true
	}
	class, known := classSetting(a, cos, defaultID, read, mobileSync)
	return newActiveSyncView(a, rg, class, known)
}

// setActiveSync opens or closes ActiveSync for an account, or gives it back to its class.
func (s *Server) setActiveSync(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	a, err := s.dir.Account(ctx, r.PathValue("compte"))
	if err != nil {
		s.notFound(w, r, se, "domaines", asAbsent(err))
		return
	}
	v := s.accountView(r, se, a)
	cur := v.ActiveSync
	if !cur.Can {
		s.accountAgain(w, r, se, a, http.StatusForbidden, &problem{lang(r).Tf("Your rights do not allow you to open or close ActiveSync for this account: "+
			"it takes, on the account, the right to set %s.", mobileSync), ""}, nil)
		return
	}
	want := strings.TrimSpace(r.PostFormValue("activesync"))
	if want != "" && want != "TRUE" && want != "FALSE" {
		s.accountAgain(w, r, se, a, http.StatusBadRequest, &problem{lang(r).T("Unexpected value for ActiveSync."), ""}, nil)
		return
	}
	target := s.prefix + "/comptes/" + url.PathEscape(a.Name)
	if want == cur.Own {
		s.done(w, r, se, lang(r).T("Nothing to save."), target)
		return
	}
	next := cur
	next.Own = want
	changes := admin.Attrs{mobileSync: nil}
	if want != "" {
		changes[mobileSync] = []string{want}
	}
	// A change may open the access when the account was not known open, and will not be known closed.
	if opens := !cur.Open() && !next.Closed(); opens || s.adminAccount(r, se, a) {
		summary := lang(r).Tf("ActiveSync of %s: %s → %s.", a.Name, cur.WordsIn(lang(r)), next.WordsIn(lang(r)))
		if opens {
			summary += " " + lang(r).T("A phone will be able to synchronise with this account by password.")
		}
		if !s.secondConfirmation(w, r, se, confirmable{Section: "domaines", Back: target, Fields: []string{"activesync"}}, summary) {
			return
		}
	}
	act, err := s.begin(r, se, "account.activesync", []string{"ModifyAccount"}, &Target{Type: "account", ID: a.ID, Name: a.Name}, before(a.Attrs, mobileSyncAttrs))
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	na, err := s.dir.ModifyAccount(ctx, a.ID, changes)
	act.End(err, after(na, mobileSyncAttrs))
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.accountAgain(w, r, se, a, status, pb, changes)
		}
		return
	}
	s.done(w, r, se, lang(r).Tf("ActiveSync of %s: %s.", a.Name, next.WordsIn(lang(r))), target)
}
