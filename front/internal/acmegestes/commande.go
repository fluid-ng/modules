// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	// zimbraBin holds the tools of Zimbra. A unit's PATH does not have it: every tool is named by
	// its absolute path (docs/admin/certificats.md, § 3.3).
	zimbraBin = "/opt/zimbra/bin"
	// maxOutput bounds what an answer keeps of a command's output, and maxStatus of a status.
	maxOutput = 4 << 10
	maxStatus = 512
	// captureMax bounds what is read of an output before it is cleaned; the rest is drained.
	captureMax = 64 << 10
	// outputWait: once a command has exited, how long its output is still waited for. A daemon
	// it relaunched may keep the pipe open (§ 3.3, la sortie des commandes).
	outputWait = 5 * time.Second
)

// Step is one command a gesture ran.
type Step struct {
	// Command: the tool and its arguments, without the directory.
	Command string `json:"command" former:"commande"`
	// Code: its exit code; -1 when it did not run to its end (not started, killed at the bound).
	Code int `json:"code"`
	// Output: its output and its errors, cleaned (cleanOutput).
	Output string `json:"output,omitempty" former:"sortie"`
}

// ok: the command ran and exited 0. A code 0 does not prove the daemon runs: a restart is
// checked by the daemon's status (relance.go).
func (s Step) ok() bool { return s.Code == 0 }

func (g *Gestures) bin() string {
	if g.Bin != "" {
		return g.Bin
	}
	return zimbraBin
}

func (g *Gestures) wait() time.Duration {
	if g.outputWait != 0 {
		return g.outputWait
	}
	return outputWait
}

// run runs one tool of Zimbra, by its absolute path, with arguments and never a shell. Its input
// is /dev/null; its output and its errors go to one pipe, read up to captureMax, then cleaned and
// kept up to keep bytes. The environment is the unit's. At the bound of ctx the tool is killed:
// in the set of the gestures, with its process group; in the relance, alone, since the daemons it
// relaunched may share its group.
func (g *Gestures) run(ctx context.Context, keep int, tool string, args ...string) Step {
	return g.runAt(ctx, keep, filepath.Join(g.bin(), tool), args...)
}

// runAt is run for a command given by its absolute path, outside /opt/zimbra/bin: only sudo, for
// Postfix's reload (relance.go).
func (g *Gestures) runAt(ctx context.Context, keep int, path string, args ...string) Step {
	s, _, _ := g.runCaptureAt(ctx, keep, path, args...)
	return s
}

// runCapture is run, and also gives what was read of the output, before it is cleaned, and
// whether more was written than captureMax.
func (g *Gestures) runCapture(ctx context.Context, keep int, tool string, args ...string) (Step, []byte, bool) {
	return g.runCaptureAt(ctx, keep, filepath.Join(g.bin(), tool), args...)
}

func (g *Gestures) runCaptureAt(ctx context.Context, keep int, path string, args ...string) (Step, []byte, bool) {
	step := Step{Command: strings.Join(append([]string{filepath.Base(path)}, args...), " "), Code: -1}
	cmd := exec.CommandContext(ctx, path, args...)
	out := &capture{}
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.WaitDelay = g.wait()
	if g.Set == SetGestures {
		// The gestures relaunch no daemon: at the bound, the tool goes with all it started, so
		// that nothing of a deploycrt killed runs beside the one that goes back.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	}
	err := cmd.Run()
	held := errors.Is(err, exec.ErrWaitDelay)
	if cmd.ProcessState != nil {
		step.Code = cmd.ProcessState.ExitCode()
	}
	text := out.buf.Bytes()
	switch {
	case ctx.Err() != nil && step.Code != 0:
		text = note(text, "stopped: the gesture's time limit is exceeded")
	case err != nil && cmd.ProcessState == nil:
		text = note(text, "not started: "+err.Error())
	case held:
		text = note(text, "output kept open by a process left running")
	}
	step.Output = cleanOutput(text, keep)
	return step, out.buf.Bytes(), out.over
}

// note adds a line of the gestures' own, in brackets, after an output.
func note(text []byte, msg string) []byte {
	text = bytes.TrimRight(text, "\n")
	if len(text) > 0 {
		text = append(text, '\n')
	}
	return append(text, "["+msg+"]"...)
}

// capture keeps the first captureMax bytes written to it and drains the rest, so that the tool
// never blocks on a full pipe.
type capture struct {
	buf bytes.Buffer
	// over: more was written than captureMax.
	over bool
}

func (c *capture) Write(p []byte) (int, error) {
	n := len(p)
	if room := captureMax - c.buf.Len(); n > room {
		c.over = true
		p = p[:max(room, 0)]
	}
	c.buf.Write(p)
	return n, nil
}

// cleanOutput keeps of an output what an administrator may read: no line that names a private
// key, no PEM block (from its BEGIN line to its END line; a block that does not end takes the rest
// of the output with it), nothing but valid UTF-8, and no control character but the newline and
// the tab. Each removal leaves one mark. The result is max bytes at most, cut at a character.
func cleanOutput(b []byte, max int) string {
	var out strings.Builder
	inPEM := false
	removed := false
	for _, line := range strings.Split(string(b), "\n") {
		switch {
		case inPEM:
			if strings.Contains(line, "-----END ") {
				inPEM = false
			}
			continue
		case strings.Contains(line, "-----BEGIN "):
			inPEM = !strings.Contains(line, "-----END ")
			mark(&out, &removed)
			continue
		case strings.Contains(line, "PRIVATE KEY"):
			mark(&out, &removed)
			continue
		}
		removed = false
		out.WriteString(printable(line))
		out.WriteByte('\n')
	}
	s := strings.TrimRight(out.String(), "\n")
	if len(s) <= max {
		return s
	}
	const cut = "\n[truncated]"
	n := max - len(cut)
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + cut
}

// mark writes one mark for a run of removed lines.
func mark(out *strings.Builder, removed *bool) {
	if !*removed {
		out.WriteString("[removed]\n")
	}
	*removed = true
}

// printable replaces invalid UTF-8 and the control characters but the tab by '?'.
func printable(line string) string {
	var b strings.Builder
	for _, r := range line {
		switch {
		case r == utf8.RuneError, r < 0x20 && r != '\t', r == 0x7f, r >= 0x80 && r < 0xa0:
			b.WriteByte('?')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
