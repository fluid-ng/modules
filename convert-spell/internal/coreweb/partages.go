// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// capPrincipals is the capability of the principals (RFC 9670): whose account shares with the token's.
const capPrincipals = "urn:ietf:params:jmap:principals"

// ErrTooManyPrincipals is what the front says when the directory is longer than the core gives in one get: the shares
// that are not subscribed to cannot be listed from it.
var ErrTooManyPrincipals = i18n.New("the directory is too long to list the shares received")

// SharesReceived lists the folders other accounts share with this one, subscribed to or not: the principals of the
// directory say which account is whose (Principal.accounts gives an account that shares, even if the token is not
// subscribed to it), and each of those accounts says which folders the token sees there and whether it is subscribed.
func (s *Store) SharesReceived(ctx context.Context) ([]mail.ShareReceived, error) {
	return s.received(ctx, "")
}

// SharesOf lists what one account shares with this one; owner is the identifier of the account, as a share gives it. The
// directory is not read for it: the account's folders say what it shares, and the core answers accountNotFound for an
// account that shares nothing, which is a share not found.
func (s *Store) SharesOf(ctx context.Context, owner string) ([]mail.ShareReceived, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, err
	}
	if owner == "" || owner == j.mailAccount() {
		return nil, mail.ErrNotFound
	}
	// The owner is named as the session names it when it lists the account, otherwise by its identifier.
	o := shareOwner{acct: owner, name: j.Accounts[owner].Name, email: j.Accounts[owner].Name}
	out, err := s.sharesIn(ctx, []shareOwner{o}, true)
	return out, err
}

func (s *Store) received(ctx context.Context, only string) ([]mail.ShareReceived, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, err
	}
	if _, ok := j.Capabilities[capPrincipals]; !ok {
		return nil, mail.ErrNotOffered
	}
	_, rs, err := s.api(ctx, []string{capCore, capPrincipals}, call("Principal/get", map[string]any{
		"accountId": j.mailAccount(), "properties": []string{"name", "email", "accounts"}}, "p"))
	if err != nil {
		return nil, err
	}
	var principals struct {
		List []struct {
			ID       string                    `json:"id"`
			Name     string                    `json:"name"`
			Email    *string                   `json:"email"`
			Accounts map[string]map[string]any `json:"accounts"`
		} `json:"list"`
	}
	if err := decode(rs[0], "Principal/get", &principals); err != nil {
		if me := new(MethodError); errors.As(err, &me) && me.Type == "requestTooLarge" {
			return nil, ErrTooManyPrincipals
		}
		return nil, err
	}
	var owners []shareOwner
	for _, p := range principals.List {
		for acct := range p.Accounts {
			if acct == j.mailAccount() || (only != "" && acct != only) {
				continue
			}
			o := shareOwner{acct: acct, name: p.Name}
			if p.Email != nil {
				o.email = *p.Email
			}
			owners = append(owners, o)
		}
	}
	slices.SortFunc(owners, func(a, b shareOwner) int {
		if c := strings.Compare(mail.Fold(a.name), mail.Fold(b.name)); c != 0 {
			return c
		}
		return strings.Compare(a.acct, b.acct)
	})
	return s.sharesIn(ctx, owners, false)
}

// shareOwner is an account that shares with the token's, with the principal's name and address when the directory gave
// them.
type shareOwner struct{ acct, name, email string }

// sharesIn reads the folders the token sees in each account, subscribed to or not. When one account is asked for
// (strict), a refusal of the core is a share not found; otherwise an account that stopped sharing is left out.
func (s *Store) sharesIn(ctx context.Context, owners []shareOwner, strict bool) ([]mail.ShareReceived, error) {
	if len(owners) == 0 {
		return []mail.ShareReceived{}, nil
	}
	calls := make([]invocation, len(owners))
	for i, o := range owners {
		calls[i] = call("Mailbox/get", map[string]any{"accountId": o.acct,
			"properties": []string{"name", "parentId", "role", "sortOrder", "myRights", "isSubscribed"}}, "s"+strconv.Itoa(i))
	}
	rs, err := s.apiAll(ctx, []string{capCore, capMail}, calls...)
	if err != nil {
		return nil, err
	}
	out := []mail.ShareReceived{}
	for i, o := range owners {
		var got struct {
			List []coreMailbox `json:"list"`
		}
		if err := decode(rs[i], "Mailbox/get", &got); err != nil {
			if strict {
				if me := new(MethodError); errors.As(err, &me) && me.Type == "accountNotFound" {
					return nil, mail.ErrNotFound
				}
				return nil, err
			}
			continue // an account of the principal that holds no mail, or that stopped sharing: nothing to list
		}
		byID := map[string]coreMailbox{}
		for _, b := range got.List {
			byID[b.ID] = b
		}
		path := func(b coreMailbox) string {
			p := b.Name
			for depth := 0; b.ParentID != nil && depth < 32; depth++ {
				parent, ok := byID[*b.ParentID]
				if !ok {
					break
				}
				p, b = parent.Name+"/"+p, parent
			}
			return "/" + p
		}
		for _, b := range got.List {
			// A folder the token cannot read is no share to show.
			if !b.MyRights["mayReadItems"] {
				continue
			}
			out = append(out, mail.ShareReceived{Owner: o.email, NameOwner: o.name, IDOwner: o.acct, IDFolder: b.ID, Path: path(b),
				View: "message", Rights: rightsOf(b.MyRights), Mounted: b.IsSubscribed})
		}
	}
	return out, nil
}

// Mount subscribes to a shared folder: from then on the session lists its account, and the folder comes with the
// others (see sharedFolders).
func (s *Store) Mount(ctx context.Context, p mail.ShareReceived) error {
	j, t, err := s.jmapSession(ctx)
	if err != nil {
		return err
	}
	if p.IDOwner == "" || p.IDOwner == j.mailAccount() || p.IDFolder == "" {
		return mail.ErrNotFound
	}
	if p.Mounted {
		return mail.ErrExistsAlready
	}
	_, rs, err := s.api(ctx, []string{capCore, capMail}, call("Mailbox/set", map[string]any{"accountId": p.IDOwner,
		"update": map[string]any{p.IDFolder: map[string]any{"isSubscribed": true}}}, "m"))
	if err != nil {
		return err
	}
	var got struct {
		Updated    map[string]any `json:"updated"`
		NotUpdated map[string]struct {
			Type string `json:"type"`
		} `json:"notUpdated"`
	}
	if err := decode(rs[0], "Mailbox/set", &got); err != nil {
		if me := new(MethodError); errors.As(err, &me) && me.Type == "accountNotFound" {
			return mail.ErrNotFound
		}
		return err
	}
	if n, bad := got.NotUpdated[p.IDFolder]; bad {
		if n.Type == "notFound" {
			return mail.ErrNotFound
		}
		return mail.ErrRefused
	}
	s.forget(t) // the session lists the account now, and the folders are read again
	return nil
}
