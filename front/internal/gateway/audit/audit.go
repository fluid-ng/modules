// SPDX-License-Identifier: AGPL-3.0-or-later

// Package audit is the gateway's audit log: one JSON line per tool call, per alert and per act of
// the administrator's commands, each carrying the SHA-256 of the line before it, so that a line
// removed, changed or inserted breaks the chain. Every line is also copied to journald, with its
// own fields: that copy, out of the gateway's reach, tells what a tampered file held.
//
// The format, the chain, the resume after a cut line and the resume after a rotation are those of
// the admin console's audit log (internal/console/audit.go and journal.go of the console's
// branch), taken here without a dependency: the console's verifier, « admin audit verifier »,
// checks this log as it checks its own. One package will serve both once the console is merged.
//
// One thing differs. The console holds its log locked for its whole life. Here every write locks
// the file, reads the hash of its last line again, appends and lets go: the server and the
// administrator's command write in the same chain, one after the other. It follows a rotation by
// itself (the next write opens the new file, and its first line carries the hash of the last line
// of the file rotated), and the next writer, whoever it is, ends a line cut by a failed write and
// resumes the chain.
//
// A line holds no content: no subject, no address searched for, no query text, no body, no secret.
// Search fields are named, never given.
package audit

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// The actions of this log. journal.resume is the console's: its verifier knows it, as it knows its former name,
// journal.reprise.
const (
	ActionCall   = "mcp.call"       // one tool call, refused ones included
	ActionAlert  = "mcp.alert"      // what the supervision must see: priority alert in journald
	ActionStart  = "gateway.start"  // the server starts: the day's byte counts start from zero
	ActionGrant  = "mcp.grant"      // a token given, by the administrator or to its user: intention, then result
	ActionRenew  = "mcp.renew"      // a grant's end moved by its user: intention, then result
	ActionRevoke = "mcp.revoke"     // a grant removed, by the administrator or its user: one line, once done
	ActionDoor   = "mcp.door"       // the administrator opens the door (intention, result) or closes it (one line)
	ActionRetire = "mcp.retire"     // a grant's application password removed from its account by the door, for a grant it killed: one line, done or failed
	actionResume = "journal.resume" // after a line cut by a failed write
)

// The modules' actions: a user's consent, through the webmail (intention, then result), and its
// withdrawal (one line, once done); the administrator's gestures (fluid-ng-gateway modules): what
// opens writes an intention, then a result, what closes one line once done.
const (
	ActionModuleConsent  = "module.consent"
	ActionModuleWithdraw = "module.consent.withdraw"
	// ActionModuleCall is one call of a module on its socket, refused ones included: the fields
	// of a search named, never their values.
	ActionModuleCall = "module.call"
	// ActionModuleProposalTake is a proposal of a module taken by the webmail, its user having
	// confirmed it: one line, once done, its kind alone.
	ActionModuleProposalTake = "module.proposal.take"

	ActionModuleActivate       = "module.activate"
	ActionModuleApprove        = "module.scopes.approve"
	ActionModuleWithdrawScopes = "module.scopes.withdraw"
	ActionModuleAvailable      = "module.available"
	ActionModuleRemove         = "module.remove"
	ActionModuleOff            = "module.off"
	ActionModuleOn             = "module.on"
	ActionModuleSecondFactor   = "module.second_factor"
)

// formerActions are the names four actions had before the renaming. A log begun earlier keeps its lines:
// the chain is not rewritten, and its readers take a former name for the present one.
var formerActions = map[string]string{
	"mcp.appel":            ActionCall,
	"mcp.alerte":           ActionAlert,
	"passerelle.demarrage": ActionStart,
	"mcp.porte":            ActionDoor,
}

// ActionOf is the present name of the action of a line read from the log, whatever name it was
// written under.
func ActionOf(action string) string {
	if present, ok := formerActions[action]; ok {
		return present
	}
	return action
}

// ChannelWebmail is the channel of the acts the webmail asks for its user, on the user's session:
// the line's account is the one that acted. A line without a channel is a tool call, made with a
// token, or an act of the administrator's commands, with its Admin.
const ChannelWebmail = "webmail"

// The phases of an act that opens, as the console writes them: the intention before the act, the
// result after it, with the same ID. A line alone has none.
const (
	PhaseIntention = "intention"
	PhaseResult    = "resultat"
)

// The results of a line, as the console writes them.
const (
	ResultOK      = "ok"
	ResultRefused = "refuse"
	ResultError   = "erreur"
)

// Event is one line. Field order is that of the struct: the chain hashes the exact bytes. The
// fields the console also has keep its names; the gateway's own follow them.
type Event struct {
	T          string   `json:"t"`
	ID         string   `json:"id"`
	Prev       string   `json:"prec"`
	Phase      string   `json:"phase,omitempty"`
	Admin      *Admin   `json:"admin,omitempty"` // who ran an administration command
	IP         string   `json:"ip,omitempty"`    // the client's address, as the proxy gave it
	Channel    string   `json:"canal,omitempty"` // ChannelWebmail: the account's user asked, through the webmail
	Action     string   `json:"action"`
	Account    *Account `json:"compte,omitempty"`
	Grant      *Grant   `json:"autorisation,omitempty"`
	Target     *Target  `json:"cible,omitempty"` // what an act is about, when it is neither an account nor a grant
	Tool       string   `json:"outil,omitempty"`
	Scope      string   `json:"portee,omitempty"`
	Fields     []string `json:"champs,omitempty"` // names of the search fields used, never their values
	Items      int      `json:"nombre,omitempty"` // headers or folders returned; 1 for a read
	Bytes      int64    `json:"octets,omitempty"` // the JSON of the result, as the model receives it
	Result     string   `json:"resultat,omitempty"`
	Code       string   `json:"code,omitempty"`
	Detail     string   `json:"detail,omitempty"`
	DurationMS int64    `json:"duree_ms,omitempty"`
}

// Account is the mailbox a line is about. An act of the administrator may know its address only.
type Account struct {
	ID      string `json:"id,omitempty"`
	Address string `json:"adresse"`
}

// Grant is the grant a line is about. An act of the administrator may know its name only (the
// intention of a grant) or its identifier only (a revocation of a grant that is not there).
type Grant struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"nom,omitempty"`
}

// Admin is the unix user who ran an administration command: its real uid and that uid's name. The
// user sudo says ran it comes apart, in a field whose name says it is declared: the environment
// gives it, and nothing proves it.
type Admin struct {
	ID       string `json:"id"`
	Name     string `json:"nom"`
	SudoUser string `json:"sudo_user_declare,omitempty"`
	// Delegated says the administrator is a delegated one, not a global one: its gestures are judged object by object.
	Delegated bool `json:"delegue,omitempty"`
	// Order and Key say which signed order of the console the act was done on, and the key it was signed with: the console's own
	// audit line carries the same identifier.
	Order string `json:"ordre,omitempty"`
	Key   string `json:"cle,omitempty"`
}

// Target is what an act is about, as the console names it: a domain or an account of the door, or
// every grant.
type Target struct {
	Type string `json:"type"`
	Name string `json:"nom"`
}

// The bounds of the reading of a last line: a line is far shorter than maxLine.
var (
	firstRead int64 = 8 << 10
	maxLine   int64 = 1 << 20
)

// timeFormat is the console's.
const timeFormat = "2006-01-02T15:04:05.000Z"

// Log writes the audit log.
type Log struct {
	path      string // "": the process log only, chained in memory
	ident     string // SYSLOG_IDENTIFIER of the journald copy
	log       *slog.Logger
	now       func() time.Time
	mu        sync.Mutex // one write and its copy at a time in this process; flock between processes, for the write
	prev      string     // the chain, when there is no file
	journal   *Journal
	down      bool   // a copy to journald failed, and none went since
	missed    int    // the lines not copied to journald since
	afterOpen func() // tests: between the opening and the lock
}

// Open checks that the log at path can be appended to, creating it if needed, and returns its
// writer. ident names the writer in journald (fluid-ng-gateway). An empty path writes to the process
// log only.
func Open(path, ident string, log *slog.Logger) (*Log, error) {
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	a := &Log{path: path, ident: ident, log: log, now: time.Now}
	if path == "" {
		return a, nil
	}
	f, err := a.open()
	if err != nil {
		return nil, err
	}
	return a, f.Close()
}

// CopyTo sends every line to journald from now on.
func (a *Log) CopyTo(j *Journal) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.journal = j
}

// open opens the log to append and to read its end. The file is made 0640 when it is created:
// the package's preparation gives it its group and mode before anyone writes, so that root and the
// gateway's user both append.
func (a *Log) open() (*os.File, error) {
	return os.OpenFile(a.path, os.O_RDWR|os.O_APPEND|os.O_CREATE, 0o640)
}

// Record writes one line, chained to the last line of the log.
func (a *Log) Record(e Event) error {
	if e.ID == "" {
		e.ID = NewID()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	e.T = a.now().UTC().Format(timeFormat) // the writer's time, whatever the caller gave
	if a.path == "" {
		e.Prev = a.prev
		line, err := json.Marshal(e)
		if err != nil {
			return err
		}
		a.prev = hash(line)
		a.copy(line, e)
		return nil
	}
	written, lines, err := a.append(e)
	if err != nil {
		return err
	}
	// The file holds the lines, and its lock is let go: the copy, which may wait for journald, holds
	// back no other writer of the file.
	a.copyAll(written, lines)
	return nil
}

// append writes the line to the file under its lock, chained to its last line, after a resume line
// when a write was cut. It returns the lines it wrote; the lock goes when it returns.
func (a *Log) append(e Event) ([]Event, [][]byte, error) {
	f, err := a.lock()
	if err != nil {
		return nil, nil, err
	}
	defer f.Close() // the lock goes with it
	prev, partial, err := lastHash(f)
	if err != nil {
		return nil, nil, err
	}
	if prev == "" {
		if prev, err = rotatedHash(a.path); err != nil {
			return nil, nil, err
		}
	}
	var out []byte
	var written []Event
	var lines [][]byte
	if partial {
		// A write was cut (disk full, crash): the fragment is ended, and the chain goes on from the
		// last whole line, with a line that says so. The console's verifier knows this pair.
		r := Event{T: e.T, ID: NewID(), Prev: prev, Action: actionResume, Detail: "the previous line is incomplete: " +
			"an interrupted write; the chain resumes from the last whole line"}
		line, err := json.Marshal(r)
		if err != nil {
			return nil, nil, err
		}
		out = append(append(append(out, '\n'), line...), '\n')
		prev = hash(line)
		written, lines = append(written, r), append(lines, line)
	}
	e.Prev = prev
	line, err := json.Marshal(e)
	if err != nil {
		return nil, nil, err
	}
	out = append(append(out, line...), '\n')
	written, lines = append(written, e), append(lines, line)
	// One write: a failure leaves at most a cut line, which the next writer ends.
	if _, err := f.Write(out); err != nil {
		return nil, nil, fmt.Errorf("audit: %s: %w", a.path, err)
	}
	return written, lines, nil
}

// copyAll copies the lines written, in their order.
func (a *Log) copyAll(written []Event, lines [][]byte) {
	for i, l := range lines {
		a.copy(l, written[i])
	}
}

// lock opens the log and locks it. A rotation between the opening and the lock leaves the file
// opened under another name: it is let go, and the file now at the path is taken. A path that
// cannot be read is opened again too: that opening says why, or the third gives up.
func (a *Log) lock() (*os.File, error) {
	for range 3 {
		f, err := a.open()
		if err != nil {
			return nil, fmt.Errorf("audit: %w", err)
		}
		if a.afterOpen != nil {
			a.afterOpen()
		}
		if err := lockFile(f); err != nil {
			f.Close()
			return nil, fmt.Errorf("audit: %s: %w", a.path, err)
		}
		held, _ := f.Stat() // nil when it fails: then not the same file, and the path is taken again
		named, err := os.Stat(a.path)
		if err == nil && os.SameFile(held, named) {
			return f, nil
		}
		f.Close()
	}
	return nil, fmt.Errorf("audit: %s keeps being replaced", a.path)
}

// copy sends a line to journald, or to the process log when there is no journald. A journald
// failure does not stop the writer: the file holds the line. The failure is said when it starts.
// Until a copy goes again, each one waits downWait only, and the lines not copied are counted, not
// written to the process log one by one: journald reads that stream too, and a journald that no
// longer reads would hold it as well. The first copy that goes says how many, and gives back
// sendWait.
func (a *Log) copy(line []byte, e Event) {
	if a.journal == nil {
		a.log.Info("audit", "ligne", string(line))
		return
	}
	wait := sendWait
	if a.down {
		wait = downWait
	}
	err := a.journal.Send(line, e, hash(line), a.ident, wait)
	switch {
	case err != nil:
		if !a.down {
			a.log.Error("audit: copy to journald failed", "error", err.Error())
			a.down = true
		}
		a.missed++
	case a.down:
		a.log.Warn("audit: journald reads again; the file holds every line", "not_copied", a.missed)
		a.down, a.missed = false, 0
	}
}

func hash(line []byte) string {
	sum := sha256.Sum256(line)
	return hex.EncodeToString(sum[:])
}

// lastHash returns the hash of the last whole line of f, and whether a cut line follows it. It
// reads from the end, as little as it can: "" for an empty file, or a file holding a cut line only.
func lastHash(f *os.File) (string, bool, error) {
	st, err := f.Stat()
	if err != nil {
		return "", false, err
	}
	size := st.Size()
	for n := min(size, firstRead); ; n = min(size, 2*n) {
		b := make([]byte, n)
		if _, err := f.ReadAt(b, size-n); err != nil && err != io.EOF {
			return "", false, err
		}
		h, partial, whole := hashOfLast(b, n == size)
		if whole {
			return h, partial, nil
		}
		if n >= maxLine {
			return "", false, fmt.Errorf("audit: %s: last line over %d bytes", f.Name(), maxLine)
		}
	}
}

// hashOfLast finds the last whole line of b, the end of a file, and hashes it. whole is false when
// b may not hold all of that line: b does not start the file, and no line break comes before it.
func hashOfLast(b []byte, start bool) (h string, partial, whole bool) {
	if len(b) > 0 && b[len(b)-1] != '\n' {
		// A cut line: what follows the last line break is not a line.
		partial = true
		i := bytes.LastIndexByte(b, '\n')
		if i < 0 {
			return "", true, start
		}
		b = b[:i]
	}
	b = bytes.TrimRight(b, "\n")
	i := bytes.LastIndexByte(b, '\n')
	switch {
	case i < 0 && !start:
		return "", partial, false
	case len(b) == 0:
		return "", partial, true
	}
	return hash(b[i+1:]), partial, true
}

// rotatedHash returns the hash of the last line of the newest rotated file, for a log empty after
// a rotation (logrotate's dateext names, path-YYYYMMDD-seconds and the older path-YYYYMMDD, sort in
// time order). That file must not be compressed yet, or the chain starts again from nothing.
func rotatedHash(path string) (string, error) {
	rotated, err := filepath.Glob(path + "-[0-9]*")
	if err != nil || len(rotated) == 0 {
		return "", err
	}
	slices.Sort(rotated)
	f, err := os.Open(rotated[len(rotated)-1])
	if err != nil {
		return "", err
	}
	defer f.Close()
	h, _, err := lastHash(f)
	return h, err
}

// NewID returns a fresh line identifier.
func NewID() string {
	b := make([]byte, 9)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
