// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build linux

package acme

// On Linux, a socket closed with bytes unread resets its peer: the agent reads ECONNRESET, or gets
// EPIPE when it writes after the close. systemd does so to a connection past MaxConnections=1, while
// it still counts the instance that has just answered (docs/admin/certificats.md, § 3.3). macOS gives
// EOF, which does not tell a request unread from a gesture that may have run: these tests are for
// Linux only.

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

// closingSocket: a socket of the gestures that closes unread each connection drop says, counted from
// 1, at once or, with peek, once its request is there. It reads the others whole, sends their
// request to got, and answers answer ("" holds the connection until the test ends).
type closingSocket struct {
	accepts atomic.Int32
	got     chan string
}

func listenClosing(t *testing.T, dir, name string, peek bool, drop func(n int32) bool, answer string) *closingSocket {
	t.Helper()
	ln, err := net.Listen("unix", filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() { close(done); ln.Close() })
	s := &closingSocket{got: make(chan string, 64)}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			if drop(s.accepts.Add(1)) {
				if peek {
					waitRequest(conn)
				}
				conn.Close()
				continue
			}
			go func() {
				defer conn.Close()
				var req json.RawMessage
				if json.NewDecoder(conn).Decode(&req) != nil {
					return
				}
				s.got <- string(req)
				if answer == "" {
					<-done
					return
				}
				conn.Write([]byte(answer + "\n"))
			}()
		}
	}()
	return s
}

// waitRequest waits until a request is in conn, and reads none of it.
func waitRequest(conn net.Conn) {
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	raw, err := conn.(*net.UnixConn).SyscallConn()
	if err != nil {
		return
	}
	var b [1]byte
	raw.Read(func(fd uintptr) bool {
		_, _, err := syscall.Recvfrom(int(fd), b[:], syscall.MSG_PEEK|syscall.MSG_DONTWAIT)
		return err != syscall.EAGAIN
	})
}

// TestGesturesRequestUnread: a connection closed with its request unread is a gesture that did not
// run: the same request goes again, and is answered.
func TestGesturesRequestUnread(t *testing.T) {
	dir := shortDir(t)
	s := listenClosing(t, dir, "gestes.sock", true, func(n int32) bool { return n == 1 }, `{"ok":true,"domaines":["example.org"]}`)
	g := &Gestures{Dir: dir}
	resp, err := g.Do(context.Background(), acmegestes.Request{Gesture: acmegestes.GestureDomains})
	if err != nil || len(resp.Domains) != 1 {
		t.Fatalf("après une connexion fermée sans être lue : %+v, %v", resp, err)
	}
	if got := <-s.got; got != `{"gesture":"domains"}` {
		t.Errorf("gestes.sock a reçu %s", got)
	}
	if n := s.accepts.Load(); n != 2 {
		t.Errorf("%d connexion(s) ; voulu 2", n)
	}
	if !g.closedUntil.IsZero() {
		t.Errorf("gestes fermés jusqu'à %s", g.closedUntil)
	}
}

// TestGesturesClosedAtOnce: systemd closes the connection as soon as it takes it, before or after the
// agent has written its request: either way, the request goes again. Twenty gestures of the relance,
// each closed once.
func TestGesturesClosedAtOnce(t *testing.T) {
	dir := shortDir(t)
	s := listenClosing(t, dir, "relance.sock", false, func(n int32) bool { return n%2 == 1 }, answerOK)
	g := &Gestures{Dir: dir}
	for i := 1; i <= 20; i++ {
		if _, err := g.Do(context.Background(), acmegestes.Request{Gesture: acmegestes.GestureReload}); err != nil {
			t.Fatalf("geste %d : %v", i, err)
		}
		if got := <-s.got; got != `{"gesture":"reload"}` {
			t.Fatalf("geste %d : relance.sock a reçu %s", i, got)
		}
	}
	if n := s.accepts.Load(); n != 40 {
		t.Errorf("%d connexion(s) ; voulu 40", n)
	}
}

// TestGesturesUnreadToTheEnd: connections closed unread for as long as the agent sends the request
// again: nothing ran, the agent says so well before the gesture's wait, and the gestures stay open.
func TestGesturesUnreadToTheEnd(t *testing.T) {
	dir := shortDir(t)
	s := listenClosing(t, dir, "gestes.sock", true, func(int32) bool { return true }, answerOK)
	g := &Gestures{Dir: dir}
	start := time.Now()
	_, err := g.Do(context.Background(), acmegestes.Request{Gesture: acmegestes.GestureState})
	if err == nil || !strings.Contains(err.Error(), "was not read") || !strings.Contains(err.Error(), "\"state\"") ||
		!(errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)) {
		t.Fatalf("toujours fermé sans être lu : %v", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("rendu en %s : le geste n'aurait plus eu sa borne", d)
	}
	if n := s.accepts.Load(); n < 2 {
		t.Errorf("%d connexion(s) : la demande n'est pas repartie", n)
	}
	if !g.closedUntil.IsZero() {
		t.Errorf("gestes fermés jusqu'à %s : rien n'a tourné", g.closedUntil)
	}
}

// TestGesturesFaultAfterUnread: a request closed unread, then sent again and never answered: the
// gestures are closed from the second sending, the one that may run.
func TestGesturesFaultAfterUnread(t *testing.T) {
	dir := shortDir(t)
	s := listenClosing(t, dir, "gestes.sock", true, func(n int32) bool { return n == 1 }, "")
	sends := []time.Time{time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC), time.Date(2026, 12, 2, 10, 0, 7, 0, time.UTC)}
	var calls int
	g := &Gestures{
		Dir: dir,
		Now: func() time.Time {
			now := sends[min(calls, len(sends)-1)]
			calls++
			return now
		},
		wait: func(gesture string) (acmegestes.Set, time.Duration, bool) {
			set, _, ok := acmegestes.Wait(gesture)
			return set, 500 * time.Millisecond, ok
		},
		ceiling: func(acmegestes.Set) time.Duration { return time.Hour },
	}
	_, err := g.Do(context.Background(), acmegestes.Request{Gesture: acmegestes.GestureDeploy})
	if err == nil || !strings.Contains(err.Error(), "did not answer") || !strings.Contains(err.Error(), "11:00:07 UTC") {
		t.Fatalf("sans réponse au second envoi : %v", err)
	}
	if want := sends[1].Add(time.Hour); !g.closedUntil.Equal(want) {
		t.Errorf("gestes fermés jusqu'à %s ; voulu %s", g.closedUntil, want)
	}
	if n := s.accepts.Load(); n != 2 {
		t.Errorf("%d connexion(s) ; voulu 2", n)
	}
}
