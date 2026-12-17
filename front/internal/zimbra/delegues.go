// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Delegates reads the rights to send the account gave, as Classic does (ZmAccountsPage._getGrants):
// GetRights for sendAs and sendOnBehalfOf, one ace per right and grantee (d, its address).
func (s *Store) Delegates(ctx context.Context) ([]mail.Delegate, error) {
	var rep struct {
		ACE []struct {
			D     string `json:"d"`
			Right string `json:"right"`
		} `json:"ace"`
	}
	if err := s.call(ctx, "GetRights", map[string]any{"_jsns": "urn:zimbraAccount", "ace": []any{
		map[string]any{"right": mail.RightSendAs}, map[string]any{"right": mail.RightSendOnBehalf}}}, &rep); err != nil {
		return nil, err
	}
	var out []mail.Delegate
	for _, a := range rep.ACE {
		if a.D == "" {
			continue
		}
		i := slices.IndexFunc(out, func(d mail.Delegate) bool { return strings.EqualFold(d.Address, a.D) })
		if i < 0 {
			out, i = append(out, mail.Delegate{Address: a.D}), len(out)
		}
		switch a.Right {
		case mail.RightSendAs:
			out[i].As = true
		case mail.RightSendOnBehalf:
			out[i].OnBehalf = true
		}
	}
	slices.SortFunc(out, func(a, b mail.Delegate) int {
		return strings.Compare(strings.ToLower(a.Address), strings.ToLower(b.Address))
	})
	return out, nil
}

// GrantSend gives the rights, as Classic does: a user grantee (gt=usr) by its address; the server
// takes a distribution list's address as the list.
func (s *Store) GrantSend(ctx context.Context, d mail.Delegate) error {
	return noSuchAccount(s.call(ctx, "GrantRights", map[string]any{"_jsns": "urn:zimbraAccount", "ace": acesOf(d)}, nil))
}

// RevokeSend takes them back.
func (s *Store) RevokeSend(ctx context.Context, d mail.Delegate) error {
	return noSuchAccount(s.call(ctx, "RevokeRights", map[string]any{"_jsns": "urn:zimbraAccount", "ace": acesOf(d)}, nil))
}

func acesOf(d mail.Delegate) []any {
	var out []any
	if d.As {
		out = append(out, map[string]any{"gt": "usr", "d": d.Address, "right": mail.RightSendAs})
	}
	if d.OnBehalf {
		out = append(out, map[string]any{"gt": "usr", "d": d.Address, "right": mail.RightSendOnBehalf})
	}
	return out
}

// noSuchAccount names the server's refusal of an unknown grantee (account.NO_SUCH_ACCOUNT).
func noSuchAccount(err error) error {
	if f := (*Fault)(nil); errors.As(err, &f) && f.Code == "account.NO_SUCH_ACCOUNT" {
		return mail.ErrNoSuchAccount
	}
	return err
}
