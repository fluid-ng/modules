// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// passageKey: one RSA key of 2048 bits for the certificates of these tests.
var passageKey = sync.OnceValues(func() (*rsa.PrivateKey, error) { return rsa.GenerateKey(rand.Reader, 2048) })

// rsaCert: a certificate of the kind the agent orders, for names, from nb to na, and its
// fingerprint.
func rsaCert(t *testing.T, serial int64, nb, na time.Time, names ...string) (*tls.Certificate, string) {
	t.Helper()
	key, err := passageKey()
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: names[0]},
		DNSNames:     names,
		NotBefore:    nb,
		NotAfter:     na,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(der)
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, hex.EncodeToString(sum[:])
}

// passageAgent: an agent whose state reads in version 1, whose 443 serves cert (nothing when nil),
// and whose clock reads at. The draws give 0 unless rnd says otherwise.
type passageAgent struct {
	*testAgent
	ports *fakePorts
	mu    sync.Mutex
	cert  *tls.Certificate
	at    time.Time
}

const stateV1 = `{"version":1,"fenetre":{"heure":3,"duree":1}}` + "\n"

func newPassageAgent(t *testing.T, cert *tls.Certificate) *passageAgent {
	t.Helper()
	pa := &passageAgent{testAgent: newTestAgent(t, newMailboxd(t, granting(infoOK, nil))), cert: cert,
		at: time.Now().UTC().Truncate(time.Second)}
	pa.ports = &fakePorts{servers: map[netip.AddrPort]server{hp("127.0.0.1:443"): func(c net.Conn) {
		pa.mu.Lock()
		cert := pa.cert
		pa.mu.Unlock()
		if cert != nil {
			script(t, cert)(c)
		}
	}}}
	pa.Ports = &Prober{ServerName: "example.com", Dial: pa.ports.dial, Timeout: 2 * time.Second}
	pa.now = func() time.Time {
		pa.mu.Lock()
		defer pa.mu.Unlock()
		return pa.at
	}
	pa.rnd = func(time.Duration) time.Duration { return 0 }
	if err := os.WriteFile(filepath.Join(pa.state, stateFile), []byte(stateV1), 0o600); err != nil {
		t.Fatal(err)
	}
	return pa
}

func (pa *passageAgent) serve(cert *tls.Certificate) {
	pa.mu.Lock()
	defer pa.mu.Unlock()
	pa.cert = cert
}

func (pa *passageAgent) setClock(at time.Time) {
	pa.mu.Lock()
	defer pa.mu.Unlock()
	pa.at = at
}

// deployed writes the line of a deployment of fp that went through, as "Obtenir" writes it, and
// gives it back as written.
func (pa *passageAgent) deployed(t *testing.T, fp, command string) Event {
	t.Helper()
	e := Event{Command: command, Action: ActionObtain, Step: StepDeploy, Env: EnvProduction, Cert: fp, Result: ResultOK,
		Detail: "deployed; no set in service to keep as the previous one"}
	if err := pa.Trace(e); err != nil {
		t.Fatal(err)
	}
	lines := pa.lines(t)
	return lines[len(lines)-1]
}

// rotated writes lines in the file the rotation left at suffix.
func (pa *passageAgent) rotated(t *testing.T, suffix string, lines ...string) string {
	t.Helper()
	p := pa.journal + "-" + suffix
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// rotatedLine: a line of a rotated file.
func rotatedLine(e Event) string {
	b, err := json.Marshal(e)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func (pa *passageAgent) loaded(t *testing.T) State {
	t.Helper()
	st, err := pa.Store.Load()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func (pa *passageAgent) modeLines(t *testing.T) []Event {
	t.Helper()
	var out []Event
	for _, e := range pa.lines(t) {
		if e.Action == ActionMode {
			out = append(out, e)
		}
	}
	return out
}

// stateFileBytes: etat.json as it is on the disk.
func (pa *passageAgent) stateFileBytes(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(pa.state, stateFile))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The agent's certificate in a state of version 1: the first turn of the timer finds its
// deployment in the journal, and gives it its record, in automatic, due at its two thirds; the
// state is in version 2. Two lines, without an administrator, say it. The next turn reads
// nothing: neither 443 nor the journal. An administrator may then change its mode.
func TestPassage(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	nb := now.AddDate(0, 0, -10)
	cert, fp := rsaCert(t, 1, nb, nb.AddDate(0, 0, 90), "Example.com", "webmail.example.com")
	pa := newPassageAgent(t, cert)
	pa.setClock(now)
	dep := pa.deployed(t, fp, "c-commande")
	pa.wake(context.Background())

	st := pa.loaded(t)
	r := st.Renewal
	if st.Version != stateVersion || r == nil {
		t.Fatalf("état : %+v", st)
	}
	if r.Cert != fp || r.Env != EnvProduction || r.KeyBits != 2048 || strings.Join(r.Names, " ") != "example.com webmail.example.com" ||
		r.Typed != nil || r.Unchecked != nil || r.Mode != ModeAuto || r.ModeBy != nil || !r.ModeAt.Equal(now) ||
		!r.TakenOver.Equal(now) || !r.NotBefore.Equal(nb) || !r.NotAfter.Equal(nb.AddDate(0, 0, 90)) ||
		!r.Due.Equal(nb.AddDate(0, 0, 60)) || !r.Look.Equal(now.Add(11*time.Hour)) {
		t.Errorf("enregistrement : %+v", r)
	}
	lines := pa.modeLines(t)
	if len(lines) != 2 {
		t.Fatalf("%d lignes : %+v", len(lines), lines)
	}
	for i, e := range lines {
		if e.Admin != nil || e.Command == "" || e.Command != lines[0].Command || e.Cert != fp {
			t.Errorf("ligne %d : %+v", i, e)
		}
	}
	if e := lines[0]; e.Step != StepAsked || e.Detail != "move of the state to version 2, decision taken alone (§ 7): is the "+
		"certificate port 443 serves the agent's?" {
		t.Errorf("demande : %+v", e)
	}
	want := "the agent deployed it (order c-commande, on " + dep.T + "): it goes to automatic, the default rule; " +
		dueText(r) + "; the typed and unchecked names are established at the first renewal"
	if e := lines[1]; e.Step != StepDone || e.Result != ResultOK || e.Detail != want || e.Env != EnvProduction ||
		strings.Join(e.Names, " ") != "example.com webmail.example.com" {
		t.Errorf("fin : %+v\nattendu %q", e, want)
	}

	// The next turn, a minute after: nothing read, nothing written.
	dials, written := pa.ports.dials.Load(), pa.stateFileBytes(t)
	pa.setClock(now.Add(time.Minute))
	pa.wake(context.Background())
	if pa.ports.dials.Load() != dials || len(pa.modeLines(t)) != 2 || pa.stateFileBytes(t) != written {
		t.Errorf("tour suivant : %d connexions, %d lignes", pa.ports.dials.Load()-dials, len(pa.modeLines(t)))
	}

	if w := putMode(pa.testAgent, ModeManual); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if r := pa.loaded(t).Renewal; r.Mode != ModeManual || r.ModeBy == nil || r.ModeBy.ID != adminID || !r.TakenOver.Equal(now) {
		t.Errorf("mode : %+v", r)
	}
}

// Beyond its two thirds, or ended: the due date is drawn again, between one hour and 24 after the
// passage, never past half of what is left; an ended certificate is due one hour after, and the
// line says it is ended. The update starts no order in the minute after.
func TestPassageLate(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	zero := func(time.Duration) time.Duration { return 0 }
	full := func(n time.Duration) time.Duration { return n }
	for _, c := range []struct {
		name    string
		nb, na  time.Time
		rnd     func(time.Duration) time.Duration
		due     time.Time
		expired bool
	}{
		{"au-delà des 2/3, au plus tôt", now.AddDate(0, 0, -70), now.AddDate(0, 0, 20), zero, now.Add(time.Hour), false},
		{"au-delà des 2/3, au plus tard", now.AddDate(0, 0, -70), now.AddDate(0, 0, 20), full, now.Add(24 * time.Hour), false},
		{"10 h restantes", now.AddDate(0, 0, -90).Add(10 * time.Hour), now.Add(10 * time.Hour), full, now.Add(5 * time.Hour), false},
		{"expiré", now.AddDate(0, 0, -100), now.AddDate(0, 0, -10), full, now.Add(time.Hour), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			cert, fp := rsaCert(t, 2, c.nb, c.na, "example.com")
			pa := newPassageAgent(t, cert)
			pa.setClock(now)
			pa.rnd = c.rnd
			pa.deployed(t, fp, "c-commande")
			pa.wake(context.Background())
			r := pa.loaded(t).Renewal
			if r == nil || !r.Due.Equal(c.due) || r.Mode != ModeAuto {
				t.Fatalf("enregistrement : %+v, attendu l'échéance %v", r, c.due)
			}
			lines := pa.modeLines(t)
			if len(lines) != 2 {
				t.Fatalf("lignes : %+v", lines)
			}
			d := lines[1].Detail
			if !strings.Contains(d, dueText(r)+": the 2/3 deadline fell less than an hour after the move, it is "+
				"drawn again") {
				t.Errorf("fin : %q", d)
			}
			if got := strings.Contains(d, "; this certificate expired on "+day(c.na.Local())+"; "); got != c.expired {
				t.Errorf("expiré %v : %q", got, d)
			}
			pa.setClock(now.Add(time.Minute))
			pa.wake(context.Background())
			if n := len(pa.lines(t)); n != 3 {
				t.Errorf("la minute suivante : %d lignes", n)
			}
		})
	}
}

// The journal is read with its rotated files: the current one first, then the most recent; in each,
// the last deployment that went through. Lines of another action, of a failure, of another
// certificate, or too long to be the agent's, are passed.
func TestPassageRotated(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	cert, fp := rsaCert(t, 3, now.AddDate(0, 0, -10), now.AddDate(0, 0, 80), "example.com")
	pa := newPassageAgent(t, cert)
	pa.setClock(now)
	line := func(command, action, result, cert string) string {
		return rotatedLine(Event{T: "2026-11-01T10:00:00.000Z", ID: "x", Command: command, Action: action, Step: StepDeploy,
			Env: EnvStaging, Cert: cert, Result: result})
	}
	pa.rotated(t, "20261001", line("c-ancienne", ActionObtain, ResultOK, fp))
	// The line too long comes first: the reading takes up again at the next.
	pa.rotated(t, "20261101",
		`{"detail":"`+strings.Repeat("x", maxScanLine)+`","certificat":"`+fp+`"}`,
		line("c-renouvelee", ActionRenew, ResultOK, fp),
		line("c-echec", ActionObtain, ResultError, fp),
		line("c-autosigne", ActionSelf, ResultOK, fp),
		line("c-autre", ActionObtain, ResultOK, strings.Repeat("cd", 32)),
	)
	pa.wake(context.Background())
	r := pa.loaded(t).Renewal
	lines := pa.modeLines(t)
	if r == nil || r.Env != EnvStaging || len(lines) != 2 || !strings.HasPrefix(lines[1].Detail, "the agent deployed it (order "+
		"c-renouvelee, on 2026-11-01T10:00:00.000Z)") {
		t.Fatalf("enregistrement %+v, lignes %+v", r, lines)
	}
}

// A state still in version 1 meets lines written by the agent before the words went English: its trial
// environment is read as the staging one, and the record is made.
func TestPassageReadsALineWrittenBefore(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	cert, fp := rsaCert(t, 3, now.AddDate(0, 0, -10), now.AddDate(0, 0, 80), "example.com")
	pa := newPassageAgent(t, cert)
	pa.setClock(now)
	pa.rotated(t, "20261101", `{"t":"2026-11-01T10:00:00.000Z","id":"x","prec":"","commande":"c-ancienne",`+
		`"action":"certificat.acme.obtenir","etape":"deploiement","environnement":"essai","certificat":"`+fp+
		`","resultat":"ok"}`)
	pa.wake(context.Background())
	r := pa.loaded(t).Renewal
	if r == nil || r.Env != EnvStaging {
		t.Fatalf("record %+v", r)
	}
}

// Without a line of its deployment, the certificate 443 serves is not the agent's: the state goes
// to version 2 without a record, and the line says that nothing is renewed. So too for a key that
// is not RSA.
func TestPassageNotTheAgents(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	cert, _ := rsaCert(t, 4, now.AddDate(0, 0, -10), now.AddDate(0, 0, 80), "example.com")
	ec, ecFP := testCert(t, 5)
	for _, c := range []struct {
		name   string
		cert   *tls.Certificate
		line   string // the fingerprint of the deployment's line, if any
		prefix string
	}{
		{"sans ligne", cert, "", "no successful deployment line of \"Obtain\" or \"Renew\" carries this fingerprint in the " +
			"agent's journal, rotated files included: "},
		{"ligne d'un autre", cert, strings.Repeat("cd", 32), "no successful deployment line"},
		{"clé ECDSA", &ec, ecFP, "its key is not an RSA key, the only one the agent makes: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			pa := newPassageAgent(t, c.cert)
			pa.setClock(now)
			if c.line != "" {
				pa.deployed(t, c.line, "c-commande")
			}
			pa.wake(context.Background())
			st := pa.loaded(t)
			lines := pa.modeLines(t)
			if st.Version != stateVersion || st.Renewal != nil || len(lines) != 2 {
				t.Fatalf("état %+v, lignes %+v", st, lines)
			}
			if d := lines[1].Detail; lines[1].Result != ResultOK || !strings.HasPrefix(d, c.prefix) || !strings.HasSuffix(d,
				"no certificate of the agent is in service: nothing is renewed, and an order must be placed again") {
				t.Errorf("fin : %+v", lines[1])
			}
			if lines[1].Cert == "" || lines[1].Env != "" || lines[1].Names != nil {
				t.Errorf("fin : %+v", lines[1])
			}
			if w := putMode(pa.testAgent, ModeAuto); w.Code != http.StatusConflict {
				t.Errorf("mode : %d", w.Code)
			}
		})
	}
}

// What does not conclude leaves the state in version 1, and the next turn tries again: a 443 that
// gives no certificate, or a journal that does not read. Each failure is said once, by one alert,
// until a turn concludes.
func TestPassageWaits(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	cert, fp := rsaCert(t, 6, now.AddDate(0, 0, -10), now.AddDate(0, 0, 80), "example.com")

	pa := newPassageAgent(t, nil)
	pa.setClock(now)
	pa.deployed(t, fp, "c-commande")
	for range 2 {
		pa.wake(context.Background())
	}
	lines := pa.modeLines(t)
	if len(lines) != 1 || lines[0].Step != StepAlert || lines[0].Result != ResultError || lines[0].Code != ReasonSilent ||
		!strings.HasPrefix(lines[0].Detail, "The move of the state to version 2 waits: port 443 gives no certificate (") ||
		!strings.HasSuffix(lines[0].Detail, "). It is retried every minute.") {
		t.Fatalf("lignes : %+v", lines)
	}
	if pa.stateFileBytes(t) != stateV1 {
		t.Errorf("état : %s", pa.stateFileBytes(t))
	}
	pa.serve(cert)
	pa.wake(context.Background())
	if r := pa.loaded(t).Renewal; r == nil || r.Cert != fp || len(pa.modeLines(t)) != 3 || pa.saidPassage != nil {
		t.Errorf("après : %+v, %d lignes, %v", r, len(pa.modeLines(t)), pa.saidPassage)
	}

	pa = newPassageAgent(t, cert)
	pa.setClock(now)
	p := pa.rotated(t, "20261101", "{}")
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		pa.wake(context.Background())
	}
	lines = pa.modeLines(t)
	if len(lines) != 1 || lines[0].Step != StepAlert || lines[0].Code != ReasonRead ||
		!strings.HasPrefix(lines[0].Detail, "The move of the state to version 2 waits: the journal of the agent cannot be read: ") {
		t.Fatalf("lignes : %+v", lines)
	}
	if pa.stateFileBytes(t) != stateV1 {
		t.Errorf("état : %s", pa.stateFileBytes(t))
	}
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	pa.wake(context.Background())
	if st := pa.loaded(t); st.Version != stateVersion || st.Renewal != nil {
		t.Errorf("après : %+v", st)
	}

	// The state reads, but does not write.
	pa = newPassageAgent(t, cert)
	pa.setClock(now)
	pa.deployed(t, fp, "c-commande")
	if err := os.Chmod(pa.testAgent.state, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(pa.testAgent.state, 0o700) })
	for range 2 {
		pa.wake(context.Background())
	}
	lines = pa.modeLines(t)
	if len(lines) != 1 || lines[0].Step != StepAlert || lines[0].Code != ReasonState ||
		!strings.HasPrefix(lines[0].Detail, "The move of the state to version 2 does not write the state: ") {
		t.Fatalf("lignes : %+v", lines)
	}
	if pa.stateFileBytes(t) != stateV1 {
		t.Errorf("état : %s", pa.stateFileBytes(t))
	}
	if err := os.Chmod(pa.testAgent.state, 0o700); err != nil {
		t.Fatal(err)
	}
	pa.wake(context.Background())
	if r := pa.loaded(t).Renewal; r == nil || r.Cert != fp || len(pa.modeLines(t)) != 3 {
		t.Errorf("après : %+v, %d lignes", r, len(pa.modeLines(t)))
	}
}

// In version 1, the rest of the agent keeps the version: the window changes and the state stays in
// version 1. Another action holding the lock: the turn passes, reading nothing.
func TestPassageKeepsVersion(t *testing.T) {
	cert, fp := rsaCert(t, 7, time.Now().AddDate(0, 0, -10), time.Now().AddDate(0, 0, 80), "example.com")
	pa := newPassageAgent(t, cert)
	pa.deployed(t, fp, "c-commande")
	if w := pa.do("PUT", "/window", "jeton-essai", `{"heure":2,"duree":2}`); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if st := pa.loaded(t); st.Version != oldStateVersion || st.Window != (Window{Hour: 2, Hours: 2}) {
		t.Errorf("état : %+v", st)
	}
	before := pa.stateFileBytes(t)
	pa.act.Lock()
	pa.wake(context.Background())
	pa.act.Unlock()
	if pa.ports.dials.Load() != 0 || len(pa.modeLines(t)) != 0 || pa.stateFileBytes(t) != before {
		t.Errorf("verrou tenu : %d connexions, %d lignes", pa.ports.dials.Load(), len(pa.modeLines(t)))
	}
	pa.wake(context.Background())
	if st := pa.loaded(t); st.Version != stateVersion || st.Renewal == nil || st.Window != (Window{Hour: 2, Hours: 2}) {
		t.Errorf("passage : %+v", st)
	}
}

// The lines of the passage that do not write: the agent stops, and the state goes back to version
// 1 for its next start.
func TestPassageJournalFails(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	cert, fp := rsaCert(t, 8, now.AddDate(0, 0, -10), now.AddDate(0, 0, 80), "example.com")
	for _, k := range []int{0, 1} {
		t.Run(fmt.Sprint(k), func(t *testing.T) {
			pa := newPassageAgent(t, cert)
			pa.setClock(now)
			pa.deployed(t, fp, "c-commande")
			pa.Journal.Close()
			if k > 0 {
				h := &closeAfter{k: k, action: ActionMode}
				j, err := OpenJournal(pa.journal, slog.New(h), nil)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { j.Close() })
				h.j, pa.Journal = j, j
			}
			pa.wake(context.Background())
			if st := pa.loaded(t); st.Version != oldStateVersion || st.Renewal != nil {
				t.Errorf("état : %+v", st)
			}
			if n := len(pa.modeLines(t)); n != k || len(pa.stopCalls()) != 1 {
				t.Errorf("lignes %d, arrêts %d", n, len(pa.stopCalls()))
			}
		})
	}
}
