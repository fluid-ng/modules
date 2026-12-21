// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

// The ports of the restart that answer; 636 does not. LDAP answers at ldapAt alone.
var (
	restartPorts = []int{389, 7071, 7073, 8443, 7993, 7995, 7143, 7110}
	ldapAt       = netip.MustParseAddr("192.0.2.10")
	restartSteps = []string{StepAsked, StepBefore, StepRestart, StepCheck, StepDone}
	// waitingEnd: the end of the old certificate of a restart that waits, far from the guard.
	waitingEnd = time.Date(2027, 2, 1, 12, 0, 0, 0, time.UTC)
)

const restartOK = `{"ok":true,"etapes":[{"commande":"ldap restart","code":0},{"commande":"zmmailboxdctl restart","code":0}]}`

// restartAgent: an agent whose relance.sock answers redemarrer, and whose ports answer on fake
// addresses. The ports of the restart serve old, 443 serves next; after a restart that succeeds,
// they serve next, except those kept. Once redemarrer has arrived, a port that is down closes that
// many connections before TLS, or all of them for -1: mailboxd that does not listen yet.
type restartAgent struct {
	*testAgent
	relance       *fakeSocket
	ports         *fakePorts
	oldFP, nextFP string

	mu     sync.Mutex
	next   tls.Certificate
	served map[int]tls.Certificate
	// answer, when set, answers redemarrer, and the ports keep what they serve, unless moved.
	answer    string
	moved     bool
	keep      map[int]bool
	down      map[int]int
	restarted bool
	// onRestart runs when redemarrer arrives, before its answer.
	onRestart func()
	// marks: the waiting restart as the state held it when each gesture arrived.
	marks []*Restart
	at    time.Time
}

func newRestartAgent(t *testing.T, change func(*restartAgent)) *restartAgent {
	t.Helper()
	ta := newTestAgent(t, newMailboxd(t, granting(infoOK, nil)))
	old, oldFP := testCert(t, 1)
	next, nextFP := testCert(t, 2)
	ra := &restartAgent{testAgent: ta, oldFP: oldFP, nextFP: nextFP, next: next, served: map[int]tls.Certificate{443: next},
		keep: map[int]bool{}, down: map[int]int{}, at: at(2, 3, 10)}
	for _, p := range restartPorts {
		ra.served[p] = old
	}
	if change != nil {
		change(ra)
	}
	direct := func(c *tls.Certificate) server { return script(t, c) }
	srv := map[netip.AddrPort]server{
		netip.AddrPortFrom(ldapAt, 389): ra.serve(389, func(c *tls.Certificate) server { return ldapServer(c, ldapOK) }),
		hp("127.0.0.1:7143"): ra.serve(7143, func(c *tls.Certificate) server {
			return script(t, c, "* OK prêt\r\n", "<a1 STARTTLS", "a1 OK\r\n")
		}),
		hp("127.0.0.1:7110"): ra.serve(7110, func(c *tls.Certificate) server { return script(t, c, "+OK prêt\r\n", "<STLS", "+OK\r\n") }),
	}
	for _, p := range []int{443, 7071, 7073, 8443, 7993, 7995} {
		srv[netip.AddrPortFrom(loopback, uint16(p))] = ra.serve(p, direct)
	}
	ra.ports = &fakePorts{servers: srv}
	ra.Ports = &Prober{ServerName: "mail.example.org", Dial: ra.ports.dial, Timeout: 2 * time.Second}
	// The loopback first: LDAP is not there, and is found at the next address.
	ra.locals = func() ([]netip.Addr, error) { return []netip.Addr{loopback, ldapAt}, nil }
	ra.now = func() time.Time {
		ra.mu.Lock()
		defer ra.mu.Unlock()
		return ra.at
	}
	dir := shortDir(t)
	ra.relance = listenGestures(t, dir, "relance.sock", ra.restart)
	ra.Gestures = &Gestures{Dir: dir}
	return ra
}

func (ra *restartAgent) serve(port int, speak func(*tls.Certificate) server) server {
	return func(c net.Conn) {
		ra.mu.Lock()
		cert := ra.served[port]
		down := ra.restarted && ra.down[port] != 0
		if down && ra.down[port] > 0 {
			ra.down[port]--
		}
		ra.mu.Unlock()
		if down {
			return // closed before TLS: no certificate
		}
		speak(&cert)(c)
	}
}

// restart is the fake relance.sock.
func (ra *restartAgent) restart(string) string {
	if ra.onRestart != nil {
		ra.onRestart()
	}
	st, err := ra.Store.Load()
	ra.mu.Lock()
	defer ra.mu.Unlock()
	if err == nil {
		ra.marks = append(ra.marks, st.Restart)
	} else {
		ra.marks = append(ra.marks, nil)
	}
	ra.restarted = true
	if ra.answer != "" && !ra.moved {
		return ra.answer
	}
	for _, p := range restartPorts {
		if !ra.keep[p] {
			ra.served[p] = ra.next
		}
	}
	if ra.answer != "" {
		return ra.answer
	}
	return restartOK
}

func (ra *restartAgent) gestures() []*Restart {
	ra.mu.Lock()
	defer ra.mu.Unlock()
	return slices.Clone(ra.marks)
}

func (ra *restartAgent) setClock(t time.Time) {
	ra.mu.Lock()
	ra.at = t
	ra.mu.Unlock()
}

// waiting leaves r waiting; nil is the restart of a deployment of next, on the 1st at noon.
func (ra *restartAgent) waiting(t *testing.T, r *Restart) {
	t.Helper()
	if r == nil {
		r = &Restart{Since: at(1, 12, 0), Expires: waitingEnd, Cert: ra.nextFP}
	}
	st := ra.loadState(t)
	st.Restart = r
	if err := ra.Store.Save(st); err != nil {
		t.Fatal(err)
	}
}

func (ra *restartAgent) loadState(t *testing.T) State {
	t.Helper()
	st, err := ra.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func (ra *restartAgent) restartLines(t *testing.T) []Event {
	t.Helper()
	var out []Event
	for _, e := range ra.lines(t) {
		if e.Action == ActionRestart {
			out = append(out, e)
		}
	}
	return out
}

// checkedPort: what the last check gave for port.
func checkedPort(op *Operation, port int) (Checked, bool) {
	for _, c := range op.Ports {
		if c.Port == port {
			return c, true
		}
	}
	return Checked{}, false
}

// The window: the restart is marked before the gesture, run, checked on each port, and cleared.
// Its lines name no administrator. A second turn in the same window finds nothing waiting.
func TestTimerWindow(t *testing.T) {
	ra := newRestartAgent(t, nil)
	ra.waiting(t, nil)
	ra.wake(context.Background())

	lines := ra.restartLines(t)
	if got := steps(lines); !slices.Equal(got, restartSteps) {
		t.Fatalf("étapes : %v", got)
	}
	for i, e := range lines {
		if e.Admin != nil || e.Command != lines[0].Command || !commandID.MatchString(e.Command) ||
			i > 0 && (e.Result != ResultOK || e.Cert != ra.nextFP) {
			t.Errorf("ligne %d : %+v", i, e)
		}
	}
	if want := "in the window of 2026-12-02 at 03:00; the certificate LDAP and mailboxd still serve ends on " +
		day(waitingEnd.In(cet)); lines[0].Detail != want {
		t.Errorf("demande : %q", lines[0].Detail)
	}
	if !strings.Contains(lines[1].Detail, "389 "+ra.oldFP) || strings.Contains(lines[1].Detail, "attendu") {
		t.Errorf("avant : %q", lines[1].Detail)
	}
	if lines[2].Detail != "ldap restart: 0; zmmailboxdctl restart: 0" {
		t.Errorf("redémarrage : %q", lines[2].Detail)
	}
	if lines[4].Detail != "LDAP and mailboxd serve the expected certificate; the pending restart is cleared" {
		t.Errorf("fin : %q", lines[4].Detail)
	}
	if marks := ra.gestures(); len(marks) != 1 || marks[0] == nil || !marks[0].Tried.Equal(at(2, 3, 0)) || marks[0].Forced {
		t.Errorf("marqué avant le geste : %+v", marks)
	}
	if r := ra.loadState(t).Restart; r != nil {
		t.Errorf("toujours en attente : %+v", r)
	}
	op := ra.lastOperation()
	if op == nil || op.Action != ActionRestart || op.Command != lines[0].Command || op.Result != ResultOK || op.Step != StepCheck ||
		op.Cert != ra.nextFP || op.Ended.IsZero() || len(op.Ports) != len(AfterRestart) {
		t.Fatalf("opération : %+v", op)
	}
	for _, p := range AfterRestart {
		c, _ := checkedPort(op, p.Port)
		if p.Port == 636 && (!c.Skipped || c.OK) || p.Port != 636 && (!c.OK || c.Skipped) {
			t.Errorf("port %d : %+v", p.Port, c)
		}
	}
	b, err := json.Marshal(op)
	if err != nil || strings.Contains(string(b), `"environnement"`) || strings.Contains(string(b), `"noms"`) {
		t.Errorf("opération en JSON : %s %v", b, err)
	}

	ra.wake(context.Background())
	if n := len(ra.restartLines(t)); n != len(restartSteps) || len(ra.gestures()) != 1 {
		t.Errorf("second tour : %d lignes, %d gestes", n, len(ra.gestures()))
	}
	if !ra.act.TryLock() {
		t.Fatal("verrou gardé")
	}
	ra.act.Unlock()
}

// Outside the window, far from the expiry, nothing; with the lock held, nothing is marked, and the
// next turn runs it.
func TestTimerWaits(t *testing.T) {
	ra := newRestartAgent(t, nil)
	ra.waiting(t, nil)
	ra.setClock(at(2, 12, 0))
	ra.wake(context.Background())
	if n := len(ra.lines(t)); n != 0 || len(ra.gestures()) != 0 || !ra.loadState(t).Restart.Tried.IsZero() {
		t.Errorf("hors de la fenêtre : %d lignes, %d gestes", n, len(ra.gestures()))
	}

	ra.setClock(at(2, 3, 30))
	ra.act.Lock()
	ra.wake(context.Background())
	ra.act.Unlock()
	if n := len(ra.lines(t)); n != 0 || len(ra.gestures()) != 0 || !ra.loadState(t).Restart.Tried.IsZero() {
		t.Errorf("verrou pris : %d lignes, %d gestes", n, len(ra.gestures()))
	}
	ra.wake(context.Background())
	if len(ra.gestures()) != 1 || ra.loadState(t).Restart != nil {
		t.Errorf("après le verrou : %d gestes", len(ra.gestures()))
	}

	// The timer's life ended, or the agent stopped: no line, no gesture, and the state is not even
	// rewritten (Save renames a new file over it).
	for _, stopped := range []bool{false, true} {
		ra = newRestartAgent(t, nil)
		ra.waiting(t, nil)
		p := filepath.Join(ra.state, stateFile)
		was, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		if stopped {
			ra.stopped.Store(true)
		} else {
			cancel()
		}
		ra.wake(ctx)
		cancel()
		now, err := os.Stat(p)
		if err != nil || !os.SameFile(was, now) || len(ra.lines(t)) != 0 || len(ra.gestures()) != 0 {
			t.Errorf("arrêté %v : état réécrit %v, %d lignes, %d gestes (%v)", stopped, err == nil && !os.SameFile(was, now),
				len(ra.lines(t)), len(ra.gestures()), err)
		}
	}
}

// Within 24 h of the expiry, outside the window: the alert of the window missed, then the forced
// restart, a decision taken alone, marked before the gesture.
func TestTimerForced(t *testing.T) {
	ra := newRestartAgent(t, nil)
	expires := at(3, 6, 0)
	ra.waiting(t, &Restart{Since: at(1, 12, 0), Expires: expires, Cert: ra.nextFP})
	ra.setClock(at(2, 12, 0))
	ra.wake(context.Background())

	lines := ra.restartLines(t)
	if got := steps(lines); !slices.Equal(got, append([]string{StepAlert}, restartSteps...)) {
		t.Fatalf("étapes : %v", got)
	}
	if e := lines[0]; e.Result != ResultError || e.Code != ReasonExpiry || e.Admin != nil || !commandID.MatchString(e.Command) ||
		e.Command == lines[1].Command || e.Detail != "The restart of LDAP and mailboxd did not happen in the window of "+
		"2026-12-02 at 03:00. The certificate they still serve expires on 2026-12-03 at 06:00." {
		t.Errorf("alerte : %+v", e)
	}
	if want := "outside the window, decision taken alone (§ 7): the certificate LDAP and mailboxd still serve ends on " +
		"2026-12-03 at 06:00, in less than 24 h"; lines[1].Detail != want {
		t.Errorf("demande : %q", lines[1].Detail)
	}
	if marks := ra.gestures(); len(marks) != 1 || marks[0] == nil || !marks[0].Forced || !marks[0].Tried.IsZero() ||
		!marks[0].Missed.Equal(at(2, 3, 0)) {
		t.Errorf("marqué avant le geste : %+v", marks)
	}
	if r := ra.loadState(t).Restart; r != nil || lines[len(lines)-1].Result != ResultOK {
		t.Errorf("après : %+v", r)
	}
}

// Within 3 days of the expiry, a window missed is an alert, said once.
func TestTimerAlertOnce(t *testing.T) {
	ra := newRestartAgent(t, nil)
	ra.waiting(t, &Restart{Since: at(1, 12, 0), Expires: at(4, 12, 0), Cert: ra.nextFP})
	ra.setClock(at(2, 12, 0))
	for range 3 {
		ra.wake(context.Background())
	}
	lines := ra.restartLines(t)
	if len(lines) != 1 || lines[0].Step != StepAlert || lines[0].Code != ReasonExpiry || len(ra.gestures()) != 0 {
		t.Fatalf("lignes : %+v", lines)
	}
	if r := ra.loadState(t).Restart; r == nil || !r.Missed.Equal(at(2, 3, 0)) || r.Forced || !r.Tried.IsZero() {
		t.Errorf("état : %+v", r)
	}

	// The alert that does not write: nothing is marked, and the agent stops.
	ra = newRestartAgent(t, nil)
	ra.waiting(t, &Restart{Since: at(1, 12, 0), Expires: at(3, 6, 0), Cert: ra.nextFP})
	ra.setClock(at(2, 12, 0))
	ra.Journal.Close()
	ra.wake(context.Background())
	if r := ra.loadState(t).Restart; r == nil || !r.Missed.IsZero() || r.Forced || len(ra.gestures()) != 0 || len(ra.stopCalls()) != 1 {
		t.Errorf("alerte non écrite : %+v", r)
	}
}

// The state that does not write: nothing runs, and each alert is said once while it lasts. Once it
// writes, the restart runs, and the alerts are forgotten.
func TestTimerStateFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root écrit dans un répertoire en 0500")
	}
	ra := newRestartAgent(t, nil)
	ra.waiting(t, &Restart{Since: at(1, 12, 0), Expires: at(4, 12, 0), Cert: ra.nextFP})
	ra.setClock(at(3, 3, 10))
	if err := os.Chmod(ra.state, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ra.state, 0o700) })
	for range 3 {
		ra.wake(context.Background())
	}
	lines := ra.restartLines(t)
	if len(lines) != 2 || lines[0].Code != ReasonExpiry || lines[1].Code != ReasonState || lines[1].Step != StepAlert ||
		!strings.HasPrefix(lines[1].Detail, "The restart timer does not write the state: nothing is started: ") ||
		len(ra.gestures()) != 0 {
		t.Fatalf("lignes : %+v", lines)
	}
	if r := ra.loadState(t).Restart; !r.Tried.IsZero() || !r.Missed.IsZero() {
		t.Errorf("état : %+v", r)
	}

	if err := os.Chmod(ra.state, 0o700); err != nil {
		t.Fatal(err)
	}
	ra.wake(context.Background())
	lines = ra.restartLines(t)
	if got := steps(lines[2:]); !slices.Equal(got, restartSteps) || len(ra.gestures()) != 1 || len(ra.said) != 0 {
		t.Errorf("état réparé : %v, dit %v", got, ra.said)
	}

	// The state that does not read: an alert, once.
	ra = newRestartAgent(t, nil)
	if err := os.WriteFile(filepath.Join(ra.state, stateFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		ra.wake(context.Background())
	}
	if lines := ra.restartLines(t); len(lines) != 1 || lines[0].Code != ReasonState ||
		!strings.HasPrefix(lines[0].Detail, "The restart timer does not read the state: ") {
		t.Errorf("état illisible : %+v", lines)
	}
}

// A gesture that fails, or a port that serves the old certificate: the restart waits still, with
// its try counted, and the same window does not take it again.
func TestTimerNotDone(t *testing.T) {
	failedAnswer := `{"ok":false,"erreur":"The restart stopped at \"zmmailboxdctl restart\" (code 1).",` +
		`"etapes":[{"commande":"ldap restart","code":0},{"commande":"zmmailboxdctl restart","code":1}],` +
		`"demons":[{"nom":"ldap","en_marche":true},{"nom":"mailboxd","en_marche":false}]}`
	for _, c := range []struct {
		name   string
		set    func(*restartAgent)
		step   int // the line in error
		reason string
		msg    string
	}{
		{"geste", func(ra *restartAgent) { ra.answer = failedAnswer }, 2, ReasonGestures,
			"The restart stopped at \"zmmailboxdctl restart\" (code 1).; ldap running; mailboxd not running"},
		// mailboxd does not come back on 7071 for as long as the check reads: the next window may
		// change that. A port that answers with another certificate is TestTimerOtherCertificate.
		// The span holds two readings and more, even under -race, where the first outlasted 100 ms.
		{"port muet", func(ra *restartAgent) {
			ra.down[7071] = -1
			ra.checkPace, ra.checkSpan = 10*time.Millisecond, 2*time.Second
		}, 3, ReasonCheck, "ports 7071 do not serve the expected certificate"},
		// The gesture stopped and mailboxd does not answer: one reading, since it may not run, though
		// the span would hold more.
		{"geste, port muet", func(ra *restartAgent) {
			ra.answer = failedAnswer
			ra.down[7071] = -1
			ra.checkPace, ra.checkSpan = 10*time.Millisecond, 2*time.Second
		}, 2, ReasonGestures, "The restart stopped at \"zmmailboxdctl restart\" (code 1).; ldap running; mailboxd not running"},
		// The ports serve the new one, but the gesture stopped: it is not done.
		{"geste, ports servis", func(ra *restartAgent) { ra.answer, ra.moved = failedAnswer, true }, 2, ReasonGestures,
			"The restart stopped at \"zmmailboxdctl restart\" (code 1).; ldap running; mailboxd not running"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ra := newRestartAgent(t, c.set)
			ra.waiting(t, nil)
			ra.wake(context.Background())
			lines := ra.restartLines(t)
			if got := steps(lines); !slices.Equal(got, restartSteps) {
				t.Fatalf("étapes : %v", got)
			}
			if e := lines[c.step]; e.Result != ResultError || e.Code != c.reason || !strings.HasSuffix(e.Detail, c.msg) {
				t.Errorf("ligne en erreur : %+v", e)
			}
			if c.name == "port muet" && !strings.Contains(lines[3].Detail, "; ports read ") {
				t.Errorf("vérification lue une fois : %q", lines[3].Detail)
			}
			if c.name == "geste, port muet" && strings.Contains(lines[3].Detail, "; ports read ") {
				t.Errorf("vérification relue après un geste en échec : %q", lines[3].Detail)
			}
			if c.name == "geste" && !strings.HasSuffix(lines[3].Detail, ": ports 389, 7071, 7073, 8443, 7993, 7995, 7143, "+
				"7110 do not serve the expected certificate") {
				t.Errorf("vérification : %q", lines[3].Detail)
			}
			if e := lines[4]; e.Result != ResultError || e.Code != c.reason ||
				e.Detail != "the restart stays pending: the next window takes it up: "+c.msg {
				t.Errorf("fin : %+v", e)
			}
			if op := ra.lastOperation(); op.Result != ResultError || op.Reason != c.reason || op.Message != c.msg {
				t.Errorf("opération : %+v", op)
			}
			if r := ra.loadState(t).Restart; r == nil || !r.Tried.Equal(at(2, 3, 0)) || r.Cert != ra.nextFP {
				t.Errorf("état : %+v", r)
			}
			ra.setClock(at(2, 3, 40))
			ra.wake(context.Background())
			if len(ra.gestures()) != 1 {
				t.Errorf("second essai dans la fenêtre : %d gestes", len(ra.gestures()))
			}
		})
	}
}

// mailboxdPorts: the ports of the restart that mailboxd serves.
var mailboxdPorts = []int{7071, 7073, 8443, 7993, 7995, 7143, 7110}

// TestTimerWaitsForMailboxd: when the gesture answers, mailboxd does not listen yet, and its ports
// give no certificate at the first reading. The agent reads them again until they answer: the
// restart is done, and nothing waits after.
func TestTimerWaitsForMailboxd(t *testing.T) {
	ra := newRestartAgent(t, func(ra *restartAgent) {
		for _, p := range mailboxdPorts {
			ra.down[p] = 1
		}
		ra.checkPace = 10 * time.Millisecond
	})
	ra.waiting(t, nil)
	ra.wake(context.Background())
	lines := ra.restartLines(t)
	if got := steps(lines); !slices.Equal(got, restartSteps) {
		t.Fatalf("étapes : %v", got)
	}
	if e := lines[3]; e.Result != ResultOK || !strings.HasSuffix(e.Detail, "; ports read 2 times") {
		t.Errorf("vérification : %+v", e)
	}
	if e := lines[4]; e.Result != ResultOK || e.Detail != "LDAP and mailboxd serve the expected certificate; the pending restart is cleared" {
		t.Errorf("fin : %+v", e)
	}
	if r := ra.loadState(t).Restart; r != nil {
		t.Errorf("toujours en attente : %+v", r)
	}
	for _, p := range mailboxdPorts {
		if c, _ := checkedPort(ra.lastOperation(), p); !c.OK {
			t.Errorf("port %d : %+v", p, c)
		}
	}
}

// TestTimerOtherCertificate: after the restart, a port answers with another certificate than the
// one deployed last, alone or beside a port that does not answer. A new restart would not change
// what it serves: the check says so, the restart waits no more, and the next window runs nothing.
func TestTimerOtherCertificate(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(*restartAgent)
		msg  string
	}{
		{"seul", func(ra *restartAgent) { ra.keep[7993] = true }, "ports 7993 do not serve the expected certificate"},
		{"avec un port muet", func(ra *restartAgent) {
			ra.keep[7993] = true
			ra.down[7071] = -1
			ra.checkPace, ra.checkSpan = 10*time.Millisecond, 100*time.Millisecond
		}, "ports 7071, 7993 do not serve the expected certificate"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ra := newRestartAgent(t, c.set)
			ra.waiting(t, nil)
			ra.wake(context.Background())
			lines := ra.restartLines(t)
			if got := steps(lines); !slices.Equal(got, restartSteps) {
				t.Fatalf("étapes : %v", got)
			}
			if e := lines[3]; e.Result != ResultError || e.Code != ReasonCheck || !strings.HasSuffix(e.Detail, ": "+c.msg) ||
				!strings.Contains(e.Detail, "7993 serves "+ra.oldFP) {
				t.Errorf("vérification : %+v", e)
			}
			want := "the pending restart is cleared: ports 7993 serve another certificate than the deployed one, and " +
				"a new restart would change nothing: " + c.msg
			if e := lines[4]; e.Result != ResultError || e.Code != ReasonCheck || e.Detail != want {
				t.Errorf("fin : %+v", e)
			}
			if r := ra.loadState(t).Restart; r != nil {
				t.Errorf("toujours en attente : %+v", r)
			}
			ra.setClock(at(3, 3, 10))
			ra.wake(context.Background())
			if len(ra.gestures()) != 1 {
				t.Errorf("la fenêtre suivante : %d gestes", len(ra.gestures()))
			}
		})
	}
}

// A restart left by an agent before the expected certificate was kept: what 443 serves is
// expected. When 443 serves nothing, nothing is compared, and the restart waits still.
func TestTimerWithoutCert(t *testing.T) {
	ra := newRestartAgent(t, nil)
	ra.waiting(t, &Restart{Since: at(1, 12, 0), Expires: waitingEnd})
	ra.wake(context.Background())
	lines := ra.restartLines(t)
	if !strings.HasSuffix(lines[1].Detail, "; expected: what 443 serves") || lines[1].Cert != ra.nextFP ||
		lines[4].Result != ResultOK || ra.loadState(t).Restart != nil || ra.lastOperation().Cert != ra.nextFP {
		t.Errorf("lignes : %+v", lines)
	}

	ra = newRestartAgent(t, nil)
	delete(ra.ports.servers, hp("127.0.0.1:443"))
	ra.waiting(t, &Restart{Since: at(1, 12, 0), Expires: waitingEnd})
	ra.wake(context.Background())
	lines = ra.restartLines(t)
	if !strings.HasSuffix(lines[1].Detail, "; 443 serves no certificate (cannot connect to 127.0.0.1:443: "+
		"connection refused): nothing will be compared") || lines[1].Cert != "" {
		t.Errorf("avant : %+v", lines[1])
	}
	msg := "nothing is compared: 443 served no certificate before the restart"
	if e := lines[3]; e.Result != ResultError || e.Code != ReasonCheck || !strings.HasSuffix(e.Detail, ": "+msg) {
		t.Errorf("vérification : %+v", e)
	}
	if r := ra.loadState(t).Restart; r == nil || len(ra.gestures()) != 1 || ra.lastOperation().Message != msg {
		t.Errorf("état : %+v", r)
	}
}

// The machine's addresses read at each restart: LDAP at one of them only. When they do not read,
// the gesture runs, and LDAP is said not checked; the restart is cleared all the same.
func TestTimerLDAP(t *testing.T) {
	ra := newRestartAgent(t, nil)
	calls := 0
	ra.locals = func() ([]netip.Addr, error) {
		calls++
		if calls == 1 {
			return []netip.Addr{loopback}, nil
		}
		return []netip.Addr{ldapAt}, nil
	}
	ra.waiting(t, nil)
	ra.Ports.Local = []netip.Addr{ldapAt}
	if w := ra.do("POST", "/redemarrer", "jeton-essai", "{}"); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	ra.Wait()
	// The first read did not hold LDAP's address; the Prober of the agent is not changed.
	if c, _ := checkedPort(ra.lastOperation(), 389); !c.Skipped || ra.Ports.Local[0] != ldapAt || len(ra.Ports.Local) != 1 {
		t.Errorf("389 : %+v", c)
	}
	ra.waiting(t, nil)
	ra.wake(context.Background())
	if c, _ := checkedPort(ra.lastOperation(), 389); !c.OK || calls != 2 {
		t.Errorf("389 au second : %+v, %d lectures", c, calls)
	}

	ra = newRestartAgent(t, nil)
	ra.locals = func() ([]netip.Addr, error) { return []netip.Addr{loopback}, errors.New("netlink refusé") }
	ra.waiting(t, nil)
	ra.wake(context.Background())
	lines := ra.restartLines(t)
	if got := steps(lines); !slices.Equal(got, restartSteps) || len(ra.gestures()) != 1 {
		t.Fatalf("étapes : %v", got)
	}
	if !strings.HasSuffix(lines[1].Detail, "; the machine's addresses cannot be read, LDAP is not read: netlink refusé") ||
		!strings.Contains(lines[1].Detail, "389 without a certificate (no address of the machine to reach LDAP at)") {
		t.Errorf("avant : %q", lines[1].Detail)
	}
	msg := "LDAP is not checked: 389 gave no certificate before the restart"
	if e := lines[3]; e.Result != ResultError || e.Code != ReasonCheck || !strings.HasSuffix(e.Detail, ": "+msg) {
		t.Errorf("vérification : %+v", e)
	}
	if e := lines[4]; e.Result != ResultError || e.Detail != "the pending restart is cleared: a new attempt would cut "+
		"mailboxd without reading LDAP better: "+msg {
		t.Errorf("fin : %+v", e)
	}
	if r := ra.loadState(t).Restart; r != nil {
		t.Errorf("toujours en attente : %+v", r)
	}
}

// The journal that closes at each line: the restart stops there, and so does the agent. Before
// the gesture, its try is given back; after, it stays counted.
func TestTimerJournalFails(t *testing.T) {
	for _, c := range []struct {
		k        int // the lines of the restart written before the failure
		gestures int
		marked   bool   // the try stays counted
		waiting  bool   // the restart still waits
		step     string // the step of the operation, once ended
	}{
		{0, 0, false, true, ""},
		{1, 0, false, true, StepBefore},
		{2, 1, true, true, StepRestart},
		{3, 1, true, true, StepCheck},
		{4, 1, true, false, StepCheck},
	} {
		t.Run(fmt.Sprint(c.k), func(t *testing.T) {
			ra := newRestartAgent(t, nil)
			ra.waiting(t, nil)
			ra.Journal.Close()
			if c.k > 0 {
				h := &closeAfter{k: c.k, action: ActionRestart}
				j, err := OpenJournal(ra.journal, slog.New(h), nil)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { j.Close() })
				h.j, ra.Journal = j, j
			}
			ra.wake(context.Background())
			if n := len(ra.restartLines(t)); n != c.k || len(ra.gestures()) != c.gestures || len(ra.stopCalls()) != 1 {
				t.Errorf("lignes %d, gestes %d, arrêts %d", n, len(ra.gestures()), len(ra.stopCalls()))
			}
			r := ra.loadState(t).Restart
			if (r != nil) != c.waiting || r != nil && r.Tried.Equal(at(2, 3, 0)) != c.marked {
				t.Errorf("état : %+v", r)
			}
			if c.k > 0 {
				if op := ra.lastOperation(); op.Result != ResultError || op.Reason != ReasonJournal || op.Step != c.step {
					t.Errorf("opération : %+v", op)
				}
			}
		})
	}
}

// The agent stops before the gesture: it does not leave, and the try is given back, that of the
// window as that of the guard.
func TestTimerStops(t *testing.T) {
	for _, forced := range []bool{false, true} {
		ra := newRestartAgent(t, nil)
		ra.waiting(t, nil)
		if forced {
			ra.waiting(t, &Restart{Since: at(1, 12, 0), Expires: at(3, 6, 0), Cert: ra.nextFP, Missed: at(2, 3, 0)})
			ra.setClock(at(2, 12, 0))
		}
		ctx, cancel := context.WithCancel(context.Background())
		ra.locals = func() ([]netip.Addr, error) {
			cancel()
			return []netip.Addr{ldapAt}, nil
		}
		ra.wake(ctx)
		lines := ra.restartLines(t)
		if got := steps(lines); !slices.Equal(got, []string{StepAsked, StepBefore, StepRestart, StepDone}) || len(ra.gestures()) != 0 {
			t.Fatalf("forcé %v : étapes %v, %d gestes", forced, got, len(ra.gestures()))
		}
		if e := lines[2]; e.Result != ResultError || e.Code != ReasonGestures || !strings.Contains(e.Detail, "did not leave") {
			t.Errorf("redémarrage : %+v", e)
		}
		if e := lines[3]; e.Result != ResultError || !strings.HasPrefix(e.Detail, "the gesture did not leave: the attempt is not counted: ") {
			t.Errorf("fin : %+v", e)
		}
		if r := ra.loadState(t).Restart; r == nil || !r.Tried.IsZero() || r.Forced {
			t.Errorf("forcé %v : état %+v", forced, r)
		}
	}
}

// The agent stops once the gesture has left: the check and the fin line go to their end.
func TestTimerStopsAfterGesture(t *testing.T) {
	ra := newRestartAgent(t, nil)
	ra.waiting(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	ra.onRestart = cancel
	ra.wake(ctx)
	lines := ra.restartLines(t)
	if got := steps(lines); !slices.Equal(got, restartSteps) || lines[4].Result != ResultOK || ra.loadState(t).Restart != nil {
		t.Errorf("étapes : %v, fin %+v", got, lines[len(lines)-1])
	}
}

// The restart done, and the state that does not write: it waits still, and the fin line says so.
func TestTimerClearFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root écrit dans un répertoire en 0500")
	}
	ra := newRestartAgent(t, nil)
	ra.waiting(t, nil)
	t.Cleanup(func() { _ = os.Chmod(ra.state, 0o700) })
	ra.onRestart = func() { _ = os.Chmod(ra.state, 0o500) }
	ra.wake(context.Background())
	lines := ra.restartLines(t)
	if e := lines[len(lines)-1]; e.Step != StepDone || e.Result != ResultError || e.Code != ReasonState ||
		!strings.HasPrefix(e.Detail, "the restart is done, but the state is not written: it stays pending") {
		t.Errorf("fin : %+v", e)
	}
	if r := ra.loadState(t).Restart; r == nil || !r.Tried.Equal(at(2, 3, 0)) {
		t.Errorf("état : %+v", r)
	}
}

// The defaults: a minute, the clock of the server, and the addresses of the machine.
func TestTimerDefaults(t *testing.T) {
	a := &Agent{}
	if a.every() != time.Minute || time.Since(a.clock()).Abs() > time.Minute {
		t.Errorf("pas %v, horloge %v", a.every(), a.clock())
	}
	got, err := a.localAddrs()
	want, werr := LocalAddrs()
	if !slices.Equal(got, want) || (err == nil) != (werr == nil) {
		t.Errorf("%v %v, voulu %v %v", got, err, want, werr)
	}
}

// Watch runs the timer until its context ends; Wait returns after it.
func TestWatch(t *testing.T) {
	ra := newRestartAgent(t, nil)
	ra.waiting(t, nil)
	ra.tick = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	ra.Watch(ctx)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if op := ra.lastOperation(); op != nil && !op.Ended.IsZero() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("la minuterie n'a rien lancé")
		}
		time.Sleep(5 * time.Millisecond)
	}
	ra.waiting(t, nil)
	ra.setClock(at(3, 3, 5))
	for len(ra.gestures()) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("la minuterie ne s'est pas réveillée")
		}
		time.Sleep(5 * time.Millisecond)
	}
	done := make(chan struct{})
	go func() {
		ra.Wait()
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("Wait rend la main pendant que la minuterie tourne")
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Wait ne rend pas la main")
	}
}

// "Maintenant": with the rights to act and {}, under the lock, 202 and the operation. It marks
// neither the try of the window nor that of the guard. 7071 does not come back: the restart waits
// still.
func TestRestartNow(t *testing.T) {
	ra := newRestartAgent(t, func(ra *restartAgent) {
		ra.down[7071] = -1
		ra.checkPace, ra.checkSpan = 10*time.Millisecond, 100*time.Millisecond
	})
	ra.setClock(at(2, 12, 0))
	ra.waiting(t, nil)
	w := ra.do("POST", "/redemarrer", "jeton-essai", "{}")
	if w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var op Operation
	if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil || op.Action != ActionRestart || op.Step != StepBefore ||
		op.Command != w.Header().Get(CommandHeader) || op.Cert != ra.nextFP {
		t.Fatalf("opération %+v %v", op, err)
	}
	ra.Wait()
	lines := ra.restartLines(t)
	if got := steps(lines); !slices.Equal(got, restartSteps) {
		t.Fatalf("étapes : %v", got)
	}
	for _, e := range lines {
		if e.Admin == nil || e.Admin.ID != adminID || e.Command != op.Command {
			t.Errorf("ligne : %+v", e)
		}
	}
	if lines[0].Detail != "\"Now\", at the console's request" {
		t.Errorf("demande : %q", lines[0].Detail)
	}
	if r := ra.loadState(t).Restart; r == nil || !r.Tried.IsZero() || r.Forced {
		t.Errorf("état : %+v", r)
	}

	// A port that answers with another certificate: as in the window, the restart waits no more.
	ra = newRestartAgent(t, func(ra *restartAgent) { ra.keep[7993] = true })
	ra.setClock(at(2, 12, 0))
	ra.waiting(t, nil)
	if w := ra.do("POST", "/redemarrer", "jeton-essai", "{}"); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	ra.Wait()
	lines = ra.restartLines(t)
	if e := lines[len(lines)-1]; e.Result != ResultError || !strings.HasPrefix(e.Detail, "the pending restart is cleared: "+
		"ports 7993 serve another certificate") {
		t.Errorf("fin : %+v", e)
	}
	if r := ra.loadState(t).Restart; r != nil {
		t.Errorf("toujours en attente : %+v", r)
	}

	// Without a restart waiting: what 443 serves is expected, and nothing waits after.
	ra = newRestartAgent(t, nil)
	if w := ra.do("POST", "/redemarrer", "jeton-essai", "{}"); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	ra.Wait()
	lines = ra.restartLines(t)
	if e := lines[len(lines)-1]; e.Result != ResultOK || e.Detail != "LDAP and mailboxd serve the expected certificate" ||
		e.Cert != ra.nextFP || ra.stateWritten(t) {
		t.Errorf("fin : %+v", e)
	}
}

func TestRestartNowRefusals(t *testing.T) {
	ra := newRestartAgent(t, nil)
	m := newMailboxd(t, granting(infoOK, map[string]string{RightInstall: `{"Body":{"CheckRightResponse":{"allow":false}}}`}))
	ra.Rights = m.rights(t)
	if w := ra.do("POST", "/redemarrer", "jeton-essai", "{}"); w.Code != http.StatusForbidden || refusalOf(t, w).Right != RightInstall {
		t.Errorf("droit : %d %s", w.Code, w.Body)
	}

	ra = newRestartAgent(t, nil)
	for _, body := range []string{"", `{"maintenant":true}`, "{}{}"} {
		if w := ra.do("POST", "/redemarrer", "jeton-essai", body); w.Code != http.StatusBadRequest || refusalOf(t, w).Reason != ReasonRequest {
			t.Errorf("%q : %d %s", body, w.Code, w.Body)
		}
	}
	if w := ra.do("GET", "/redemarrer", "jeton-essai", ""); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET : %d", w.Code)
	}
	ra.act.Lock()
	w := ra.do("POST", "/redemarrer", "jeton-essai", "{}")
	ra.act.Unlock()
	if w.Code != http.StatusConflict || refusalOf(t, w).Reason != ReasonBusy {
		t.Errorf("occupé : %d %s", w.Code, w.Body)
	}
	if n := len(ra.restartLines(t)); n != 0 || len(ra.gestures()) != 0 || ra.lastOperation() != nil {
		t.Errorf("%d lignes, %d gestes", n, len(ra.gestures()))
	}

	// The state that does not read: its fin line, 500, and nothing sent.
	if err := os.WriteFile(filepath.Join(ra.state, stateFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	w = ra.do("POST", "/redemarrer", "jeton-essai", "{}")
	ra.Wait()
	lines := ra.restartLines(t)
	if w.Code != http.StatusInternalServerError || refusalOf(t, w).Reason != ReasonState || !slices.Equal(steps(lines),
		[]string{StepAsked, StepDone}) || lines[1].Result != ResultError || lines[1].Code != ReasonState || len(ra.gestures()) != 0 {
		t.Errorf("état illisible : %d %s, %+v", w.Code, w.Body, lines)
	}

	// The journal closed: nothing is done.
	ra = newRestartAgent(t, nil)
	ra.Journal.Close()
	if w := ra.do("POST", "/redemarrer", "jeton-essai", "{}"); w.Code != http.StatusServiceUnavailable ||
		refusalOf(t, w).Message != errNothingDone.Error() || len(ra.gestures()) != 0 {
		t.Errorf("journal : %d %s", w.Code, w.Body)
	}
}

// TestRestartStopBound: once redemarrer left, the check and the fin line go to their end while the
// agent stops: the gesture's wait, then readings for restartFor at most, the last of which may take
// probeTimeout per port. The agent's unit waits longer at its stop.
func TestRestartStopBound(t *testing.T) {
	_, gesture, ok := acmegestes.Wait(acmegestes.GestureRestart)
	if !ok {
		t.Fatal("redemarrer sans attente")
	}
	worst := gesture + restartFor + time.Duration(len(AfterRestart))*probeTimeout
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "admin", "paquet", "racine", "usr", "lib", "systemd", "system",
		"fluid-ng-admin-acme.service"))
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("la recette du paquet n'est pas dans cet arbre : l'essai saute")
	}
	if err != nil {
		t.Fatal(err)
	}
	var stop []time.Duration
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "TimeoutStopSec="); ok {
			d, err := time.ParseDuration(v)
			if err != nil {
				t.Fatalf("TimeoutStopSec=%q : %v", v, err)
			}
			stop = append(stop, d)
		}
	}
	if len(stop) != 1 || stop[0] < worst+acmegestes.Margin {
		t.Errorf("TimeoutStopSec %v, pour %s au pire après redemarrer", stop, worst)
	}
}
