// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"syscall"
	"testing"
)

// answer is a RoundTripper of the tests: the modules' socket as they play it.
type answer func(*http.Request) (*http.Response, error)

func (a answer) RoundTrip(r *http.Request) (*http.Response, error) { return a(r) }

// fakeProber opens what open names among network, resolver, d-bus and the two steps of the shared
// memory; the modules' socket answers 401 when modules is true, and fails as a closed connection
// otherwise.
func fakeProber(t *testing.T, modules bool, open ...string) prober {
	is := map[string]bool{}
	for _, o := range open {
		is[o] = true
	}
	conn := func() net.Conn {
		c, s := net.Pipe()
		t.Cleanup(func() { s.Close() })
		return c
	}
	return prober{
		dial: func(_ context.Context, network, address string) (net.Conn, error) {
			switch {
			case network == "tcp" && address == "192.0.2.7:443" && is["network"]:
				return conn(), nil
			case network == "tcp":
				return nil, &net.OpError{Op: "dial", Net: network, Err: syscall.EAFNOSUPPORT}
			case network == "unix" && address == dbusSocket && is["d-bus"]:
				return conn(), nil
			}
			return nil, &net.OpError{Op: "dial", Net: network, Err: syscall.ENOENT}
		},
		lookup: func(_ context.Context, host string) ([]string, error) {
			if host == "example.org" && is["resolver"] {
				return []string{"192.0.2.8"}, nil
			}
			return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
		},
		shm: func(write bool) error {
			if is[map[bool]string{true: shmWrite, false: shmRead}[write]] {
				return nil
			}
			return &os.PathError{Op: "open", Path: shmDir, Err: syscall.EACCES}
		},
		modules: &http.Client{Transport: answer(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Authorization") != "" {
				t.Errorf("the probe presents %q", r.Header.Get("Authorization"))
			}
			if !modules {
				return nil, io.ErrUnexpectedEOF
			}
			return &http.Response{StatusCode: http.StatusUnauthorized, Body: http.NoBody, Request: r}, nil
		})},
	}
}

// The probe's two steps of the shared memory, as it writes them.
const (
	shmWrite = "shared memory, write"
	shmRead  = "shared memory, read"
)

// The probe's verdicts: in the unit, five closed and the socket answering; outside it, the
// witness, all six open. Each other case fails the step that differs, and that one alone.
func TestProbe(t *testing.T) {
	all := []string{"network", "resolver", "d-bus", shmWrite, shmRead}
	noDBus, noShm := []string{"network", "resolver", shmWrite, shmRead}, []string{"network", "resolver", "d-bus"}
	for name, c := range map[string]struct {
		sandbox bool
		modules bool
		open    []string
		failed  []string
	}{
		"the unit":                  {true, true, nil, nil},
		"the unit, network open":    {true, true, []string{"network"}, []string{"network"}},
		"the unit, resolver open":   {true, true, []string{"resolver"}, []string{"resolver"}},
		"the unit, d-bus open":      {true, true, []string{"d-bus"}, []string{"d-bus"}},
		"the unit, shm writable":    {true, true, []string{shmWrite}, []string{shmWrite}},
		"the unit, shm readable":    {true, true, []string{shmRead}, []string{shmRead}},
		"the unit, socket silent":   {true, false, nil, []string{"modules' socket"}},
		"the witness":               {false, true, all, nil},
		"the witness, d-bus closed": {false, true, noDBus, []string{"d-bus"}},
		"the witness, shm closed":   {false, true, noShm, []string{shmWrite, shmRead}},
		"the witness, all closed":   {false, true, nil, all},
		"the witness, socket shut":  {false, false, all, []string{"modules' socket"}},
	} {
		var out strings.Builder
		p := fakeProber(t, c.modules, c.open...)
		got := p.probe(context.Background(), "192.0.2.7:443", "example.org", c.sandbox, &out)
		if got != len(c.failed) {
			t.Errorf("%s: %d failed, want %d:\n%s", name, got, len(c.failed), out.String())
		}
		lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
		if len(lines) != 6 {
			t.Errorf("%s: %d lines, want 6:\n%s", name, len(lines), out.String())
		}
		for _, step := range c.failed {
			if !strings.Contains(out.String(), step+": FAILED") {
				t.Errorf("%s: %s not failed:\n%s", name, step, out.String())
			}
		}
		if strings.Contains(out.String(), "192.0.2.") {
			t.Errorf("%s: an address in the report:\n%s", name, out.String())
		}
	}
	var out strings.Builder
	fakeProber(t, true).probe(context.Background(), "192.0.2.7:443", "example.org", true, &out)
	for _, want := range []string{"network: ok, closed (" + syscall.EAFNOSUPPORT.Error() + ")",
		"resolver: ok, closed (name not found)", "d-bus: ok, closed (" + syscall.ENOENT.Error() + ")",
		shmWrite + ": ok, closed (" + syscall.EACCES.Error() + ")",
		shmRead + ": ok, closed (" + syscall.EACCES.Error() + ")", "modules' socket: ok, open (401)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the unit: %q missing:\n%s", want, out.String())
		}
	}
}

// try: an errno in the system's words, a deadline said as such, anything else without its text.
func TestTry(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"errno":    {&net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, syscall.ECONNREFUSED.Error()},
		"deadline": {context.DeadlineExceeded, "no answer in 5s"},
		"dns":      {&net.DNSError{Err: "server misbehaving", Name: "x"}, "resolution failed"},
		"other":    {errors.New("192.0.2.9 secret"), "failed"},
	} {
		open, note := try(context.Background(), func(context.Context) (string, error) { return "", c.err })
		if open || note != c.want {
			t.Errorf("%s: %v %q, want closed %q", name, open, note, c.want)
		}
	}
}

// The probe's arguments: a target, an expectation among two, never with -text.
func TestRunProbeUsage(t *testing.T) {
	for name, args := range map[string][]string{
		"expect alone":     {"-expect", "host"},
		"no name":          {"-probe", "192.0.2.7:443"},
		"no port":          {"-probe", "192.0.2.7,example.org"},
		"an empty name":    {"-probe", "192.0.2.7:443,"},
		"another expect":   {"-probe", "192.0.2.7:443,example.org", "-expect", "inside"},
		"with a search":    {"-probe", "192.0.2.7:443,example.org", "-text", "x"},
		"and an argument":  {"-probe", "192.0.2.7:443,example.org", "de-trop"},
		"an empty address": {"-probe", ":443,example.org"},
	} {
		var out strings.Builder
		if got := run(args, strings.NewReader(""), &out); got != exitUsage {
			t.Errorf("%s: exit %d, want %d:\n%s", name, got, exitUsage, out.String())
		}
	}
	for _, s := range []string{"192.0.2.7:443,example.org", "[2001:db8::1]:443,example.org", "forge.example:80,a.b"} {
		if _, _, ok := parseTarget(s); !ok {
			t.Errorf("parseTarget(%q) refused", s)
		}
	}
}
