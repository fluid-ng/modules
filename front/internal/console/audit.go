// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/auditchain"
	"github.com/fluid-ng/modules/front/internal/easadmin"
	"github.com/fluid-ng/modules/front/internal/gwadmin"
	"github.com/fluid-ng/modules/front/internal/journald"
)

// Audit is the console's own audit log (docs/admin/conception.md, § 5): one JSON line per event,
// each carrying the SHA-256 of the line before it, so that a line removed, changed or inserted
// breaks the chain. The chain is internal/auditchain's, shared with the ACME agent. The file is
// opened in append mode; the unit makes it append-only (chattr +a) before the console starts. Every
// line is also copied to journald, with its own fields (Journal), or to the process log outside of
// systemd: that copy is what tells what a tampered file held.
type Audit struct {
	mu      sync.Mutex
	path    string // "" in demo: the process log only
	f       *os.File
	prev    string
	log     *slog.Logger
	now     func() time.Time
	journal *Journal
	copy    journald.Copier // the short wait once journald is down, and the count of the lines not copied
	broken  error           // a write failed: nothing more is written, and the console acts no more, until restart
}

// CopyTo sends every line to journald from now on.
func (a *Audit) CopyTo(j *Journal) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.journal = j
}

// Who is the administrator, as the server named them.
type Who struct {
	ID   string `json:"id"`
	Name string `json:"nom"`
	// Delegated says the administrator is a delegated one: its gestures are judged object by object, by the server.
	Delegated bool `json:"delegue,omitempty"`
}

// Target is the object an event is about.
type Target struct {
	Type string `json:"type"`
	ID   string `json:"id,omitempty"`
	Name string `json:"nom"`
}

// Event is one line. Field order is that of the struct: the chain hashes the exact bytes.
type Event struct {
	T          string         `json:"t"`
	ID         string         `json:"id"`
	Prev       string         `json:"prec"`
	Phase      string         `json:"phase,omitempty"` // intention, resultat; empty for a single line
	Admin      *Who           `json:"admin,omitempty"`
	Session    string         `json:"session,omitempty"`
	IP         string         `json:"ip,omitempty"`
	Agent      string         `json:"agent,omitempty"`
	Lot        string         `json:"lot,omitempty"` // the deletion lot the line belongs to
	Action     string         `json:"action"`
	SOAP       []string       `json:"soap,omitempty"`
	Target     *Target        `json:"cible,omitempty"`
	Before     map[string]any `json:"avant,omitempty"`
	After      map[string]any `json:"apres,omitempty"`
	Result     string         `json:"resultat,omitempty"` // ok, refuse, erreur
	Code       string         `json:"code,omitempty"`
	Detail     string         `json:"detail,omitempty"`
	DurationMS int64          `json:"duree_ms,omitempty"`
}

// OpenAudit opens (or creates) the log, and picks the chain up from its last line.
func OpenAudit(path string, log *slog.Logger) (*Audit, error) {
	a := &Audit{path: path, log: log, now: time.Now}
	if path == "" {
		return a, nil
	}
	// The lock first: the last line read must be the last line written.
	if err := a.open(); err != nil {
		return nil, err
	}
	prev, resumed, err := auditchain.Pick(a.f, path)
	if err != nil {
		a.f.Close()
		return nil, err
	}
	a.prev = prev
	if resumed {
		// A write was cut (disk full, crash): Pick ended the fragment, and the chain goes on from the
		// last whole line, with a line that says so. VerifyAudit knows this pair.
		if err := a.writeLocked(Event{ID: randomID(), Action: auditchain.Resume, Detail: auditchain.ResumeDetail}); err != nil {
			a.f.Close()
			return nil, err
		}
	}
	return a, nil
}

// ErrAuditBusy: another console writes this log. Two writers would each chain their lines to their
// own last one, and the chain would fork.
var ErrAuditBusy = errors.New("audit journal held by another console")

func (a *Audit) open() error {
	f, err := auditchain.Open(a.path, 0o640)
	if errors.Is(err, auditchain.ErrBusy) {
		return fmt.Errorf("%s: %w", a.path, ErrAuditBusy)
	}
	if err != nil {
		return err
	}
	a.f = f
	return nil
}

// Reopen follows a rotation (SIGHUP): the old file was renamed, a new one takes its name. The
// first line of the new file carries the hash of the last line of the old one.
func (a *Audit) Reopen() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.path == "" {
		return nil
	}
	// The new file is opened and locked before the old one is let go: no other console can slip in.
	// When it cannot be, the console stops writing, and stops acting (fail closed).
	old := a.f
	a.f = nil
	err := a.open()
	if old != nil {
		old.Close()
	}
	if err != nil {
		return err
	}
	return a.writeLocked(Event{ID: randomID(), Action: auditchain.Join})
}

// Close closes the file.
func (a *Audit) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.f == nil {
		return nil
	}
	err := a.f.Close()
	a.f = nil
	return err
}

// Record writes a single line (sign-in, reading personal data).
func (a *Audit) Record(e Event) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.writeLocked(e)
}

// Act is an action under way: its intention is written, its result is to come.
type Act struct {
	a     *Audit
	base  Event
	start time.Time
}

// Begin writes the intention, before Zimbra is asked anything. When it fails, the console must
// not act: better stop than act without a trace.
func (a *Audit) Begin(e Event) (*Act, error) {
	e.Phase = "intention"
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.writeLocked(e); err != nil {
		return nil, err
	}
	return &Act{a: a, base: e, start: a.now()}, nil
}

// Order writes the line of an order given to the gateway, before it is sent: the intention of the gesture and its result carry the
// same identifier, and the gateway's own lines carry the order's.
func (a *Audit) Order(e Event) error {
	e.Phase = "ordre"
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.writeLocked(e)
}

// End writes the result. after holds the attributes as the server returned them, when it did.
func (act *Act) End(err error, after map[string]any) {
	e := Event{ID: act.base.ID, Phase: "resultat", Admin: act.base.Admin, Session: act.base.Session, Lot: act.base.Lot,
		Action: act.base.Action, Target: act.base.Target, After: after,
		DurationMS: act.a.now().Sub(act.start).Milliseconds()}
	e.Result, e.Code, e.Detail = outcome(err)
	act.a.mu.Lock()
	defer act.a.mu.Unlock()
	if werr := act.a.writeLocked(e); werr != nil {
		act.a.log.Error("audit journal: result not written", "id", e.ID, "action", e.Action, "err", werr)
	}
}

// outcome sorts an error into the result of the line.
func outcome(err error) (result, code, detail string) {
	var refused *admin.Refused
	var invalid *admin.Invalid
	var eas *easadmin.Error
	var le *acmeadmin.Error
	var gw *gwadmin.Error
	switch {
	case err == nil:
		return "ok", "", ""
	case errors.As(err, &refused):
		return "refuse", "service.PERM_DENIED", refused.Reason
	case errors.As(err, &invalid):
		return "refuse", invalid.Code, invalid.Reason
	case errors.Is(err, admin.ErrExists):
		return "refuse", "exists", err.Error()
	case errors.Is(err, admin.ErrNotFound):
		return "refuse", "not_found", err.Error()
	case errors.As(err, &eas):
		if eas.Refused() {
			return "refuse", "eas." + eas.Reason, ""
		}
		return "erreur", "eas." + eas.Reason, ""
	case errors.As(err, &gw) && gw.Status >= 400 && gw.Status < 500:
		return "refuse", "mcp." + gw.Code, ""
	case errors.As(err, &le):
		if le.Refused() {
			return "refuse", "acme." + le.Reason, ""
		}
		return "erreur", "acme." + le.Reason, ""
	}
	if errors.As(err, &gw) { // the gateway did not answer, or failed: its own code says where
		code = "mcp." + gw.Code
	}
	return "erreur", code, err.Error()
}

func (a *Audit) writeLocked(e Event) error {
	if a.broken != nil {
		return a.broken
	}
	if e.T == "" {
		e.T = a.now().UTC().Format("2006-01-02T15:04:05.000Z")
	}
	e.Prev = a.prev
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if a.f != nil {
		if _, err := a.f.Write(append(line, '\n')); err != nil {
			// Part of the line may be in the file: the next one would stick to it. Nothing more is
			// written; at restart, OpenAudit ends the fragment and resumes the chain.
			a.broken = fmt.Errorf("audit journal: write interrupted, nothing more is written or done before the restart: %w", err)
			a.log.Error("audit journal", "err", a.broken)
			return a.broken
		}
	} else if a.path != "" {
		return errors.New("audit journal closed")
	}
	hash := auditchain.Hash(line)
	a.prev = hash
	if a.journal == nil {
		a.log.Info("audit", "line", string(line))
		return nil
	}
	// The file holds the line: a journald failure does not stop the console (journald.Copier).
	a.copy.Copy(a.log, "audit journal", func(wait time.Duration) error { return a.journal.Send(line, e, hash, wait) })
	return nil
}

// VerifyAudit reads files in order and returns the position of the first line that does not follow
// the one before it. The first line of the first file is taken as it is: its own predecessor may be
// in a file already deleted by the retention.
func VerifyAudit(paths []string) (lines int, err error) {
	lines, _, err = auditchain.Verify(paths)
	return lines, err
}

// VerifyAuditNotes is VerifyAudit, with what it met and let pass: a line cut by an interrupted
// write, followed by the journal.resume line that resumes the chain at the last whole line.
func VerifyAuditNotes(paths []string) (lines int, notes []string, err error) {
	return auditchain.Verify(paths)
}

// masked replaces the values that must never reach the log.
func masked(attrs admin.Attrs) map[string]any {
	if len(attrs) == 0 {
		return nil
	}
	out := make(map[string]any, len(attrs))
	for n, v := range attrs {
		switch {
		case sensitive(n):
			out[n] = "***"
		case len(v) == 1:
			out[n] = v[0]
		default:
			out[n] = v
		}
	}
	return out
}

// sensitive names the attributes whose value is a secret: passwords and their history, keys,
// tokens, second-factor secrets and codes. The password policy attributes (zimbraPasswordMinLength,
// zimbraPasswordMustChange…) are not secrets and stay readable, except the history.
func sensitive(name string) bool {
	l := strings.ToLower(name)
	switch {
	case l == "zimbraauthtokenvalidityvalue":
		// A counter that every token is compared with, not a token: what closing the sessions changes.
		return false
	case strings.HasPrefix(l, "zimbratwofactor") && (strings.HasSuffix(l, "length") || strings.HasSuffix(l, "encoding") ||
		strings.HasSuffix(l, "algorithm")):
		// The second factor's parameters (zimbraTwoFactorAuthSecretLength…): sizes and names, no secret.
		return false
	case l == "userpassword", l == "zimbrapasswordhistory", l == "zimbratwofactorcodeforemail", l == "zimbraoauthaccessor":
		return true
	case strings.Contains(l, "temporarydata"), strings.Contains(l, "credential"):
		return true
	case strings.Contains(l, "secret"), strings.Contains(l, "token"), strings.Contains(l, "scratch"),
		strings.Contains(l, "trusteddevice"), strings.HasSuffix(l, "key"), strings.HasSuffix(l, "keys"):
		return true
	case strings.Contains(l, "password") && !strings.HasPrefix(l, "zimbrapassword"):
		return true
	}
	return false
}

// NewEventID returns a fresh identifier for an event written from outside the package.
func NewEventID() string { return randomID() }

func randomID() string {
	b := make([]byte, 9)
	_, _ = randRead(b)
	return hex.EncodeToString(b)
}
