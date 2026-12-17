// SPDX-License-Identifier: AGPL-3.0-or-later

package modules

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"slices"
	"sync"
	"time"
)

// Purpose is what the front asks a ticket for: a panel, a command, or a turn of conversation.
// embed, the frame on an origin of its own, waits for a later lot.
type Purpose string

const (
	PurposePanel   Purpose = "panel"
	PurposeCommand Purpose = "command"
	PurposeChat    Purpose = "chat"
)

// Purposes are those served.
var Purposes = []Purpose{PurposePanel, PurposeCommand, PurposeChat}

// The lives of a ticket: two minutes; ten for a turn of conversation, which lives as long as its
// stream.
const (
	ticketLife = 2 * time.Minute
	chatLife   = 10 * time.Minute
)

// The bounds of the memory. Past them, a new ticket or session is refused (rate_limited).
const (
	maxPerSession = 32    // live tickets of one session
	maxTickets    = 10000 // tickets held, live or past their end
	maxSessions   = 10000
)

// sessionIdle forgets a session neither refreshed nor used for that long: its gateway token died
// five minutes after it was given.
const sessionIdle = 30 * time.Minute

// The refusals of tickets and sessions.
var (
	ErrUnknown      = errors.New("modules: no such ticket")
	ErrExpired      = errors.New("modules: the ticket is past its end")
	ErrOtherModule  = errors.New("modules: the ticket is another module's")
	ErrNoSession    = errors.New("modules: no such session")
	ErrOtherAccount = errors.New("modules: the token opens another account than the session's")
	ErrFull         = errors.New("modules: too many tickets or sessions held")
	ErrPurpose      = errors.New("modules: not a purpose served")
)

// Mandate is what a ticket stands for, fixed when it is issued: the module and the uid of its
// user, the account, the session, the scopes in force then, the purpose, and the item, when there
// is one. The account always comes from the mandate, never from a request.
type Mandate struct {
	Module  string
	UID     uint32
	Account string // the core's identifier
	Address string
	Scopes  []Scope
	Purpose Purpose
	Item    string // the core's identifier of a message, which the module reads sealed (msg_…); "": none
	Expires time.Time

	session, ticket digest
}

// digest is the SHA-256 of a ticket or of a session identifier: the memory keeps no secret a
// module or the webmail holds, only what tells it again.
type digest [sha256.Size]byte

func digestOf(s string) digest { return sha256.Sum256([]byte(s)) }

// session is the gateway's side of a session of the webmail: its account, and the last gateway
// token the webmail gave for it, which lives five minutes at most.
type session struct {
	account, address string
	token            string
	used             time.Time
}

// Tickets holds the sessions of the webmail and their tickets, in memory alone: a restart kills
// every ticket, and the webmail opens its sessions again. A ticket that dies ends the calls made
// with it (Begin).
type Tickets struct {
	now func() time.Time

	mu       sync.Mutex
	sessions map[digest]*session
	tickets  map[digest]*Mandate
	calls    map[digest]map[*call]bool // the calls running under each ticket
}

// call is one call running under a ticket: its end.
type call struct{ cancel context.CancelFunc }

// NewTickets builds an empty memory; now is its clock, time.Now when nil.
func NewTickets(now func() time.Time) *Tickets {
	if now == nil {
		now = time.Now
	}
	return &Tickets{now: now, sessions: map[digest]*session{}, tickets: map[digest]*Mandate{},
		calls: map[digest]map[*call]bool{}}
}

// secret draws 256 bits, as the webmail or a module will hold them.
func secret() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// OpenSession keeps a session of the account that a gateway token opens, and gives its identifier.
func (t *Tickets) OpenSession(account, address, token string) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sweep()
	if len(t.sessions) >= maxSessions {
		return "", ErrFull
	}
	id := secret()
	t.sessions[digestOf(id)] = &session{account: account, address: address, token: token, used: t.now()}
	return id, nil
}

// RefreshSession keeps a new gateway token for a session. The token must open the session's
// account: otherwise it is refused (ErrOtherAccount), and the session ends with its tickets.
func (t *Tickets) RefreshSession(id, account, token string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.sessions[digestOf(id)]
	if !ok {
		return ErrNoSession
	}
	if s.account != account {
		t.end(digestOf(id))
		return ErrOtherAccount
	}
	s.token, s.used = token, t.now()
	return nil
}

// EndSession forgets a session and kills its tickets.
func (t *Tickets) EndSession(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.end(digestOf(id))
}

func (t *Tickets) end(d digest) {
	delete(t.sessions, d)
	for k, m := range t.tickets {
		if m.session == d {
			t.kill(k)
		}
	}
}

// kill forgets a ticket and ends the calls running under it; the lock is held.
func (t *Tickets) kill(d digest) {
	delete(t.tickets, d)
	for c := range t.calls[d] {
		c.cancel()
	}
	delete(t.calls, d)
}

// Session gives the account of a session, and its last token.
func (t *Tickets) Session(id string) (account, address, token string, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.sessions[digestOf(id)]
	if !ok {
		return "", "", "", ErrNoSession
	}
	s.used = t.now()
	return s.account, s.address, s.token, nil
}

// Issue gives a ticket of the mandate for a session of its account: the mandate's session, account
// and end are set here. Past the bounds of the memory, ErrFull.
func (t *Tickets) Issue(sessionID string, m Mandate) (ticket string, expires time.Time, err error) {
	if !slices.Contains(Purposes, m.Purpose) {
		return "", time.Time{}, ErrPurpose
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	sd := digestOf(sessionID)
	s, ok := t.sessions[sd]
	if !ok {
		return "", time.Time{}, ErrNoSession
	}
	now := t.now()
	live := 0
	for _, held := range t.tickets {
		if held.session == sd && now.Before(held.Expires) {
			live++
		}
	}
	if live >= maxPerSession {
		return "", time.Time{}, ErrFull
	}
	if len(t.tickets) >= maxTickets {
		t.sweepTickets(now, 0)
		if len(t.tickets) >= maxTickets {
			return "", time.Time{}, ErrFull
		}
	}
	life := ticketLife
	if m.Purpose == PurposeChat {
		life = chatLife
	}
	m.Account, m.Address, m.session = s.account, s.address, sd
	m.Scopes = slices.Clone(m.Scopes)
	m.Expires = now.Add(life)
	s.used = now
	ticket = secret()
	m.ticket = digestOf(ticket)
	t.tickets[m.ticket] = &m
	return ticket, m.Expires, nil
}

// Use gives the mandate of a ticket presented by a peer of that uid. A ticket past its end is
// ErrExpired. A ticket presented by another uid than its module's is ErrOtherModule, and dies:
// whoever holds it now, it no longer serves; the mandate then names its module and its uid alone,
// for the alert.
func (t *Tickets) Use(ticket string, uid uint32) (Mandate, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	d := digestOf(ticket)
	m, ok := t.tickets[d]
	switch {
	case !ok:
		return Mandate{}, ErrUnknown
	case m.UID != uid:
		t.kill(d)
		return Mandate{Module: m.Module, UID: m.UID}, ErrOtherModule
	case !t.now().Before(m.Expires):
		return Mandate{}, ErrExpired
	}
	if _, ok := t.sessions[m.session]; !ok {
		t.kill(d)
		return Mandate{}, ErrUnknown
	}
	out := *m
	out.Scopes = slices.Clone(m.Scopes)
	return out, nil
}

// Begin ties a call to the ticket of its mandate. The context it gives ends when the ticket dies
// (a consent withdrawn, a module cut, its session ended, presented by another module) and at the
// ticket's end at the latest: a call never outlives its ticket, and a turn of conversation lives
// as long as its stream. done is called when the call ends.
func (t *Tickets) Begin(ctx context.Context, m Mandate) (_ context.Context, done func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	// The ticket's end, by the memory's clock.
	ctx, cancel := context.WithTimeout(ctx, m.Expires.Sub(t.now()))
	if _, ok := t.tickets[m.ticket]; !ok {
		cancel()
		return ctx, func() {}
	}
	c := &call{cancel: cancel}
	if t.calls[m.ticket] == nil {
		t.calls[m.ticket] = map[*call]bool{}
	}
	t.calls[m.ticket][c] = true
	return ctx, func() {
		cancel()
		t.mu.Lock()
		defer t.mu.Unlock()
		if calls := t.calls[m.ticket]; calls != nil {
			delete(calls, c)
			if len(calls) == 0 {
				delete(t.calls, m.ticket)
			}
		}
	}
}

// Running counts the calls running under live tickets.
func (t *Tickets) Running() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for _, calls := range t.calls {
		n += len(calls)
	}
	return n
}

// Token gives the last gateway token of the mandate's session, for a call to the core.
func (t *Tickets) Token(m Mandate) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.sessions[m.session]
	if !ok || s.account != m.Account {
		return "", ErrNoSession
	}
	s.used = t.now()
	return s.token, nil
}

// Live says whether the ticket of a mandate still holds: neither killed nor past its end. A long
// call asks it again as it goes, and stops when it no longer does.
func (t *Tickets) Live(m Mandate) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	held, ok := t.tickets[m.ticket]
	return ok && t.now().Before(held.Expires)
}

// Withdraw kills the tickets of a module for an account, and ends their calls, as a consent
// withdrawn or changed does; module "" kills all of the account's. It says how many died.
func (t *Tickets) Withdraw(account, module string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for k, m := range t.tickets {
		if m.Account == account && (module == "" || m.Module == module) {
			t.kill(k)
			n++
		}
	}
	return n
}

// Cut kills every ticket of a module, removed or cut, and ends their calls; module "" kills every
// ticket (modules off).
func (t *Tickets) Cut(module string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for k, m := range t.tickets {
		if module == "" || m.Module == module {
			t.kill(k)
			n++
		}
	}
	return n
}

// sweep forgets the idle sessions and the tickets long past their end; the lock is held.
func (t *Tickets) sweep() {
	now := t.now()
	for k, s := range t.sessions {
		if now.Sub(s.used) > sessionIdle {
			t.end(k)
		}
	}
	t.sweepTickets(now, sessionIdle)
}

// sweepTickets forgets the tickets past their end for longer than kept: a ticket a little past its
// end is still told expired, one long past it is unknown.
func (t *Tickets) sweepTickets(now time.Time, kept time.Duration) {
	for k, m := range t.tickets {
		if now.Sub(m.Expires) >= kept {
			t.kill(k)
		}
	}
}
