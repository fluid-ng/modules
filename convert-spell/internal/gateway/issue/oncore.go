// SPDX-License-Identifier: AGPL-3.0-or-later

package issue

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// GoCore is what the issuer asks of the Go core, on the core's socket for the gateway: gocore's,
// through OfGo.
type GoCore interface {
	// LoginSecret opens the account with a gateway secret, and clears it.
	LoginSecret(ctx context.Context, address, name string, secret []byte) (string, error)
	Logout(ctx context.Context, token string) error
	// Account is the one account a token opens: its identifier and its address.
	Account(ctx context.Context, token string) (id, address string, err error)
	Open(ctx context.Context, token, accountID string) (Mailbox, error)
	// Retire removes the gateway secret a token comes from, with its tokens, this one included.
	Retire(ctx context.Context, token, name string) (core.Retirement, error)
}

// GoOpener is a Go core whose Open gives its own type of mailbox, as gocore's does.
type GoOpener[M Mailbox] interface {
	LoginSecret(ctx context.Context, address, name string, secret []byte) (string, error)
	Logout(ctx context.Context, token string) error
	Account(ctx context.Context, token string) (id, address string, err error)
	Open(ctx context.Context, token, accountID string) (M, error)
	Retire(ctx context.Context, token, name string) (core.Retirement, error)
}

// OfGo is such a core as the issuer's GoCore: OfGo[*gocore.Mailbox](c) for gocore's.
func OfGo[M Mailbox](c GoOpener[M]) GoCore { return ofGo[M]{c} }

type ofGo[M Mailbox] struct{ c GoOpener[M] }

func (o ofGo[M]) LoginSecret(ctx context.Context, address, name string, secret []byte) (string, error) {
	return o.c.LoginSecret(ctx, address, name, secret)
}

func (o ofGo[M]) Logout(ctx context.Context, token string) error { return o.c.Logout(ctx, token) }

func (o ofGo[M]) Account(ctx context.Context, token string) (string, string, error) {
	return o.c.Account(ctx, token)
}

// Open gives no mailbox with an error: a nil M would be a Mailbox that is not nil.
func (o ofGo[M]) Open(ctx context.Context, token, accountID string) (Mailbox, error) {
	m, err := o.c.Open(ctx, token, accountID)
	if err != nil {
		return nil, err
	}
	return m, nil
}

func (o ofGo[M]) Retire(ctx context.Context, token, name string) (core.Retirement, error) {
	return o.c.Retire(ctx, token, name)
}

// NewSecret makes the gateway secret of that name in the account, with what its user gives there
// and then (its password, its code): the command asks them on its terminal. It gives the value, once.
type NewSecret func(ctx context.Context, name string) ([]byte, error)

// OnCore writes grants on the Go core. There, no session of the account exists before its secret:
// the core makes the secret with the account's password and code, and the account is known by the
// token that secret opens. The order is the reverse of Zimbra's: the secret, then the account, then
// the perimeter. Its errors are English, and say themselves in a language (i18n.In); what it writes
// to Out and ErrOut is in Lang, English when nil.
type OnCore struct {
	Store *grant.Store
	Core  GoCore
	// Out gets what is done as it goes; ErrOut, what could not be undone.
	Out, ErrOut io.Writer
	Lang        *i18n.Lang
	Now         func() time.Time
	// Activated, when not nil, is told each activation Issue makes, as soon as it is made: the
	// command's audit log.
	Activated func(id, address string)
}

// issuer is the Issuer whose checks the grants of the Go core share: the door, the names, the
// policy, the perimeter. It reaches no core.
func (o *OnCore) issuer() *Issuer {
	return &Issuer{Store: o.Store, Out: o.Out, ErrOut: o.ErrOut, Lang: o.Lang, Now: o.Now, Credential: grant.CredentialCore}
}

// Issue writes a grant on the Go core, and hands its token to deliver, once:
//  1. the door and the name are checked by the address asked: nothing is asked while they refuse;
//  2. newSecret makes the secret « MCP — <name> » in the account;
//  3. the secret opens a token, which says the account: its identifier and its own address;
//  4. activate, when asked, activates MCP for the account: the account's password has just been
//     given, more than the webmail's session that activates it on Zimbra;
//  5. the door, the name and the policy are checked again by the account, the perimeter's names
//     become its identifiers, and the grant is written with the secret, which it seals.
//
// Whatever fails once the token is open retires the secret with it, and a deliver that fails
// removes the grant too. The token is ended in all cases: the grant logs in by itself. activated
// says whether step 4 activated the account, whether the grant was written or not, for the
// caller's audit log.
func (o *OnCore) Issue(ctx context.Context, r *Request, activate bool, newSecret NewSecret,
	deliver func(grant.Token, *grant.Grant) error) (gr *grant.Grant, activated bool, err error) {
	i := o.issuer()
	terms := r.Terms
	terms.Credential = grant.CredentialCore
	name := terms.AppPasswordName()
	if terms.Address, err = grant.NormalizeAddress(terms.Address); err != nil {
		return nil, false, err
	}
	if err := o.freeByAddress(terms.Address, terms.Name); err != nil {
		return nil, false, err
	}
	secret, err := newSecret(ctx, name)
	if err != nil {
		return nil, false, err
	}
	defer clear(secret)
	token, err := o.Core.LoginSecret(ctx, terms.Address, name, bytes.Clone(secret))
	if err != nil {
		fmt.Fprintln(o.ErrOut, o.Lang.Tf("\"%s\" is made in the account, and does not open: remove it from the account's application passwords", name))
		return nil, false, i18n.Errorf("the new secret does not open on the core: %w", err)
	}
	done := false
	defer func() {
		o.end(ctx, token, name, !done)
	}()
	id, address, err := o.Core.Account(ctx, token)
	if err != nil {
		return nil, false, i18n.Errorf("the account of the new secret: %w", err)
	}
	if address, err = grant.NormalizeAddress(address); err != nil || id == "" {
		return nil, false, i18n.New("the core gives an account without an identifier or with an unreadable address")
	}
	if address != terms.Address {
		fmt.Fprintln(o.Out, o.Lang.Tf("%s is another address of %s: the grant is written for %s", terms.Address, address, address))
	}
	terms.Account, terms.Address = id, address
	before, berr := o.Store.DoorFor(id)
	if berr != nil {
		return nil, false, i18n.Errorf("door unreadable: %w", berr)
	}
	switch {
	case !before.Admits(id, address):
		return nil, false, refused(grant.ErrDoorClosed, i18n.Errorf("the door is closed for %s: its domain is opened by mcp open --domain", address))
	case before.OpensFor(id, address):
		// Active already: its activation, and the grants made during it, stay.
	case !activate:
		return nil, false, refused(grant.ErrDoorClosed, i18n.Errorf("%s has not activated MCP: mcp grant --activate activates it, "+
			"with the account's password", address))
	default:
		switch err := o.Store.Activate(id, address); {
		case errors.Is(err, grant.ErrDoorClosed):
			return nil, false, refused(grant.ErrDoorClosed, i18n.Errorf("the door closed for %s during the command", address))
		case err != nil:
			return nil, false, i18n.Errorf("activation of MCP for %s: %w", address, err)
		}
		activated = true
		fmt.Fprintln(o.Out, o.Lang.Tf("MCP is activated for %s", address))
		if o.Activated != nil {
			o.Activated(id, address)
		}
	}
	if err := i.Free(address, id, terms.Name); err != nil {
		return nil, activated, err
	}
	if err := i.policy(terms, r.Lifetime); err != nil {
		return nil, activated, err
	}
	mb, err := o.Core.Open(ctx, token, id)
	if err != nil {
		return nil, activated, i18n.Errorf("opening the mailbox: %w", err)
	}
	if terms, err = i.resolve(ctx, mb, terms, r); err != nil {
		return nil, activated, err
	}
	tok, gr, err := o.Store.Create(terms, secret, grant.Span(r.Lifetime))
	if err != nil {
		return nil, activated, created(err, terms)
	}
	err = deliver(tok, gr)
	tok.Clear()
	if err != nil {
		if _, rerr := o.Store.Revoke(gr.ID); rerr != nil {
			return nil, activated, i18n.Errorf("the token could not be shown (%v), and the grant %s could not be removed: mcp revoke --id %s (%v)", err, gr.ID, gr.ID, rerr)
		}
		return nil, activated, i18n.Errorf("the token could not be shown, the grant is removed: %w", err)
	}
	done = true
	return gr, activated, nil
}

// freeByAddress is Free before the account is known: the door open for the domain of the address
// asked, which is not closed one by one, and no grant of that name at that address.
func (o *OnCore) freeByAddress(address, name string) error {
	d, err := o.Store.Door()
	if err != nil {
		return i18n.Errorf("door unreadable: %w", err)
	}
	if !d.AdmitsAddress(address) {
		return refused(grant.ErrDoorClosed, i18n.Errorf("the door is closed for %s: its domain is opened by mcp open --domain", address))
	}
	return o.issuer().nameFree(address, "", name)
}

// end retires the secret when retire says so, with the token it opened, then ends the token, within
// CleanupTime, whatever ctx has become: a retirement that fails is said, never hidden.
func (o *OnCore) end(ctx context.Context, token, name string, retire bool) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), CleanupTime)
	defer cancel()
	if retire {
		if _, err := o.Core.Retire(ctx, token, name); err != nil {
			fmt.Fprintln(o.ErrOut, o.Lang.Tf("\"%s\" could not be removed from the account (%v): remove it from the account's application passwords",
				name, i18n.In(o.Lang, err)))
		} else {
			fmt.Fprintln(o.Out, o.Lang.Tf("\"%s\" is removed from the account", name))
		}
	}
	if err := o.Core.Logout(ctx, token); err != nil {
		fmt.Fprintln(o.ErrOut, o.Lang.Tf("the core's token could not be ended: %v", i18n.In(o.Lang, err)))
	}
}

// created says why the store did not write the grant, as Issue does on Zimbra.
func created(err error, terms grant.Terms) error {
	switch {
	case errors.Is(err, grant.ErrDoorClosed):
		return refused(grant.ErrDoorClosed, i18n.Errorf("the door closed for %s during the command", terms.Address))
	case errors.Is(err, grant.ErrSharesForbidden):
		return refused(grant.ErrSharesForbidden, i18n.Errorf("the domain of %s withdrew the shares during the command", terms.Address))
	case errors.Is(err, grant.ErrOverCeiling):
		return refused(grant.ErrOverCeiling, i18n.Errorf("the domain of %s lowered its ceiling during the command", terms.Address))
	case errors.Is(err, grant.ErrNameTaken):
		return refused(grant.ErrNameTaken, i18n.Errorf("%s received a grant \"%s\" during the command", terms.Address, terms.Name))
	}
	return i18n.Errorf("writing the grant: %w", err)
}
