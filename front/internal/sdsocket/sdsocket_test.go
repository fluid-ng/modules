// SPDX-License-Identifier: AGPL-3.0-or-later

package sdsocket

import (
	"net"
	"os"
	"strconv"
	"syscall"
	"testing"
)

func env(vars map[string]string) func(string) string { return func(k string) string { return vars[k] } }

// The socket systemd holds is the one served, and what reaches it reaches the service.
func TestListener(t *testing.T) {
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	f, err := held.(*net.TCPListener).File()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// What systemd would have put at descriptor 3, owned by nobody else: Listener closes it.
	fd, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	pid := os.Getpid()
	t.Setenv("LISTEN_PID", strconv.Itoa(pid))
	t.Setenv("LISTEN_FDS", "1")
	l, err := Listener(env(map[string]string{"LISTEN_PID": strconv.Itoa(pid), "LISTEN_FDS": "1"}), pid, uintptr(fd))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if l.Addr().String() != held.Addr().String() {
		t.Errorf("socket %s, attendu %s", l.Addr(), held.Addr())
	}
	for _, k := range []string{"LISTEN_PID", "LISTEN_FDS"} {
		if v, ok := os.LookupEnv(k); ok {
			t.Errorf("%s=%s reste pour les processus fils", k, v)
		}
	}
	accepted := make(chan error, 1)
	go func() {
		c, err := l.Accept()
		if err == nil {
			c.Close()
		}
		accepted <- err
	}()
	c, err := net.Dial("tcp", held.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if err := <-accepted; err != nil {
		t.Error(err)
	}
}

// Each case has a real socket at hand: only the protocol refuses it.
func TestListenerRefusesWhatIsNotForIt(t *testing.T) {
	pid := os.Getpid()
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	f, err := held.(*net.TCPListener).File()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for name, vars := range map[string]map[string]string{
		"rien":          {},
		"pour un autre": {"LISTEN_PID": strconv.Itoa(pid + 1), "LISTEN_FDS": "1"},
		"deux sockets":  {"LISTEN_PID": strconv.Itoa(pid), "LISTEN_FDS": "2"},
		"sans nombre":   {"LISTEN_PID": strconv.Itoa(pid)},
		"pas un nombre": {"LISTEN_PID": strconv.Itoa(pid), "LISTEN_FDS": "x"},
		"pas un socket": {"LISTEN_PID": strconv.Itoa(pid), "LISTEN_FDS": "1"},
	} {
		dup, err := syscall.Dup(int(f.Fd()))
		if err != nil {
			t.Fatal(err)
		}
		if name == "pas un socket" {
			syscall.Close(dup)
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer w.Close()
			dup, _ = syscall.Dup(int(r.Fd()))
			r.Close()
		}
		l, err := Listener(env(vars), pid, uintptr(dup))
		if err == nil {
			l.Close()
			t.Errorf("%s : accepté", name)
		}
		if name != "pas un socket" {
			syscall.Close(dup) // refused before taking it
		}
	}
	if l, err := Listen("127.0.0.1:0"); err != nil {
		t.Errorf("TCP : %v", err)
	} else {
		l.Close()
	}
}

// fileOf gives a listening socket's file, the listener left open for the test to dial.
func fileOf(t *testing.T) (net.Listener, *os.File) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	f, err := l.(*net.TCPListener).File()
	if err != nil {
		t.Fatal(err)
	}
	return l, f
}

// Two sockets: the one named for health, and the main one, whatever their order; one alone is the
// main one; two for the same use, or the named one alone, are refused.
func TestNamed(t *testing.T) {
	for _, order := range [][]string{{"fluid-ng-front", "sante"}, {"sante", "fluid-ng-front"}} {
		a, fa := fileOf(t)
		b, fb := fileOf(t)
		main, named, err := fromFiles([]*os.File{fa, fb}, order, "sante")
		if err != nil {
			t.Fatal(err)
		}
		wantMain, wantNamed := a, b
		if order[0] == "sante" {
			wantMain, wantNamed = b, a
		}
		if main.Addr().String() != wantMain.Addr().String() || named.Addr().String() != wantNamed.Addr().String() {
			t.Errorf("%v : principal %s, santé %s", order, main.Addr(), named.Addr())
		}
		main.Close()
		named.Close()
	}
	_, f := fileOf(t)
	if main, named, err := fromFiles([]*os.File{f}, []string{""}, "sante"); err != nil || main == nil || named != nil {
		t.Errorf("un seul : %v %v %v", main, named, err)
	}
	for name, names := range map[string][]string{"deux principaux": {"a", "b"}, "deux santé": {"sante", "sante"}} {
		_, fa := fileOf(t)
		_, fb := fileOf(t)
		if main, named, err := fromFiles([]*os.File{fa, fb}, names, "sante"); err == nil || main != nil || named != nil {
			t.Errorf("%s : %v %v %v", name, main, named, err)
		}
	}
	_, f = fileOf(t)
	if main, named, err := fromFiles([]*os.File{f}, []string{"sante"}, "sante"); err == nil || main != nil || named != nil {
		t.Errorf("santé seule : %v %v %v", main, named, err)
	}
	for _, env := range []map[string]string{{"LISTEN_PID": "1", "LISTEN_FDS": "1"}, {"LISTEN_PID": strconv.Itoa(os.Getpid()), "LISTEN_FDS": "3"},
		{"LISTEN_PID": strconv.Itoa(os.Getpid()), "LISTEN_FDS": "0"}, {"LISTEN_PID": strconv.Itoa(os.Getpid())}} {
		if _, _, err := Named(func(k string) string { return env[k] }, os.Getpid(), 3, "sante"); err == nil {
			t.Errorf("%v accepté", env)
		}
	}
}

// The main socket and any of the named ones, whatever their order; a name twice, two main ones, or named ones alone are refused.
func TestSockets(t *testing.T) {
	names := []string{"front", "admin"}
	a, fa := fileOf(t)
	b, fb := fileOf(t)
	c, fc := fileOf(t)
	main, named, err := fromFilesSet([]*os.File{fa, fb, fc}, []string{"admin", "x", "front"}, names)
	if err != nil || main.Addr().String() != b.Addr().String() || len(named) != 2 ||
		named["admin"].Addr().String() != a.Addr().String() || named["front"].Addr().String() != c.Addr().String() {
		t.Fatalf("three: %v %v %v", main, named, err)
	}
	main.Close()
	for _, l := range named {
		l.Close()
	}
	_, f := fileOf(t)
	if main, named, err := fromFilesSet([]*os.File{f}, []string{""}, names); err != nil || main == nil || len(named) != 0 {
		t.Errorf("one alone: %v %v %v", main, named, err)
	}
	for name, passed := range map[string][]string{"a name twice": {"admin", "admin", "x"}, "two main ones": {"x", "y", "admin"}} {
		_, f1 := fileOf(t)
		_, f2 := fileOf(t)
		_, f3 := fileOf(t)
		if main, named, err := fromFilesSet([]*os.File{f1, f2, f3}, passed, names); err == nil || main != nil || named != nil {
			t.Errorf("%s: %v %v %v", name, main, named, err)
		}
	}
	_, f = fileOf(t)
	if main, named, err := fromFilesSet([]*os.File{f}, []string{"admin"}, names); err == nil || main != nil || named != nil {
		t.Errorf("named alone: %v %v %v", main, named, err)
	}
	pid := strconv.Itoa(os.Getpid())
	for _, env := range []map[string]string{{"LISTEN_PID": "1", "LISTEN_FDS": "1"}, {"LISTEN_PID": pid, "LISTEN_FDS": "4"},
		{"LISTEN_PID": pid, "LISTEN_FDS": "0"}, {"LISTEN_PID": pid}} {
		if _, _, err := Sockets(func(k string) string { return env[k] }, os.Getpid(), 3, names...); err == nil {
			t.Errorf("%v accepted", env)
		}
	}
}
