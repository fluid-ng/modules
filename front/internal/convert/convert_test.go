package convert

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/fakeexec"
)

// fakeTool writes an executable shell script and returns its path. It is written by fakeexec: a fresh script is run at once
// (see its WriteFile).
func fakeTool(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := fakeexec.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// waitFor polls cond until it holds or the deadline passes, failing the test on timeout. Polling to a
// deadline is steadier than a fixed sleep under -race and a loaded reproducible build.
func waitFor(t *testing.T, within time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !cond() {
		t.Fatalf("condition not met within %v", within)
	}
}

// A soffice that writes "<outdir>/<base>.pdf"; SLEEP (env) makes it hang, to test the deadline.
const fakeSoffice = `
outdir=.
while [ $# -gt 0 ]; do
  case "$1" in
    --outdir) outdir="$2"; shift 2 ;;
    *) last="$1"; shift ;;
  esac
done
[ -z "$SLEEP" ] || sleep "$SLEEP"
base=$(basename "$last"); base=${base%.*}
printf '%%PDF-1.4 soffice\n' > "$outdir/$base.pdf"
`

// A pdftotext that prints "TXT:" then the pdf it was given (4th arg: -q -enc UTF-8 <pdf> -).
const fakePdftotext = `printf 'TXT:'; cat "$4"`

func newTestConv(t *testing.T, sleep string, opt Options) *Converter {
	t.Helper()
	so := fakeTool(t, "soffice", fakeSoffice)
	pt := fakeTool(t, "pdftotext", fakePdftotext)
	if sleep != "" {
		// wrap soffice so it sleeps
		so = fakeTool(t, "soffice-slow", "SLEEP="+sleep+" exec "+so+" \"$@\"")
	}
	c := New(Tools{Soffice: so, PDFToText: pt}, opt)
	if err := c.CheckTools(); err != nil {
		t.Fatal(err)
	}
	return c
}

func odt(n int) []byte { return append([]byte(magicZIP), make([]byte, n)...) }
func pdf() []byte      { return []byte("%PDF-1.7\nhello\n") }
func rtf() []byte      { return []byte(`{\rtf1\ansi hello}`) }

func TestSniff(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		kind Kind
		ok   bool
	}{
		{"a.pdf", pdf(), PDF, true},
		{"a.odt", odt(10), ODF, true},
		{"a.docx", odt(10), OOXML, true},
		{"a.doc", append(append([]byte{}, magicOLE...), 0, 0), Office, true},
		{"a.rtf", rtf(), RTF, true},
		{"a.ott", odt(10), ODF, true},      // OpenDocument text template
		{"a.ots", odt(10), ODF, true},      // spreadsheet template
		{"a.otp", odt(10), ODF, true},      // presentation template
		{"a.pdf", odt(10), Unknown, false}, // extension/magic mismatch
		{"a.odt", pdf(), Unknown, false},   // disguised
		{"a.rtf", pdf(), Unknown, false},   // rtf extension, not rtf bytes
		{"a.odt", rtf(), Unknown, false},   // rtf bytes disguised as odt
		{"a.exe", pdf(), Unknown, false},   // unknown extension
		{"noext", pdf(), Unknown, false},
	}
	for _, c := range cases {
		k, _, err := sniff(c.name, c.data)
		if (err == nil) != c.ok || (c.ok && k != c.kind) {
			t.Errorf("sniff(%q): kind=%v err=%v, want kind=%v ok=%v", c.name, k, err, c.kind, c.ok)
		}
	}
}

func TestPDFPassthrough(t *testing.T) {
	c := newTestConv(t, "", Options{})
	out, err := c.PDF(context.Background(), "a.pdf", pdf())
	if err != nil || string(out) != string(pdf()) {
		t.Fatalf("PDF passthrough: out=%q err=%v", out, err)
	}
}

func TestTextOfPDF(t *testing.T) {
	c := newTestConv(t, "", Options{})
	out, err := c.Text(context.Background(), "a.pdf", pdf())
	if err != nil || !strings.HasPrefix(string(out), "TXT:%PDF-1.7") {
		t.Fatalf("text of pdf: out=%q err=%v", out, err)
	}
}

func TestOfficeToPDFAndText(t *testing.T) {
	c := newTestConv(t, "", Options{})
	p, err := c.PDF(context.Background(), "a.odt", odt(20))
	if err != nil || !strings.HasPrefix(string(p), "%PDF-1.4 soffice") {
		t.Fatalf("odt->pdf: out=%q err=%v", p, err)
	}
	txt, err := c.Text(context.Background(), "a.odt", odt(20))
	if err != nil || !strings.Contains(string(txt), "soffice") {
		t.Fatalf("odt->text: out=%q err=%v", txt, err)
	}
}

func TestRTFToPDFAndText(t *testing.T) {
	c := newTestConv(t, "", Options{})
	p, err := c.PDF(context.Background(), "a.rtf", rtf())
	if err != nil || !strings.HasPrefix(string(p), "%PDF-1.4 soffice") {
		t.Fatalf("rtf->pdf: out=%q err=%v", p, err)
	}
	txt, err := c.Text(context.Background(), "a.rtf", rtf())
	if err != nil || !strings.Contains(string(txt), "soffice") {
		t.Fatalf("rtf->text: out=%q err=%v", txt, err)
	}
}

func TestODFTemplateToPDF(t *testing.T) {
	c := newTestConv(t, "", Options{})
	for _, name := range []string{"a.ott", "a.ots", "a.otp"} {
		p, err := c.PDF(context.Background(), name, odt(20))
		if err != nil || !strings.HasPrefix(string(p), "%PDF-1.4 soffice") {
			t.Fatalf("%s->pdf: out=%q err=%v", name, p, err)
		}
	}
}

func TestUnsupported(t *testing.T) {
	c := newTestConv(t, "", Options{})
	if _, err := c.Text(context.Background(), "a.exe", pdf()); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("want ErrUnsupported, got %v", err)
	}
}

func TestMaxInput(t *testing.T) {
	c := newTestConv(t, "", Options{MaxInput: 100})
	if _, err := c.PDF(context.Background(), "a.odt", odt(200)); err == nil || errors.Is(err, ErrUnsupported) {
		t.Fatalf("want size error, got %v", err)
	}
}

func TestTimeoutKills(t *testing.T) {
	c := newTestConv(t, "5", Options{Timeout: 200 * time.Millisecond})
	start := time.Now()
	_, err := c.PDF(context.Background(), "a.odt", odt(20))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want DeadlineExceeded, got %v", err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("timeout not enforced promptly: %v", d)
	}
}

func TestBusyWhenSaturated(t *testing.T) {
	c := newTestConv(t, "1", Options{Workers: 1, Queue: 0, Timeout: 5 * time.Second})
	var wg sync.WaitGroup
	var mu sync.Mutex
	busy, ok := 0, 0
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := c.PDF(context.Background(), "a.odt", odt(20))
			mu.Lock()
			defer mu.Unlock()
			if errors.Is(err, ErrBusy) {
				busy++
			} else if err == nil {
				ok++
			} else {
				t.Errorf("unexpected err: %v", err)
			}
		}()
	}
	wg.Wait()
	if busy != 1 || ok != 1 {
		t.Fatalf("want 1 busy + 1 ok, got busy=%d ok=%d", busy, ok)
	}
}

func TestSelfTestHealth(t *testing.T) {
	// Healthy: the fake soffice produces a PDF, so the self-test passes and health is clear but timestamped.
	c := newTestConv(t, "", Options{})
	if err := c.SelfTest(context.Background()); err != nil {
		t.Fatalf("self-test should pass with a working soffice: %v", err)
	}
	if text, when := c.Health(); text != "" || when.IsZero() {
		t.Fatalf("health should be clear and timestamped, got text=%q zero=%v", text, when.IsZero())
	}

	// Degraded then recovered, on the SAME converter: a marker file makes soffice fail, like a broken
	// shared cache; removing it lets it work again. The self-test records the degraded state (pointing at
	// the shared cache, carrying the soffice stderr) and clears it on recovery.
	marker := filepath.Join(t.TempDir(), "broken")
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	so := fakeTool(t, "soffice-flap",
		"if [ -e '"+marker+"' ]; then echo 'terminate called ... DeploymentException' >&2; exit 1; fi\n"+fakeSoffice)
	pt := fakeTool(t, "pdftotext", fakePdftotext)
	fc := New(Tools{Soffice: so, PDFToText: pt}, Options{})

	if err := fc.SelfTest(context.Background()); err == nil {
		t.Fatal("self-test should fail while soffice is broken")
	}
	text, when := fc.Health()
	if text == "" || when.IsZero() {
		t.Fatal("health should record the degraded state")
	}
	if !strings.Contains(text, "/var/spool/libreoffice") || !strings.Contains(text, "DeploymentException") {
		t.Fatalf("health should point at the shared cache and carry the soffice stderr, got %q", text)
	}

	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := fc.SelfTest(context.Background()); err != nil {
		t.Fatalf("self-test should pass after recovery: %v", err)
	}
	if text, _ := fc.Health(); text != "" {
		t.Fatalf("health should clear after recovery, got %q", text)
	}
}

// soffice stub that counts its launches in a file (one byte per launch), then behaves like fakeSoffice.
func countingSoffice(t *testing.T, counter string) string {
	return fakeTool(t, "soffice-count", "printf x >> "+counter+"\n"+fakeSoffice)
}

func TestHealthRefreshPolicy(t *testing.T) {
	cnt := filepath.Join(t.TempDir(), "n")
	c := New(Tools{Soffice: countingSoffice(t, cnt), PDFToText: fakeTool(t, "pdftotext", fakePdftotext)}, Options{Workers: 2})
	launches := func() int { b, _ := os.ReadFile(cnt); return len(b) }

	// A never-evaluated converter is infinitely stale: a health tick must self-test.
	c.RefreshHealthAsync()
	waitFor(t, 2*time.Second, func() bool { return launches() >= 1 })
	waitFor(t, 2*time.Second, func() bool { return !c.selfTestRunning.Load() }) // let it finish before the negative check
	n := launches()

	// Healthy and just confirmed (a real success): a health tick must do nothing (no idle self-test).
	c.recordGood()
	c.RefreshHealthAsync()
	time.Sleep(300 * time.Millisecond)
	if launches() != n {
		t.Fatalf("healthy and fresh: RefreshHealthAsync should not self-test, launches %d -> %d", n, launches())
	}
}

func TestSelfTestSingleFlight(t *testing.T) {
	cnt := filepath.Join(t.TempDir(), "n")
	// A slow soffice so the first self-test is still running when the next kicks arrive.
	so := fakeTool(t, "soffice-slow-count", "printf x >> "+cnt+"; sleep 0.5\n"+fakeSoffice)
	c := New(Tools{Soffice: so, PDFToText: fakeTool(t, "pdftotext", fakePdftotext)}, Options{Workers: 2})
	c.kickSelfTest()
	c.kickSelfTest()
	c.kickSelfTest()
	launches := func() int { b, _ := os.ReadFile(cnt); return len(b) }
	waitFor(t, 2*time.Second, func() bool { return launches() >= 1 })           // the one self-test has started
	waitFor(t, 2*time.Second, func() bool { return !c.selfTestRunning.Load() }) // and finished
	if n := launches(); n != 1 {
		t.Fatalf("single-flight: want 1 soffice launch for three kicks, got %d", n)
	}
}

func TestReportErrorPriority(t *testing.T) {
	pt := fakeTool(t, "pdftotext", fakePdftotext)
	// Degraded (failing self-test) AND a sticky last-conversion error: the report shows the degraded one.
	bad := New(Tools{Soffice: fakeTool(t, "soffice-bad", "echo 'uno_packages boom' >&2; exit 1"), PDFToText: pt}, Options{Workers: 2})
	bad.noteError(errors.New("STICKY-LAST-CONVERSION"))
	if err := bad.SelfTest(context.Background()); err == nil {
		t.Fatal("self-test should fail")
	}
	text, when := bad.ReportError()
	if when.IsZero() || strings.Contains(text, "STICKY-LAST") || !strings.Contains(text, "LibreOffice") {
		t.Fatalf("ReportError must show the degraded health before the sticky error, got %q", text)
	}
	// Healthy: the report falls back to the sticky last-conversion error.
	good := New(Tools{Soffice: fakeTool(t, "soffice", fakeSoffice), PDFToText: pt}, Options{Workers: 2})
	good.noteError(errors.New("STICKY-ONLY"))
	if text, _ := good.ReportError(); !strings.Contains(text, "STICKY-ONLY") {
		t.Fatalf("healthy: ReportError should fall back to LastError, got %q", text)
	}
}

// TestDoKicksSelfTestOnlyOnSoffice pins the policy that a real conversion confirms the engine with a
// self-test ONLY when LibreOffice itself failed — not when pdftotext fails on a document. Kills the mutant
// that drops c.kickSelfTest() from do()'s defer, and guards point A (the errSoffice gate).
func TestDoKicksSelfTestOnlyOnSoffice(t *testing.T) {
	pt := fakeTool(t, "pdftotext", fakePdftotext)

	// (a) An office conversion fails inside soffice: do() must kick a confirming self-test, which launches
	// soffice a second time (1 for the conversion, >=2 once the self-test has run).
	soCnt := filepath.Join(t.TempDir(), "so")
	soFail := fakeTool(t, "soffice-failcount", "printf x >> "+soCnt+"; echo boom >&2; exit 1")
	ca := New(Tools{Soffice: soFail, PDFToText: pt}, Options{Workers: 2})
	launches := func() int { b, _ := os.ReadFile(soCnt); return len(b) }
	if _, err := ca.PDF(context.Background(), "a.odt", odt(20)); err == nil {
		t.Fatal("conversion should fail while soffice is broken")
	}
	waitFor(t, 2*time.Second, func() bool { return launches() >= 2 })
	waitFor(t, 2*time.Second, func() bool { return !ca.selfTestRunning.Load() }) // let the background self-test finish cleanly

	// (b) A PDF whose pdftotext fails is a document fault, not LibreOffice: do() must NOT self-test, so
	// soffice is never launched by this path. A fresh converter means single-flight cannot mask a wrong kick.
	soCnt2 := filepath.Join(t.TempDir(), "so2")
	soOK := fakeTool(t, "soffice-okcount", "printf x >> "+soCnt2+"\n"+fakeSoffice)
	ptFail := fakeTool(t, "pdftotext-fail", "echo boom >&2; exit 1")
	cb := New(Tools{Soffice: soOK, PDFToText: ptFail}, Options{Workers: 2})
	launches2 := func() int { b, _ := os.ReadFile(soCnt2); return len(b) }
	if _, err := cb.Text(context.Background(), "a.pdf", pdf()); err == nil {
		t.Fatal("pdf text should fail while pdftotext is broken")
	}
	time.Sleep(300 * time.Millisecond) // leave time for any (wrong) self-test to launch soffice
	if launches2() != 0 {
		t.Fatalf("a pdftotext failure must not kick a LibreOffice self-test: soffice launched %d time(s)", launches2())
	}
}

// TestDoRecordsGoodThroughConversion pins that a real, successful conversion clears a degraded state —
// through do(), not by calling recordGood() directly. Kills the mutant that drops c.recordGood() from do().
func TestDoRecordsGoodThroughConversion(t *testing.T) {
	// soffice fails while a marker exists (to degrade via a self-test), then works once it is gone.
	marker := filepath.Join(t.TempDir(), "broken")
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	so := fakeTool(t, "soffice-flap",
		"if [ -e '"+marker+"' ]; then echo boom >&2; exit 1; fi\n"+fakeSoffice)
	c := New(Tools{Soffice: so, PDFToText: fakeTool(t, "pdftotext", fakePdftotext)}, Options{Workers: 2})

	// Degrade: a self-test fails and records the degraded state.
	if err := c.SelfTest(context.Background()); err == nil {
		t.Fatal("self-test should fail while soffice is broken")
	}
	if text, _ := c.Health(); text == "" {
		t.Fatal("health should be degraded after a failed self-test")
	}

	// Recover, then run a REAL conversion through do(): its success must clear health via recordGood.
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PDF(context.Background(), "a.odt", odt(20)); err != nil {
		t.Fatalf("conversion should succeed after recovery: %v", err)
	}
	if text, when := c.Health(); text != "" || when.IsZero() {
		t.Fatalf("a successful conversion must clear health (recordGood), got text=%q zero=%v", text, when.IsZero())
	}
}

// TestDegradedMsgWorkDir pins that a self-test which cannot use its work directory names the work
// directory, not LibreOffice. Kills the mutant that drops the errWorkDir case of degradedMsg.
func TestDegradedMsgWorkDir(t *testing.T) {
	err := fmt.Errorf("%w: %w", errWorkDir, errors.New("stat /nope: no such file or directory"))
	msg := degradedMsg(err)
	if !strings.HasPrefix(msg, "work directory unusable") {
		t.Fatalf("a work-directory failure should name the work directory, got %q", msg)
	}
	if strings.Contains(msg, "LibreOffice") {
		t.Fatalf("a work-directory failure must not blame LibreOffice, got %q", msg)
	}
}
