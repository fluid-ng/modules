// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// closedListeners checks that serve closed each listener.
func closedListeners(t *testing.T, ls ...net.Listener) {
	t.Helper()
	for _, l := range ls {
		_ = l.(interface{ SetDeadline(time.Time) error }).SetDeadline(time.Now().Add(2 * time.Second))
		c, err := l.Accept()
		if err == nil {
			c.Close()
		}
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("the listener %s is left open: %v", l.Addr(), err)
		}
	}
}

// keyLine is a trusted key's file: one ssh-ed25519 key, drawn for the test.
func keyLine(t *testing.T) []byte {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var blob []byte
	for _, s := range [][]byte{[]byte("ssh-ed25519"), pub} {
		blob = binary.BigEndian.AppendUint32(blob, uint32(len(s)))
		blob = append(blob, s...)
	}
	return []byte("ssh-ed25519 " + base64.StdEncoding.EncodeToString(blob) + " test\n")
}

// On Zimbra, serve does not start when systemd passes the modules' socket: the plugins' API is
// served on the Go core alone. Every socket is closed.
func TestServeModulesOnZimbra(t *testing.T) {
	d := newMailboxd(t)
	cfgPath, _ := setup(t, d)
	cfg := readConfig(t, cfgPath)
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	l, _ := unixListener(t, "s")
	ml, _ := unixListener(t, "m")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := serveSockets(ctx, &cfg, sockets{mcp: l, modules: ml}, discard)
	if err == nil || !strings.Contains(err.Error(), "named modules,") {
		t.Fatalf("%v", err)
	}
	closedListeners(t, l, ml)
}

// On the Go core, the modules' socket needs the trusted keys. With them, it is served: its state is
// made under the gateway's, and a peer that is no active module's is closed at once, with an alert.
func TestServeModulesOnCore(t *testing.T) {
	_, cfgPath, state := setupGoCore(t)
	cfg := readConfig(t, cfgPath)
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	l, _ := unixListener(t, "s")
	ml, _ := unixListener(t, "m")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := serveSockets(ctx, &cfg, sockets{mcp: l, modules: ml}, discard); err == nil ||
		!strings.Contains(err.Error(), "modules_keys is missing") {
		t.Fatalf("without the keys: %v", err)
	}
	closedListeners(t, l, ml)

	cfg.ModulesKeys = t.TempDir()
	if err := os.WriteFile(filepath.Join(cfg.ModulesKeys, "ours.pub"), keyLine(t), 0o644); err != nil {
		t.Fatal(err)
	}
	l, _ = unixListener(t, "s2")
	ml, mpath := unixListener(t, "m2")
	serving, stop := context.WithCancel(context.Background())
	defer stop()
	done := make(chan error, 1)
	go func() { done <- serveSockets(serving, &cfg, sockets{mcp: l, modules: ml}, discard) }()
	c, err := net.Dial("unix", mpath)
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("a peer of no module: %v", err)
	}
	c.Close()
	// The alert follows the closing: it is awaited.
	var audit []byte
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if audit, _ = os.ReadFile(cfg.Audit); strings.Contains(string(audit), `"code":"module_peer"`) {
			break
		}
	}
	if !strings.Contains(string(audit), `"code":"module_peer"`) {
		t.Fatalf("no alert: %s", audit)
	}
	stop()
	if err := <-done; err != nil {
		t.Fatalf("serve: %v", err)
	}
	for _, d := range []string{"modules", "modules/active", "consents"} {
		if info, err := os.Lstat(filepath.Join(state, d)); err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v %v", d, info, err)
		}
	}
}
