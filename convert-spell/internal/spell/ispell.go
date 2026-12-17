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
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Misspelling is a word the engine does not know, with its suggestions in the engine's order.
type Misspelling struct {
	Word        string
	Suggestions []string
}

// Engine is an ispell-compatible program, run in pipe mode (-a).
type Engine struct {
	Kind string // "aspell" or "hunspell"
	Path string // absolute path of the program
	// Env is the whole environment of the program. Nil means a minimal one, with a HOME that
	// does not exist, so that no personal dictionary is read or written.
	Env []string
}

var dictName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@-]{0,63}$`)

// args builds the command line for one dictionary. The name has been checked against the list of
// dictionaries before: it cannot start with a dash, so it cannot be read as an option.
func (e Engine) args(dict string) []string {
	if e.Kind == "hunspell" {
		return []string{"-a", "-i", "utf-8", "-d", dict}
	}
	return []string{"-a", "--encoding=utf-8", "--lang=" + dict, "--sug-mode=normal"}
}

func (e Engine) env() []string {
	if e.Env != nil {
		return e.Env
	}
	return []string{"HOME=/nonexistent", "LANG=C.UTF-8", "PATH=/usr/bin:/bin"}
}

// Checker checks words against a fixed list of dictionaries, with a few long-lived engine
// processes per dictionary. It is safe for concurrent use.
type Checker struct {
	engine  Engine
	dicts   map[string]bool
	perDict int
	log     *slog.Logger

	mu    sync.Mutex
	pools map[string]*pool
}

// NewChecker returns a Checker for the given dictionaries. perDict is the number of processes
// kept per dictionary; requests beyond that wait for a free process.
func NewChecker(e Engine, dicts []string, perDict int, log *slog.Logger) (*Checker, error) {
	if !strings.HasPrefix(e.Path, "/") {
		return nil, fmt.Errorf("spell: the engine path must be absolute: %q", e.Path)
	}
	if perDict < 1 {
		perDict = 1
	}
	c := &Checker{engine: e, dicts: make(map[string]bool), perDict: perDict, log: log,
		pools: make(map[string]*pool)}
	for _, d := range dicts {
		if !dictName.MatchString(d) {
			return nil, fmt.Errorf("spell: invalid dictionary name %q", d)
		}
		c.dicts[d] = true
	}
	if len(c.dicts) == 0 {
		return nil, errors.New("spell: no dictionary")
	}
	return c, nil
}

// Resolve maps the dictionary named in a request to one of ours: the name itself; or else its
// language part (fr_FR gives fr, en_EN, the default of aspell.php, gives en); or else another
// dictionary of the same language, the one named like fr_FR first, then the first in order
// (hunspell has en_US but no en).
func (c *Checker) Resolve(name string) (string, bool) {
	if c.dicts[name] {
		return name, true
	}
	lang := name
	if i := strings.IndexAny(name, "_-."); i > 0 {
		lang = name[:i]
	}
	if lang == "" || !dictName.MatchString(lang) {
		return "", false
	}
	if c.dicts[lang] {
		return lang, true
	}
	if same := lang + "_" + strings.ToUpper(lang); c.dicts[same] {
		return same, true
	}
	var found []string
	for d := range c.dicts {
		if strings.HasPrefix(d, lang+"_") || strings.HasPrefix(d, lang+"-") {
			found = append(found, d)
		}
	}
	if len(found) == 0 {
		return "", false
	}
	slices.Sort(found)
	return found[0], true
}

// Dictionaries lists the dictionaries the checker accepts.
func (c *Checker) Dictionaries() []string {
	var out []string
	for d := range c.dicts {
		out = append(out, d)
	}
	return out
}

// Check returns the misspelled words among words, which must come from Words (no blank, no
// newline). A word may give several misspellings if the engine splits it (l'été with an engine
// that knows elision), or none.
func (c *Checker) Check(ctx context.Context, dict string, words []string) ([]Misspelling, error) {
	if !c.dicts[dict] {
		return nil, fmt.Errorf("spell: unknown dictionary %q", dict)
	}
	if len(words) == 0 {
		return nil, nil
	}
	p := c.pool(dict)
	for retried := false; ; retried = true {
		pr, reused, err := p.acquire(ctx, c.engine, dict)
		if err != nil {
			return nil, err
		}
		out, err := pr.check(ctx, words)
		p.release(pr, err == nil)
		if err == nil {
			return out, nil
		}
		if c.log != nil {
			// The engine was killed at its release: its stderr is read once it has ended. Without
			// a log, nothing waits for it.
			c.log.Warn("engine failed", "dictionary", dict, "words", len(words), "reused", reused, "err", err,
				"stderr", pr.settled())
		}
		// A process kept idle may have died in the meantime (killed, out of memory, engine
		// update): one more try, on fresh processes only. A request that kills a fresh engine
		// fails as it is.
		if !reused || retried || ctx.Err() != nil {
			return nil, err
		}
		p.close()
	}
}

// Close stops every engine process.
func (c *Checker) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, p := range c.pools {
		p.close()
	}
}

func (c *Checker) pool(dict string) *pool {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.pools[dict]
	if p == nil {
		p = &pool{slots: make(chan struct{}, c.perDict)}
		c.pools[dict] = p
	}
	return p
}

// pool holds the idle processes of one dictionary; slots bounds how many exist at once.
type pool struct {
	slots chan struct{}
	mu    sync.Mutex
	idle  []*proc
}

// acquire gives an idle process, or starts one; reused says which.
func (p *pool) acquire(ctx context.Context, e Engine, dict string) (pr *proc, reused bool, err error) {
	select {
	case p.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
	p.mu.Lock()
	if n := len(p.idle); n > 0 {
		pr := p.idle[n-1]
		p.idle = p.idle[:n-1]
		p.mu.Unlock()
		return pr, true, nil
	}
	p.mu.Unlock()
	pr, err = start(ctx, e, dict)
	if err != nil {
		<-p.slots
		return nil, false, err
	}
	return pr, false, nil
}

func (p *pool) release(pr *proc, healthy bool) {
	if healthy {
		p.mu.Lock()
		p.idle = append(p.idle, pr)
		p.mu.Unlock()
	} else {
		pr.kill()
	}
	<-p.slots
}

// close stops the idle processes; those in use go on, and stop at their release if they fail.
func (p *pool) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, pr := range p.idle {
		pr.kill()
	}
	p.idle = nil
}

// proc is one engine process in pipe mode.
type proc struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Scanner
	stderr *tailBuffer
	ended  sync.Once     // a timeout, the release and a failed start may all stop it: one Wait only
	done   chan struct{} // closed once Wait has returned: the copy of stderr is then whole
}

const maxLine = 64 << 10

// waitBound bounds how long an engine ended or killed is waited for, so that its stderr is read
// whole; past it, the engine is killed. A variable for the tests.
var waitBound = 2 * time.Second

func start(ctx context.Context, e Engine, dict string) (*proc, error) {
	cmd := exec.Command(e.Path, e.args(dict)...)
	cmd.Env = e.env()
	cmd.Dir = "/"
	stderr := &tailBuffer{max: 4 << 10}
	cmd.Stderr = stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("spell: start %s: %w", e.Kind, err)
	}
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 4096), maxLine)
	pr := &proc{cmd: cmd, in: in, out: sc, stderr: stderr, done: make(chan struct{})}

	// The first line is the version banner: "@(#) International Ispell Version 3.1.20 (but
	// really Aspell 0.60.8)". Without it the engine did not start (unknown dictionary…).
	ok := make(chan error, 1)
	go func() {
		if !sc.Scan() {
			ok <- fmt.Errorf("spell: %s gave no banner: %v", e.Kind, sc.Err())
			return
		}
		if !strings.HasPrefix(sc.Text(), "@(#)") {
			ok <- fmt.Errorf("spell: unexpected banner from %s", e.Kind)
			return
		}
		ok <- nil
	}()
	wait, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	select {
	case err := <-ok:
		if err != nil {
			return nil, fmt.Errorf("%w (stderr: %s)", err, pr.failed())
		}
	case <-wait.Done():
		pr.kill()
		return nil, fmt.Errorf("spell: %s did not start in time", e.Kind)
	}
	return pr, nil
}

// check sends one word per line, each protected by ^ so that the engine never reads it as a
// command, and reads one block per line, ended by an empty line. Writing runs beside reading: the
// engine answers while it reads, and its output could otherwise fill the pipe.
func (pr *proc) check(ctx context.Context, words []string) ([]Misspelling, error) {
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		select {
		case <-ctx.Done():
			pr.kill()
		case <-finished:
		}
	}()

	writeErr := make(chan error, 1)
	go func() {
		w := bufio.NewWriter(pr.in)
		for _, word := range words {
			if strings.ContainsAny(word, "\r\n") {
				writeErr <- errors.New("spell: word with a line break")
				return
			}
			w.WriteString("^")
			w.WriteString(word)
			w.WriteString("\n")
		}
		writeErr <- w.Flush()
	}()

	var out []Misspelling
	for range words {
		for {
			if !pr.out.Scan() {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, fmt.Errorf("spell: engine stopped: %v", pr.out.Err())
			}
			line := pr.out.Text()
			if line == "" {
				break
			}
			m, bad, err := parseLine(line)
			if err != nil {
				return nil, err
			}
			if bad {
				out = append(out, m)
			}
		}
	}
	if err := <-writeErr; err != nil {
		return nil, err
	}
	return out, nil
}

// parseLine reads one answer of the ispell pipe protocol:
//
//   - correct
//   - ROOT, -               correct (hunspell: through affixes, or as a compound)
//     & WORD COUNT OFFSET: S1, S2, …   misspelled, with suggestions
//     ? WORD 0 OFFSET: G1, G2, …       misspelled, with guesses (ispell)
//     # WORD OFFSET           misspelled, nothing to suggest
func parseLine(line string) (m Misspelling, bad bool, err error) {
	switch line[0] {
	case '*', '+', '-':
		return m, false, nil
	case '&', '?':
		head, list, ok := strings.Cut(line, ": ")
		f := strings.Fields(head)
		if !ok || len(f) < 2 {
			return m, false, fmt.Errorf("spell: unreadable answer %.40q", line)
		}
		m.Word = f[1]
		for s := range strings.SplitSeq(list, ", ") {
			if s = strings.TrimSpace(s); s != "" {
				m.Suggestions = append(m.Suggestions, s)
			}
		}
		return m, true, nil
	case '#':
		f := strings.Fields(line)
		if len(f) < 2 {
			return m, false, fmt.Errorf("spell: unreadable answer %.40q", line)
		}
		m.Word = f[1]
		return m, true, nil
	}
	return m, false, fmt.Errorf("spell: unexpected answer %.40q", line)
}

func (pr *proc) kill() {
	if pr.cmd.Process != nil {
		_ = pr.cmd.Process.Kill()
	}
	pr.end()
}

// end closes the engine's input and starts the one Wait of the process, which closes done once
// it has returned. os/exec copies stderr in a goroutine that Wait waits for: before done, stderr
// may still lack what the engine wrote.
func (pr *proc) end() {
	pr.ended.Do(func() {
		_ = pr.in.Close()
		go func() {
			_ = pr.cmd.Wait()
			close(pr.done)
		}()
	})
}

// failed ends an engine that did not start and gives its stderr: its input closed, it ends by
// itself.
func (pr *proc) failed() string {
	pr.end()
	return pr.settled()
}

// settled gives the stderr of an engine already ended or killed, once Wait has returned: what the
// engine, or a child keeping its stderr, wrote is then all there. One still there after waitBound
// is killed, and its stderr given as it is.
func (pr *proc) settled() string {
	t := time.NewTimer(waitBound)
	defer t.Stop()
	select {
	case <-pr.done:
	case <-t.C:
		pr.kill()
	}
	return strings.TrimSpace(pr.stderr.String())
}

// tailBuffer keeps the end of what a process writes on stderr, for the log.
type tailBuffer struct {
	mu  sync.Mutex
	max int
	b   bytes.Buffer
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b.Write(p)
	if over := t.b.Len() - t.max; over > 0 {
		t.b.Next(over)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.b.String()
}
