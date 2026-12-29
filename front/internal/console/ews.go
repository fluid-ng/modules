// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// Exchange (EWS) for an account: its own setting, over its class of service's, as ActiveSync's. The Exchange
// program of v1 lets a client in only when the account's value, its own or its class's, is TRUE; an attribute set
// nowhere is FALSE. Opening it opens an access by password, so it goes through the second confirmation, as
// ActiveSync does.

const ewsEnabled = "zimbraFeatureEwsEnabled"

// ewsAttrs: what the journal holds, before and after.
var ewsAttrs = admin.Attrs{ewsEnabled: nil}

// ewsView: the card on the account page. The setting reads as ActiveSync's: Own, Class, Can.
type ewsView = activeSyncView

// ewsPackage is the program's package, read in the status of dpkg as the modules page does.
const ewsPackage = "fluid-ng-exchange-zimbra"

// zimbraJar is the package of Zimbra that holds the mailbox code, whose version says whether the flag the Exchange
// program reads (zimbraFeatureEwsEnabled in the account information) is carried: « …+zcsng<N> ».
const zimbraJar = "zimbra-common-core-jar"

// ewsFlagBuild is the first +zcsng<N> of Zimbra that carries the flag. 0 while no published release does: nothing of
// Exchange is then shown, but a setting already open by hand. To set when the release that carries the flag is built.
const ewsFlagBuild = 0

var zcsngBuild = regexp.MustCompile(`\+zcsng(\d+)$`)

// zcsngOf reads N in « …+zcsngN »; false when the version has none.
func zcsngOf(version string) (int, bool) {
	m := zcsngBuild.FindStringSubmatch(version)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

// ewsOffered: the Exchange program is installed and Zimbra carries the flag it reads. Otherwise the console says
// nothing of Exchange, as it does not offer what the server cannot do.
func (s *Server) ewsOffered() bool {
	from := s.ewsFlagFrom
	if from == 0 {
		from = ewsFlagBuild
	}
	if from == 0 {
		return false
	}
	read := s.packages
	if read == nil {
		read = func() (map[string]string, error) { return installedPackages(dpkgStatusPath) }
	}
	pk, err := read()
	if err != nil {
		return false
	}
	if _, ok := pk[ewsPackage]; !ok {
		return false
	}
	zimbra := s.zimbraVersion
	if zimbra == nil {
		zimbra = func() (string, error) {
			m, err := dpkgInstalled(dpkgStatusPath, func(name string) bool { return name == zimbraJar })
			return m[zimbraJar], err
		}
	}
	v, err := zimbra()
	if err != nil {
		return false
	}
	n, ok := zcsngOf(v)
	return ok && n >= from
}

// setEws opens or closes Exchange (EWS) for an account, or gives it back to its class.
func (s *Server) setEws(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	a, err := s.dir.Account(ctx, r.PathValue("compte"))
	if err != nil {
		s.notFound(w, r, se, sectionDomains, asAbsent(err))
		return
	}
	v := s.accountView(r, se, a)
	cur := v.EWS
	if !cur.Can {
		s.accountAgain(w, r, se, a, http.StatusForbidden, &problem{lang(r).Tf("Your rights do not allow you to open or close Exchange (EWS) for this account: "+
			"it takes, on the account, the right to set %s.", ewsEnabled), ""}, nil)
		return
	}
	want := strings.TrimSpace(r.PostFormValue("ews"))
	if want != "" && want != "TRUE" && want != "FALSE" {
		s.accountAgain(w, r, se, a, http.StatusBadRequest, &problem{lang(r).T("Unexpected value for Exchange (EWS)."), ""}, nil)
		return
	}
	target := s.prefix + "/comptes/" + url.PathEscape(a.Name)
	if want == cur.Own {
		s.done(w, r, se, lang(r).T("Nothing to save."), target)
		return
	}
	next := cur
	next.Own = want
	changes := admin.Attrs{ewsEnabled: nil}
	if want != "" {
		changes[ewsEnabled] = []string{want}
	}
	// A change may open the access when the account was not known open, and will not be known closed.
	if opens := !cur.Open() && !next.Closed(); opens || s.adminAccount(r, se, a) {
		summary := lang(r).Tf("Exchange (EWS) of %s: %s → %s.", a.Name, cur.WordsIn(lang(r)), next.WordsIn(lang(r)))
		if opens {
			summary += " " + lang(r).T("An Exchange client will be able to connect to this account by password.")
		}
		if !s.secondConfirmation(w, r, se, confirmable{Section: sectionDomains, Back: target, Fields: []string{"ews"}}, summary) {
			return
		}
	}
	act, err := s.begin(r, se, "account.ews", []string{"ModifyAccount"}, &Target{Type: "account", ID: a.ID, Name: a.Name}, before(a.Attrs, ewsAttrs))
	if err != nil {
		s.auditDown(w, r, se, sectionDomains, err)
		return
	}
	na, err := s.dir.ModifyAccount(ctx, a.ID, changes)
	act.End(err, after(na, ewsAttrs))
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.accountAgain(w, r, se, a, status, pb, changes)
		}
		return
	}
	s.done(w, r, se, lang(r).Tf("Exchange (EWS) of %s: %s.", a.Name, next.WordsIn(lang(r))), target)
}
