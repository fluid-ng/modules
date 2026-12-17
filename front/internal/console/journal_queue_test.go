// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"bytes"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// fillQueue fills the queue of the socket at path, as when journald no longer reads: datagrams from
// one connection until its buffer is full, then from a new one, until a new connection cannot send
// either. Linux only: elsewhere a full socket refuses at once.
func fillQueue(t *testing.T, path string) {
	t.Helper()
	for range 64 {
		c, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: path, Net: "unixgram"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		for n := 0; ; n++ {
			c.SetWriteDeadline(time.Now().Add(50 * time.Millisecond))
			if _, err := c.Write([]byte("x")); err != nil {
				if !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Fatal(err)
				}
				if n == 0 {
					return // a new connection cannot send: the queue is full
				}
				break
			}
		}
	}
	t.Skip("la file du socket ne s'est pas remplie")
}

// journald no longer reads at all: its queue is full, and a new connection blocks too. The first copy
// waits sendWait, and each one after it downWait only. TestAuditShortWaitWhenDown fills the buffer of
// one connection only: the connection made again after the failure sends at once, whatever the wait.
func TestAuditShortWaitWhenQueueFull(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("hors de Linux, une file pleine refuse sans bloquer")
	}
	_, path := journalSocket(t) // a listener no one reads
	fillQueue(t, path)
	j, err := DialJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	var logged bytes.Buffer
	a, err := OpenAudit(filepath.Join(t.TempDir(), "audit.jsonl"), slog.New(slog.NewTextHandler(&logged, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	a.CopyTo(j)
	start := time.Now()
	if err := a.Record(Event{ID: "1", Action: "x"}); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < sendWait/2 {
		t.Fatalf("la première copie n'a attendu que %v : la file n'était pas pleine", d)
	}
	for _, id := range []string{"2", "3"} {
		start := time.Now()
		if err := a.Record(Event{ID: id, Action: "x"}); err != nil {
			t.Fatal(err)
		}
		if d := time.Since(start); d > sendWait/4 {
			t.Errorf("%s : en panne, la copie a attendu %v, bien plus que downWait", id, d)
		}
	}
}
