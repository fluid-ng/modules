// SPDX-License-Identifier: AGPL-3.0-or-later

package audit

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/auditchain"
)

// verify is the console's verifier (VerifyAuditNotes in internal/console/audit.go of the
// console's branch), copied as it is: the gateway's log must pass it. It reads files in order and
// returns the position of the first line that does not follow the one before it, and what it met
// and let pass: a cut line followed by the journal.reprise line that resumes the chain.
func verify(paths []string) (lines int, notes []string, err error) {
	prev, first := "", true
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			return lines, notes, err
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), 4<<20)
		n, cut := 0, 0
		for sc.Scan() {
			n++
			line := sc.Bytes()
			var e struct {
				Prev   string `json:"prec"`
				Action string `json:"action"`
			}
			if err := json.Unmarshal(line, &e); err != nil {
				if cut == 0 {
					cut = n
					continue
				}
				f.Close()
				return lines, notes, fmt.Errorf("%s, ligne %d : illisible", p, cut)
			}
			if cut != 0 {
				if e.Action != actionResume {
					f.Close()
					return lines, notes, fmt.Errorf("%s, ligne %d : illisible", p, cut)
				}
				notes = append(notes, fmt.Sprintf("%s, ligne %d : incomplète (écriture interrompue), la chaîne reprend ligne %d", p, cut, n))
				cut = 0
			}
			if !first && e.Prev != prev {
				f.Close()
				return lines, notes, fmt.Errorf("%s, ligne %d : la chaîne est rompue", p, n)
			}
			first = false
			sum := sha256.Sum256(line)
			prev = hex.EncodeToString(sum[:])
			lines++
		}
		err = sc.Err()
		f.Close()
		if err != nil {
			return lines, notes, err
		}
		if cut != 0 {
			return lines, notes, fmt.Errorf("%s, ligne %d : illisible", p, cut)
		}
	}
	return lines, notes, nil
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func open(t *testing.T, path string) *Log {
	t.Helper()
	a, err := Open(path, "fluid-ng-gateway", quiet())
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func record(t *testing.T, a *Log, e Event) {
	t.Helper()
	if err := a.Record(e); err != nil {
		t.Fatal(err)
	}
}

// readLines returns the lines of a file, decoded.
func readLines(t *testing.T, path string) ([]Event, [][]byte) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var events []Event
	var raw [][]byte
	for line := range bytes.Lines(b) {
		line = bytes.TrimSuffix(line, []byte("\n"))
		var e Event
		if err := json.Unmarshal(line, &e); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		events, raw = append(events, e), append(raw, line)
	}
	return events, raw
}

func intact(t *testing.T, want int, paths ...string) []string {
	t.Helper()
	n, notes, err := verify(paths)
	if err != nil || n != want {
		t.Fatalf("verify: %d lines, %v; want %d", n, err, want)
	}
	return notes
}

// Each line carries the SHA-256 of the exact bytes of the line before it; the first, of nothing.
func TestChain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	a := open(t, path)
	a.now = func() time.Time { return time.Date(2026, 11, 14, 10, 0, 0, 5e6, time.FixedZone("x", 3600)) }
	record(t, a, Event{Action: ActionStart})
	record(t, a, Event{Action: ActionCall, IP: "192.0.2.7", Account: &Account{ID: "acc", Address: "a@example.test"},
		Grant: &Grant{ID: "g1", Name: "Essai"}, Tool: "mail_search", Scope: "mail.search", Fields: []string{"text"},
		Items: 3, Bytes: 120, Result: ResultOK, DurationMS: 42})
	record(t, a, Event{ID: "mine", T: "1999-01-01T00:00:00.000Z", Action: ActionAlert, Code: "new_address"})
	events, raw := readLines(t, path)
	if len(events) != 3 {
		t.Fatalf("%d lines", len(events))
	}
	if events[0].Prev != "" {
		t.Errorf("first line chained to %q", events[0].Prev)
	}
	for i := 1; i < 3; i++ {
		sum := sha256.Sum256(raw[i-1])
		if events[i].Prev != hex.EncodeToString(sum[:]) {
			t.Errorf("line %d: prec %q", i, events[i].Prev)
		}
	}
	// The time is the writer's, in UTC; an identifier given is kept.
	if events[0].T != "2026-11-14T09:00:00.005Z" || events[2].T != events[0].T || len(events[0].ID) != 18 ||
		events[2].ID != "mine" {
		t.Errorf("t %q %q, id %q, %q", events[0].T, events[2].T, events[0].ID, events[2].ID)
	}
	want := `{"t":"2026-11-14T09:00:00.005Z","id":"` + events[1].ID + `","prec":"` + events[1].Prev + `","ip":"192.0.2.7",` +
		`"action":"mcp.call","compte":{"id":"acc","adresse":"a@example.test"},"autorisation":{"id":"g1","nom":"Essai"},` +
		`"outil":"mail_search","portee":"mail.search","champs":["text"],"nombre":3,"octets":120,"resultat":"ok","duree_ms":42}`
	if string(raw[1]) != want {
		t.Errorf("line:\n%s\nwant:\n%s", raw[1], want)
	}
	intact(t, 3, path)
	// Created for its owner and group only, whatever the umask lets through.
	if st, err := os.Stat(path); err != nil || st.Mode().Perm()&^0o640 != 0 {
		t.Errorf("mode %v, %v", st.Mode(), err)
	}
}

// Two writers, as the server and the administrator's command: each write locks, reads the last
// line again and appends, so the chain does not fork.
func TestTwoWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	a, b := open(t, path), open(t, path)
	var wg sync.WaitGroup
	for _, w := range []*Log{a, b, a, b} {
		wg.Go(func() {
			for range 50 {
				if err := w.Record(Event{Action: ActionCall}); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	intact(t, 200, path)
}

// A cut line (a failed write) is ended by the next writer, with a journal.reprise line chained to
// the last whole line; the console's verifier lets that pair pass, and says it.
func TestResumeAfterCutLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	a := open(t, path)
	record(t, a, Event{Action: ActionCall})
	record(t, a, Event{Action: ActionCall})
	_, before := readLines(t, path)
	appendRaw(t, path, `{"t":"2026-11-14T10:00:00.000Z","id":"cut","prec":"`)
	record(t, a, Event{Action: ActionAlert})
	notes := intact(t, 4, path)
	if len(notes) != 1 || !strings.Contains(notes[0], "ligne 3 : incomplète") {
		t.Errorf("notes %v", notes)
	}
	b, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	var resume Event
	if err := json.Unmarshal([]byte(lines[3]), &resume); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(before[1])
	if resume.Action != actionResume || resume.Prev != hex.EncodeToString(sum[:]) {
		t.Errorf("resume line %s", lines[3])
	}
	// A cut line alone in the file: the resume line starts the chain.
	path2 := filepath.Join(t.TempDir(), "audit.jsonl")
	appendRaw(t, path2, `{"t":`)
	record(t, open(t, path2), Event{Action: ActionCall})
	intact(t, 2, path2)
}

func appendRaw(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

// A log begun before the renaming keeps its lines under the four former names: one line of each, then a
// line written now. The chain is not rewritten and goes on after them; both verifiers pass it, and
// ActionOf reads each former name as the present one.
func TestFormerActionNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	var before strings.Builder
	prev := ""
	for i, action := range []string{"mcp.appel", "mcp.alerte", "passerelle.demarrage", "mcp.porte"} {
		line := fmt.Sprintf(`{"t":"2026-12-01T10:00:0%d.000Z","id":"former%d","prec":%q,"action":%q}`, i, i, prev, action)
		before.WriteString(line + "\n")
		prev = hash([]byte(line))
	}
	appendRaw(t, path, before.String())
	record(t, open(t, path), Event{Action: ActionCall})
	intact(t, 5, path)
	if n, notes, err := auditchain.Verify([]string{path}); err != nil || n != 5 || len(notes) != 0 {
		t.Errorf("auditchain.Verify: %d lines, %v, %v", n, notes, err)
	}
	b, err := os.ReadFile(path)
	if err != nil || !strings.HasPrefix(string(b), before.String()) {
		t.Fatalf("the former lines are not kept as they were: %v\n%s", err, b)
	}
	events, _ := readLines(t, path)
	if events[4].Prev != prev {
		t.Errorf("the new line follows %q, want %q", events[4].Prev, prev)
	}
	for i, want := range []string{ActionCall, ActionAlert, ActionStart, ActionDoor, ActionCall} {
		if got := ActionOf(events[i].Action); got != want {
			t.Errorf("line %d: ActionOf(%q) = %q, want %q", i+1, events[i].Action, got, want)
		}
	}
	// A present name, and a name this log never had, are read as they are.
	for _, a := range []string{ActionCall, ActionAlert, ActionStart, ActionGrant, ActionRenew, ActionRevoke, ActionDoor,
		actionResume, "mcp.other"} {
		if got := ActionOf(a); got != a {
			t.Errorf("ActionOf(%q) = %q", a, got)
		}
	}
}

// A rotation needs no signal: the next write opens the new file, and its first line carries the
// hash of the last line of the file rotated, the newest one when there are several.
func TestRotation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.jsonl")
	a := open(t, path)
	record(t, a, Event{Action: ActionCall})
	record(t, a, Event{Action: ActionCall})
	old1 := path + "-20261113-1"
	if err := os.Rename(path, old1); err != nil {
		t.Fatal(err)
	}
	record(t, a, Event{Action: ActionCall})
	old2 := path + "-20261114-1"
	if err := os.Rename(path, old2); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil { // as logrotate's create
		t.Fatal(err)
	}
	// Only logrotate's date names are rotated files.
	if err := os.WriteFile(path+"-old", []byte("{\"autre\":1}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	record(t, a, Event{Action: ActionCall})
	intact(t, 4, old1, old2, path)
	if _, _, err := verify([]string{old2, path}); err != nil {
		t.Fatal(err)
	}
	if n, _, err := verify([]string{old1, path}); err == nil {
		t.Fatalf("chained to the older file: %d", n)
	}
}

// A line longer than the first read is found whole; one over the bound is refused, and nothing is
// written after it.
func TestLongLastLine(t *testing.T) {
	defer func(f, m int64) { firstRead, maxLine = f, m }(firstRead, maxLine)
	firstRead, maxLine = 16, 1024
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	a := open(t, path)
	record(t, a, Event{Action: ActionCall, Detail: strings.Repeat("x", 300)})
	record(t, a, Event{Action: ActionCall})
	record(t, a, Event{Action: ActionCall, Detail: strings.Repeat("y", 600)})
	appendRaw(t, path, strings.Repeat("z", 200)) // a cut line, longer than the first read
	record(t, a, Event{Action: ActionCall})
	intact(t, 5, path)
	// Between one and two maxLine: the next read would hold it whole, but the bound comes first.
	record(t, a, Event{Action: ActionCall, Detail: strings.Repeat("w", 1500)})
	err := a.Record(Event{Action: ActionCall})
	if err == nil || !strings.Contains(err.Error(), "last line over 1024 bytes") {
		t.Fatalf("err %v", err)
	}
	intact(t, 6, path)
}

// The hash of the last whole line, read from the end, for every shape a file's end can have.
func TestHashOfLast(t *testing.T) {
	h := func(s string) string { return hash([]byte(s)) }
	for _, c := range []struct {
		b       string
		start   bool
		want    string
		partial bool
		whole   bool
	}{
		{"", true, "", false, true},
		{"a\n", true, h("a"), false, true},
		{"a\nb\n", true, h("b"), false, true},
		{"a\nb\n\n", true, h("b"), false, true},
		{"a\nb", true, h("a"), true, true},
		{"b", true, "", true, true},
		{"\n", true, "", false, true},
		{"b\n", false, "", false, false},
		{"a\nb\n", false, h("b"), false, true},
		{"b", false, "", true, false},
		{"\nb", false, "", true, false},
		{"\n\n", false, "", false, false},
		{"x\n\nb", false, "", true, false},
		{"y\nx\n\nb", false, h("x"), true, true},
	} {
		got, partial, whole := hashOfLast([]byte(c.b), c.start)
		if got != c.want || partial != c.partial || whole != c.whole {
			t.Errorf("%q start %v: %q %v %v, want %q %v %v", c.b, c.start, got, partial, whole, c.want, c.partial, c.whole)
		}
	}
}

// A file replaced between its opening and its lock is let go: the line goes to the file now at
// the path, chained to the file rotated.
func TestReplacedBeforeLock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.jsonl")
	a := open(t, path)
	record(t, a, Event{Action: ActionCall})
	rotated := path + "-20261114-1"
	once := true
	a.afterOpen = func() {
		if once {
			once = false
			if err := os.Rename(path, rotated); err != nil {
				t.Fatal(err)
			}
		}
	}
	record(t, a, Event{Action: ActionAlert})
	events, _ := readLines(t, path)
	if len(events) != 1 || events[0].Action != ActionAlert {
		t.Fatalf("new file: %+v", events)
	}
	intact(t, 2, rotated, path)
	// The same, with the new file already made, as logrotate's create does.
	rotated2 := path + "-20261114-2"
	once = true
	a.afterOpen = func() {
		if once {
			once = false
			if err := os.Rename(path, rotated2); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	record(t, a, Event{Action: ActionStart})
	events, _ = readLines(t, path)
	if len(events) != 1 || events[0].Action != ActionStart {
		t.Fatalf("new file: %+v", events)
	}
	intact(t, 3, rotated, rotated2, path)
	// A path that keeps changing under the writer is an error, not a write to the wrong file.
	a.afterOpen = func() {
		if err := os.Rename(path, path+"-20261115-1"); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	if err := a.Record(Event{Action: ActionCall}); err == nil || !strings.Contains(err.Error(), "keeps being replaced") {
		t.Fatalf("err %v", err)
	}
}

// What cannot be opened is said, at Open and at every write; nothing is written elsewhere.
func TestCannotWrite(t *testing.T) {
	dir := t.TempDir()
	if _, err := Open(filepath.Join(dir, "missing", "audit.jsonl"), "x", nil); err == nil {
		t.Fatal("opened a log in a missing directory")
	}
	path := filepath.Join(dir, "audit.jsonl")
	a := open(t, path)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := a.Record(Event{Action: ActionCall}); err == nil {
		t.Fatal("wrote to a directory")
	}
	// A rotated file that cannot be read stops the write: the chain is not started again silently.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+"-20261114-1", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := a.Record(Event{Action: ActionCall}); err == nil {
		t.Fatal("chain started again past an unreadable rotated file")
	}
}

// Without a file, the lines go to the process log, still chained.
func TestNoFile(t *testing.T) {
	var buf bytes.Buffer
	a, err := Open("", "x", slog.New(slog.NewJSONHandler(&buf, nil)))
	if err != nil {
		t.Fatal(err)
	}
	record(t, a, Event{Action: ActionStart})
	record(t, a, Event{Action: ActionCall})
	var lines []string
	for l := range strings.Lines(buf.String()) {
		var m struct{ Msg, Ligne string }
		if err := json.Unmarshal([]byte(l), &m); err != nil || m.Msg != "audit" {
			t.Fatalf("%q: %v", l, err)
		}
		lines = append(lines, m.Ligne)
	}
	path := filepath.Join(t.TempDir(), "copy.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	intact(t, 2, path)
	if _, err := Open("", "x", nil); err != nil { // no logger: nothing
		t.Fatal(err)
	}
}

// journald receives each line as one entry: its fields, the alert priority for an alert, and the
// whole line last, dropped alone when the datagram would be too large.
func TestJournal(t *testing.T) {
	sock, read := journaldStub(t)
	j, err := DialJournal(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	a := open(t, path)
	a.CopyTo(j)
	record(t, a, Event{Action: ActionCall, IP: "192.0.2.7", Account: &Account{ID: "acc", Address: "a@example.test"},
		Grant: &Grant{ID: "g1", Name: "Essai"}, Tool: "mail_read", Scope: "mail.read", Result: ResultOK})
	record(t, a, Event{Action: ActionCall, Tool: "mail_search", Result: ResultRefused, Code: "rate_limited"})
	record(t, a, Event{Action: ActionCall, Result: ResultError, Code: "unavailable"})
	record(t, a, Event{Action: ActionAlert, Channel: ChannelWebmail, Code: "out_of_perimeter"})
	record(t, a, Event{Action: ActionStart})
	_, raw := readLines(t, path)
	for i, want := range []struct{ msg, prio string }{
		{"audit mcp.call mail_read ok", "6"},
		{"audit mcp.call mail_search refuse rate_limited", "4"},
		{"audit mcp.call erreur unavailable", "4"},
		{"audit mcp.alert out_of_perimeter", "1"},
		{"audit gateway.start", "6"},
	} {
		f := read()
		if f["MESSAGE"] != want.msg || f["PRIORITY"] != want.prio || f["SYSLOG_IDENTIFIER"] != "fluid-ng-gateway" {
			t.Errorf("entry %d: %v", i, f)
		}
		if f["FLUIDNG_AUDIT_LIGNE"] != string(raw[i]) || f["FLUIDNG_AUDIT_EMPREINTE"] != hash(raw[i]) {
			t.Errorf("entry %d: line %q", i, f["FLUIDNG_AUDIT_LIGNE"])
		}
		if i == 0 {
			for k, v := range map[string]string{"FLUIDNG_AUDIT_IP": "192.0.2.7", "FLUIDNG_AUDIT_COMPTE": "a@example.test",
				"FLUIDNG_AUDIT_AUTORISATION": "g1", "FLUIDNG_AUDIT_OUTIL": "mail_read", "FLUIDNG_AUDIT_RESULTAT": "ok", "FLUIDNG_AUDIT_PREC": ""} {
				if f[k] != v {
					t.Errorf("%s = %q, want %q", k, f[k], v)
				}
			}
			if f["FLUIDNG_AUDIT_ID"] == "" {
				t.Error("no id")
			}
		}
		if i == 1 && (f["FLUIDNG_AUDIT_CODE"] != "rate_limited" || f["FLUIDNG_AUDIT_PREC"] != hash(raw[0])) {
			t.Errorf("entry 1: %v", f)
		}
		if i == 3 && (f["FLUIDNG_AUDIT_CANAL"] != "webmail" || !strings.Contains(string(raw[i]), `,"canal":"webmail","action":"mcp.alert",`)) {
			t.Errorf("entry 3: %v", f)
		}
		if i == 4 {
			// An empty field is not sent.
			for _, k := range []string{"FLUIDNG_AUDIT_RESULTAT", "FLUIDNG_AUDIT_CODE", "FLUIDNG_AUDIT_IP", "FLUIDNG_AUDIT_COMPTE",
				"FLUIDNG_AUDIT_AUTORISATION", "FLUIDNG_AUDIT_OUTIL", "FLUIDNG_AUDIT_CANAL"} {
				if v, ok := f[k]; ok {
					t.Errorf("%s = %q sent", k, v)
				}
			}
		}
	}
	// After a cut line, the resume line is copied too, before the line.
	appendRaw(t, path, `{"t":"x`)
	record(t, a, Event{Action: ActionCall, Result: ResultOK})
	if f := read(); f["FLUIDNG_AUDIT_ACTION"] != "journal.resume" || f["MESSAGE"] != "audit journal.resume" {
		t.Errorf("resume: %v", f)
	}
	if f := read(); f["FLUIDNG_AUDIT_ACTION"] != ActionCall {
		t.Errorf("after the resume: %v", f)
	}
	// A line too large for one datagram: the entry goes without it, the file has it.
	record(t, a, Event{Action: ActionCall, Detail: strings.Repeat("x", 1<<20)})
	f := read()
	if _, ok := f["FLUIDNG_AUDIT_LIGNE"]; ok || f["FLUIDNG_AUDIT_LIGNE_OMISE"] == "" || f["FLUIDNG_AUDIT_ACTION"] != ActionCall {
		t.Errorf("large entry: %d fields, omitted %q", len(f), f["FLUIDNG_AUDIT_LIGNE_OMISE"])
	}
	intact(t, 8, path)
}

// An act of the administrator: its phase, who ran it and what it is about go to the line and to
// journald, the user sudo declares in a field of its own; what the act did not learn is left out.
func TestJournalAdmin(t *testing.T) {
	sock, read := journaldStub(t)
	j, err := DialJournal(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	a := open(t, path)
	a.CopyTo(j)
	record(t, a, Event{Phase: PhaseIntention, Admin: &Admin{ID: "0", Name: "root", SudoUser: "alice"}, Action: ActionDoor,
		Target: &Target{Type: "domaine", Name: "example.org"}, Detail: "ouverture"})
	record(t, a, Event{Phase: PhaseResult, Admin: &Admin{ID: "1000"}, Action: ActionGrant,
		Account: &Account{Address: "a@example.test"}, Grant: &Grant{Name: "Essai"}, Result: ResultError})
	_, raw := readLines(t, path)
	for i, want := range []string{
		`"phase":"intention","admin":{"id":"0","nom":"root","sudo_user_declare":"alice"},"action":"mcp.door",` +
			`"cible":{"type":"domaine","nom":"example.org"},"detail":"ouverture"}`,
		`"phase":"resultat","admin":{"id":"1000","nom":""},"action":"mcp.grant","compte":{"adresse":"a@example.test"},` +
			`"autorisation":{"nom":"Essai"},"resultat":"erreur"}`,
	} {
		if !strings.HasSuffix(string(raw[i]), want) {
			t.Errorf("line %d: %s", i, raw[i])
		}
	}
	f := read()
	for k, v := range map[string]string{"MESSAGE": "audit mcp.door intention", "PRIORITY": "6", "FLUIDNG_AUDIT_PHASE": "intention",
		"FLUIDNG_AUDIT_ADMIN_UID": "0", "FLUIDNG_AUDIT_ADMIN": "root", "FLUIDNG_AUDIT_SUDO_USER_DECLARE": "alice",
		"FLUIDNG_AUDIT_CIBLE": "domaine example.org"} {
		if f[k] != v {
			t.Errorf("%s = %q, want %q", k, f[k], v)
		}
	}
	f = read()
	if f["MESSAGE"] != "audit mcp.grant resultat erreur" || f["PRIORITY"] != "4" || f["FLUIDNG_AUDIT_ADMIN_UID"] != "1000" ||
		f["FLUIDNG_AUDIT_COMPTE"] != "a@example.test" {
		t.Errorf("result: %v", f)
	}
	for _, k := range []string{"FLUIDNG_AUDIT_ADMIN", "FLUIDNG_AUDIT_SUDO_USER_DECLARE", "FLUIDNG_AUDIT_CIBLE", "FLUIDNG_AUDIT_AUTORISATION"} {
		if v, ok := f[k]; ok {
			t.Errorf("%s = %q sent", k, v)
		}
	}
	intact(t, 2, path)
}

// journald gone: the file still gets the line, and the failure is said once. The lines do not go one
// by one to the process log: journald reads that stream too.
func TestJournalGone(t *testing.T) {
	sock := shortSocket(t)
	c := listenJournald(t, sock)
	j, err := DialJournal(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	c.Close() // its socket stays, refused
	var buf bytes.Buffer
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	a, err := Open(path, "x", slog.New(slog.NewJSONHandler(&buf, nil)))
	if err != nil {
		t.Fatal(err)
	}
	a.CopyTo(j)
	record(t, a, Event{Action: ActionCall})
	record(t, a, Event{Action: ActionCall})
	intact(t, 2, path)
	if n := strings.Count(buf.String(), "copy to journald failed"); n != 1 {
		t.Errorf("said %d times: %s", n, buf.String())
	}
	if n := strings.Count(buf.String(), `"msg":"audit"`); n != 0 {
		t.Errorf("%d lines in the process log", n)
	}
	if _, err := DialJournal(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Error("dialed a missing socket")
	}
}

// stalledLimit bounds a line written after a copy has failed. Such a line waits downWait (5 ms) for the
// copy, not sendWait (a second): a bound well under a second keeps that meaning, and does not fail a
// loaded machine that is late by a few tens of milliseconds.
const stalledLimit = 500 * time.Millisecond

// A journald that stops reading, then reads again, twice. Each line is written to the file all the
// same. The first call that finds journald's queue full comes back within the copy's wait, and the
// failure is said; the next calls wait a few milliseconds only: one wait of the copy's whole wait
// per failure. Once journald reads, it holds the lines copied before the failure, the copies go on
// in their order, and the first one says, once, how many lines were not copied during that
// failure: each line is copied or counted. Those lines are not in the process log.
// On Linux, the sender of a datagram waits once its buffer or the receiver's queue is full, and
// the waits are seen. The first failure lasts 600 lines, more than a connection's buffer and
// journald's queue take together there (167 and 512 of these lines, journal.go): a copy that
// connected again after a wait would end it early. On darwin the send fails at once (ENOBUFS):
// there, this test cannot tell a bounded copy from an unbounded one.
// The copy is made once the file's lock is let go: another writer of the log, as an
// administrator's command, writes all along and is never held back while the gateway waits for
// journald. The bounds are written out, not taken from sendWait and downWait.
func TestJournalStalled(t *testing.T) {
	sock := shortSocket(t)
	c := listenJournald(t, sock)
	j, err := DialJournal(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	// journald stops before the journal closes: a send that would wait without end is let go, and
	// the test fails instead of hanging in Close.
	t.Cleanup(func() { c.Close() })
	var said bytes.Buffer
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	a, err := Open(path, "fluid-ng-gateway", slog.New(slog.NewJSONHandler(&said, nil)))
	if err != nil {
		t.Fatal(err)
	}
	a.CopyTo(j)

	other := open(t, path)
	stop, slowest, ended := make(chan struct{}), make(chan time.Duration, 1), make(chan struct{})
	var stopOnce sync.Once
	stopOther := func() { stopOnce.Do(func() { close(stop) }) }
	// The other writer stops, and is waited for, however the test ends: a Fatal below must not leave
	// it calling t.Error after the test is over.
	t.Cleanup(func() {
		stopOther()
		<-ended
	})
	go func() {
		var worst time.Duration
		defer close(ended)
		defer func() { slowest <- worst }()
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
			start := time.Now()
			if err := other.Record(Event{Action: ActionStart}); err != nil {
				t.Error(err)
				return
			}
			worst = max(worst, time.Since(start))
		}
	}()

	// journald does not read: lines until one is not copied, its queue full; then down lines more,
	// each in a few milliseconds. One line only waits the copy's whole wait, and only on Linux.
	failure := func(down int) {
		t.Helper()
		waited := 0
		for n, before := 0, strings.Count(said.String(), "copy to journald failed"); strings.Count(said.String(),
			"copy to journald failed") == before; n++ {
			if n == 5000 {
				t.Fatal("journald's queue never filled")
			}
			if recordWithin(t, a, 2*time.Second) >= 500*time.Millisecond {
				waited++
			}
		}
		for range down {
			recordWithin(t, a, stalledLimit)
		}
		if waited > 1 || runtime.GOOS == "linux" && waited != 1 {
			t.Errorf("%d lines waited the copy's whole wait in one failure", waited)
		}
	}
	// journald reads again: what it holds, then each next line as it is written.
	var got []string
	readOne := func() bool {
		buf := make([]byte, 1<<20)
		_ = c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		k, err := c.Read(buf)
		if err == nil {
			got = append(got, decodeJournal(t, buf[:k])["FLUIDNG_AUDIT_EMPREINTE"])
		}
		return err == nil
	}
	reads := func(after int) {
		t.Helper()
		for readOne() {
		}
		for range after {
			recordWithin(t, a, stalledLimit)
			if !readOne() {
				t.Fatal("not copied once journald reads again")
			}
		}
	}
	downs := []int{600, 7}
	for _, down := range downs {
		failure(down)
		reads(3)
	}
	stopOther()
	if worst := <-slowest; worst > 500*time.Millisecond {
		t.Errorf("the other writer was held %v", worst)
	}

	// What the process log says: each failure once, each return once with its own count.
	failed, notCopied := told(t, said.String())
	want := []int{1 + downs[0], 1 + downs[1]}
	if failed != len(downs) || !slices.Equal(notCopied, want) {
		t.Errorf("failures said %d times, returns %v", failed, notCopied)
	}
	// journald holds the gateway's lines in the file's order, but for one run per failure, as long
	// as its count.
	events, raw := readLines(t, path)
	var runs []int
	k, run := 0, 0
	for i, e := range events {
		switch {
		case e.Action != ActionCall:
		case k < len(got) && got[k] == hash(raw[i]):
			k++
			if run > 0 {
				runs, run = append(runs, run), 0
			}
		default:
			run++
		}
	}
	if k != len(got) || run != 0 || !slices.Equal(runs, want) {
		t.Errorf("journald holds %d lines, %d in the file's order; lines not copied %v", len(got), k, runs)
	}
	intact(t, len(events), path)
}

// journald stalled, then restarted: its socket made anew at the same path. The first line after
// the restart finds the old connection refused, connects again and is copied; the next ones too.
// That first line says how many were not copied while journald did not read.
func TestJournalStalledThenRestarted(t *testing.T) {
	sock := shortSocket(t)
	c := listenJournald(t, sock)
	j, err := DialJournal(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	var said bytes.Buffer
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	a, err := Open(path, "fluid-ng-gateway", slog.New(slog.NewJSONHandler(&said, nil)))
	if err != nil {
		t.Fatal(err)
	}
	a.CopyTo(j)
	for n := 0; !strings.Contains(said.String(), "copy to journald failed"); n++ {
		if n == 5000 {
			t.Fatal("journald's queue never filled")
		}
		recordWithin(t, a, 2*time.Second)
	}
	for range 5 {
		recordWithin(t, a, stalledLimit)
	}
	c.Close()
	if err := os.Remove(sock); err != nil {
		t.Fatal(err)
	}
	c = listenJournald(t, sock)
	for range 3 {
		recordWithin(t, a, stalledLimit)
	}
	got := held(t, c)
	if failed, notCopied := told(t, said.String()); failed != 1 || !slices.Equal(notCopied, []int{6}) {
		t.Errorf("failures said %d times, returns %v", failed, notCopied)
	}
	events, raw := readLines(t, path)
	var calls []string
	for i, e := range events {
		if e.Action == ActionCall {
			calls = append(calls, hash(raw[i]))
		}
	}
	if len(calls) < 3 || !slices.Equal(got, calls[len(calls)-3:]) {
		t.Errorf("journald holds %d lines after its restart, not the last 3 of %d", len(got), len(calls))
	}
	intact(t, len(events), path)
}

// Out of its wait, journald's queue full, a send keeps its connection: journald is there, and a new
// connection would only hide that it does not read. Once it reads, the same connection goes on.
// Only Linux makes the sender wait.
func TestJournalOutOfTime(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the sender waits on Linux only")
	}
	sock := shortSocket(t)
	c := listenJournald(t, sock)
	j, err := DialJournal(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	t.Cleanup(func() { c.Close() })
	conn := j.conn
	for n := 0; ; n++ {
		if n == 5000 {
			t.Fatal("journald's queue never filled")
		}
		err := j.Send([]byte("{}"), Event{Action: ActionCall}, "h", "x", 100*time.Millisecond)
		if err == nil {
			continue
		}
		if !errors.Is(err, os.ErrDeadlineExceeded) || j.conn != conn {
			t.Fatalf("%v, connected again %v", err, j.conn != conn)
		}
		break
	}
	held(t, c)
	if err := j.Send([]byte("{}"), Event{Action: ActionCall}, "h", "x", time.Second); err != nil || j.conn != conn {
		t.Fatalf("%v, connected again %v", err, j.conn != conn)
	}
}

// journald restarted makes its socket anew at the same path: the copies connect again and go on. A
// restart between two lines costs none, and nothing is said. A journald stopped for a while costs the
// lines written meanwhile, while its socket refuses and once it is gone; they are counted, and the
// first copy once journald is back says how many. Connected once only, the gateway would never copy
// again: the old connection is refused for ever.
func TestJournalRestarted(t *testing.T) {
	sock := shortSocket(t)
	c := listenJournald(t, sock)
	j, err := DialJournal(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	var said bytes.Buffer
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	a, err := Open(path, "fluid-ng-gateway", slog.New(slog.NewJSONHandler(&said, nil)))
	if err != nil {
		t.Fatal(err)
	}
	a.CopyTo(j)
	lines := func(n int) {
		t.Helper()
		for range n {
			recordWithin(t, a, 2*time.Second)
		}
	}
	gone := func() {
		t.Helper()
		if err := os.Remove(sock); err != nil {
			t.Fatal(err)
		}
	}

	lines(3)
	got := held(t, c)
	c.Close() // restarted between two lines
	gone()
	c = listenJournald(t, sock)
	lines(3)
	got = append(got, held(t, c)...)
	if s := said.String(); s != "" {
		t.Errorf("a restart between two lines is said: %s", s)
	}
	c.Close() // stopped: its socket refuses, then is gone
	lines(2)
	gone()
	lines(2)
	c = listenJournald(t, sock)
	lines(2)
	got = append(got, held(t, c)...)

	if failed, notCopied := told(t, said.String()); failed != 1 || !slices.Equal(notCopied, []int{4}) {
		t.Errorf("failures said %d times, returns %v", failed, notCopied)
	}
	events, raw := readLines(t, path)
	var calls []string
	for i, e := range events {
		if e.Action == ActionCall {
			calls = append(calls, hash(raw[i]))
		}
	}
	if len(calls) != 12 || !slices.Equal(got, slices.Concat(calls[:6], calls[10:])) {
		t.Errorf("journald holds %d lines of %d, not those copied", len(got), len(calls))
	}
	intact(t, len(events), path)
}

// A send refused for its size keeps its connection: connecting again would not make the entry
// shorter. A send journald refuses connects again once, and does not try until its wait is out.
func TestJournalSendOnce(t *testing.T) {
	sock := shortSocket(t)
	c := listenJournald(t, sock)
	j, err := DialJournal(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })

	// Too large even without its line: a field of a mebibyte.
	conn := j.conn
	huge := Event{Action: ActionCall, Target: &Target{Type: "x", Name: strings.Repeat("a", 1<<20)}}
	if err := j.Send([]byte("{}"), huge, "h", "x", time.Second); !tooLarge(err) {
		t.Fatalf("not refused for its size: %v", err)
	}
	if j.conn != conn {
		t.Error("connected again for an entry too large")
	}

	c.Close() // stopped: its socket stays, and refuses
	start := time.Now()
	if err := j.Send([]byte("{}"), Event{Action: ActionCall}, "h", "x", 2*time.Second); err == nil {
		t.Fatal("sent to a stopped journald")
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Errorf("a refused send took %v of its wait", d)
	}
}

// A journal closed by its owner stays closed: no send connects again, even to a journald that reads.
func TestJournalClosed(t *testing.T) {
	sock := shortSocket(t)
	c := listenJournald(t, sock)
	j, err := DialJournal(sock)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	if err := j.Send([]byte("{}"), Event{Action: ActionCall}, "h", "x", time.Second); !errors.Is(err, net.ErrClosed) {
		t.Errorf("sent once closed: %v", err)
	}
	if got := held(t, c); len(got) != 0 {
		t.Errorf("journald got %d entries", len(got))
	}
	if err := j.Close(); err != nil {
		t.Errorf("closed twice: %v", err)
	}
}

// serve closes the journal when it returns, which a request still running at the stop may follow:
// the close and a send that connects again do not race (go test -race), and the sends after the
// close fail.
func TestJournalCloseWhileSending(t *testing.T) {
	sock := shortSocket(t)
	c := listenJournald(t, sock)
	j, err := DialJournal(sock)
	if err != nil {
		t.Fatal(err)
	}
	c.Close() // each send connects again
	started, done := make(chan struct{}), make(chan error, 1)
	go func() {
		for n := 0; ; n++ {
			err := j.Send([]byte("{}"), Event{Action: ActionCall}, "h", "x", time.Second)
			if n == 10 {
				close(started)
			}
			if errors.Is(err, net.ErrClosed) {
				done <- nil
				return
			}
			if n == 100000 {
				done <- errors.New("never closed")
				return
			}
		}
	}()
	<-started
	if err := j.Close(); err != nil {
		t.Error(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the sends did not stop")
	}
}

// told reads the process log: how many failures it says, and the count of each return. Anything else
// there is an error: no line goes there one by one.
func told(t *testing.T, said string) (failed int, notCopied []int) {
	t.Helper()
	for l := range strings.Lines(said) {
		var m struct {
			Msg       string `json:"msg"`
			NotCopied int    `json:"not_copied"`
		}
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("%q: %v", l, err)
		}
		switch {
		case m.Msg == "audit: copy to journald failed":
			failed++
		case strings.HasPrefix(m.Msg, "audit: journald reads again"):
			notCopied = append(notCopied, m.NotCopied)
		default:
			t.Errorf("said: %s", l)
		}
	}
	return failed, notCopied
}

// recordWithin records a line, which must be written within limit, and says how long it took.
func recordWithin(t *testing.T, a *Log, limit time.Duration) time.Duration {
	t.Helper()
	start := time.Now()
	done := make(chan error, 1)
	go func() { done <- a.Record(Event{Action: ActionCall}) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(limit):
		t.Fatalf("not written within %v", limit)
	}
	return time.Since(start)
}

// Outside systemd there is no journald copy, and no error.
func TestOpenJournalOutsideSystemd(t *testing.T) {
	t.Setenv("JOURNAL_STREAM", "")
	t.Setenv("INVOCATION_ID", "")
	j, err := OpenJournal(filepath.Join(t.TempDir(), "none"))
	if j != nil || err != nil {
		t.Fatalf("%v %v", j, err)
	}
	t.Setenv("INVOCATION_ID", "x")
	if _, err := OpenJournal(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Fatal("under systemd, a missing socket is an error")
	}
}

// A value holding a newline takes the protocol's binary form.
// A rotated file that cannot be read stops the writer: the chain cannot go on from it.
func TestRotatedUnreadable(t *testing.T) {
	for name, unreadable := range map[string]func(old string) error{
		// It does not open: a link to itself, which no one follows, root included (ELOOP).
		"a loop": func(old string) error { return os.Symlink(filepath.Base(old), old) },
		// It opens, but is not read: a directory, root included (EISDIR).
		"a directory": func(old string) error { return os.Mkdir(old, 0o700) },
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "audit.jsonl")
			a := open(t, path)
			record(t, a, Event{Action: ActionCall})
			if err := os.Rename(path, path+"-20261114-1"); err != nil {
				t.Fatal(err)
			}
			// The newest of the rotated files is the one the chain goes on from.
			if err := unreadable(path + "-20261114-2"); err != nil {
				t.Fatal(err)
			}
			if err := a.Record(Event{Action: ActionCall}); err == nil {
				t.Fatal("written without its chain")
			}
			if b, _ := os.ReadFile(path); len(b) != 0 {
				t.Fatalf("%q", b)
			}
		})
	}
}

// Both refusals for size get the entry sent again without its line; any other error does not.
func TestTooLarge(t *testing.T) {
	for err, want := range map[error]bool{
		syscall.EMSGSIZE: true, syscall.ENOBUFS: true, fmt.Errorf("write: %w", syscall.EMSGSIZE): true,
		syscall.ECONNREFUSED: false, nil: false,
	} {
		if tooLarge(err) != want {
			t.Errorf("%v: %v", err, !want)
		}
	}
}

func TestEncodeJournal(t *testing.T) {
	got := encodeJournal([][2]string{{"A", "1"}, {"B", "x\ny"}})
	var want bytes.Buffer
	want.WriteString("A=1\nB\n")
	_ = binary.Write(&want, binary.LittleEndian, uint64(3))
	want.WriteString("x\ny\n")
	if !bytes.Equal(got, want.Bytes()) {
		t.Errorf("%q", got)
	}
}

// shortSocket is a path for a socket in a directory of its own: short, as socket names are bounded.
func shortSocket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "jd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "s")
}

// listenJournald listens like journald at sock. Closed, it leaves its socket, which then refuses.
func listenJournald(t *testing.T, sock string) *net.UnixConn {
	t.Helper()
	c, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: sock, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// held reads what journald holds at c, until nothing comes for 200 ms: the hashes of its entries, in
// their order.
func held(t *testing.T, c *net.UnixConn) []string {
	t.Helper()
	var got []string
	buf := make([]byte, 1<<20)
	for {
		_ = c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		n, err := c.Read(buf)
		if err != nil {
			return got
		}
		got = append(got, decodeJournal(t, buf[:n])["FLUIDNG_AUDIT_EMPREINTE"])
	}
}

// journaldStub listens like journald, and returns its socket and a reader of one entry.
func journaldStub(t *testing.T) (string, func() map[string]string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "jd") // a short path: socket names are bounded
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	c, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: sock, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	_ = c.SetReadBuffer(8 << 20)
	return sock, func() map[string]string {
		t.Helper()
		buf := make([]byte, 8<<20)
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		n, err := c.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		return decodeJournal(t, buf[:n])
	}
}

func decodeJournal(t *testing.T, b []byte) map[string]string {
	t.Helper()
	out := map[string]string{}
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			t.Fatalf("no end: %q", b)
		}
		line := string(b[:i])
		b = b[i+1:]
		if k, v, ok := strings.Cut(line, "="); ok {
			out[k] = v
			continue
		}
		n := binary.LittleEndian.Uint64(b[:8])
		out[line] = string(b[8 : 8+n])
		b = b[8+n+1:]
	}
	return out
}
