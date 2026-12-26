// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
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

// The steps of a gesture that puts a certificate in service, and of a reload.
var (
	putSteps    = []string{StepAsked, StepState, StepBefore, StepSelf, StepPending, StepReload, StepCheck, StepDone}
	reloadSteps = []string{StepAsked, StepState, StepBefore, StepReload, StepCheck, StepPending, StepDone}
	// deployedEnd: the end of the certificate deployed, as etat gives it.
	deployedEnd = time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
)

const reloadOK = `{"ok":true,"etapes":[{"commande":"zmproxyctl reload","code":0},{"commande":"postfix reload","code":0}]}`

// putAgent: an agent whose gestes.sock answers etat, auto-signe and revenir, and whose relance.sock
// answers recharger. The ports of the reload, 443 and 993, and of the restart, 389 at ldapAt and
// 7071, answer on fake addresses, and serve old at first. A gesture that puts a certificate in
// service makes it the one in service: the next reload serves it on 443 and 993, not on 389 and
// 7071.
type putAgent struct {
	*testAgent
	ports                 *fakePorts
	old, next, prev       tls.Certificate
	oldFP, nextFP, prevFP string
	// early ends half an hour before the others.
	early   tls.Certificate
	earlyFP string

	mu sync.Mutex
	// etat answers the gesture state; nil answers an error.
	etat *acmegestes.State
	// answers: the answer of a gesture instead of the fake's.
	answers map[string]string
	served  map[int]tls.Certificate
	// inService: what a gesture put in service, served after the next reload.
	inService *tls.Certificate
	sent      []acmegestes.Request
	// onGesture runs when a gesture arrives, before its answer.
	onGesture func(name string)
	// noPrevious: auto-signe and revenir keep no previous set.
	noPrevious bool
}

func newPutAgent(t *testing.T, change func(*putAgent)) *putAgent {
	t.Helper()
	pa := &putAgent{testAgent: newTestAgent(t, newMailboxd(t, granting(infoOK, nil))), answers: map[string]string{}}
	pa.old, pa.oldFP = testCert(t, 1)
	pa.next, pa.nextFP = testCert(t, 2)
	pa.prev, pa.prevFP = testCert(t, 3)
	pa.early, pa.earlyFP = testCertUntil(t, 4, time.Now().Add(30*time.Minute))
	pa.served = map[int]tls.Certificate{443: pa.old, 993: pa.old, 389: pa.old, 7071: pa.old}
	pa.etat = &acmegestes.State{
		Deployed: &acmegestes.CertInfo{Fingerprint: pa.oldFP, Names: []string{"example.com", "autre.example.org"}, NotAfter: deployedEnd},
		Previous: []acmegestes.CertInfo{{Fingerprint: pa.prevFP, Names: []string{"example.com"}, NotAfter: deployedEnd.AddDate(0, 1, 0)}},
	}
	if change != nil {
		change(pa)
	}
	direct := func(p int) server {
		return func(c net.Conn) {
			cert := pa.servedOn(p)
			script(t, &cert)(c)
		}
	}
	pa.ports = &fakePorts{servers: map[netip.AddrPort]server{
		hp("127.0.0.1:443"):  direct(443),
		hp("127.0.0.1:993"):  direct(993),
		hp("127.0.0.1:7071"): direct(7071),
		netip.AddrPortFrom(ldapAt, 389): func(c net.Conn) {
			cert := pa.servedOn(389)
			ldapServer(&cert, ldapOK)(c)
		},
	}}
	pa.Ports = &Prober{ServerName: "example.com", Dial: pa.ports.dial, Timeout: 2 * time.Second}
	pa.locals = func() ([]netip.Addr, error) { return []netip.Addr{loopback, ldapAt}, nil }
	pa.checkPace, pa.checkSpan = 10*time.Millisecond, 100*time.Millisecond
	dir := shortDir(t)
	listenGestures(t, dir, "gestes.sock", pa.gesture)
	listenGestures(t, dir, "relance.sock", pa.gesture)
	pa.Gestures = &Gestures{Dir: dir}
	return pa
}

func (pa *putAgent) servedOn(port int) tls.Certificate {
	pa.mu.Lock()
	defer pa.mu.Unlock()
	return pa.served[port]
}

// gesture is the fake of both sockets.
func (pa *putAgent) gesture(line string) string {
	var req acmegestes.Request
	if err := json.Unmarshal([]byte(line), &req); err != nil {
		return `{"ok":false,"erreur":"demande illisible"}`
	}
	if pa.onGesture != nil {
		pa.onGesture(req.Gesture)
	}
	pa.mu.Lock()
	defer pa.mu.Unlock()
	pa.sent = append(pa.sent, req)
	if a, ok := pa.answers[req.Gesture]; ok {
		return a
	}
	switch req.Gesture {
	case acmegestes.GestureState:
		if pa.etat == nil {
			return `{"ok":false,"erreur":"zmcertmgr ne répond pas"}`
		}
		return gestureAnswer(acmegestes.Response{OK: true, State: pa.etat})
	case acmegestes.GestureSelf:
		pa.inService = &pa.next
		if pa.noPrevious {
			return gestureAnswer(acmegestes.Response{OK: true, Fingerprint: pa.nextFP})
		}
		return gestureAnswer(acmegestes.Response{OK: true, Fingerprint: pa.nextFP, Previous: pa.oldFP})
	case acmegestes.GestureRevert:
		pa.inService = &pa.prev
		if pa.noPrevious {
			return gestureAnswer(acmegestes.Response{OK: true, Fingerprint: pa.prevFP})
		}
		return gestureAnswer(acmegestes.Response{OK: true, Fingerprint: pa.prevFP, Previous: pa.oldFP})
	case acmegestes.GestureReload:
		if pa.inService != nil {
			pa.served[443], pa.served[993] = *pa.inService, *pa.inService
		}
		return reloadOK
	}
	return `{"ok":false,"erreur":"geste inattendu"}`
}

// gestures: the gestures that arrived, by name.
func (pa *putAgent) gestures() []string {
	pa.mu.Lock()
	defer pa.mu.Unlock()
	var out []string
	for _, r := range pa.sent {
		out = append(out, r.Gesture)
	}
	return out
}

func (pa *putAgent) request(name string) (acmegestes.Request, bool) {
	pa.mu.Lock()
	defer pa.mu.Unlock()
	for _, r := range pa.sent {
		if r.Gesture == name {
			return r, true
		}
	}
	return acmegestes.Request{}, false
}

// start sends the request and waits for the background.
func (pa *putAgent) start(t *testing.T, path, body string) Operation {
	t.Helper()
	w := pa.do("POST", path, "jeton-essai", body)
	if w.Code != http.StatusAccepted {
		t.Fatalf("%s %s : %d %s", path, body, w.Code, w.Body)
	}
	var op Operation
	if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil || op.Command != w.Header().Get(CommandHeader) || op.Step != StepState {
		t.Fatalf("opération %+v %v", op, err)
	}
	pa.Wait()
	// The lock is given back.
	if !pa.act.TryLock() {
		t.Fatal("verrou gardé")
	}
	pa.act.Unlock()
	return op
}

func (pa *putAgent) actionLines(t *testing.T, action string) []Event {
	t.Helper()
	var out []Event
	for _, e := range pa.lines(t) {
		if e.Action == action {
			out = append(out, e)
		}
	}
	return out
}

func (pa *putAgent) restart(t *testing.T) *Restart {
	t.Helper()
	st, err := pa.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	return st.Restart
}

// The self-signed certificate: the server's name first, the gesture, the restart left to the
// window with the end of what was deployed, the reload and the check. Each line has the command and
// the administrator.
func TestSelfSigned(t *testing.T) {
	pa := newPutAgent(t, nil)
	op := pa.start(t, "/self-signed", `{"noms":["Autre.example.org","example.com"],"jours":30,"taille":3072}`)
	lines := pa.actionLines(t, ActionSelf)
	if got := steps(lines); !slices.Equal(got, putSteps) {
		t.Fatalf("étapes : %v", got)
	}
	for _, e := range lines {
		if e.Command != op.Command || e.Admin == nil || e.Admin.ID != adminID || e.Step != StepAsked && e.Result != ResultOK {
			t.Errorf("ligne : %+v", e)
		}
	}
	want := []string{"example.com", "autre.example.org"}
	if lines[0].Detail != "2 names; 30 days; key of 3072 bits" || !slices.Equal(lines[0].Names, want) {
		t.Errorf("demande : %+v", lines[0])
	}
	if r, ok := pa.request(acmegestes.GestureSelf); !ok || !slices.Equal(r.Names, want) || r.Days != 30 || r.KeyBits != 3072 {
		t.Errorf("geste : %+v", r)
	}
	if got := pa.gestures(); !slices.Equal(got, []string{acmegestes.GestureState, acmegestes.GestureSelf, acmegestes.GestureReload}) {
		t.Errorf("gestes : %v", got)
	}
	if e := lines[3]; e.Cert != pa.nextFP || e.Detail != "deployed; the set in service is kept as the previous one: "+pa.oldFP {
		t.Errorf("geste : %+v", e)
	}
	r := pa.restart(t)
	if r == nil || r.Cert != pa.nextFP || !r.Expires.Equal(deployedEnd) {
		t.Errorf("redémarrage : %+v", r)
	}
	if e := lines[7]; e.Cert != pa.nextFP || e.Detail != "in service, reloaded and served on the reload's ports; LDAP "+
		"and mailboxd wait for the window" {
		t.Errorf("fin : %+v", e)
	}
	o := pa.lastOperation()
	if o == nil || o.Result != ResultOK || o.Cert != pa.nextFP || o.Previous != pa.oldFP || !slices.Equal(o.Names, want) ||
		len(o.Ports) != len(AfterReload) || o.Ended.IsZero() {
		t.Errorf("opération : %+v", o)
	}
	if c, _ := checkedPort(o, 443); !c.OK || c.NotAfter.IsZero() {
		t.Errorf("443 : %+v", c)
	}

	// The defaults: 365 days, 2048 bits, and the server's name alone.
	pa = newPutAgent(t, nil)
	pa.start(t, "/self-signed", `{"noms":[]}`)
	if r, _ := pa.request(acmegestes.GestureSelf); !slices.Equal(r.Names, []string{"example.com"}) || r.Days != 365 || r.KeyBits != 2048 {
		t.Errorf("par défaut : %+v", r)
	}
	// Without a deployed certificate, the end kept is the new one's: the guard does not play.
	pa = newPutAgent(t, func(pa *putAgent) { pa.etat.Deployed = nil })
	before := time.Now()
	pa.start(t, "/self-signed", `{"jours":10}`)
	if r := pa.restart(t); r == nil || r.Expires.Before(before.AddDate(0, 0, 10).Add(-time.Second)) ||
		r.Expires.After(time.Now().AddDate(0, 0, 10)) {
		t.Errorf("sans déployé : %+v", r)
	}
	// A restart that waits already keeps its date and its end, and expects the new certificate.
	pa = newPutAgent(t, nil)
	since := time.Date(2026, 11, 1, 2, 0, 0, 0, time.UTC)
	st, _ := pa.Store.Load()
	st.Restart = &Restart{Since: since, Expires: servedEnd, Cert: pa.oldFP}
	if err := pa.Store.Save(st); err != nil {
		t.Fatal(err)
	}
	pa.start(t, "/self-signed", `{}`)
	if r := pa.restart(t); r == nil || !r.Since.Equal(since) || !r.Expires.Equal(servedEnd) || r.Cert != pa.nextFP {
		t.Errorf("déjà en attente : %+v", r)
	}
	// Nothing in service to keep as the previous set.
	pa = newPutAgent(t, func(pa *putAgent) { pa.noPrevious = true })
	pa.start(t, "/self-signed", `{}`)
	if e := pa.actionLines(t, ActionSelf)[3]; e.Detail != "deployed; no set in service to keep as the previous one" {
		t.Errorf("sans précédent : %+v", e)
	}

	// The state that does not write after the gesture: the reload and the check are done, and the fin
	// line says the restart is to be done by hand.
	if os.Geteuid() == 0 {
		t.Skip("root écrit dans un répertoire en 0500")
	}
	pa = newPutAgent(t, nil)
	t.Cleanup(func() { _ = os.Chmod(pa.state, 0o700) })
	pa.onGesture = func(name string) {
		if name == acmegestes.GestureSelf {
			_ = os.Chmod(pa.state, 0o500)
		}
	}
	pa.start(t, "/self-signed", "{}")
	lines = pa.actionLines(t, ActionSelf)
	if got := steps(lines); !slices.Equal(got, putSteps) || lines[4].Result != ResultError || lines[4].Code != ReasonState {
		t.Errorf("état : %v %+v", got, lines)
	}
	if e := lines[7]; e.Result != ResultError || e.Code != ReasonState || !strings.Contains(e.Detail, "they must be restarted by hand") ||
		lines[6].Result != ResultOK {
		t.Errorf("état : fin %+v", e)
	}
}

func TestSelfSignedRefusals(t *testing.T) {
	pa := newPutAgent(t, nil)
	for _, body := range []string{"", `{"noms":["a.example.org","A.example.org"]}`, `{"noms":["*.example.org"]}`,
		`{"jours":-1}`, `{"jours":3651}`, `{"taille":1024}`, `{"autre":1}`, "{}{}"} {
		if w := pa.do("POST", "/self-signed", "jeton-essai", body); w.Code != http.StatusBadRequest || refusalOf(t, w).Reason != ReasonRequest {
			t.Errorf("%q : %d %s", body, w.Code, w.Body)
		}
	}
	names := make([]string, acmegestes.MaxNames)
	for i := range names {
		names[i] = fmt.Sprintf("n%d.example.org", i)
	}
	b, _ := json.Marshal(selfBody{Names: names})
	if w := pa.do("POST", "/self-signed", "jeton-essai", string(b)); w.Code != http.StatusBadRequest {
		t.Errorf("%d noms et celui du serveur : %d", len(names), w.Code)
	}
	pa.act.Lock()
	w := pa.do("POST", "/self-signed", "jeton-essai", "{}")
	pa.act.Unlock()
	if w.Code != http.StatusConflict || refusalOf(t, w).Reason != ReasonBusy {
		t.Errorf("occupé : %d %s", w.Code, w.Body)
	}
	if n := len(pa.lines(t)); n != 0 || len(pa.gestures()) != 0 || pa.lastOperation() != nil {
		t.Errorf("%d lignes, gestes %v", n, pa.gestures())
	}
	m := newMailboxd(t, granting(infoOK, map[string]string{RightInstall: `{"Body":{"CheckRightResponse":{"allow":false}}}`}))
	pa.Rights = m.rights(t)
	for _, path := range []string{"/self-signed", "/withdraw", "/reload"} {
		if w := pa.do("POST", path, "jeton-essai", "{}"); w.Code != http.StatusForbidden || refusalOf(t, w).Right != RightInstall {
			t.Errorf("droit, %s : %d %s", path, w.Code, w.Body)
		}
	}
	for _, path := range []string{"/self-signed", "/withdraw", "/reload"} {
		if w := pa.do("GET", path, "jeton-essai", ""); w.Code != http.StatusMethodNotAllowed {
			t.Errorf("GET %s : %d", path, w.Code)
		}
	}

	// The journal closed: nothing is done.
	pa = newPutAgent(t, nil)
	pa.Journal.Close()
	if w := pa.do("POST", "/self-signed", "jeton-essai", "{}"); w.Code != http.StatusServiceUnavailable ||
		refusalOf(t, w).Message != errNothingDone.Error() || len(pa.gestures()) != 0 {
		t.Errorf("journal : %d %s", w.Code, w.Body)
	}
}

// The gesture that fails, says what came back, and nothing is reloaded nor left to the window; the
// state that cannot be read stops before any gesture.
func TestSelfSignedFails(t *testing.T) {
	for _, c := range []struct {
		name, answer, says string
	}{
		{"échec", `{"ok":false,"erreur":"createcrt a échoué","retour":{"vers":"precedent","empreinte":"` + strings.Repeat("cd", 32) +
			`","ok":true}}`, "createcrt a échoué; restored: the set that was in service"},
		{"sans empreinte", `{"ok":true}`, "the self-signed gesture did not return the fingerprint of the certificate it put in service"},
	} {
		pa := newPutAgent(t, func(pa *putAgent) { pa.answers[acmegestes.GestureSelf] = c.answer })
		pa.start(t, "/self-signed", "{}")
		lines := pa.actionLines(t, ActionSelf)
		e := lines[len(lines)-1]
		if got := steps(lines); !slices.Equal(got, append(slices.Clone(putSteps[:4]), StepDone)) {
			t.Errorf("%s : étapes %v", c.name, got)
		}
		if o := pa.lastOperation(); (o.Rollback != nil) != (c.name == "échec") || o.Rollback != nil && !o.Rollback.OK {
			t.Errorf("%s : retour %+v", c.name, o.Rollback)
		}
		if e.Step != StepDone || e.Result != ResultError || e.Code != ReasonGestures || !strings.Contains(e.Detail, c.says) {
			t.Errorf("%s : fin %+v", c.name, e)
		}
		if got := pa.gestures(); slices.Contains(got, acmegestes.GestureReload) || pa.restart(t) != nil {
			t.Errorf("%s : gestes %v, redémarrage %+v", c.name, got, pa.restart(t))
		}
	}

	pa := newPutAgent(t, func(pa *putAgent) { pa.etat = nil })
	pa.start(t, "/self-signed", "{}")
	lines := pa.actionLines(t, ActionSelf)
	if got := steps(lines); !slices.Equal(got, []string{StepAsked, StepState, StepDone}) || lines[1].Result != ResultError ||
		lines[1].Code != ReasonGestures || !slices.Equal(pa.gestures(), []string{acmegestes.GestureState}) {
		t.Errorf("etat : %v %+v", got, lines)
	}
	if o := pa.lastOperation(); o.Result != ResultError || o.Reason != ReasonGestures || o.Step != StepState {
		t.Errorf("opération : %+v", o)
	}

	// etat that answers without the state.
	pa = newPutAgent(t, func(pa *putAgent) { pa.answers[acmegestes.GestureState] = `{"ok":true}` })
	pa.start(t, "/self-signed", "{}")
	lines = pa.actionLines(t, ActionSelf)
	if got := steps(lines); !slices.Equal(got, []string{StepAsked, StepState, StepDone}) || lines[1].Code != ReasonGestures ||
		!strings.Contains(lines[1].Detail, "the state gesture returned nothing") {
		t.Errorf("etat vide : %v %+v", got, lines)
	}

	// The reload that fails after the gesture: its error is the result, and the restart waits.
	pa = newPutAgent(t, func(pa *putAgent) {
		pa.answers[acmegestes.GestureReload] = `{"ok":false,"erreur":"zmproxyctl a échoué"}`
	})
	pa.start(t, "/self-signed", "{}")
	lines = pa.actionLines(t, ActionSelf)
	if got := steps(lines); !slices.Equal(got, append(slices.Clone(putSteps[:6]), StepDone)) {
		t.Errorf("rechargement : étapes %v", got)
	}
	if e := lines[len(lines)-1]; e.Result != ResultError || e.Code != ReasonGestures || !strings.Contains(e.Detail, "zmproxyctl a échoué") ||
		e.Cert != pa.nextFP {
		t.Errorf("rechargement : fin %+v", e)
	}
	if r := pa.restart(t); r == nil || r.Cert != pa.nextFP {
		t.Errorf("rechargement : redémarrage %+v", r)
	}
}

// The agent stops before the gesture leaves: nothing is put in service.
func TestSelfSignedStops(t *testing.T) {
	pa := newPutAgent(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	pa.Base = ctx
	pa.onGesture = func(name string) {
		if name == acmegestes.GestureState {
			cancel()
		}
	}
	pa.start(t, "/self-signed", "{}")
	lines := pa.actionLines(t, ActionSelf)
	if got := steps(lines); !slices.Equal(got, []string{StepAsked, StepState, StepBefore, StepSelf, StepDone}) ||
		lines[3].Result != ResultError || lines[3].Code != ReasonStop || !strings.HasSuffix(lines[3].Detail,
		"the agent is stopping: the \"self-signed\" gesture did not leave, and nothing follows") || lines[4].Code != ReasonStop ||
		!slices.Equal(pa.gestures(), []string{acmegestes.GestureState}) {
		t.Errorf("étapes %v, gestes %v", got, pa.gestures())
	}
}

// The agent stops after the gesture: the reload and the check go to their end.
func TestSelfSignedStopsAfterGesture(t *testing.T) {
	pa := newPutAgent(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	pa.Base = ctx
	pa.onGesture = func(name string) {
		if name == acmegestes.GestureSelf {
			cancel()
		}
	}
	pa.start(t, "/self-signed", "{}")
	lines := pa.actionLines(t, ActionSelf)
	if got := steps(lines); !slices.Equal(got, putSteps) || lines[7].Result != ResultOK {
		t.Errorf("étapes %v, fin %+v", got, lines[len(lines)-1])
	}
}

// Each line that cannot be written stops there, and the agent with it.
func TestPutJournalFails(t *testing.T) {
	for k := 1; k < len(putSteps); k++ {
		t.Run(fmt.Sprint(k), func(t *testing.T) {
			pa := newPutAgent(t, nil)
			pa.Journal.Close()
			h := &closeAfter{k: k, action: ActionSelf}
			j, err := OpenJournal(pa.journal, slog.New(h), nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { j.Close() })
			h.j, pa.Journal = j, j
			pa.start(t, "/self-signed", "{}")
			lines := pa.actionLines(t, ActionSelf)
			if got := steps(lines); !slices.Equal(got, putSteps[:k]) || len(pa.stopCalls()) != 1 {
				t.Errorf("étapes %v, arrêts %d", got, len(pa.stopCalls()))
			}
			// The steps after the line that failed are not done.
			want := map[int][]string{1: {acmegestes.GestureState}, 2: {acmegestes.GestureState}, 3: {acmegestes.GestureState,
				acmegestes.GestureSelf}, 4: {acmegestes.GestureState, acmegestes.GestureSelf}}
			if w, ok := want[k]; ok && !slices.Equal(pa.gestures(), w) {
				t.Errorf("gestes %v", pa.gestures())
			}
			if k >= 5 && !slices.Contains(pa.gestures(), acmegestes.GestureReload) {
				t.Errorf("gestes %v", pa.gestures())
			}
			if o := pa.lastOperation(); o.Result != ResultError || o.Reason != ReasonJournal {
				t.Errorf("opération : %+v", o)
			}
		})
	}
}

// Back to a previous set: revenir with its fingerprint, its names, and the restart left to the
// window with the end of what was deployed.
func TestWithdrawPrevious(t *testing.T) {
	pa := newPutAgent(t, nil)
	op := pa.start(t, "/withdraw", `{"vers":"precedent","empreinte":"`+pa.prevFP+`"}`)
	lines := pa.actionLines(t, ActionWithdraw)
	want := slices.Clone(putSteps)
	want[3] = StepWithdraw
	if got := steps(lines); !slices.Equal(got, want) || lines[0].Command != op.Command {
		t.Fatalf("étapes : %v", got)
	}
	if lines[0].Detail != "to the previous one "+pa.prevFP ||
		lines[3].Detail != "the previous one is back in service; the set it replaces is kept as the previous one: "+pa.oldFP ||
		lines[3].Cert != pa.prevFP || !slices.Equal(lines[3].Names, []string{"example.com"}) {
		t.Errorf("lignes : %+v", lines)
	}
	if r, _ := pa.request(acmegestes.GestureRevert); r.Fingerprint != pa.prevFP {
		t.Errorf("revenir : %+v", r)
	}
	if r := pa.restart(t); r == nil || r.Cert != pa.prevFP || !r.Expires.Equal(deployedEnd) {
		t.Errorf("redémarrage : %+v", r)
	}
	if o := pa.lastOperation(); o.Result != ResultOK || o.Cert != pa.prevFP || o.Previous != pa.oldFP {
		t.Errorf("opération : %+v", o)
	}

	// revenir that keeps nothing: the set it replaced could not be copied.
	pa = newPutAgent(t, func(pa *putAgent) { pa.noPrevious = true })
	pa.start(t, "/withdraw", `{"vers":"precedent","empreinte":"`+pa.prevFP+`"}`)
	lines = pa.actionLines(t, ActionWithdraw)
	if lines[3].Detail != "the previous one is back in service; no set in service to keep as the previous one" {
		t.Errorf("sans copie : %+v", lines[3])
	}
	if o := pa.lastOperation(); o.Result != ResultOK || o.Previous != "" {
		t.Errorf("sans copie, opération : %+v", o)
	}

	// Without a deployed certificate, the end kept is the previous set's.
	pa = newPutAgent(t, func(pa *putAgent) { pa.etat.Deployed = nil })
	pa.start(t, "/withdraw", `{"vers":"precedent","empreinte":"`+pa.prevFP+`"}`)
	if r := pa.restart(t); r == nil || r.Cert != pa.prevFP || !r.Expires.Equal(deployedEnd.AddDate(0, 1, 0)) {
		t.Errorf("sans déployé : %+v", r)
	}

	// revenir that says another fingerprint.
	pa = newPutAgent(t, func(pa *putAgent) {
		pa.answers[acmegestes.GestureRevert] = gestureAnswer(acmegestes.Response{OK: true, Fingerprint: strings.Repeat("ef", 32)})
	})
	pa.start(t, "/withdraw", `{"vers":"precedent","empreinte":"`+pa.prevFP+`"}`)
	lines = pa.actionLines(t, ActionWithdraw)
	if e := lines[3]; e.Result != ResultError || !strings.Contains(e.Detail, "not the chosen previous one") ||
		slices.Contains(pa.gestures(), acmegestes.GestureReload) {
		t.Errorf("autre empreinte : %+v", e)
	}
}

// To a self-signed certificate of the names deployed, the server's first.
func TestWithdrawSelf(t *testing.T) {
	pa := newPutAgent(t, func(pa *putAgent) { pa.etat.Deployed.Names = []string{"autre.example.org", "example.com"} })
	pa.start(t, "/withdraw", `{"vers":"auto-signe","jours":90}`)
	lines := pa.actionLines(t, ActionWithdraw)
	want := slices.Clone(putSteps)
	want[3] = StepWithdraw
	if got := steps(lines); !slices.Equal(got, want) {
		t.Fatalf("étapes : %v", got)
	}
	if r, _ := pa.request(acmegestes.GestureSelf); !slices.Equal(r.Names, []string{"example.com", "autre.example.org"}) ||
		r.Days != 90 || r.KeyBits != 2048 {
		t.Errorf("geste : %+v", r)
	}
	if o := pa.lastOperation(); o.Result != ResultOK || o.Cert != pa.nextFP || !slices.Equal(o.Names, []string{"example.com", "autre.example.org"}) {
		t.Errorf("opération : %+v", o)
	}
}

func TestWithdrawRefusals(t *testing.T) {
	pa := newPutAgent(t, nil)
	for _, body := range []string{"{}", `{"vers":"ailleurs"}`, `{"vers":"precedent"}`, `{"vers":"precedent","empreinte":"AB"}`,
		`{"vers":"precedent","empreinte":"` + pa.prevFP + `","jours":3}`, `{"vers":"precedent","empreinte":"` + pa.prevFP + `","taille":2048}`,
		`{"vers":"auto-signe","empreinte":"` + pa.prevFP + `"}`, `{"vers":"auto-signe","jours":4000}`, `{"vers":"auto-signe","noms":[]}`} {
		if w := pa.do("POST", "/withdraw", "jeton-essai", body); w.Code != http.StatusBadRequest || refusalOf(t, w).Reason != ReasonRequest {
			t.Errorf("%q : %d %s", body, w.Code, w.Body)
		}
	}
	if len(pa.lines(t)) != 0 {
		t.Errorf("%d lignes", len(pa.lines(t)))
	}

	// What etat decides, after 202: refused, with no gesture besides etat.
	for _, c := range []struct {
		name, body, reason string
		change             func(*putAgent)
	}{
		{"pas un précédent", `{"vers":"precedent","empreinte":"` + strings.Repeat("ab", 32) + `"}`, ReasonPrevious, nil},
		{"sans déployé", `{"vers":"auto-signe"}`, ReasonNames, func(pa *putAgent) { pa.etat.Deployed = nil }},
		{"noms comptés", `{"vers":"auto-signe"}`, ReasonNames, func(pa *putAgent) { pa.etat.Deployed.OtherNames = 3 }},
		{"sans noms", `{"vers":"auto-signe"}`, ReasonNames, func(pa *putAgent) { pa.etat.Deployed.Names = nil }},
		{"joker", `{"vers":"auto-signe"}`, ReasonNames, func(pa *putAgent) { pa.etat.Deployed.Names = []string{"*.example.org"} }},
	} {
		pa := newPutAgent(t, c.change)
		pa.start(t, "/withdraw", c.body)
		lines := pa.actionLines(t, ActionWithdraw)
		if got := steps(lines); !slices.Equal(got, []string{StepAsked, StepState, StepDone}) || lines[1].Result != ResultError ||
			lines[1].Code != c.reason || lines[2].Result != ResultRefused || !slices.Equal(pa.gestures(), []string{acmegestes.GestureState}) {
			t.Errorf("%s : %v %+v, gestes %v", c.name, got, lines, pa.gestures())
		}
		if o := pa.lastOperation(); o.Result != ResultError || o.Reason != c.reason {
			t.Errorf("%s : opération %+v", c.name, o)
		}
	}
}

// The reload, after a commercial certificate: what etat says is deployed is expected on the ports of
// the reload; LDAP and mailboxd, which serve the old one, are left to the window with its end.
func TestReload(t *testing.T) {
	pa := newPutAgent(t, func(pa *putAgent) {
		pa.etat.Deployed.Fingerprint = pa.nextFP
		pa.inService = &pa.next
	})
	op := pa.start(t, "/reload", "{}")
	lines := pa.actionLines(t, ActionReload)
	if got := steps(lines); !slices.Equal(got, reloadSteps) {
		t.Fatalf("étapes : %v", got)
	}
	for _, e := range lines {
		if e.Command != op.Command || e.Admin == nil || e.Step != StepAsked && e.Result != ResultOK {
			t.Errorf("ligne : %+v", e)
		}
	}
	if got := pa.gestures(); !slices.Equal(got, []string{acmegestes.GestureState, acmegestes.GestureReload}) {
		t.Errorf("gestes : %v", got)
	}
	oldEnd := certEnd(t, pa.old)
	if e := lines[5]; e.Cert != pa.nextFP || !strings.Contains(e.Detail, "ports 389, 7071 serve another certificate") ||
		strings.Contains(e.Detail, "LDAP is not read") || !strings.Contains(e.Detail, "; the certificate LDAP and mailboxd "+
		"still serve ends on ") {
		t.Errorf("attente : %+v", e)
	}
	if r := pa.restart(t); r == nil || r.Cert != pa.nextFP || !r.Expires.Equal(oldEnd) {
		t.Errorf("redémarrage : %+v, fin attendue %v", r, oldEnd)
	}
	if e := lines[6]; e.Cert != pa.nextFP || e.Detail != "reloaded and served on the reload's ports; LDAP and mailboxd "+
		"wait for the window" {
		t.Errorf("fin : %+v", e)
	}
	if o := pa.lastOperation(); o.Result != ResultOK || o.Cert != pa.nextFP || o.Step != StepPending {
		t.Errorf("opération : %+v", o)
	}

	// All serve it already: nothing waits.
	pa = newPutAgent(t, func(pa *putAgent) {
		pa.etat.Deployed.Fingerprint = pa.nextFP
		pa.inService = &pa.next
		pa.served[389], pa.served[7071] = pa.next, pa.next
	})
	pa.start(t, "/reload", "{}")
	lines = pa.actionLines(t, ActionReload)
	if e := lines[len(lines)-1]; e.Result != ResultOK || e.Detail != "reloaded and served on the reload's ports; LDAP and "+
		"mailboxd already serve this certificate: nothing waits for the window" || pa.restart(t) != nil {
		t.Errorf("à jour : %+v, %+v", e, pa.restart(t))
	}
	if got := steps(lines); !slices.Equal(got, reloadSteps) || lines[5].Result != ResultOK {
		t.Errorf("à jour : étapes %v", got)
	}

	// Two other certificates: the end kept is the nearest.
	pa = newPutAgent(t, func(pa *putAgent) {
		pa.etat.Deployed.Fingerprint = pa.nextFP
		pa.inService = &pa.next
		pa.served[389], pa.served[7071] = pa.prev, pa.early
	})
	pa.start(t, "/reload", "{}")
	if r, want := pa.restart(t), certEnd(t, pa.early); r == nil || !r.Expires.Equal(want) || !want.Before(certEnd(t, pa.prev)) {
		t.Errorf("la plus proche : %+v, attendue %v", r, want)
	}

	// LDAP not read, mailboxd up to date: left to the window, with the end of the one deployed.
	for _, c := range []struct {
		name   string
		locals func() ([]netip.Addr, error)
	}{
		{"boucle seule", func() ([]netip.Addr, error) { return []netip.Addr{loopback}, nil }},
		{"adresses illisibles", func() ([]netip.Addr, error) { return []netip.Addr{ldapAt}, errors.New("netlink refusé") }},
	} {
		pa = newPutAgent(t, func(pa *putAgent) {
			pa.etat.Deployed.Fingerprint = pa.nextFP
			pa.inService = &pa.next
			pa.served[7071] = pa.next
		})
		pa.locals = c.locals
		pa.start(t, "/reload", "{}")
		lines = pa.actionLines(t, ActionReload)
		e := lines[5]
		if !strings.Contains(e.Detail, "LDAP is not read") || strings.Contains(e.Detail, "serve another certificate") ||
			e.Result != ResultOK {
			t.Errorf("%s : attente %+v", c.name, e)
		}
		if r := pa.restart(t); r == nil || !r.Expires.Equal(deployedEnd) || r.Cert != pa.nextFP {
			t.Errorf("%s : redémarrage %+v", c.name, r)
		}
		if strings.Contains(e.Detail, "netlink") != (c.name == "adresses illisibles") {
			t.Errorf("%s : %q", c.name, e.Detail)
		}
	}

	// No port of the restart answers: left to the window all the same, with the end of the one
	// deployed.
	pa = newPutAgent(t, func(pa *putAgent) {
		pa.etat.Deployed.Fingerprint = pa.nextFP
		pa.inService = &pa.next
	})
	delete(pa.ports.servers, hp("127.0.0.1:7071"))
	delete(pa.ports.servers, netip.AddrPortFrom(ldapAt, 389))
	pa.start(t, "/reload", "{}")
	lines = pa.actionLines(t, ActionReload)
	if e := lines[5]; e.Result != ResultOK || !strings.Contains(e.Detail, "LDAP is not read") ||
		strings.Contains(e.Detail, "serve another certificate") {
		t.Errorf("aucun port : %+v", e)
	}
	if r := pa.restart(t); r == nil || !r.Expires.Equal(deployedEnd) || r.Cert != pa.nextFP {
		t.Errorf("aucun port : redémarrage %+v", r)
	}

	// A restart that waits already keeps its date and its end, and expects the certificate deployed.
	pa = newPutAgent(t, func(pa *putAgent) {
		pa.etat.Deployed.Fingerprint = pa.nextFP
		pa.inService = &pa.next
	})
	since := time.Date(2026, 11, 1, 2, 0, 0, 0, time.UTC)
	st, _ := pa.Store.Load()
	st.Restart = &Restart{Since: since, Expires: servedEnd, Cert: pa.oldFP}
	if err := pa.Store.Save(st); err != nil {
		t.Fatal(err)
	}
	pa.start(t, "/reload", "{}")
	if r := pa.restart(t); r == nil || !r.Since.Equal(since) || !r.Expires.Equal(servedEnd) || r.Cert != pa.nextFP {
		t.Errorf("déjà en attente : %+v", r)
	}
}

// The agent stops once the reload is begun: it goes to its end.
func TestReloadStops(t *testing.T) {
	pa := newPutAgent(t, func(pa *putAgent) {
		pa.etat.Deployed.Fingerprint = pa.nextFP
		pa.inService = &pa.next
	})
	ctx, cancel := context.WithCancel(context.Background())
	pa.Base = ctx
	pa.onGesture = func(name string) {
		if name == acmegestes.GestureState {
			cancel()
		}
	}
	pa.start(t, "/reload", "{}")
	lines := pa.actionLines(t, ActionReload)
	if got := steps(lines); !slices.Equal(got, reloadSteps) || lines[len(lines)-1].Result != ResultOK || pa.restart(t) == nil {
		t.Errorf("étapes %v, fin %+v", got, lines[len(lines)-1])
	}
}

// Each line of a reload that cannot be written stops there: nothing is left to the window before
// the line of the check.
func TestReloadJournalFails(t *testing.T) {
	for k := 1; k < len(reloadSteps); k++ {
		t.Run(fmt.Sprint(k), func(t *testing.T) {
			pa := newPutAgent(t, func(pa *putAgent) {
				pa.etat.Deployed.Fingerprint = pa.nextFP
				pa.inService = &pa.next
			})
			pa.Journal.Close()
			h := &closeAfter{k: k, action: ActionReload}
			j, err := OpenJournal(pa.journal, slog.New(h), nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { j.Close() })
			h.j, pa.Journal = j, j
			pa.start(t, "/reload", "{}")
			lines := pa.actionLines(t, ActionReload)
			if got := steps(lines); !slices.Equal(got, reloadSteps[:k]) || len(pa.stopCalls()) != 1 {
				t.Errorf("étapes %v, arrêts %d", got, len(pa.stopCalls()))
			}
			if (pa.restart(t) != nil) != (k >= 5) {
				t.Errorf("redémarrage %+v", pa.restart(t))
			}
			if o := pa.lastOperation(); o.Result != ResultError || o.Reason != ReasonJournal {
				t.Errorf("opération : %+v", o)
			}
		})
	}
}

// A reload that fails: its error is the result, and what LDAP and mailboxd serve is left to the
// window all the same. Without a deployed certificate, nothing is reloaded.
func TestReloadFails(t *testing.T) {
	pa := newPutAgent(t, func(pa *putAgent) {
		pa.etat.Deployed.Fingerprint = pa.nextFP
		pa.answers[acmegestes.GestureReload] = `{"ok":false,"erreur":"zmproxyctl a échoué"}`
	})
	pa.start(t, "/reload", "{}")
	lines := pa.actionLines(t, ActionReload)
	if got := steps(lines); !slices.Equal(got, []string{StepAsked, StepState, StepBefore, StepReload, StepPending, StepDone}) {
		t.Fatalf("étapes : %v", got)
	}
	if e := lines[5]; e.Result != ResultError || e.Code != ReasonGestures || !strings.Contains(e.Detail, "zmproxyctl a échoué") {
		t.Errorf("fin : %+v", e)
	}
	if r := pa.restart(t); r == nil || r.Cert != pa.nextFP {
		t.Errorf("redémarrage : %+v", r)
	}

	// The ports that keep the old one after the second reload.
	pa = newPutAgent(t, func(pa *putAgent) { pa.etat.Deployed.Fingerprint = pa.nextFP })
	pa.start(t, "/reload", "{}")
	lines = pa.actionLines(t, ActionReload)
	if got := steps(lines); !slices.Equal(got, []string{StepAsked, StepState, StepBefore, StepReload, StepCheck, StepReload, StepCheck,
		StepPending, StepDone}) {
		t.Fatalf("étapes : %v", got)
	}
	if e := lines[len(lines)-1]; e.Result != ResultError || e.Code != ReasonCheck || pa.restart(t) == nil {
		t.Errorf("fin : %+v", e)
	}

	pa = newPutAgent(t, func(pa *putAgent) { pa.etat.Deployed = nil })
	pa.start(t, "/reload", "{}")
	lines = pa.actionLines(t, ActionReload)
	if got := steps(lines); !slices.Equal(got, []string{StepAsked, StepState, StepDone}) || lines[1].Code != ReasonGestures ||
		!slices.Equal(pa.gestures(), []string{acmegestes.GestureState}) {
		t.Errorf("sans déployé : %v %v", got, pa.gestures())
	}

	// The state that does not write: the restart is not left, and the fin line says so.
	if os.Geteuid() == 0 {
		t.Skip("root écrit dans un répertoire en 0500")
	}
	pa = newPutAgent(t, func(pa *putAgent) {
		pa.etat.Deployed.Fingerprint = pa.nextFP
		pa.inService = &pa.next
	})
	t.Cleanup(func() { _ = os.Chmod(pa.state, 0o700) })
	pa.onGesture = func(name string) {
		if name == acmegestes.GestureReload {
			_ = os.Chmod(pa.state, 0o500)
		}
	}
	pa.start(t, "/reload", "{}")
	lines = pa.actionLines(t, ActionReload)
	if e := lines[len(lines)-1]; e.Result != ResultError || e.Code != ReasonState || !strings.Contains(e.Detail, "they must be restarted by hand") {
		t.Errorf("état : %+v", e)
	}
	_ = os.Chmod(pa.state, 0o700)
	if _, err := os.Stat(filepath.Join(pa.state, stateFile)); err == nil {
		t.Error("état écrit")
	}
}

// The body of a reload is {}.
func TestReloadRefusals(t *testing.T) {
	pa := newPutAgent(t, nil)
	for _, body := range []string{"", `{"maintenant":true}`, "{}{}"} {
		if w := pa.do("POST", "/reload", "jeton-essai", body); w.Code != http.StatusBadRequest || refusalOf(t, w).Reason != ReasonRequest {
			t.Errorf("%q : %d %s", body, w.Code, w.Body)
		}
	}
	if len(pa.lines(t)) != 0 || len(pa.gestures()) != 0 {
		t.Errorf("lignes %d, gestes %v", len(pa.lines(t)), pa.gestures())
	}
}

func TestSelfNames(t *testing.T) {
	for _, c := range []struct {
		server string
		asked  []string
		want   []string
		bad    bool
	}{
		{"Example.com", nil, []string{"example.com"}, false},
		{"example.com", []string{"EXAMPLE.com", "b.example.org"}, []string{"example.com", "b.example.org"}, false},
		{"example.com", []string{"b.example.org", "B.example.org"}, nil, true},
		{"example.com", []string{"b_x.example.org"}, nil, true},
		{"", nil, nil, true},
	} {
		got, err := selfNames(c.server, c.asked)
		if (err != nil) != c.bad || !slices.Equal(got, c.want) {
			t.Errorf("%q %v : %v %v", c.server, c.asked, got, err)
		}
	}
	if d, b, err := selfSize(0, 0); err != nil || d != 365 || b != 2048 {
		t.Errorf("par défaut : %d %d %v", d, b, err)
	}
	for _, c := range [][2]int{{0, 3072}, {1, 0}, {3650, 4096}} {
		if _, _, err := selfSize(c[0], c[1]); err != nil {
			t.Errorf("%v : %v", c, err)
		}
	}
	for _, c := range [][2]int{{-1, 0}, {3651, 0}, {1, 1000}} {
		if _, _, err := selfSize(c[0], c[1]); err == nil {
			t.Errorf("%v accepté", c)
		}
	}
}
