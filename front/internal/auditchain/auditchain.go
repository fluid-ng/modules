// SPDX-License-Identifier: AGPL-3.0-or-later

// Package auditchain is the hash chain of the console's audit log (docs/admin/conception.md, § 5) and
// of the ACME agent's journal (docs/admin/certificats.md, § 3.2): one JSON object per line, each
// carrying in "prec" the SHA-256 of the exact bytes of the line before it, so that a line removed,
// changed or inserted breaks the chain. It is the only implementation of that chain: the format, the
// lock, the pick-up after a cut write or a rotation, and the verification. It uses the standard
// library only.
package auditchain

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
)

const (
	// Resume is the action of the line written after a cut one: the chain goes on from the last
	// whole line. Verify lets that pair pass, and says it.
	Resume = "journal.resume"
	// ResumeDetail is the detail of that line.
	ResumeDetail = "the previous line is incomplete: an interrupted write; the chain resumes from the last " +
		"whole line"
	// Join is the action of the first line of a file opened after a rotation: it carries the hash of
	// the last line of the rotated file.
	Join = "journal.join"

	// tail is what is read back from the end of a log for its last line: a line is far shorter.
	tail = 1 << 20
	// maxScan is the longest line Verify reads.
	maxScan = 4 << 20
)

// ErrBusy: another writer holds the log. Two writers would each chain their lines to their own last
// one, and the chain would fork.
var ErrBusy = errors.New("journal held by another writer")

// Hash is what the line after line carries in "prec": the SHA-256 of its bytes, without the line
// break, in hexadecimal.
func Hash(line []byte) string {
	sum := sha256.Sum256(line)
	return hex.EncodeToString(sum[:])
}

// Open opens the log at path for appending, creating it with perm, under an exclusive lock taken
// without waiting. ErrBusy, unwrapped, when another writer holds it.
func Open(path string, perm fs.FileMode) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, perm)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, err
	}
	return f, nil
}

// Pick picks the chain up on the log at path, which f holds by Open: the hash the next line carries.
// When the last line was cut (disk full, crash), it is ended by a line break, resumed is true, and the
// next line written must be a Resume line.
func Pick(f io.Writer, path string) (prev string, resumed bool, err error) {
	prev, partial, err := Last(path)
	if err != nil || !partial {
		return prev, false, err
	}
	if _, err := f.Write([]byte("\n")); err != nil {
		return "", false, err
	}
	return prev, true, nil
}

// Last returns the hash of the last whole line of the log at path, and whether a cut line follows
// it. When the log is empty or absent, as after a rotation made while its writer was stopped, the
// chain goes on from the newest rotated file (logrotate's dateext names, path-YYYYMMDD-seconds and
// the older path-YYYYMMDD, sort in time order).
func Last(path string) (hash string, partial bool, err error) {
	h, partial, err := fileLast(path)
	if err != nil || h != "" {
		return h, partial, err
	}
	rotated, err := filepath.Glob(path + "-[0-9]*")
	if err != nil || len(rotated) == 0 {
		return "", partial, err
	}
	slices.Sort(rotated)
	h, _, err = fileLast(rotated[len(rotated)-1])
	return h, partial, err
}

// fileLast returns the hash of the last whole line of a file, or "" when it is empty or absent, and
// whether a cut line follows it.
func fileLast(path string) (string, bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", false, err
	}
	off := max(0, st.Size()-tail)
	b := make([]byte, st.Size()-off)
	if _, err := f.ReadAt(b, off); err != nil && err != io.EOF {
		return "", false, err
	}
	partial := false
	if len(b) > 0 && b[len(b)-1] != '\n' {
		// A cut line: what follows the last line break is not a line.
		partial = true
		i := bytes.LastIndexByte(b, '\n')
		if i < 0 {
			if off > 0 {
				return "", false, fmt.Errorf("%s: last line longer than %d bytes", path, tail)
			}
			return "", true, nil
		}
		b = b[:i]
	}
	b = bytes.TrimRight(b, "\n")
	if len(b) == 0 {
		return "", partial, nil
	}
	if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
		b = b[i+1:]
	} else if off > 0 {
		return "", false, fmt.Errorf("%s: last line longer than %d bytes", path, tail)
	}
	return Hash(b), partial, nil
}

// The names these two actions had before they went English. The logs already written hold them, and
// must go on verifying: Verify reads both names, and nothing writes the former ones.
const (
	FormerResume = "journal.reprise"
	FormerJoin   = "journal.raccord"
)

// Verify reads files in order and returns the position of the first line that does not follow the
// one before it. The first line of the first file is taken as it is: its own predecessor may be in a
// file already deleted by the retention. notes says what it met and let pass: a line cut by an
// interrupted write, followed by the Resume line that resumes the chain at the last whole line.
func Verify(paths []string) (lines int, notes []string, err error) {
	prev, first := "", true
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			return lines, notes, err
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), maxScan)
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
					cut = n // a cut line, if a Resume line follows it
					continue
				}
				f.Close()
				return lines, notes, fmt.Errorf("%s, line %d: unreadable", p, cut)
			}
			if cut != 0 {
				if e.Action != Resume && e.Action != FormerResume {
					f.Close()
					return lines, notes, fmt.Errorf("%s, line %d: unreadable", p, cut)
				}
				notes = append(notes, fmt.Sprintf("%s, line %d: incomplete (interrupted write), the chain resumes at line %d", p, cut, n))
				cut = 0
			}
			if !first && e.Prev != prev {
				f.Close()
				return lines, notes, fmt.Errorf("%s, line %d: the chain is broken", p, n)
			}
			first = false
			prev = Hash(line)
			lines++
		}
		err = sc.Err()
		f.Close()
		if err != nil {
			return lines, notes, err
		}
		if cut != 0 {
			return lines, notes, fmt.Errorf("%s, line %d: unreadable", p, cut)
		}
	}
	return lines, notes, nil
}

// Line builds a line from the hash it must carry in "prec".
type Line func(prev string) ([]byte, error)

// Writer is the single writer of a log: it holds its lock, and each line it writes carries the hash
// of the one before it. It checks every line before writing it, so that what it writes verifies.
type Writer struct {
	mu     sync.Mutex
	path   string
	perm   fs.FileMode
	f      *os.File
	prev   string
	broken error // a write failed: nothing more is written until a new Writer
}

// OpenWriter opens (or creates) the log at path and picks the chain up from its last line. After a
// cut line, it writes the line resume builds, which must be a Resume line.
func OpenWriter(path string, perm fs.FileMode, resume Line) (*Writer, error) {
	f, err := Open(path, perm)
	if errors.Is(err, ErrBusy) {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err != nil {
		return nil, err
	}
	prev, resumed, err := Pick(f, path)
	if err != nil {
		f.Close()
		return nil, err
	}
	w := &Writer{path: path, perm: perm, f: f, prev: prev}
	if resumed {
		if _, _, err := w.write(resume, Resume); err != nil {
			f.Close()
			return nil, err
		}
	}
	return w, nil
}

// Append writes the line build makes, and returns it with its hash.
func (w *Writer) Append(build Line) (line []byte, hash string, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.write(build, "")
}

// Reopen follows a rotation: the old file was renamed, a new one takes its name. It is opened and
// locked before the old one is let go, and its first line, which join builds, must be a Join line.
// When it cannot be opened, nothing more is written.
func (w *Writer) Reopen(join Line) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	old := w.f
	w.f = nil
	f, err := Open(w.path, w.perm)
	if old != nil {
		old.Close()
	}
	if errors.Is(err, ErrBusy) {
		return fmt.Errorf("%s: %w", w.path, err)
	}
	if err != nil {
		return err
	}
	w.f = f
	_, _, err = w.write(join, Join)
	return err
}

// Close closes the file.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}

func (w *Writer) write(build Line, action string) ([]byte, string, error) {
	if w.broken != nil {
		return nil, "", w.broken
	}
	if w.f == nil {
		return nil, "", errors.New("journal closed")
	}
	line, err := build(w.prev)
	if err != nil {
		return nil, "", err
	}
	if err := check(line, w.prev, action); err != nil {
		return nil, "", err
	}
	if _, err := w.f.Write(append(line[:len(line):len(line)], '\n')); err != nil {
		// Part of the line may be in the file: the next one would stick to it. Nothing more is
		// written; the next Writer ends the fragment and resumes the chain.
		w.broken = fmt.Errorf("journal: interrupted write, nothing more is written before the restart: %w", err)
		return nil, "", w.broken
	}
	w.prev = Hash(line)
	return line, w.prev, nil
}

// check refuses a line that would not verify, or that the next pick-up could not read back: one JSON
// object on one line, shorter than tail, carrying prev in "prec", and action when one is required.
func check(line []byte, prev, action string) error {
	if len(line) < 2 || line[0] != '{' || line[len(line)-1] != '}' || bytes.IndexByte(line, '\n') >= 0 {
		return errors.New("journal: a line must be a single JSON object, on one line")
	}
	if len(line) >= tail {
		return fmt.Errorf("journal: line of %d bytes, at most %d", len(line), tail-1)
	}
	var e struct {
		Prev   *string `json:"prec"`
		Action string  `json:"action"`
	}
	if err := json.Unmarshal(line, &e); err != nil {
		return fmt.Errorf("journal: unreadable line: %w", err)
	}
	if e.Prev == nil || *e.Prev != prev {
		return errors.New("journal: the line does not carry the hash of the previous one")
	}
	if action != "" && e.Action != action {
		return fmt.Errorf("journal: the line must be %s, not %q", action, e.Action)
	}
	return nil
}
