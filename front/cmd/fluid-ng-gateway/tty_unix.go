// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build linux || darwin

package main

import (
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"unsafe"
)

// tty is the controlling terminal, opened by its name: the standard streams may go to files or to
// a script, the terminal does not.
type tty struct {
	f           *os.File
	mu          sync.Mutex
	interrupted func()
}

func (t *tty) OnInterrupt(fn func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.interrupted = fn
}

func openTerminal() (terminal, error) {
	f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, errNoTerminal
	}
	if _, err := getState(f.Fd()); err != nil {
		f.Close()
		return nil, errNoTerminal
	}
	return &tty{f: f}, nil
}

// Secret turns the echo off for one line, as x/term's ReadPassword does, and puts the terminal
// back as it was, even when a signal ends the command meanwhile.
func (t *tty) Secret(prompt string) ([]byte, error) {
	if _, err := io.WriteString(t.f, prompt); err != nil {
		return nil, err
	}
	fd := t.f.Fd()
	old, err := getState(fd)
	if err != nil {
		return nil, errNoTerminal
	}
	quiet := *old
	quiet.Lflag &^= syscall.ECHO
	quiet.Lflag |= syscall.ICANON | syscall.ISIG
	quiet.Iflag |= syscall.ICRNL
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	done := make(chan struct{})
	go func() {
		select {
		case <-signals:
			// No session of the mailbox is open while a secret is asked: leaving is enough, once
			// the command has said what it leaves behind.
			setState(fd, old)
			io.WriteString(t.f, "\n")
			t.mu.Lock()
			fn := t.interrupted
			t.mu.Unlock()
			if fn != nil {
				fn()
			}
			os.Exit(exitRefused)
		case <-done:
		}
	}()
	defer func() {
		close(done)
		signal.Stop(signals)
		setState(fd, old)
		io.WriteString(t.f, "\n")
	}()
	if err := setState(fd, &quiet); err != nil {
		return nil, errNoTerminal
	}
	return readLine(t.f)
}

func (t *tty) Show(text string) error {
	_, err := io.WriteString(t.f, text)
	return err
}

func getState(fd uintptr) (*syscall.Termios, error) {
	var state syscall.Termios
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, ioctlGetState, uintptr(unsafe.Pointer(&state))); e != 0 {
		return nil, e
	}
	return &state, nil
}

func setState(fd uintptr, state *syscall.Termios) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, ioctlSetState, uintptr(unsafe.Pointer(state))); e != 0 {
		return e
	}
	return nil
}
