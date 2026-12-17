// SPDX-License-Identifier: AGPL-3.0-or-later

// Package sdsocket takes the listening socket systemd holds for a service (sd_listen_fds). The
// endpoint then stays systemd's while the service stops, restarts or crashes: no other local
// account can take it in between, and receive what was meant for the service.
package sdsocket

import (
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
)

// firstFD is the first descriptor systemd passes (SD_LISTEN_FDS_START).
const firstFD = 3

// ListenWith is Listen, with the socket named name that systemd may pass besides: nil when it
// does not, and always nil for a TCP address.
func ListenWith(spec, name string) (net.Listener, net.Listener, error) {
	if spec == "systemd" {
		return Named(os.Getenv, os.Getpid(), firstFD, name)
	}
	l, err := net.Listen("tcp", spec)
	return l, nil, err
}

// Listen opens spec: "systemd" for the socket systemd passes, or else a TCP address.
func Listen(spec string) (net.Listener, error) {
	if spec == "systemd" {
		return Listener(os.Getenv, os.Getpid(), firstFD)
	}
	return net.Listen("tcp", spec)
}

// Listener reads the sd_listen_fds protocol: one socket, meant for this very process.
func Listener(getenv func(string) string, pid int, fd uintptr) (net.Listener, error) {
	if getenv("LISTEN_PID") != strconv.Itoa(pid) {
		return nil, errors.New("systemd: no socket passed to this process (LISTEN_PID)")
	}
	if n := getenv("LISTEN_FDS"); n != "1" {
		return nil, fmt.Errorf("systemd: one socket expected, LISTEN_FDS=%q", n)
	}
	// What a child would inherit is not meant for it: the engines this service runs among them.
	for _, k := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
		os.Unsetenv(k)
	}
	f := os.NewFile(fd, "systemd")
	defer f.Close() // FileListener keeps its own copy
	l, err := net.FileListener(f)
	if err != nil {
		return nil, fmt.Errorf("systemd: %w", err)
	}
	return l, nil
}

// Named reads the sd_listen_fds protocol for a service that may hold a second socket, told apart
// by its FileDescriptorName (LISTEN_FDNAMES): the one called name, or nil when systemd passes only
// the main one. Exactly one other socket is the main one.
func Named(getenv func(string) string, pid int, fd uintptr, name string) (main, named net.Listener, err error) {
	if getenv("LISTEN_PID") != strconv.Itoa(pid) {
		return nil, nil, errors.New("systemd: no socket passed to this process (LISTEN_PID)")
	}
	n, err := strconv.Atoi(getenv("LISTEN_FDS"))
	if err != nil || n < 1 || n > 2 {
		return nil, nil, fmt.Errorf("systemd: one or two sockets expected, LISTEN_FDS=%q", getenv("LISTEN_FDS"))
	}
	names := strings.Split(getenv("LISTEN_FDNAMES"), ":")
	for _, k := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
		os.Unsetenv(k)
	}
	files := make([]*os.File, n)
	for i := range files {
		files[i] = os.NewFile(fd+uintptr(i), "systemd")
	}
	return fromFiles(files, names, name)
}

// fromFiles takes the sockets, named in order; it closes the files, FileListener keeping its own
// copies, and every listener when it refuses.
func fromFiles(files []*os.File, names []string, name string) (main, named net.Listener, err error) {
	defer func() {
		for _, f := range files {
			f.Close()
		}
		if err != nil {
			for _, l := range []net.Listener{main, named} {
				if l != nil {
					l.Close()
				}
			}
			main, named = nil, nil
		}
	}()
	for i, f := range files {
		l, e := net.FileListener(f)
		if e != nil {
			return main, named, fmt.Errorf("systemd: %w", e)
		}
		switch isNamed := i < len(names) && names[i] == name; {
		case isNamed && named == nil:
			named = l
		case !isNamed && main == nil:
			main = l
		default:
			l.Close()
			return main, named, fmt.Errorf("systemd: two sockets for the same use (LISTEN_FDNAMES=%q)", strings.Join(names, ":"))
		}
	}
	if main == nil {
		return main, named, errors.New("systemd: no main socket, only \"" + name + "\"")
	}
	return main, named, nil
}

// ListenSockets is Listen with the sockets named in names that systemd may pass besides the main one: each is in the map when
// systemd passes it, and the map is empty for a TCP address.
func ListenSockets(spec string, names ...string) (net.Listener, map[string]net.Listener, error) {
	if spec == "systemd" {
		return Sockets(os.Getenv, os.Getpid(), firstFD, names...)
	}
	l, err := net.Listen("tcp", spec)
	return l, nil, err
}

// Sockets reads the sd_listen_fds protocol for a service that holds its main socket and, besides, any of the sockets called
// names (LISTEN_FDNAMES): the main one is the only one not named in names. A name systemd passes that is not in names, or
// twice, refuses, and every listener is closed.
func Sockets(getenv func(string) string, pid int, fd uintptr, names ...string) (main net.Listener, named map[string]net.Listener, err error) {
	if getenv("LISTEN_PID") != strconv.Itoa(pid) {
		return nil, nil, errors.New("systemd: no socket passed to this process (LISTEN_PID)")
	}
	n, err := strconv.Atoi(getenv("LISTEN_FDS"))
	if err != nil || n < 1 || n > 1+len(names) {
		return nil, nil, fmt.Errorf("systemd: one to %d sockets expected, LISTEN_FDS=%q", 1+len(names), getenv("LISTEN_FDS"))
	}
	passed := strings.Split(getenv("LISTEN_FDNAMES"), ":")
	for _, k := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
		os.Unsetenv(k)
	}
	files := make([]*os.File, n)
	for i := range files {
		files[i] = os.NewFile(fd+uintptr(i), "systemd")
	}
	return fromFilesSet(files, passed, names)
}

// fromFilesSet takes the sockets, named in order by passed; it closes the files, FileListener keeping its own copies, and every
// listener when it refuses.
func fromFilesSet(files []*os.File, passed, names []string) (main net.Listener, named map[string]net.Listener, err error) {
	named = map[string]net.Listener{}
	closeAll := func() {
		if main != nil {
			main.Close()
		}
		for _, l := range named {
			l.Close()
		}
		main, named = nil, nil
	}
	for i, f := range files {
		l, e := net.FileListener(f)
		f.Close() // FileListener keeps its own copy
		if e != nil {
			closeAll()
			return nil, nil, fmt.Errorf("systemd: %w", e)
		}
		name := ""
		if i < len(passed) && slices.Contains(names, passed[i]) {
			name = passed[i]
		}
		switch {
		case name != "" && named[name] == nil:
			named[name] = l
		case name == "" && main == nil:
			main = l
		default:
			l.Close()
			closeAll()
			for _, g := range files[i+1:] {
				g.Close()
			}
			return nil, nil, fmt.Errorf("systemd: two sockets for the same use (LISTEN_FDNAMES=%q)", strings.Join(passed, ":"))
		}
	}
	if main == nil {
		closeAll()
		return nil, nil, errors.New("systemd: no main socket, only named ones")
	}
	return main, named, nil
}
