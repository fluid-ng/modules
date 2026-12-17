// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import "strings"

// accents brings common accented letters back to their base letter, rune for rune: the
// folded text keeps the same number of runes as the original, which allows highlighting a
// match found in the folded text at the same position in the original.
var accents = strings.NewReplacer(
	"à", "a", "â", "a", "ä", "a", "á", "a", "ã", "a", "å", "a",
	"ç", "c", "é", "e", "è", "e", "ê", "e", "ë", "e",
	"î", "i", "ï", "i", "í", "i", "ì", "i", "ñ", "n",
	"ô", "o", "ö", "o", "ó", "o", "ò", "o", "õ", "o",
	"ù", "u", "û", "u", "ü", "u", "ú", "u", "ÿ", "y",
	"’", "'",
)

// Fold lowercases and removes accents, to compare regardless of case
// and accents (« Facture » finds « facturé »).
func Fold(s string) string {
	return accents.Replace(strings.ToLower(s))
}
