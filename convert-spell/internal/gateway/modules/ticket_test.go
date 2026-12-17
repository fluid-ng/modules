// SPDX-License-Identifier: AGPL-3.0-or-later

package modules

import (
	"context"
	"errors"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newTickets(t *testing.T) (*Tickets, *clock, string) {
	t.Helper()
	c := &clock{time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)}
	tk := NewTickets(c.now)
	s, err := tk.OpenSession("acc-1", "user@example.org", "token-1")
	if err != nil {
		t.Fatal(err)
	}
	return tk, c, s
}

func issue(t *testing.T, tk *Tickets, session string, m Mandate) string {
	t.Helper()
	ticket, _, err := tk.Issue(session, m)
	if err != nil {
		t.Fatal(err)
	}
	return ticket
}

var panel = Mandate{Module: "mod-a", UID: 1001, Scopes: []Scope{ScopeMailRead}, Purpose: PurposePanel}

// The mandate comes from the ticket: its account and address are the session's, whatever the
// mandate asked; its end is two minutes on, ten for a turn of conversation.
func TestIssue(t *testing.T) {
	tk, c, s := newTickets(t)
	asked := panel
	asked.Account, asked.Address = "acc-2", "other@example.org"
	ticket, expires, err := tk.Issue(s, asked)
	if err != nil || !expires.Equal(c.t.Add(2*time.Minute)) || len(ticket) != 43 {
		t.Fatalf("%q %v %v", ticket, expires, err)
	}
	m, err := tk.Use(ticket, 1001)
	if err != nil || m.Account != "acc-1" || m.Address != "user@example.org" || m.Module != "mod-a" ||
		len(m.Scopes) != 1 || m.Scopes[0] != ScopeMailRead {
		t.Fatalf("%+v %v", m, err)
	}
	if token, err := tk.Token(m); err != nil || token != "token-1" {
		t.Fatalf("token %q %v", token, err)
	}
	chat := panel
	chat.Purpose = PurposeChat
	if _, expires, err := tk.Issue(s, chat); err != nil || !expires.Equal(c.t.Add(10*time.Minute)) {
		t.Fatalf("chat: %v %v", expires, err)
	}
	for _, p := range []Purpose{"embed", "", "Panel"} {
		bad := panel
		bad.Purpose = p
		if _, _, err := tk.Issue(s, bad); !errors.Is(err, ErrPurpose) {
			t.Errorf("purpose %q: %v", p, err)
		}
	}
	if _, _, err := tk.Issue("no-such-session", panel); !errors.Is(err, ErrNoSession) {
		t.Errorf("no session: %v", err)
	}
}

// A ticket past its end: ticket_expired; the same ticket a second before, taken.
func TestExpired(t *testing.T) {
	tk, c, s := newTickets(t)
	ticket := issue(t, tk, s, panel)
	c.t = c.t.Add(2*time.Minute - time.Second)
	if _, err := tk.Use(ticket, 1001); err != nil {
		t.Fatalf("witness, a second before its end: %v", err)
	}
	c.t = c.t.Add(time.Second)
	if _, err := tk.Use(ticket, 1001); !errors.Is(err, ErrExpired) {
		t.Fatalf("at its end: %v", err)
	}
	// Long past its end, it is forgotten at the next sweep: unknown.
	c.t = c.t.Add(time.Hour)
	if _, err := tk.OpenSession("acc-1", "user@example.org", "token-2"); err != nil {
		t.Fatal(err)
	}
	if _, err := tk.Use(ticket, 1001); !errors.Is(err, ErrUnknown) {
		t.Fatalf("long past: %v", err)
	}
}

// A ticket presented by another uid than its module's is refused, and dies: its own module then
// cannot use it either.
func TestOtherModule(t *testing.T) {
	tk, _, s := newTickets(t)
	ticket := issue(t, tk, s, panel)
	if _, err := tk.Use(ticket, 1001); err != nil {
		t.Fatalf("witness: %v", err)
	}
	m, err := tk.Use(ticket, 1002)
	if !errors.Is(err, ErrOtherModule) || m.Module != "mod-a" || m.UID != 1001 || m.Account != "" {
		t.Fatalf("another uid: %+v %v", m, err)
	}
	if _, err := tk.Use(ticket, 1001); !errors.Is(err, ErrUnknown) {
		t.Fatalf("after: %v", err)
	}
	if _, err := tk.Use("not-a-ticket", 1001); !errors.Is(err, ErrUnknown) {
		t.Fatalf("unknown: %v", err)
	}
}

// The end of a session kills its tickets; a refresh keeps them, with the new token, but a token
// of another account ends the session.
func TestSessions(t *testing.T) {
	tk, _, s := newTickets(t)
	ticket := issue(t, tk, s, panel)
	if err := tk.RefreshSession(s, "acc-1", "token-2"); err != nil {
		t.Fatal(err)
	}
	m, err := tk.Use(ticket, 1001)
	if err != nil {
		t.Fatal(err)
	}
	if token, _ := tk.Token(m); token != "token-2" {
		t.Fatalf("token after the refresh: %q", token)
	}
	if err := tk.RefreshSession(s, "acc-2", "token-3"); !errors.Is(err, ErrOtherAccount) {
		t.Fatalf("another account: %v", err)
	}
	if _, err := tk.Use(ticket, 1001); !errors.Is(err, ErrUnknown) {
		t.Fatalf("a ticket of a session ended: %v", err)
	}
	if _, err := tk.Token(m); !errors.Is(err, ErrNoSession) {
		t.Fatalf("the token of a session ended: %v", err)
	}
	s2, _ := tk.OpenSession("acc-1", "user@example.org", "token-1")
	ticket = issue(t, tk, s2, panel)
	tk.EndSession(s2)
	if _, err := tk.Use(ticket, 1001); !errors.Is(err, ErrUnknown) {
		t.Fatalf("after the end: %v", err)
	}
	if err := tk.RefreshSession(s2, "acc-1", "token-1"); !errors.Is(err, ErrNoSession) {
		t.Fatalf("refresh of a session ended: %v", err)
	}
}

// A consent withdrawn kills the account's tickets of that module; a module cut, all of its own.
func TestWithdrawAndCut(t *testing.T) {
	tk, _, s := newTickets(t)
	other := panel
	other.Module, other.UID = "mod-b", 1002
	a, b := issue(t, tk, s, panel), issue(t, tk, s, other)
	if n := tk.Withdraw("acc-1", "mod-a"); n != 1 {
		t.Fatalf("withdrawn: %d", n)
	}
	if _, err := tk.Use(a, 1001); !errors.Is(err, ErrUnknown) {
		t.Fatalf("withdrawn: %v", err)
	}
	m, err := tk.Use(b, 1002)
	if err != nil || !tk.Live(m) {
		t.Fatalf("another module's: %v", err)
	}
	if n := tk.Withdraw("acc-2", ""); n != 0 {
		t.Fatalf("another account's: %d", n)
	}
	if n := tk.Cut(""); n != 1 || tk.Live(m) {
		t.Fatalf("every module cut: %d", n)
	}
}

// 32 live tickets per session; past their end, they no longer count.
func TestPerSession(t *testing.T) {
	tk, c, s := newTickets(t)
	for range maxPerSession {
		issue(t, tk, s, panel)
	}
	if _, _, err := tk.Issue(s, panel); !errors.Is(err, ErrFull) {
		t.Fatalf("one more: %v", err)
	}
	s2, _ := tk.OpenSession("acc-2", "other@example.org", "token-9")
	issue(t, tk, s2, panel)
	c.t = c.t.Add(2 * time.Minute)
	issue(t, tk, s, panel)
}

// 10 000 tickets held at most: those past their end make room; when none is, rate_limited.
func TestHeld(t *testing.T) {
	tk, c, _ := newTickets(t)
	var sessions []string
	for i := 0; i*maxPerSession < maxTickets; i++ {
		s, err := tk.OpenSession("acc-1", "user@example.org", "token-1")
		if err != nil {
			t.Fatal(err)
		}
		sessions = append(sessions, s)
	}
	n := 0
	for _, s := range sessions {
		for range maxPerSession {
			if n == maxTickets {
				break
			}
			issue(t, tk, s, panel)
			n++
		}
	}
	last := sessions[len(sessions)-1]
	if _, _, err := tk.Issue(last, panel); !errors.Is(err, ErrFull) {
		t.Fatalf("one more than %d: %v", maxTickets, err)
	}
	c.t = c.t.Add(2 * time.Minute)
	if _, _, err := tk.Issue(last, panel); err != nil {
		t.Fatalf("after their end: %v", err)
	}
}

// A call ends with its ticket: withdrawn, cut, its session ended, presented by another module; and
// at the ticket's end, by the memory's clock. A call on a ticket already dead is ended at once.
func TestBegin(t *testing.T) {
	for name, kill := range map[string]func(tk *Tickets, s string){
		"withdrawn":        func(tk *Tickets, _ string) { tk.Withdraw("acc-1", "mod-a") },
		"cut":              func(tk *Tickets, _ string) { tk.Cut("mod-a") },
		"every module cut": func(tk *Tickets, _ string) { tk.Cut("") },
		"session ended":    func(tk *Tickets, s string) { tk.EndSession(s) },
	} {
		t.Run(name, func(t *testing.T) {
			tk, _, s := newTickets(t)
			ticket := issue(t, tk, s, panel)
			m, err := tk.Use(ticket, 1001)
			if err != nil {
				t.Fatal(err)
			}
			ctx, done := tk.Begin(context.Background(), m)
			defer done()
			if ctx.Err() != nil || tk.Running() != 1 {
				t.Fatalf("witness: %v %d", ctx.Err(), tk.Running())
			}
			kill(tk, s)
			if !errors.Is(ctx.Err(), context.Canceled) || tk.Running() != 0 {
				t.Fatalf("the call goes on: %v %d", ctx.Err(), tk.Running())
			}
		})
	}
	tk, _, s := newTickets(t)
	ticket := issue(t, tk, s, panel)
	m, _ := tk.Use(ticket, 1001)
	ctx, done := tk.Begin(context.Background(), m)
	if _, err := tk.Use(ticket, 1002); !errors.Is(err, ErrOtherModule) || !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("presented by another module: %v %v", err, ctx.Err())
	}
	done()
	if ctx, done := tk.Begin(context.Background(), m); ctx.Err() == nil || tk.Running() != 0 {
		t.Fatalf("a dead ticket: %v %d", ctx.Err(), tk.Running())
	} else {
		done()
	}
	// The end of a call's context is the ticket's, two minutes on by the memory's clock.
	m2, _ := tk.Use(issue(t, tk, s, panel), 1001)
	ctx, done = tk.Begin(context.Background(), m2)
	defer done()
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) < time.Minute ||
		time.Until(deadline) > 2*time.Minute {
		t.Fatalf("deadline %v %v", deadline, ok)
	}
	done()
	if tk.Running() != 0 {
		t.Fatalf("a call ended still counts: %d", tk.Running())
	}
}
