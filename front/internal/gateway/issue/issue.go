// SPDX-License-Identifier: AGPL-3.0-or-later

// Package issue writes a grant for a mailbox, on a session of that mailbox: what the mcp grant
// command does once the mailbox is logged in with its password and its code. It is shared, so
// that whoever logs the mailbox in, the command on a terminal or the gateway for the webmail, the
// grant is written the same way.
package issue

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

// CleanupTime bounds what is done once interrupted: revoke what was created, end the session.
const CleanupTime = 15 * time.Second

// Fresh is how long an application password « MCP — <name> » that no grant holds is left alone: it
// may be another request's, in the middle of its writing, from this process or another (the command,
// the webmail). Only the one a request has just created, and knows it has, is revoked within it, by
// that request. The removal at the visit of the webmail's page keeps the same grace.
const Fresh = 10 * time.Minute

// The refusals a caller tells apart with errors.Is, beside grant.ErrDoorClosed, grant.ErrNameTaken,
// grant.ErrSharesForbidden, grant.ErrOverCeiling, grant.ErrInvalid, core.ErrLabelNotSearchable and
// mail.ErrTooManyAppPasswords: the webmail answers each by a code. The text of the error stays the command's.
var (
	ErrUnreadable     = errors.New("issue: a file of the state directory cannot be read")
	ErrFolderNotFound = errors.New("issue: no folder of that path, or several")
	ErrFolderOutside  = errors.New("issue: the folder is in no perimeter")
	ErrPerimeterEmpty = errors.New("issue: the perimeter leaves no folder of mail")
	ErrLabelNotFound  = errors.New("issue: no label of that name")
	ErrBusy           = errors.New("issue: an application password of that name is fresh: another request may be writing it")
	ErrPasswordDate   = errors.New("issue: the account's password change date is in no form a grant can seal")
)

// refusal is a refusal in the command's words that is also one of the errors a caller tells apart:
// its kind is for errors.Is, and is not written. Its words are English, and say themselves in a
// language (i18n.In).
type refusal struct {
	said error
	kind error
}

func (r *refusal) Error() string          { return r.said.Error() }
func (r *refusal) In(l *i18n.Lang) string { return i18n.In(l, r.said) }
func (r *refusal) Unwrap() error          { return r.kind }

func refused(kind, said error) error { return &refusal{said: said, kind: kind} }

// Core is what the issuer asks of the core the grants open: to log in with a grant's credential,
// and to open the account. soapcore's, through Of.
type Core interface {
	// Login clears password.
	Login(ctx context.Context, address string, password []byte) (string, error)
	// LoginSecret opens the account with the MCP secret of that name, and clears it.
	LoginSecret(ctx context.Context, address, name string, secret []byte) (string, error)
	Logout(ctx context.Context, token string) error
	Open(ctx context.Context, token, accountID string) (Mailbox, error)
}

// Mailbox is the account as the issuer reads it.
type Mailbox interface {
	Folders(ctx context.Context) ([]core.Folder, error)
	// TagID is the identifier of the label of that name: found is false when there is none.
	TagID(ctx context.Context, name string) (id string, found bool, err error)
	// PasswordChanged is the date of the account's last password change: "" when none was read.
	PasswordChanged() string
}

// Opener is a core whose Open gives its own type of mailbox, as soapcore's does.
type Opener[M Mailbox] interface {
	Login(ctx context.Context, address string, password []byte) (string, error)
	LoginSecret(ctx context.Context, address, name string, secret []byte) (string, error)
	Logout(ctx context.Context, token string) error
	Open(ctx context.Context, token, accountID string) (M, error)
}

// Of is such a core as the issuer's Core: Of[*soapcore.Mailbox](c) for soapcore's.
func Of[M Mailbox](c Opener[M]) Core { return of[M]{c} }

type of[M Mailbox] struct{ c Opener[M] }

func (o of[M]) Login(ctx context.Context, address string, password []byte) (string, error) {
	return o.c.Login(ctx, address, password)
}

func (o of[M]) LoginSecret(ctx context.Context, address, name string, secret []byte) (string, error) {
	return o.c.LoginSecret(ctx, address, name, secret)
}

func (o of[M]) Logout(ctx context.Context, token string) error { return o.c.Logout(ctx, token) }

// Open gives no mailbox with an error: a nil M would be a Mailbox that is not nil.
func (o of[M]) Open(ctx context.Context, token, accountID string) (Mailbox, error) {
	m, err := o.c.Open(ctx, token, accountID)
	if err != nil {
		return nil, err
	}
	return m, nil
}

// Issuer writes grants. Its errors are English, and say themselves in a language (i18n.In); what it
// writes to Out and ErrOut is in Lang, English when nil: the server's process log.
type Issuer struct {
	Store *grant.Store
	Mail  *zimbra.Client // mailboxd's ordinary SOAP port
	User  *zimbra.Store  // the same, as the mailbox's own session
	Core  Core           // the authentication port, to prove the application password
	// Credential is what the grants made here hold to open the account: "" for an application
	// password, grant.CredentialSecret for an MCP secret, which asks neither a second factor nor a class
	// of service with application passwords. Both are made under the name « MCP — <name> ».
	Credential string
	// Out gets what is done as it goes; ErrOut, what could not be undone.
	Out, ErrOut io.Writer
	Lang        *i18n.Lang
	Now         func() time.Time
}

// Request is a grant as asked, before the account is open. The folders and the label are names
// here: the account turns them into identifiers. Terms.Account is not read.
type Request struct {
	Terms            grant.Terms
	Folders, Exclude []string
	Label            string
	Lifetime         time.Duration
}

// Issue turns the perimeter's names into identifiers, creates the application password, proves it
// on the authentication port, writes the grant, and hands its token to deliver, once. Whatever
// fails after the application password is created revokes it with the session; a deliver that
// fails removes the grant too. session is the mailbox's, logged in with its password and its code:
// Issue never ends it.
func (i *Issuer) Issue(ctx context.Context, session string, r *Request, deliver func(grant.Token, *grant.Grant) error) (*grant.Grant, error) {
	terms, err := i.terms(ctx, session, r)
	if err != nil {
		return nil, err
	}
	if err := i.policy(terms, r.Lifetime); err != nil {
		return nil, err
	}
	sctx := mail.WithToken(ctx, session)
	name := terms.AppPasswordName()
	existing, err := i.credentials(sctx)
	if err != nil && i.UsesSecret() {
		return nil, i18n.Errorf("MCP secrets: %w", err)
	} else if err != nil {
		return nil, i18n.Errorf("application passwords: %w", err)
	}
	for _, a := range existing {
		if a.Name == name {
			// No grant of this name: free said so. What is left of an earlier one is of no use
			// without its token, and would take the name. A fresh one may be another request's.
			if i.fresh(a) {
				return nil, refused(ErrBusy, i18n.Errorf("\"%s\", without a grant, is less than ten minutes old: another request may be "+
					"writing it; try again in ten minutes, or choose another name", name))
			}
			if err := i.revokeCredential(sctx, name); err != nil {
				return nil, i18n.Errorf("\"%s\", left without a grant, could not be removed: %w", name, err)
			}
			fmt.Fprintln(i.Out, i.Lang.Tf("\"%s\", left by a removed grant, is revoked", name))
		}
	}
	asp, err := i.createCredential(sctx, name)
	switch {
	case errors.Is(err, mail.ErrTooManyAppPasswords) && i.UsesSecret():
		return nil, refused(mail.ErrTooManyAppPasswords, i18n.Errorf("%s holds as many MCP secrets as an account may have", terms.Address))
	case errors.Is(err, mail.ErrTooManyAppPasswords):
		return nil, refused(mail.ErrTooManyAppPasswords, i18n.Errorf("%s has reached the number of application passwords its class of service allows", terms.Address))
	case err != nil:
		i.leftBehind(ctx, session, name)
		return nil, i18n.Errorf("creation of \"%s\": %w", name, err)
	}
	done := false
	defer func() {
		if !done {
			i.revokeAppPassword(ctx, session, name)
		}
	}()
	if err := i.prove(ctx, terms, []byte(asp)); err != nil {
		return nil, err
	}
	tok, gr, err := i.Store.Create(terms, []byte(asp), grant.Span(r.Lifetime))
	if err != nil {
		return nil, created(err, terms)
	}
	err = deliver(tok, gr)
	tok.Clear()
	if err != nil {
		if _, rerr := i.Store.Revoke(gr.ID); rerr != nil {
			return nil, i18n.Errorf("the token could not be shown (%v), and the grant %s could not be removed: mcp revoke --id %s (%v)", err, gr.ID, gr.ID, rerr)
		}
		return nil, i18n.Errorf("the token could not be shown, the grant is removed: %w", err)
	}
	done = true
	return gr, nil
}

// Account reads which account the session opened: its identifier, and its address as Zimbra
// writes it.
func (i *Issuer) Account(ctx context.Context, session string) (id, address string, err error) {
	var info struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := i.Mail.Call(ctx, session, "GetInfo", map[string]any{"_jsns": "urn:zimbraAccount", "sections": "mbox"}, &info); err != nil {
		return "", "", i18n.Errorf("GetInfo: %w", err)
	}
	address, err = grant.NormalizeAddress(info.Name)
	if err != nil || info.ID == "" {
		return "", "", i18n.New("GetInfo: an account without an identifier or with an unreadable address")
	}
	return info.ID, address, nil
}

// terms fills the request with the account: its identifier, its address as Zimbra writes it, and
// the identifiers of the folders and the label. A name that is not in the account is a refusal,
// never a grant on less than asked.
func (i *Issuer) terms(ctx context.Context, session string, r *Request) (grant.Terms, error) {
	id, primary, err := i.Account(ctx, session)
	if err != nil {
		return grant.Terms{}, err
	}
	terms := r.Terms
	if primary != terms.Address {
		fmt.Fprintln(i.Out, i.Lang.Tf("%s is another address of %s: the grant is written for %s", terms.Address, primary, primary))
	}
	terms.Account, terms.Address = id, primary
	terms.Credential = i.Credential
	if err := i.Free(primary, id, terms.Name); err != nil {
		return grant.Terms{}, err
	}
	mb, err := i.Core.Open(ctx, session, id)
	if err != nil {
		return grant.Terms{}, i18n.Errorf("opening the mailbox: %w", err)
	}
	return i.resolve(ctx, mb, terms, r)
}

// resolve seals the account's password change date in the terms, and turns the request's folders and
// label into the account's identifiers, mb being the account's mailbox: whichever core it is in.
func (i *Issuer) resolve(ctx context.Context, mb Mailbox, terms grant.Terms, r *Request) (grant.Terms, error) {
	primary := terms.Address
	// The date of the last password change is sealed as the account gives it, and each login of
	// the grant compares it: none given, none sealed; a form the grant cannot seal, no grant.
	if d := mb.PasswordChanged(); d != "" && !grant.PasswordChangedKnown(d) {
		return grant.Terms{}, refused(ErrPasswordDate, i18n.Errorf("the date of the last password change of %s is in an unexpected form: "+
			"change the account's password, then start again", primary))
	}
	terms.PasswordChanged = mb.PasswordChanged()
	tree, err := mb.Folders(ctx)
	if err != nil {
		return grant.Terms{}, i18n.Errorf("folders: %w", err)
	}
	per := terms.Perimeter
	for _, l := range []struct {
		paths []string
		ids   *[]string
	}{{r.Folders, &per.Folders}, {r.Exclude, &per.Exclude}} {
		for _, path := range l.paths {
			id, err := folderID(tree, path)
			if err != nil {
				return grant.Terms{}, err
			}
			*l.ids = append(*l.ids, id)
		}
	}
	if r.Label != "" {
		id, found, err := mb.TagID(ctx, r.Label)
		switch {
		case errors.Is(err, core.ErrLabelNotSearchable):
			return grant.Terms{}, refused(core.ErrLabelNotSearchable, i18n.Errorf("the label \"%s\" has a name a search of the core cannot carry: rename it", r.Label))
		case err != nil:
			return grant.Terms{}, i18n.Errorf("labels: %w", err)
		case !found:
			return grant.Terms{}, refused(ErrLabelNotFound, i18n.Errorf("%s has no label \"%s\" (case matters): no grant on a missing label", primary, r.Label))
		}
		per.TagID = id
	}
	res := per.Resolve(tree, i.Now())
	for n, id := range per.Folders {
		if !res.Folder(id) {
			return grant.Terms{}, refused(ErrFolderOutside, i18n.Errorf("the folder \"%s\" is in no perimeter: trash, junk, "+
				"another account's share, folder without mail, or excluded", r.Folders[n]))
		}
	}
	if res.Empty() {
		return grant.Terms{}, refused(ErrPerimeterEmpty, i18n.New("the perimeter leaves no folder of mail"))
	}
	terms.Perimeter = per
	if err := terms.Validate(); err != nil {
		return grant.Terms{}, err
	}
	return terms, nil
}

// folderID finds a folder by its path, as the account names it.
func folderID(tree []core.Folder, path string) (string, error) {
	var ids []string
	for _, f := range tree {
		if f.Path == path {
			ids = append(ids, f.ID)
		}
	}
	switch len(ids) {
	case 0:
		return "", refused(ErrFolderNotFound, i18n.Errorf("no folder \"%s\" (case matters; Inbox/Projects for a subfolder)", path))
	case 1:
		return ids[0], nil
	}
	return "", refused(ErrFolderNotFound, i18n.Errorf("several folders \"%s\"", path))
}

// policy checks, before the application password is created, that the policy of the account's
// domain lets the grant be made: its shares offered, its lifetime within the ceiling, counted from
// now. Create checks it again as it writes.
func (i *Issuer) policy(terms grant.Terms, life time.Duration) error {
	d, err := i.Store.DoorFor(terms.Account)
	if err != nil {
		return i18n.Errorf("door unreadable: %w", err)
	}
	if !d.OpensFor(terms.Account, terms.Address) {
		return refused(grant.ErrDoorClosed, i18n.Errorf("the door closed for %s during the command", terms.Address))
	}
	now := i.Now().UTC().Truncate(time.Second)
	switch err := d.Allows(&grant.Grant{Terms: terms, Expires: now.Add(life), PeriodStart: now}); {
	case errors.Is(err, grant.ErrSharesForbidden):
		return refused(grant.ErrSharesForbidden, i18n.Errorf("the domain of %s does not offer shares", terms.Address))
	case errors.Is(err, grant.ErrOverCeiling):
		return refused(grant.ErrOverCeiling, i18n.Errorf("the duration is over the ceiling of the domain of %s", terms.Address))
	}
	return nil
}

// Free checks the door is open for the account, and that it has no grant of that name: before
// anything is asked of Zimbra, by the address asked, then again once the account is known by its
// identifier and its own address. An unreadable file in the store could be a grant of that name:
// no grant is written until the administrator has looked.
func (i *Issuer) Free(address, account, name string) error {
	d, err := i.Store.Door()
	if err != nil {
		return i18n.Errorf("door unreadable: %w", err)
	}
	if !d.OpensFor(account, address) {
		return refused(grant.ErrDoorClosed, i18n.Errorf("the door is closed for %s: its domain is opened by mcp open --domain, then its user turns MCP on in their preferences", address))
	}
	return i.nameFree(address, account, name)
}

// nameFree checks that the account has no grant of that name, by its address or by its identifier
// ("": by its address alone).
func (i *Issuer) nameFree(address, account, name string) error {
	all, problems, err := i.Store.List()
	if err != nil {
		return err
	}
	if len(problems) > 0 {
		return refused(ErrUnreadable, i18n.Errorf("the state directory has %d unreadable file(s): mcp list, then mcp revoke", len(problems)))
	}
	for _, o := range all {
		if o.Name == name && (o.Address == address || account != "" && o.Account == account) {
			return refused(grant.ErrNameTaken, i18n.Errorf("%s already has a grant \"%s\" (%s): mcp revoke --id %s first, or another name", o.Address, name, o.ID, o.ID))
		}
	}
	return nil
}

// prove logs in on the authentication port with the new application password, as the gateway will,
// and checks the token opens this account, with the password change date the terms seal.
func (i *Issuer) prove(ctx context.Context, terms grant.Terms, password []byte) error {
	var token string
	var err error
	if terms.UsesSecret() || terms.OnCore() {
		token, err = i.Core.LoginSecret(ctx, terms.Address, terms.AppPasswordName(), password)
	} else {
		token, err = i.Core.Login(ctx, terms.Address, password)
	}
	if err != nil {
		return i18n.Errorf("the access's credential does not open on the authentication port: %w", err)
	}
	defer i.Core.Logout(context.WithoutCancel(ctx), token)
	mb, err := i.Core.Open(ctx, token, terms.Account)
	if err != nil {
		return i18n.Errorf("the authentication port's token does not open the mailbox: %w", err)
	}
	if mb.PasswordChanged() != terms.PasswordChanged { // none sealed and a date read: changed as well
		return i18n.Errorf("the password of %s changed during the command: start again", terms.Address)
	}
	return nil
}

// leftBehind looks for the application password a creation that failed may have made all the same:
// its answer lost, or the command interrupted while Zimbra wrote it. The name is the grant's, which
// no grant holds: Free said so, and an earlier one was revoked just before. Nothing says the one
// found is this request's: a fresh one may be another's, and is left, said; an older one is revoked.
func (i *Issuer) leftBehind(ctx context.Context, session, name string) {
	found, there, err := i.find(ctx, session, name)
	switch {
	case err != nil:
		fmt.Fprintln(i.ErrOut, i.Lang.Tf("\"%s\" may have been created: see the account's list of application passwords (%v)", name, err))
	case there && i.fresh(found):
		fmt.Fprintln(i.ErrOut, i.Lang.Tf("\"%s\" may have been created, and is not removed: it may be another request's.", name)+
			" "+goesByItself(i.Lang))
	case there:
		i.revokeAppPassword(ctx, session, name)
	}
}

// goesByItself is what becomes of an application password of the gateway's that no grant holds,
// left in the account: the next request of its name, or the next visit of the user's security
// settings in the webmail, removes it once Fresh is past.
func goesByItself(l *i18n.Lang) string {
	return l.T("Unusable, since nobody has its value, it will be removed by itself, after ten minutes, by a next request " +
		"of this name or at a next visit of Settings › Security in the webmail")
}

// credentials lists what the account holds under the names of the gateway's grants: its
// application passwords, or its MCP secrets, according to Credential. The session is in ctx.
func (i *Issuer) credentials(ctx context.Context) ([]mail.AppPassword, error) {
	if i.Credential != grant.CredentialSecret {
		return i.User.AppPasswords(ctx)
	}
	secrets, err := i.User.McpSecrets(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]mail.AppPassword, 0, len(secrets))
	for _, s := range secrets {
		out = append(out, mail.AppPassword{Name: s.Name, Created: s.Created, LastUsed: s.LastUsed})
	}
	return out, nil
}

// UsesSecret says whether the grants this issuer writes hold an MCP secret.
func (i *Issuer) UsesSecret() bool { return i.Credential == grant.CredentialSecret }

// createCredential makes the application password or the MCP secret of the name, and gives its
// value, once.
func (i *Issuer) createCredential(ctx context.Context, name string) (string, error) {
	if i.Credential == grant.CredentialSecret {
		return i.User.CreateMcpSecret(ctx, name)
	}
	return i.User.CreateAppPassword(ctx, name)
}

// revokeCredential removes the application password or the MCP secret of the name.
func (i *Issuer) revokeCredential(ctx context.Context, name string) error {
	if i.Credential == grant.CredentialSecret {
		_, err := i.User.RevokeMcpSecret(ctx, name)
		return err
	}
	return i.User.RevokeAppPassword(ctx, name)
}

// fresh says whether an application password may be another request's, in the middle of its
// writing: created less than Fresh ago, or at a date that cannot be read or is still to come (its
// age is then below zero, and so below Fresh).
func (i *Issuer) fresh(a mail.AppPassword) bool {
	return a.Created.UnixMilli() <= 0 || i.Now().Sub(a.Created) < Fresh
}

// Listed says whether the account lists that application password, in a call of its own that a
// signal does not cut: the call before it may have failed after Zimbra did the work.
func (i *Issuer) Listed(ctx context.Context, session, name string) (bool, error) {
	_, there, err := i.find(ctx, session, name)
	return there, err
}

// find reads that application password in the account's list, as Listed does.
func (i *Issuer) find(ctx context.Context, session, name string) (mail.AppPassword, bool, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), CleanupTime)
	defer cancel()
	list, err := i.credentials(mail.WithToken(ctx, session))
	if err != nil {
		return mail.AppPassword{}, false, err
	}
	n := slices.IndexFunc(list, func(a mail.AppPassword) bool { return a.Name == name })
	if n < 0 {
		return mail.AppPassword{}, false, nil
	}
	return list[n], true, nil
}

// revokeAppPassword revokes an application password the issuer created, in a call of its own that a
// signal does not cut, and says whether it did.
func (i *Issuer) revokeAppPassword(ctx context.Context, session, name string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), CleanupTime)
	defer cancel()
	if err := i.revokeCredential(mail.WithToken(ctx, session), name); err != nil {
		fmt.Fprintln(i.ErrOut, i.Lang.Tf("\"%s\" could not be removed from the account (%v).", name, err)+" "+goesByItself(i.Lang))
		return
	}
	fmt.Fprintln(i.ErrOut, i.Lang.Tf("\"%s\" is removed from the account", name))
}
