// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/user"
	"strconv"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The administrator's acts go to the gateway's audit log, in the chain the server writes. What
// opens needs its line: grant and open write an intention line before they touch anything, stop when
// it cannot be written, then write a result line. What closes always acts: revoke and close act,
// then write their line, and fail when it cannot be written. Each line names the unix user who ran
// the command; none holds a token or a password.

// maxDeclared bounds SUDO_USER as the log keeps it: a user name is far shorter.
const maxDeclared = 256

// afterIntention runs between an intention line and its act. Tests only.
var afterIntention = func() {}

// trail is the audit log as an administration command writes it.
type trail struct {
	log     *audit.Log
	err     error // the log could not be opened: every line fails with it
	admin   *audit.Admin
	journal *audit.Journal
}

// openTrail opens the audit log, and its copy in journald through journald's own socket: the
// command runs over ssh, outside of systemd; a failure of that copy is said in the language l. A log
// that cannot be opened is not an error yet: an act that opens stops at its first line, an act that
// closes is done all the same, and says its line is not written.
func openTrail(cfg *config, l *i18n.Lang, errOut io.Writer) *trail {
	t := &trail{admin: whoRuns()}
	// Only a failure of the copy to journald reaches the terminal: the lines go to the file.
	log := slog.New(slog.NewTextHandler(errOut, &slog.HandlerOptions{Level: slog.LevelError}))
	if t.log, t.err = audit.Open(cfg.Audit, "fluid-ng-gateway", log); t.err != nil {
		return t
	}
	j, err := audit.DialJournal(journalSocket)
	if err != nil {
		fmt.Fprintln(errOut, l.Tf("audit log: no copy in journald (%v); %s keeps the lines", err, cfg.Audit))
		return t
	}
	t.journal = j
	t.log.CopyTo(j)
	return t
}

func (t *trail) close() {
	if t.journal != nil {
		t.journal.Close()
	}
}

// whoRuns names the unix user who runs the command: its real uid, root's under sudo, and that uid's
// name. SUDO_USER, when set, is the user sudo says ran it: the environment declares it, nothing
// proves it, and its field's name says so.
func whoRuns() *audit.Admin {
	uid := strconv.Itoa(os.Getuid())
	a := &audit.Admin{ID: uid, SudoUser: os.Getenv("SUDO_USER")}
	if len(a.SudoUser) > maxDeclared {
		a.SudoUser = a.SudoUser[:maxDeclared]
	}
	if u, err := user.LookupId(uid); err == nil {
		a.Name = u.Username
	}
	return a
}

func (t *trail) record(e audit.Event) error {
	if t.err != nil {
		return t.err
	}
	e.Admin = t.admin
	return t.log.Record(e)
}

// done writes the line of an act that closes, once it is done.
func (t *trail) done(e audit.Event, err error) error {
	return t.record(outcome(e, err))
}

// doneAll writes the lines of an act that closes.
func (t *trail) doneAll(lines []audit.Event) error { return recordAll(t.record, lines) }

// recordAll writes every line, even after one that fails, and returns the first failure.
func recordAll(record func(audit.Event) error, lines []audit.Event) error {
	var first error
	for _, e := range lines {
		if err := record(e); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// outcome gives a line its result: ok, or an error, its English text after the line's detail.
func outcome(e audit.Event, err error) audit.Event {
	e.Result = audit.ResultOK
	if err != nil {
		if e.Result = audit.ResultError; e.Detail != "" {
			e.Detail += ": "
		}
		e.Detail += err.Error()
	}
	return e
}

// act is an act that opens. Its result line is written once, whatever ends the command: the act's
// own end, or a signal during a question, which ends the process.
type act struct {
	t     *trail
	e     audit.Event // the intention line
	start time.Time
	once  sync.Once
}

// begin writes the intention line of an act that opens. When it cannot be written, nothing is done.
func (t *trail) begin(e audit.Event) (*act, error) {
	e.ID, e.Phase = audit.NewID(), audit.PhaseIntention
	if err := t.record(e); err != nil {
		return nil, i18n.Errorf("audit log: %w; nothing is done", err)
	}
	afterIntention()
	return &act{t: t, e: e, start: time.Now()}, nil
}

// end writes the result line: r holds what the act learned (the account, the grant, a detail), err
// what ended it. The account, the grant and the target the act did not learn are the intention's.
// Only the first call writes.
func (a *act) end(r audit.Event, err error) error {
	var lerr error
	a.once.Do(func() {
		r.ID, r.Phase, r.Action = a.e.ID, audit.PhaseResult, a.e.Action
		if r.Account == nil {
			r.Account = a.e.Account
		}
		if r.Grant == nil {
			r.Grant = a.e.Grant
		}
		if r.Target == nil {
			r.Target = a.e.Target
		}
		r.DurationMS = time.Since(a.start).Milliseconds()
		lerr = a.t.record(outcome(r, err))
	})
	return lerr
}

// unlogged adds to an act's own error the audit log's, when the act's line could not be written:
// the command then fails, and says what is done all the same (done, when not nil).
func unlogged(err, lerr, done error) error {
	switch {
	case lerr == nil:
		return err
	case err == nil && done != nil:
		return i18n.Errorf("audit log: the line could not be written (%w); %w", lerr, done)
	}
	notWritten := i18n.Errorf("audit log: the line could not be written (%w)", lerr)
	if err == nil {
		return notWritten
	}
	// As errors.Join writes them, and each in its language.
	return i18n.Errorf("%w\n%w", err, notWritten)
}
