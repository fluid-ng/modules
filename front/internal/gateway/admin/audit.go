// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"strings"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/wire"
)

// WhyEnglish is a revocation's reason as the audit log writes it.
func WhyEnglish(why grant.Revocation) string {
	switch why {
	case grant.RevokedDomainClosed:
		return "domain closed"
	case grant.RevokedAccountClosed:
		return "account closed"
	case grant.RevokedDeactivated:
		return "MCP deactivated"
	case grant.RevokedDomainPolicy:
		return "the domain no longer offers shares"
	}
	return string(why)
}

// RevokedEvents are the audit lines of the grants closures revoked, one per grant, with its reason: the lines of the command
// line and of the administration socket are the same.
func RevokedEvents(closures []grant.Closure) []audit.Event {
	var lines []audit.Event
	for _, c := range closures {
		for _, g := range c.Revoked {
			lines = append(lines, audit.Event{Action: audit.ActionRevoke, Account: &audit.Account{ID: g.Account, Address: g.Address},
				Grant: &audit.Grant{ID: g.ID, Name: g.Name}, Result: audit.ResultOK, Code: string(c.Why),
				Detail: "file removed, " + WhyEnglish(c.Why) + "; \"" + g.AppPasswordName() + "\" (" + CredentialKind(g) + ") stays in the account"})
		}
	}
	return lines
}

// DroppedText names, for the line of the change that rewrites it, the accounts a door of the first format opened one by one, which no
// longer open: once rewritten, the door no longer has them. Each is by its address, and its identifier when it has one. The command
// line and the administration socket write the same words.
func DroppedText(before grant.Door) string {
	if len(before.Dropped) == 0 {
		return ""
	}
	var names []string
	for _, a := range before.Dropped {
		if a.ID == "" {
			names = append(names, a.Address)
			continue
		}
		names = append(names, a.Address+" [account "+a.ID+"]")
	}
	return "; first-format door rewritten, opened one by one and no longer open: " + strings.Join(names, ", ")
}

// CredentialKind is what the grant holds in its account, as the lines of a revocation say it and as the console is told: an application
// password, or an MCP secret.
func CredentialKind(g *grant.Grant) string {
	if g.UsesSecret() {
		return wire.CredentialMCP
	}
	return wire.CredentialAppPassword
}
