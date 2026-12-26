// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

// fakeSocket stands for one socket of the gestures: each connection is counted, its request is
// read whole and sent to got, and answer gives what is written back ("" writes nothing and holds the
// connection until the test ends).
type fakeSocket struct {
	accepts atomic.Int32
	got     chan string
}

func listenGestures(t *testing.T, dir, name string, answer func(req string) string) *fakeSocket {
	t.Helper()
	ln, err := net.Listen("unix", filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() { close(done); ln.Close() })
	s := &fakeSocket{got: make(chan string, 8)}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			s.accepts.Add(1)
			go func() {
				defer conn.Close()
				var req json.RawMessage
				json.NewDecoder(conn).Decode(&req)
				s.got <- string(req)
				if a := answer(string(req)); a != "" {
					conn.Write([]byte(a + "\n"))
					return
				}
				<-done
			}()
		}
	}()
	return s
}

// shortDir gives a directory short enough for a socket's path.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "g")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

const answerOK = `{"ok":true}`

func TestGesturesRoute(t *testing.T) {
	dir := shortDir(t)
	gestes := listenGestures(t, dir, "gestes.sock", func(string) string { return `{"ok":true,"domaines":["example.org"]}` })
	relance := listenGestures(t, dir, "relance.sock", func(string) string { return answerOK })
	g := &Gestures{Dir: dir}
	ctx := context.Background()

	resp, err := g.Do(ctx, acmegestes.Request{Gesture: acmegestes.GestureDomains})
	if err != nil || len(resp.Domains) != 1 {
		t.Fatalf("domaines : %+v, %v", resp, err)
	}
	if got := <-gestes.got; got != `{"gesture":"domains"}` {
		t.Errorf("gestes.sock a reçu %s", got)
	}
	// The relance reads the gesture's name and nothing else: what else req holds stays behind.
	if _, err := g.Do(ctx, acmegestes.Request{Gesture: acmegestes.GestureReload, Names: []string{"mail.example.org"}, Days: 3}); err != nil {
		t.Fatal(err)
	}
	if got := <-relance.got; got != `{"gesture":"reload"}` {
		t.Errorf("relance.sock a reçu %s", got)
	}
	if _, err := g.Do(ctx, acmegestes.Request{Gesture: "inconnu"}); err == nil || !strings.Contains(err.Error(), "Gesture unknown to the agent") {
		t.Errorf("geste inconnu : %v", err)
	}
	if a, b := gestes.accepts.Load(), relance.accepts.Load(); a != 1 || b != 1 {
		t.Errorf("connexions : gestes %d, relance %d ; voulu 1 et 1", a, b)
	}
}

func TestGesturesRefusal(t *testing.T) {
	dir := shortDir(t)
	listenGestures(t, dir, "gestes.sock", func(string) string { return `{"ok":false,"erreur":"Refusé."}` })
	g := &Gestures{Dir: dir}
	_, err := g.Do(context.Background(), acmegestes.Request{Gesture: acmegestes.GestureState})
	var r *acmegestes.Refusal
	if !errors.As(err, &r) || r.Message != "Refusé." {
		t.Fatalf("refus : %v", err)
	}
	// A refusal is an answer: the gestures stay open.
	if _, err := g.Do(context.Background(), acmegestes.Request{Gesture: acmegestes.GestureState}); !errors.As(err, &r) {
		t.Errorf("après un refus : %v", err)
	}
	// No socket: nothing ran, the gestures stay open.
	os.Remove(filepath.Join(dir, "gestes.sock"))
	if _, err := g.Do(context.Background(), acmegestes.Request{Gesture: acmegestes.GestureState}); err == nil || errors.As(err, &r) {
		t.Errorf("sans socket : %v", err)
	}
	if !g.closedUntil.IsZero() {
		t.Errorf("gestes fermés jusqu'à %s", g.closedUntil)
	}
}

// TestGesturesOneAtATime: while a gesture is under way on one socket, none leaves on the other.
func TestGesturesOneAtATime(t *testing.T) {
	dir := shortDir(t)
	release := make(chan struct{})
	gestes := listenGestures(t, dir, "gestes.sock", func(string) string { <-release; return answerOK })
	relance := listenGestures(t, dir, "relance.sock", func(string) string { return answerOK })
	g := &Gestures{Dir: dir}

	first := make(chan error, 1)
	go func() {
		_, err := g.Do(context.Background(), acmegestes.Request{Gesture: acmegestes.GestureDeploy})
		first <- err
	}()
	<-gestes.got
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := g.Do(ctx, acmegestes.Request{Gesture: acmegestes.GestureReload})
	var ns *NotSent
	if !errors.As(err, &ns) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second geste pendant le premier : %v", err)
	}
	if n := relance.accepts.Load(); n != 0 {
		t.Errorf("la relance a reçu %d connexion(s) pendant le déploiement", n)
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if _, err := g.Do(context.Background(), acmegestes.Request{Gesture: acmegestes.GestureReload}); err != nil {
		t.Fatal(err)
	}
	if n := relance.accepts.Load(); n != 1 {
		t.Errorf("relance : %d connexion(s) ; voulu 1", n)
	}
}

// TestGesturesOutlivesRequest: a gesture sent is waited for to its end, even when the request
// that asked for it ends.
func TestGesturesOutlivesRequest(t *testing.T) {
	dir := shortDir(t)
	release := make(chan struct{})
	gestes := listenGestures(t, dir, "gestes.sock", func(string) string {
		<-release
		return `{"ok":true,"empreinte":"ab"}`
	})
	g := &Gestures{Dir: dir}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var resp acmegestes.Response
	var err error
	go func() {
		resp, err = g.Do(ctx, acmegestes.Request{Gesture: acmegestes.GestureSelf})
		close(done)
	}()
	<-gestes.got
	cancel()
	close(release)
	<-done
	if err != nil || resp.Fingerprint != "ab" {
		t.Fatalf("après la fin de la demande : %+v, %v", resp, err)
	}
	// A request already over sends nothing.
	if _, err := g.Do(ctx, acmegestes.Request{Gesture: acmegestes.GestureSelf}); !errors.Is(err, context.Canceled) {
		t.Errorf("demande finie : %v", err)
	}
	if n := gestes.accepts.Load(); n != 1 {
		t.Errorf("%d connexion(s) ; voulu 1", n)
	}
}

// TestGesturesFault: a gesture that does not answer within its wait closes the gestures until
// the ceiling of its set has passed since it was sent.
func TestGesturesFault(t *testing.T) {
	dir := shortDir(t)
	gestes := listenGestures(t, dir, "gestes.sock", func(string) string { return "" })
	relance := listenGestures(t, dir, "relance.sock", func(string) string { return answerOK })
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	g := &Gestures{
		Dir: dir,
		Now: func() time.Time { return now },
		wait: func(gesture string) (acmegestes.Set, time.Duration, bool) {
			set, _, ok := acmegestes.Wait(gesture)
			return set, 50 * time.Millisecond, ok
		},
		ceiling: func(set acmegestes.Set) time.Duration {
			if set != acmegestes.SetGestures {
				t.Errorf("plafond de %s", set)
			}
			return time.Hour
		},
	}
	_, err := g.Do(context.Background(), acmegestes.Request{Gesture: acmegestes.GestureDeploy})
	if err == nil || !strings.Contains(err.Error(), "did not answer") || !strings.Contains(err.Error(), "11:00:00 UTC") {
		t.Fatalf("sans réponse : %v", err)
	}
	now = now.Add(time.Hour - time.Second)
	_, err = g.Do(context.Background(), acmegestes.Request{Gesture: acmegestes.GestureReload})
	if err == nil || !strings.Contains(err.Error(), "No gesture before 11:00:00 UTC") || !strings.Contains(err.Error(), "\"deploy\"") {
		t.Fatalf("avant le plafond : %v", err)
	}
	if n := relance.accepts.Load(); n != 0 {
		t.Errorf("la relance a reçu %d connexion(s) avant le plafond", n)
	}
	now = now.Add(time.Second)
	if _, err := g.Do(context.Background(), acmegestes.Request{Gesture: acmegestes.GestureReload}); err != nil {
		t.Fatalf("au plafond : %v", err)
	}
	if a, b := gestes.accepts.Load(), relance.accepts.Load(); a != 1 || b != 1 {
		t.Errorf("connexions : gestes %d, relance %d ; voulu 1 et 1", a, b)
	}
}

// TestGesturesReadNotSentAgain: a connection closed without an answer once the request was read is not
// a request unread: the gesture may have run, and it is not sent again.
func TestGesturesReadNotSentAgain(t *testing.T) {
	dir := shortDir(t)
	ln, err := net.Listen("unix", filepath.Join(dir, "gestes.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var accepts atomic.Int32
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			accepts.Add(1)
			var req json.RawMessage
			json.NewDecoder(conn).Decode(&req)
			conn.Close()
		}
	}()
	g := &Gestures{Dir: dir}
	_, err = g.Do(context.Background(), acmegestes.Request{Gesture: acmegestes.GestureDeploy})
	var r *acmegestes.Refusal
	if err == nil || errors.As(err, &r) {
		t.Fatalf("sans réponse après la lecture : %v", err)
	}
	if n := accepts.Load(); n != 1 {
		t.Errorf("%d connexion(s) ; voulu 1 : le geste a pu tourner", n)
	}
	if !g.closedUntil.IsZero() {
		t.Errorf("gestes fermés jusqu'à %s", g.closedUntil)
	}
}

// TestRetryLeavesTheMargin: the requests sent again take 5 s at most of the margin of 15 s: a gesture
// sent again keeps its bound and 10 s more.
func TestRetryLeavesTheMargin(t *testing.T) {
	if acmegestes.Margin-retryFor < 10*time.Second || firstPause <= 0 || firstPause >= retryFor {
		t.Errorf("marge %s, reprises %s, première pause %s", acmegestes.Margin, retryFor, firstPause)
	}
}

// The sockets of now are used; when only those of the units of before are there, the agent goes to them, and
// when both are there, it keeps to the ones of now.
func TestGesturesSocketsOfNowAndOfBefore(t *testing.T) {
	ctx := context.Background()
	dir := shortDir(t)
	now := listenGestures(t, dir, "actions.sock", func(string) string { return `{"ok":true,"domains":["example.org"]}` })
	renewal := listenGestures(t, dir, "renewal.sock", func(string) string { return answerOK })
	g := &Gestures{Dir: dir}
	if resp, err := g.Do(ctx, acmegestes.Request{Gesture: acmegestes.GestureDomains}); err != nil || len(resp.Domains) != 1 {
		t.Fatalf("actions.sock : %+v %v", resp, err)
	}
	if _, err := g.Do(ctx, acmegestes.Request{Gesture: acmegestes.GestureReload}); err != nil {
		t.Fatalf("renewal.sock : %v", err)
	}
	if <-now.got != `{"gesture":"domains"}` || <-renewal.got != `{"gesture":"reload"}` {
		t.Error("the requests are the ones of now")
	}
	// Both: the old ones are not asked.
	before := listenGestures(t, dir, "gestes.sock", func(string) string { return `{"ok":true,"domaines":["example.net"]}` })
	if resp, err := g.Do(ctx, acmegestes.Request{Gesture: acmegestes.GestureDomains}); err != nil || resp.Domains[0] != "example.org" || before.accepts.Load() != 0 {
		t.Errorf("%+v %v, %d", resp, err, before.accepts.Load())
	}
}
