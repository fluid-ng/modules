// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin/demo"
)

// parseJournal reads a datagram of the native protocol back into fields.
func parseJournal(t *testing.T, b []byte) map[string]string {
	t.Helper()
	out := map[string]string{}
	for len(b) > 0 {
		nl := bytes.IndexByte(b, '\n')
		if nl < 0 {
			t.Fatalf("datagramme tronqué : %q", b)
		}
		line := b[:nl]
		if k, v, ok := bytes.Cut(line, []byte("=")); ok {
			out[string(k)] = string(v)
			b = b[nl+1:]
			continue
		}
		n := binary.LittleEndian.Uint64(b[nl+1 : nl+9])
		out[string(line)] = string(b[nl+9 : nl+9+int(n)])
		b = b[nl+9+int(n)+1:]
	}
	return out
}

func journalSocket(t *testing.T) (*net.UnixConn, string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "jnl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "socket")
	c, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c, path
}

// Each line reaches journald as one entry, with the file's exact bytes and searchable fields; the
// process log no longer gets it, which would make a second copy in the same journal.
func TestAuditCopiedToJournald(t *testing.T) {
	sock, path := journalSocket(t)
	j, err := DialJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	var logged bytes.Buffer
	file := filepath.Join(t.TempDir(), "audit.jsonl")
	a, err := OpenAudit(file, slog.New(slog.NewTextHandler(&logged, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	a.CopyTo(j)
	act, err := a.Begin(Event{ID: "e1", Admin: &Who{ID: "1", Name: "admin@exemple.test"}, IP: "203.0.113.7",
		Action: "compte.modifier", Target: &Target{Type: "account", Name: "camille.bernard@exemple.test"},
		Detail: "deux\nlignes"})
	if err != nil {
		t.Fatal(err)
	}
	act.End(nil, nil)

	sock.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1<<16)
	n, err := sock.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	f := parseJournal(t, buf[:n])
	lines, _ := os.ReadFile(file)
	first := strings.SplitN(string(lines), "\n", 2)[0]
	sum := sha256.Sum256([]byte(first))
	for k, want := range map[string]string{
		"SYSLOG_IDENTIFIER":       "fluid-ng-admin",
		"FLUIDNG_AUDIT_ACTION":    "compte.modifier",
		"FLUIDNG_AUDIT_PHASE":     "intention",
		"FLUIDNG_AUDIT_ADMIN":     "admin@exemple.test",
		"FLUIDNG_AUDIT_IP":        "203.0.113.7",
		"FLUIDNG_AUDIT_CIBLE":     "camille.bernard@exemple.test",
		"FLUIDNG_AUDIT_LIGNE":     first,
		"FLUIDNG_AUDIT_EMPREINTE": hex.EncodeToString(sum[:]),
		"MESSAGE":                 "audit compte.modifier intention",
	} {
		if f[k] != want {
			t.Errorf("%s = %q, attendu %q", k, f[k], want)
		}
	}
	n, err = sock.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if f := parseJournal(t, buf[:n]); f["FLUIDNG_AUDIT_RESULTAT"] != "ok" || f["FLUIDNG_AUDIT_PREC"] != hex.EncodeToString(sum[:]) {
		t.Errorf("résultat : %v", f)
	}
	if strings.Contains(logged.String(), "compte.modifier") {
		t.Errorf("ligne recopiée aussi dans le journal du processus : %s", logged.String())
	}
}

// A value holding a newline takes the binary form, or journald would cut it.
func TestJournalBinaryField(t *testing.T) {
	b := encodeJournal([][2]string{{"A", "un"}, {"B", "deux\nlignes"}, {"C", "trois"}})
	f := parseJournal(t, b)
	if f["A"] != "un" || f["B"] != "deux\nlignes" || f["C"] != "trois" {
		t.Errorf("%q", f)
	}
}

// journald gone: the file is written all the same, the failure is said once, and the lines not
// copied are counted, never written to the process log one by one (journald reads that stream too).
func TestJournaldDownKeepsTheFile(t *testing.T) {
	sock, path := journalSocket(t)
	j, err := DialJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	sock.Close() // journald gone
	var logged bytes.Buffer
	file := filepath.Join(t.TempDir(), "audit.jsonl")
	a, err := OpenAudit(file, slog.New(slog.NewTextHandler(&logged, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	a.CopyTo(j)
	for _, act := range []string{"connexion", "deconnexion"} {
		if err := a.Record(Event{ID: act, Action: act}); err != nil {
			t.Fatalf("une panne de journald ne doit pas arrêter la console : %v", err)
		}
	}
	b, _ := os.ReadFile(file)
	if !bytes.Contains(b, []byte(`"connexion"`)) || !bytes.Contains(b, []byte(`"deconnexion"`)) {
		t.Error("une ligne manque au fichier")
	}
	if n := strings.Count(logged.String(), "cannot copy to journald"); n != 1 {
		t.Errorf("la panne doit être dite une seule fois, l'a été %d : %s", n, logged.String())
	}
	if strings.Contains(logged.String(), `"connexion"`) || strings.Contains(logged.String(), `"deconnexion"`) {
		t.Errorf("une ligne a été recopiée dans le journal du processus : %s", logged.String())
	}
}

// journald absent at start, then up: the journal, made by OpenJournal without a connection, connects
// on its first send once journald reads. The lines missed meanwhile stay in the file; the count is
// said when a copy goes again.
func TestJournaldAbsentThenBack(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "socket")
	t.Setenv("INVOCATION_ID", "test") // under systemd: OpenJournal makes a journal, not yet connected
	j, err := OpenJournal(path)
	if err != nil || j == nil {
		t.Fatalf("OpenJournal : %v, %v", j, err)
	}
	defer j.Close()
	var logged bytes.Buffer
	file := filepath.Join(dir, "audit.jsonl")
	a, err := OpenAudit(file, slog.New(slog.NewTextHandler(&logged, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	a.CopyTo(j)
	// journald absent: the send fails, the line is counted missed, the file holds it.
	if err := a.Record(Event{ID: "avant", Action: "avant"}); err != nil {
		t.Fatal(err)
	}
	// journald up: a listener at the path. The next send connects and is read.
	sock, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	if err := a.Record(Event{ID: "apres", Action: "apres"}); err != nil {
		t.Fatal(err)
	}
	sock.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1<<16)
	n, err := sock.Read(buf)
	if err != nil {
		t.Fatalf("journald revenu n'a rien reçu : %v", err)
	}
	if f := parseJournal(t, buf[:n]); f["FLUIDNG_AUDIT_ACTION"] != "apres" {
		t.Errorf("reçu %q, attendu l'action apres", f["FLUIDNG_AUDIT_ACTION"])
	}
	// The recovery is said, with the one line missed while journald was absent.
	if !strings.Contains(logged.String(), "journald is read again") || !strings.Contains(logged.String(), "not_copied=1") {
		t.Errorf("la reprise et le compte manquent : %s", logged.String())
	}
}

// journald restarts at the same path: the connection made before aims at the old socket, dead. The
// send must close it and dial the new one. Every line after the restart arrives, the first of them
// through that second attempt, so a send that gives up after one try is caught.
func TestJournalReconnectsAfterRestart(t *testing.T) {
	sock, path := journalSocket(t)
	j, err := DialJournal(path) // the connection aims at sock
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	sock.Close()    // journald stops; the connection still aims at its dead socket
	os.Remove(path) // its socket file goes
	sock2, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer sock2.Close()
	for _, act := range []string{"un", "deux", "trois"} {
		if err := j.Send([]byte(act), Event{ID: act, Action: act}, "h", sendWait); err != nil {
			t.Fatalf("après le redémarrage, %s doit passer : %v", act, err)
		}
	}
	sock2.SetReadDeadline(time.Now().Add(2 * time.Second))
	got := map[string]bool{}
	buf := make([]byte, 1<<16)
	for range 3 {
		n, err := sock2.Read(buf)
		if err != nil {
			t.Fatalf("un datagramme manque (reçu %v) : %v", got, err)
		}
		got[parseJournal(t, buf[:n])["FLUIDNG_AUDIT_ACTION"]] = true
	}
	for _, act := range []string{"un", "deux", "trois"} {
		if !got[act] {
			t.Errorf("%s n'est pas arrivé après le redémarrage", act)
		}
	}
}

// A line too large for one datagram goes without it: the entry keeps its fields, says the line was
// left out, and the file holds it. (macOS: net.local.dgram.maxdgram is 2048; Linux: past wmem.)
func TestJournalOversizedLineDropped(t *testing.T) {
	sock, path := journalSocket(t)
	j, err := DialJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	huge := []byte(strings.Repeat("a", 1<<20)) // one mebibyte: past any datagram limit
	if err := j.Send(huge, Event{ID: "g", Action: "grande"}, "h", sendWait); err != nil {
		t.Fatalf("l'entrée doit passer sans la ligne : %v", err)
	}
	sock.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1<<21)
	n, err := sock.Read(buf)
	if err != nil {
		t.Fatalf("rien reçu : %v", err)
	}
	f := parseJournal(t, buf[:n])
	if f["FLUIDNG_AUDIT_ACTION"] != "grande" {
		t.Errorf("action %q", f["FLUIDNG_AUDIT_ACTION"])
	}
	if _, ok := f["FLUIDNG_AUDIT_LIGNE"]; ok {
		t.Error("la ligne trop grande ne doit pas être envoyée")
	}
	if _, ok := f["FLUIDNG_AUDIT_LIGNE_OMISE"]; !ok {
		t.Error("l'entrée doit dire que la ligne a été laissée")
	}
}

// After Close, a send is refused and nothing more reaches journald.
func TestJournalSendAfterClose(t *testing.T) {
	sock, path := journalSocket(t)
	j, err := DialJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	if err := j.Send([]byte("l"), Event{ID: "1", Action: "un"}, "h", sendWait); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("un envoi après Close doit rendre ErrClosed : %v", err)
	}
	sock.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	buf := make([]byte, 1<<16)
	if _, err := sock.Read(buf); err == nil {
		t.Error("journald a reçu quelque chose après Close")
	}
}

// Two outages in a row: the second recovery counts only the lines missed during the second, the
// first recovery having set the count back to zero.
func TestAuditSecondOutageCount(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "socket")
	listen := func() *net.UnixConn {
		c, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	drain := func(c *net.UnixConn) { // read what the recovery delivered, so the next outage starts clean
		c.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		buf := make([]byte, 1<<16)
		for {
			if _, err := c.Read(buf); err != nil {
				return
			}
		}
	}
	sock := listen()
	j, err := DialJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	var logged bytes.Buffer
	a, err := OpenAudit(filepath.Join(dir, "audit.jsonl"), slog.New(slog.NewTextHandler(&logged, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	a.CopyTo(j)
	rec := func(id string) {
		if err := a.Record(Event{ID: id, Action: id}); err != nil {
			t.Fatal(err)
		}
	}
	outage := func(sock *net.UnixConn, miss []string, back string) *net.UnixConn {
		sock.Close()
		os.Remove(path)
		for _, id := range miss {
			rec(id) // journald down: each is missed
		}
		again := listen() // journald back
		rec(back)         // reconnects, and says the recovery
		drain(again)
		return again
	}
	sock = outage(sock, []string{"a1", "a2"}, "r1")       // 2 missed
	sock = outage(sock, []string{"b1", "b2", "b3"}, "r2") // 3 missed
	_ = sock
	if !strings.Contains(logged.String(), "not_copied=2") {
		t.Errorf("la première reprise doit dire 2 : %s", logged.String())
	}
	if !strings.Contains(logged.String(), "not_copied=3") || strings.Contains(logged.String(), "not_copied=5") {
		t.Errorf("la seconde reprise doit dire 3, pas 5 : %s", logged.String())
	}
}

// Once journald is down, each copy waits only downWait, not the full sendWait: a copy that would
// block comes back fast. Shown only where a full buffer blocks (Linux); skipped otherwise.
func TestAuditShortWaitWhenDown(t *testing.T) {
	sock, path := journalSocket(t) // a listener no one reads: its buffer fills
	j, err := DialJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	_ = sock
	var logged bytes.Buffer
	a, err := OpenAudit(filepath.Join(t.TempDir(), "audit.jsonl"), slog.New(slog.NewTextHandler(&logged, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	a.CopyTo(j)
	pad := strings.Repeat("a", 8<<10)
	// Fill the buffer until one record blocks on its copy near sendWait: the console is then down.
	var blocked bool
	for i := 0; i < 50000 && !blocked; i++ {
		start := time.Now()
		if err := a.Record(Event{ID: "x", Action: "x", Detail: pad}); err != nil {
			t.Fatal(err)
		}
		if time.Since(start) > sendWait/2 {
			blocked = true // this copy blocked until its sendWait deadline: down is set now
		}
	}
	if !blocked {
		t.Skip("le tampon ne bloque pas ici ; l'attente courte se montre sous Linux")
	}
	// Down now: the next copy must wait only downWait, far under sendWait.
	start := time.Now()
	if err := a.Record(Event{ID: "y", Action: "y", Detail: pad}); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > sendWait/4 {
		t.Errorf("en panne, la copie a attendu %v, bien plus que downWait : l'attente n'est pas raccourcie", d)
	}
}

// A write that would block is bounded by the deadline: no audit line is held past it. Without the
// deadline the send blocks, so each one runs under a 5 s guard that fails fast rather than hang. On
// a system where a full datagram buffer is refused outright (not blocked), there is nothing to
// bound, and the test says so rather than fail.
func TestJournalWriteDeadline(t *testing.T) {
	_, path := journalSocket(t) // a listener no one reads: its buffer fills
	j, err := DialJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	line := []byte(strings.Repeat("a", 8<<10))
	e := Event{ID: "x", Action: "x"}
	for i := 0; i < 50000; i++ {
		done := make(chan error, 1)
		go func() { done <- j.Send(line, e, "h", 100*time.Millisecond) }()
		select {
		case err := <-done:
			if errors.Is(err, os.ErrDeadlineExceeded) {
				return // the deadline bounded a blocked write
			}
			if err != nil { // the buffer is refused outright on this system (macOS ENOBUFS)
				t.Skipf("le tampon est refusé sans bloquer (%v) : l'échéance se montre sous Linux", err)
			}
			// err == nil: the buffer is not full yet, keep filling it.
		case <-time.After(5 * time.Second):
			t.Fatal("l'envoi bloque au-delà de son échéance : pas de SetWriteDeadline")
		}
	}
	t.Skip("le tampon du socket ne s'est pas rempli ; l'échéance n'a pas pu être montrée ici")
}

// After a rotation made while the console was stopped, the new file is empty: the chain goes on
// from the newest rotated file, so that the files still verify end to end.
func TestChainResumesAfterRotation(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "audit.jsonl")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	write := func(action string) {
		a, err := OpenAudit(file, log)
		if err != nil {
			t.Fatal(err)
		}
		if err := a.Record(Event{ID: NewEventID(), Action: action}); err != nil {
			t.Fatal(err)
		}
		a.Close()
	}
	write("un")
	write("deux")
	os.Rename(file, file+"-20261001")
	write("trois")
	os.Rename(file, file+"-20261101")
	// An older one, sorted before: the newest rotated file is the one to follow.
	write("quatre")
	files := []string{file + "-20261001", file + "-20261101", file}
	if n, err := VerifyAudit(files); err != nil || n != 4 {
		t.Errorf("chaîne : %d lignes, %v", n, err)
	}

	// SIGHUP: logrotate renamed the file and created the new one, the console reopens it.
	a, err := OpenAudit(file, log)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	os.Rename(file, file+"-20261201")
	os.WriteFile(file, nil, 0o640)
	if err := a.Reopen(); err != nil {
		t.Fatal(err)
	}
	a.Record(Event{ID: NewEventID(), Action: "cinq"})
	files = []string{file + "-20261001", file + "-20261101", file + "-20261201", file}
	if n, err := VerifyAudit(files); err != nil || n != 6 {
		t.Errorf("après SIGHUP : %d lignes, %v", n, err)
	}
	a.Close()

	// Seconds in the name (dateformat -%Y%m%d-%s): a second forced rotation the same day, after the
	// old form. Rotated while the console was stopped, the chain goes on from the newest of them.
	os.Rename(file, file+"-20261201-1795000000")
	write("six")
	os.Rename(file, file+"-20261201-1795003600")
	write("sept")
	files = []string{file + "-20261001", file + "-20261101", file + "-20261201", file + "-20261201-1795000000", file + "-20261201-1795003600", file}
	if n, err := VerifyAudit(files); err != nil || n != 8 {
		t.Errorf("deux rotations le même jour : %d lignes, %v", n, err)
	}
}

// Two consoles on one log would each chain to their own last line, and fork the chain: the second
// one does not start. After a rotation, the new file is held as the old one was.
func TestAuditHeldByOneConsole(t *testing.T) {
	file := filepath.Join(t.TempDir(), "audit.jsonl")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	a, err := OpenAudit(file, log)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenAudit(file, log); !errors.Is(err, ErrAuditBusy) {
		t.Fatalf("seconde console sur le même journal : %v", err)
	}
	os.Rename(file, file+"-20261201")
	os.WriteFile(file, nil, 0o640)
	if err := a.Reopen(); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenAudit(file, log); !errors.Is(err, ErrAuditBusy) {
		t.Fatalf("après rotation, seconde console sur le nouveau journal : %v", err)
	}
	a.Close()
	b, err := OpenAudit(file, log)
	if err != nil {
		t.Fatalf("console arrêtée : le journal doit être libre : %v", err)
	}
	b.Close()
}

// Behind Zimbra's nginx, over the Unix socket: no peer address, the proxy's header names the client.
func TestClientAddrOverUnixSocket(t *testing.T) {
	s, err := New(demo.New(time.Now()), "/ngadmin", &Audit{log: slog.New(slog.NewTextHandler(io.Discard, nil))},
		slog.New(slog.NewTextHandler(io.Discard, nil)), false)
	if err != nil {
		t.Fatal(err)
	}
	req := func(remote, xff string) string {
		r := httptest.NewRequest("GET", "/ngadmin/connexion", nil)
		r.RemoteAddr = remote
		if xff != "" {
			r.Header.Set("X-Forwarded-For", xff)
		}
		// What the audit writes: nothing for an unknown address, never « invalid IP ».
		return ipText(s.clientAddr(r))
	}
	if got := req("@", "203.0.113.7"); got != "" {
		t.Errorf("sans -proxy unix, l'en-tête ne doit pas compter : %q", got)
	}
	if err := s.TrustProxies("unix"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ remote, xff, want string }{
		{"@", "203.0.113.7", "203.0.113.7"},
		{"", "198.51.100.1, 203.0.113.7", "203.0.113.7"},
		{"@", "", ""},
		// over TCP, « unix » trusts nobody
		{"127.0.0.1:4000", "203.0.113.7", "127.0.0.1"},
	} {
		if got := req(c.remote, c.xff); got != c.want {
			t.Errorf("%q, %q : %q, attendu %q", c.remote, c.xff, got, c.want)
		}
	}
}
