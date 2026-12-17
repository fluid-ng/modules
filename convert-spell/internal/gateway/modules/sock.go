// SPDX-License-Identifier: AGPL-3.0-or-later

package modules

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/frontapi"
)

// Peer is who is at the other end of a connection on the modules' socket, as the kernel tells it.
type Peer = frontapi.Peer

// AlertPeer is the alert of a connection refused on modules.sock: its peer is no active module.
const AlertPeer = "module_peer"

// AlertTicket is the alert of a ticket presented by another uid than its module's.
const AlertTicket = "module_ticket"

// alertEvery bounds the alerts of refused connections: one per window at most, which counts the
// refusals since the alert before. Every refusal is in the process log.
const alertEvery = time.Minute

// GuardConfig is what Guard needs.
type GuardConfig struct {
	// Registry tells whether a uid is an active module's.
	Registry *Registry
	// Alert writes an alert to the audit log; Log is the process log, where every refusal is.
	Alert func(code, detail string)
	Log   *slog.Logger

	// The rest is for the tests. PeerOf reads the peer of a connection; nil, SO_PEERCRED. Now is
	// the clock of the alerts; nil, time.Now.
	PeerOf func(net.Conn) (Peer, error)
	Now    func() time.Time
}

// Guard returns l, whose Accept gives only the connections of an active module's user, each with
// its peer (ConnContext). Any other is closed as soon as it is accepted, before anything is read
// from it, with an alert. Guard panics without Registry, Alert or Log.
func Guard(l net.Listener, cfg GuardConfig) net.Listener {
	if cfg.Registry == nil || cfg.Alert == nil || cfg.Log == nil {
		panic("modules: Registry, Alert and Log are required")
	}
	if cfg.PeerOf == nil {
		cfg.PeerOf = frontapi.PeerOf
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &guarded{Listener: l, cfg: cfg}
}

type guarded struct {
	net.Listener
	cfg GuardConfig

	mu    sync.Mutex
	last  time.Time // the last alert
	since int       // refusals since the last alert, not told yet
}

// peerConn is a connection Guard let in, with its peer.
type peerConn struct {
	net.Conn
	peer Peer
}

// Accept waits for a connection of an active module's user.
func (g *guarded) Accept() (net.Conn, error) {
	for {
		c, err := g.Listener.Accept()
		if err != nil {
			return nil, err
		}
		p, err := g.cfg.PeerOf(c)
		var why string
		switch {
		case err != nil:
			why = "peer unreadable (" + err.Error() + ")"
		case p.UID == 0:
			why = fmt.Sprintf("uid 0, pid %d: no module runs as root", p.PID)
		default:
			if _, ok := g.cfg.Registry.Active(p.UID); !ok {
				why = fmt.Sprintf("uid %d, pid %d: no active module has it", p.UID, p.PID)
			}
		}
		if why == "" {
			return &peerConn{Conn: c, peer: p}, nil
		}
		c.Close()
		g.refused(why)
	}
}

// refused tells a refusal: in the process log always, and in an alert at most once per window.
func (g *guarded) refused(why string) {
	g.cfg.Log.Warn("modules: connection refused", "why", why)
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
	detail := "connection refused on modules.sock: " + why
	if n > 1 {
		detail += fmt.Sprintf("; %d refusals since the previous alert, this one included", n)
	}
	g.cfg.Alert(AlertPeer, detail)
}

type peerKey struct{}

// ConnContext is the http.Server's ConnContext on the modules' socket: it puts the peer of a
// connection Guard let in into the context of its requests.
func ConnContext(ctx context.Context, c net.Conn) context.Context {
	if pc, ok := c.(*peerConn); ok {
		return context.WithValue(ctx, peerKey{}, pc.peer)
	}
	return ctx
}

// PeerFrom gives the peer ConnContext put in the context: none for a connection Guard did not let in.
func PeerFrom(ctx context.Context) (Peer, bool) {
	p, ok := ctx.Value(peerKey{}).(Peer)
	return p, ok
}
