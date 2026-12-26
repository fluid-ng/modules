// SPDX-License-Identifier: AGPL-3.0-or-later

package lecture

import (
	"regexp"
	"strings"
)

// mailAddress is an address a link's text shows.
var mailAddress = regexp.MustCompile(`[^\s@<>()"',;:]+@[^\s@<>()"',;:]+\.[^\s@<>()"',;:]+`)

// mailbox is the address of a mail link, read strictly. The sender writes it and the reader does
// not see it: anything else than a plain address (spaces, escapes, words) is not passed on.
var mailbox = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,64}@[A-Za-z0-9-]{1,63}(\.[A-Za-z0-9-]{1,63})+$`)

// MailKind says what a mail link is, as the text it carries reads against the address it writes to.
type MailKind int

const (
	NotMail    MailKind = iota // not a mailto link
	MailSilent                 // no address, or the text shows it: nothing to say
	MailOther                  // the text shows an address, the message would go to another
	MailPlain                  // the text shows no address; the link writes to a plain address
	MailOpaque                 // the text shows no address; the link writes to something that is not a plain address
)

// MailVerdict is MailLink's answer. Written is the address the text shows (MailOther). Site is the
// site the message goes to, when the address is plain; for MailOther it is empty when that site is
// the one of the address the text shows, or when the address is not plain. Address is the
// address the link writes to, as the sender wrote it, and is to be shown only when Plain: any
// other text comes from the sender and may hide or reverse what the reader sees. It is never for
// the model.
type MailVerdict struct {
	Kind    MailKind
	Written string
	Site    string
	Address string
	Plain   bool // Address is a plain address: letters, digits and a few signs, nothing else
}

// MailLink judges a link of that text, toward href, when href is a mailto. It is the single rule
// the reading pane and the gateway's text share.
func MailLink(shown, href string) MailVerdict {
	href = strings.TrimSpace(href)
	if _, ok := strings.CutPrefix(strings.ToLower(href), "mailto:"); !ok {
		return MailVerdict{}
	}
	addr, _, _ := strings.Cut(href[len("mailto:"):], "?")
	addr = strings.TrimSpace(addr)
	plain := mailbox.MatchString(addr) && len(addr) <= 254
	v := MailVerdict{Address: addr, Plain: plain}
	if plain {
		v.Site = mailSite(addr)
	}
	written := mailAddress.FindString(shown)
	switch {
	case addr == "" || plain && strings.Contains(strings.ToLower(shown), strings.ToLower(addr)):
		v.Kind, v.Site = MailSilent, ""
	case written != "":
		v.Kind, v.Written = MailOther, written
		if !plain || mailSite(addr) == mailSite(written) {
			v.Site = ""
		}
	case plain:
		v.Kind = MailPlain
	default:
		v.Kind = MailOpaque
	}
	return v
}

// mailSite is the site of an address: the registrable domain of what follows its last @.
func mailSite(addr string) string {
	return site(strings.ToLower(addr[strings.LastIndexByte(addr, '@')+1:]))
}
