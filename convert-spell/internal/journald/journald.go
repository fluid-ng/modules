// SPDX-License-Identifier: AGPL-3.0-or-later

// Package journald sends entries to journald in its native protocol, as the copy of a log that a
// file holds: the console's audit log (docs/admin/conception.md, § 5) and the ACME agent's journal
// (docs/admin/certificats.md, § 3.2). The copy is what tells what a tampered file held: journald
// keeps it apart from the file, out of the writer's reach. The file is the source of truth and
// journald only a copy: a journald that no longer reads must not hold back the writer behind it.
//
// The native protocol is a datagram of KEY=value lines (systemd.journal-fields(7)). The package
// holds the transport only: the connection, the deadline of each send, the short wait once journald
// is down, and the encoding. Each caller makes its own fields. It uses the standard library only.
package journald

import (
	"bytes"
	"encoding/binary"
	"errors"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Socket is where journald reads its native protocol.
const Socket = "/run/systemd/journal/socket"

// A copy waits SendWait at most for journald; once one has failed, the next waits DownWait only,
// until one goes (Copier).
const (
	SendWait = time.Second
	DownWait = 5 * time.Millisecond
)

// Conn is one connection to journald, remade after each failure, each write bounded by a deadline.
type Conn struct {
	path   string
	mu     sync.Mutex    // one send, or the close, at a time: a send may replace conn
	conn   *net.UnixConn // nil before the first send, and once connecting again failed
	closed bool
}

// Open makes the connection when the process runs under systemd. Outside of it (demo, tests, a
// terminal), it returns nil: the caller then copies its lines to the process log. Under systemd it
// does not connect yet: the first send does, so that a journald not up at start is reached once it
// is, rather than lost for the life of the process.
func Open(path string) *Conn {
	if os.Getenv("JOURNAL_STREAM") == "" && os.Getenv("INVOCATION_ID") == "" {
		return nil
	}
	return &Conn{path: path}
}

// Dial makes a connection to a socket now. A send still connects again after a failure; this only
// reports a socket that cannot be reached at all.
func Dial(path string) (*Conn, error) {
	c, err := dial(path)
	if err != nil {
		return nil, err
	}
	return &Conn{path: path, conn: c}, nil
}

func dial(path string) (*net.UnixConn, error) {
	return net.DialUnix("unixgram", nil, &net.UnixAddr{Name: path, Net: "unixgram"})
}

// Close ends the connection: no send connects again after it. A send still running is waited for.
func (c *Conn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if c.conn == nil {
		return nil
	}
	err := c.conn.Close()
	c.conn = nil
	return err
}

// Send writes one entry, waiting for journald wait at most. The last field is the one that may be
// large, the whole line of the log: when the entry is too large for one datagram, it goes with
// omitted in place of that field, the others kept. A send that fails otherwise connects again and
// sends once more: journald restarted makes its socket anew at the same path, and the connection
// made before keeps aiming at the old one, refused for ever.
func (c *Conn) Send(fields [][2]string, omitted [2]string, wait time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return net.ErrClosed
	}
	if len(fields) == 0 {
		return errors.New("journald: empty entry")
	}
	deadline := time.Now().Add(wait)
	err := c.send(fields, omitted, deadline)
	if err == nil || tooLarge(err) {
		return err
	}
	if c.conn != nil {
		_ = c.conn.Close()
		c.conn = nil
	}
	return c.send(fields, omitted, deadline)
}

// send writes the entry, connecting first when there is no connection.
func (c *Conn) send(fields [][2]string, omitted [2]string, deadline time.Time) error {
	if c.conn == nil {
		u, err := dial(c.path)
		if err != nil {
			return err
		}
		c.conn = u
	}
	if err := c.conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	_, err := c.conn.Write(Encode(fields))
	if tooLarge(err) {
		// A new slice: the caller's fields stay whole for the attempt after this one.
		fields = append(fields[:len(fields)-1:len(fields)-1], omitted)
		_, err = c.conn.Write(Encode(fields))
	}
	return err
}

// tooLarge says whether a datagram was refused for its size: EMSGSIZE, or ENOBUFS past the socket's
// buffer, as systemd's own sd_journal_send tells them.
func tooLarge(err error) bool {
	return errors.Is(err, syscall.EMSGSIZE) || errors.Is(err, syscall.ENOBUFS)
}

// Encode writes KEY=value lines; a value holding a newline goes in the binary form: the key, a
// newline, its length as a little-endian 64-bit integer, the value and a newline. Field names are
// the caller's: upper-case letters, digits and underscores.
func Encode(fields [][2]string) []byte {
	var b bytes.Buffer
	for _, kv := range fields {
		k, v := kv[0], kv[1]
		if !strings.ContainsRune(v, '\n') {
			b.WriteString(k + "=" + v + "\n")
			continue
		}
		b.WriteString(k + "\n")
		_ = binary.Write(&b, binary.LittleEndian, uint64(len(v)))
		b.WriteString(v + "\n")
	}
	return b.Bytes()
}

// Copier is the short wait, for a writer whose file holds every line: a journald failure does not
// stop it. The failure is said once; until a copy goes again, each one waits DownWait only, and the
// lines not copied are counted, not written to the process log one by one (journald reads that
// stream too, and a journald that no longer reads would hold it as well). The first copy that goes
// says how many. Its zero value is ready; the caller serialises its copies.
type Copier struct {
	down   bool // a copy failed, and none went since
	missed int  // the lines not copied since
}

// Copy makes one copy by send, which must wait for journald the time it is given at most. what
// names the log in the process log's messages.
func (k *Copier) Copy(log *slog.Logger, what string, send func(wait time.Duration) error) {
	wait := SendWait
	if k.down {
		wait = DownWait
	}
	switch err := send(wait); {
	case err != nil:
		if !k.down {
			log.Error(what+": cannot copy to journald", "err", err)
			k.down = true
		}
		k.missed++
	case k.down:
		log.Warn(what+": journald is read again; the file holds every line", "not_copied", k.missed)
		k.down, k.missed = false, 0
	}
}
