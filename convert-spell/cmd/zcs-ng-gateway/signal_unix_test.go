// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build unix

package main

import (
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
)

// TestMain keeps the test process alive when a test signals it: a command that stops listening to
// SIGINT, SIGTERM or SIGHUP then fails that test, instead of ending the whole run. It also gives the
// administration commands a journald, as a server has one: a socket that takes every entry. A test
// that reads the entries listens on its own (journald). Run with childEnv, the test binary is the
// gateway itself, as a test starts it in a process of its own (systemd's sockets). Run under the name
// zmprov, it is the zmprov of the configuration, which asks a fake mailboxd (fakeZmprov). What the
// environment it was started from would change is cleared (inherited).
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "zmprov" {
		os.Exit(fakeZmprov(os.Args[1:]))
	}
	if os.Getenv(childEnv) == "1" {
		os.Exit(run(french, os.Args[1:], os.Stdout, os.Stderr, nil))
	}
	// The tests run the same whatever the environment they were started from: by sudo, which sets
	// SUDO_USER, that the commands write to the audit log; in a unit of systemd, whose INVOCATION_ID
	// or JOURNAL_STREAM send the audit lines to journald instead of the process log, and whose
	// LISTEN_* hand the server its sockets. A test that wants one of them sets it itself.
	for _, k := range inherited {
		os.Unsetenv(k)
	}
	signal.Notify(make(chan os.Signal, 1), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	dir, err := os.MkdirTemp("", "jd") // a short path: socket names are bounded
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	sink, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: filepath.Join(dir, "s"), Net: "unixgram"})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	go func() {
		buf := make([]byte, 1<<16)
		for {
			if _, err := sink.Read(buf); err != nil {
				return
			}
		}
	}()
	journalSocket = filepath.Join(dir, "s")
	code := m.Run()
	sink.Close()
	os.RemoveAll(dir)
	os.Exit(code)
}

// inherited are the variables of sudo and systemd the commands read: each changes what they do.
var inherited = []string{"SUDO_USER", "INVOCATION_ID", "JOURNAL_STREAM", "LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"}

// signalSelf sends sig to the test process from inside a call of the fake mailboxd, then holds that
// call long enough for the command to cancel it.
func signalSelf(sig syscall.Signal) {
	syscall.Kill(syscall.Getpid(), sig)
	time.Sleep(300 * time.Millisecond)
}

// Interrupted, grant takes back what it made, and ends its sessions: the signal cancels the calls
// in flight, not the cleanup. Interrupted while mailboxd creates the application password, it does
// not know the one it finds is its own: fresh, it may be another request's, and is left, said.
func TestGrantInterrupted(t *testing.T) {
	for _, c := range []struct {
		when string
		sig  syscall.Signal
	}{{"creating", syscall.SIGINT}, {"proving", syscall.SIGTERM}, {"creating", syscall.SIGHUP}} {
		t.Run(c.when+" "+c.sig.String(), func(t *testing.T) {
			d := newMailboxd(t)
			cfg, state := setup(t, d)
			if c.when == "creating" {
				d.hooks["CreateAppSpecificPassword"] = func(map[string]any) string { signalSelf(c.sig); return "" }
			} else {
				n := 0
				d.hooks["GetInfo"] = func(body map[string]any) string {
					if body["sections"] == "prefs,attrs" {
						if n++; n == 2 {
							signalSelf(c.sig)
						}
					}
					return ""
				}
			}
			r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Claude")
			says, left := "« MCP — Claude » est retiré du compte\n", 0
			if c.when == "creating" {
				says, left = "« MCP — Claude » a peut-être été créé, et n'est pas retiré", 1
			}
			if r.code != exitRefused || !strings.Contains(r.errOut, says) {
				t.Fatalf("%d %q", r.code, r.errOut)
			}
			time.Sleep(100 * time.Millisecond) // the fake ends what the cancelled call started
			if len(d.appPasswords()) != left || len(d.live()) != 0 || len(grants(t, state)) != 0 {
				t.Fatalf("left: %v %v", d.appPasswords(), d.live())
			}
		})
	}
}

// A signal during the revocation in the account cancels the call in flight, after the fake revoked.
// The command reads the account's list before it says anything: revoked, without an answer.
func TestRevokeInAccountInterrupted(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			d := newMailboxd(t)
			cfg, state := setup(t, d)
			one := grantNamed(t, cfg, state, "Un")
			d.hooks["RevokeAppSpecificPassword"] = func(map[string]any) string { signalSelf(sig); return "" }
			r := revokeIn(t, cfg, typing(), "--id", one.ID)
			if r.code != exitOK || !strings.Contains(r.out, "« MCP — Un » : révoqué dans le compte boite@example.org, sans réponse à la révocation") ||
				len(d.appPasswords()) != 0 || len(grants(t, state)) != 0 {
				t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
			}
			time.Sleep(100 * time.Millisecond)
			if len(d.live()) != 0 {
				t.Fatalf("session left: %v", d.live())
			}
			lines := actsOf(trailOf(t, state), audit.ActionRevoke)
			if len(lines) != 1 || lines[0].Result != audit.ResultOK ||
				lines[0].Detail != "file removed; revoked in the account, without an answer to the revocation: the account's list no longer has it" {
				t.Fatalf("%v", lines)
			}
		})
	}
}
