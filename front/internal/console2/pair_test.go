// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build linux

package console2

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// listen serves the contract's version on a socket of a directory the test makes.
func listen(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "c2")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "s.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("API-Version", "1.0")
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":"token","message":"x"}`))
	})}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return path
}

func TestTheClientsSpeakToTheServerOfTheUidTheyExpect(t *testing.T) {
	path := listen(t)
	me := os.Getuid()
	if err := NewAdmin(path, me).Probe(context.Background()); err != nil {
		t.Errorf("a server of the right uid: %v", err)
	}
	// Another uid at the other end: nothing is sent, and the error says why.
	err := NewAdmin(path, me+1).Probe(context.Background())
	if !errors.Is(err, ErrUnreachable) || !strings.Contains(err.Error(), "answers as uid") {
		t.Errorf("a server of another uid = %v", err)
	}
	_, _, err = NewCore(path, me+1).Login(context.Background(), "203.0.113.9", "a", "b")
	if !errors.Is(err, ErrUnreachable) {
		t.Errorf("the core's socket, another uid = %v", err)
	}
	// uid < 0: not checked (a test, or a system that cannot).
	if err := NewAdmin(path, -1).Probe(context.Background()); err != nil {
		t.Errorf("unchecked: %v", err)
	}
}

func TestTheDirectoryOfASocketIsTheServersAlone(t *testing.T) {
	path := listen(t)
	dir := filepath.Dir(path)
	me := os.Getuid()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := CheckSocketDir(path, me); err != nil {
		t.Errorf("its own, 0700: %v", err)
	}
	if err := CheckSocketDir(path, me+1); err == nil {
		t.Errorf("a directory of another owner passes")
	}
	for _, mode := range []os.FileMode{0o770, 0o707, 0o777} {
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		if err := CheckSocketDir(path, me); err == nil {
			t.Errorf("a directory writable by others (%v) passes", mode)
		}
	}
}
