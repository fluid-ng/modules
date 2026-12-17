// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	netmail "net/mail"
	"regexp"
	"slices"
	"strings"
)

// SenderLists are the senders blocked and allowed, Classic's « Options Spam »: the server's filter
// (amavis, amavisBlacklistSender and amavisWhitelistSender) sends a blocked sender's mail to the
// junk, and lets an allowed one's through. MaxBlocked and MaxAllowed are the server's limits
// (zimbraMailBlacklistMaxNumEntries, zimbraMailWhitelistMaxNumEntries); 0 turns a list off.
type SenderLists struct {
	Blocked, Allowed       []string
	MaxBlocked, MaxAllowed int
}

// SenderListMax is the server's limit when it says none: its default.
const SenderListMax = 100

// senderDomain is a domain as Classic accepts it (ZmWhiteBlackList.validDomain): @exemple.fr,
// @.exemple.fr (and its sub-domains), @. (everyone), exemple.fr, @[192.0.2.1], @[IPv6:…].
var senderDomain = regexp.MustCompile(`(?i)(^@(\.?[a-z\-0-9]+)+$)|(^@\.$)|(^[a-z\-0-9]+(\.[a-z\-0-9]+)*$)|(^@\[([0-9]{1,3}\.){3}[0-9]{1,3}\]$)|(^@\[IPv6:[a-z0-9:]+\]$)`)

// ValidSenderEntry says whether an entry reads as Classic reads it: an address when it has an @
// after its first character, a domain otherwise.
func ValidSenderEntry(s string) bool {
	if strings.Index(s, "@") > 0 {
		a, err := netmail.ParseAddress(s)
		return err == nil && a.Address == s
	}
	return senderDomain.MatchString(s)
}

// ReadSenderEntries reads what was typed: entries apart by commas, semicolons or spaces, as
// Classic splits them. It gives those that read, once each, and those that do not.
func ReadSenderEntries(v string) (entries, invalid []string) {
	for _, e := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r' }) {
		switch {
		case !ValidSenderEntry(e):
			invalid = append(invalid, e)
		case !HasSenderEntry(entries, e):
			entries = append(entries, e)
		}
	}
	return entries, invalid
}

// HasSenderEntry says whether the list holds the entry, regardless of case: amavis compares them
// so.
func HasSenderEntry(list []string, e string) bool {
	return slices.ContainsFunc(list, func(x string) bool { return strings.EqualFold(x, e) })
}
