// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/auditchain"
	"github.com/fluid-ng/modules/front/internal/dialect"
	"github.com/fluid-ng/modules/front/internal/journald"
)

// JournalPath is where the unit keeps the agent's journal.
const JournalPath = "/var/log/fluid-ng/admin-acme/acme.jsonl"

// journalPerm is the mode of a journal the agent creates; the unit prepares it before.
const journalPerm fs.FileMode = 0o640

// maxDetail bounds the detail of a line, in bytes: a summary, never a whole output of zmcertmgr.
const maxDetail = 2048

// MaxEvents is how many lines GET /evenements gives: the page shows the last 50 (§ 7).
const MaxEvents = 50

// tailBytes bounds what Tail reads at the end of the journal.
const tailBytes = 256 << 10

// maxScanLine: a longer line is not one the agent wrote (a detail is bounded, and so are the names),
// and Deployed passes it.
const maxScanLine = 64 << 10

// Event is one line of the agent's journal (docs/admin/certificats.md, § 7). Field order is that of
// the struct: the chain hashes the exact bytes. It never holds a key, a token, or a whole output.
type Event struct {
	T       string   `json:"t"` // set by the journal
	ID      string   `json:"id"`
	Prev    string   `json:"prec"`
	Command string   `json:"commande,omitempty"` // the request of the console the line belongs to
	Admin   *Admin   `json:"admin,omitempty"`    // as Zimbra named them (GetInfo)
	Action  string   `json:"action"`
	Step    string   `json:"etape,omitempty" vocab:"step"`        // a step of a command, a gesture
	Env     string   `json:"environnement,omitempty" vocab:"env"` // production, staging
	Names   []string `json:"noms,omitempty"`
	Cert    string   `json:"certificat,omitempty"`              // the SHA-256 of a certificate: public
	Result  string   `json:"resultat,omitempty" vocab:"result"` // ok, refuse, erreur
	Code    string   `json:"code,omitempty" vocab:"reason"`
	Detail  string   `json:"detail,omitempty"`
	// DurationMS is how long the step took.
	DurationMS int64 `json:"duree_ms,omitempty"`
}

// presentWords gives the line with the words it says as they are now: a line written before the steps, the
// results, the environments and the codes went English says the former ones, and the chain is never
// rewritten. The names of its fields did not change.
func (e Event) presentWords() Event {
	e.Step = dialect.PresentWord("step", e.Step)
	e.Result = dialect.PresentWord("result", e.Result)
	e.Env = dialect.PresentWord("env", e.Env)
	e.Code = dialect.PresentWord("reason", e.Code)
	return e
}

// errKeyInJournal refuses a line that holds a private key: it must not reach the file, nor journald.
var errKeyInJournal = errors.New("agent journal: a private key has no business in the journal")

// Journal is the agent's journal, acme.jsonl: the format and the chain of the console's audit log,
// by the one implementation of that chain (internal/auditchain), one writer under its lock. Every
// line is also copied to journald with its own fields (internal/journald), or to the process log
// outside of systemd: that copy is what tells what a tampered file held.
type Journal struct {
	path string // read by Tail
	mu   sync.Mutex
	w    *auditchain.Writer
	log  *slog.Logger
	now  func() time.Time
	conn *journald.Conn // nil outside systemd: the process log gets each line
	copy journald.Copier
}

// OpenJournal opens (or creates) the journal at path and picks the chain up from its last line;
// after a cut line, the first line it writes is a journal.resume. conn is the copy to journald,
// nil outside systemd (journald.Open).
func OpenJournal(path string, log *slog.Logger, conn *journald.Conn) (*Journal, error) {
	j := &Journal{path: path, log: log, now: time.Now, conn: conn}
	resume := j.line(Event{ID: newEventID(), Action: auditchain.Resume, Detail: auditchain.ResumeDetail})
	w, err := auditchain.OpenWriter(path, journalPerm, resume.build)
	if err != nil {
		return nil, err
	}
	j.w = w
	if resume.bytes != nil {
		j.copyLine(resume)
	}
	return j, nil
}

// Record writes one line, then copies it to journald. A line the file refused is not copied.
func (j *Journal) Record(e Event) error {
	if err := e.clean(); err != nil {
		return err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	l := j.line(e)
	if _, _, err := j.w.Append(l.build); err != nil {
		return err
	}
	j.copyLine(l)
	return nil
}

// Reopen follows a rotation (SIGHUP): the new file's first line is a journal.join.
func (j *Journal) Reopen() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	l := j.line(Event{ID: newEventID(), Action: auditchain.Join})
	if err := j.w.Reopen(l.build); err != nil {
		return err
	}
	j.copyLine(l)
	return nil
}

// Close closes the file.
func (j *Journal) Close() error {
	return j.w.Close()
}

// Tail reads the last n whole lines of the journal, the latest first, from at most tailBytes at
// the end of the file, opened read only and without following a link. Only whole lines count: the
// first of the block is left when the block does not start the file, and a last line without its
// line break is left, as it may be being written. It takes no lock. A line that does not read as a
// line of the journal is counted in unread, and not given.
func (j *Journal) Tail(n int) (events []Event, unread int, err error) {
	f, err := os.OpenFile(j.path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	off := max(fi.Size()-tailBytes, 0)
	block := make([]byte, fi.Size()-off)
	if _, err := io.ReadFull(io.NewSectionReader(f, off, int64(len(block))), block); err != nil {
		return nil, 0, err
	}
	if off > 0 {
		i := bytes.IndexByte(block, '\n')
		if i < 0 {
			return []Event{}, 0, nil
		}
		block = block[i+1:]
	}
	end := bytes.LastIndexByte(block, '\n')
	if end < 0 {
		return []Event{}, 0, nil
	}
	lines := bytes.Split(block[:end], []byte{'\n'})
	events = []Event{}
	for i := len(lines) - 1; i >= 0 && len(events) < n; i-- {
		var e Event
		if err := json.Unmarshal(lines[i], &e); err != nil || e.T == "" || e.Action == "" {
			unread++
			continue
		}
		events = append(events, e.presentWords())
	}
	return events, unread, nil
}

// Deployed finds the last line of a deployment that went through for the certificate of
// fingerprint fp, by "Obtenir" or "Renouveler", in the journal, then in its rotated files from the
// newest (logrotate's dateext names sort in time order, as auditchain.Last reads them). Each file is
// opened read only, without following a link, and read whole; one that is gone in between is
// passed. It takes no lock. found is false when no line has it, as when the line left with a file
// the retention removed.
func (j *Journal) Deployed(fp string) (e Event, found bool, err error) {
	rotated, err := filepath.Glob(j.path + "-[0-9]*")
	if err != nil {
		return Event{}, false, err
	}
	slices.Sort(rotated)
	slices.Reverse(rotated)
	for _, p := range append([]string{j.path}, rotated...) {
		if e, found, err = deployedIn(p, fp); err != nil || found {
			return e, found, err
		}
	}
	return Event{}, false, nil
}

// deployedIn is Deployed in one file: the last line found there.
func deployedIn(path, fp string) (Event, bool, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return Event{}, false, nil
	}
	if err != nil {
		return Event{}, false, err
	}
	defer f.Close()
	needle := []byte(`"` + fp + `"`)
	var last Event
	found := false
	r := bufio.NewReaderSize(f, maxScanLine)
	for {
		b, err := r.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			// Too long to be a line of the agent: passed, to its end.
			for err == bufio.ErrBufferFull {
				_, err = r.ReadSlice('\n')
			}
			b = nil
		}
		if len(b) > 0 && bytes.Contains(b, needle) {
			var e Event
			if json.Unmarshal(b, &e) == nil {
				e = e.presentWords()
				if e.Cert == fp && e.Step == StepDeploy && e.Result == ResultOK &&
					(ActionOf(e.Action) == ActionObtain || ActionOf(e.Action) == ActionRenew) {
					last, found = e, true
				}
			}
		}
		if err == io.EOF {
			return last, found, nil
		}
		if err != nil {
			return Event{}, false, err
		}
	}
}

// pending is a line being written: what the writer built, kept for the copy to journald.
type pending struct {
	e     Event
	now   func() time.Time
	bytes []byte
	hash  string
}

func (j *Journal) line(e Event) *pending { return &pending{e: e, now: j.now} }

// build is the auditchain.Line of the event: the journal's time, never the caller's, and the hash
// it follows.
func (p *pending) build(prev string) ([]byte, error) {
	p.e.T = p.now().UTC().Format("2006-01-02T15:04:05.000Z")
	p.e.Prev = prev
	b, err := json.Marshal(p.e)
	if err != nil {
		return nil, err
	}
	p.bytes, p.hash = b, auditchain.Hash(b)
	return b, nil
}

// copyLine copies a written line: to journald, or to the process log outside of systemd. The file
// holds the line: a journald failure does not stop the agent (journald.Copier).
func (j *Journal) copyLine(p *pending) {
	if j.conn == nil {
		j.log.Info("agent journal", "ligne", string(p.bytes))
		return
	}
	j.copy.Copy(j.log, "agent journal", func(wait time.Duration) error {
		return j.conn.Send(journalFields(p.bytes, p.e, p.hash), lineOmitted, wait)
	})
}

// lineOmitted takes the place of FLUIDNG_ACME_LIGNE in an entry too large for one datagram.
var lineOmitted = [2]string{"FLUIDNG_ACME_LIGNE_OMISE", "line too long for a datagram"}

// journalFields are the agent's fields in journald, so that « journalctl -u fluid-ng-admin-acme
// FLUIDNG_ACME_ACTION=obtenir » finds them. The full line comes last, so that it can be dropped alone.
func journalFields(line []byte, e Event, hash string) [][2]string {
	priority := "6" // info
	if r := dialect.PresentWord("result", e.Result); r == ResultRefused || r == ResultError {
		priority = "4" // warning
	}
	msg := []string{"acme", e.Action}
	if e.Step != "" {
		msg = append(msg, e.Step)
	}
	if e.Result != "" {
		msg = append(msg, e.Result)
	}
	f := [][2]string{
		{"MESSAGE", strings.Join(msg, " ")},
		{"PRIORITY", priority},
		{"SYSLOG_IDENTIFIER", "fluid-ng-admin-acme"},
		{"FLUIDNG_ACME_ID", e.ID},
		{"FLUIDNG_ACME_ACTION", e.Action},
		{"FLUIDNG_ACME_EMPREINTE", hash},
		{"FLUIDNG_ACME_PREC", e.Prev},
	}
	add := func(k, v string) {
		if v != "" {
			f = append(f, [2]string{k, v})
		}
	}
	add("FLUIDNG_ACME_COMMANDE", e.Command)
	add("FLUIDNG_ACME_ETAPE", e.Step)
	add("FLUIDNG_ACME_RESULTAT", e.Result)
	add("FLUIDNG_ACME_CODE", e.Code)
	add("FLUIDNG_ACME_ENVIRONNEMENT", e.Env)
	add("FLUIDNG_ACME_NOMS", strings.Join(e.Names, " "))
	add("FLUIDNG_ACME_CERTIFICAT", e.Cert)
	if e.Admin != nil {
		add("FLUIDNG_ACME_ADMIN", e.Admin.Name)
	}
	return append(f, [2]string{"FLUIDNG_ACME_LIGNE", string(line)})
}

// clean refuses a line holding a private key, in any of its fields, and bounds the detail. The
// rest of what must never be written (a token, a whole output) is kept out by the callers: those
// have no form to be told apart by.
func (e *Event) clean() error {
	fields := append([]string{e.Command, e.Action, e.Step, e.Env, e.Cert, e.Result, e.Code, e.Detail}, e.Names...)
	if e.Admin != nil {
		fields = append(fields, e.Admin.Name, e.Admin.ID)
	}
	for _, s := range fields {
		if strings.Contains(s, "PRIVATE KEY") {
			return errKeyInJournal
		}
	}
	if len(e.Detail) > maxDetail {
		cut := maxDetail
		for cut > 0 && !utf8.RuneStart(e.Detail[cut]) {
			cut--
		}
		e.Detail = e.Detail[:cut] + " […]"
	}
	return nil
}

// newEventID is a fresh identifier for a line.
func newEventID() string {
	b := make([]byte, 9)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
