// SPDX-License-Identifier: AGPL-3.0-or-later

// Package frontapi is the gateway's side of front.sock, the socket through which the webmail
// manages its users' grants. Only the webmail's system user may speak on it, but the socket's
// rights also let in root and any member of its group. The gateway therefore asks the kernel who
// the peer is (SO_PEERCRED) as it accepts the connection, before it reads a byte of the request,
// and closes any other peer's connection at once, with an alert.
package frontapi

import (
	"fmt"
	"log/slog"
	"net"
	"os/user"
	"strconv"
	"sync"
	"time"
)

// FrontUser is the webmail's system user, which its package creates.
const FrontUser = "fluid-ng-front"

// AlertPeer is the alert of a connection refused on front.sock.
const AlertPeer = "front_peer"

// alertEvery bounds the alerts of refused connections: one per window at most, which counts the
// refusals since the alert before. Every refusal is in the process log.
const alertEvery = time.Minute

// Peer is who is at the other end of a local connection, as the kernel tells it.
type Peer struct {
	UID uint32
	PID int32
}

// Config is what Guard needs.
type Config struct {
	// Alert writes an alert to the audit log.
	Alert func(code, detail string)
	// Log is the process log: every refusal is in it.
	Log *slog.Logger

	// The rest is for the tests.
	// PeerOf reads the peer of a connection. Nil: SO_PEERCRED.
	PeerOf func(net.Conn) (Peer, error)
	// FrontUID is the uid allowed. Nil: FrontUser's, looked up at each connection, so that a
	// webmail installed after the gateway started is known without a restart.
	FrontUID func() (uint32, error)
	// Now is the clock of the alerts. Nil: time.Now.
	Now func() time.Time
}

// Guard returns l, whose Accept gives only the connections of the webmail's user. Any other is
// closed as soon as it is accepted, before anything is read from it. Guard panics without Alert or
// Log: a guard that could not tell its refusals is a programming error.
func Guard(l net.Listener, cfg Config) net.Listener {
	if cfg.Alert == nil || cfg.Log == nil {
		panic("frontapi: Alert and Log are required")
	}
	if cfg.PeerOf == nil {
		cfg.PeerOf = peerOf
	}
	if cfg.FrontUID == nil {
		cfg.FrontUID = func() (uint32, error) { return uidOf(FrontUser) }
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &guarded{Listener: l, cfg: cfg}
}

type guarded struct {
	net.Listener
	cfg Config

	mu    sync.Mutex
	last  time.Time // the last alert
	since int       // refusals since the last alert, not told yet
}

// Accept waits for a connection of the webmail's user.
func (g *guarded) Accept() (net.Conn, error) {
	for {
		c, err := g.Listener.Accept()
		if err != nil {
			return nil, err
		}
		why := g.check(c)
		if why == "" {
			return c, nil
		}
		c.Close()
		g.refused(why)
	}
}

// check says why c is refused; "" when it is the webmail's.
func (g *guarded) check(c net.Conn) string {
	p, err := g.cfg.PeerOf(c)
	if err != nil {
		return "peer unreadable (" + err.Error() + ")"
	}
	want, err := g.cfg.FrontUID()
	switch {
	case err != nil:
		return fmt.Sprintf("uid %d, pid %d; user %s not found (%v)", p.UID, p.PID, FrontUser, err)
	case want == 0:
		// The webmail never runs as root: a FrontUser of uid 0 is a broken system, not a webmail.
		return fmt.Sprintf("uid %d, pid %d; %s has uid 0", p.UID, p.PID, FrontUser)
	case p.UID != want:
		return fmt.Sprintf("uid %d, pid %d; only %s (uid %d) is let in", p.UID, p.PID, FrontUser, want)
	}
	return ""
}

// refused tells a refusal: in the process log always, and in an alert at most once per window.
func (g *guarded) refused(why string) {
	g.cfg.Log.Warn("front: connection refused", "why", why)
	g.mu.Lock()
	now := g.cfg.Now()
	g.since++
	// The first refusal alerts: from the zero time, Sub gives the longest duration.
	if now.Sub(g.last) < alertEvery {
		g.mu.Unlock()
		return
	}
	n := g.since
	g.last, g.since = now, 0
	g.mu.Unlock()
	detail := "connection refused on front.sock: " + why
	if n > 1 {
		detail += fmt.Sprintf("; %d refusals since the previous alert, this one included", n)
	}
	g.cfg.Alert(AlertPeer, detail)
}

// PeerOf asks the kernel who is at the other end of a unix connection (SO_PEERCRED, Linux only):
// the modules' socket judges its peers by it too.
func PeerOf(c net.Conn) (Peer, error) { return peerOf(c) }

// uidOf is the uid of the system user name.
func uidOf(name string) (uint32, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, err
	}
	return parseUID(u.Uid)
}

// parseUID reads a uid as os/user gives it: a decimal number on a 32-bit unsigned integer.
func parseUID(s string) (uint32, error) {
	n, err := strconv.ParseUint(s, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("uid %q unreadable", s)
	}
	return uint32(n), nil
}
