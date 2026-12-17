// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// What belongs to the account of the token goes by the identifiers of the core. What belongs to an account that shares
// with it (RFC 9670, 1.4) goes by « account:identifier »: the front's pages and links carry one string for a folder, a
// conversation or a message, and the core asks for the account of each call.
const idSep = ":"

// joinID is the front's identifier of an object of an account: the core's own for the token's account (acct ""), and
// « account:identifier » for a shared one.
func joinID(acct, id string) string {
	if acct == "" {
		return id
	}
	return acct + idSep + id
}

// splitID is the account and the core's identifier of a front identifier: acct is "" for the token's account.
func splitID(id string) (acct, raw string) {
	if a, r, ok := strings.Cut(id, idSep); ok && a != "" && r != "" {
		return a, r
	}
	return "", id
}

// sharedAccounts lists the accounts of the session other than the token's own that hold mail, by their name then their
// identifier.
func (j *jmapSession) sharedAccounts() []string {
	var out []string
	for id, a := range j.Accounts {
		if id == j.mailAccount() || a.IsPersonal {
			continue
		}
		if a.Capabilities != nil {
			if _, ok := a.Capabilities[capMail]; !ok {
				continue
			}
		}
		out = append(out, id)
	}
	slices.SortFunc(out, func(a, b string) int {
		if c := strings.Compare(mail.Fold(j.Accounts[a].Name), mail.Fold(j.Accounts[b].Name)); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	return out
}

// accountOf is the account a front identifier says: the token's, or one the session lists as sharing. A shared account
// the session does not list is not found, as the core would say.
func (j *jmapSession) accountOf(front string) (acct, raw string, err error) {
	acct, raw = splitID(front)
	if acct == "" {
		return "", raw, nil
	}
	if !slices.Contains(j.sharedAccounts(), acct) {
		return "", "", mail.ErrNotFound
	}
	return acct, raw, nil
}

// coreAccount is the account to put in a call: the token's own for "", the shared one otherwise.
func (j *jmapSession) coreAccount(acct string) string {
	if acct == "" {
		return j.mailAccount()
	}
	return acct
}

// accountOf reads the session and says the account of a front identifier.
func (s *Store) accountOf(ctx context.Context, front string) (acct, raw string, err error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return "", "", err
	}
	return j.accountOf(front)
}

// coreAccount reads the session and gives the account to put in a call (see jmapSession.coreAccount).
func (s *Store) coreAccount(ctx context.Context, acct string) string {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return acct
	}
	return j.coreAccount(acct)
}
