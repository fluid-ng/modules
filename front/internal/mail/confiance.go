// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"strings"

	"golang.org/x/net/idna"
)

// lookupProfile is the profile the sources that keep the trusted list use for a domain: UTS #46 for lookup, the lengths of DNS checked.
var lookupProfile = idna.New(idna.MapForLookup(), idna.BidiRule(), idna.VerifyDNSLength(true))

// trustedForm writes an address or a domain as a source keeps it in its trusted list: the part before the @ in lower case, the domain as
// A-labels. What cannot be written so is only put in lower case.
func trustedForm(s string) string {
	s = strings.TrimPrefix(s, "@")
	local, domain, hasAt := "", s, false
	if i := strings.LastIndexByte(s, '@'); i >= 0 {
		local, domain, hasAt = strings.ToLower(s[:i]), s[i+1:], true
	}
	if a, err := lookupProfile.ToASCII(domain); err == nil && a != "" {
		domain = a
	}
	domain = strings.ToLower(domain)
	if hasAt {
		return local + "@" + domain
	}
	return domain
}

// IsTrusted says whether an address appears in a trusted list, directly or through its domain. The two are compared as the list keeps
// them: a domain written with accents and its A-label are the same.
func IsTrusted(list []string, email string) bool {
	_, domain, _ := strings.Cut(email, "@")
	var whole, dom string
	for _, e := range list {
		e = strings.TrimPrefix(e, "@")
		if strings.EqualFold(e, email) || (domain != "" && strings.EqualFold(e, domain)) {
			return true
		}
		if whole == "" {
			whole, dom = trustedForm(email), ""
			if domain != "" {
				dom = trustedForm(domain)
			}
		}
		if n := trustedForm(e); n == whole || (dom != "" && n == dom) {
			return true
		}
	}
	return false
}

// TrustedShown writes an entry of the trusted list as a person reads it: its domain with its accents.
func TrustedShown(entry string) string {
	local, domain, hasAt := "", entry, false
	if i := strings.LastIndexByte(entry, '@'); i >= 0 {
		local, domain, hasAt = entry[:i+1], entry[i+1:], true
	}
	if u, err := idna.Display.ToUnicode(domain); err == nil && u != "" {
		domain = u
	}
	if hasAt {
		return local + domain
	}
	return domain
}
