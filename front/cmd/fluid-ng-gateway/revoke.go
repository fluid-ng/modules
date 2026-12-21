// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/admin"
	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/issue"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

type revokeOptions struct {
	id, account, name string
	all, inAccount    bool
}

func (o *revokeOptions) check(l *i18n.Lang) error {
	n := 0
	for _, set := range []bool{o.id != "", o.account != "", o.all} {
		if set {
			n++
		}
	}
	switch {
	case n != 1:
		return usageError(l.T("mcp revoke: one option, and one only, of --id, --account and --all"))
	case o.name != "" && o.account == "":
		return usageError(l.T("mcp revoke: --name goes with --account"))
	case o.inAccount && o.all:
		return usageError(l.T("mcp revoke: --in-account goes with --id or --account, one mailbox"))
	case o.id != "" && !grant.ValidID(o.id): // never a path: nothing else of the directory is reached
		return usageError(l.T("mcp revoke: --id takes a grant's identifier, 32 lowercase hexadecimal digits, as mcp list gives it"))
	}
	return nil
}

// revokeCommand removes the grants' files first: the gateway's cut does not wait for Zimbra. With
// --in-account, what can fail without touching anything (the configuration, the terminal) is
// checked before; then the mailbox is logged in, and the application passwords revoked. A
// revocation closes: it is done whatever the audit log, then written there, one line per grant.
func revokeCommand(cfg *config, l *i18n.Lang, o *revokeOptions, out, errOut io.Writer, openTerm func() (terminal, error)) error {
	if err := o.check(l); err != nil {
		return err
	}
	if o.inAccount && cfg.goCore() {
		return usageError(l.T("mcp revoke: --in-account reaches Zimbra alone: on the Go core, the account's next password change " +
			"removes the secrets of the removed grants"))
	}
	s, err := grant.Open(cfg.State)
	if err != nil {
		return i18n.Errorf("state directory: %w", err)
	}
	g := &granter{Issuer: &issue.Issuer{Store: s, Out: out, ErrOut: errOut, Lang: l, Now: time.Now}}
	if o.inAccount {
		if cfg.SOAP == "" {
			return i18n.New("configuration: soap is missing, and --in-account needs it")
		}
		if g.Mail, err = cfg.mailClient(nil); err != nil {
			return err
		}
		if g.term, err = openTerm(); err != nil {
			return err
		}
		g.User = zimbra.New(g.Mail)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	tr := openTrail(cfg, l, errOut)
	defer tr.close()
	revoked, unreadable, address, err := revoke(s, l, o, cfg.finder(ctx, s), out)
	if err == nil && o.inAccount && (len(revoked) > 0 || o.name != "") {
		return g.cut(ctx, tr, address, revoked, o.name)
	}
	for _, gr := range revoked {
		if gr.OnCore() {
			fmt.Fprint(out, "    "+leftOnCore(l, gr.Address, gr.Name))
		} else {
			fmt.Fprint(out, "    "+leftOver(l, gr.Address, gr.Name))
		}
	}
	return unlogged(err, tr.doneAll(fileLines(revoked, unreadable, address, o, err)), i18n.New("the files are removed"))
}

// fileLines are the lines of a revocation of the files alone: one per grant removed, one for a file
// removed that could not be read, and one for the request when it removed none, or stopped on an
// error. They are English, as the audit log is.
func fileLines(revoked []*grant.Grant, unreadable error, address string, o *revokeOptions, err error) []audit.Event {
	var lines []audit.Event
	for _, gr := range revoked {
		lines = append(lines, audit.Event{Action: audit.ActionRevoke, Account: &audit.Account{ID: gr.Account, Address: gr.Address},
			Grant: &audit.Grant{ID: gr.ID, Name: gr.Name}, Result: audit.ResultOK,
			Detail: "file removed; \"" + gr.AppPasswordName() + "\" (" + admin.CredentialKind(gr) + ") stays in the account"})
	}
	if unreadable != nil {
		lines = append(lines, audit.Event{Action: audit.ActionRevoke, Grant: &audit.Grant{ID: o.id}, Result: audit.ResultOK,
			Detail: "unreadable file removed (" + unreadable.Error() + "); its application password, if it has one, stays in the account"})
	}
	if len(lines) > 0 && err == nil {
		return lines
	}
	r := audit.Event{Action: audit.ActionRevoke, Detail: "no grant removed"}
	switch {
	case o.id != "":
		r.Grant = &audit.Grant{ID: o.id}
	case o.account != "":
		r.Account = &audit.Account{Address: cmp.Or(address, o.account)}
		if o.name != "" {
			r.Grant = &audit.Grant{Name: o.name}
		}
	default:
		r.Target = &audit.Target{Type: "grants", Name: "all"}
	}
	if err != nil {
		r.Detail = "revocation stopped"
	}
	return append(lines, outcome(r, err))
}

// revoke removes the files of the grants asked, and says which in the language l. address is the mailbox they were
// for, when there is one. An account is read in the core first (find), and its grants are those of
// its identifier, whatever address they were written for: an alias names the account it is an alias
// of. When the account cannot be read, nothing is removed. By its identifier, a file that cannot be
// read is removed too: unreadable says why it could not be read, and its application password
// cannot be named.
func revoke(s *grant.Store, l *i18n.Lang, o *revokeOptions, find func(string) (coreAccount, error), out io.Writer) (revoked []*grant.Grant, unreadable error, address string, err error) {
	req := admin.RevokeRequest{ID: o.id, Account: o.account, Name: o.name, All: o.all}
	res, err := admin.Revoke(s, req, func(key string) (admin.Account, error) {
		a, err := find(key)
		return admin.Account{ID: a.id, Name: a.name}, err
	})
	var nog *admin.NoGrantError
	var unread *admin.AccountNotReadError
	switch {
	case errors.As(err, &nog):
		err = i18n.Errorf("no grant %q", nog.ID)
	case errors.As(err, &unread):
		err = i18n.Errorf("%w; nothing is removed: mcp revoke --id (mcp list gives the identifiers), or --all, remove without reading the account", unread.Err)
	}
	if res.Account != nil && res.Given != "" {
		fmt.Fprintln(out, l.Tf("%s is another address of %s: its grants are those of the account %s", res.Given, res.Account.Name, res.Account.ID))
	}
	if o.id != "" && err == nil && len(res.Revoked) == 0 {
		fmt.Fprintln(out, l.Tf("removed, unreadable: %s (%v)", o.id, res.Unreadable))
		fmt.Fprintln(out, "    "+l.T("its \"MCP — \" application password, if it has one, stays in the account: unreadable with the file, it cannot be named; "+
			"the webmail's Connected applications page removes the one no grant holds"))
	}
	for _, g := range res.Revoked {
		fmt.Fprintln(out, l.Tf(`removed: %s  %s  "%s"`, g.ID, g.Address, g.Name))
	}
	for _, p := range res.Problems {
		fmt.Fprintln(out, leftText(l, p))
	}
	if err == nil && len(res.Revoked) == 0 && res.Unreadable == nil && len(res.Problems) == 0 {
		fmt.Fprintln(out, l.T("no grant removed"))
	}
	return res.Revoked, res.Unreadable, res.Address, err
}

// leftText says a file left that cannot be read, and the command that removes it: by its
// identifier, or, when its name is not one the store writes, with every grant.
func leftText(l *i18n.Lang, p error) string {
	return l.Tf("left, unreadable: %v (%s)", p, removedBy(l, p))
}

func removedBy(l *i18n.Lang, p error) string {
	if u, ok := errors.AsType[*grant.Unreadable](p); ok && u.ID() != "" {
		return l.Tf("mcp revoke --id %s removes it", u.ID())
	}
	return l.T("mcp revoke --all removes it")
}

// leftOver is what a revocation of the file alone leaves: the gateway has no right over the
// account, so the application password stays in its list. Nothing opens it without the grant's
// file, but a copy of that file put back would give it again to whoever still holds the token.
func leftOver(l *i18n.Lang, address, name string) string {
	return l.Tf(`"%s" stays in the account %s: nothing opens it without the removed file, but a copy of that file put back `+
		"would give it again to whoever still holds the token. To remove it from Zimbra: the Connected applications page "+
		"of the webmail; mcp revoke --account %s --name %s --in-account",
		grant.Terms{Name: name}.AppPasswordName(), address, shellQuote(address), shellQuote(name)) + "\n"
}

// shellQuote quotes a word for a POSIX shell.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// cutTarget is an application password to revoke in the account: a grant's, or, when no file of
// that name was left, the name asked (grant nil). failed and detail are what happened to it there:
// the audit log has detail's English, the terminal says it in the command's language.
type cutTarget struct {
	grant     *grant.Grant
	name, app string
	secret    bool // what is revoked is an MCP secret, not an application password
	failed    bool
	detail    error
}

// line is the target's audit line, once its fate is known.
func (t *cutTarget) line(address string, failed bool, detail string) audit.Event {
	e := audit.Event{Action: audit.ActionRevoke, Account: &audit.Account{Address: address}, Grant: &audit.Grant{Name: t.name},
		Result: audit.ResultOK, Detail: "no file; " + detail}
	if t.grant != nil {
		e.Account.ID, e.Grant.ID, e.Detail = t.grant.Account, t.grant.ID, "file removed; "+detail
	}
	if failed {
		e.Result = audit.ResultError
	}
	return e
}

// cut revokes in the account the application passwords of the grants just removed, or, when no
// file of that name was left, the one of the name asked: one session, then name by name. A name is
// revoked only if the session opened the grant's account, and if no grant of that account left in
// the store still uses it. What is revoked, missing or refused is said name by name; anything not
// revoked makes the command fail. Each target then has its line in the audit log, written once,
// even when a signal during a question ends the process.
func (g *granter) cut(ctx context.Context, tr *trail, address string, revoked []*grant.Grant, name string) error {
	var targets []*cutTarget
	for _, gr := range revoked {
		targets = append(targets, &cutTarget{grant: gr, name: gr.Name, app: gr.AppPasswordName(), secret: gr.UsesSecret()})
	}
	if len(targets) == 0 {
		targets = append(targets, &cutTarget{name: name, app: grant.Terms{Name: name}.AppPasswordName()})
	}
	var once sync.Once
	var lerr error
	write := func(lines func() []audit.Event) error {
		once.Do(func() { lerr = tr.doneAll(lines()) })
		return lerr
	}
	// left reads only what never changes in a target: a signal runs it while the command works.
	left := func(err error) error {
		for _, t := range targets {
			fmt.Fprint(g.ErrOut, leftOver(g.Lang, address, t.name))
		}
		werr := write(func() []audit.Event {
			var lines []audit.Event
			for _, t := range targets {
				lines = append(lines, t.line(address, true, fmt.Sprintf("nothing is revoked in the account (%v)", err)))
			}
			return lines
		})
		return unlogged(i18n.Errorf("nothing is revoked in the account (%w); the grant's file is already removed", err), werr, nil)
	}
	if t, ok := g.term.(interruptible); ok {
		t.OnInterrupt(func() {
			fmt.Fprintln(g.ErrOut, g.Lang.Tf("fluid-ng-gateway: %s", i18n.In(g.Lang, left(errInterrupted))))
		})
	}
	session, _, err := g.login(ctx, address)
	if err != nil {
		return left(err)
	}
	defer g.logout(ctx, session)
	id, _, err := g.Account(ctx, session)
	if err != nil {
		return left(err)
	}
	sctx := mail.WithToken(ctx, session)
	// What the account holds under the gateway's names: its MCP secrets, and its application
	// passwords. An account without a second factor, or whose class of service has no application
	// passwords, may not answer for them: that only matters to a name that is one of them.
	secrets, secretsErr := g.User.McpSecrets(sctx)
	if secretsErr != nil {
		// A server whose extension has no MCP secrets answers service.UNKNOWN_DOCUMENT here: that
		// only matters to a grant that holds a secret.
		for _, t := range targets {
			if t.secret {
				return left(i18n.Errorf("MCP secrets: %w", secretsErr))
			}
		}
		secrets = nil
	}
	existing, appErr := g.User.AppPasswords(sctx)
	var needsApps bool
	for _, t := range targets {
		// A name without a file is whichever of the two the account lists, a secret first.
		if t.grant == nil && slices.ContainsFunc(secrets, func(s mail.McpSecret) bool { return s.Name == t.app }) {
			t.secret = true
		}
		needsApps = needsApps || !t.secret
	}
	if appErr != nil {
		if needsApps {
			return left(i18n.Errorf("application passwords: %w", appErr))
		}
		existing = nil
	}
	others, _, err := g.Store.List()
	if err != nil {
		return left(err)
	}
	failed := 0
	for _, t := range targets {
		holder := slices.IndexFunc(others, func(o *grant.Grant) bool {
			return o.Account == id && o.AppPasswordName() == t.app
		})
		switch {
		case t.grant != nil && t.grant.Account != id:
			t.failed, t.detail = true, i18n.Errorf("not revoked, the grant was on the account %s, and %s now opens the account %s",
				t.grant.Account, address, id)
			fmt.Fprintln(g.ErrOut, g.Lang.Tf(`"%s": %s`, t.app, i18n.In(g.Lang, t.detail)))
		case holder >= 0:
			t.failed, t.detail = true, i18n.Errorf("not revoked, the grant %s still uses it", others[holder].ID)
			fmt.Fprintln(g.ErrOut, g.Lang.Tf(`"%s": not revoked, the grant %s still uses it: mcp revoke --id %s --in-account`,
				t.app, others[holder].ID, others[holder].ID))
		case !t.secret && !slices.ContainsFunc(existing, func(a mail.AppPassword) bool { return a.Name == t.app }),
			t.secret && !slices.ContainsFunc(secrets, func(s mail.McpSecret) bool { return s.Name == t.app }):
			t.detail = i18n.New("was no longer in the account")
			fmt.Fprintln(g.Out, g.Lang.Tf(`"%s": is no longer in the account`, t.app))
		default:
			g.revokeIn(ctx, sctx, session, address, t)
		}
		if t.failed {
			failed++
		}
	}
	werr := write(func() []audit.Event {
		var lines []audit.Event
		for _, t := range targets {
			lines = append(lines, t.line(address, t.failed, t.detail.Error()))
		}
		return lines
	})
	if failed > 0 {
		return unlogged(i18n.Errorf("%d application password(s) not revoked in the account; the grant's file is already removed",
			failed), werr, nil)
	}
	return unlogged(nil, werr, i18n.New("the revocation is done"))
}

// revokeIn revokes one application password. A failed call, a signal's among them, may have been
// cut after Zimbra revoked: the account's list says which holds, so the command never claims either
// without it.
func (g *granter) revokeIn(ctx, sctx context.Context, session, address string, t *cutTarget) {
	var err error
	if t.secret {
		_, err = g.User.RevokeMcpSecret(sctx, t.app)
	} else {
		err = g.User.RevokeAppPassword(sctx, t.app)
	}
	if err == nil {
		t.detail = i18n.New("revoked in the account")
		fmt.Fprintln(g.Out, g.Lang.Tf(`"%s": revoked in the account %s`, t.app, address))
		return
	}
	listing := *g.Issuer
	listing.Credential = ""
	if t.secret {
		listing.Credential = grant.CredentialSecret
	}
	switch there, lerr := listing.Listed(ctx, session, t.app); {
	case lerr != nil:
		t.failed, t.detail = true, i18n.Errorf("the revocation did not succeed (%v), and the account's list is unreadable (%v): "+
			"it may still be in the account", err, lerr)
		fmt.Fprintln(g.ErrOut, g.Lang.Tf(`"%s": %s`, t.app, i18n.In(g.Lang, t.detail)))
	case there:
		t.failed, t.detail = true, i18n.Errorf("the revocation failed, it stays in the account (%v)", err)
		fmt.Fprintln(g.ErrOut, g.Lang.Tf(`"%s": %s`, t.app, i18n.In(g.Lang, t.detail)))
	default:
		t.detail = i18n.New("revoked in the account, without an answer to the revocation: the account's list no longer has it")
		fmt.Fprintln(g.Out, g.Lang.Tf(`"%s": revoked in the account %s, without an answer to the revocation: the account's list no longer has it`,
			t.app, address))
	}
}
