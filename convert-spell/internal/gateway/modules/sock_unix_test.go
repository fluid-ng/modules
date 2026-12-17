// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build unix

package modules

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// pipes is a listener whose connections are pipes, each with the peer the test gave it.
type pipes struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newPipes() *pipes { return &pipes{conns: make(chan net.Conn, 8), closed: make(chan struct{})} }

func (p *pipes) Accept() (net.Conn, error) {
	select {
	case c := <-p.conns:
		return c, nil
	case <-p.closed:
		return nil, net.ErrClosed
	}
}

func (p *pipes) Close() error   { p.once.Do(func() { close(p.closed) }); return nil }
func (p *pipes) Addr() net.Addr { return &net.UnixAddr{Name: "modules.sock", Net: "unix"} }

// peered is a connection whose peer the test names.
type peered struct {
	net.Conn
	peer Peer
	err  error
}

// dial offers the listener a connection from that peer, and gives the test's end of it.
func (p *pipes) dial(peer Peer, err error) net.Conn {
	ours, theirs := net.Pipe()
	p.conns <- &peered{Conn: theirs, peer: peer, err: err}
	return ours
}

// closed says whether the gateway closed its end of the connection.
func closed(c net.Conn) bool {
	c.SetReadDeadline(time.Now().Add(time.Second))
	_, err := c.Read(make([]byte, 1))
	return errors.Is(err, io.EOF)
}

func TestGuard(t *testing.T) {
	w := newWorld(t)
	p := newPipes()
	now := w.now
	g := Guard(p, GuardConfig{Registry: w.reg, Alert: w.alert, Log: discard,
		PeerOf: func(c net.Conn) (Peer, error) { pc := c.(*peered); return pc.peer, pc.err },
		Now:    func() time.Time { return now }})
	defer g.Close()
	// accept takes the next connection let in: Accept closes, in this goroutine, every one before
	// it that is refused.
	accept := func() net.Conn {
		t.Helper()
		c, err := g.Accept()
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	// The test module's uid: let in, with its peer in the context of its requests.
	p.dial(Peer{UID: testUID, PID: 12}, nil)
	got, ok := PeerFrom(ConnContext(context.Background(), accept()))
	if !ok || got.UID != testUID || got.PID != 12 {
		t.Fatalf("peer %+v %v", got, ok)
	}
	if _, ok := PeerFrom(ConnContext(context.Background(), &peered{})); ok {
		t.Fatal("a connection Guard did not let in has a peer")
	}

	// Root, a uid of no module, a peer that cannot be read: closed at once; one alert per minute,
	// which counts the refusals since the one before.
	var refused []net.Conn
	refused = append(refused, p.dial(Peer{UID: 0, PID: 1}, nil), p.dial(Peer{UID: testUID + 1, PID: 2}, nil),
		p.dial(Peer{}, errors.New("no credentials")))
	p.dial(Peer{UID: testUID, PID: 14}, nil)
	accept()
	for i, c := range refused {
		if !closed(c) {
			t.Fatalf("refusal %d: not closed", i)
		}
	}
	if len(w.alerts) != 1 || !strings.HasPrefix(w.alerts[0], AlertPeer+": connection refused on modules.sock: uid 0") {
		t.Fatalf("alerts: %q", w.alerts)
	}
	now = now.Add(time.Minute)
	c := p.dial(Peer{UID: 5, PID: 3}, nil)
	p.dial(Peer{UID: testUID, PID: 15}, nil)
	accept()
	if !closed(c) || len(w.alerts) != 2 || !strings.Contains(w.alerts[1], "uid 5, pid 3: no active module has it; "+
		"3 refusals since the previous alert, this one included") {
		t.Fatalf("alerts: %q", w.alerts)
	}

	// A module that leaves the memory is no longer let in.
	w.remove(recordFile(testModule))
	w.load()
	c = p.dial(Peer{UID: testUID, PID: 13}, nil)
	done := make(chan error)
	go func() {
		_, err := g.Accept()
		done <- err
	}()
	if !closed(c) {
		t.Fatal("a module no longer active, let in")
	}
	g.Close()
	if err := <-done; !errors.Is(err, net.ErrClosed) {
		t.Fatalf("accepted: %v", err)
	}
}
