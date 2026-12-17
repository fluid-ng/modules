// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// CalendarRights reads who may see the account's free and busy times and invite it, as Classic's
// ZmAccessControlList.load: GetRights for both rights, an ace per right and grantee (gt; d, its
// address or domain; deny for a denial).
func (s *Store) CalendarRights(ctx context.Context) ([]mail.ACE, error) {
	var rep struct {
		ACE []struct {
			Right string `json:"right"`
			GT    string `json:"gt"`
			D     string `json:"d"`
			Deny  flag   `json:"deny"`
		} `json:"ace"`
	}
	var asked []any
	for _, r := range mail.RightsCalendar {
		asked = append(asked, map[string]any{"right": r})
	}
	if err := s.call(ctx, "GetRights", map[string]any{"_jsns": nsAccount, "ace": asked}, &rep); err != nil {
		return nil, err
	}
	var out []mail.ACE
	for _, a := range rep.ACE {
		if slices.Contains(mail.RightsCalendar, a.Right) {
			out = append(out, mail.ACE{Right: a.Right, Type: a.GT, Grantee: a.D, Deny: bool(a.Deny)})
		}
	}
	return out, nil
}

// WriteRights grants, then revokes: in between, the account is never more open than before or
// after, where the other order would fall back on the server's default, everyone. Only the
// calendar's rights are written. An unknown grantee is named as such when granted, the addresses
// typed; a revoke that fails is a failure like another.
func (s *Store) WriteRights(ctx context.Context, grant, revoke []mail.ACE) error {
	for _, l := range [][]mail.ACE{grant, revoke} {
		for _, a := range l {
			if !slices.Contains(mail.RightsCalendar, a.Right) {
				return fmt.Errorf("right %q outside the calendar", a.Right)
			}
		}
	}
	if len(grant) > 0 {
		if err := s.grantRights(ctx, grant); err != nil {
			return err
		}
	}
	if len(revoke) > 0 {
		return s.call(ctx, "RevokeRights", map[string]any{"_jsns": nsAccount, "ace": acesWritten(revoke)}, nil)
	}
	return nil
}

// grantRights grants in one request. The form names accounts and lists alike, written as accounts
// (usr), as Classic does for an address not among its groups; when the server knows no such
// account, each one named is granted alone, as an account, else as a list (grp), then the rest. An
// address that is neither is ErrNoSuchAccount.
func (s *Store) grantRights(ctx context.Context, grant []mail.ACE) error {
	one := func(l ...mail.ACE) error {
		return s.call(ctx, "GrantRights", map[string]any{"_jsns": nsAccount, "ace": acesWritten(l)}, nil)
	}
	err := noSuchAccount(one(grant...))
	if !errors.Is(err, mail.ErrNoSuchAccount) {
		return err
	}
	var rest []mail.ACE
	for _, a := range grant {
		if a.Type != mail.GranteeUser {
			rest = append(rest, a)
			continue
		}
		if err := noSuchAccount(one(a)); !errors.Is(err, mail.ErrNoSuchAccount) {
			if err != nil {
				return err
			}
			continue
		}
		a.Type = mail.GranteeGroup
		if err := one(a); err != nil {
			if f := (*Fault)(nil); errors.As(err, &f) && strings.HasPrefix(f.Code, "account.NO_SUCH_") {
				return mail.ErrNoSuchAccount
			}
			return err
		}
	}
	if len(rest) == 0 {
		return nil
	}
	return one(rest...)
}

func acesWritten(l []mail.ACE) []any {
	var out []any
	for _, a := range l {
		ace := map[string]any{"right": a.Right, "gt": a.Type}
		if a.Grantee != "" {
			ace["d"] = a.Grantee
		}
		if a.Deny {
			ace["deny"] = 1
		}
		out = append(out, ace)
	}
	return out
}
