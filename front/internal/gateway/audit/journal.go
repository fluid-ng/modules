// SPDX-License-Identifier: AGPL-3.0-or-later

package audit

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
)

// JournalSocket is where journald reads its native protocol.
const JournalSocket = "/run/systemd/journal/socket"

// Journal sends each audit line to journald as one entry with its own fields, so that
// « journalctl FLUIDNG_AUDIT_ACTION=mcp.alert » finds them. The native protocol is a datagram of
// KEY=value lines (systemd.journal-fields(7)); the standard library is enough for it. Taken from
// the console's journal.go, with the gateway's fields and the alert priority.
//
// The entries written before the renaming to Fluid-NG carry the old names of the fields (ZCSNG_AUDIT_…): a
// past journal is not rewritten, and the chain of the file, which is the reference, is the same before and after.
type Journal struct {
	path   string
	mu     sync.Mutex    // one send, or the close, at a time: a send may replace conn
	conn   *net.UnixConn // nil once connecting again failed: the next send connects first
	closed bool
}

// OpenJournal connects to journald, when the process runs under systemd. Outside of it (tests, a
// terminal), it returns nil and no error: the log then copies its lines to the process log.
func OpenJournal(path string) (*Journal, error) {
	if os.Getenv("JOURNAL_STREAM") == "" && os.Getenv("INVOCATION_ID") == "" {
		return nil, nil
	}
	return DialJournal(path)
}

// DialJournal connects to a journald socket.
func DialJournal(path string) (*Journal, error) {
	c, err := dialJournal(path)
	if err != nil {
		return nil, err
	}
	return &Journal{path: path, conn: c}, nil
}

func dialJournal(path string) (*net.UnixConn, error) {
	return net.DialUnix("unixgram", nil, &net.UnixAddr{Name: path, Net: "unixgram"})
}

// Close ends the journal: no send connects again after it. A send still running is waited for, its
// wait at most.
func (j *Journal) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.closed = true
	if j.conn == nil {
		return nil
	}
	err := j.conn.Close()
	j.conn = nil
	return err
}

// The chained file is the audit's source of truth, and journald only a copy of it: a journald that
// no longer reads must not hold back every call behind the log. A copy waits sendWait at most for
// it; once one has failed, the next wait downWait only, until one goes.
const (
	sendWait = time.Second
	downWait = 5 * time.Millisecond
)

// Send writes one audit line. When the whole line is too large for one datagram, the entry goes
// without it: the structured fields stay, and the file holds the line. A send out of its wait is
// not sent again: journald is there, and does not read. Connecting again would hide it. Measured
// on Linux, a connection's send buffer (SO_SNDBUF, 212 992 bytes) holds 167 of the gateway's
// datagrams, of 427 bytes, fewer than journald's queue takes (net.unix.max_dgram_qlen, 512): a new
// connection, its buffer empty, takes the next lines at once, and the failure would end after one
// line, each time. A send that fails otherwise connects again and sends once more: journald
// restarted makes its socket anew at the same path, and the connection made before keeps aiming at
// the old one, refused for ever. It waits for journald wait at most, in one datagram or two,
// connected again or not.
func (j *Journal) Send(line []byte, e Event, hash, ident string, wait time.Duration) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return net.ErrClosed
	}
	deadline := time.Now().Add(wait)
	err := j.send(journalFields(line, e, hash, ident), deadline)
	if err == nil || tooLarge(err) || errors.Is(err, os.ErrDeadlineExceeded) {
		return err
	}
	if j.conn != nil {
		_ = j.conn.Close()
		j.conn = nil
	}
	return j.send(journalFields(line, e, hash, ident), deadline)
}

// send writes the entry, connecting first when there is no connection.
func (j *Journal) send(fields [][2]string, deadline time.Time) error {
	if j.conn == nil {
		c, err := dialJournal(j.path)
		if err != nil {
			return err
		}
		j.conn = c
	}
	if err := j.conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	_, err := j.conn.Write(encodeJournal(fields))
	if tooLarge(err) {
		fields = fields[:len(fields)-1] // FLUIDNG_AUDIT_LIGNE, last
		fields = append(fields, [2]string{"FLUIDNG_AUDIT_LIGNE_OMISE", "line too long for a datagram"})
		_, err = j.conn.Write(encodeJournal(fields))
	}
	return err
}

// tooLarge says whether a datagram was refused for its size: EMSGSIZE, or ENOBUFS past the
// socket's buffer, as systemd's own sd_journal_send tells them.
func tooLarge(err error) bool {
	return errors.Is(err, syscall.EMSGSIZE) || errors.Is(err, syscall.ENOBUFS)
}

// priority is the line's syslog level: alert for an alert, warning for a refusal or an error,
// info otherwise.
func priority(e Event) string {
	switch {
	case e.Action == ActionAlert:
		return "1"
	case e.Result == ResultRefused || e.Result == ResultError:
		return "4"
	}
	return "6"
}

// journalFields: field names are upper-case letters, digits and underscores. The full line comes
// last, so that it can be dropped alone.
func journalFields(line []byte, e Event, hash, ident string) [][2]string {
	msg := []string{"audit", e.Action}
	for _, s := range []string{e.Phase, e.Tool, e.Result, e.Code} {
		if s != "" {
			msg = append(msg, s)
		}
	}
	f := [][2]string{
		{"MESSAGE", strings.Join(msg, " ")},
		{"PRIORITY", priority(e)},
		{"SYSLOG_IDENTIFIER", ident},
		{"FLUIDNG_AUDIT_ID", e.ID},
		{"FLUIDNG_AUDIT_ACTION", e.Action},
		{"FLUIDNG_AUDIT_EMPREINTE", hash},
		{"FLUIDNG_AUDIT_PREC", e.Prev},
	}
	add := func(k, v string) {
		if v != "" {
			f = append(f, [2]string{k, v})
		}
	}
	add("FLUIDNG_AUDIT_PHASE", e.Phase)
	if e.Admin != nil {
		add("FLUIDNG_AUDIT_ADMIN_UID", e.Admin.ID)
		add("FLUIDNG_AUDIT_ADMIN", e.Admin.Name)
		add("FLUIDNG_AUDIT_SUDO_USER_DECLARE", e.Admin.SudoUser)
	}
	add("FLUIDNG_AUDIT_RESULTAT", e.Result)
	add("FLUIDNG_AUDIT_CODE", e.Code)
	add("FLUIDNG_AUDIT_IP", e.IP)
	add("FLUIDNG_AUDIT_CANAL", e.Channel)
	if e.Account != nil {
		add("FLUIDNG_AUDIT_COMPTE", e.Account.Address)
	}
	if e.Grant != nil {
		add("FLUIDNG_AUDIT_AUTORISATION", e.Grant.ID)
	}
	if e.Target != nil {
		add("FLUIDNG_AUDIT_CIBLE", e.Target.Type+" "+e.Target.Name)
	}
	add("FLUIDNG_AUDIT_OUTIL", e.Tool)
	return append(f, [2]string{"FLUIDNG_AUDIT_LIGNE", string(line)})
}

// encodeJournal writes KEY=value lines; a value holding a newline goes in the binary form: the key,
// a newline, its length as a little-endian 64-bit integer, the value and a newline.
func encodeJournal(fields [][2]string) []byte {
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
