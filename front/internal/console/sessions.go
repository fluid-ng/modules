// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The sessions and the lock of an account, for a migration day (docs/admin/conception.md, § 4,
// slice 3): who is connected, whether failed sign-ins locked the account, unlocking it, and closing
// its sessions. FOSS has no request that ends another account's session: the console changes
// zimbraAuthTokenValidityValue, which every request compares with its token, as a change of
// password does. The server judges each request.

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// sessionTypes: the types GetSessions knows that an operator looks at, in words.
var sessionTypes = []struct{ Type, Label string }{
	{"soap", i18n.Mark("Webmail and SOAP")}, {"imap", "IMAP"}, {"admin", i18n.Mark("Administration")},
}

type sessionRow struct {
	admin.Session
	Label string
}

// lockView is the lockout of an account: its state in its own attributes, the policy in them or,
// when the account does not set it, in its class of service.
type lockView struct {
	Status      string
	Locked      bool
	LockedAt    time.Time
	Failures    int
	LastFailure time.Time
	Policy      bool // the policy is known: set on the account, or its class of service was read
	Enabled     bool
	MaxFailures string
	Duration    string
}

type sessionsView struct {
	Account       *admin.Account
	Domain        string
	Self          bool
	Lock          lockView
	Sessions      []sessionRow
	SessionsError *problem
	Here          hereView
}

// ldapTime reads a generalized time of Zimbra, with or without its milliseconds.
func ldapTime(v string) time.Time {
	for _, layout := range []string{"20060102150405Z", "20060102150405.000Z"} {
		if t, err := time.Parse(layout, v); err == nil {
			return t
		}
	}
	return time.Time{}
}

// lockPolicy: the attributes of the lockout policy, which an account inherits from its class of
// service when it does not set them. The console reads accounts without that inheritance (applyCos
// false, so that the account page tells its own values apart), so it applies it here.
var lockPolicy = []string{"zimbraPasswordLockoutEnabled", "zimbraPasswordLockoutMaxFailures", "zimbraPasswordLockoutDuration"}

// lockOf reads the lock of an account; cos holds the attributes of its class of service, nil when
// they could not be read.
func lockOf(a, cos admin.Attrs) lockView {
	policy := admin.Attrs{}
	for _, n := range lockPolicy {
		if v := a.All(n); len(v) > 0 {
			policy[n] = v
		} else if v := cos.All(n); len(v) > 0 {
			policy[n] = v
		}
	}
	l := lockView{Status: a.Get("zimbraAccountStatus"), Policy: cos != nil || len(policy) == len(lockPolicy),
		Enabled: policy.Bool("zimbraPasswordLockoutEnabled"), MaxFailures: policy.Get("zimbraPasswordLockoutMaxFailures"),
		Duration: policy.Get("zimbraPasswordLockoutDuration")}
	l.Locked = l.Status == "lockout"
	l.LockedAt = ldapTime(a.Get("zimbraPasswordLockoutLockedTime"))
	for _, f := range a.All("zimbraPasswordLockoutFailureTime") {
		l.Failures++
		if t := ldapTime(f); t.After(l.LastFailure) {
			l.LastFailure = t
		}
	}
	return l
}

// accountCOS returns the attributes of the class of service an account uses: its own, else its
// domain's default, else the one named default, as Zimbra picks it. nil when the administrator
// cannot read them.
func (s *Server) accountCOS(r *http.Request, a *admin.Account) admin.Attrs {
	ctx := r.Context()
	id := a.Attrs.Get("zimbraCOSId")
	if id == "" {
		if d, err := s.dir.Domain(ctx, domainPart(a.Name)); err == nil {
			id = d.Attrs.Get("zimbraDomainDefaultCOSId")
		}
	}
	all, err := s.dir.AllCOS(ctx)
	if err != nil {
		return nil
	}
	for _, c := range all {
		if (id != "" && c.ID == id) || (id == "" && c.Name == "default") {
			return c.Attrs
		}
	}
	return nil
}

func (s *Server) sessionsPage(w http.ResponseWriter, r *http.Request, se *session) {
	s.renderSessions(w, r, se, r.PathValue("compte"), http.StatusOK, nil)
}

func (s *Server) renderSessions(w http.ResponseWriter, r *http.Request, se *session, name string, status int, pb *problem) {
	ctx := r.Context()
	a, err := s.dir.Account(ctx, name)
	if err != nil {
		s.notFound(w, r, se, "domaines", asAbsent(err))
		return
	}
	v := sessionsView{Account: a, Domain: domainPart(a.Name), Self: a.ID == se.who.ID,
		Lock: lockOf(a.Attrs, s.accountCOS(r, a))}
	for _, t := range sessionTypes {
		list, err := s.dir.Sessions(ctx, t.Type)
		if err != nil {
			var ok bool
			if v.SessionsError, ok = s.part(w, r, se, err); !ok {
				return
			}
			v.Sessions = nil
			break
		}
		for _, x := range list {
			if x.AccountID == a.ID || strings.EqualFold(x.Account, a.Name) {
				v.Sessions = append(v.Sessions, sessionRow{Session: x, Label: t.Label})
			}
		}
	}
	slices.SortStableFunc(v.Sessions, func(x, y sessionRow) int { return y.Accessed.Compare(x.Accessed) })
	v.Here = s.here(ctx, se)
	s.readRecord(r, se, "account.sessions.view", &Target{Type: "account", ID: a.ID, Name: a.Name})
	s.render(w, r, se, status, "sessions", page{Section: "domaines", Title: "Sessions de " + a.Name, Problem: pb, Data: v})
}

// unlock puts back to active an account that failed sign-ins locked; the server then forgets its
// failures (callback AccountStatus).
func (s *Server) unlock(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	a, err := s.dir.Account(ctx, r.PathValue("compte"))
	if err != nil {
		s.notFound(w, r, se, "domaines", asAbsent(err))
		return
	}
	back := s.prefix + "/comptes/" + url.PathEscape(a.Name) + "/sessions"
	if s.adminAccount(r, se, a) && !s.secondConfirmation(w, r, se, confirmable{Section: "domaines", Back: back},
		lang(r).Tf("Unlock the account of the administrator %s.", a.Name)) {
		return
	}
	l := lockOf(a.Attrs, nil)
	if !l.Locked {
		s.done(w, r, se, lang(r).Tf("%s is not locked by sign-in failures.", a.Name), back)
		return
	}
	changes := admin.Attrs{"zimbraAccountStatus": {"active"}}
	was := map[string]any{"zimbraAccountStatus": "lockout", "echecs": l.Failures}
	if !l.LockedAt.IsZero() {
		was["zimbraPasswordLockoutLockedTime"] = a.Attrs.Get("zimbraPasswordLockoutLockedTime")
	}
	// The intention says the lock as it was, before the server is asked.
	act, err := s.audit.Begin(Event{ID: admin.RequestID(ctx), Admin: &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated}, Session: sessionHash(se.id),
		IP: se.ip, Agent: agent(r), Action: "account.unlock", SOAP: []string{"ModifyAccount"},
		Target: &Target{Type: "account", ID: a.ID, Name: a.Name}, Before: was})
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	na, err := s.dir.ModifyAccount(ctx, a.ID, changes)
	act.End(err, after(na, changes))
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.renderSessions(w, r, se, a.Name, status, pb)
		}
		return
	}
	s.done(w, r, se, lang(r).Tf("%s is unlocked: they can sign in again.", a.Name), back)
}

// closeSessions changes zimbraAuthTokenValidityValue: every token of the account stops opening
// anything at its next request. What authenticates by password (IMAP, POP) is not cut.
func (s *Server) closeSessions(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	a, err := s.dir.Account(ctx, r.PathValue("compte"))
	if err != nil {
		s.notFound(w, r, se, "domaines", asAbsent(err))
		return
	}
	back := s.prefix + "/comptes/" + url.PathEscape(a.Name) + "/sessions"
	if a.ID != se.who.ID && s.adminAccount(r, se, a) && !s.secondConfirmation(w, r, se, confirmable{Section: "domaines", Back: back},
		lang(r).Tf("Close the sessions of the administrator %s.", a.Name)) {
		return
	}
	n, _ := strconv.Atoi(a.Attrs.Get("zimbraAuthTokenValidityValue"))
	changes := admin.Attrs{"zimbraAuthTokenValidityValue": {strconv.Itoa(n + 1)}}
	act, err := s.begin(r, se, "account.sessions.close", []string{"ModifyAccount"}, &Target{Type: "account", ID: a.ID, Name: a.Name},
		before(a.Attrs, changes))
	if err != nil {
		s.auditDown(w, r, se, "domaines", err)
		return
	}
	na, err := s.dir.ModifyAccount(ctx, a.ID, changes)
	act.End(err, after(na, changes))
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			s.renderSessions(w, r, se, a.Name, status, pb)
		}
		return
	}
	if a.ID == se.who.ID {
		// Its own token too: the console's session has nothing left to open, and ends here.
		s.expired(w, r, se)
		return
	}
	s.done(w, r, se, lang(r).Tf("Sessions of %s closed: they stop at their next request.", a.Name), back)
}
