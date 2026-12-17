// SPDX-License-Identifier: AGPL-3.0-or-later

package journald

import (
	"bytes"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// listen is a fake journald: a datagram socket, at a short path (the length of a Unix socket's
// path is bounded), without network.
func listen(t *testing.T) (*net.UnixConn, string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "jnl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "socket")
	return listenAt(t, path), path
}

func listenAt(t *testing.T, path string) *net.UnixConn {
	t.Helper()
	c, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func receive(t *testing.T, c *net.UnixConn) []byte {
	t.Helper()
	buf := make([]byte, 1<<16)
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := c.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	return buf[:n]
}

var omitted = [2]string{"LIGNE_OMISE", "trop longue"}

func TestEncode(t *testing.T) {
	got := Encode([][2]string{{"A", "un"}, {"B", "deux\nlignes"}, {"C", ""}, {"D", "é=« »"}})
	want := "A=un\nB\n\x0b\x00\x00\x00\x00\x00\x00\x00deux\nlignes\nC=\nD=é=« »\n"
	if string(got) != want {
		t.Errorf("%q\nattendu %q", got, want)
	}
	if len(Encode(nil)) != 0 {
		t.Error("une entrée vide encodée")
	}
}

func TestSend(t *testing.T) {
	sock, path := listen(t)
	c, err := Dial(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fields := [][2]string{{"MESSAGE", "essai"}, {"X_A", "deux\nlignes"}, {"X_LIGNE", `{"a":1}`}}
	if err := c.Send(fields, omitted, SendWait); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, sock); !bytes.Equal(got, Encode(fields)) {
		t.Errorf("%q", got)
	}
	if err := c.Send(nil, omitted, SendWait); err == nil {
		t.Error("une entrée vide envoyée")
	}
}

// Too large for one datagram: the last field alone gives way, and the caller's fields are left whole.
func TestSendTooLarge(t *testing.T) {
	sock, path := listen(t)
	c, err := Dial(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	huge := strings.Repeat("x", 1<<20)
	fields := [][2]string{{"MESSAGE", "grande"}, {"X_ID", "1"}, {"X_LIGNE", huge}}
	if err := c.Send(fields, omitted, SendWait); err != nil {
		t.Fatal(err)
	}
	if got := string(receive(t, sock)); got != "MESSAGE=grande\nX_ID=1\nLIGNE_OMISE=trop longue\n" {
		t.Errorf("%q", got)
	}
	if fields[2] != [2]string{"X_LIGNE", huge} || len(fields) != 3 {
		t.Error("les champs de l'appelant ont changé")
	}
}

// journald restarted makes its socket anew at the same path: the send connects again, once.
func TestSendReconnects(t *testing.T) {
	sock, path := listen(t)
	c, err := Dial(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	sock.Close()
	os.Remove(path)
	sock = listenAt(t, path)
	fields := [][2]string{{"MESSAGE", "après"}, {"X_LIGNE", "l"}}
	if err := c.Send(fields, omitted, SendWait); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, sock); !bytes.Equal(got, Encode(fields)) {
		t.Errorf("%q", got)
	}
}

// Under systemd, a journald not up yet is reached once it is.
func TestOpenConnectsOnSend(t *testing.T) {
	t.Setenv("JOURNAL_STREAM", "")
	t.Setenv("INVOCATION_ID", "")
	if Open(Socket) != nil {
		t.Fatal("hors de systemd, la copie va au journal du processus")
	}
	t.Setenv("INVOCATION_ID", "1")
	dir, err := os.MkdirTemp("", "jnl")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "socket")
	c := Open(path)
	if c == nil {
		t.Fatal("sous systemd")
	}
	defer c.Close()
	if err := c.Send([][2]string{{"MESSAGE", "tôt"}}, omitted, SendWait); err == nil {
		t.Fatal("envoyé sans journald")
	}
	sock := listenAt(t, path)
	if err := c.Send([][2]string{{"MESSAGE", "enfin"}}, omitted, SendWait); err != nil {
		t.Fatal(err)
	}
	if got := string(receive(t, sock)); got != "MESSAGE=enfin\n" {
		t.Errorf("%q", got)
	}
}

func TestSendAfterClose(t *testing.T) {
	sock, path := listen(t)
	c, err := Dial(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Errorf("deuxième fermeture : %v", err)
	}
	if err := c.Send([][2]string{{"MESSAGE", "x"}}, omitted, SendWait); !errors.Is(err, net.ErrClosed) {
		t.Errorf("%v", err)
	}
	sock.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if n, err := sock.Read(make([]byte, 64)); err == nil {
		t.Errorf("reçu après la fermeture : %d octets", n)
	}
}

// A journald that no longer reads: the write is bounded by its deadline. macOS refuses the full
// buffer at once (ENOBUFS) rather than blocking: the deadline shows under Linux.
func TestSendDeadline(t *testing.T) {
	_, path := listen(t)
	c, err := Dial(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fields := [][2]string{{"MESSAGE", "x"}, {"X_LIGNE", strings.Repeat("a", 8<<10)}}
	for i := 0; i < 50000; i++ {
		done := make(chan error, 1)
		start := time.Now()
		go func() { done <- c.Send(fields, omitted, 100*time.Millisecond) }()
		select {
		case err := <-done:
			if errors.Is(err, os.ErrDeadlineExceeded) {
				if d := time.Since(start); d > time.Second {
					t.Errorf("l'échéance de 100 ms a tenu %v", d)
				}
				return
			}
			if err != nil {
				t.Skipf("le tampon est refusé sans bloquer (%v) : l'échéance se montre sous Linux", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("l'envoi bloque au-delà de son échéance")
		}
	}
	t.Skip("le tampon du socket ne s'est pas rempli")
}

func TestCopier(t *testing.T) {
	var logged bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return a
	}}))
	var k Copier
	down := errors.New("refusé")
	steps := []struct {
		err  error
		wait time.Duration
		log  string
	}{
		{nil, SendWait, ""},
		{down, SendWait, `level=ERROR msg="journal d'essai: cannot copy to journald" err=refusé` + "\n"},
		{down, DownWait, ""},
		{down, DownWait, ""},
		{nil, DownWait, `level=WARN msg="journal d'essai: journald is read again; the file holds every line" not_copied=3` + "\n"},
		{nil, SendWait, ""},
		{down, SendWait, `level=ERROR msg="journal d'essai: cannot copy to journald" err=refusé` + "\n"},
		{nil, DownWait, `level=WARN msg="journal d'essai: journald is read again; the file holds every line" not_copied=1` + "\n"},
	}
	for i, s := range steps {
		logged.Reset()
		var waited time.Duration
		k.Copy(log, "journal d'essai", func(wait time.Duration) error { waited = wait; return s.err })
		if waited != s.wait || logged.String() != s.log {
			t.Errorf("étape %d : attente %v, voulu %v ; journal %q, voulu %q", i+1, waited, s.wait, logged.String(), s.log)
		}
	}
	if SendWait != time.Second || DownWait != 5*time.Millisecond {
		t.Errorf("les attentes ont changé : %v, %v", SendWait, DownWait)
	}
}
