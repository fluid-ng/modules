// SPDX-License-Identifier: AGPL-3.0-or-later

package spell

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The test binary doubles as a fake engine: run with SPELL_FAKE=1, it speaks the ispell pipe
// protocol the way aspell -a does, over a tiny dictionary.
func TestMain(m *testing.M) {
	if os.Getenv("FAKE_CHILD") == "1" {
		fakeChild()
		os.Exit(0)
	}
	if os.Getenv("SPELL_FAKE") == "1" {
		fakeEngine()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

var (
	fakeKnown       = map[string]bool{"bonjour": true, "le": true, "monde": true, "l": true, "été": true}
	fakeSuggestions = map[string][]string{
		"mond":   {"monde", "mont", "mon"},
		"bonjur": {"bonjour"},
		"étté":   {"été", "étêté"},
	}
)

func fakeEngine() {
	if starts := os.Getenv("FAKE_STARTS"); starts != "" {
		f, _ := os.OpenFile(starts, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		fmt.Fprintln(f, os.Getpid())
		f.Close()
	}
	if !slices.Contains(os.Args[1:], "-a") {
		fmt.Fprintln(os.Stderr, "fake: not in pipe mode")
		os.Exit(1)
	}
	mode := os.Getenv("FAKE_MODE")
	// An engine that does not start and closes its output first. "late" writes its error once its
	// input is closed, then ends; "mute" never writes nor ends.
	if mode == "late" || mode == "mute" {
		os.Stdout.Close()
		if mode == "mute" {
			for {
				time.Sleep(time.Hour)
			}
		}
		_, _ = io.Copy(io.Discard, os.Stdin)
		fmt.Fprintln(os.Stderr, `Error: No word lists can be found for the language "fr".`)
		os.Exit(1)
	}
	if mode == "nobanner" || slices.Contains(os.Args[1:], "--lang=xx") {
		fmt.Fprintln(os.Stderr, `Error: No word lists can be found for the language "xx".`)
		os.Exit(1)
	}
	out := bufio.NewWriter(os.Stdout)
	fmt.Fprintln(out, "@(#) International Ispell Version 3.1.20 (but really Aspell 0.60.8)")
	out.Flush()
	if mode == "orphan" {
		startChild()
	}
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		line := in.Text()
		// Hanging is sleeping: blocked with no timer, the program would end on a deadlock.
		if mode == "hang" || mode == "orphan" && line == "^pendu" {
			for {
				time.Sleep(time.Hour)
			}
		}
		word, ok := strings.CutPrefix(line, "^")
		if !ok {
			fmt.Fprintln(os.Stderr, "fake: line without ^")
			os.Exit(1)
		}
		tokens := []string{word}
		if mode == "elision" {
			tokens = strings.Split(word, "'")
		}
		offset := 0
		for _, tok := range tokens {
			switch {
			case tok == "":
			case fakeKnown[tok]:
				fmt.Fprintln(out, "*")
			case fakeSuggestions[tok] != nil:
				s := fakeSuggestions[tok]
				fmt.Fprintf(out, "& %s %d %d: %s\n", tok, len(s), offset, strings.Join(s, ", "))
			default:
				fmt.Fprintf(out, "# %s %d\n", tok, offset)
			}
			offset += len(tok) + 1
		}
		fmt.Fprintln(out)
		out.Flush()
		if mode == "crash" {
			os.Exit(3)
		}
	}
}

// childDelay is how long the engine's child waits, once the engine has died, before writing.
const childDelay = 500 * time.Millisecond

// childPipe is the engine's end of a pipe to its child, which reads end of file once the engine is
// gone. Kept here, so that it is not collected, and closed, before.
var childPipe *os.File

// startChild starts a child of the engine that keeps the engine's stderr.
func startChild() {
	r, w, err := os.Pipe()
	if err != nil {
		os.Exit(4)
	}
	exe, err := os.Executable()
	if err != nil {
		os.Exit(4)
	}
	cmd := exec.Command(exe)
	cmd.Env = []string{"FAKE_CHILD=1", "FAKE_MARK=" + os.Getenv("FAKE_MARK")}
	cmd.Stderr = os.Stderr
	cmd.ExtraFiles = []*os.File{r}
	if err := cmd.Start(); err != nil {
		os.Exit(4)
	}
	r.Close()
	childPipe = w
}

// fakeChild waits for the engine to die, writes on the stderr it kept childDelay after, then
// leaves its process id in FAKE_MARK.
func fakeChild() {
	_, _ = io.Copy(io.Discard, os.NewFile(3, "engine"))
	time.Sleep(childDelay)
	fmt.Fprintln(os.Stderr, "fake: the child writes after the engine died")
	mark := os.Getenv("FAKE_MARK")
	if os.WriteFile(mark+".tmp", []byte(strconv.Itoa(os.Getpid())), 0o600) == nil {
		_ = os.Rename(mark+".tmp", mark)
	}
}

func fakeChecker(t *testing.T, mode string, perDict int) (*Checker, string) {
	t.Helper()
	return fakeCheckerWith(t, mode, perDict, nil)
}

// fakeCheckerWith gives a checker over the fake engine, with a log and more environment.
func fakeCheckerWith(t *testing.T, mode string, perDict int, log *slog.Logger, env ...string) (*Checker, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	starts := filepath.Join(t.TempDir(), "starts")
	e := Engine{Kind: "aspell", Path: exe,
		Env: append([]string{"SPELL_FAKE=1", "FAKE_MODE=" + mode, "FAKE_STARTS=" + starts}, env...)}
	c, err := NewChecker(e, []string{"fr", "en_US", "en", "xx"}, perDict, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c, starts
}

func countStarts(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	return strings.Count(string(b), "\n")
}

// lastStart gives the process id of the last engine started.
func lastStart(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Fields(string(b))
	if len(lines) == 0 {
		t.Fatal("no engine started")
	}
	pid, err := strconv.Atoi(lines[len(lines)-1])
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

// waitGone waits up to 2 s for the process to be gone. A process ended but not waited for is still
// there to kill(pid, 0), on Linux as on macOS: this checks the reaping too.
func waitGone(t *testing.T, pid int) {
	t.Helper()
	for i := 0; ; i++ {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		if i == 100 {
			t.Fatalf("process %d still there 2 s after the answer", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// markedChild waits for the engine's child to have written, and gives its process id.
func markedChild(t *testing.T, mark string) int {
	t.Helper()
	for i := 0; ; i++ {
		if b, err := os.ReadFile(mark); err == nil {
			pid, err := strconv.Atoi(string(b))
			if err != nil {
				t.Fatal(err)
			}
			return pid
		}
		if i == 150 {
			t.Fatal("the engine's child has not written 3 s after the answer")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// orphanChecker gives a checker whose engine has a child keeping its stderr. The engine is started
// by a first check; the next one, on "pendu", hangs. mark is where the child leaves its process id,
// once it has written.
func orphanChecker(t *testing.T, log *slog.Logger) (*Checker, string) {
	t.Helper()
	mark := filepath.Join(t.TempDir(), "mark")
	c, _ := fakeCheckerWith(t, "orphan", 1, log, "FAKE_MARK="+mark)
	if _, err := c.Check(context.Background(), "fr", []string{"mond"}); err != nil {
		t.Fatal(err)
	}
	return c, mark
}

func TestCheckerFindsMisspellings(t *testing.T) {
	c, _ := fakeChecker(t, "", 1)
	got, err := c.Check(context.Background(), "fr", []string{"bonjour", "mond", "le", "bonjur", "xyz"})
	if err != nil {
		t.Fatal(err)
	}
	want := []Misspelling{
		{"mond", []string{"monde", "mont", "mon"}},
		{"bonjur", []string{"bonjour"}},
		{"xyz", nil},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestCheckerReportsTheTokenTheEngineSplit(t *testing.T) {
	c, _ := fakeChecker(t, "elision", 1)
	got, err := c.Check(context.Background(), "fr", []string{"l'été", "l'étté"})
	if err != nil {
		t.Fatal(err)
	}
	want := []Misspelling{{"étté", []string{"été", "étêté"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestCheckerReusesItsProcess(t *testing.T) {
	c, starts := fakeChecker(t, "", 1)
	for range 5 {
		if _, err := c.Check(context.Background(), "fr", []string{"mond"}); err != nil {
			t.Fatal(err)
		}
	}
	if n := countStarts(t, starts); n != 1 {
		t.Errorf("%d engine starts for 5 checks, want 1", n)
	}
}

func TestCheckerConcurrentUsesAtMostPerDict(t *testing.T) {
	c, starts := fakeChecker(t, "", 2)
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for range 40 {
		wg.Go(func() {
			got, err := c.Check(context.Background(), "fr", []string{"bonjour", "mond", "bonjur"})
			if err == nil && len(got) != 2 {
				err = fmt.Errorf("got %q", got)
			}
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := countStarts(t, starts); n < 1 || n > 2 {
		t.Errorf("%d engine starts, want 1 or 2", n)
	}
}

func TestCheckerTimeoutKillsAndRecovers(t *testing.T) {
	c, starts := fakeChecker(t, "hang", 1)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	begin := time.Now()
	if _, err := c.Check(ctx, "fr", []string{"mond"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the deadline: the engine hangs", err)
	}
	if d := time.Since(begin); d > 3*time.Second {
		t.Errorf("gave up after %v", d)
	}
	// The hung process is killed and waited for.
	waitGone(t, lastStart(t, starts))
	// The hung process is not reused: the next check starts another one.
	ctx2, cancel2 := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel2()
	_, _ = c.Check(ctx2, "fr", []string{"mond"})
	if n := countStarts(t, starts); n != 2 {
		t.Errorf("%d engine starts, want 2", n)
	}
}

func TestCheckerEngineDiesMidway(t *testing.T) {
	c, starts := fakeChecker(t, "crash", 1)
	if _, err := c.Check(context.Background(), "fr", []string{"mond", "bonjur"}); err == nil {
		t.Fatal("no error when the engine dies")
	}
	if _, err := c.Check(context.Background(), "fr", []string{"mond"}); err != nil {
		t.Fatalf("one word, the engine answers before dying: %v", err)
	}
	if n := countStarts(t, starts); n != 2 {
		t.Errorf("%d engine starts, want 2", n)
	}
	// The process kept idle has died since: the check goes on with a fresh one, once.
	if got, err := c.Check(context.Background(), "fr", []string{"mond"}); err != nil || len(got) != 1 {
		t.Fatalf("after the idle engine died: %q %v", got, err)
	}
	if n := countStarts(t, starts); n != 3 {
		t.Errorf("%d engine starts, want 3", n)
	}
	// A request that kills a fresh engine fails without starting more than one other.
	if _, err := c.Check(context.Background(), "fr", []string{"mond", "bonjur"}); err == nil {
		t.Fatal("no error when the engine dies")
	}
	if n := countStarts(t, starts); n != 4 {
		t.Errorf("%d engine starts, want 4 (the dead idle one fails, then one fresh try)", n)
	}
}

// Every idle process died at once (out of memory): the retry does not take another dead one.
func TestCheckerAllIdleEnginesDied(t *testing.T) {
	c, starts := fakeChecker(t, "", 2)
	p := c.pool("fr")
	for range 2 {
		pr, err := start(context.Background(), c.engine, "fr")
		if err != nil {
			t.Fatal(err)
		}
		pr.kill()
		p.idle = append(p.idle, pr)
	}
	if got, err := c.Check(context.Background(), "fr", []string{"mond"}); err != nil || len(got) != 1 {
		t.Fatalf("after every idle engine died: %q %v", got, err)
	}
	if n := countStarts(t, starts); n != 3 {
		t.Errorf("%d engine starts, want 3 (two dead, one fresh)", n)
	}
}

func TestCheckerEngineThatDoesNotStart(t *testing.T) {
	c, _ := fakeChecker(t, "", 1)
	_, err := c.Check(context.Background(), "xx", []string{"mond"})
	if err == nil || !strings.Contains(err.Error(), "No word lists") {
		t.Fatalf("err = %v, want the engine's stderr", err)
	}
}

// The error of an engine that does not start carries its stderr whole, even written after its
// output closed. The stand-in writes only once its input is closed: reading stderr before the
// engine has ended, or killing it first, finds nothing. It ends by itself, well before the bound.
func TestCheckerEngineThatDoesNotStartWritesLate(t *testing.T) {
	c, _ := fakeChecker(t, "late", 1)
	begin := time.Now()
	_, err := c.Check(context.Background(), "fr", []string{"mond"})
	if err == nil || !strings.Contains(err.Error(), "No word lists") {
		t.Fatalf("err = %v, want the engine's stderr", err)
	}
	if d := time.Since(begin); d >= waitBound {
		t.Errorf("answered after %v: the engine ended by itself, the bound %v is not for it", d, waitBound)
	}
}

// One that neither writes nor ends is killed at the bound: the error comes back, and the process
// is gone.
func TestCheckerEngineThatDoesNotStartNorEnd(t *testing.T) {
	bound := waitBound
	defer func() { waitBound = bound }()
	waitBound = 200 * time.Millisecond
	c, starts := fakeChecker(t, "mute", 1)
	answer := make(chan error, 1)
	begin := time.Now()
	go func() {
		_, err := c.Check(context.Background(), "fr", []string{"mond"})
		answer <- err
	}()
	select {
	case err := <-answer:
		if err == nil || !strings.Contains(err.Error(), "gave no banner") {
			t.Fatalf("err = %v, want no banner", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no answer 10 s after the start: the engine that does not end is waited for without bound")
	}
	if d := time.Since(begin); d < waitBound || d >= bound {
		t.Errorf("answered after %v, want the bound set here, %v, not %v", d, waitBound, bound)
	}
	waitGone(t, lastStart(t, starts))
}

// The log of a failed check carries the engine's stderr whole. Here a child keeps it, and writes
// there only childDelay after the engine was killed at the timeout: read at once, it is empty.
func TestCheckerLogsTheStderrOfAKilledEngine(t *testing.T) {
	var logged bytes.Buffer
	c, mark := orphanChecker(t, slog.New(slog.NewTextHandler(&logged, nil)))
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := c.Check(ctx, "fr", []string{"pendu"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the deadline", err)
	}
	if !strings.Contains(logged.String(), "the child writes after the engine died") {
		t.Errorf("log = %q, want the stderr written after the engine died", logged.String())
	}
	waitGone(t, markedChild(t, mark))
}

// Without a log, nothing waits for the killed engine: the check answers before the child writes.
func TestCheckerWithoutLogDoesNotWaitForAKilledEngine(t *testing.T) {
	c, mark := orphanChecker(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := c.Check(ctx, "fr", []string{"pendu"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the deadline", err)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the check waited for the killed engine, with no log to write")
	}
	waitGone(t, markedChild(t, mark))
}

func TestCheckerUnknownDictionaryStartsNothing(t *testing.T) {
	c, starts := fakeChecker(t, "", 1)
	if _, err := c.Check(context.Background(), "de", []string{"mond"}); err == nil {
		t.Fatal("no error for a dictionary outside the list")
	}
	if n := countStarts(t, starts); n != 0 {
		t.Errorf("%d engine starts, want 0", n)
	}
}

func TestNewCheckerRefuses(t *testing.T) {
	ok := Engine{Kind: "aspell", Path: "/usr/bin/aspell"}
	if _, err := NewChecker(Engine{Kind: "aspell", Path: "aspell"}, []string{"fr"}, 1, nil); err == nil {
		t.Error("relative engine path accepted")
	}
	for _, d := range []string{"-x", "--lang=fr", "a b", "", "fr\n", strings.Repeat("a", 65)} {
		if _, err := NewChecker(ok, []string{d}, 1, nil); err == nil {
			t.Errorf("dictionary %q accepted", d)
		}
	}
	if _, err := NewChecker(ok, nil, 1, nil); err == nil {
		t.Error("empty dictionary list accepted")
	}
}

func TestResolve(t *testing.T) {
	c, err := NewChecker(Engine{Kind: "aspell", Path: "/usr/bin/aspell"}, []string{"fr", "en", "en_US"}, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		"fr": "fr", "fr_FR": "fr", "en_US": "en_US", "en_GB": "en", "en_EN": "en", "de_DE": "", "-fr": "", "": "",
	} {
		got, ok := c.Resolve(in)
		if got != want || ok != (want != "") {
			t.Errorf("Resolve(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}

	// Hunspell names its dictionaries after a region only.
	h, err := NewChecker(Engine{Kind: "hunspell", Path: "/usr/bin/hunspell"}, []string{"fr_CH", "fr_FR", "en_US", "en_GB"}, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		"fr": "fr_FR", "fr_BE": "fr_FR", "fr_CH": "fr_CH", "en_EN": "en_GB", "en": "en_GB", "de": "", "-en": "",
	} {
		got, ok := h.Resolve(in)
		if got != want || ok != (want != "") {
			t.Errorf("hunspell: Resolve(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
}

func TestParseLine(t *testing.T) {
	cases := []struct {
		line string
		bad  bool
		m    Misspelling
		err  bool
	}{
		{line: "*"},
		{line: "+ ROOT"},
		{line: "-"},
		{line: "& mond 3 0: monde, mont, mon", bad: true, m: Misspelling{"mond", []string{"monde", "mont", "mon"}}},
		{line: "& peutetre 1 4: peut être", bad: true, m: Misspelling{"peutetre", []string{"peut être"}}},
		{line: "? wrod 0 0: word", bad: true, m: Misspelling{"wrod", []string{"word"}}},
		{line: "# xyz 12", bad: true, m: Misspelling{Word: "xyz"}},
		{line: "& mond", err: true},
		{line: "#", err: true},
		{line: "@(#) banner again", err: true},
	}
	for _, c := range cases {
		m, bad, err := parseLine(c.line)
		if (err != nil) != c.err || bad != c.bad || !reflect.DeepEqual(m, c.m) {
			t.Errorf("parseLine(%q) = %q, %v, %v", c.line, m, bad, err)
		}
	}
}
