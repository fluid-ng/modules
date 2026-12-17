// SPDX-License-Identifier: AGPL-3.0-or-later

// Package door is the gateway's door. At every request it judges the bearer token against the
// grant store, then gives the MCP server a session that lives for that request only. No grant is
// kept from one request to the next: a revocation, an end date or a closed door refuses the very
// next request.
//
// What the door keeps is the Zimbra token of each grant, five minutes at most (framing 1.3). A
// request that finds none unseals the grant's application password with the token the client
// presented, logs in on the authentication port with it, and the password is cleared at once.
// The five minutes bound how long a revocation made in Zimbra (the application password removed,
// the second factor turned off) takes to bite. A Zimbra token the door forgets is ended in Zimbra
// (EndSession): when its five minutes are over, when a request finds its grant refused, when
// mailboxd refused it during a call, and when the gateway stops. An EndSession that fails is
// logged, without content, and the token is forgotten all the same; the client never hears of it.
//
// When the authentication port refuses the application password, the grant is marked dead and
// refused from then on: the user renews it, and the door never presents that password again. So
// it is when the account's password changed since the grant was made: each login compares the
// date of the last change, as the account gives it, with the one sealed in the grant; the door then
// removes the grant's application password from the account, with the session it just opened (see
// retire). A Zimbra token that mailboxd ends during a call is forgotten, and the call is played
// again once, with a new login.
//
// A call to a tool the grant does not have is refused before any login. A call refused for its
// arguments may log in; it reads no mail.
//
// The door holds the caps of framing 1.6 that need no mailbox: calls per minute and bytes per day
// for each grant, and the calls under way towards mailboxd, per account and in all. They are
// counted in memory: a restart starts the day's bytes again from zero. Every call has a deadline,
// and the reading of a mail body for the model has its own.
//
// Every call leaves a line in the audit log (framing 1.7), refused calls included, and a result
// whose line cannot be written is withheld: nothing leaves without its line. The door writes the
// alerts there too: a grant used from a new address, a series of token refusals from one address,
// a grant at its bytes of the day, a grant of an earlier activation presented with its secret, and
// what the tools find wrong (a result outside the perimeter). Token refusals themselves go to the
// process log only: a flood of bad tokens would fill the audit log's disk; their series is in it.
// A grant of an earlier activation is told once per grant within a window: only the holder of a
// grant's secret reaches that refusal.
//
// Nothing the door logs or returns carries a token, a password or mail content.
package door

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/mcp"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/slots"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

const (
	// TokenLife is how long a Zimbra token is used: never once it is this old.
	TokenLife = 5 * time.Minute
	// maxLogged bounds an error written to the log.
	maxLogged = 300
)

// Variables for the tests only.
var (
	// sweepEvery is how often Run looks for tokens grown old while unused, to end them.
	sweepEvery = 30 * time.Second
	// endTime bounds one EndSession, and all of them when the door closes.
	endTime = 10 * time.Second
)

// Store is what the door asks of the grants: grant.Store.
type Store interface {
	Check(presented string, from netip.Addr) (*grant.Grant, grant.Token, error)
	Password(g *grant.Grant, tok grant.Token) ([]byte, error)
	Touch(id string, from netip.Addr) error
	MarkDead(id, why string) error
	Holds(id string) bool
}

// Mailbox is a mailbox a Zimbra token opened.
type Mailbox interface {
	core.Mailbox
	// Location is the account's time zone.
	Location() *time.Location
	// SessionLost says mailboxd refused the token during a call.
	SessionLost() bool
	// PasswordChanged is the date of the account's last password change, as the mailbox read it
	// when it opened: "" when it read none.
	PasswordChanged() string
}

// Core logs in with the grant's credential and opens the mailbox: soapcore, through Of. Its refusals
// are core's: ErrLoginRefused, ErrWrongAccount and ErrSession.
type Core interface {
	// Login clears password.
	Login(ctx context.Context, address string, password []byte) (string, error)
	// LoginSecret opens the account with the MCP secret of that name, and clears it.
	LoginSecret(ctx context.Context, address, name string, secret []byte) (string, error)
	Logout(ctx context.Context, token string) error
	Open(ctx context.Context, token, accountID string) (Mailbox, error)
	// Retire removes one of the account's application passwords by its name, with a token of the
	// account, then reads the list again (soapcore.Core.Retire).
	Retire(ctx context.Context, token, name string) (core.Retirement, error)
}

// Opener is a core whose Open gives its own type of mailbox, as soapcore's does.
type Opener[M Mailbox] interface {
	Login(ctx context.Context, address string, password []byte) (string, error)
	LoginSecret(ctx context.Context, address, name string, secret []byte) (string, error)
	Logout(ctx context.Context, token string) error
	Open(ctx context.Context, token, accountID string) (M, error)
	Retire(ctx context.Context, token, name string) (core.Retirement, error)
}

// Of is such a core as the door's Core: Of[*soapcore.Mailbox](c) for soapcore's.
func Of[M Mailbox](c Opener[M]) Core { return of[M]{c} }

type of[M Mailbox] struct{ c Opener[M] }

func (o of[M]) Login(ctx context.Context, address string, password []byte) (string, error) {
	return o.c.Login(ctx, address, password)
}

func (o of[M]) LoginSecret(ctx context.Context, address, name string, secret []byte) (string, error) {
	return o.c.LoginSecret(ctx, address, name, secret)
}

func (o of[M]) Logout(ctx context.Context, token string) error { return o.c.Logout(ctx, token) }

// Open gives no mailbox with an error: a nil M would be a Mailbox that is not nil.
func (o of[M]) Open(ctx context.Context, token, accountID string) (Mailbox, error) {
	m, err := o.c.Open(ctx, token, accountID)
	if err != nil {
		return nil, err
	}
	return m, nil
}

func (o of[M]) Retire(ctx context.Context, token, name string) (core.Retirement, error) {
	return o.c.Retire(ctx, token, name)
}

// Config is what a door needs.
type Config struct {
	Store   Store
	Core    Core
	IDs     *opaque.Sealer
	Extract tools.Extractor
	// Audit receives one line per call, and the alerts.
	Audit *audit.Log
	// Log receives what goes wrong, and the refusals, never a secret or content. Nil: nothing.
	Log *slog.Logger
	// Now is the clock; nil: time.Now.
	Now func() time.Time
	// OnCore says Core is the Go core's (gocore): the door opens the grants of that core alone,
	// grant.CredentialCore, and never those of Zimbra. False: Zimbra's, and never the Go core's.
	OnCore bool
	// Slots are the places towards the core the door shares with the modules' socket, on top of its
	// own bounds. Nil: its own alone.
	Slots *slots.Slots
}

// Door judges tokens and opens mailboxes. It is an mcp.Authenticator.
type Door struct {
	store   Store
	core    Core
	onCore  bool
	slots   *slots.Slots
	ids     *opaque.Sealer
	extract tools.Extractor
	audit   *audit.Log
	log     *slog.Logger
	now     func() time.Time

	mu      sync.Mutex
	tokens  map[string]*entry // by grant identifier
	pending []*entry          // forgotten and no longer in use: to end in Zimbra
	closed  bool
	// logins counts the logins under way, by grant identifier; forgotten says a grant was forgotten
	// while one of them ran: the token it brings is not kept (login). Both leave with the last
	// login of the grant.
	logins    map[string]int
	forgotten map[string]bool
	wake      chan struct{}
	meters    map[string]*meter    // by grant identifier: the caps of each grant
	busy      map[string]int       // by account: the calls under way towards mailboxd
	inUse     int                  // the calls under way towards mailboxd, in all
	fails     map[string]*failures // by source: the token refusals of its window
	moves     map[string]*moves    // by grant identifier: its changes of address since its alert
	earliers  map[string]*moves    // by grant identifier: its refusals as of an earlier activation since its alert
	spread    failures             // the refusals of the sources past failTracked
}

var _ mcp.Authenticator = (*Door)(nil)

// entry is one grant's Zimbra token, and the mailbox it opened.
type entry struct {
	grant   string
	token   string
	mailbox Mailbox
	born    time.Time
	users   int  // calls using it now
	gone    bool // forgotten: ended once no call uses it
}

// New builds a door. Run ends the tokens that grow old unused; Close ends them all.
func New(cfg Config) (*Door, error) {
	if cfg.Store == nil || cfg.Core == nil || cfg.IDs == nil || cfg.Extract == nil || cfg.Audit == nil {
		return nil, errors.New("door: a store, a core, a sealer, an extractor and an audit log are required")
	}
	d := &Door{store: cfg.Store, core: cfg.Core, onCore: cfg.OnCore, ids: cfg.IDs, extract: cfg.Extract, audit: cfg.Audit,
		log: cfg.Log, now: cfg.Now, tokens: map[string]*entry{}, wake: make(chan struct{}, 1), meters: map[string]*meter{},
		busy: map[string]int{}, fails: map[string]*failures{}, logins: map[string]int{}, forgotten: map[string]bool{}, moves: map[string]*moves{},
		earliers: map[string]*moves{}, slots: cfg.Slots}
	if d.log == nil {
		d.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if d.now == nil {
		d.now = time.Now
	}
	return d, nil
}

// Authenticate judges a token, as grant.Check does, at every request. A refusal is returned as
// it is, and the server answers it with its one 401; a store that cannot be read is
// mcp.ErrUnavailable. A refusal that says the grant itself can no longer serve (gone, dead, past
// its end or its domain's ceiling, behind a closed door, edited, of an earlier activation, reaching
// shares its domain withdrew) forgets its Zimbra token: only the holder of the right
// secret reaches those, so nobody else can make the door forget a live grant's token.
func (d *Door) Authenticate(_ context.Context, bearer string, from netip.Addr) (mcp.Session, error) {
	g, tok, err := d.store.Check(bearer, from)
	var r *grant.Refusal
	switch {
	case errors.As(err, &r):
		d.log.Info("mcp: token refused", "reason", string(r.Reason), "grant", r.ID, "from", addrText(from))
		switch r.Reason {
		case grant.ReasonUnknown, grant.ReasonTampered, grant.ReasonDead, grant.ReasonExpired, grant.ReasonDoor,
			grant.ReasonBeforeActivation, grant.ReasonCeiling, grant.ReasonDomainPolicy:
			d.forget(r.ID)
		}
		if r.Reason == grant.ReasonBeforeActivation {
			d.beforeActivation(r, from)
		}
		if code, src, tell := d.refused(from); tell {
			d.failuresTold(code, src)
		}
		return nil, err
	case errors.Is(err, grant.ErrCorrupt):
		d.log.Error("mcp: the store cannot be read", "error", logged(err))
		return nil, err
	case err != nil:
		d.log.Error("mcp: the grants cannot be read", "error", logged(err))
		return nil, fmt.Errorf("%w: %w", mcp.ErrUnavailable, err)
	}
	last := g.LastFrom // as the grant was before this use
	if err := d.store.Touch(g.ID, from); err != nil {
		d.log.Warn("mcp: last use not written", "grant", g.ID, "error", logged(err))
	}
	// Another source than the last use's: an IPv4 address, an IPv6 address by its /64. One alert
	// per grant within moveWindow; the changes in between are counted in the next.
	if ip := ipText(from); ip != "" && last != "" && sourceOf(last) != source(from) {
		if tell, untold := d.moved(g.ID); tell {
			detail := "previous address: " + last
			if untold > 0 {
				detail += fmt.Sprintf("; %d other address change(s) since the previous alert", untold)
			}
			d.alert(AlertNewAddress, ip, g, detail)
		}
	}

	return &session{door: d, grant: g, tok: tok, from: from}, nil
}

// Run ends, until ctx is done, the tokens that grow old unused, and those forgotten.
func (d *Door) Run(ctx context.Context) {
	t := time.NewTicker(sweepEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.sweep()
		case <-d.wake:
		}
		d.end(context.Background()) // each EndSession is bounded; a stop does not cut them
	}
}

// Close forgets every token and ends them in Zimbra. The door refuses to log in from then on. A
// call still running ends its own token when it returns. Run, if it still runs, may end some of
// them itself; stop it first for Close to return once they are all ended.
func (d *Door) Close() {
	d.mu.Lock()
	d.closed = true
	for _, e := range d.tokens {
		d.forgetLocked(e)
	}
	d.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), endTime)
	defer cancel()
	d.end(ctx)
}

// sweep forgets the tokens too old to serve, and the meters and token refusals that no longer
// count.
func (d *Door) sweep() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, e := range d.tokens {
		if !d.fresh(e) {
			d.forgetLocked(e)
		}
	}
	now := d.now()
	d.pruneLocked(now)
	d.pruneFailsLocked(now)
	d.pruneMovesLocked(now)
}

// fresh says whether a token is young enough for one more call. A token mailboxd refused leaves
// the map when that call returns (release); another call that took it meanwhile sees the refusal
// itself, and plays again.
func (d *Door) fresh(e *entry) bool {
	age := d.now().Sub(e.born)
	return age >= 0 && age < TokenLife
}

// Forget forgets a grant's Zimbra token, if the door has one: it is ended in Zimbra as soon as no
// call uses it. A revocation by the grant's user asks it, so that the token does not outlive the
// grant in Zimbra.
func (d *Door) Forget(id string) { d.forget(id) }

// forget forgets a grant's token, if the door has one, and the token a login of the grant under way
// will bring.
func (d *Door) forget(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if e := d.tokens[id]; e != nil {
		d.forgetLocked(e)
	}
	if d.logins[id] > 0 {
		d.forgotten[id] = true
	}
}

// forgetLocked takes a token out of use. It is ended as soon as no call uses it. e is the grant's
// token in the map: an entry leaves the map only here, and is gone from then on.
func (d *Door) forgetLocked(e *entry) {
	delete(d.tokens, e.grant)
	e.gone = true
	if e.users == 0 {
		d.pendLocked(e)
	}
}

func (d *Door) pendLocked(e *entry) {
	d.pending = append(d.pending, e)
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// end sends EndSession for every token forgotten and unused. A failure is logged and the token
// stays forgotten: the door never uses it again, and Zimbra drops it when it expires.
func (d *Door) end(ctx context.Context) {
	d.mu.Lock()
	ending := d.pending
	d.pending = nil
	d.mu.Unlock()
	for _, e := range ending {
		c, cancel := context.WithTimeout(ctx, endTime)
		err := d.core.Logout(c, e.token)
		cancel()
		if err != nil {
			d.log.Warn("mcp: Zimbra session not ended", "grant", e.grant, "error", logged(err))
		}
	}
}

// acquire gives a call the grant's Zimbra token, and logs in when there is none fresh.
func (d *Door) acquire(ctx context.Context, g *grant.Grant, tok grant.Token) (*entry, *tools.Problem) {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil, tools.NewProblem(tools.CodeUnavailable, "")
	}
	if e := d.tokens[g.ID]; e != nil {
		if d.fresh(e) {
			e.users++
			d.mu.Unlock()
			return e, nil
		}
		d.forgetLocked(e)
	}
	d.logins[g.ID]++
	d.mu.Unlock()
	e, p := d.login(ctx, g, tok)
	d.mu.Lock()
	if d.logins[g.ID]--; d.logins[g.ID] == 0 {
		delete(d.logins, g.ID)
		delete(d.forgotten, g.ID)
	}
	d.mu.Unlock()
	return e, p
}

// login unseals the application password, logs in with it, opens the mailbox, and checks the date
// of the account's last password change against the grant's. A client that
// goes away meanwhile does not cut them short: Zimbra may have made the token already, and a token
// the door never learnt of could not be ended. They run to their end, bounded by soapcore's own
// timeouts, and the token is kept for the next call or ended.
func (d *Door) login(ctx context.Context, g *grant.Grant, tok grant.Token) (*entry, *tools.Problem) {
	// The grant read again, now that this login is counted (acquire): a revocation between Check and
	// acquire found no login to mark (forget), and its file is gone already, RevokeOf taking it
	// before Forget. One after is marked, and its token is not kept. Nothing reaches Zimbra for a
	// grant revoked: the call is refused.
	if !d.store.Holds(g.ID) {
		return nil, tools.NewProblem(tools.CodeUnauthenticated, "")
	}
	// A grant of the other core is not this door's to open, nor to kill: its credential would
	// reach a core that does not know it. Nothing is unsealed, nothing changes, and it is said.
	if g.OnCore() != d.onCore {
		d.log.Error("mcp: alarm", "alarm", "other_core", "grant", g.ID)
		return nil, tools.NewProblem(tools.CodeUnavailable, "")
	}
	ctx = context.WithoutCancel(ctx)
	password, err := d.store.Password(g, tok)
	if err != nil {
		clear(password)
		d.log.Error("mcp: the credential does not unseal", "grant", g.ID)
		return nil, tools.NewProblem(tools.CodeUnauthenticated, "")
	}
	var token string
	if g.UsesSecret() || g.OnCore() {
		token, err = d.core.LoginSecret(ctx, g.Address, g.AppPasswordName(), password)
	} else {
		token, err = d.core.Login(ctx, g.Address, password)
	}
	clear(password)
	switch {
	case errors.Is(err, core.ErrLoginRefused):
		d.dead(g, grant.DeadRefused)
		return nil, tools.NewProblem(tools.CodeUnauthenticated, "")
	case err != nil:
		d.log.Warn("mcp: login failed", "grant", g.ID, "error", logged(err))
		return nil, tools.NewProblem(tools.CodeUnavailable, "")
	}
	mb, err := d.core.Open(ctx, token, g.Account)
	if err != nil {
		d.mu.Lock()
		d.pendLocked(&entry{grant: g.ID, token: token})
		d.mu.Unlock()
		if errors.Is(err, core.ErrWrongAccount) {
			d.log.Error("mcp: alarm", "alarm", "wrong_account", "grant", g.ID)
			d.dead(g, grant.DeadOtherAccount)
			return nil, tools.NewProblem(tools.CodeUnauthenticated, "")
		}
		if errors.Is(err, core.ErrSession) {
			// An account that cannot be used ends the grant, whatever step refuses it: here
			// mailboxd refuses the session at its first request, a refusal as at the
			// authentication port. A token refused later in its life is played again (call), and
			// a failure that is no refusal of the session stays unavailable.
			d.dead(g, grant.DeadInactive)
			return nil, tools.NewProblem(tools.CodeUnauthenticated, "")
		}
		d.log.Warn("mcp: mailbox not opened", "grant", g.ID, "error", logged(err))
		return nil, tools.NewProblem(tools.CodeUnavailable, "")
	}
	if !samePasswordDate(g, mb) {
		died := d.now()
		d.dead(g, grant.DeadPasswordChanged)
		d.retire(ctx, g, token, died) // before the session is ended: the retirement uses it
		d.mu.Lock()
		d.pendLocked(&entry{grant: g.ID, token: token})
		d.mu.Unlock()
		return nil, tools.NewProblem(tools.CodeUnauthenticated, "")
	}
	e := &entry{grant: g.ID, token: token, mailbox: mb, born: d.now(), users: 1}
	d.mu.Lock()
	if d.closed { // the door closed during the login: nothing ends this token but the call itself
		d.pendLocked(e)
		d.mu.Unlock()
		d.end(ctx)
		return nil, tools.NewProblem(tools.CodeUnavailable, "")
	}
	if d.forgotten[g.ID] {
		// The grant was forgotten during the login, a revocation: the call, authenticated before
		// it, is served, and the token is ended once it returns (release), never kept.
		e.gone = true
		d.mu.Unlock()
		return e, nil
	}
	if old := d.tokens[g.ID]; old != nil { // another call logged in meanwhile
		d.forgetLocked(old)
	}
	d.tokens[g.ID] = e
	d.mu.Unlock()
	return e, nil
}

// samePasswordDate says whether the account's password change date, as the mailbox read it, is the
// one sealed in the grant, byte for byte: another form of the same instant is another value, and a
// date the account no longer gives is no longer the same. None is a value as well: a grant that
// sealed none (the account gave none at its creation) lives while the account gives none, and dies
// once it gives one, the password set or changed since.
func samePasswordDate(g *grant.Grant, mb Mailbox) bool {
	return mb.PasswordChanged() == g.PasswordChanged
}

// release gives a token back after a call. A token mailboxd refused is forgotten. Once the door
// is closed, the call ends what it held itself.
func (d *Door) release(e *entry) {
	d.mu.Lock()
	e.users--
	switch {
	case e.mailbox.SessionLost() && !e.gone:
		d.forgetLocked(e)
	case e.gone && e.users == 0:
		d.pendLocked(e)
	}
	closed := d.closed
	d.mu.Unlock()
	if closed {
		d.end(context.Background())
	}
}

// dead marks a grant dead and forgets its token.
func (d *Door) dead(g *grant.Grant, why string) {
	d.forget(g.ID)
	if err := d.store.MarkDead(g.ID, why); err != nil {
		d.log.Error("mcp: grant not marked dead", "grant", g.ID, "error", logged(err))
	}
	d.log.Warn("mcp: grant dead", "grant", g.ID, "why", why)
}

// logged is an error as the log may keep it: the door's errors carry no secret and no content
// (soapcore writes its own, the store names files by identifier), and it is bounded besides.
func logged(err error) string {
	s := strings.ToValidUTF8(err.Error(), "?")
	if len(s) > maxLogged {
		s = strings.ToValidUTF8(s[:maxLogged], "") + "…"
	}
	return s
}

func addrText(a netip.Addr) string {
	if !a.IsValid() {
		return "-"
	}
	return a.String()
}

// ClientAddr is the client's address behind the front proxy: the last address of
// X-Forwarded-For, the one the proxy wrote. The gateway listens on a local socket that only the
// proxy reaches, and the proxy's route sets the header: whatever a client writes stands to the
// left and is never read. No header, or a last value that is not an address, gives the zero Addr,
// which a grant limited to a network refuses.
func ClientAddr(r *http.Request) netip.Addr {
	values := r.Header.Values("X-Forwarded-For")
	if len(values) == 0 {
		return netip.Addr{}
	}
	last := values[len(values)-1]
	if i := strings.LastIndexByte(last, ','); i >= 0 {
		last = last[i+1:]
	}
	a, err := netip.ParseAddr(strings.TrimSpace(last))
	if err != nil {
		return netip.Addr{}
	}
	return a.Unmap().WithZone("")
}
