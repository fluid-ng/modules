// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import (
	"fmt"
	"regexp"
)

// DNSNamePattern is the rule of the console's commercial flow for a name of a certificate: a host
// name of two labels or more, lower case, without a wildcard (HTTP-01 validates none); the last
// label begins with a letter, which no address does. The console's copy is tested against it.
const DNSNamePattern = `^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`

// MaxNames is Let's Encrypt's limit of names in a certificate.
const MaxNames = 100

var dnsName = regexp.MustCompile(DNSNamePattern)

// CheckNames: one name at least, MaxNames at most, each a DNS name of 253 characters at most, none
// twice.
func CheckNames(names []string) error {
	switch {
	case len(names) == 0:
		return &Refusal{Message: "No name."}
	case len(names) > MaxNames:
		return &Refusal{Message: fmt.Sprintf("More than %d names: Let's Encrypt does not put so many in a certificate.", MaxNames)}
	}
	seen := make(map[string]bool, len(names))
	for _, n := range names {
		if len(n) > 253 || !dnsName.MatchString(n) {
			return &Refusal{Message: fmt.Sprintf("\"%.80s\" is not a lowercase DNS name, without a wildcard.", n)}
		}
		if seen[n] {
			return &Refusal{Message: fmt.Sprintf("\"%s\" is given twice.", n)}
		}
		seen[n] = true
	}
	return nil
}
