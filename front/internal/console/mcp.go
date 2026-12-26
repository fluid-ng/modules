// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The MCP door of the gateway: which domains are open to it and under which ceilings, which
// accounts are closed one by one, and, for an account, its state and its grants. fluid-ng-gateway keeps the door and the grants'
// files; the console asks over the gateway's administration socket with the administrator's own token, which the gateway proves
// to be a global administrator's. The console never creates a token: it is made in the webmail, with the user's code.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/gateway/order"
	"github.com/fluid-ng/modules/front/internal/gateway/wire"
	"github.com/fluid-ng/modules/front/internal/gwadmin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// mcpListTime bounds the reading of the door on the MCP pages: a gateway that does not answer holds a page back this long at most. A
// variable for the tests only.
var mcpListTime = 20 * time.Second

// UseGateway gives the console the gateway's administration socket. Without it, or while the socket is not there, the console has
// no MCP page.
func (s *Server) UseGateway(g gwadmin.Service) { s.gw = g }

func (s *Server) gwThere() bool { return s.gw != nil && s.gw.Available() }

// gwCaller is the administrator the gateway is asked for. Each order of a gesture is written to the console's audit log before it is
// sent, under the request's identifier, with the identifier the gateway writes to its own lines: the two journals meet there. The
// orders that only read (the list) are not written.
func (s *Server) gwCaller(ctx context.Context, se *session) gwadmin.Caller {
	who := &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated}
	id, hash := admin.RequestID(ctx), sessionHash(se.id)
	return gwadmin.Caller{Token: se.token, Admin: order.Admin{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated},
		OnOrder: func(act, jti string) error {
			if act == "list" {
				return nil
			}
			return s.audit.Order(Event{ID: id, Admin: who, Session: hash, Action: "mcp.order", Detail: act + " " + jti})
		}}
}

// mcpDurations are the longest grants a domain may allow, in days: never « no end ».
var mcpDurations = []int{30, 60, 90, 365}

// codeCountChanged is the console's own: the number of accesses a page announced is no longer the true one.
const codeCountChanged = "count_changed"

// gwProblemOf says it to this administrator: a delegated administrator whom the gateway does not recognise as one is told that this
// gateway does not take delegated administrators (an older gateway, or one without the reading of rights), not to sign in again.
func gwProblemOf(lg *i18n.Lang, se *session, err error) (int, *problem) {
	if se != nil && se.who.Delegated && !se.who.Global {
		switch gwadmin.CodeOf(err) {
		case gwadmin.CodeNotGlobal, gwadmin.CodeNoToken:
			return http.StatusForbidden, &problem{lg.T("This gateway does not take delegated administrators: ask a global administrator, or the operator to update it."), ""}
		}
	}
	return gwProblem(lg, err)
}

// gwProblem says an error of the gateway in words, in the administrator's language.
func gwProblem(lg *i18n.Lang, err error) (int, *problem) {
	if errors.Is(err, context.DeadlineExceeded) {
		return http.StatusGatewayTimeout, &problem{lg.T("The MCP gateway did not answer in time: the gesture may have been done. Read the page again before doing it again."), ""}
	}
	switch gwadmin.CodeOf(err) {
	case gwadmin.CodeNotGlobal, gwadmin.CodeNoToken:
		return http.StatusForbidden, &problem{lg.T("The gateway did not recognise your administration token: only a global administrator can act on the MCP door. Sign in again."), ""}
	case gwadmin.CodeVerify:
		return http.StatusServiceUnavailable, &problem{lg.T("The gateway could not check your token with Zimbra (administration port): your token is not at fault. Tell the operator."), ""}
	case gwadmin.CodeOrderRefused:
		return http.StatusBadGateway, &problem{lg.T("The gateway did not accept the console's order: nothing was changed. Try again, and tell the operator if it lasts."), ""}
	case gwadmin.CodeNoKey:
		return http.StatusServiceUnavailable, &problem{lg.T("The gateway does not hold the console's key yet: nothing was changed. Tell the operator."), ""}
	case gwadmin.CodeNotOpen:
		return http.StatusConflict, &problem{lg.T("This domain is not open to MCP."), ""}
	case gwadmin.CodeAlreadyOpen:
		return http.StatusConflict, &problem{lg.T("This domain is already open to MCP: change its ceilings on this page."), ""}
	case gwadmin.CodeNotRead:
		return http.StatusUnprocessableEntity, &problem{lg.T("The gateway could not read this account in the directory: nothing was changed."), ""}
	case gwadmin.CodeNoGrant:
		return http.StatusNotFound, &problem{lg.T("This access no longer exists: it may have been removed meanwhile."), ""}
	case gwadmin.CodeAudit:
		return http.StatusServiceUnavailable, &problem{lg.T("An audit log cannot be written (the console's or the gateway's): nothing acts without a trace, and nothing was done. Tell the operator."), ""}
	case gwadmin.CodeTooLarge:
		return http.StatusConflict, &problem{lg.T("The door is too large to close one more account one by one: close by domain."), ""}
	case codeCountChanged:
		return http.StatusConflict, &problem{lg.T("The number of accesses has changed since the page was shown: read it again and start over."), ""}
	case gwadmin.CodeUnknown:
		return http.StatusNotFound, &problem{lg.T("Unknown object: it does not exist, or it is outside your rights."), ""}
	case gwadmin.CodeForbidden:
		return http.StatusForbidden, &problem{lg.T("Your rights do not allow this gesture on this domain."), ""}
	case gwadmin.CodeScopeDown:
		return http.StatusServiceUnavailable, &problem{lg.T("The gateway could not read your rights with Zimbra: nothing was changed. Try again, or tell the operator."), ""}
	case gwadmin.CodeTooMany:
		return http.StatusRequestEntityTooLarge, &problem{lg.T("Too many objects to judge for your rights: reduce your reach, or ask a global administrator."), ""}
	case gwadmin.CodeBadRequest:
		return http.StatusBadRequest, &problem{lg.T("The gateway refused the request as malformed."), ""}
	case gwadmin.ReasonUnreachable:
		return http.StatusServiceUnavailable, &problem{lg.T("The MCP gateway does not answer on its administration socket: \"systemctl status fluid-ng-gateway\" says whether it runs."), ""}
	}
	return http.StatusBadGateway, &problem{lg.T("The MCP gateway answered in a way the console cannot read."), ""}
}

func (s *Server) noGateway(w http.ResponseWriter, r *http.Request, se *session) {
	lg := lang(r)
	s.render(w, r, se, http.StatusNotFound, errorTemplate, page{Section: "mcp", Title: lg.T("Not found"), Problem: &problem{
		lg.T("The MCP gateway is not on this server, or its administration socket is not open to the console."), ""}})
}

// mcpAdmin tells whether the administrator may use the MCP pages: a global one, or a delegated one, whom the gateway then judges
// object by object, with its own token, and who sees and does nothing outside its reach.
func mcpAdmin(se *session) bool { return se.who.Global || se.who.Delegated }

// mcpGuard reserves a handler to the administrators the gateway may judge, and to a console that has the socket.
func (s *Server) mcpGuard(w http.ResponseWriter, r *http.Request, se *session) bool {
	if !mcpAdmin(se) {
		lg := lang(r)
		s.render(w, r, se, http.StatusForbidden, errorTemplate, page{Section: "mcp", Title: lg.T("Access denied"),
			Problem: &problem{lg.T("The MCP door is reserved to administrators."), ""}})
		return false
	}
	if !s.gwThere() {
		s.noGateway(w, r, se)
		return false
	}
	return true
}

// --- The page of the door ---

type mcpDomainRow struct {
	Name       string
	Shares     bool
	MaxDays    int
	Grants     int // the grants of its accounts
	WithShares int // those that reach the shared folders: a policy without shares removes them
	Held       int // those the ceiling now bounds or ends before their own end: a higher ceiling gives their days back
	// What the administrator may do here: a global one everything; a delegated one what the gateway says (can), which it then
	// judges again at each gesture.
	Edit     bool // change the ceilings
	CanClose bool // close the domain
	Delegate bool // a delegated administrator: the page says what it lacks
}

type mcpAccountRow struct{ Address, ID string }

type mcpView struct {
	Read      bool
	Answers   bool // the gateway answered its health route
	ReadError *problem
	DoorError string
	Domains   []mcpDomainRow
	Closed    []mcpAccountRow
	Active    int
	Durations []int
	Fresh     int
}

// mcpCounts counts, by domain, the grants of a listing as the page tells them before a gesture.
func mcpCounts(l wire.ListAnswer, now time.Time, delegate bool) map[string]*mcpDomainRow {
	rows := map[string]*mcpDomainRow{}
	if l.Door != nil {
		for _, d := range l.Door.Domains {
			row := &mcpDomainRow{Name: d.Name, Shares: d.Shares, MaxDays: d.MaxDays, Edit: true, CanClose: true}
			if delegate {
				row.Delegate = true
				row.Edit = d.Can != nil && d.Can.Set
				row.CanClose = d.Can != nil && d.Can.Set && d.Can.List
			}
			rows[d.Name] = row
		}
	}
	for _, g := range l.Grants {
		row := rows[domainPart(g.Address)]
		if row == nil {
			continue
		}
		row.Grants++
		if g.Shares {
			row.WithShares++
		}
		if g.Expires.After(now) && g.End.Before(g.Expires) {
			row.Held++
		}
	}
	return rows
}

func (s *Server) mcpPage(w http.ResponseWriter, r *http.Request, se *session) {
	s.renderMCP(w, r, se, http.StatusOK, nil)
}

func (s *Server) renderMCP(w http.ResponseWriter, r *http.Request, se *session, status int, pb *problem) {
	if !s.mcpGuard(w, r, se) {
		return
	}
	lg := lang(r)
	v := mcpView{Durations: mcpDurations, Fresh: s.fresh(se)}
	hctx, stop := context.WithTimeout(r.Context(), 3*time.Second)
	v.Answers = s.gw.Health(hctx) == nil
	stop()
	lctx, stopList := context.WithTimeout(r.Context(), mcpListTime)
	l, err := s.gw.List(lctx, s.gwCaller(lctx, se))
	stopList()
	t := &Target{Type: "mcp", Name: "door"}
	if err != nil {
		st, p := gwProblemOf(lg, se, err)
		v.ReadError = p
		if status == http.StatusOK {
			status = st
		}
		s.refusedReading(r, se, "mcp.read", t, err)
	} else {
		v.Read, v.DoorError = true, l.DoorErr
		rows := mcpCounts(l, time.Now(), se.who.Delegated && !se.who.Global)
		for _, name := range slices.Sorted(mapKeys(rows)) {
			v.Domains = append(v.Domains, *rows[name])
		}
		if l.Door != nil {
			v.Active = len(l.Door.Active)
			seen := map[string]bool{}
			for _, a := range l.Door.Closure {
				seen[a.Address] = true
				v.Closed = append(v.Closed, mcpAccountRow{Address: a.Address, ID: a.ID})
			}
			for _, a := range l.Door.Closed {
				if !seen[a] {
					v.Closed = append(v.Closed, mcpAccountRow{Address: a})
				}
			}
			slices.SortFunc(v.Closed, func(x, y mcpAccountRow) int { return strings.Compare(x.Address, y.Address) })
		}
		s.readRecordDetail(r, se, "mcp.read", t, fmt.Sprintf("%d open domain(s), %d access(es)", len(v.Domains), len(l.Grants)))
	}
	s.render(w, r, se, status, "mcp", page{Section: "mcp", Title: "MCP", Problem: pb, Data: v})
}

func mapKeys[K comparable, V any](m map[K]V) func(func(K) bool) {
	return func(yield func(K) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// durationOf reads a duration the form sends: one of the four, nothing else.
func durationOf(v string) (int, bool) {
	n, err := strconv.Atoi(v)
	return n, err == nil && slices.Contains(mcpDurations, n)
}

// durationNow reads the duration the form of a domain already open sends: one of the four, or the ceiling the domain has now
// (the command line sets any number of days, 365 at most), which the page shows and the form sends back while nobody touches it.
func durationNow(v string, current int) (int, bool) {
	if n, ok := durationOf(v); ok {
		return n, true
	}
	n, err := strconv.Atoi(v)
	return n, err == nil && n == current
}

// Menu is the durations the form of this domain offers: the four, and its own ceiling when it is none of them, in order.
func (r mcpDomainRow) Menu() []int {
	m := slices.Clone(mcpDurations)
	if !slices.Contains(m, r.MaxDays) {
		m = append(m, r.MaxDays)
		slices.Sort(m)
	}
	return m
}

// policyWords says a policy to the administrator.
func policyWords(lg *i18n.Lang, shares bool, days int) string {
	w := lg.T("without the shared folders")
	if shares {
		w = lg.T("with the shared folders")
	}
	return lg.Tf("%s, %d days at most", w, days)
}

// onlyAppPasswords tells whether every access a gesture removed rested on an application password: the message says so. With an MCP secret
// among them, or what a gateway that does not say its kind leaves empty, it is read as before, an application password, except for a secret.
func onlyAppPasswords(rs []wire.WireRevoked) bool {
	return !slices.ContainsFunc(rs, func(r wire.WireRevoked) bool { return r.Credential == wire.CredentialMCP })
}

// staysInTheAccount says what remains in the account of the accesses a gesture removed: their application passwords, or, when an MCP
// secret is among them, their credentials, which the user removes in their webmail.
func staysInTheAccount(lg *i18n.Lang, rs []wire.WireRevoked) string {
	if onlyAppPasswords(rs) {
		return lg.T("Their \"MCP — …\" application passwords stay in the account: the user removes them in their webmail (connected applications).")
	}
	return lg.T("Their credentials (application password or MCP secret) stay in the account: the user removes them in their webmail (connected applications).")
}

// mcpOpenDomain opens a domain to the MCP, under its ceilings and the second confirmation: every account of the domain may then,
// once its user has turned MCP on, give a tool read access to its mail.
func (s *Server) mcpOpenDomain(w http.ResponseWriter, r *http.Request, se *session) {
	if !s.mcpGuard(w, r, se) {
		return
	}
	ctx, lg := r.Context(), lang(r)
	days, ok := durationOf(r.PostFormValue("duration"))
	if !ok {
		s.renderMCP(w, r, se, http.StatusBadRequest, &problem{lg.T("Choose a longest duration: 30, 60, 90 days or one year."), ""})
		return
	}
	shares := r.PostFormValue("shares") == "yes"
	d, err := s.domainFor(ctx, se, strings.TrimSpace(r.PostFormValue("domain")))
	if err != nil {
		s.notFound(w, r, se, "mcp", err)
		return
	}
	summary := lg.Tf("Open MCP to the accounts of %s, %s. Each user of the domain will be able, once MCP is turned on in their webmail, "+
		"to give an artificial-intelligence tool read access to their mail, for %d days at most.", d.Name, policyWords(lg, shares, days), days)
	back := s.prefix + "/mcp"
	if !s.secondConfirmation(w, r, se, confirmable{Section: "mcp", Back: back, Fields: []string{"domain", "shares", "duration"}}, summary) {
		return
	}
	act, err := s.audit.Begin(Event{ID: admin.RequestID(ctx), Admin: &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated}, Session: sessionHash(se.id),
		IP: se.ip, Agent: agent(r), Action: "mcp.domain.open", Detail: "fluid-ng-gateway",
		Target: &Target{Type: "domain", ID: d.ID, Name: d.Name}, Before: map[string]any{"shares": shares, "max_days": days}})
	if err != nil {
		s.auditDown(w, r, se, "mcp", err)
		return
	}
	_, err = s.gw.Door(ctx, s.gwCaller(ctx, se), gwadmin.VerbOpen, wire.DoorBody{Domain: d.Name, Shares: &shares, MaxDays: &days})
	var after map[string]any
	if err == nil {
		after = map[string]any{"shares": shares, "max_days": days}
	}
	act.End(err, after)
	if err != nil {
		st, pb := gwProblemOf(lg, se, err)
		s.renderMCP(w, r, se, st, pb)
		return
	}
	s.done(w, r, se, lg.Tf("MCP is open to the accounts of %s (%s). Each user turns it on in their webmail.", d.Name, policyWords(lg, shares, days)), back)
}

// mcpSetPolicy changes a domain's ceilings. Widening one asks the second confirmation; the number of accesses that get their days
// back is on the page, before the gesture, and so is the number of accesses that withdrawing the shares removes.
func (s *Server) mcpSetPolicy(w http.ResponseWriter, r *http.Request, se *session) {
	if !s.mcpGuard(w, r, se) {
		return
	}
	ctx, lg := r.Context(), lang(r)
	name := r.PathValue("domain")
	if _, err := strconv.Atoi(r.PostFormValue("duration")); err != nil {
		s.renderMCP(w, r, se, http.StatusBadRequest, &problem{lg.T("Choose a longest duration: 30, 60, 90 days or one year."), ""})
		return
	}
	shares := r.PostFormValue("shares") == "yes"
	l, err := s.gw.List(ctx, s.gwCaller(ctx, se))
	if err != nil {
		st, pb := gwProblemOf(lg, se, err)
		s.renderMCP(w, r, se, st, pb)
		return
	}
	row := mcpCounts(l, time.Now(), false)[name]
	if row == nil {
		st, pb := gwProblemOf(lg, se, &gwadmin.Error{Status: http.StatusConflict, Code: gwadmin.CodeNotOpen})
		s.renderMCP(w, r, se, st, pb)
		return
	}
	days, ok := durationNow(r.PostFormValue("duration"), row.MaxDays)
	if !ok {
		s.renderMCP(w, r, se, http.StatusBadRequest, &problem{lg.T("Choose a longest duration: 30, 60, 90 days or one year."), ""})
		return
	}
	if row.Shares == shares && row.MaxDays == days {
		s.done(w, r, se, lg.T("Nothing to change."), s.prefix+"/mcp")
		return
	}
	withdrawn := row.Shares && !shares
	if withdrawn && r.PostFormValue("expected") != strconv.Itoa(row.WithShares) {
		s.renderMCP(w, r, se, http.StatusConflict, &problem{lg.Tf("Withdrawing the shared folders of %s removes %s: the page did not announce that many. "+
			"Read the number again and start over.", name, lg.Nf(row.WithShares, "%d access", "%d accesses")), ""})
		return
	}
	widened := (shares && !row.Shares) || days > row.MaxDays
	back := s.prefix + "/mcp"
	if widened {
		summary := lg.Tf("Widen the MCP ceilings of %s: from \"%s\" to \"%s\".", name, policyWords(lg, row.Shares, row.MaxDays), policyWords(lg, shares, days))
		if row.Held > 0 {
			summary += " " + lg.Nf(row.Held, "%d access, today bounded or ended by the ceiling, will get back the days it took from it.", "%d accesses, today bounded or ended by the ceiling, will get back the days it took from them.")
		}
		if !s.secondConfirmation(w, r, se, confirmable{Section: "mcp", Back: back, Fields: []string{"shares", "duration", "expected"}}, summary) {
			return
		}
	}
	act, err := s.audit.Begin(Event{ID: admin.RequestID(ctx), Admin: &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated}, Session: sessionHash(se.id),
		IP: se.ip, Agent: agent(r), Action: "mcp.domain.policy", Detail: "fluid-ng-gateway",
		Target: &Target{Type: "domain", Name: name},
		Before: map[string]any{"shares": row.Shares, "max_days": row.MaxDays, "accesses_with_shares": row.WithShares}})
	if err != nil {
		s.auditDown(w, r, se, "mcp", err)
		return
	}
	ans, err := s.gw.Door(ctx, s.gwCaller(ctx, se), gwadmin.VerbPolicy, wire.DoorBody{Domain: name, Shares: &shares, MaxDays: &days})
	var after map[string]any
	if err == nil {
		after = map[string]any{"shares": shares, "max_days": days, "accesses_removed": len(ans.Revoked)}
	}
	act.End(err, after)
	if err != nil {
		st, pb := gwProblemOf(lg, se, err)
		s.renderMCP(w, r, se, st, pb)
		return
	}
	msg := lg.Tf("MCP ceilings of %s: %s.", name, policyWords(lg, shares, days))
	if n := len(ans.Revoked); n > 0 {
		if onlyAppPasswords(ans.Revoked) {
			msg += " " + lg.Nf(n, "%d access with shared folders removed: its application password stays in the account.", "%d accesses with shared folders removed: their application passwords stay in the accounts.")
		} else {
			msg += " " + lg.Nf(n, "%d access with shared folders removed: its credential stays in the account.", "%d accesses with shared folders removed: their credentials stay in the accounts.")
		}
	}
	s.done(w, r, se, msg, back)
}

// mcpCloseDomain closes a domain to the MCP: its accounts are deactivated and every grant of theirs is removed, at once; opening
// the domain again gives none back. The page says how many at least, counted by the address each grant was written for: the
// gateway also removes those of accounts renamed into the domain, which only it can tell, and the message says how many in all.
// Closing is not confirmed again.
func (s *Server) mcpCloseDomain(w http.ResponseWriter, r *http.Request, se *session) {
	if !s.mcpGuard(w, r, se) {
		return
	}
	ctx, lg := r.Context(), lang(r)
	name := r.PathValue("domain")
	l, err := s.gw.List(ctx, s.gwCaller(ctx, se))
	if err != nil {
		st, pb := gwProblemOf(lg, se, err)
		s.renderMCP(w, r, se, st, pb)
		return
	}
	row := mcpCounts(l, time.Now(), false)[name]
	if row == nil {
		st, pb := gwProblemOf(lg, se, &gwadmin.Error{Status: http.StatusConflict, Code: gwadmin.CodeNotOpen})
		s.renderMCP(w, r, se, st, pb)
		return
	}
	if r.PostFormValue("expected") != strconv.Itoa(row.Grants) {
		s.renderMCP(w, r, se, http.StatusConflict, &problem{lg.Tf("Closing %s removes at least %s: the page did not announce that many. "+
			"Read the number again and start over.", name, lg.Nf(row.Grants, "%d access", "%d accesses")), ""})
		return
	}
	act, err := s.audit.Begin(Event{ID: admin.RequestID(ctx), Admin: &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated}, Session: sessionHash(se.id),
		IP: se.ip, Agent: agent(r), Action: "mcp.domain.close", Detail: "fluid-ng-gateway",
		Target: &Target{Type: "domain", Name: name}, Before: map[string]any{"accesses": row.Grants}})
	if err != nil {
		s.auditDown(w, r, se, "mcp", err)
		return
	}
	ans, err := s.gw.Door(ctx, s.gwCaller(ctx, se), gwadmin.VerbClose, wire.DoorBody{Domain: name})
	var after map[string]any
	if err == nil {
		after = map[string]any{"accesses_removed": len(ans.Revoked)}
	}
	act.End(err, after)
	if err != nil {
		st, pb := gwProblemOf(lg, se, err)
		s.renderMCP(w, r, se, st, pb)
		return
	}
	msg := lg.Tf("MCP is closed for %s.", name)
	if n := len(ans.Revoked); n > 0 {
		if onlyAppPasswords(ans.Revoked) {
			msg += " " + lg.Nf(n, "%d access removed; its application password stays in the account, which the user removes in their webmail.", "%d accesses removed; their application passwords stay in the accounts, which the users remove in their webmail.")
		} else {
			msg += " " + lg.Nf(n, "%d access removed; its credential stays in the account, which the user removes in their webmail.", "%d accesses removed; their credentials stay in the accounts, which the users remove in their webmail.")
		}
	}
	msg += " " + lg.T("Opening the domain again gives no access back: each user turns MCP on again and creates theirs again.")
	if n := ans.Remaining; n > 0 {
		// The domain is closed; what the console could not read of the accounts renamed into it is told by its number, never a list.
		msg += " " + lg.Nf(n, "%d account that may have been renamed into this domain was not read: it may keep its access. Close the domain again, or ask a global administrator to, to take it.",
			"%d accounts that may have been renamed into this domain were not read: they may keep their accesses. Close the domain again, or ask a global administrator to, to take them.")
	}
	s.done(w, r, se, msg, s.prefix+"/mcp")
}

// --- The page of an account ---

type mcpGrantRow struct {
	wire.WireGrant
	Scopes string
}

type mcpAccountView struct {
	Account    *admin.Account
	Domain     string
	DoorRead   bool
	DomainOpen bool
	Policy     mcpDomainRow
	PolicyText string // its policy, in words
	Closed     bool   // closed one by one, whatever its domain
	Active     bool   // its user has turned MCP on
	Grants     []mcpGrantRow
	ReadError  *problem
	Lacks      []string // what the account needs to give an access and has not: the second factor, the application passwords
}

// mcpLacks says what an account lacks to give an MCP access, for a gateway that makes its accesses with an application password
// (kind): it is created in the webmail with the user's code, and the gateway logs in with an application password. The page says it;
// it does not correct it. Under an MCP secret, or when the gateway's kind is not known, there is nothing to say.
func mcpLacks(lg *i18n.Lang, av accountView, kind string) []string {
	if kind != wire.CredentialAppPassword {
		return nil // a gateway that makes its accesses with an MCP secret asks neither, and an unknown one is not accused
	}
	var out []string
	if p, ok := tfSetting(av.Auth, "offered"); ok && p.Off() {
		out = append(out, lg.T("Two-factor authentication is not offered to this account: its user cannot set it up, so cannot create an MCP access."))
	} else if !strings.EqualFold(av.Account.Attrs.Get("zimbraTwoFactorAuthEnabled"), "TRUE") {
		out = append(out, lg.T("The user has not turned two-factor authentication on: they cannot create an MCP access until they do."))
	}
	if p, ok := tfSetting(av.Auth, "app-passwords"); ok && p.Off() {
		out = append(out, lg.T("Application passwords are closed for this account: the gateway cannot log in to it, no MCP access can serve."))
	}
	return out
}

func (s *Server) mcpAccountPage(w http.ResponseWriter, r *http.Request, se *session) {
	s.renderMCPAccount(w, r, se, r.PathValue("account"), http.StatusOK, nil)
}

func (s *Server) renderMCPAccount(w http.ResponseWriter, r *http.Request, se *session, name string, status int, pb *problem) {
	if !s.mcpGuard(w, r, se) {
		return
	}
	ctx, lg := r.Context(), lang(r)
	a, err := s.dir.Account(ctx, name)
	if err != nil {
		if !errors.Is(err, admin.ErrSession) {
			s.refusedReading(r, se, "account.mcp.read", &Target{Type: "account", Name: name}, err)
		}
		s.notFound(w, r, se, sectionDomains, asAbsent(err))
		return
	}
	v := mcpAccountView{Account: a, Domain: domainPart(a.Name)}
	t := &Target{Type: "account", ID: a.ID, Name: a.Name}
	lctx, stopList := context.WithTimeout(ctx, mcpListTime)
	l, err := s.gw.List(lctx, s.gwCaller(lctx, se))
	stopList()
	if err != nil {
		st, p := gwProblemOf(lg, se, err)
		v.ReadError = p
		if status == http.StatusOK {
			status = st
		}
		s.refusedReading(r, se, "account.mcp.read", t, err)
	} else {
		v.DoorRead = l.Door != nil
		v.Lacks = mcpLacks(lg, s.accountView(r, se, a), l.Credential)
		if row := mcpCounts(l, time.Now(), false)[v.Domain]; row != nil {
			v.DomainOpen, v.Policy, v.PolicyText = true, *row, policyWords(lg, row.Shares, row.MaxDays)
		}
		if l.Door != nil {
			v.Closed = slices.Contains(l.Door.Closed, a.Name) || slices.ContainsFunc(l.Door.Closure, func(x wire.WireAccount) bool { return x.ID == a.ID })
			v.Active = slices.ContainsFunc(l.Door.Active, func(x wire.WireAccount) bool { return x.ID == a.ID })
		}
		for _, g := range l.Grants {
			if g.Account == a.ID {
				v.Grants = append(v.Grants, mcpGrantRow{WireGrant: g, Scopes: strings.Join(g.Scopes, ", ")})
			}
		}
		slices.SortFunc(v.Grants, func(x, y mcpGrantRow) int { return strings.Compare(x.Name, y.Name) })
		s.readRecordDetail(r, se, "account.mcp.read", t, fmt.Sprintf("%d access(es)", len(v.Grants)))
	}
	s.render(w, r, se, status, "mcp-account", page{Section: sectionDomains, Title: lg.Tf("MCP of %s", a.Name), Problem: pb, Data: v})
}

// mcpAccountGesture is what closing, reopening and revoking have in common: the account read, the intention written, the gesture,
// the result. do makes the gesture and says what it did for the log and for the administrator.
func (s *Server) mcpAccountGesture(w http.ResponseWriter, r *http.Request, se *session, action string, before map[string]any,
	do func(ctx context.Context, lg *i18n.Lang, a *admin.Account) (after map[string]any, message string, err error)) {
	if !s.mcpGuard(w, r, se) {
		return
	}
	ctx, lg := r.Context(), lang(r)
	a, err := s.dir.Account(ctx, r.PathValue("account"))
	if err != nil {
		s.notFound(w, r, se, sectionDomains, asAbsent(err))
		return
	}
	act, err := s.audit.Begin(Event{ID: admin.RequestID(ctx), Admin: &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated}, Session: sessionHash(se.id),
		IP: se.ip, Agent: agent(r), Action: action, Detail: "fluid-ng-gateway", Target: &Target{Type: "account", ID: a.ID, Name: a.Name}, Before: before})
	if err != nil {
		s.auditDown(w, r, se, sectionDomains, err)
		return
	}
	after, message, err := do(ctx, lg, a)
	if err != nil {
		after = nil
	}
	act.End(err, after)
	if err != nil {
		st, pb := gwProblemOf(lg, se, err)
		s.renderMCPAccount(w, r, se, a.Name, st, pb)
		return
	}
	s.done(w, r, se, message, s.prefix+"/comptes/"+url.PathEscape(a.Name)+"/mcp")
}

// mcpCloseAccount closes an account to the MCP, whatever its domain: its grants are removed at once and it is deactivated.
func (s *Server) mcpCloseAccount(w http.ResponseWriter, r *http.Request, se *session) {
	s.mcpAccountGesture(w, r, se, "mcp.account.close", nil, func(ctx context.Context, lg *i18n.Lang, a *admin.Account) (map[string]any, string, error) {
		ans, err := s.gw.Door(ctx, s.gwCaller(ctx, se), gwadmin.VerbClose, wire.DoorBody{Account: a.Name})
		if err != nil {
			return nil, "", err
		}
		msg := lg.Tf("MCP is closed for %s.", a.Name)
		if n := len(ans.Revoked); n > 0 {
			msg += " " + lg.Nf(n, "%d access removed.", "%d accesses removed.") + " " + staysInTheAccount(lg, ans.Revoked)
		}
		return map[string]any{"accesses_removed": len(ans.Revoked)}, msg, nil
	})
}

// mcpReopenAccount lifts the closure of an account. It does not turn MCP on: the user does, in the webmail.
func (s *Server) mcpReopenAccount(w http.ResponseWriter, r *http.Request, se *session) {
	s.mcpAccountGesture(w, r, se, "mcp.account.reopen", nil, func(ctx context.Context, lg *i18n.Lang, a *admin.Account) (map[string]any, string, error) {
		if _, err := s.gw.Door(ctx, s.gwCaller(ctx, se), gwadmin.VerbOpen, wire.DoorBody{Account: a.Name}); err != nil {
			return nil, "", err
		}
		return map[string]any{"closure": "lifted"}, lg.Tf("The closure of %s is lifted. MCP does not turn on for all that: the user turns it on in their webmail, "+
			"if the domain is open.", a.Name), nil
	})
}

// mcpRevoke removes one grant of the account (id), or all of its grants (no id); a count the page announced must still be true.
func (s *Server) mcpRevoke(w http.ResponseWriter, r *http.Request, se *session) {
	id, expected := r.PostFormValue("access"), r.PostFormValue("expected")
	s.mcpAccountGesture(w, r, se, "mcp.access.revoke", map[string]any{"access": id}, func(ctx context.Context, lg *i18n.Lang, a *admin.Account) (map[string]any, string, error) {
		body := wire.RevokeBody{ID: id}
		l, err := s.gw.List(ctx, s.gwCaller(ctx, se))
		if err != nil {
			return nil, "", err
		}
		if id != "" {
			// An access of another account is not removed from this page: the page's account is the one the gesture is audited on.
			if !slices.ContainsFunc(l.Grants, func(g wire.WireGrant) bool { return g.ID == id && g.Account == a.ID }) {
				return nil, "", &gwadmin.Error{Status: http.StatusNotFound, Code: gwadmin.CodeNoGrant}
			}
		} else {
			n := 0
			for _, g := range l.Grants {
				if g.Account == a.ID {
					n++
				}
			}
			if expected != strconv.Itoa(n) {
				return nil, "", &gwadmin.Error{Status: http.StatusConflict, Code: codeCountChanged}
			}
			body = wire.RevokeBody{Account: a.Name}
		}
		ans, err := s.gw.Revoke(ctx, s.gwCaller(ctx, se), body)
		if err != nil {
			return nil, "", err
		}
		msg := lg.Nf(len(ans.Revoked), "%d access removed from the account.", "%d accesses removed from the account.")
		return map[string]any{"accesses_removed": len(ans.Revoked)}, msg + " " + staysInTheAccount(lg, ans.Revoked), nil
	})
}

// mcpKind is the kind of credential the gateway gives its new accesses (wire.CredentialMCP or wire.CredentialAppPassword), or "" when
// it is not known: the gateway is not there, the administrator is not a global one, or it did not answer in time.
func (s *Server) mcpKind(r *http.Request, se *session) string {
	if !mcpAdmin(se) || !s.gwThere() {
		return ""
	}
	ctx, stop := context.WithTimeout(r.Context(), mcpCountTime)
	defer stop()
	l, err := s.gw.List(ctx, s.gwCaller(ctx, se))
	if err != nil {
		return ""
	}
	return l.Credential
}
