// SPDX-License-Identifier: AGPL-3.0-or-later

package lecture

import (
	"regexp"

	"github.com/microcosm-cc/bluemonday"
)

// docSource is a doc: address as a signature keeps it.
var docSource = regexp.MustCompile(`^doc:[^\x00-\x1f"'<>\\]{1,500}$`)

// signaturePolicy is the policy of the account's signatures: remote images allowed, as the account
// writes them, and Classic's doc: addresses.
func signaturePolicy() *bluemonday.Policy {
	p := basePolicy(true, allowedStyles)
	p.AllowAttrs("dfsrc").Matching(docSource).OnElements("img")
	return p
}
