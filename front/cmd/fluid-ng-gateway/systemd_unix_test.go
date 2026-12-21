// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build unix

package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/frontapi"
	"github.com/fluid-ng/modules/front/internal/gateway/mcp"
)

// childEnv makes the test binary play the gateway (TestMain).
const childEnv = "ZCSNG_ESSAI_PASSERELLE"

// TestServeCommandSystemd: the serve command under systemd's protocol, with the sockets as the
// package's units pass them: descriptors 3 and 4 of the process LISTEN_PID names, the main one
// named nginx, the webmail's named front. MCP is served on the first. On the second, the guard
// closes this test's connection, which is not the webmail's user's, and tells it in the audit log.
// SIGTERM stops the gateway cleanly.
func TestServeCommandSystemd(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, _ := setup(t, d)
	cfg := readConfig(t, cfgPath)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "sd") // a short path: socket names are bounded
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	// The socket a descriptor holds, as systemd keeps it: the test's own listener lets it go.
	listen := func(name string) (string, *os.File) {
		path := filepath.Join(dir, name)
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		f, err := l.File()
		if err != nil {
			t.Fatal(err)
		}
		l.SetUnlinkOnClose(false)
		l.Close()
		return path, f
	}
	mcpSock, mcpFile := listen("m")
	frontSock, frontFile := listen("f")

	var env []string
	for _, kv := range os.Environ() {
		switch k, _, _ := strings.Cut(kv, "="); k {
		case "LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES", "INVOCATION_ID", "JOURNAL_STREAM", childEnv:
		default:
			env = append(env, kv)
		}
	}
	logs := &syncBuffer{}
	// LISTEN_PID is the shell's pid, which exec keeps for the gateway.
	cmd := exec.Command("/bin/sh", "-c", `LISTEN_PID=$$ exec "$0" "$@"`, self, "serve", "-config", cfgPath)
	cmd.Env = append(env, childEnv+"=1", "LISTEN_FDS=2", "LISTEN_FDNAMES=nginx:front")
	cmd.ExtraFiles = []*os.File{mcpFile, frontFile}
	cmd.Stdout, cmd.Stderr = logs, logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	mcpFile.Close()
	frontFile.Close()
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	var once sync.Once
	wait := func() error {
		var err error
		once.Do(func() {
			select {
			case err = <-exited:
			case <-time.After(40 * time.Second):
				cmd.Process.Kill()
				err = <-exited
				t.Errorf("the gateway did not stop: %s", logs)
			}
		})
		return err
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		wait()
	})
	waitFor(t, "the gateway serving", func() bool { return strings.Contains(logs.String(), `msg="mcp: serving"`) })

	// MCP on the socket named nginx: a GET is its 405.
	c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", mcpSock)
		}}}
	r, err := c.Get("http://gateway" + mcp.Path)
	if err != nil {
		t.Fatalf("%v: %s", err, logs)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("MCP: %d", r.StatusCode)
	}
	// The socket named front is guarded: this test is refused, with nothing written to it.
	conn, err := net.Dial("unix", frontSock)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	if n, err := conn.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Fatalf("not refused: %d %v: %s", n, err, logs)
	}
	waitFor(t, "the refusal logged", func() bool { return strings.Contains(logs.String(), `msg="front: connection refused"`) })

	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := wait(); err != nil {
		t.Fatalf("%v: %s", err, logs)
	}
	out := logs.String()
	if !strings.Contains(out, `msg="mcp: stopped"`) || strings.Contains(out, "front: no socket for the webmail") {
		t.Fatalf("%s", out)
	}
	got := alerts(t, cfg.Audit)
	if len(got) != 1 || got[0].Code != frontapi.AlertPeer || !strings.HasPrefix(got[0].Detail, "connection refused on front.sock: ") {
		t.Fatalf("alerts: %+v", got)
	}
}
