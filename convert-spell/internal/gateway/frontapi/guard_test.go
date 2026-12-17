// SPDX-License-Identifier: AGPL-3.0-or-later

package frontapi

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// conn is a connection whose peer the test chooses, and which counts what is done with it.
type conn struct {
	net.Conn // nil: a method the guard must not call panics
	peer     Peer
	peerErr  error
	reads    atomic.Int32
	writes   atomic.Int32
	closed   atomic.Bool
}

func (c *conn) Read([]byte) (int, error) {
	c.reads.Add(1)
	return 0, io.EOF
}

func (c *conn) Write(b []byte) (int, error) {
	c.writes.Add(1)
	return len(b), nil
}

func (c *conn) Close() error {
	c.closed.Store(true)
	return nil
}

// listener gives the connections queued, then its error.
type listener struct {
	conns chan net.Conn
	err   error
}

func (l *listener) Accept() (net.Conn, error) {
	if c, ok := <-l.conns; ok {
		return c, nil
	}
	return nil, l.err
}

func (l *listener) Close() error   { return nil }
func (l *listener) Addr() net.Addr { return &net.UnixAddr{Name: "front.sock", Net: "unix"} }

func queue(conns ...*conn) *listener {
	l := &listener{conns: make(chan net.Conn, len(conns)), err: errors.New("fermé")}
	for _, c := range conns {
		l.conns <- c
	}
	close(l.conns)
	return l
}

// bench is a guard with its alerts, its log and its clock.
type bench struct {
	mu     sync.Mutex
	alerts []string
	logs   bytes.Buffer
	now    time.Time
	cfg    Config
}

func newBench(front uint32, frontErr error) *bench {
	b := &bench{now: time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)}
	b.cfg = Config{
		Alert: func(code, detail string) {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.alerts = append(b.alerts, code+" | "+detail)
		},
		Log: slog.New(slog.NewTextHandler(&b.logs, nil)),
		PeerOf: func(c net.Conn) (Peer, error) {
			fc := c.(*conn)
			return fc.peer, fc.peerErr
		},
		FrontUID: func() (uint32, error) { return front, frontErr },
		Now:      func() time.Time { return b.now },
	}
	return b
}

func (b *bench) guard(l net.Listener) net.Listener {
	return Guard(l, b.cfg)
}

// TestGuardAdmitsTheFront: the front's connection is given untouched; root's and another user's are
// closed before anything is read from them or written to them, and said in an alert and the log.
func TestGuardAdmitsTheFront(t *testing.T) {
	b := newBench(1001, nil)
	root, other, front := &conn{peer: Peer{UID: 0, PID: 10}}, &conn{peer: Peer{UID: 1002, PID: 11}}, &conn{peer: Peer{UID: 1001, PID: 12}}
	g := b.guard(queue(root, other, front))
	c, err := g.Accept()
	if err != nil || c != front {
		t.Fatalf("%v %v", c, err)
	}
	for name, c := range map[string]*conn{"root": root, "other": other} {
		if !c.closed.Load() || c.reads.Load() != 0 || c.writes.Load() != 0 {
			t.Errorf("%s: closed %v, %d reads, %d writes", name, c.closed.Load(), c.reads.Load(), c.writes.Load())
		}
	}
	if front.closed.Load() || front.reads.Load() != 0 || front.writes.Load() != 0 {
		t.Errorf("the front's: closed %v, %d reads, %d writes", front.closed.Load(), front.reads.Load(), front.writes.Load())
	}
	// Both refusals came in the same minute: one alert, the first.
	want := []string{"front_peer | connection refused on front.sock: uid 0, pid 10; only fluid-ng-front (uid 1001) is let in"}
	if strings.Join(b.alerts, "\n") != strings.Join(want, "\n") {
		t.Errorf("alerts %q", b.alerts)
	}
	logs := b.logs.String()
	if strings.Count(logs, `msg="front: connection refused"`) != 2 || !strings.Contains(logs, "uid 0, pid 10") ||
		!strings.Contains(logs, "uid 1002, pid 11; only fluid-ng-front (uid 1001) is let in") {
		t.Errorf("log %s", logs)
	}
	// Then the listener's own error.
	if c, err := g.Accept(); c != nil || err == nil || err.Error() != "fermé" {
		t.Fatalf("%v %v", c, err)
	}
	if g.Addr().String() != "front.sock" {
		t.Errorf("Addr %v", g.Addr())
	}
}

// TestGuardRefusals: an unreadable peer, an unknown front user, and a front user of uid 0 refuse
// every connection, root's included.
func TestGuardRefusals(t *testing.T) {
	for _, c := range []struct {
		name     string
		front    uint32
		frontErr error
		peer     *conn
		want     string
	}{
		{"pair illisible", 1001, nil, &conn{peerErr: errors.New("boum")}, "peer unreadable (boum)"},
		{"front introuvable", 1001, errors.New("absent"), &conn{peer: Peer{UID: 1001, PID: 7}},
			"uid 1001, pid 7; user fluid-ng-front not found (absent)"},
		{"front root", 0, nil, &conn{peer: Peer{UID: 0, PID: 8}}, "uid 0, pid 8; fluid-ng-front has uid 0"},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newBench(c.front, c.frontErr)
			g := b.guard(queue(c.peer))
			if conn, err := g.Accept(); conn != nil || err == nil {
				t.Fatalf("admitted: %v %v", conn, err)
			}
			if !c.peer.closed.Load() || c.peer.reads.Load() != 0 || c.peer.writes.Load() != 0 {
				t.Errorf("closed %v, %d reads, %d writes", c.peer.closed.Load(), c.peer.reads.Load(), c.peer.writes.Load())
			}
			if want := "front_peer | connection refused on front.sock: " + c.want; len(b.alerts) != 1 || b.alerts[0] != want {
				t.Errorf("alerts %q, want %q", b.alerts, want)
			}
		})
	}
}

// TestGuardAlertWindow: one alert per minute at most; the next one counts the refusals since the
// one before, itself included. Exactly a minute after the last alert, a refusal alerts again.
func TestGuardAlertWindow(t *testing.T) {
	b := newBench(1001, nil)
	g := b.guard(nil).(*guarded)
	start := b.now
	steps := []struct {
		at   time.Duration
		want string // the alert's end; "-" for none
	}{
		{0, "is let in"},
		{59 * time.Second, "-"},
		{time.Minute - time.Nanosecond, "-"},
		{time.Minute, "is let in; 3 refusals since the previous alert, this one included"},
		{time.Minute + time.Second, "-"},
		{2*time.Minute + time.Second, "is let in; 2 refusals since the previous alert, this one included"},
		{10 * time.Minute, "is let in"},
	}
	for _, s := range steps {
		b.now = start.Add(s.at)
		before := len(b.alerts)
		g.refused("uid 1002, pid 9; only fluid-ng-front (uid 1001) is let in")
		got := "-"
		if len(b.alerts) > before {
			got = b.alerts[len(b.alerts)-1]
		}
		if s.want == "-" && got != "-" || s.want != "-" && !strings.HasSuffix(got, s.want) {
			t.Errorf("at %v: %q, want …%q", s.at, got, s.want)
		}
	}
	if n := strings.Count(b.logs.String(), `msg="front: connection refused"`); n != len(steps) {
		t.Errorf("%d refusals in the log, want %d", n, len(steps))
	}
}

// TestGuardDefaults: Alert and Log are needed. The rest has its default: here, a real unix socket
// whose peer is this very process, which is not the webmail. On Linux, the uid of fluid-ng-front
// is looked up, and the test machine has none; elsewhere, SO_PEERCRED is missing.
func TestGuardDefaults(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for name, cfg := range map[string]Config{"no Alert": {Log: logger}, "no Log": {Alert: func(string, string) {}}} {
		func() {
			defer func() {
				if r := recover(); r != "frontapi: Alert and Log are required" {
					t.Errorf("%s: %v", name, r)
				}
			}()
			Guard(queue(), cfg)
		}()
	}
	if _, err := user.Lookup(FrontUser); err == nil {
		t.Skip(FrontUser + " exists on this machine")
	}
	// A socket's path is short on macOS (104 bytes): not under the test's own directory.
	dir, err := os.MkdirTemp("", "fa")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	var alerts []string
	g := Guard(l, Config{Log: logger, Alert: func(code, detail string) { alerts = append(alerts, detail) }})
	c, err := net.Dial("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		a, _ := g.Accept()
		accepted <- a
	}()
	// The refused connection is closed: the peer reads its end.
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	if n, err := c.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Fatalf("%d %v", n, err)
	}
	l.Close()
	if a := <-accepted; a != nil {
		t.Fatalf("admitted %v", a)
	}
	why := "peer unreadable (SO_PEERCRED: Linux only)"
	if runtime.GOOS == "linux" {
		why = fmt.Sprintf("uid %d, pid %d; user fluid-ng-front not found (user: unknown user fluid-ng-front)",
			os.Getuid(), os.Getpid())
	}
	if len(alerts) != 1 || alerts[0] != "connection refused on front.sock: "+why {
		t.Fatalf("%q, want %q", alerts, why)
	}
}

func TestUID(t *testing.T) {
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	if uid, err := uidOf(me.Username); err != nil || uid != uint32(os.Getuid()) {
		t.Errorf("%s: %d %v", me.Username, uid, err)
	}
	if uid, err := uidOf("zcs-ng-absent-de-cette-machine"); err == nil {
		t.Errorf("absent: %d", uid)
	}
	for s, want := range map[string]uint32{"0": 0, "1001": 1001, "4294967295": 1<<32 - 1} {
		if uid, err := parseUID(s); err != nil || uid != want {
			t.Errorf("%q: %d %v", s, uid, err)
		}
	}
	for _, s := range []string{"", "abc", "-1", "4294967296", "S-1-5-21"} {
		if uid, err := parseUID(s); err == nil || err.Error() != `uid "`+s+`" unreadable` {
			t.Errorf("%q: %d %v", s, uid, err)
		}
	}
}
