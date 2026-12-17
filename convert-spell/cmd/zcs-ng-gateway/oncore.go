// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/gocore"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/issue"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The cores the gateway serves, as the configuration names them: Zimbra's mailboxd ("" too), or
// the Go core, through its socket for the gateway.
const (
	coreZimbra = "zimbra"
	coreGo     = "zcsng"
)

// goCore says the configuration serves the Go core.
func (c *config) goCore() bool { return c.Core == coreGo }

// finder reads an account for the door's and the revocations' commands: in Zimbra with zmprov
// (lookup), in the state directory on the Go core (storeAccount).
func (c *config) finder(ctx context.Context, s *grant.Store) func(string) (coreAccount, error) {
	if c.goCore() {
		return func(key string) (coreAccount, error) { return storeAccount(s, key) }
	}
	return func(key string) (coreAccount, error) { return c.lookup(ctx, key) }
}

// storeAccount reads an account in the state directory, for the Go core, which the command cannot
// ask without one of the account's secrets: by the address or the identifier its grants, its
// activation or its closure were written with. The address is the activation's when there is
// one, the one the account had when it last activated MCP; else its closure's; else its grants'.
// An account the directory does not know is an error, as one zmprov cannot read: the Go core is
// not asked.
func storeAccount(s *grant.Store, key string) (coreAccount, error) {
	if err := lookupKey(key); err != nil {
		return coreAccount{}, err
	}
	all, _, err := s.List()
	if err != nil {
		return coreAccount{}, i18n.Errorf("state directory: %w", err)
	}
	d, err := s.Door()
	if err != nil {
		return coreAccount{}, i18n.Errorf("door unreadable: %w", err)
	}
	known := make([]grant.Account, 0, len(all)+len(d.ClosedByID)+len(d.Active))
	for _, g := range all {
		known = append(known, grant.Account{ID: g.Account, Address: g.Address})
	}
	known = append(known, d.ClosedByID...)
	for _, a := range d.Active {
		known = append(known, a.Account)
	}
	matched := map[string]bool{}
	for _, a := range known {
		if a.ID == key || a.Address == key {
			matched[a.ID] = true
		}
	}
	var found coreAccount
	for _, a := range known { // the last one written wins: the activation's address
		if matched[a.ID] {
			found = coreAccount{id: a.ID, name: a.Address}
		}
	}
	switch len(matched) {
	case 0:
		return coreAccount{}, i18n.Errorf("%s: no grant, activation or closure of the state directory has this account, "+
			"and the Go core is not asked", key)
	case 1:
		return found, nil
	}
	return coreAccount{}, i18n.Errorf("%s names %d accounts in the state directory: give an identifier (mcp list gives them)", key, len(matched))
}

// grantOnCore writes a grant on the Go core (issue.OnCore). The door and the name are checked by
// the address asked first; then the terminal is opened, the account's password asked, and its
// code when the core asks for one, and the core makes the grant's secret with them: nothing
// reaches the core while there is no terminal to show the token on. An activation that --activate
// makes is written to the audit log as soon as it is made.
func grantOnCore(cfg *config, l *i18n.Lang, s *grant.Store, tr *trail, a *act, p *plan, activate bool, out, errOut io.Writer,
	openTerm func() (terminal, error)) (*grant.Grant, error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	gc, err := gocore.New(gocore.Config{Socket: cfg.CoreSocket})
	if err != nil {
		return nil, err
	}
	on := &issue.OnCore{Store: s, Core: issue.OfGo[*gocore.Mailbox](gc), Out: out, ErrOut: errOut, Lang: l, Now: time.Now,
		Activated: func(id, address string) {
			line := audit.Event{Action: audit.ActionDoor, Account: &audit.Account{ID: id, Address: address},
				Detail: "MCP activated by mcp grant, with the account's password"}
			if err := tr.done(line, nil); err != nil {
				fmt.Fprintln(errOut, l.Tf("fluid-ng-gateway: audit log: the line could not be written (%v)", i18n.In(l, err)))
			}
		}}
	var term terminal
	newSecret := func(ctx context.Context, name string) ([]byte, error) {
		opened, terr := openTerm()
		if terr != nil {
			return nil, terr
		}
		term = opened
		if t, ok := term.(interruptible); ok {
			// A signal during a question ends the process: the result line is written before.
			t.OnInterrupt(func() {
				if err := a.end(audit.Event{}, errInterrupted); err != nil {
					fmt.Fprintln(errOut, l.Tf("fluid-ng-gateway: audit log: the line could not be written (%v)", err))
				}
			})
		}
		return askSecret(ctx, gc, term, l, p.terms.Address, name)
	}
	gr, _, err := on.Issue(ctx, p.request(), activate, newSecret, func(tok grant.Token, gr *grant.Grant) error {
		return showToken(term, l, tok, gr)
	})
	if err != nil {
		return nil, err
	}
	fmt.Fprintln(out, l.Tf(`grant %s: %s, "%s", until %s`, gr.ID, gr.Address, gr.Name, gr.Expires.UTC().Format(dateFormat)))
	return gr, nil
}

// secretMaker is the Go core as askSecret uses it: gocore's.
type secretMaker interface {
	NewSecret(ctx context.Context, address, name string, password, code []byte) ([]byte, error)
}

// askSecret has the core make the secret of that name, with the account's password typed on the
// terminal, then its code when the core asks for it. Both are cleared.
func askSecret(ctx context.Context, c secretMaker, term terminal, l *i18n.Lang, address, name string) ([]byte, error) {
	password, err := term.Secret(l.Tf("Password of %s:", address) + " ")
	if err != nil {
		return nil, err
	}
	defer clear(password)
	secret, err := c.NewSecret(ctx, address, name, bytes.Clone(password), nil)
	if errors.Is(err, gocore.ErrCode) {
		code, cerr := term.Secret(l.T("Two-factor authentication code:") + " ")
		if cerr != nil {
			return nil, cerr
		}
		if secret, err = c.NewSecret(ctx, address, name, bytes.Clone(password), code); errors.Is(err, gocore.ErrCode) {
			return nil, i18n.New("code refused")
		}
	}
	switch {
	case err == nil:
		return secret, nil
	case errors.Is(err, core.ErrLoginRefused):
		return nil, i18n.Errorf("password refused for %s", address)
	case errors.Is(err, gocore.ErrBlocked):
		return nil, i18n.Errorf("the code of %s is blocked for a while, after too many wrong codes: try again later", address)
	case errors.Is(err, gocore.ErrEnrol):
		return nil, i18n.Errorf("%s must set its two-factor authentication up first", address)
	case errors.Is(err, gocore.ErrNameTaken):
		return nil, i18n.Errorf("%s already has an application password or a secret \"%s\" (the one a removed grant leaves "+
			"stays until the account's password changes): choose another name", address, name)
	case errors.Is(err, gocore.ErrName):
		return nil, i18n.Errorf("the core does not take \"%s\" as a name: choose another", name)
	}
	return nil, i18n.Errorf("creation of \"%s\": %w", name, err)
}

// leftOnCore is what a revocation leaves on the Go core: the grant's secret, which only the token
// the grant held could reach. Nothing opens it without the removed file; the account's next
// password change removes it.
func leftOnCore(l *i18n.Lang, address, name string) string {
	return l.Tf(`"%s" stays in the account %s: nothing opens it without the removed file, but a copy of that file put back `+
		"would give it again to whoever still holds the token. On the Go core, the account's next password change removes it",
		grant.Terms{Name: name}.AppPasswordName(), address) + "\n"
}
