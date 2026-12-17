// Package convert turns attachments into plain text (for indexing) and into PDF (for preview),
// without OnlyOffice. It shells out to LibreOffice (headless) for office and ODF documents and to
// pdftotext (poppler) for PDF text, one document per child process, under a strict budget of size,
// time and concurrency.
//
// The documents come from anyone who can send mail, so a hostile or huge file is the main attack
// surface. This package bounds the blast radius three ways: a maximum input size, a per-document
// deadline that kills the whole child process group, and a fixed number of workers with a bounded
// admission queue so a flood cannot pile up unbounded. The system unit adds the rest (private
// network, private tmp, a memory cap, a read-only system tree).
package convert

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"
)

// Kind is the document family, decided from the leading bytes first and the name second.
type Kind int

const (
	Unknown Kind = iota
	PDF          // %PDF
	Office       // legacy OLE compound: doc, xls, ppt
	OOXML        // zip-based MS: docx, xlsx, pptx
	ODF          // zip-based OpenDocument: odt, ods, odp and templates ott, ots, otp
	RTF          // Rich Text Format: {\rtf
)

// extKind maps a lower-case extension to its family. The extension is also what LibreOffice uses to
// pick an import filter, so we write the scratch input file with the (validated) extension.
var extKind = map[string]Kind{
	"pdf": PDF,
	"doc": Office, "xls": Office, "ppt": Office,
	"docx": OOXML, "docm": OOXML, "xlsx": OOXML, "xlsm": OOXML, "pptx": OOXML, "pptm": OOXML,
	"odt": ODF, "ods": ODF, "odp": ODF, "odg": ODF,
	"ott": ODF, "ots": ODF, "otp": ODF, // OpenDocument templates: same zip container as .odt/.ods/.odp
	"rtf": RTF,
}

var (
	magicPDF = []byte("%PDF")
	magicOLE = []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}
	magicZIP = []byte("PK\x03\x04")
	magicZ2  = []byte("PK\x05\x06") // an empty archive, still a zip container
	magicRTF = []byte(`{\rtf`)
)

// ErrUnsupported is returned when the name/bytes are not a document family we handle, or when the
// name's extension disagrees with the bytes (a disguised file). We never guess past this.
var ErrUnsupported = errors.New("convert: unsupported or mismatched document type")

// ErrBusy is returned when every worker is taken and the admission queue is full. The caller should
// retry later rather than block delivery or indexing.
var ErrBusy = errors.New("convert: busy")

// ErrRejected marks an input the reader refuses on its own bounds or on a malformed container: too many
// zip entries, an entry over the size/ratio/total caps, XML too deep, too many elements or too much text,
// or an unreadable archive or XML token. Like ErrUnsupported these are CLIENT faults, not a failure of the
// service, and their text can carry an attacker-chosen zip entry name; so they are kept out of the health
// report and answered with a 4xx, never counted as an engine failure (502).
var ErrRejected = errors.New("convert: rejected input")

// errSoffice tags a failure of the LibreOffice run itself — not pdftotext, not presentationText, not the
// reader's bounds, not the size or deadline caps. do() kicks a confirming self-test ONLY on this, so a
// broken PDF whose pdftotext fails, an oversized input, or a presentation-text timeout never spends a
// LibreOffice start-up proving an engine that was never in question. It is internal to this package.
var errSoffice = errors.New("convert: libreoffice")

// errWorkDir tags a self-test that could not even use its throwaway work directory (MkdirTemp/WriteFile
// failed), as opposed to LibreOffice itself failing. It gives the health report a precise message.
var errWorkDir = errors.New("work directory unusable")

// sniff decides the family from the bytes and the name, and returns the extension to give the
// scratch file. It refuses a file whose extension and magic disagree.
func sniff(name string, data []byte) (Kind, string, error) {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	kind, ok := extKind[ext]
	if !ok {
		return Unknown, "", ErrUnsupported
	}
	isZip := bytes.HasPrefix(data, magicZIP) || bytes.HasPrefix(data, magicZ2)
	var good bool
	switch kind {
	case PDF:
		good = bytes.HasPrefix(data, magicPDF)
	case Office:
		good = bytes.HasPrefix(data, magicOLE)
	case OOXML, ODF:
		good = isZip
	case RTF:
		good = bytes.HasPrefix(data, magicRTF)
	}
	if !good {
		return Unknown, "", ErrUnsupported
	}
	return kind, ext, nil
}

// Tools are the external programs. Absolute paths in production; the service checks them at start.
type Tools struct {
	Soffice   string // LibreOffice launcher (soffice)
	PDFToText string // poppler's pdftotext
}

// Options bound the work. Zero values are replaced by the defaults below.
type Options struct {
	MaxInput int64         // largest accepted input, in bytes
	Timeout  time.Duration // deadline for one document
	Workers  int           // documents converted at once
	Queue    int           // requests allowed to wait beyond Workers
	WorkDir  string        // parent of the throwaway per-document directories
}

func (o *Options) withDefaults() {
	if o.MaxInput <= 0 {
		o.MaxInput = 50 << 20
	}
	if o.Timeout <= 0 {
		o.Timeout = 45 * time.Second
	}
	if o.Workers <= 0 {
		o.Workers = 2
	}
	if o.Queue < 0 {
		o.Queue = 0
	}
	if o.WorkDir == "" {
		o.WorkDir = os.TempDir()
	}
}

// Converter runs conversions under the budget. It is safe for concurrent use.
type Converter struct {
	tools    Tools
	opt      Options
	sem      chan struct{} // one token per worker
	inflight atomic.Int64  // admitted (running + waiting) requests

	lastMu   sync.Mutex // the most recent conversion failure, for the health report
	lastText string
	lastWhen time.Time

	healthMu        sync.Mutex  // the current LibreOffice health, for the health report
	healthText      string      // non-empty: LibreOffice currently cannot convert (service is degraded)
	healthWhen      time.Time   // when health was last evaluated (a real conversion or a self-test)
	lastGoodWhen    time.Time   // when a real conversion last succeeded (not a self-test)
	selfTestRunning atomic.Bool // one background self-test at a time
}

// Waiting is how many admitted requests are queued beyond the workers, for the health report.
func (c *Converter) Waiting() int {
	if n := int(c.inflight.Load()) - c.opt.Workers; n > 0 {
		return n
	}
	return 0
}

// LastError returns the most recent conversion failure and when it happened (zero time if none).
func (c *Converter) LastError() (string, time.Time) {
	c.lastMu.Lock()
	defer c.lastMu.Unlock()
	return c.lastText, c.lastWhen
}

func (c *Converter) noteError(err error) {
	text := err.Error()
	if len(text) > 200 {
		text = text[:200]
	}
	c.lastMu.Lock()
	c.lastText, c.lastWhen = text, time.Now()
	c.lastMu.Unlock()
}

// New builds a Converter. It does not touch the tools yet; CheckTools does.
func New(tools Tools, opt Options) *Converter {
	opt.withDefaults()
	return &Converter{tools: tools, opt: opt, sem: make(chan struct{}, opt.Workers)}
}

// MaxInput is the largest input the converter accepts, for the HTTP layer to enforce early.
func (c *Converter) MaxInput() int64 { return c.opt.MaxInput }

// CheckTools makes sure the external programs exist and are runnable. Called once at start.
func (c *Converter) CheckTools() error {
	for _, p := range []string{c.tools.Soffice, c.tools.PDFToText} {
		if p == "" {
			return errors.New("convert: a tool path is empty")
		}
		if _, err := exec.LookPath(p); err != nil {
			return fmt.Errorf("convert: tool %q not runnable: %w", p, err)
		}
	}
	return nil
}

// selfTestRTF is a tiny valid RTF, converted to PDF on demand, to prove LibreOffice can actually run. A
// broken shared uno_packages cache (e.g. /var/spool/libreoffice created 0700 by a root soffice under a
// strict umask) makes every conversion die at start-up with a DeploymentException; the self-test surfaces
// that to the console (derniere_erreur) instead of letting /pdf fail silently.
var selfTestRTF = []byte(`{\rtf1\ansi fluid-ng-convert self-test\par}`)

// healthIdleWindow bounds the self-test when all is well: on an idle server one runs at most this often;
// on a busy server real conversions keep the health fresh and none runs. When degraded, one runs each tick.
const healthIdleWindow = 15 * time.Minute

// tryAdmit takes a worker slot without waiting: it returns ok=false at once when every worker is busy, so
// the self-test never queues, never exceeds the cap, and never competes with real conversions for memory.
func (c *Converter) tryAdmit() (release func(), ok bool) {
	select {
	case c.sem <- struct{}{}:
		c.inflight.Add(1)
		return func() { <-c.sem; c.inflight.Add(-1) }, true
	default:
		return nil, false
	}
}

// SelfTest converts the built-in document to PDF through the same LibreOffice path (and the same per-run
// sandbox) a preview uses, to prove the engine runs. It goes through admission: if no worker is free it
// skips (ErrBusy), health unchanged. Otherwise it records the result for the health report on EVERY exit,
// success or failure (a workdir it cannot use is itself a degraded state), and does not touch the sticky
// last-conversion-error.
func (c *Converter) SelfTest(ctx context.Context) (rerr error) {
	release, ok := c.tryAdmit()
	if !ok {
		return ErrBusy
	}
	defer release()
	defer func() { c.recordHealth(rerr) }()
	dir, err := os.MkdirTemp(c.opt.WorkDir, "fluid-ng-convert-selftest-")
	if err != nil {
		rerr = fmt.Errorf("%w: %w", errWorkDir, err)
		return rerr
	}
	defer os.RemoveAll(dir)
	in := filepath.Join(dir, "autotest.rtf")
	if err := os.WriteFile(in, selfTestRTF, 0o600); err != nil {
		rerr = fmt.Errorf("%w: %w", errWorkDir, err)
		return rerr
	}
	tctx, cancel := context.WithTimeout(ctx, c.opt.Timeout)
	defer cancel()
	_, rerr = c.soffice(tctx, dir, in)
	return rerr
}

// degradedMsg turns a self-test error into the health text. The shared-cache hint is added only when the
// soffice stderr points that way (DeploymentException / uno_packages); any other failure says plainly that
// LibreOffice did not convert. Cut to 300 bytes on a UTF-8 boundary so the JSON carries no U+FFFD.
func degradedMsg(err error) string {
	e := err.Error()
	var msg string
	switch {
	case errors.Is(err, errWorkDir):
		msg = e // already reads "work directory unusable: <cause>" (the ": " of fmt's %w: %w)
	case strings.Contains(e, "DeploymentException") || strings.Contains(e, "uno_packages"):
		msg = "LibreOffice does not convert (shared cache /var/spool/libreoffice unreadable by the service's account?): " + e
	default:
		msg = "LibreOffice does not convert: " + e
	}
	return truncUTF8(msg, 300)
}

// truncUTF8 cuts s to at most n bytes, back to a rune boundary so no character is split.
func truncUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// recordHealth dates the health and sets it degraded (err != nil) or healthy, from a self-test. It does
// not set lastGoodWhen: only a real conversion does (so the idle self-test still runs when truly idle).
func (c *Converter) recordHealth(err error) {
	now := time.Now()
	c.healthMu.Lock()
	c.healthWhen = now
	if err != nil {
		c.healthText = degradedMsg(err)
	} else {
		c.healthText = ""
	}
	c.healthMu.Unlock()
}

// recordGood marks a real conversion success: it clears any degraded state and dates both the health and
// the last-good time, so a used server never needs a self-test.
func (c *Converter) recordGood() {
	now := time.Now()
	c.healthMu.Lock()
	c.healthText, c.healthWhen, c.lastGoodWhen = "", now, now
	c.healthMu.Unlock()
}

// Health returns the current LibreOffice problem (empty text = healthy) and when health was last evaluated.
func (c *Converter) Health() (string, time.Time) {
	c.healthMu.Lock()
	defer c.healthMu.Unlock()
	return c.healthText, c.healthWhen
}

// ReportError is the one error the health report shows: a failing self-test (degraded, the actionable
// state) in front of the sticky last-conversion failure.
func (c *Converter) ReportError() (string, time.Time) {
	c.healthMu.Lock()
	text, when := c.healthText, c.healthWhen
	c.healthMu.Unlock()
	if text != "" {
		return text, when
	}
	return c.LastError()
}

// kickSelfTest starts one background self-test, single-flight (never two at once). It returns at once, so
// no caller — start-up, a real conversion failure, or the health tick — ever blocks on soffice.
func (c *Converter) kickSelfTest() {
	if !c.selfTestRunning.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer c.selfTestRunning.Store(false)
		_ = c.SelfTest(context.Background())
	}()
}

// RefreshHealthAsync is the health tick (called from /etat). When the service is healthy and was confirmed
// recently — by a real conversion or a self-test within healthIdleWindow — it does nothing. Otherwise (idle
// too long, or degraded) it kicks a background self-test. Never blocks.
func (c *Converter) RefreshHealthAsync() {
	c.healthMu.Lock()
	degraded := c.healthText != ""
	last := c.healthWhen
	if c.lastGoodWhen.After(last) {
		last = c.lastGoodWhen
	}
	c.healthMu.Unlock()
	if !degraded && time.Since(last) < healthIdleWindow {
		return
	}
	c.kickSelfTest()
}

// admit takes an admission slot or returns ErrBusy at once. The returned release must be called.
func (c *Converter) admit(ctx context.Context) (release func(), err error) {
	if n := c.inflight.Add(1); n > int64(c.opt.Workers+c.opt.Queue) {
		c.inflight.Add(-1)
		return nil, ErrBusy
	}
	select {
	case c.sem <- struct{}{}:
		return func() { <-c.sem; c.inflight.Add(-1) }, nil
	case <-ctx.Done():
		c.inflight.Add(-1)
		return nil, ctx.Err()
	}
}

// Text extracts the plain text of a document, for the search index.
func (c *Converter) Text(ctx context.Context, name string, data []byte) ([]byte, error) {
	return c.do(ctx, name, data, false)
}

// PDF renders a document to PDF, for preview. A PDF input is returned unchanged.
func (c *Converter) PDF(ctx context.Context, name string, data []byte) ([]byte, error) {
	return c.do(ctx, name, data, true)
}

func (c *Converter) do(ctx context.Context, name string, data []byte, wantPDF bool) (out []byte, err error) {
	// Record a real conversion failure (a tool error or a timeout) for the health report; an
	// unsupported input, a busy refusal, an input the reader rejects on its bounds, or a client that
	// went away is not a failure of the service.
	defer func() {
		if err != nil && !errors.Is(err, ErrUnsupported) && !errors.Is(err, ErrBusy) &&
			!errors.Is(err, ErrRejected) && !errors.Is(err, context.Canceled) {
			c.noteError(err)
			// Confirm the engine only when LibreOffice itself failed. A bad PDF (pdftotext), an oversized
			// input or a presentation-text timeout tells us nothing about LibreOffice health, so firing a
			// self-test there would spend a start-up for nothing — costly during a bulk reindex of damaged
			// or encrypted PDFs, where each would otherwise trigger one.
			if errors.Is(err, errSoffice) {
				c.kickSelfTest()
			}
		}
	}()
	if int64(len(data)) > c.opt.MaxInput {
		return nil, fmt.Errorf("convert: input of %d bytes over the %d limit", len(data), c.opt.MaxInput)
	}
	kind, ext, err := sniff(name, data)
	if err != nil {
		return nil, err
	}
	release, err := c.admit(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	ctx, cancel := context.WithTimeout(ctx, c.opt.Timeout)
	defer cancel()

	// Presentations: their text comes from the document XML, read in memory under strict bounds, not
	// from the PDF. Impress lays presentation text out glyph by glyph, which pdftotext then returns one
	// character per line, useless for the index. The preview (wantPDF) still goes through LibreOffice
	// to PDF below, where presentations render correctly.
	if !wantPDF && isPresentationExt(ext) {
		return presentationText(ctx, data, ext)
	}

	dir, err := os.MkdirTemp(c.opt.WorkDir, "fluid-ng-convert-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	in := filepath.Join(dir, "doc."+ext)
	if err := os.WriteFile(in, data, 0o600); err != nil {
		return nil, err
	}

	// A PDF is already a PDF for preview; its text comes straight from pdftotext.
	if kind == PDF {
		if wantPDF {
			return data, nil
		}
		return c.pdftotext(ctx, in)
	}
	// Office, OOXML, ODF and RTF go through LibreOffice to PDF; text then comes from that PDF, so one
	// engine covers both outputs and every family.
	pdf, err := c.soffice(ctx, dir, in)
	if err != nil {
		return nil, err
	}
	c.recordGood() // a real soffice conversion worked: LibreOffice is healthy, feed the health report
	if wantPDF {
		return os.ReadFile(pdf)
	}
	return c.pdftotext(ctx, pdf)
}

// soffice converts the input to a sibling PDF and returns its path. Each run gets its own throwaway
// LibreOffice profile (concurrent runs must not share one) and a minimal, network-free environment.
func (c *Converter) soffice(ctx context.Context, dir, in string) (string, error) {
	profile := filepath.Join(dir, "profile")
	args := []string{
		"--headless", "--nologo", "--nofirststartwizard", "--norestore",
		"-env:UserInstallation=file://" + profile,
		"--convert-to", "pdf", "--outdir", dir, in,
	}
	env := []string{"HOME=" + dir, "PATH=/usr/bin:/bin", "LC_ALL=C.UTF-8", "TMPDIR=" + dir}
	if _, err := run(ctx, c.tools.Soffice, args, env, dir); err != nil {
		return "", fmt.Errorf("%w: %w", errSoffice, err)
	}
	out := strings.TrimSuffix(in, filepath.Ext(in)) + ".pdf"
	if _, err := os.Stat(out); err != nil {
		return "", fmt.Errorf("%w: produced no pdf", errSoffice)
	}
	return out, nil
}

// pdftotext returns the UTF-8 text of a PDF file.
func (c *Converter) pdftotext(ctx context.Context, pdf string) ([]byte, error) {
	out, err := run(ctx, c.tools.PDFToText, []string{"-q", "-enc", "UTF-8", pdf, "-"}, []string{"PATH=/usr/bin:/bin"}, filepath.Dir(pdf))
	if err != nil {
		return nil, fmt.Errorf("convert: pdftotext: %w", err)
	}
	return out, nil
}

// run executes a child in its own process group, in dir, with exactly env, and returns its stdout.
// On the context deadline the whole group is killed, so LibreOffice's own children die with it.
func run(ctx context.Context, name string, args, env []string, dir string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	cmd.WaitDelay = 3 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("timed out: %w", ctx.Err())
		}
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return nil, fmt.Errorf("%w: %s", err, msg)
	}
	return stdout.Bytes(), nil
}
