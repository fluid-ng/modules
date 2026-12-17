// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build linux

package frontapi

import (
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// unixPair is a listening socket and a connection to it: the client's end and the accepted one.
func unixPair(t *testing.T, l net.Listener) (client, accepted net.Conn) {
	t.Helper()
	client, err := net.Dial("unix", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	accepted, err = l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { accepted.Close() })
	return client, accepted
}

func unixListener(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("unix", filepath.Join(t.TempDir(), "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

// TestPeerOf: the kernel names this very process at both ends; a TCP connection has no peer.
func TestPeerOf(t *testing.T) {
	client, accepted := unixPair(t, unixListener(t))
	for name, c := range map[string]net.Conn{"accepted": accepted, "client": client} {
		p, err := peerOf(c)
		if err != nil || p.UID != uint32(os.Getuid()) || p.PID != int32(os.Getpid()) {
			t.Errorf("%s: %+v %v", name, p, err)
		}
	}
	tl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tl.Close()
	tc, err := net.Dial("tcp", tl.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer tc.Close()
	if p, err := peerOf(tc); err == nil || !strings.Contains(err.Error(), "not a unix socket") {
		t.Errorf("tcp: %+v %v", p, err)
	}
	// A closed connection has no descriptor left to ask.
	accepted.Close()
	if p, err := peerOf(accepted); err == nil {
		t.Errorf("closed: %+v", p)
	}
}

// TestGuardKernel: the guard with the kernel's answer. This process is admitted when its uid is the
// front's, and refused otherwise, with its real pid in the alert. As root, the front's uid would
// be 0, which is always refused.
func TestGuardKernel(t *testing.T) {
	me := uint32(os.Getuid())
	try := func(front uint32) (admitted bool, alerts []string) {
		l := unixListener(t)
		g := Guard(l, Config{Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
			Alert:    func(code, detail string) { alerts = append(alerts, detail) },
			FrontUID: func() (uint32, error) { return front, nil }})
		got := make(chan net.Conn, 1)
		go func() {
			c, _ := g.Accept()
			got <- c
		}()
		c, err := net.Dial("unix", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		// A refused connection is closed by the guard: the client reads its end.
		eof := make(chan struct{})
		go func() {
			c.SetReadDeadline(time.Now().Add(10 * time.Second))
			c.Read(make([]byte, 1))
			close(eof)
		}()
		select {
		case a := <-got:
			a.Close()
			return true, alerts
		case <-eof:
		}
		l.Close()
		if a := <-got; a != nil {
			t.Fatalf("admitted after a refusal: %v", a)
		}
		return false, alerts
	}
	pid := "pid " + strconv.Itoa(os.Getpid())
	if me != 0 {
		if admitted, alerts := try(me); !admitted || len(alerts) != 0 {
			t.Errorf("own uid: admitted %v, alerts %q", admitted, alerts)
		}
	} else if admitted, alerts := try(0); admitted || len(alerts) != 1 || !strings.Contains(alerts[0], pid+"; fluid-ng-front has uid 0") {
		t.Errorf("root: admitted %v, alerts %q", admitted, alerts)
	}
	if admitted, alerts := try(me + 1); admitted || len(alerts) != 1 ||
		!strings.Contains(alerts[0], "uid "+strconv.Itoa(int(me))+", "+pid+"; only fluid-ng-front") {
		t.Errorf("another uid: admitted %v, alerts %q", admitted, alerts)
	}
}
