// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acme/acmetest"
	"github.com/fluid-ng/modules/front/internal/auditchain"
)

// The agent itself, run as a process: the test binary, started again with envAgent, runs main.
// envLimit bounds the size of each file it writes (RLIMIT_FSIZE): a real journal on a real file,
// whose next write fails.
const (
	envAgent = "FLUIDNG_ACME_ESSAI_AGENT"
	envLimit = "FLUIDNG_ACME_ESSAI_TAILLE"
)

func TestMain(m *testing.M) {
	if os.Getenv(envAgent) != "1" {
		os.Exit(m.Run())
	}
	if s := os.Getenv(envLimit); s != "" {
		n, err := strconv.ParseUint(s, 10, 64)
		var lim syscall.Rlimit
		if err == nil {
			err = syscall.Getrlimit(syscall.RLIMIT_FSIZE, &lim)
		}
		if err == nil {
			lim.Cur = n
			err = syscall.Setrlimit(syscall.RLIMIT_FSIZE, &lim)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "essai : RLIMIT_FSIZE :", err)
			os.Exit(3)
		}
	}
	main()
}

// mailboxd: a fake administration port that grants every right, and the authority of its
// certificate (example.com, as in httptest's).
func mailboxd(t *testing.T) (port int, ca string) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case bytes.Contains(raw, []byte(`"GetInfoRequest"`)):
			_, _ = io.WriteString(w, `{"Body":{"GetInfoResponse":{"id":"6d2c3f6e","name":"admin@example.org"}}}`)
		case bytes.Contains(raw, []byte(`"CheckRightRequest"`)):
			_, _ = io.WriteString(w, `{"Body":{"CheckRightResponse":{"allow":true}}}`)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(srv.Close)
	ca = filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	return srv.Listener.Addr().(*net.TCPAddr).Port, ca
}

// agent is one run of the agent, in a directory of its own.
type agent struct {
	cmd                     *exec.Cmd
	journal, state, console string
	stderr                  syncBuffer
	exited                  chan struct{} // closed once the process is waited for
	err                     error
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// startAgent starts the agent against the fake mailboxd, its files bounded to limit bytes when it
// is not 0, and waits for console.sock.
func startAgent(t *testing.T, port int, ca string, limit int) *agent {
	t.Helper()
	return startAgentConf(t, port, ca, limit, "", "")
}

// noDirectory: an acme.conf whose directories are never reached: a closed port on loopback.
const noDirectory = "annuaire_production = https://127.0.0.1:1/dir\nannuaire_essai = https://127.0.0.1:1/dir\n"

// writeConf writes an acme.conf in dir.
func writeConf(t *testing.T, dir, conf string) string {
	t.Helper()
	p := filepath.Join(dir, "acme.conf")
	if err := os.WriteFile(p, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// startAgentConf is startAgent with conf for acme.conf, "" being noDirectory, state for etat.json
// when it is not "", and extra options.
func startAgentConf(t *testing.T, port int, ca string, limit int, conf, state string, extra ...string) *agent {
	t.Helper()
	// Short: the path of a unix socket is bounded (104 bytes on macOS).
	dir, err := os.MkdirTemp("", "acme")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	a := &agent{journal: filepath.Join(dir, "acme.jsonl"), state: filepath.Join(dir, "etat"),
		console: filepath.Join(dir, "c.sock"), exited: make(chan struct{})}
	if err := os.Mkdir(a.state, 0o700); err != nil {
		t.Fatal(err)
	}
	if state != "" {
		if err := os.WriteFile(filepath.Join(a.state, "etat.json"), []byte(state), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if conf == "" {
		conf = noDirectory
	}
	a.cmd = exec.Command(os.Args[0], append([]string{"-ecoute", "unix:" + a.console, "-defi", "unix:" + filepath.Join(dir, "d.sock"),
		"-etat", a.state, "-journal", a.journal, "-zimbra-nom", "example.com", "-zimbra-ca", ca,
		"-zimbra-port", strconv.Itoa(port), "-acme-conf", writeConf(t, dir, conf)}, extra...)...)
	// Outside systemd, whatever runs the tests: the copies go to the process log.
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "JOURNAL_STREAM", "INVOCATION_ID", "LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES", "STATE_DIRECTORY", envLimit:
			continue
		}
		a.cmd.Env = append(a.cmd.Env, kv)
	}
	a.cmd.Env = append(a.cmd.Env, envAgent+"=1")
	if limit > 0 {
		a.cmd.Env = append(a.cmd.Env, envLimit+"="+strconv.Itoa(limit))
	}
	a.cmd.Stderr = &a.stderr
	if err := a.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { a.err = a.cmd.Wait(); close(a.exited) }()
	t.Cleanup(func() {
		_ = a.cmd.Process.Kill()
		<-a.exited
	})
	deadline := time.Now().Add(10 * time.Second)
	for {
		c, err := net.Dial("unix", a.console)
		if err == nil {
			c.Close()
			return a
		}
		select {
		case <-a.exited:
			t.Fatalf("l'agent s'est arrêté au démarrage : %v\n%s", a.err, a.stderr.String())
		case <-time.After(20 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatalf("console.sock ne répond pas\n%s", a.stderr.String())
		}
	}
}

// exitCode waits for the agent to stop by itself.
func (a *agent) exitCode(t *testing.T) int {
	t.Helper()
	select {
	case <-a.exited:
	case <-time.After(15 * time.Second):
		t.Fatalf("l'agent ne s'arrête pas\n%s", a.stderr.String())
	}
	var ee *exec.ExitError
	switch {
	case a.err == nil:
		return 0
	case errors.As(a.err, &ee):
		return ee.ExitCode()
	}
	t.Fatalf("%v", a.err)
	return -1
}

func (a *agent) signal(t *testing.T, s os.Signal) {
	t.Helper()
	if err := a.cmd.Process.Signal(s); err != nil {
		t.Fatal(err)
	}
}

// putWindow asks for the window 02:00 for 2 h, as the console does.
func (a *agent) putWindow(t *testing.T) (int, map[string]string) {
	t.Helper()
	code, raw := a.ask(t, "PUT", "/fenetre", `{"heure":2,"duree":2}`)
	var body map[string]string
	_ = json.Unmarshal(raw, &body)
	return code, body
}

// ask sends a request of the console on console.sock, with a token.
func (a *agent) ask(t *testing.T, method, path, body string) (int, []byte) {
	t.Helper()
	c := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", a.console)
		}}}
	req, err := http.NewRequest(method, "http://fluid-ng-admin-acme"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Admin-Token", "jeton-essai")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("%v\n%s", err, a.stderr.String())
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func (a *agent) stateWritten(t *testing.T) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(a.state, "etat.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

// actions: the actions of the journal, once the agent has stopped: every line is whole.
func (a *agent) actions(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(a.journal)
	if err != nil {
		t.Fatal(err)
	}
	return parseActions(t, b)
}

// actionsSoFar: the actions of the lines written whole so far, while the agent runs. The journal is
// open before the console listens, and the start line is written after: the journal may be empty
// yet, or end in a line being written, and neither is a line yet.
func (a *agent) actionsSoFar(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(a.journal)
	if err != nil {
		t.Fatal(err)
	}
	return parseActions(t, b[:bytes.LastIndexByte(b, '\n')+1])
}

func parseActions(t *testing.T, b []byte) []string {
	t.Helper()
	if len(b) == 0 {
		return nil
	}
	var out []string
	for _, l := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		var e struct{ Action, Etape string }
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			t.Fatalf("ligne %q : %v", l, err)
		}
		out = append(out, strings.TrimSuffix(e.Action+" "+e.Etape, " "))
	}
	return out
}

// The window changes, and the run is in the journal from its start to its stop.
func TestAgentProcessWindow(t *testing.T) {
	port, ca := mailboxd(t)
	a := startAgent(t, port, ca, 0)
	if code, body := a.putWindow(t); code != http.StatusOK {
		t.Fatalf("%d %v\n%s", code, body, a.stderr.String())
	}
	b, err := os.ReadFile(filepath.Join(a.state, "etat.json"))
	if err != nil || !bytes.Contains(b, []byte(`"heure": 2`)) {
		t.Fatalf("état %s %v", b, err)
	}
	a.signal(t, syscall.SIGTERM)
	if code := a.exitCode(t); code != 0 {
		t.Fatalf("code %d\n%s", code, a.stderr.String())
	}
	want := "agent.start|certificate.window demande|certificate.window fin|agent.stop"
	if got := strings.Join(a.actions(t), "|"); got != want {
		t.Errorf("journal : %s", got)
	}
	// Without -dns-racines nor -plages-publiques, the start line names no DNS nor range of its own.
	if b, err := os.ReadFile(a.journal); err != nil || bytes.Contains(b, []byte("DNS roots")) ||
		bytes.Contains(b, []byte("ranges held as public")) {
		t.Errorf("sans -dns-racines : %v\n%s", err, b)
	}
	if n, _, err := auditchain.Verify([]string{a.journal}); err != nil || n != 4 {
		t.Errorf("chaîne : %d %v", n, err)
	}
}

// The timer runs from the start of the agent: a window missed within 3 days of the expiry is an
// alert, at once, and the state keeps it said. The window is not open now, and the expiry is more
// than 24 h away: nothing is restarted, and no port is read. The state is in version 2, without a
// record: the passage has nothing to do, nor the renewal.
func TestAgentProcessTimer(t *testing.T) {
	now := time.Now()
	state := fmt.Sprintf(`{"version": 2, "fenetre": {"heure": %d, "duree": 1}, "redemarrage": {"depuis": %q, "expire": %q,
		"certificat": %q}}`, (now.Hour()+12)%24, now.Add(-5*24*time.Hour).Format(time.RFC3339),
		now.Add(40*time.Hour).Format(time.RFC3339), strings.Repeat("ab", 32))
	port, ca := mailboxd(t)
	a := startAgentConf(t, port, ca, 0, "", state)
	deadline := time.Now().Add(10 * time.Second)
	for !slices.Contains(a.actionsSoFar(t), "certificate.restart alerte") {
		if time.Now().After(deadline) {
			t.Fatalf("pas d'alerte : %v\n%s", a.actionsSoFar(t), a.stderr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	a.signal(t, syscall.SIGTERM)
	if code := a.exitCode(t); code != 0 {
		t.Fatalf("code %d\n%s", code, a.stderr.String())
	}
	want := "agent.start|certificate.restart alerte|agent.stop"
	if got := strings.Join(a.actions(t), "|"); got != want {
		t.Errorf("journal : %s", got)
	}
	if b, err := os.ReadFile(filepath.Join(a.state, "etat.json")); err != nil || !bytes.Contains(b, []byte(`"manquee"`)) ||
		bytes.Contains(b, []byte(`"essaye"`)) || bytes.Contains(b, []byte(`"force"`)) {
		t.Errorf("état %s %v", b, err)
	}
}

// The condition: the journal fails before an action. A first run gives the size of the start line;
// the second may write that much and no more, so that the line asking for the window cannot be
// written. The window is not changed, the console hears why, and the agent stops in error, saying
// so on its standard error.
func TestAgentProcessStopsWhenJournalFails(t *testing.T) {
	port, ca := mailboxd(t)
	first := startAgent(t, port, ca, 0)
	first.signal(t, syscall.SIGTERM)
	if code := first.exitCode(t); code != 0 {
		t.Fatalf("premier passage : code %d\n%s", code, first.stderr.String())
	}
	b, err := os.ReadFile(first.journal)
	if err != nil {
		t.Fatal(err)
	}
	startLine, _, _ := bytes.Cut(b, []byte("\n"))
	limit := len(startLine) + 1

	a := startAgent(t, port, ca, limit)
	code, body := a.putWindow(t)
	if code != http.StatusServiceUnavailable || body["raison"] != "journal" || !strings.Contains(body["message"], "nothing is done") {
		t.Errorf("réponse : %d %v", code, body)
	}
	if c := a.exitCode(t); c != 1 {
		t.Errorf("code %d, attendu 1", c)
	}
	t.Logf("sortie d'erreur de l'agent :\n%s", a.stderr.String())
	if !strings.Contains(a.stderr.String(), "fluid-ng-admin-acme: the journal is no longer written, the agent stops:") ||
		strings.Contains(a.stderr.String(), "the stop is not written") {
		t.Errorf("sortie d'erreur :\n%s", a.stderr.String())
	}
	if a.stateWritten(t) {
		t.Error("la fenêtre est changée sans sa ligne")
	}
	if fi, err := os.Stat(a.journal); err != nil || fi.Size() != int64(limit) {
		t.Errorf("journal : %v %v, attendu %d octets", fi, err, limit)
	}
	if got := strings.Join(a.actions(t), "|"); got != "agent.start" {
		t.Errorf("journal : %s", got)
	}
}

// The account, through the binary: acme.conf gives the directories and the extra roots, whose
// hash the start line carries; the account is registered on the staging directory only.
func TestAgentProcessAccount(t *testing.T) {
	port, ca := mailboxd(t)
	prod, staging := acmetest.New(t), acmetest.New(t)
	dir := t.TempDir()
	roots := filepath.Join(dir, "racines.pem")
	pemRoots := append(prod.RootsPEM(), staging.RootsPEM()...)
	if err := os.WriteFile(roots, pemRoots, 0o600); err != nil {
		t.Fatal(err)
	}
	// The bench's DNS roots are named at start; the account does not ask DNS.
	a := startAgentConf(t, port, ca, 0, "# essai\nannuaire_production = "+prod.Directory()+"\nannuaire_essai = "+
		staging.Directory()+"\nracines = "+roots+"\n", "", "-dns-racines", "127.0.0.1:8053,[::1]:8053",
		"-plages-publiques", "10.1.0.0/16, fd00::/8")
	code, raw := a.ask(t, "GET", "/compte?environnement=essai", "")
	if code != http.StatusOK || !bytes.Contains(raw, []byte(`"conditions_du_moment":"`+acmetest.TermsURL+`"`)) {
		t.Fatalf("lecture : %d %s\n%s", code, raw, a.stderr.String())
	}
	code, raw = a.ask(t, "POST", "/compte", `{"environnement":"essai","conditions":"`+acmetest.TermsURL+`","contact":"cert@example.org"}`)
	if code != http.StatusOK || !bytes.Contains(raw, []byte(`"enregistre":true`)) {
		t.Fatalf("enregistrement : %d %s\n%s", code, raw, a.stderr.String())
	}
	if regs := staging.Registrations(); len(regs) != 1 || regs[0].Status != http.StatusCreated {
		t.Errorf("essai : %+v", regs)
	}
	if n := prod.Requests("/dir") + prod.Requests("/new-account"); n != 0 {
		t.Errorf("la production reçoit %d demandes", n)
	}
	if fi, err := os.Stat(filepath.Join(a.state, "compte-essai.key")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("clé : %v %v", fi, err)
	}
	a.signal(t, syscall.SIGTERM)
	if code := a.exitCode(t); code != 0 {
		t.Fatalf("code %d\n%s", code, a.stderr.String())
	}
	want := "agent.start|certificate.acme.account demande|certificate.acme.account fin|agent.stop"
	if got := strings.Join(a.actions(t), "|"); got != want {
		t.Errorf("journal : %s", got)
	}
	b, err := os.ReadFile(a.journal)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(pemRoots)
	if first, _, _ := bytes.Cut(b, []byte("\n")); !bytes.Contains(first, []byte("directories "+prod.Directory()+" and "+staging.Directory())) ||
		!bytes.Contains(first, []byte("extra roots "+roots+", sha256 "+hex.EncodeToString(sum[:]))) ||
		!bytes.Contains(first, []byte("; DNS roots 127.0.0.1:8053,[::1]:8053; ranges held as public 10.1.0.0/16,fd00::/8")) {
		t.Errorf("ligne de démarrage : %s", first)
	}
}

// A rotation that fails stops the agent at once, in error.
func TestAgentProcessStopsWhenReopenFails(t *testing.T) {
	port, ca := mailboxd(t)
	a := startAgent(t, port, ca, 0)
	// console.sock opens before the start line: wait for it.
	for deadline := time.Now().Add(10 * time.Second); ; {
		if fi, err := os.Stat(a.journal); err == nil && fi.Size() > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("pas de ligne de démarrage")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := os.Rename(a.journal, a.journal+".1"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(a.journal, 0o700); err != nil {
		t.Fatal(err)
	}
	a.signal(t, syscall.SIGHUP)
	if c := a.exitCode(t); c != 1 {
		t.Errorf("code %d, attendu 1", c)
	}
	if !strings.Contains(a.stderr.String(), "the journal is no longer written, the agent stops") {
		t.Errorf("sortie d'erreur :\n%s", a.stderr.String())
	}
}

// What the agent refuses before it listens.
func TestRunRefuses(t *testing.T) {
	dir := t.TempDir()
	journalDir := filepath.Join(dir, "journal")
	if err := os.Mkdir(journalDir, 0o700); err != nil {
		t.Fatal(err)
	}
	junk := filepath.Join(dir, "rien.pem")
	if err := os.WriteFile(junk, []byte("pas un certificat\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Each its own journal, in dir: never the package's path. And never the package's acme.conf.
	n := 0
	journal := func() string { n++; return filepath.Join(dir, fmt.Sprintf("j%d.jsonl", n)) }
	conf := writeConf(t, dir, noDirectory)
	badConf := filepath.Join(dir, "mauvais.conf")
	if err := os.WriteFile(badConf, []byte("annuaire_production = http://127.0.0.1:1/dir\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		stateEnv string
		args     []string
		code     int
		says     string
	}{
		{"", []string{"-etat", dir, "-journal", journal()}, 2, "-zimbra-name is required"},
		{"", []string{"-etat", dir, "-journal", journal(), "-zimbra-nom", "example.com", "-zimbra-port", "70000"}, 2, "-zimbra-port"},
		{"", []string{"-journal", journal(), "-zimbra-nom", "example.com"}, 2, "neither -state nor $STATE_DIRECTORY"},
		// $STATE_DIRECTORY stands for -etat: the agent goes on, and stops at systemd's sockets.
		{dir, []string{"-journal", journal(), "-zimbra-nom", "example.com"}, 2, "-listen: systemd"},
		{"", []string{"-etat", dir, "-journal", journal(), "-zimbra-nom", "example.com", "-zimbra-ca", filepath.Join(dir, "absent.pem")}, 2, "-zimbra-ca"},
		{"", []string{"-etat", dir, "-journal", journal(), "-zimbra-nom", "example.com", "-zimbra-ca", junk}, 2, "no PEM certificate"},
		{"", []string{"-etat", dir, "-zimbra-nom", "example.com", "-journal", journalDir}, 1, "journal"},
		{"", []string{"-etat", dir, "-zimbra-nom", "example.com", "-journal", journal(), "-ecoute", "127.0.0.1:0"}, 2, "-listen systemd, or -listen unix:"},
		{"", []string{"-etat", dir, "-zimbra-nom", "example.com", "-journal", journal(), "-defi", "unix:/x"}, 2, "-challenge goes with -listen unix:"},
		{"", []string{"-etat", dir, "-zimbra-nom", "example.com", "-journal", journal(), "en-trop"}, 2, "is required"},
		{"", []string{"-etat", dir, "-zimbra-nom", "example.com", "-journal", journal(), "-acme-conf", filepath.Join(dir, "absent.conf")}, 2, "acme.conf: open"},
		{"", []string{"-etat", dir, "-zimbra-nom", "example.com", "-journal", journal(), "-acme-conf", badConf}, 2, "https://"},
		{"", []string{"-etat", dir, "-zimbra-nom", "example.com", "-journal", journal(), "-dns-racines", "192.0.2.1"}, 2, "-dns-roots: \"192.0.2.1\" is not an address:port"},
		{"", []string{"-etat", dir, "-zimbra-nom", "example.com", "-journal", journal(), "-plages-publiques", "10.1.0.0/16"}, 2, "-public-ranges goes with -dns-roots"},
		{"", []string{"-etat", dir, "-zimbra-nom", "example.com", "-journal", journal(), "-dns-racines", "127.0.0.1:8053", "-plages-publiques", "8.8.8.0/24"}, 2, "-public-ranges: \"8.8.8.0/24\" is not in"},
	} {
		t.Setenv("STATE_DIRECTORY", c.stateEnv)
		var stderr bytes.Buffer
		// The last -acme-conf given counts: the cases on acme.conf give theirs after this one.
		code := run(context.Background(), append([]string{"-acme-conf", conf}, c.args...), &stderr, nil)
		if code != c.code || !strings.Contains(stderr.String(), c.says) {
			t.Errorf("%v : code %d, %q", c.args, code, stderr.String())
		}
	}
}

func TestParseRoots(t *testing.T) {
	if got, err := parseRoots(""); got != nil || err != nil {
		t.Errorf("vide : %v %v", got, err)
	}
	got, err := parseRoots("127.0.0.1:8053, [2001:db8::1]:53")
	if err != nil || len(got) != 2 || got[0].String() != "127.0.0.1:8053" || got[1].String() != "[2001:db8::1]:53" {
		t.Errorf("%v %v", got, err)
	}
	thirteen := strings.TrimSuffix(strings.Repeat("192.0.2.1:53,", 13), ",")
	if got, err := parseRoots(thirteen); err != nil || len(got) != 13 {
		t.Errorf("treize : %d %v", len(got), err)
	}
	for _, bad := range []string{"192.0.2.1", "192.0.2.1:0", "exemple.org:53", "192.0.2.1:53,", thirteen + ",192.0.2.1:53"} {
		if _, err := parseRoots(bad); err == nil {
			t.Errorf("%q accepté", bad)
		}
	}
}

// -plages-publiques: private ranges only, in their masked form, four at most.
func TestParseRanges(t *testing.T) {
	if got, err := parseRanges(""); got != nil || err != nil {
		t.Errorf("vide : %v %v", got, err)
	}
	got, err := parseRanges(" 10.1.0.0/16 ,172.16.0.0/12, 192.168.5.0/24,fd00::/8")
	if err != nil || rangeList(got) != "10.1.0.0/16,172.16.0.0/12,192.168.5.0/24,fd00::/8" {
		t.Errorf("%v %v", got, err)
	}
	// Each block whole, and the shared space of 100.64.0.0/10.
	for _, ok := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "100.127.255.0/24",
		"fc00::/7", "fdff:ffff::/32", "10.1.2.3/32"} {
		if got, err := parseRanges(ok); err != nil || len(got) != 1 || got[0].String() != ok {
			t.Errorf("%q : %v %v", ok, got, err)
		}
	}
	for bad, says := range map[string]string{
		"10.1.2.0":            "is not a range",
		"exemple.org/24":      "is not a range",
		"10.1.0.0/16,":        "is not a range",
		"fe80::%eth0/64":      "is not a range",
		"10.1.2.3/16":         "\"10.1.2.3/16\" is written 10.1.0.0/16",
		"8.8.8.0/24":          "is not in 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 100.64.0.0/10 or fc00::/7",
		"0.0.0.0/0":           "is not in",
		"10.0.0.0/7":          "is not in",
		"172.32.0.0/16":       "is not in",
		"100.128.0.0/16":      "is not in",
		"127.0.0.0/8":         "is not in",
		"169.254.0.0/16":      "is not in",
		"192.0.2.0/24":        "is not in",
		"::/0":                "is not in",
		"fc00::/6":            "is not in",
		"fe80::/10":           "is not in",
		"2001:db8::/32":       "is not in",
		"::ffff:10.0.0.0/104": "is not in",
		"10.1.0.0/16,10.2.0.0/16,10.3.0.0/16,10.4.0.0/16,10.5.0.0/16": "5 ranges, at most 4",
	} {
		if got, err := parseRanges(bad); err == nil || got != nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%q : %v %v", bad, got, err)
		}
	}
}
