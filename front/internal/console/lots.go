// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// Deletion lots (conception § 4.3). What the administrator chose is kept here, with each entry's
// id: the forms carry only the lot's id, so that none can slip in an entry the summary did not
// show. Once confirmed, a lot runs on the console, one entry after the other, with the
// administrator's token; a failure does not stop it, a closed browser neither. Each entry has its
// intention and its result in the journal, with the lot's id.

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

const (
	// lotKeep: a lot is forgotten this long after it ended, or after it was prepared and not run.
	lotKeep = time.Hour
	// maxLotAccounts bounds a lot made from a list: a page shows accountsPerPage.
	maxLotAccounts = 500
	// maxDomainEntries: beyond, the console does not empty a domain; zmprov does.
	maxDomainEntries = 10000
	// kindDomain is the last entry of a lot that deletes a domain.
	kindDomain = "domain"
)

// The states of an entry, as the page shows them.
const (
	stWaiting  = "attente"
	stDone     = "fait"
	stRefused  = "refuse"
	stError    = "erreur"
	stNotTried = "non-tente"
	stGone     = "absent" // not found: gone in the meantime, which does not hold the domain back
)

// lot is a deletion prepared, running, or done.
type lot struct {
	id      string
	session string // the session that prepared it: the only one that sees it
	who     Who
	ip      string
	agent   string

	Purge    bool   // a domain, and what it holds
	Domain   string // the domain to delete, or the one the list came from
	DomainID string
	Items    []lotItem
	Aside    []lotAside // set aside by the summary, with why: never sent
	Notes    []string   // what the summary says besides the lists
	With     int        // aliases that go with their target, in the domain

	prepared time.Time
	started  time.Time
	ended    time.Time
	stop     bool
	lang     *i18n.Lang // the language of the request that prepared the lot: the worker writes in it
	why      string     // why the lot stopped before its end
}

// lotItem is an entry the lot deletes.
type lotItem struct {
	Kind       string // admin.EntryAccount, EntryResource, EntryGroup, EntryAlias, or kindDomain
	ID         string
	Name       string
	Target     string // an alias's target, as the server names it; empty when it is gone
	TargetID   string
	TargetType string
	Aliases    []string
	Admin      string // "global", "délégué" or ""
	State      string
	Why        string
	Detail     string // the server's own words
}

type lotAside struct {
	Name string
	Why  string
}

func (s *Server) lotURL(id string) string { return s.prefix + "/lots/" + url.PathEscape(id) }

// keepLot stores a prepared lot and drops the old ones.
func (s *Server) keepLot(l *lot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for k, o := range s.lots {
		_, alive := s.sessions[o.session]
		running := !o.started.IsZero() && o.ended.IsZero()
		switch {
		case running:
		case !alive, !o.ended.IsZero() && now.Sub(o.ended) > lotKeep, o.started.IsZero() && now.Sub(o.prepared) > lotKeep:
			delete(s.lots, k)
		}
	}
	l.prepared = now
	s.lots[l.id] = l
}

// lotOf returns the session's own lot; nil for another's, or one forgotten.
func (s *Server) lotOf(se *session, id string) *lot {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.lots[id]; l != nil && l.session == se.id {
		return l
	}
	return nil
}

func (s *Server) newLot(r *http.Request, se *session) *lot {
	return &lot{lang: lang(r), id: randomID(), session: se.id, who: Who{ID: se.who.ID, Name: se.who.Name}, ip: se.ip, agent: agent(r)}
}

// The administrator qualities of an entry of a batch: values of the lot in memory, said by the page through
// qualiteAdmin.
const (
	qualityGlobal    = "global"
	qualityDelegated = "delegated"
)

func adminQuality(a admin.Attrs) string {
	switch {
	case a.Bool("zimbraIsAdminAccount"):
		return qualityGlobal
	case a.Bool("zimbraIsDelegatedAdminAccount"):
		return qualityDelegated
	}
	return ""
}

// --- Preparing ---

// prepareAccounts makes a lot of the accounts ticked in a list, or of the one of an account page.
// Each account is read again; one's own, a system account, one not found are set aside.
func (s *Server) prepareAccounts(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	var names []string
	for _, n := range r.PostForm["compte"] {
		if n = strings.ToLower(strings.TrimSpace(n)); n != "" && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	back := s.prefix + "/domaines"
	if d := strings.TrimSpace(r.PostFormValue("domaine")); d != "" {
		back += "/" + url.PathEscape(d)
	}
	switch {
	case len(names) == 0:
		s.done(w, r, se, "No account chosen: tick those to delete.", back)
		return
	case len(names) > maxLotAccounts:
		s.render(w, r, se, http.StatusBadRequest, "erreur", page{Section: "domaines", Title: "Too many accounts",
			Problem: &problem{lang(r).Tf("A lot holds at most %d accounts.", maxLotAccounts), ""}})
		return
	}
	l := s.newLot(r, se)
	lg := l.lang
	l.Domain = r.PostFormValue("domaine")
	for _, n := range names {
		a, err := s.dir.Account(ctx, n)
		var refused *admin.Refused
		switch {
		case errors.Is(err, admin.ErrSession):
			s.expired(w, r, se)
			return
		case errors.Is(err, admin.ErrNotFound):
			l.Aside = append(l.Aside, lotAside{n, lg.T("not found: already deleted or renamed?")})
			continue
		case errors.As(err, &refused):
			l.Aside = append(l.Aside, lotAside{n, lg.T("the server does not show it to you: you have no right on this account")})
			continue
		case err != nil:
			s.notFound(w, r, se, "domaines", err)
			return
		case a.ID == se.who.ID:
			l.Aside = append(l.Aside, lotAside{a.Name, lg.T("your own account: another administrator will do it")})
			continue
		case a.Attrs.Bool("zimbraIsSystemAccount"):
			l.Aside = append(l.Aside, lotAside{a.Name, lg.T("technical account: a service depends on it; zmprov deletes it, knowingly")})
			continue
		}
		l.Items = append(l.Items, lotItem{Kind: admin.EntryAccount, ID: a.ID, Name: a.Name, Aliases: a.Aliases(),
			Admin: adminQuality(a.Attrs), State: stWaiting})
	}
	s.keepLot(l)
	http.Redirect(w, r, s.lotURL(l.id), http.StatusSeeOther)
}

// prepareDomain makes a lot of a domain and all it holds: aliases aiming elsewhere, groups,
// resources, accounts, then the domain.
func (s *Server) prepareDomain(w http.ResponseWriter, r *http.Request, se *session) {
	ctx := r.Context()
	d, err := s.domainFor(ctx, se, r.PathValue("domaine"))
	if err != nil {
		s.notFound(w, r, se, "domaines", err)
		return
	}
	again := func(status int, pb *problem) {
		v, _ := s.domainView(r, se, d)
		s.render(w, r, se, status, "domaine", page{Section: "domaines", Title: d.Name, Problem: pb, Data: v})
	}
	entries, err := s.dir.DomainEntries(ctx, d.Name, maxDomainEntries)
	if errors.Is(err, admin.ErrTooMany) {
		again(http.StatusConflict, &problem{lang(r).Tf("The domain holds more than %d entries: the console does not empty it. zmprov does.", maxDomainEntries), ""})
		return
	}
	if err != nil {
		if status, pb, ok := s.fail(w, r, se, err); ok {
			again(status, pb)
		}
		return
	}
	l := s.newLot(r, se)
	l.Purge, l.Domain, l.DomainID = true, d.Name, d.ID
	gal := d.Attrs.All("zimbraGalAccountId")
	var blocks []string
	var aliases, groups, resources, accounts []lotItem
	for _, e := range entries {
		switch e.Kind {
		case admin.EntryAccount:
			switch {
			case e.ID == se.who.ID:
				blocks = append(blocks, lang(r).Tf("your own account, %s", e.Name))
			case e.Attrs.Bool("zimbraIsSystemAccount") && !slices.Contains(gal, e.ID):
				blocks = append(blocks, lang(r).Tf("a system account that serves the whole server, %s", e.Name))
			default:
				accounts = append(accounts, lotItem{Kind: e.Kind, ID: e.ID, Name: e.Name, Aliases: e.Attrs.All("zimbraMailAlias"),
					Admin: adminQuality(e.Attrs)})
			}
		case admin.EntryResource:
			resources = append(resources, lotItem{Kind: e.Kind, ID: e.ID, Name: e.Name})
		case admin.EntryGroup:
			groups = append(groups, lotItem{Kind: e.Kind, ID: e.ID, Name: e.Name})
		case admin.EntryAlias:
			if e.TargetName != "" && strings.EqualFold(domainPart(e.TargetName), d.Name) {
				l.With++ // it goes with its target
				continue
			}
			aliases = append(aliases, lotItem{Kind: e.Kind, ID: e.ID, Name: e.Name, Target: e.TargetName, TargetID: e.TargetID,
				TargetType: e.TargetType})
		}
	}
	if len(blocks) > 0 {
		again(http.StatusConflict, &problem{lang(r).Tf("The console does not delete this domain: it holds %s. Nothing was done.", strings.Join(blocks, ", ")), ""})
		return
	}
	for _, group := range [][]lotItem{aliases, groups, resources, accounts} {
		for _, it := range group {
			it.State = stWaiting
			l.Items = append(l.Items, it)
		}
	}
	l.Items = append(l.Items, lotItem{Kind: kindDomain, ID: d.ID, Name: d.Name, State: stWaiting})
	cfg, err := s.dir.GlobalConfig(ctx)
	if err == nil && strings.EqualFold(cfg.Attrs.Get("zimbraDefaultDomainName"), d.Name) {
		l.Notes = append(l.Notes, l.lang.T("This is the server's default domain: there will be none left."))
	}
	if all, err := s.dir.Domains(ctx); err == nil {
		var names []string
		for _, x := range all {
			if x.Attrs.Get("zimbraDomainAliasTargetId") == d.ID {
				names = append(names, x.Name)
			}
		}
		if len(names) > 0 {
			slices.Sort(names)
			l.Notes = append(l.Notes, l.lang.Tf("Its alias domains go with it if they are empty: %s.", strings.Join(names, ", ")))
		}
	}
	s.keepLot(l)
	http.Redirect(w, r, s.lotURL(l.id), http.StatusSeeOther)
}

// --- The page ---

type lotView struct {
	ID       string
	Purge    bool
	Domain   string
	Items    []lotItem
	Aside    []lotAside
	Notes    []string
	With     int
	Started  bool
	Running  bool
	Stopping bool
	Why      string
	Count    map[string]int // by kind, for the summary of a domain
	State    map[string]int // by state, once started
	Accounts int            // the accounts of the lot: what is retyped
	Window   int            // minutes left before the password and the code are asked again; 0: they will be
	Typed    string
	Polling  bool // the page reloads itself
}

func (s *Server) lotView(l *lot, se *session) lotView {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := lotView{ID: l.id, Purge: l.Purge, Domain: l.Domain, Items: slices.Clone(l.Items), Aside: l.Aside, Notes: l.Notes,
		With: l.With, Started: !l.started.IsZero(), Why: l.why, Count: map[string]int{}, State: map[string]int{}}
	v.Running = v.Started && l.ended.IsZero()
	v.Stopping = v.Running && l.stop
	for _, it := range l.Items {
		v.Count[it.Kind]++
		v.State[it.State]++
	}
	v.Accounts = v.Count[admin.EntryAccount]
	if left := destroyWindow - s.now().Sub(se.reauth); !se.reauth.IsZero() && left > 0 {
		v.Window = int(left.Minutes()) + 1
	}
	return v
}

func (s *Server) lotPage(w http.ResponseWriter, r *http.Request, se *session) {
	s.renderLot(w, r, se, r.PathValue("lot"), http.StatusOK, nil, "")
}

func (s *Server) renderLot(w http.ResponseWriter, r *http.Request, se *session, id string, status int, pb *problem,
	typed string) {
	l := s.lotOf(se, id)
	if l == nil {
		s.render(w, r, se, http.StatusNotFound, "erreur", page{Section: "domaines", Title: "Not found",
			Problem: &problem{"This lot no longer exists: the console forgets a lot an hour after its end, and at the end of the session.", ""}})
		return
	}
	v := s.lotView(l, se)
	v.Typed = typed
	if v.Running {
		v.Polling = true
		if r.Header.Get("HX-Request") != "true" {
			w.Header().Set("Refresh", "3")
		}
	}
	title := lang(r).T("Delete accounts")
	if v.Purge {
		title = lang(r).Tf("Delete the domain %s", v.Domain)
	}
	s.render(w, r, se, status, "lot", page{Section: "domaines", Title: title, Problem: pb, Data: v})
}

// --- Running ---

// launchLot checks what was retyped, asks the password and the code when their window is closed,
// then starts the lot.
func (s *Server) launchLot(w http.ResponseWriter, r *http.Request, se *session) {
	id := r.PathValue("lot")
	l := s.lotOf(se, id)
	if l == nil {
		s.renderLot(w, r, se, id, http.StatusNotFound, nil, "")
		return
	}
	v := s.lotView(l, se)
	if v.Started {
		http.Redirect(w, r, s.lotURL(id), http.StatusSeeOther)
		return
	}
	var summary string
	var fields []string
	if l.Purge {
		typed := strings.TrimSpace(r.PostFormValue("nom"))
		if !strings.EqualFold(typed, l.Domain) {
			s.renderLot(w, r, se, id, http.StatusBadRequest, &problem{lang(r).Tf("The name typed again is not the domain's, %s: nothing was deleted.", l.Domain), ""}, typed)
			return
		}
		summary = lang(r).Tf("Delete the domain %s and what it holds: %d accounts and their mailboxes, %d other entries.", l.Domain, v.Accounts, len(v.Items)-v.Accounts-1)
		fields = []string{"nom"}
	} else {
		typed := strings.TrimSpace(r.PostFormValue("nombre"))
		if v.Accounts == 0 {
			http.Redirect(w, r, s.lotURL(id), http.StatusSeeOther)
			return
		}
		if typed != strconv.Itoa(v.Accounts) {
			s.renderLot(w, r, se, id, http.StatusBadRequest, &problem{lang(r).Tf("The number typed again is not that of the accounts of the lot, %d: nothing was deleted.", v.Accounts), ""}, typed)
			return
		}
		summary = lang(r).Tf("Delete %d accounts and their mailboxes, with no way back.", v.Accounts)
		fields = []string{"nombre"}
	}
	busy := &problem{"Another of your lots is still running: wait for its end.", ""}
	// Said before the password is asked for nothing; checked again below, where the lot is marked.
	s.mu.Lock()
	running := s.runningLot(se)
	s.mu.Unlock()
	if running {
		s.renderLot(w, r, se, id, http.StatusConflict, busy, "")
		return
	}
	if !s.reauthenticated(w, r, se, confirmable{Section: "domaines", Back: s.lotURL(id), Fields: fields}, summary) {
		return
	}
	// One lot at a time: the check and the mark under the same lock, or two tabs whose window is open would
	// both pass the check above, then both start.
	s.mu.Lock()
	if !l.started.IsZero() {
		s.mu.Unlock()
		http.Redirect(w, r, s.lotURL(id), http.StatusSeeOther)
		return
	}
	if s.runningLot(se) {
		s.mu.Unlock()
		s.renderLot(w, r, se, id, http.StatusConflict, busy, "")
		return
	}
	l.started = s.now()
	s.mu.Unlock()
	// The lot outlives the request: the browser may close, the token stays in the context.
	ctx := context.WithoutCancel(r.Context())
	s.lotsRunning.Add(1)
	go func() {
		defer s.lotsRunning.Done()
		s.runLot(ctx, l)
	}()
	http.Redirect(w, r, s.lotURL(id), http.StatusSeeOther)
}

// runningLot: a lot of this session has started and not ended. The caller holds s.mu.
func (s *Server) runningLot(se *session) bool {
	for _, l := range s.lots {
		if l.session == se.id && !l.started.IsZero() && l.ended.IsZero() {
			return true
		}
	}
	return false
}

// runLot deletes the entries one after the other. The domain is asked only when all the rest went.
func (s *Server) runLot(ctx context.Context, l *lot) {
	left := 0
	for i := range l.Items {
		s.mu.Lock()
		stop, why, it := l.stop, l.why, l.Items[i]
		s.mu.Unlock()
		if stop {
			s.setItem(l, i, stNotTried, why, "")
			continue
		}
		if it.Kind == kindDomain && left > 0 {
			why := l.lang.Tf("%d entries were not deleted: the server would refuse the domain.", left)
			if left == 1 {
				why = l.lang.T("One entry was not deleted: the server would refuse the domain.")
			}
			s.setItem(l, i, stNotTried, why, "")
			continue
		}
		state, msg, detail, end := s.runItem(ctx, l, it)
		s.setItem(l, i, state, msg, detail)
		if state != stDone && state != stGone {
			left++
		}
		if end != "" {
			s.mu.Lock()
			l.stop, l.why = true, end
			s.mu.Unlock()
		}
	}
	s.mu.Lock()
	l.ended = s.now()
	s.mu.Unlock()
}

func (s *Server) setItem(l *lot, i int, state, why, detail string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l.Items[i].State, l.Items[i].Why, l.Items[i].Detail = state, why, detail
}

// runItem deletes one entry, its intention and its result in the journal. end is set when the lot
// cannot go on: the journal cannot be written, or the session is gone.
func (s *Server) runItem(ctx context.Context, l *lot, it lotItem) (state, why, detail, end string) {
	var action, soap string
	t := &Target{ID: it.ID, Name: it.Name}
	before := admin.Attrs{}
	var op func() error
	switch it.Kind {
	case admin.EntryAccount:
		action, soap, t.Type = "account.delete", "DeleteAccount", "account"
		if len(it.Aliases) > 0 {
			before["zimbraMailAlias"] = it.Aliases
		}
		if it.Admin != "" {
			before.Set("administrateur", it.Admin)
		}
		op = func() error { return s.dir.DeleteAccount(ctx, it.ID) }
	case admin.EntryResource:
		action, soap, t.Type = "resource.delete", "DeleteCalendarResource", "calresource"
		op = func() error { return s.dir.DeleteResource(ctx, it.ID) }
	case admin.EntryGroup:
		action, soap, t.Type = "list.delete", "DeleteDistributionList", "dl"
		op = func() error { return s.dir.DeleteGroup(ctx, it.ID) }
	case admin.EntryAlias:
		action, t.Type = "alias.remove", "alias"
		if it.Target != "" {
			before.Set("cible", it.Target)
		}
		if it.TargetType == "dl" || it.TargetType == "group" {
			soap = "RemoveDistributionListAlias"
			op = func() error { return s.dir.RemoveGroupAlias(ctx, it.TargetID, it.Name) }
		} else {
			soap = "RemoveAccountAlias"
			op = func() error { return s.dir.RemoveAlias(ctx, it.TargetID, it.Name) }
		}
	case kindDomain:
		action, soap, t.Type = "domain.delete", "DeleteDomain", "domain"
		op = func() error { return s.dir.DeleteDomain(ctx, it.ID) }
	}
	act, err := s.audit.Begin(Event{ID: randomID(), Admin: &l.who, Session: sessionHash(l.session), IP: l.ip,
		Agent: l.agent, Lot: l.id, Action: action, SOAP: []string{soap}, Target: t, Before: masked(before)})
	if err != nil {
		s.log.Error("audit journal unavailable, lot stopped", "lot", l.id, "err", err)
		msg := l.lang.T("The audit journal cannot be written: the console does not act without a trace. Tell the operator.")
		return stNotTried, msg, "", msg
	}
	err = op()
	act.End(err, nil)
	if err == nil {
		if it.Kind == admin.EntryAccount {
			s.endSessionsOf(it.ID, false)
		}
		return stDone, "", "", ""
	}
	var refused *admin.Refused
	var invalid *admin.Invalid
	switch {
	case errors.Is(err, admin.ErrSession):
		msg := l.lang.T("The session has ended: the lot stops.")
		return stError, msg, "", msg
	case errors.As(err, &refused):
		return stRefused, l.lang.T("The server refused: you do not have the right to do this."), refused.Reason, ""
	case errors.As(err, &invalid):
		return stRefused, l.lang.T(invalidMessage(invalid.Code)), invalid.Reason, ""
	case errors.Is(err, admin.ErrNotFound):
		return stGone, l.lang.T("Not found: deleted in the meantime?"), "", ""
	}
	s.log.Error("zimbra", "lot", l.id, "err", err)
	return stError, l.lang.T("The Zimbra server did not answer as expected."), "", ""
}

// stopLot stops a running lot between two entries.
func (s *Server) stopLot(w http.ResponseWriter, r *http.Request, se *session) {
	id := r.PathValue("lot")
	l := s.lotOf(se, id)
	if l == nil {
		s.renderLot(w, r, se, id, http.StatusNotFound, nil, "")
		return
	}
	s.mu.Lock()
	running := !l.started.IsZero() && l.ended.IsZero() && !l.stop
	if running {
		l.stop, l.why = true, l.lang.Tf("Lot stopped by %s.", se.who.Name)
	}
	s.mu.Unlock()
	if running {
		if err := s.audit.Record(Event{ID: admin.RequestID(r.Context()), Admin: &Who{ID: se.who.ID, Name: se.who.Name, Delegated: se.who.Delegated},
			Session: sessionHash(se.id), IP: se.ip, Agent: agent(r), Lot: id, Action: "batch.stop", Result: "ok"}); err != nil {
			s.log.Error("audit journal", "err", err)
		}
	}
	http.Redirect(w, r, s.lotURL(id), http.StatusSeeOther)
}
