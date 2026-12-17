// SPDX-License-Identifier: AGPL-3.0-or-later

package i18n

import (
	"errors"
	"fmt"
	"strings"
)

// An error the program says has two readers: the logs, in English, and the person it is shown to, in
// their language. Errorf and New keep the format and the arguments: Error() is the English text, what
// a log or an audit line writes, and In gives the same error in a language, when it is shown. The
// format is a key, as for T: a literal, which the translations have under the same English text.
//
// An error type of another package can say itself in a language too, with a method In(*Lang) string:
// In asks it. A refusal that carries a kind for errors.Is, without writing it, is one.

// Error is an error whose text is a key of the translations.
type Error struct {
	format string
	args   []any
	plain  bool  // New: the text is not a format
	err    error // the English error, as fmt.Errorf or errors.New makes it: its Unwrap is the %w arguments'
}

// Errorf is fmt.Errorf with a key as its format. %w wraps, as there: errors.Is and errors.As go
// through it.
func Errorf(format string, a ...any) error {
	return &Error{format: format, args: a, err: fmt.Errorf(English.T(format), a...)}
}

// New is errors.New with a key as its text, for a sentinel error.
func New(text string) error {
	return &Error{format: text, plain: true, err: errors.New(English.T(text))}
}

// Error is the English text.
func (e *Error) Error() string { return e.err.Error() }

// Unwrap is the errors the format wraps with %w.
func (e *Error) Unwrap() []error {
	switch u := e.err.(type) {
	case interface{ Unwrap() error }:
		if w := u.Unwrap(); w != nil {
			return []error{w}
		}
	case interface{ Unwrap() []error }:
		return u.Unwrap()
	}
	return nil
}

// sayer is an error that says itself in a language: an Error, or another package's.
type sayer interface {
	error
	In(l *Lang) string
}

// In is err as it is shown in l: what its own In says, for an Error or a sayer of another package.
// Any other error is its Error(), as it is: one that wraps an Error is not looked into. nil is "".
func In(l *Lang, err error) string {
	if err == nil {
		return ""
	}
	if s, ok := err.(sayer); ok {
		return s.In(l)
	}
	return err.Error()
}

// In is the error in l: its format goes through l.T, its %w read as %v, and its arguments that say
// themselves (Errors among them) are given in l too.
func (e *Error) In(l *Lang) string {
	if e.plain {
		return l.T(e.format)
	}
	args := make([]any, len(e.args))
	for i, a := range e.args {
		if s, ok := a.(sayer); ok && !isNilError(a) {
			args[i] = s.In(l)
		} else {
			args[i] = a
		}
	}
	return fmt.Sprintf(wrapAsValue(l.T(e.format)), args...)
}

// isNilError says whether a is a nil *Error: fmt writes it as it can, In does not ask it.
func isNilError(a any) bool {
	e, ok := a.(*Error)
	return ok && e == nil
}

// wrapAsValue reads the %w verbs of a format as %v, which fmt.Sprintf knows: flags, width, precision
// and argument indexes are kept, and "%%" is left alone.
func wrapAsValue(format string) string {
	if !strings.Contains(format, "%") {
		return format
	}
	var b strings.Builder
	for i := 0; i < len(format); i++ {
		c := format[i]
		b.WriteByte(c)
		if c != '%' {
			continue
		}
		// Copy what is between the % and its verb, then the verb.
		for i++; i < len(format); i++ {
			c = format[i]
			if c == 'w' {
				c = 'v'
			}
			b.WriteByte(c)
			if c == '%' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
				break
			}
		}
	}
	return b.String()
}
