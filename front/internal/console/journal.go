// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/journald"
)

// JournalSocket is where journald reads its native protocol.
const JournalSocket = journald.Socket

// The file is the audit's source of truth, and journald only a copy of it: a journald that no
// longer reads must not hold back the whole console behind the log. A copy waits sendWait at most
// for it; once one has failed, the next waits downWait only, until one goes (journald.Copier).
const (
	sendWait = journald.SendWait
	downWait = journald.DownWait
)

// Journal sends each audit line to journald as one entry with its own fields, so that
// « journalctl -u fluid-ng-admin FLUIDNG_AUDIT_ACTION=account.modify » finds them. It is the copy that
// tells what a tampered file held: journald keeps it apart from the file, out of the console's reach.
//
// The transport is internal/journald's, shared with the ACME agent: one connection, remade after
// each failure, each write bounded by a deadline. The fields are the console's (journalFields).
//
// The entries written before the renaming to Fluid-NG carry the old names of the fields (ZCSNG_AUDIT_…): a
// past journal is not rewritten, and the chain of the file, which is the reference, is the same before and after.
type Journal struct {
	c *journald.Conn
}

// OpenJournal makes the journal when the console runs under systemd. Outside of it (demo, tests, a
// terminal), it returns nil and no error: the audit then copies its lines to the process log. Under
// systemd it does not connect yet: the first send does, so that a journald not up at start is
// reached once it is, rather than lost for the life of the console.
func OpenJournal(path string) (*Journal, error) {
	c := journald.Open(path)
	if c == nil {
		return nil, nil
	}
	return &Journal{c: c}, nil
}

// DialJournal makes a journal connected to a socket now. A send still connects again after a
// failure; this only reports a socket that cannot be reached at all.
func DialJournal(path string) (*Journal, error) {
	c, err := journald.Dial(path)
	if err != nil {
		return nil, err
	}
	return &Journal{c: c}, nil
}

// Close ends the journal: no send connects again after it. A send still running is waited for.
func (j *Journal) Close() error {
	return j.c.Close()
}

// lineOmitted takes the place of FLUIDNG_AUDIT_LIGNE in an entry too large for one datagram.
var lineOmitted = [2]string{"FLUIDNG_AUDIT_LIGNE_OMISE", "line too long for a datagram"}

// Send writes one audit line, waiting for journald wait at most. When the whole line is too large
// for one datagram, the entry goes without it: the structured fields stay, and the file holds the
// line. A send that fails otherwise connects again and sends once more (journald.Conn.Send).
func (j *Journal) Send(line []byte, e Event, hash string, wait time.Duration) error {
	return j.c.Send(journalFields(line, e, hash), lineOmitted, wait)
}

// journalFields: field names are upper-case letters, digits and underscores. The full line comes
// last, so that it can be dropped alone.
func journalFields(line []byte, e Event, hash string) [][2]string {
	priority := "6" // info
	if e.Result == "refuse" || e.Result == "erreur" {
		priority = "4" // warning
	}
	msg := []string{"audit", e.Action}
	if e.Phase != "" {
		msg = append(msg, e.Phase)
	}
	if e.Result != "" {
		msg = append(msg, e.Result)
	}
	f := [][2]string{
		{"MESSAGE", strings.Join(msg, " ")},
		{"PRIORITY", priority},
		{"SYSLOG_IDENTIFIER", "fluid-ng-admin"},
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
	add("FLUIDNG_AUDIT_RESULTAT", e.Result)
	add("FLUIDNG_AUDIT_CODE", e.Code)
	add("FLUIDNG_AUDIT_IP", e.IP)
	add("FLUIDNG_AUDIT_SESSION", e.Session)
	add("FLUIDNG_AUDIT_LOT", e.Lot)
	if e.Admin != nil {
		add("FLUIDNG_AUDIT_ADMIN", e.Admin.Name)
	}
	if e.Target != nil {
		add("FLUIDNG_AUDIT_CIBLE_TYPE", e.Target.Type)
		add("FLUIDNG_AUDIT_CIBLE", e.Target.Name)
	}
	return append(f, [2]string{"FLUIDNG_AUDIT_LIGNE", string(line)})
}

// encodeJournal is the native protocol's encoding (journald.Encode).
func encodeJournal(fields [][2]string) []byte {
	return journald.Encode(fields)
}
