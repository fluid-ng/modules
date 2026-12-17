// SPDX-License-Identifier: AGPL-3.0-or-later

package i18n

import (
	"strconv"
	"strings"
)

// The units of a size, in a language: English writes B, KB, MB and GB, French o, Ko, Mo and Go. The
// number is the caller's, with the rounding it chose; only the unit and the decimal separator are the
// language's.

// Decimal writes f with one decimal, and the separator the language uses.
func (l *Lang) Decimal(f float64) string {
	return strings.Replace(strconv.FormatFloat(f, 'f', 1, 64), ".", l.T(".|decimal separator"), 1)
}

// B is n bytes.
func (l *Lang) B(n int64) string { return l.Tf("%d B", n) }

// KB is n kilobytes.
func (l *Lang) KB(n int64) string { return l.Tf("%d KB", n) }

// MB is a number of megabytes, written by the caller (an integer, or Decimal).
func (l *Lang) MB(number string) string { return l.Tf("%s MB", number) }

// GB is a number of gigabytes, written by the caller.
func (l *Lang) GB(number string) string { return l.Tf("%s GB", number) }
