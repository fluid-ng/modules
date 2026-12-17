// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

// The webmail an account opens after login: this one, the default, or Classic, kept beside.
const (
	ClientNew     = "ng"
	ClientClassic = "classique"
)

// ClientOf reads a choice; anything else is no choice.
func ClientOf(v string) string {
	if v == ClientNew || v == ClientClassic {
		return v
	}
	return ""
}
