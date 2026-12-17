// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// EmlName is the name of a message attached whole: its subject, without what a file name cannot
// carry, then .eml.
func EmlName(subject string) string {
	name := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, r) || r < ' ' {
			return '-'
		}
		return r
	}, strings.TrimSpace(subject))
	for utf8.RuneCountInString(name) > 80 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	if name = strings.TrimSpace(name); name == "" {
		name = "message"
	}
	return name + ".eml"
}

// Attached is a message attached to another, a message/rfc822 part (a mail forwarded as an attachment),
// as the reading shows it under the body of the message that carries it.
type Attached struct {
	Part    string   // its part in the carrying message
	Name    string   // its name among the attachments, ending in .eml
	Message *Message // nil: not shown, Reason says why
	Reason  string
}

// attachedPart is a MIME part number as Zimbra writes it: whole numbers from 1, joined by dots. It
// is bounded: an address may carry any.
var attachedPart = regexp.MustCompile(`^[1-9][0-9]{0,3}(\.[1-9][0-9]{0,3}){0,15}$`)

// ValidPart says whether part is a MIME part number, to check before asking the server for it.
func ValidPart(part string) bool { return attachedPart.MatchString(part) }
