// Copyright (C) 2026 Christophe BAILLON <cb@eyona.com> and <dev@fluid-ng.com>
// SPDX-License-Identifier: AGPL-3.0-or-later

package lecture

import (
	"regexp"
	"strings"
	"unicode"
)

// A calling link written by the sender is kept, in a strict form: digits, a leading « + », and the
// visual separators of RFC 3966 (- . ( )). The RFC allows more, and this is refused on purpose:
// « * » and « # » make service codes (call forwarding, supplementary services) that one tap would
// dial; a parameter (;ext=, ;phone-context=) or a percent escape changes what is dialled without
// showing it. A refused link leaves its text, without a link.
const telForm = `tel:\+?[().\-]*[0-9][0-9().\-]*$`

var (
	// A number as a text shows it: digits and what separates them, a space included.
	shownNumber = regexp.MustCompile(`\+?\(?[0-9](?:[0-9()\p{Zs}.\-\p{Pd}/]*[0-9])?`)
	wholeNumber = regexp.MustCompile(`^[0-9()+\p{Zs}.\-\p{Pd}/]+$`)
	// telWhole is a whole address in telForm.
	telWhole = regexp.MustCompile(`^(?i)` + telForm)
)

// minShown is how many digits make a number inside a longer text: below, it is a year, a price or
// a reference. A text that is nothing but a number counts from three digits (a short number).
const minShown = 7

// maxDialled bounds the number given back as dialled: E.164 stops at 15 digits.
const maxDialled = 20

// PhoneMisleading says whether a link of that text calls another number than its text shows. It
// gives the number shown and the number dialled. A text that shows no number says nothing; one
// that shows several is honest if one of them is the number dialled.
//
// href may be the sender's own (the gateway reads the mail as sent): only an address in telForm is
// judged, and the number dialled is given as digits and a « + », maxDialled of them at most.
func PhoneMisleading(text, href string) (shown, real string, ok bool) {
	href = strings.TrimSpace(href)
	if !telWhole.MatchString(href) {
		return "", "", false
	}
	dialled, plus := digitsOf(href), ""
	if strings.HasPrefix(href[len("tel:"):], "+") {
		plus = "+"
	}
	// Format characters cut a number without showing; full-width digits read as digits.
	text = strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Cf, r):
			return -1
		case r >= '０' && r <= '９':
			return '0' + r - '０'
		case r == '＋':
			return '+'
		}
		return r
	}, text))
	text = dateDigits.ReplaceAllString(text, " ")
	least := minShown
	if wholeNumber.MatchString(strings.TrimSpace(text)) {
		least = 3
	}
	for _, n := range shownNumber.FindAllString(text, -1) {
		digits := digitsOf(strings.Replace(n, "(0)", "", 1))
		if len(digits) < least {
			continue
		}
		if sameNumber(n, digits, plus, dialled) {
			return "", "", false
		}
		if shown == "" {
			shown = strings.TrimSpace(n)
		}
	}
	if shown == "" {
		return "", "", false
	}
	if len(dialled) > maxDialled {
		dialled = dialled[:maxDialled] + "…"
	}
	return shown, plus + dialled, true
}

func digitsOf(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// sameNumber compares two numbers, one of which may be written with its country (« + » or « 00 »)
// and the other as dialled within it, with or without its leading 0.
func sameNumber(shown, s, real, d string) bool {
	sInt, dInt := strings.HasPrefix(shown, "+"), strings.HasPrefix(real, "+")
	if !sInt && strings.HasPrefix(s, "00") {
		s, sInt = s[2:], true
	}
	if !dInt && strings.HasPrefix(d, "00") {
		d, dInt = d[2:], true
	}
	if s == d {
		return true
	}
	if sInt == dInt {
		return false
	}
	if sInt {
		s, d = d, s
	}
	// s is national, d has its country code, of one to three digits.
	s = strings.TrimPrefix(s, "0")
	code := len(d) - len(s)
	return len(s) >= minShown && code >= 1 && code <= 3 && strings.HasSuffix(d, s)
}
