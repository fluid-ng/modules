// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acme/acmetest"
	"github.com/fluid-ng/modules/front/internal/acmegestes"
)

// The names of the summary that waits, the server's first, and the end of what LDAP and mailboxd
// still serve.
var (
	summaryNames = []string{"example.com", "autodiscover.example.org", "webmail.example.com"}
	servedEnd    = time.Date(2027, 2, 1, 12, 0, 0, 0, time.UTC)
)

const summaryID = "r-essai"

// obtainSetup is what the fakes do, set before they start.
type obtainSetup struct {
	// demande, when set, answers the gesture request instead of the fake.
	demande string
	// deploy, when set, answers deployer instead of the fake.
	deploy func(req acmegestes.Request) string
	// stale: how many reloads port 993 lets pass before it serves the certificate deployed.
	stale int
	// late: how many reads of port 443, after each reload, still give what it served before.
	late int
	// onDeploy and onReload run when their gesture arrives, before its answer.
	onDeploy, onReload func()
	// reload, when set, answers recharger, and the ports keep what they serve.
	reload string
	// domains and etat answer the gestures of the controls, for the automatic renewal.
	domains, etat string
	// rsa: demande makes its keys of the RSA key of these tests, the kind the passage of the state
	// takes over, instead of ECDSA ones.
	rsa bool
}

// obtainAgent: an agent with its staging account, a summary waiting for "Obtenir", its gestures on
// fake sockets, and the ports of the reload on fake addresses: 443 and 993 answer, the others do
// not. After each reload, the ports serve what deployer deployed.
type obtainAgent struct {
	*orderAgent
	set             *obtainSetup
	gestes, relance *fakeSocket
	ports           *fakePorts
	old             string // the fingerprint of what the ports serve at first

	mu      sync.Mutex
	keys    map[string]crypto.Signer // the keys demande made, by id
	deploys []acmegestes.Request
	next    *tls.Certificate // deployed, served after the next reload
	served  map[int]tls.Certificate
	reloads []time.Time
	// lateLeft: the reads of 443 that still give what it served before the last reload; reads:
	// the reads of each port since the last reload.
	lateLeft int
	reads    map[int]int
}

// newObtainAgent: change sets the fakes, before they start.
func newObtainAgent(t *testing.T, change func(*obtainAgent)) *obtainAgent {
	t.Helper()
	oa := newOrderAgent(t)
	old, fp := testCert(t, 1)
	ob := &obtainAgent{orderAgent: oa, set: &obtainSetup{}, old: fp, keys: map[string]crypto.Signer{},
		served: map[int]tls.Certificate{443: old, 993: old}, reads: map[int]int{}}
	if change != nil {
		change(ob)
	}
	ob.ports = &fakePorts{servers: map[netip.AddrPort]server{hp("127.0.0.1:443"): ob.port(443), hp("127.0.0.1:993"): ob.port(993)}}
	ob.Ports = &Prober{ServerName: "example.com", Dial: ob.ports.dial, Timeout: 2 * time.Second}
	dir := shortDir(t)
	ob.gestes = listenGestures(t, dir, "gestes.sock", ob.gesture)
	ob.relance = listenGestures(t, dir, "relance.sock", ob.reload)
	ob.Gestures = &Gestures{Dir: dir}
	ob.checkPace, ob.checkSpan = 10*time.Millisecond, 100*time.Millisecond
	ob.summary = &summary{id: summaryID, expires: time.Now().Add(summaryLife), env: EnvStaging, keyBits: 3072,
		names: slices.Clone(summaryNames), servedUntil: servedEnd}
	return ob
}

func (ob *obtainAgent) port(p int) server {
	return func(c net.Conn) {
		ob.mu.Lock()
		cert := ob.served[p]
		ob.reads[p]++
		if p == 443 && ob.lateLeft > 0 {
			if ob.lateLeft--; ob.lateLeft == 0 {
				ob.served[443] = *ob.next
			}
		}
		ob.mu.Unlock()
		_ = tls.Server(c, &tls.Config{Certificates: []tls.Certificate{cert}}).Handshake()
	}
}

func gestureAnswer(resp acmegestes.Response) string {
	b, err := json.Marshal(resp)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// gesture is the fake gestes.sock: demande makes a key and its CSR, deployer keeps the certificate
// with that key, for the next reload.
func (ob *obtainAgent) gesture(line string) string {
	var req acmegestes.Request
	if err := json.Unmarshal([]byte(line), &req); err != nil {
		return `{"ok":false,"erreur":"unreadable request"}`
	}
	switch req.Gesture {
	case acmegestes.GestureRequest:
		if ob.set.demande != "" {
			return ob.set.demande
		}
		var key crypto.Signer
		var err error
		if ob.set.rsa {
			key, err = passageKey()
		} else {
			key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		}
		if err != nil {
			panic(err)
		}
		der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{DNSNames: req.Names}, key)
		if err != nil {
			panic(err)
		}
		var b [16]byte
		_, _ = rand.Read(b[:])
		id := hex.EncodeToString(b[:])
		ob.mu.Lock()
		ob.keys[id] = key
		ob.mu.Unlock()
		return gestureAnswer(acmegestes.Response{OK: true, ID: id, CSR: csrPEM(der)})
	case acmegestes.GestureDeploy:
		ob.mu.Lock()
		ob.deploys = append(ob.deploys, req)
		key := ob.keys[req.ID]
		ob.mu.Unlock()
		if ob.set.onDeploy != nil {
			ob.set.onDeploy()
		}
		if ob.set.deploy != nil {
			return ob.set.deploy(req)
		}
		block, _ := pem.Decode([]byte(req.Certificate))
		if block == nil || key == nil {
			return `{"ok":false,"erreur":"certificat ou clé inconnus"}`
		}
		sum := sha256.Sum256(block.Bytes)
		ob.mu.Lock()
		ob.next = &tls.Certificate{Certificate: [][]byte{block.Bytes}, PrivateKey: key}
		ob.mu.Unlock()
		return gestureAnswer(acmegestes.Response{OK: true, Fingerprint: hex.EncodeToString(sum[:]), Previous: fpDeployed})
	case acmegestes.GestureDomains:
		if ob.set.domains != "" {
			return ob.set.domains
		}
	case acmegestes.GestureState:
		if ob.set.etat != "" {
			return ob.set.etat
		}
	}
	return `{"ok":false,"erreur":"geste inattendu"}`
}

// reload is the fake relance.sock: the ports serve what was deployed, 443 after late reads, 993
// after stale reloads.
func (ob *obtainAgent) reload(string) string {
	ob.mu.Lock()
	ob.reloads = append(ob.reloads, time.Now())
	clear(ob.reads)
	if ob.set.reload != "" {
		ob.mu.Unlock()
		return ob.set.reload
	}
	if ob.next != nil {
		if ob.lateLeft = ob.set.late; ob.lateLeft == 0 {
			ob.served[443] = *ob.next
		}
		if len(ob.reloads) > ob.set.stale {
			ob.served[993] = *ob.next
		}
	}
	ob.mu.Unlock()
	if ob.set.onReload != nil {
		ob.set.onReload()
	}
	return `{"ok":true,"etapes":[{"commande":"zmproxyctl reload","code":0},{"commande":"postfix reload","code":0}]}`
}

func (ob *obtainAgent) deployed() []acmegestes.Request {
	ob.mu.Lock()
	defer ob.mu.Unlock()
	return slices.Clone(ob.deploys)
}

func (ob *obtainAgent) reloadTimes() []time.Time {
	ob.mu.Lock()
	defer ob.mu.Unlock()
	return slices.Clone(ob.reloads)
}

// orderBody is the body of "Obtenir" or "Renouveler", in automatic; tryBody, that of the dry run,
// without a mode.
func orderBody(id string, names ...string) string {
	return bodyOf(ObtainBody{Summary: id, Names: names, Mode: ModeAuto})
}

func tryBody(id string, names ...string) string { return bodyOf(ObtainBody{Summary: id, Names: names}) }

func bodyOf(b ObtainBody) string {
	out, err := json.Marshal(b)
	if err != nil {
		panic(err)
	}
	return string(out)
}

// start sends the order and waits for its end in the background.
func (ob *obtainAgent) start(t *testing.T, path, body string) (*httptest.ResponseRecorder, Operation) {
	t.Helper()
	w := ob.do("POST", path, "jeton-essai", body)
	ob.Wait()
	var op Operation
	if w.Code == http.StatusAccepted {
		if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil {
			t.Fatalf("opération illisible %q : %v", w.Body, err)
		}
	}
	return w, op
}

// status is GET /etat.
func (ob *obtainAgent) status(t *testing.T) stateAnswer {
	t.Helper()
	w := ob.do("GET", "/state", "jeton-essai", "")
	if w.Code != http.StatusOK {
		t.Fatalf("état : %d %s", w.Code, w.Body)
	}
	var st stateAnswer
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatalf("état illisible %q : %v", w.Body, err)
	}
	return st
}

func (ob *obtainAgent) actionLines(t *testing.T, action string) []Event {
	t.Helper()
	var out []Event
	for _, e := range ob.lines(t) {
		if e.Action == action {
			out = append(out, e)
		}
	}
	return out
}

func (ob *obtainAgent) loadState(t *testing.T) State {
	t.Helper()
	st, err := ob.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// production registers the production account; the production CA validates against the agent too.
func (ob *obtainAgent) production(t *testing.T) {
	t.Helper()
	if w := ob.do("POST", "/account", "jeton", registerBody(EnvProduction, acmetest.TermsURL, "")); w.Code != http.StatusOK {
		t.Fatalf("compte : %d %s", w.Code, w.Body)
	}
	ob.prod.SetValidator(ob.validate)
	ob.CA.SystemStore = pemFile(t, "systeme.pem", append(ob.ca.IssuerRootPEM(), ob.prod.IssuerRootPEM()...))
	ob.summary.env = EnvProduction
}

var orderSteps = []string{StepAsked, StepKey, StepOrder, StepChallenge, StepChallenge, StepFinalize, StepChain}

// afterChain: the steps after the chain, whatever the number of challenges.
func afterChain(t *testing.T, lines []Event) []string {
	t.Helper()
	i := slices.IndexFunc(lines, func(e Event) bool { return e.Step == StepChain })
	if i < 0 {
		t.Fatalf("pas de ligne %s : %v", StepChain, steps(lines))
	}
	return steps(lines)[i+1:]
}

// "Obtenir": the key, the order, the deployment, the reload and the check, in the background, one
// line per step with the request's id. The summary is spent, the restart waits for the window.
func TestObtain(t *testing.T) {
	ob := newObtainAgent(t, nil)
	before := time.Now()
	w, op := ob.start(t, "/obtain", orderBody(summaryID, "webmail.example.com", "EXAMPLE.com"))
	if w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	id := w.Header().Get(CommandHeader)
	chosenNames := []string{"example.com", "webmail.example.com"}
	if !commandID.MatchString(id) || op.Command != id || op.Action != ActionObtain || op.Env != EnvStaging ||
		!slices.Equal(op.Names, chosenNames) || op.Started.Before(before.Add(-time.Second)) || op.Started.After(time.Now()) {
		t.Errorf("202 : %s", w.Body)
	}
	if ob.summary != nil {
		t.Errorf("récapitulatif encore là : %+v", ob.summary)
	}
	if !ob.act.TryLock() {
		t.Fatal("verrou gardé après la fin")
	}
	ob.act.Unlock()

	deploys := ob.deployed()
	if len(deploys) != 1 {
		t.Fatalf("deployer : %d", len(deploys))
	}
	d := deploys[0]
	block, _ := pem.Decode([]byte(d.Certificate))
	if block == nil {
		t.Fatalf("certificat : %q", d.Certificate)
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	fp := acmegestes.Fingerprint(leaf)
	chain, err := acmegestes.ParseCertificates([]byte(d.Chain))
	if err != nil || len(chain) < 2 || !chain[len(chain)-1].Equal(ob.ca.IssuerRoot()) || !slices.Equal(leaf.DNSNames, chosenNames) {
		t.Errorf("chaîne : %d %v, noms %v", len(chain), err, leaf.DNSNames)
	}
	asked := ob.gestes.requests()
	if len(asked) != 2 || !strings.Contains(asked[0], `"gesture":"request","names":["example.com","webmail.example.com"],"key_bits":3072`) ||
		!strings.Contains(asked[1], `"gesture":"deploy"`) || !strings.Contains(asked[1], `"id":"`+d.ID+`"`) {
		t.Errorf("gestes : %q", asked)
	}
	if got := ob.relance.requests(); len(got) != 1 || got[0] != `{"gesture":"reload"}` {
		t.Errorf("relance : %q", got)
	}

	st := ob.status(t)
	end := st.Operation
	if end == nil || end.Command != id || end.Result != ResultOK || end.Reason != "" || end.Message != "" || end.Step != StepCheck ||
		end.Cert != fp || end.Previous != fpDeployed || end.Rollback != nil || end.Ended.Before(end.Started) {
		t.Fatalf("opération : %+v", end)
	}
	if len(end.Ports) != len(AfterReload) {
		t.Fatalf("ports : %+v", end.Ports)
	}
	for _, c := range end.Ports {
		answers := c.Port == 443 || c.Port == 993
		if c.OK != answers || c.Skipped == answers || (answers && c.Fingerprint != fp) {
			t.Errorf("port : %+v", c)
		}
	}
	r := st.Restart
	if r == nil || r.Since.Before(before.Add(-time.Second)) || r.Since.After(time.Now()) || !r.Expires.Equal(servedEnd) ||
		!r.Tried.IsZero() || r.Forced || !r.Missed.IsZero() {
		t.Errorf("redémarrage : %+v", r)
	}
	if issued := ob.loadState(t).Issued; len(issued) != 0 {
		t.Errorf("historique en essai : %+v", issued)
	}

	lines := ob.actionLines(t, ActionObtain)
	want := append(slices.Clone(orderSteps), StepBefore, StepDeploy, StepPending, StepReload, StepCheck, StepDone)
	if got := steps(lines); !slices.Equal(got, want) {
		t.Fatalf("étapes : %v", got)
	}
	for i, e := range lines {
		if e.Command != id || e.Admin == nil || e.Admin.ID != adminID || (i > 0 && e.Env != EnvStaging) ||
			(i > 0 && e.Result != ResultOK) || (i > 0 && !slices.Equal(e.Names, chosenNames) && e.Step != StepChallenge) {
			t.Errorf("ligne %d : %+v", i, e)
		}
	}
	for _, c := range []struct {
		step, cert, detail string
	}{
		{StepAsked, "", `summary "r-essai"; 2 names chosen`},
		{StepKey, "", "pending key " + d.ID},
		{StepBefore, "", "443 " + ob.old + "; 9071 without a certificate"},
		{StepDeploy, fp, "deployed; the set in service is kept as the previous one: " + fpDeployed},
		{StepPending, fp, "restart of LDAP and mailboxd left to the window of "},
		{StepReload, fp, "zmproxyctl reload: 0; postfix reload: 0"},
		{StepCheck, fp, "443 ok; 9071 skipped; 993 ok"},
		{StepDone, fp, "deployed, reloaded and served on the reload's ports; LDAP and mailboxd wait for the window"},
	} {
		i := slices.IndexFunc(lines, func(e Event) bool { return e.Step == c.step })
		if e := lines[i]; e.Cert != c.cert || !strings.HasPrefix(e.Detail, c.detail) {
			t.Errorf("%s : %q %q", c.step, e.Cert, e.Detail)
		}
	}
	if !strings.Contains(lines[len(lines)-4].Detail, "ends on "+day(servedEnd.Local())) {
		t.Errorf("attente : %q", lines[len(lines)-4].Detail)
	}
	if lines[len(lines)-1].DurationMS < lines[len(lines)-2].DurationMS {
		t.Errorf("fin : %+v", lines[len(lines)-1])
	}
}

// In production, the certificate obtained is counted before it is deployed. The limit is counted on
// the names chosen.
func TestObtainProduction(t *testing.T) {
	ob := newObtainAgent(t, nil)
	ob.production(t)
	set := []string{"webmail.example.com", "example.com"}
	st := ob.loadState(t)
	for i := range SameSetMax - 1 {
		st.Issued = append(st.Issued, Issued{Names: slices.Clone(set), At: time.Now().Add(-time.Duration(i+1) * time.Hour)})
	}
	if err := ob.Store.Save(st); err != nil {
		t.Fatal(err)
	}
	before := time.Now()
	w, _ := ob.start(t, "/obtain", orderBody(summaryID, set...))
	if w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	lines := ob.actionLines(t, ActionObtain)
	want := append(slices.Clone(orderSteps), StepHistory, StepBefore, StepDeploy, StepPending, StepReload, StepCheck, StepDone)
	if got := steps(lines); !slices.Equal(got, want) {
		t.Fatalf("étapes : %v", got)
	}
	if e := lines[7]; e.Env != EnvProduction || e.Result != ResultOK || e.Detail != "counted against the limit of § 6.4" || e.Cert == "" {
		t.Errorf("historique : %+v", e)
	}
	issued := ob.loadState(t).Issued
	if len(issued) != SameSetMax {
		t.Fatalf("historique : %+v", issued)
	}
	if last := issued[len(issued)-1]; !slices.Equal(last.Names, []string{"example.com", "webmail.example.com"}) ||
		last.At.Before(before) || last.At.After(time.Now()) {
		t.Errorf("obtenu : %+v", last)
	}
	if len(ob.prod.Orders()) != 1 || len(ob.ca.Orders()) != 0 {
		t.Errorf("commandes : production %d, essai %d", len(ob.prod.Orders()), len(ob.ca.Orders()))
	}

	// The limit is reached for this set: refused, with its fin line. The summary is not spent.
	ob.summary = &summary{id: "r-2", expires: time.Now().Add(time.Minute), env: EnvProduction, keyBits: 2048,
		names: slices.Clone(summaryNames), servedUntil: servedEnd}
	w = ob.do("POST", "/obtain", "jeton-essai", orderBody("r-2", "EXAMPLE.com", "webmail.example.com"))
	if rf := refusalOf(t, w); w.Code != http.StatusConflict || rf.Reason != ReasonLimit ||
		!strings.HasPrefix(rf.Message, "Already 4 certificates for these names in 7 days") {
		t.Errorf("limite : %d %s", w.Code, w.Body)
	}
	if ob.summary == nil || ob.summary.id != "r-2" {
		t.Errorf("récapitulatif : %+v", ob.summary)
	}
	lines = ob.actionLines(t, ActionObtain)
	if e := lines[len(lines)-1]; e.Step != StepDone || e.Result != ResultRefused || e.Code != ReasonLimit || e.Env != EnvProduction ||
		!slices.Equal(e.Names, []string{"example.com", "webmail.example.com"}) {
		t.Errorf("fin : %+v", e)
	}
	// Another set is not counted.
	if w, _ := ob.start(t, "/obtain", orderBody("r-2", "example.com")); w.Code != http.StatusAccepted {
		t.Errorf("autre jeu : %d %s", w.Code, w.Body)
	}
	// In staging, the history of production does not count.
	ob.summary = &summary{id: "r-3", expires: time.Now().Add(time.Minute), env: EnvStaging, keyBits: 2048,
		names: slices.Clone(summaryNames), servedUntil: servedEnd}
	if w, _ := ob.start(t, "/obtain", orderBody("r-3", "example.com", "webmail.example.com")); w.Code != http.StatusAccepted {
		t.Errorf("essai : %d %s", w.Code, w.Body)
	}
}

// The dry run: the whole order against the staging environment, whatever the summary's, and
// nothing deployed. The summary stays for "Obtenir".
func TestTry(t *testing.T) {
	ob := newObtainAgent(t, nil)
	ob.summary.env = EnvProduction
	w, op := ob.start(t, "/try", tryBody(summaryID, "example.com", "autodiscover.example.org"))
	if w.Code != http.StatusAccepted || op.Action != ActionTry || op.Env != EnvStaging {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	lines := ob.actionLines(t, ActionTry)
	if got := steps(lines); !slices.Equal(got, append(slices.Clone(orderSteps), StepDone)) {
		t.Fatalf("étapes : %v", got)
	}
	end := ob.status(t)
	if e := lines[len(lines)-1]; e.Result != ResultOK || e.Cert == "" || e.Cert != end.Operation.Cert || e.Env != EnvStaging ||
		e.Detail != "dry run: the certificate is thrown away; its key waits 24 h in the gestures' store, then goes" {
		t.Errorf("fin : %+v", e)
	}
	if end.Operation.Result != ResultOK || end.Operation.Step != StepOrder || end.Restart != nil {
		t.Errorf("état : %+v %+v", end.Operation, end.Restart)
	}
	if len(ob.deployed()) != 0 || len(ob.relance.requests()) != 0 || len(ob.ca.Orders()) != 1 || len(ob.prod.Orders()) != 0 {
		t.Errorf("déployé %d, rechargé, commandes %d", len(ob.deployed()), len(ob.ca.Orders()))
	}
	if got := ob.gestes.requests(); len(got) != 1 || !strings.Contains(got[0], `"gesture":"request"`) {
		t.Errorf("gestes : %q", got)
	}
	if ob.summary == nil || ob.summary.id != summaryID || len(ob.loadState(t).Issued) != 0 {
		t.Errorf("récapitulatif : %+v", ob.summary)
	}
	// "Obtenir" on the same summary is in production, without an account there.
	w = ob.do("POST", "/obtain", "jeton-essai", orderBody(summaryID, "example.com"))
	if rf := refusalOf(t, w); w.Code != http.StatusConflict || rf.Reason != ReasonNoAccount {
		t.Errorf("obtenir : %d %s", w.Code, w.Body)
	}
}

// What refuses an order: before its demande line, nothing is written; after it, the fin line says
// why. Nothing is asked of the gestures, the summary stays, and the lock is free.
func TestObtainRefusals(t *testing.T) {
	many := make([]string, acmegestes.MaxNames+1)
	for i := range many {
		many[i] = fmt.Sprintf("n%d.example.com", i)
	}
	for _, c := range []struct {
		name   string
		change func(*obtainAgent)
		body   string
		code   int
		reason string
		lines  bool   // the demande and fin lines are written
		detail string // the start of the message
	}{
		{"corps illisible", nil, `{"recapitulatif":1}`, 400, ReasonRequest, false, "unreadable request"},
		{"champ inconnu", nil, `{"recapitulatif":"r-essai","noms":["example.com"],"a_blanc":true}`, 400, ReasonRequest, false, "unreadable request"},
		{"aucun nom", nil, orderBody(summaryID), 400, ReasonRequest, false, "0 names chosen"},
		{"sans mode", nil, tryBody(summaryID, "example.com"), 400, ReasonRequest, false, `the mode "": automatic or manual`},
		{"mode inconnu", nil, bodyOf(ObtainBody{Summary: summaryID, Names: []string{"example.com"}, Mode: "auto"}), 400,
			ReasonRequest, false, `the mode "auto": automatic or manual`},
		{"trop de noms", nil, orderBody(summaryID, many...), 400, ReasonRequest, false, "101 names chosen"},
		{"occupé", func(ob *obtainAgent) { ob.act.Lock() }, orderBody(summaryID, "example.com"), 409, ReasonBusy, false, "another action"},
		{"sans récapitulatif", func(ob *obtainAgent) { ob.summary = nil }, orderBody(summaryID, "example.com"), 409, ReasonSummary, true,
			"this summary is not in the agent"},
		{"autre récapitulatif", nil, orderBody("r-autre", "example.com"), 409, ReasonSummary, true, "this summary"},
		{"récapitulatif échu", func(ob *obtainAgent) { ob.summary.expires = time.Now() }, orderBody(summaryID, "example.com"), 409,
			ReasonSummary, true, "this summary"},
		{"nom non proposé", nil, orderBody(summaryID, "example.com", "autre.example.com"), 400, ReasonRequest, true,
			"\"autre.example.com\" is not a name the checks offer"},
		{"nom deux fois", nil, orderBody(summaryID, "example.com", "webmail.example.com", "Webmail.example.com"), 400, ReasonRequest, true,
			"\"Webmail.example.com\" is chosen twice"},
		{"sans le serveur", nil, orderBody(summaryID, "webmail.example.com"), 400, ReasonRequest, true,
			"the server's name, example.com, is still in the certificate"},
		{"sans compte", func(ob *obtainAgent) { ob.summary.env = EnvProduction }, orderBody(summaryID, "example.com"), 409,
			ReasonNoAccount, true, "no account is registered for the production environment"},
		{"état illisible", func(ob *obtainAgent) {
			if err := os.WriteFile(filepath.Join(ob.state, stateFile), []byte("{"), 0o600); err != nil {
				panic(err)
			}
		}, orderBody(summaryID, "example.com"), 500, ReasonState, true, "Agent state"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ob := newObtainAgent(t, nil)
			if c.change != nil {
				c.change(ob)
			}
			kept := ob.summary
			w := ob.do("POST", "/obtain", "jeton-essai", c.body)
			ob.Wait()
			if rf := refusalOf(t, w); w.Code != c.code || rf.Reason != c.reason || !strings.HasPrefix(rf.Message, c.detail) {
				t.Errorf("%d %s", w.Code, w.Body)
			}
			lines := ob.actionLines(t, ActionObtain)
			switch {
			case !c.lines && len(lines) != 0:
				t.Errorf("lignes : %+v", lines)
			case c.lines && (!slices.Equal(steps(lines), []string{StepAsked, StepDone}) || lines[1].Code != c.reason ||
				lines[1].Result != map[bool]string{true: ResultRefused, false: ResultError}[c.code == 409] ||
				!strings.HasPrefix(lines[1].Detail, c.detail)):
				t.Errorf("lignes : %+v", lines)
			}
			if len(ob.gestes.requests()) != 0 || ob.summary != kept || ob.lastOperation() != nil {
				t.Errorf("gestes, récapitulatif %+v, opération %+v", ob.summary, ob.lastOperation())
			}
			if c.reason != ReasonBusy {
				if !ob.act.TryLock() {
					t.Fatal("verrou gardé")
				}
				ob.act.Unlock()
			}
		})
	}
}

// A port that still serves the old certificate: read again for a while, then a second reload, and
// the check again. Still old after it: an error, and nothing goes back.
func TestObtainStale(t *testing.T) {
	ob := newObtainAgent(t, func(ob *obtainAgent) { ob.set.stale = 1 })
	if w, _ := ob.start(t, "/obtain", orderBody(summaryID, "example.com")); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	lines := ob.actionLines(t, ActionObtain)
	tail := afterChain(t, lines)
	if !slices.Equal(tail, []string{StepBefore, StepDeploy, StepPending, StepReload, StepCheck, StepReload, StepCheck, StepDone}) {
		t.Fatalf("étapes : %v", tail)
	}
	first := lines[len(lines)-4]
	if first.Result != ResultError || first.Code != ReasonCheck || !strings.Contains(first.Detail, "993 serves "+ob.old) ||
		!strings.HasSuffix(first.Detail, "ports 993 do not serve the new certificate after 0 s: second reload") {
		t.Errorf("première vérification : %+v", first)
	}
	if e := lines[len(lines)-2]; e.Result != ResultOK || !strings.Contains(e.Detail, "993 ok") {
		t.Errorf("seconde vérification : %+v", e)
	}
	if reloads := ob.reloadTimes(); len(reloads) != 2 || reloads[1].Sub(reloads[0]) < ob.checkSpan-ob.checkPace {
		t.Errorf("rechargements : %v", reloads)
	}
	if op := ob.status(t).Operation; op.Result != ResultOK || op.Ports[2].Port != 993 || !op.Ports[2].OK {
		t.Errorf("opération : %+v", op)
	}

	ob = newObtainAgent(t, func(ob *obtainAgent) { ob.set.stale = 2 })
	if w, _ := ob.start(t, "/obtain", orderBody(summaryID, "example.com")); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	lines = ob.actionLines(t, ActionObtain)
	done := lines[len(lines)-1]
	msg := "ports 993 still do not serve the new certificate, after a second reload. The new one is " +
		"deployed and valid: nothing is rolled back"
	if done.Step != StepDone || done.Result != ResultError || done.Code != ReasonCheck || !strings.HasSuffix(done.Detail, msg) {
		t.Errorf("fin : %+v", done)
	}
	if len(ob.reloadTimes()) != 2 || len(ob.deployed()) != 1 {
		t.Errorf("rechargements %d", len(ob.reloadTimes()))
	}
	st := ob.status(t)
	if op := st.Operation; op.Result != ResultError || op.Reason != ReasonCheck || op.Message != msg || op.Ports[2].OK || st.Restart == nil {
		t.Errorf("opération : %+v, %+v", op, st.Restart)
	}
}

// A port that serves the new certificate a little after the reload: the agent reads the ports
// again, and one reload is enough.
func TestObtainLate(t *testing.T) {
	ob := newObtainAgent(t, func(ob *obtainAgent) { ob.set.late = 2 })
	// The reads stop at the third, which serves the new certificate: a long span keeps a slow run
	// (-race, a loaded machine) from reaching it first.
	ob.checkSpan = 10 * time.Second
	if w, _ := ob.start(t, "/obtain", orderBody(summaryID, "example.com")); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	lines := ob.actionLines(t, ActionObtain)
	tail := afterChain(t, lines)
	if !slices.Equal(tail, []string{StepBefore, StepDeploy, StepPending, StepReload, StepCheck, StepDone}) {
		t.Fatalf("étapes : %v", tail)
	}
	if c := lines[len(lines)-2]; c.Result != ResultOK || !strings.HasPrefix(c.Detail, "443 ok;") || !strings.Contains(c.Detail, "993 ok") ||
		!strings.HasSuffix(c.Detail, "ports read 3 times") {
		t.Errorf("vérification : %+v", c)
	}
	ob.mu.Lock()
	reads := ob.reads[443]
	ob.mu.Unlock()
	if n := len(ob.reloadTimes()); n != 1 || reads != 3 {
		t.Errorf("%d rechargements, 443 lu %d fois", n, reads)
	}
	if op := ob.status(t).Operation; op.Result != ResultOK || op.Ports[0].Port != 443 || !op.Ports[0].OK {
		t.Errorf("opération : %+v", op)
	}
}

// A deployment that fails, or that deploys another certificate, stops the order: nothing is
// reloaded, and no restart waits. A key without id stops it before the CA.
func TestObtainGestureFails(t *testing.T) {
	rollback := `{"ok":false,"erreur":"deploycrt a échoué","retour":{"vers":"precedent","empreinte":"` + fpDeployed + `","ok":true}}`
	other := `{"ok":true,"empreinte":"` + strings.Repeat("e", 64) + `"}`
	for _, c := range []struct {
		name   string
		set    func(*obtainSetup)
		step   string
		detail string
	}{
		{"retour", func(s *obtainSetup) { s.deploy = func(acmegestes.Request) string { return rollback } }, StepDeploy,
			"deploycrt a échoué; restored: the set that was in service"},
		{"autre empreinte", func(s *obtainSetup) { s.deploy = func(acmegestes.Request) string { return other } }, StepDeploy,
			`the deploy gesture says it deployed "eeee`},
		{"retour manqué", func(s *obtainSetup) {
			s.deploy = func(acmegestes.Request) string {
				return `{"ok":false,"erreur":"deploycrt a échoué","retour":{"vers":"auto-signe","ok":false}}`
			}
		}, StepDeploy, "deploycrt a échoué; the return to the self-signed one failed"},
		{"sans id", func(s *obtainSetup) { s.demande = `{"ok":true,"csr":"x"}` }, StepKey,
			"the request gesture returned neither the id of a pending key, nor its CSR"},
		{"sans CSR", func(s *obtainSetup) { s.demande = `{"ok":true,"id":"` + strings.Repeat("0a", 16) + `"}` }, StepKey,
			"the request gesture returned neither the id of a pending key, nor its CSR"},
		{"demande refusée", func(s *obtainSetup) { s.demande = `{"ok":false,"erreur":"8 keys already wait"}` }, StepKey,
			"8 keys already wait"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ob := newObtainAgent(t, func(ob *obtainAgent) { c.set(ob.set) })
			if w, _ := ob.start(t, "/obtain", orderBody(summaryID, "example.com")); w.Code != http.StatusAccepted {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			lines := ob.actionLines(t, ActionObtain)
			got := steps(lines)
			if got[len(got)-2] != c.step || got[len(got)-1] != StepDone {
				t.Fatalf("étapes : %v", got)
			}
			for _, e := range lines[len(lines)-2:] {
				if e.Result != ResultError || e.Code != ReasonGestures || !strings.Contains(e.Detail, c.detail) {
					t.Errorf("%+v", e)
				}
			}
			st := ob.status(t)
			if op := st.Operation; op.Result != ResultError || op.Reason != ReasonGestures || op.Step != c.step || st.Restart != nil {
				t.Errorf("opération : %+v, %+v", op, st.Restart)
			}
			if len(ob.relance.requests()) != 0 {
				t.Error("rechargé")
			}
			if c.step == StepKey && len(ob.ca.Orders()) != 0 {
				t.Error("commande passée")
			}
			if c.name == "retour" {
				if op := st.Operation; op.Rollback == nil || op.Rollback.To != acmegestes.RollbackPrevious || !op.Rollback.OK {
					t.Errorf("retour : %+v", op.Rollback)
				}
			}
		})
	}
}

// A restart that waits already stays as it is. Without the end of what LDAP and mailboxd serve,
// the new certificate's is kept, and the line says so.
func TestObtainPending(t *testing.T) {
	ob := newObtainAgent(t, nil)
	waiting := &Restart{Since: time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC), Expires: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
		Tried: time.Date(2026, 11, 2, 3, 0, 0, 0, time.UTC)}
	st := ob.loadState(t)
	st.Restart = waiting
	if err := ob.Store.Save(st); err != nil {
		t.Fatal(err)
	}
	if w, _ := ob.start(t, "/obtain", orderBody(summaryID, "example.com")); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// It keeps its date, its end and its try, and expects the certificate deployed now.
	deployed := ob.lastOperation().Cert
	if r := ob.loadState(t).Restart; r == nil || !r.Since.Equal(waiting.Since) || !r.Expires.Equal(waiting.Expires) ||
		!r.Tried.Equal(waiting.Tried) || !fingerprintHex.MatchString(deployed) || r.Cert != deployed {
		t.Errorf("redémarrage : %+v, déployé %q", r, deployed)
	}
	lines := ob.actionLines(t, ActionObtain)
	if e := lines[slices.IndexFunc(lines, func(e Event) bool { return e.Step == StepPending })]; e.Result != ResultOK ||
		e.Detail != "a restart is already waiting for the window, since "+day(waiting.Since.Local())+": it now waits for "+
			"this certificate; the one LDAP and mailboxd still serve ends on "+day(waiting.Expires.Local()) {
		t.Errorf("attente : %+v", e)
	}

	ob = newObtainAgent(t, nil)
	ob.summary.servedUntil = time.Time{}
	if w, _ := ob.start(t, "/obtain", orderBody(summaryID, "example.com")); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	block, _ := pem.Decode([]byte(ob.deployed()[0].Certificate))
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if r := ob.loadState(t).Restart; r == nil || !r.Expires.Equal(leaf.NotAfter) || r.Cert != ob.lastOperation().Cert {
		t.Errorf("redémarrage : %+v, fin %v", r, leaf.NotAfter)
	}
	lines = ob.actionLines(t, ActionObtain)
	if e := lines[slices.IndexFunc(lines, func(e Event) bool { return e.Step == StepPending })]; !strings.HasSuffix(e.Detail,
		"the end of the certificate LDAP and mailboxd still serve is not known: the new one's is kept, and the "+
			"expiry guard does not apply") {
		t.Errorf("attente : %q", e.Detail)
	}
}

// The state that does not write: before the deployment, nothing is deployed; after it, the reload
// and the check still run, and the order ends in error.
func TestObtainStateFails(t *testing.T) {
	ob := newObtainAgent(t, func(ob *obtainAgent) { ob.set.onDeploy = func() { _ = os.Chmod(ob.state, 0o750) } })
	open := func() { _ = os.Chmod(ob.state, 0o700) }
	t.Cleanup(open)
	if w, _ := ob.start(t, "/obtain", orderBody(summaryID, "example.com")); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	lines := ob.actionLines(t, ActionObtain)
	if got := afterChain(t, lines); !slices.Equal(got, []string{StepBefore, StepDeploy, StepPending, StepReload, StepCheck, StepDone}) {
		t.Fatalf("étapes : %v", got)
	}
	msg := "the pending restart of LDAP and mailboxd is not written, and the window will not do it: they must be restarted by hand"
	pending := lines[slices.IndexFunc(lines, func(e Event) bool { return e.Step == StepPending })]
	for _, e := range []Event{pending, lines[len(lines)-1]} {
		if e.Result != ResultError || e.Code != ReasonState || !strings.Contains(e.Detail, msg) {
			t.Errorf("%s : %+v", e.Step, e)
		}
	}
	if e := lines[len(lines)-2]; e.Result != ResultOK {
		t.Errorf("vérification : %+v", e)
	}
	// The record does not write either: the deployment's line says it, and stays ok.
	rec := "the certificate is deployed and in service, but the record of its renewal is not written: nothing will renew it"
	if e := lines[slices.IndexFunc(lines, func(e Event) bool { return e.Step == StepDeploy })]; e.Result != ResultOK ||
		!strings.Contains(e.Detail, "; the record of its renewal is not written: Agent state") {
		t.Errorf("déploiement : %+v", e)
	}
	open()
	if op := ob.status(t).Operation; op.Result != ResultError || op.Reason != ReasonState || !strings.HasPrefix(op.Message, rec) ||
		!strings.Contains(op.Message, "; and "+msg) {
		t.Errorf("opération : %+v", op)
	}
	if st := ob.loadState(t); st.Renewal != nil {
		t.Errorf("enregistrement : %+v", st.Renewal)
	}

	// In production, the history before the deployment.
	ob = newObtainAgent(t, nil)
	ob.production(t)
	t.Cleanup(func() { _ = os.Chmod(ob.state, 0o700) })
	ob.prod.SetHook(func(path string) {
		if strings.HasPrefix(path, "/finalize/") {
			_ = os.Chmod(ob.state, 0o750)
		}
	})
	if w, _ := ob.start(t, "/obtain", orderBody(summaryID, "example.com")); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	lines = ob.actionLines(t, ActionObtain)
	if got := afterChain(t, lines); !slices.Equal(got, []string{StepHistory, StepDone}) {
		t.Fatalf("étapes : %v", got)
	}
	if e := lines[len(lines)-1]; e.Code != ReasonState || !strings.Contains(e.Detail, "the certificate is obtained, but the limit's "+
		"history is not written: nothing is deployed") {
		t.Errorf("fin : %+v", e)
	}
	if len(ob.deployed()) != 0 {
		t.Error("déployé")
	}
}

// The agent stops: before deployer, the step under way is cut and the order stops there, the
// journal and the operation saying the stop, not the call cut; once deployer is sent, the reload
// and the check go to their end.
func TestObtainStops(t *testing.T) {
	for _, at := range []string{"/chal/", "/finalize/"} {
		ob := newObtainAgent(t, nil)
		ctx, cancel := context.WithCancel(context.Background())
		ob.Base = ctx
		ob.ca.SetHook(func(path string) {
			if strings.HasPrefix(path, at) {
				cancel()
			}
		})
		if w, _ := ob.start(t, "/obtain", orderBody(summaryID, "example.com")); w.Code != http.StatusAccepted {
			t.Fatalf("%s : %d %s", at, w.Code, w.Body)
		}
		const said = "the agent is stopping: the step under way is cut, and nothing follows"
		if op := ob.status(t).Operation; op.Result != ResultError || op.Reason != "stop" || op.Message != said ||
			len(ob.deployed()) != 0 {
			t.Errorf("%s : opération %+v, déployé %d", at, op, len(ob.deployed()))
		}
		lines := ob.actionLines(t, ActionObtain)
		if len(lines) < 2 {
			t.Fatalf("%s : %d lignes", at, len(lines))
		}
		cut, done := lines[len(lines)-2], lines[len(lines)-1]
		if cut.Result != ResultError || cut.Code != "stop" || !strings.HasSuffix(cut.Detail, said) {
			t.Errorf("%s : étape coupée %+v", at, cut)
		}
		if done.Step != StepDone || done.Result != ResultError || done.Code != "stop" || !strings.HasSuffix(done.Detail, said) {
			t.Errorf("%s : fin %+v", at, done)
		}
		for _, e := range lines {
			if strings.Contains(e.Detail, "ne répond pas") || strings.Contains(e.Detail, "context canceled") {
				t.Errorf("%s: %s dit %q", at, e.Step, e.Detail)
			}
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ob := newObtainAgent(t, func(ob *obtainAgent) { ob.set.onDeploy = cancel })
	ob.Base = ctx
	if w, _ := ob.start(t, "/obtain", orderBody(summaryID, "example.com")); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if op := ob.status(t).Operation; op.Result != ResultOK || len(ob.relance.requests()) != 1 || !op.Ports[0].OK {
		t.Errorf("opération : %+v", op)
	}
}

// GET /etat follows the order while it runs: it does not wait for the lock.
func TestObtainFollowed(t *testing.T) {
	seen := make(chan *httptest.ResponseRecorder, 1)
	ob := newObtainAgent(t, func(ob *obtainAgent) {
		ob.set.onDeploy = func() { seen <- ob.do("GET", "/state", "jeton-essai", "") }
	})
	if w, _ := ob.start(t, "/obtain", orderBody(summaryID, "example.com")); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var during stateAnswer
	if w := <-seen; w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &during) != nil {
		t.Fatalf("pendant : %d %s", w.Code, w.Body)
	}
	if op := during.Operation; op == nil || op.Step != StepDeploy || op.Result != "" || !op.Ended.IsZero() || op.Cert == "" {
		t.Errorf("pendant : %+v", op)
	}
	// Each answer is a copy: what was given does not change after.
	op := ob.lastOperation()
	op.Names[0], op.Ports[0].OK = "autre", false
	if again := ob.lastOperation(); again.Names[0] != "example.com" || !again.Ports[0].OK {
		t.Errorf("copie : %+v", again)
	}
}

// A line that cannot be written stops the order there, and the agent with it: the gesture after it
// is not sent.
func TestObtainJournalFails(t *testing.T) {
	deployFails := func(s *obtainSetup) {
		s.deploy = func(acmegestes.Request) string { return `{"ok":false,"erreur":"deploycrt a échoué"}` }
	}
	for _, c := range []struct {
		k                        int // the lines of the order written before the failure
		orders, deploys, reloads int
		step                     string // the step of the operation, once ended
		set                      func(*obtainSetup)
		msg                      string // the message, when it is not errUnwritten's
	}{
		{1, 0, 0, 0, StepKey, nil, ""},
		{2, 1, 0, 0, StepOrder, nil, ""},
		{6, 1, 0, 0, StepBefore, nil, ""},
		{7, 1, 1, 0, StepDeploy, nil, ""},
		{8, 1, 1, 0, StepPending, nil, ""},
		{9, 1, 1, 1, StepReload, nil, ""},
		{10, 1, 1, 1, StepCheck, nil, ""},
		{11, 1, 1, 1, StepCheck, nil, errDoneUntraced.Error()},
		// deployer fails, then its fin line does not write: the failure before it is said.
		{8, 1, 1, 0, StepDeploy, deployFails, errStopped.Error() + ". Before that: deploycrt a échoué"},
	} {
		t.Run(fmt.Sprint(c.k, c.step), func(t *testing.T) {
			ob := newObtainAgent(t, func(ob *obtainAgent) {
				if c.set != nil {
					c.set(ob.set)
				}
			})
			ob.Journal.Close()
			h := &closeAfter{k: c.k}
			j, err := OpenJournal(ob.journal, slog.New(h), nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { j.Close() })
			h.j, ob.Journal = j, j
			if w, _ := ob.start(t, "/obtain", orderBody(summaryID, "example.com")); w.Code != http.StatusAccepted {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if n := len(ob.actionLines(t, ActionObtain)); n != c.k {
				t.Errorf("lignes : %d", n)
			}
			if len(ob.ca.Orders()) != c.orders || len(ob.deployed()) != c.deploys || len(ob.relance.requests()) != c.reloads {
				t.Errorf("commandes %d, déployé %d, rechargé %d", len(ob.ca.Orders()), len(ob.deployed()), len(ob.relance.requests()))
			}
			op := ob.lastOperation()
			msg := errUnwritten.Error()
			if c.msg != "" {
				msg = c.msg
			}
			if op.Result != ResultError || op.Reason != ReasonJournal || op.Message != msg || op.Step != c.step ||
				len(ob.stopCalls()) != 1 {
				t.Errorf("opération : %+v, arrêts %d", op, len(ob.stopCalls()))
			}
		})
	}

	// The demande line itself: 503, and nothing starts.
	ob := newObtainAgent(t, nil)
	ob.Journal.Close()
	w := ob.do("POST", "/obtain", "jeton-essai", orderBody(summaryID, "example.com"))
	ob.Wait()
	if rf := refusalOf(t, w); w.Code != http.StatusServiceUnavailable || rf.Reason != ReasonJournal || rf.Message != errNothingDone.Error() ||
		ob.lastOperation() != nil || ob.summary == nil {
		t.Errorf("%d %s", w.Code, w.Body)
	}

	// A refusal whose fin line does not write: 503 too, not the refusal.
	ob = newObtainAgent(t, nil)
	ob.Journal.Close()
	h := &closeAfter{k: 1}
	j, err := OpenJournal(ob.journal, slog.New(h), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	h.j, ob.Journal = j, j
	w = ob.do("POST", "/obtain", "jeton-essai", orderBody("r-autre", "example.com"))
	ob.Wait()
	if rf := refusalOf(t, w); w.Code != http.StatusServiceUnavailable || rf.Reason != ReasonJournal || rf.Message != errNothingDone.Error() ||
		len(ob.actionLines(t, ActionObtain)) != 1 || len(ob.stopCalls()) != 1 {
		t.Errorf("refus sans fin : %d %s", w.Code, w.Body)
	}
}

// recharger that fails: the line says it, the order ends there, and the restart still waits.
func TestObtainReloadFails(t *testing.T) {
	ob := newObtainAgent(t, func(ob *obtainAgent) {
		ob.set.reload = `{"ok":false,"erreur":"zmproxyctl reload a échoué","etapes":[{"commande":"zmproxyctl reload","code":1}]}`
	})
	if w, _ := ob.start(t, "/obtain", orderBody(summaryID, "example.com")); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	lines := ob.actionLines(t, ActionObtain)
	if got := afterChain(t, lines); !slices.Equal(got, []string{StepBefore, StepDeploy, StepPending, StepReload, StepDone}) {
		t.Fatalf("étapes : %v", got)
	}
	for _, e := range lines[len(lines)-2:] {
		if e.Result != ResultError || e.Code != ReasonGestures || !strings.Contains(e.Detail, "zmproxyctl reload a échoué") {
			t.Errorf("%s : %+v", e.Step, e)
		}
	}
	if e := lines[len(lines)-2]; !strings.HasPrefix(e.Detail, "zmproxyctl reload: 1") {
		t.Errorf("rechargement : %q", e.Detail)
	}
	st := ob.status(t)
	if op := st.Operation; op.Result != ResultError || op.Reason != ReasonGestures || op.Step != StepReload || op.Ports != nil ||
		st.Restart == nil {
		t.Errorf("opération : %+v, %+v", op, st.Restart)
	}
	if len(ob.relance.requests()) != 1 {
		t.Errorf("rechargements : %d", len(ob.relance.requests()))
	}
}

// pending, at a fixed time: the line names the next window and the end still served; the state
// that cannot be read, or written, is an error.
func TestPending(t *testing.T) {
	now := time.Date(2027, 1, 10, 12, 0, 0, 0, time.Local)
	served := time.Date(2027, 2, 1, 12, 0, 0, 0, time.UTC)
	private := func() string {
		d := filepath.Join(t.TempDir(), "state")
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		return d
	}
	cert := &issued{Cert: &x509.Certificate{NotAfter: served.AddDate(0, 3, 0)}, Fingerprint: strings.Repeat("ab", 32)}
	a := &Agent{Store: &StateStore{Dir: private()}}
	detail, err := a.pending(&run{servedUntil: served}, cert, now)
	want := "restart of LDAP and mailboxd left to the window of " + day(DefaultWindow.Next(now).Local()) +
		"; the certificate LDAP and mailboxd still serve ends on " + day(served.Local())
	if err != nil || detail != want || !strings.HasPrefix(detail, "restart of LDAP and mailboxd left to the window of 2027-01-11 at ") {
		t.Errorf("%q %v", detail, err)
	}
	st, err := a.Store.Load()
	if err != nil || st.Restart == nil || !st.Restart.Since.Equal(now) || !st.Restart.Expires.Equal(served) ||
		st.Restart.Cert != cert.Fingerprint {
		t.Errorf("redémarrage : %+v %v", st.Restart, err)
	}

	dir := private()
	a = &Agent{Store: &StateStore{Dir: dir}}
	if err := os.WriteFile(filepath.Join(dir, stateFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.pending(&run{servedUntil: served}, cert, now); err == nil || !strings.Contains(err.Error(), "unreadable") {
		t.Errorf("état illisible : %v", err)
	}

	if os.Geteuid() == 0 {
		t.Skip("root écrit dans un répertoire en 0500")
	}
	dir = private()
	a = &Agent{Store: &StateStore{Dir: dir}}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if _, err := a.pending(&run{servedUntil: served}, cert, now); err == nil {
		t.Error("état non écrit, sans erreur")
	}
}

func TestChosen(t *testing.T) {
	if got, err := chosen(summaryNames, []string{"WEBMAIL.example.com", "example.com"}); err != nil ||
		!slices.Equal(got, []string{"example.com", "webmail.example.com"}) {
		t.Errorf("%v %v", got, err)
	}
	if _, err := chosen(nil, []string{"example.com"}); err == nil || err.Error() != "the checks offer no name" {
		t.Errorf("%v", err)
	}
	long := strings.Repeat("a", 300)
	if _, err := chosen(summaryNames, []string{long}); err == nil || len(err.Error()) > 200 {
		t.Errorf("%v", err)
	}
}

// To order, or to try, the rights to act: a right missing, nothing is asked of the gestures.
func TestObtainRights(t *testing.T) {
	for _, path := range []string{"/obtain", "/try"} {
		ob := newObtainAgent(t, nil)
		m := newMailboxd(t, granting(infoOK, map[string]string{RightInstall: `{"Body":{"CheckRightResponse":{"allow":false}}}`}))
		ob.Rights = m.rights(t)
		body := orderBody(summaryID, "example.com")
		if path == "/try" {
			body = tryBody(summaryID, "example.com")
		}
		w := ob.do("POST", path, "jeton-essai", body)
		ob.Wait()
		if rf := refusalOf(t, w); w.Code != http.StatusForbidden || rf.Reason != ReasonRight || rf.Right != RightInstall {
			t.Errorf("%s : %d %s", path, w.Code, w.Body)
		}
		if len(ob.gestes.requests()) != 0 || ob.lastOperation() != nil || ob.summary == nil {
			t.Errorf("%s : gestes, opération %+v", path, ob.lastOperation())
		}
	}
}

func TestOrderTexts(t *testing.T) {
	if every, within := (&Agent{}).checkTimes(); every != 2*time.Second || within != 15*time.Second {
		t.Errorf("vérification : toutes les %v, pendant %v", every, within)
	}
	if every, within := (&Agent{checkPace: time.Millisecond, checkSpan: time.Second}).checkTimes(); every != time.Millisecond ||
		within != time.Second {
		t.Errorf("vérification, essai : toutes les %v, pendant %v", every, within)
	}
	if got := servedText([]Served{{Port: 443, Fingerprint: "ab"}, {Port: 25, Error: "refusé"}}); got != "443 ab; 25 without a certificate (refusé)" {
		t.Errorf("%q", got)
	}
	got := checkedText([]Checked{{Served: Served{Port: 443, Fingerprint: "ab"}, OK: true}, {Served: Served{Port: 993, Fingerprint: "cd"}},
		{Served: Served{Port: 25, Error: "refusé"}}, {Served: Served{Port: 636}, Skipped: true}})
	if got != "443 ok; 993 serves cd; 25 without a certificate (refusé); 636 skipped" {
		t.Errorf("%q", got)
	}
	if got := stepsText([]acmegestes.Step{{Command: "a", Code: 0}, {Command: "b", Code: 2}}); got != "a: 0; b: 2" {
		t.Errorf("%q", got)
	}
	for _, c := range []struct {
		r    *acmegestes.Rollback
		want string
	}{
		{nil, ""},
		{&acmegestes.Rollback{To: acmegestes.RollbackPrevious, OK: true}, "restored: the set that was in service"},
		{&acmegestes.Rollback{To: acmegestes.RollbackSelf, OK: true}, "restored: the self-signed one"},
		{&acmegestes.Rollback{To: acmegestes.RollbackPrevious}, "the return to the set that was in service failed"},
		{&acmegestes.Rollback{To: acmegestes.RollbackSelf}, "the return to the self-signed one failed"},
	} {
		if got := rollbackText(c.r); got != c.want {
			t.Errorf("%+v : %q", c.r, got)
		}
	}
	if got := portList([]int{25, 587}); got != "25, 587" {
		t.Errorf("%q", got)
	}
}

// TestStopBound: from deployer, revenir or auto-signe to the end, a deployment goes on while the
// agent stops: the gesture, then twice a reload and its check, a reading taking at most
// probeTimeout per port. The agent's unit says that worst case, and waits longer at its stop. The
// automatic renewal follows the same steps from deployer (TestRenewStopsAfterDeploy); before it,
// the stop cuts it (TestRenewStops).
func TestStopBound(t *testing.T) {
	var gesture time.Duration
	for _, g := range []string{acmegestes.GestureDeploy, acmegestes.GestureRevert, acmegestes.GestureSelf} {
		_, wait, _ := acmegestes.Wait(g)
		gesture = max(gesture, wait)
	}
	_, reload, _ := acmegestes.Wait(acmegestes.GestureReload)
	worst := gesture + 2*(reload+checkFor+time.Duration(len(AfterReload))*probeTimeout)
	b := shippedUnit(t, "fluid-ng-admin-acme.service")
	unit := string(b)
	if said := fmt.Sprintf("from deployer to the end, %d s at worst", int(worst/time.Second)); !strings.Contains(unit, said) {
		t.Errorf("l'unité ne dit pas %q", said)
	}
	var stop []time.Duration
	for _, line := range strings.Split(unit, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "TimeoutStopSec="); ok {
			d, err := time.ParseDuration(v)
			if err != nil {
				t.Fatalf("TimeoutStopSec=%q : %v", v, err)
			}
			stop = append(stop, d)
		}
	}
	if len(stop) != 1 || stop[0] < worst+acmegestes.Margin {
		t.Errorf("TimeoutStopSec %v, pour %s au pire", stop, worst)
	}
}

// shippedUnit reads a systemd unit of the package the release ships, in the directory the environment
// names. The front keeps no copy of these units: without the variable the test is skipped, and says so.
func shippedUnit(t *testing.T, name string) []byte {
	t.Helper()
	dir := os.Getenv("ZCSNG_UNITES_ADMIN")
	if dir == "" {
		t.Skip("ZCSNG_UNITES_ADMIN is not set: the shipped units are not read")
	}
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}
