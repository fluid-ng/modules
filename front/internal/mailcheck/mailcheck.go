// SPDX-License-Identifier: AGPL-3.0-or-later

// Package mailcheck says in codes whether the mail of a domain will be well received: the DKIM key, SPF, DMARC
// and the reverse name of the server's addresses. The agent finds them in DNS (internal/maildns), the console
// puts them into words. It never decides anything: these are pieces of advice. It links the standard library
// only, since the console may link no DNS client.
package mailcheck

import (
	"regexp"
	"time"
)

// Timeout bounds the four checks together, at the agent.
const Timeout = 30 * time.Second

// The states of a check.
const (
	StateOK      = "ok"
	StateTodo    = "todo"
	StateUnknown = "unknown"
)

// The codes, which say why.
const (
	CodeOK         = "ok"
	CodeParent     = "parent"     // DMARC: the rule of a parent domain covers this one
	CodeNoKey      = "no-key"     // DKIM: the domain has no key
	CodeAbsent     = "absent"     // nothing published
	CodeSeveral    = "several"    // more than one record, where one alone counts
	CodeUnreadable = "unreadable" // a record that receivers cannot read
	CodeRevoked    = "revoked"    // DKIM: published with an empty key
	CodeOther      = "other"      // DKIM: another key; reverse: another name
	CodeNotCovered = "not-covered"
	CodeOpen       = "open"     // SPF: lets everybody send
	CodeTooMany    = "too-many" // SPF: more lookups than receivers accept
	CodeMacro      = "macro"    // SPF: cannot be judged without a message
	CodeSilent     = "silent"   // DNS did not answer
	CodeNoAddress  = "no-address"
)

// Check is one verdict.
type Check struct {
	State string `json:"state"`
	Code  string `json:"code"`
	// Address: the address it is about (SPF, reverse name).
	Address string `json:"address,omitempty"`
	// Found: what DNS gave, cut to what a page can show.
	Found []string `json:"found,omitempty"`
	// At: the domain whose rule applies (DMARC).
	At string `json:"at,omitempty"`
	// Internal: the public view did not answer, and the servers of the system did.
	Internal bool `json:"internal,omitempty"`
}

// Report is the four checks. SPF and the reverse name have one line per public address of the server,
// or a single one when there is none.
type Report struct {
	Server  string  `json:"server"`
	DKIM    Check   `json:"dkim"`
	SPF     []Check `json:"spf"`
	DMARC   Check   `json:"dmarc"`
	Reverse []Check `json:"reverse"`
}

var (
	nameRule     = regexp.MustCompile(`^([a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?\.)*[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?$`)
	domainRule   = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)
	selectorRule = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
)

// Name: a name DNS may be asked, in lower case and without its final dot.
func Name(s string) bool { return len(s) <= 253 && nameRule.MatchString(s) }

// Domain: a mail domain, of two labels or more.
func Domain(s string) bool { return len(s) <= 200 && domainRule.MatchString(s) }

// Selector: a DKIM selector of one label, as Zimbra's tool makes them.
func Selector(s string) bool { return selectorRule.MatchString(s) }
