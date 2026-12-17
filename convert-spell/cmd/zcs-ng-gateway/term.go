// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"errors"
	"io"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// errNoTerminal: the command does not run on a terminal. grant refuses then, before it reaches
// Zimbra: it shows the token on the terminal only, never on a stream a script could keep.
var errNoTerminal = i18n.New("no terminal: run the command in an interactive session (ssh -t)")

// errLineTooLong: what was typed is longer than any password or code.
var errLineTooLong = i18n.New("input too long")

// terminal is where grant asks for the mailbox's password and code, and shows the token.
type terminal interface {
	// Secret asks for one line, without echo.
	Secret(prompt string) ([]byte, error)
	// Show writes to the terminal, and nowhere else.
	Show(text string) error
}

// interruptible is a terminal that, when a signal ends the command during a question, runs first
// what the command gave it: what the command leaves behind is said before it ends.
type interruptible interface{ OnInterrupt(fn func()) }

// errInterrupted: a signal ended the command during a question.
var errInterrupted = i18n.New("interrupted")

// maxLine bounds what Secret reads.
const maxLine = 1024

// readLine reads up to the end of the line, one byte at a time: nothing of the secret is left in a
// buffer it does not clear, and the line never grows into a copy. The end of the input before the
// end of the line is an error: an interrupted entry is not a password.
func readLine(r io.Reader) ([]byte, error) {
	line := make([]byte, 0, maxLine)
	var b [1]byte
	defer clear(b[:])
	for {
		n, err := r.Read(b[:])
		if n == 1 {
			if b[0] == '\n' || b[0] == '\r' {
				return line, nil
			}
			if len(line) == maxLine {
				clear(line)
				return nil, errLineTooLong
			}
			line = append(line, b[0])
			continue
		}
		if err != nil {
			clear(line)
			if errors.Is(err, io.EOF) {
				return nil, i18n.New("input interrupted")
			}
			return nil, err
		}
	}
}
