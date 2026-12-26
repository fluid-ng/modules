// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/auditchain"
	"github.com/fluid-ng/modules/front/internal/journald"
)

// journaldSocket is a fake journald, at a short path, without network.
func journaldSocket(t *testing.T) (*net.UnixConn, string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "jnl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "socket")
	return journaldAt(t, path), path
}

func journaldAt(t *testing.T, path string) *net.UnixConn {
	t.Helper()
	c, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func datagram(t *testing.T, c *net.UnixConn) []byte {
	t.Helper()
	buf := make([]byte, 1<<16)
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := c.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	return buf[:n]
}

func noDatagram(t *testing.T, c *net.UnixConn) {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if n, err := c.Read(make([]byte, 1<<16)); err == nil {
		t.Errorf("datagramme inattendu : %d octets", n)
	}
}

// textLog is a process log without times, to be compared.
func textLog(b *bytes.Buffer) *slog.Logger {
	return slog.New(slog.NewTextHandler(b, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return a
	}}))
}

func fileLines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

var fixedClock = func() time.Time { return time.Date(2026, 11, 29, 21, 0, 0, 0, time.UTC) }

var sample = Event{ID: "e1", Command: "c1", Admin: &Admin{Name: "admin@exemple.test", ID: "6f1c2a7e"}, Action: "obtenir",
	Step: "order", Env: "staging", Names: []string{"mail.exemple.test", "webmail.exemple.test"}, Cert: "ab12",
	Result: "ok", Code: "c", Detail: "deux\nlignes <b>", DurationMS: 12}

// The line, byte for byte, and the chain; outside of systemd, the process log gets it.
func TestJournalLine(t *testing.T) {
	var logged bytes.Buffer
	file := filepath.Join(t.TempDir(), "acme.jsonl")
	j, err := OpenJournal(file, textLog(&logged), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	j.now = fixedClock
	if err := j.Record(sample); err != nil {
		t.Fatal(err)
	}
	// A time given by the caller gives way to the journal's: the chain is in the order of writing.
	if err := j.Record(Event{T: "2000-01-01T00:00:00.000Z", ID: "e2", Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	want := `{"t":"2026-11-29T21:00:00.000Z","id":"e1","prec":"","commande":"c1","admin":{"nom":"admin@exemple.test",` +
		`"id":"6f1c2a7e"},"action":"obtenir","etape":"order","environnement":"staging","noms":["mail.exemple.test",` +
		`"webmail.exemple.test"],"certificat":"ab12","resultat":"ok","code":"c","detail":"deux\nlignes \u003cb\u003e",` +
		`"duree_ms":12}`
	l := fileLines(t, file)
	if len(l) != 2 || l[0] != want {
		t.Fatalf("%q", l)
	}
	if want2 := `{"t":"2026-11-29T21:00:00.000Z","id":"e2","prec":"` + auditchain.Hash([]byte(want)) + `","action":"stop"}`; l[1] != want2 {
		t.Errorf("%s\nattendu %s", l[1], want2)
	}
	if n, _, err := auditchain.Verify([]string{file}); err != nil || n != 2 {
		t.Errorf("%d, %v", n, err)
	}
	if !strings.Contains(logged.String(), `msg="agent journal" ligne=`) || strings.Count(logged.String(), "\n") != 2 {
		t.Errorf("journal du processus : %s", logged.String())
	}
	if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != 0o640 {
		t.Errorf("%v %v", fi.Mode(), err)
	}
}

// Under systemd: each line reaches journald as one entry with the agent's fields, the line last; the
// process log no longer gets it.
func TestJournalCopiedToJournald(t *testing.T) {
	sock, path := journaldSocket(t)
	conn, err := journald.Dial(path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var logged bytes.Buffer
	file := filepath.Join(t.TempDir(), "acme.jsonl")
	j, err := OpenJournal(file, textLog(&logged), conn)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	j.now = fixedClock
	e := sample
	e.Result = "refused"
	if err := j.Record(e); err != nil {
		t.Fatal(err)
	}
	line := fileLines(t, file)[0]
	want := journald.Encode([][2]string{
		{"MESSAGE", "acme obtenir order refused"},
		{"PRIORITY", "4"},
		{"SYSLOG_IDENTIFIER", "fluid-ng-admin-acme"},
		{"FLUIDNG_ACME_ID", "e1"},
		{"FLUIDNG_ACME_ACTION", "obtenir"},
		{"FLUIDNG_ACME_EMPREINTE", auditchain.Hash([]byte(line))},
		{"FLUIDNG_ACME_PREC", ""},
		{"FLUIDNG_ACME_COMMANDE", "c1"},
		{"FLUIDNG_ACME_ETAPE", "order"},
		{"FLUIDNG_ACME_RESULTAT", "refused"},
		{"FLUIDNG_ACME_CODE", "c"},
		{"FLUIDNG_ACME_ENVIRONNEMENT", "staging"},
		{"FLUIDNG_ACME_NOMS", "mail.exemple.test webmail.exemple.test"},
		{"FLUIDNG_ACME_CERTIFICAT", "ab12"},
		{"FLUIDNG_ACME_ADMIN", "admin@exemple.test"},
		{"FLUIDNG_ACME_LIGNE", line},
	})
	if got := datagram(t, sock); !bytes.Equal(got, want) {
		t.Errorf("%q\nattendu %q", got, want)
	}
	if err := j.Record(Event{ID: "e2", Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	want = journald.Encode([][2]string{
		{"MESSAGE", "acme stop"}, {"PRIORITY", "6"}, {"SYSLOG_IDENTIFIER", "fluid-ng-admin-acme"}, {"FLUIDNG_ACME_ID", "e2"},
		{"FLUIDNG_ACME_ACTION", "stop"}, {"FLUIDNG_ACME_EMPREINTE", auditchain.Hash([]byte(fileLines(t, file)[1]))},
		{"FLUIDNG_ACME_PREC", auditchain.Hash([]byte(line))}, {"FLUIDNG_ACME_LIGNE", fileLines(t, file)[1]},
	})
	if got := datagram(t, sock); !bytes.Equal(got, want) {
		t.Errorf("%q\nattendu %q", got, want)
	}
	if logged.Len() != 0 {
		t.Errorf("journal du processus : %s", logged.String())
	}
	// Too large for one datagram, yet under what the file takes (auditchain): the line gives way, the
	// fields stay. 512 KiB is past the datagram limits of Linux (the socket's buffer) and of macOS.
	// The administrator's id is in the line only, not in the fields.
	if err := j.Record(Event{ID: "e3", Action: "grande", Admin: &Admin{Name: "a", ID: strings.Repeat("n", 512<<10)}}); err != nil {
		t.Fatal(err)
	}
	if got := string(datagram(t, sock)); !strings.HasSuffix(got, "\nFLUIDNG_ACME_LIGNE_OMISE=line too long for a datagram\n") ||
		!strings.Contains(got, "FLUIDNG_ACME_ID=e3\n") {
		t.Errorf("%.300q", got)
	}
}

// After a cut line, the first line written is a journal.resume, copied like the others.
func TestJournalResumesAfterCutLine(t *testing.T) {
	sock, path := journaldSocket(t)
	conn, err := journald.Dial(path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	file := filepath.Join(t.TempDir(), "acme.jsonl")
	j, err := OpenJournal(file, textLog(new(bytes.Buffer)), conn)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Record(Event{ID: "e1", Action: "demarrage"}); err != nil {
		t.Fatal(err)
	}
	datagram(t, sock)
	j.Close()
	f, _ := os.OpenFile(file, os.O_WRONLY|os.O_APPEND, 0)
	f.WriteString(`{"t":"2026-11-29T21:00:00.000Z","id":"coupee","prec":"`)
	f.Close()
	j, err = OpenJournal(file, textLog(new(bytes.Buffer)), conn)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	l := fileLines(t, file)
	if len(l) != 3 || !strings.Contains(l[2], `"action":"journal.resume","detail":"`+auditchain.ResumeDetail+`"`) {
		t.Fatalf("%q", l)
	}
	if got := string(datagram(t, sock)); !strings.Contains(got, "FLUIDNG_ACME_ACTION=journal.resume\n") ||
		!strings.HasSuffix(got, "FLUIDNG_ACME_LIGNE="+l[2]+"\n") {
		t.Errorf("%q", got)
	}
	if n, notes, err := auditchain.Verify([]string{file}); err != nil || n != 2 || len(notes) != 1 {
		t.Errorf("%d, %q, %v", n, notes, err)
	}
	// Without a cut line, nothing is written at opening.
	j.Close()
	j, err = OpenJournal(file, textLog(new(bytes.Buffer)), conn)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	noDatagram(t, sock)
}

// SIGHUP after a rotation: the new file starts with a journal.join, copied like the others.
func TestJournalReopen(t *testing.T) {
	sock, path := journaldSocket(t)
	conn, err := journald.Dial(path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	file := filepath.Join(t.TempDir(), "acme.jsonl")
	j, err := OpenJournal(file, textLog(new(bytes.Buffer)), conn)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	j.Record(Event{ID: "e1", Action: "demarrage"})
	datagram(t, sock)
	os.Rename(file, file+"-20261201")
	if err := j.Reopen(); err != nil {
		t.Fatal(err)
	}
	if got := string(datagram(t, sock)); !strings.Contains(got, "FLUIDNG_ACME_ACTION=journal.join\n") {
		t.Errorf("%q", got)
	}
	j.Record(Event{ID: "e2", Action: "stop"})
	datagram(t, sock)
	if n, _, err := auditchain.Verify([]string{file + "-20261201", file}); err != nil || n != 3 {
		t.Errorf("%d, %v", n, err)
	}
	if l := fileLines(t, file); len(l) != 2 || !strings.Contains(l[0], `"action":"journal.join"`) {
		t.Errorf("%q", l)
	}
}

// A private key never reaches the file nor journald, whatever field holds it.
func TestJournalRefusesKey(t *testing.T) {
	sock, path := journaldSocket(t)
	conn, err := journald.Dial(path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	file := filepath.Join(t.TempDir(), "acme.jsonl")
	j, err := OpenJournal(file, textLog(new(bytes.Buffer)), conn)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	key := "-----BEGIN EC PRIVATE KEY-----\nMHc…\n-----END EC PRIVATE KEY-----"
	for _, e := range []Event{
		{ID: "1", Action: "obtenir", Detail: key},
		{ID: "2", Action: "obtenir", Names: []string{"a.exemple.test", key}},
		{ID: "3", Action: "obtenir", Admin: &Admin{Name: key}},
		{ID: "4", Action: "obtenir", Admin: &Admin{ID: key}},
		{ID: "5", Action: "obtenir", Step: "PRIVATE KEY"},
		{ID: "6", Action: "obtenir", Command: key},
		{ID: "7", Action: key},
		{ID: "8", Action: "obtenir", Env: key},
		{ID: "9", Action: "obtenir", Cert: key},
		{ID: "10", Action: "obtenir", Result: key},
		{ID: "11", Action: "obtenir", Code: key},
	} {
		if err := j.Record(e); !errors.Is(err, errKeyInJournal) {
			t.Errorf("%s : %v", e.ID, err)
		}
	}
	if b, _ := os.ReadFile(file); len(b) != 0 {
		t.Errorf("écrit : %s", b)
	}
	noDatagram(t, sock)
}

// The detail is a summary: bounded, cut on a character, and said to be cut.
func TestJournalBoundsDetail(t *testing.T) {
	file := filepath.Join(t.TempDir(), "acme.jsonl")
	j, err := OpenJournal(file, textLog(new(bytes.Buffer)), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	j.Record(Event{ID: "1", Action: "zmcertmgr", Detail: "x" + strings.Repeat("é", maxDetail)})
	j.Record(Event{ID: "2", Action: "zmcertmgr", Detail: strings.Repeat("y", maxDetail)})
	j.Record(Event{ID: "3", Action: "zmcertmgr", Detail: strings.Repeat("z", 2049)})
	var got []string
	for _, l := range fileLines(t, file) {
		var e Event
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			t.Fatal(err)
		}
		got = append(got, e.Detail)
	}
	if d := got[0]; !strings.HasSuffix(d, " […]") || len(d) > maxDetail+len(" […]") || !utf8.ValidString(d) ||
		len(d) < maxDetail-1 {
		t.Errorf("%d octets, %q…", len(d), d[:20])
	}
	if got[1] != strings.Repeat("y", maxDetail) {
		t.Errorf("un détail à la borne a été coupé")
	}
	// The bound is the one the doc gives (certificats.md, § 7), one byte past it is cut.
	if got[2] != strings.Repeat("z", 2048)+" […]" {
		t.Errorf("2049 octets : %d octets gardés", len(got[2]))
	}
}

func TestJournalBusy(t *testing.T) {
	file := filepath.Join(t.TempDir(), "acme.jsonl")
	j, err := OpenJournal(file, textLog(new(bytes.Buffer)), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if _, err := OpenJournal(file, textLog(new(bytes.Buffer)), nil); !errors.Is(err, auditchain.ErrBusy) {
		t.Errorf("deux écrivains : %v", err)
	}
}

// journald goes away: the file holds every line, the failure is said once; it comes back: the first
// copy that goes says how many were not copied.
func TestJournaldDownThenBack(t *testing.T) {
	sock, path := journaldSocket(t)
	conn, err := journald.Dial(path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var logged bytes.Buffer
	file := filepath.Join(t.TempDir(), "acme.jsonl")
	j, err := OpenJournal(file, textLog(&logged), conn)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	sock.Close()
	os.Remove(path)
	for _, id := range []string{"1", "2"} {
		if err := j.Record(Event{ID: id, Action: "staging"}); err != nil {
			t.Fatal(err)
		}
	}
	sock = journaldAt(t, path)
	if err := j.Record(Event{ID: "3", Action: "staging"}); err != nil {
		t.Fatal(err)
	}
	if got := string(datagram(t, sock)); !strings.Contains(got, "FLUIDNG_ACME_ID=3\n") {
		t.Errorf("%q", got)
	}
	log := logged.String()
	if strings.Count(log, `level=ERROR msg="agent journal: cannot copy to journald"`) != 1 ||
		!strings.Contains(log, `level=WARN msg="agent journal: journald is read again; the file holds every line" not_copied=2`) {
		t.Errorf("%s", log)
	}
	if l := fileLines(t, file); len(l) != 3 {
		t.Errorf("%q", l)
	}
}

// A line the file refuses (auditchain: 1 MiB and more) is not copied either, and the chain goes on.
func TestJournalRefusedLineNotCopied(t *testing.T) {
	sock, path := journaldSocket(t)
	conn, err := journald.Dial(path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var logged bytes.Buffer
	file := filepath.Join(t.TempDir(), "acme.jsonl")
	j, err := OpenJournal(file, textLog(&logged), conn)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if err := j.Record(Event{ID: "e1", Action: "grande", Admin: &Admin{Name: "a", ID: strings.Repeat("n", 1<<20)}}); err == nil {
		t.Fatal("une ligne de plus de 1 Mio a été écrite")
	}
	if b, _ := os.ReadFile(file); len(b) != 0 {
		t.Errorf("écrit : %.100q", b)
	}
	noDatagram(t, sock)
	if err := j.Record(Event{ID: "e2", Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	if got := string(datagram(t, sock)); !strings.Contains(got, "FLUIDNG_ACME_ID=e2\n") {
		t.Errorf("%q", got)
	}
	if n, _, err := auditchain.Verify([]string{file}); err != nil || n != 1 {
		t.Errorf("%d, %v", n, err)
	}
	if logged.Len() != 0 {
		t.Errorf("journal du processus : %s", logged.String())
	}
}

// A rotation the agent cannot follow: Reopen says so and copies nothing, and nothing more is written
// (auditchain.Writer.Reopen). The next Reopen that opens the file picks the chain up.
func TestJournalReopenFails(t *testing.T) {
	sock, path := journaldSocket(t)
	conn, err := journald.Dial(path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	file := filepath.Join(t.TempDir(), "acme.jsonl")
	j, err := OpenJournal(file, textLog(new(bytes.Buffer)), conn)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if err := j.Record(Event{ID: "e1", Action: "demarrage"}); err != nil {
		t.Fatal(err)
	}
	datagram(t, sock)
	if err := os.Rename(file, file+"-20261201"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(file, 0o700); err != nil { // the new file cannot be opened
		t.Fatal(err)
	}
	if err := j.Reopen(); err == nil {
		t.Fatal("Reopen sur un répertoire : pas d'erreur")
	}
	noDatagram(t, sock)
	if err := j.Record(Event{ID: "e2", Action: "stop"}); err == nil {
		t.Error("une ligne écrite après un Reopen en échec")
	}
	noDatagram(t, sock)
	if l := fileLines(t, file+"-20261201"); len(l) != 1 {
		t.Errorf("%q", l)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := j.Reopen(); err != nil {
		t.Fatal(err)
	}
	if got := string(datagram(t, sock)); !strings.Contains(got, "FLUIDNG_ACME_ACTION=journal.join\n") {
		t.Errorf("%q", got)
	}
	if err := j.Record(Event{ID: "e3", Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	datagram(t, sock)
	if n, _, err := auditchain.Verify([]string{file + "-20261201", file}); err != nil || n != 3 {
		t.Errorf("%d, %v", n, err)
	}
}

// PRIORITY: a warning for a refusal or an error, info otherwise.
func TestJournalPriority(t *testing.T) {
	for result, want := range map[string]string{"": "6", "ok": "6", "refuse": "4", "erreur": "4"} {
		f := journalFields([]byte("{}"), Event{ID: "1", Action: "staging", Result: result}, "h")
		if f[1] != [2]string{"PRIORITY", want} {
			t.Errorf("%q : %q", result, f[1])
		}
	}
}

// Copies made from several goroutines go one at a time: the Copier is the journal's, under its lock
// (seen under -race). journald down for all of them, then back: the count is whole.
func TestJournalConcurrentCopies(t *testing.T) {
	sock, path := journaldSocket(t)
	conn, err := journald.Dial(path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var logged bytes.Buffer
	file := filepath.Join(t.TempDir(), "acme.jsonl")
	j, err := OpenJournal(file, textLog(&logged), conn)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	sock.Close()
	os.Remove(path)
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 25 {
				if err := j.Record(Event{ID: fmt.Sprintf("%d-%d", g, i), Action: "staging"}); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	sock = journaldAt(t, path)
	if err := j.Record(Event{ID: "fin", Action: "staging"}); err != nil {
		t.Fatal(err)
	}
	datagram(t, sock)
	log := logged.String()
	if strings.Count(log, "level=ERROR") != 1 || !strings.Contains(log, "not_copied=200\n") {
		t.Errorf("%s", log)
	}
	if n, _, err := auditchain.Verify([]string{file}); err != nil || n != 201 {
		t.Errorf("%d, %v", n, err)
	}
}

// A line's id: 72 random bits, in hexadecimal.
func TestNewEventID(t *testing.T) {
	a, b := newEventID(), newEventID()
	if _, err := hex.DecodeString(a); err != nil || len(a) != 18 || a == b {
		t.Errorf("%q, %q", a, b)
	}
}

// fillQueue fills the queue of the socket at path, as when journald no longer reads: datagrams from
// one connection until its buffer is full, then from a new one, until a new connection cannot send
// either. Linux only: elsewhere a full socket refuses at once.
func fillQueue(t *testing.T, path string) {
	t.Helper()
	for range 64 {
		c, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: path, Net: "unixgram"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		for n := 0; ; n++ {
			c.SetWriteDeadline(time.Now().Add(50 * time.Millisecond))
			if _, err := c.Write([]byte("x")); err != nil {
				if !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Fatal(err)
				}
				if n == 0 {
					return // a new connection cannot send: the queue is full
				}
				break
			}
		}
	}
	t.Skip("la file du socket ne s'est pas remplie")
}

// journald no longer reads at all: its queue is full, and a new connection blocks too. The first copy
// waits journald.SendWait, and each one after it journald.DownWait only: the agent is not held back.
func TestJournalShortWaitWhenQueueFull(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("hors de Linux, une file pleine refuse sans bloquer")
	}
	_, path := journaldSocket(t) // a listener no one reads
	fillQueue(t, path)
	conn, err := journald.Dial(path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	file := filepath.Join(t.TempDir(), "acme.jsonl")
	j, err := OpenJournal(file, textLog(new(bytes.Buffer)), conn)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	start := time.Now()
	if err := j.Record(Event{ID: "1", Action: "staging"}); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < journald.SendWait/2 {
		t.Fatalf("la première copie n'a attendu que %v : la file n'était pas pleine", d)
	}
	for _, id := range []string{"2", "3"} {
		start := time.Now()
		if err := j.Record(Event{ID: id, Action: "staging"}); err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); d > journald.SendWait/4 {
			t.Errorf("%s : en panne, la copie a attendu %v, bien plus que DownWait", id, d)
		}
	}
	if l := fileLines(t, file); len(l) != 3 {
		t.Errorf("%q", l)
	}
}
