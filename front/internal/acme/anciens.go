// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"fmt"
	"io"
	"os"
)

// The places before the renaming to Fluid-NG. A default place is the new one; while it is absent and the former one
// is there, the former one serves and a line says so: a fallback must not hide a migration that did not happen. For
// the agent's journal, that is what keeps the chain: while the journal of before exists and the new one does not,
// the former one serves and the chain goes on in it ; no new chain is born beside it.
const (
	FormerConfigPath  = "/etc/zcs-ng-admin/acme.conf"
	FormerJournalPath = "/var/log/zcs-ng/admin-acme/acme.jsonl"
)

// PlaceOf is the place to use: the new one when it exists, else the former one when that exists, else the new one,
// which the agent may then create. log receives the line of a fallback (the agent's error output, so its journal).
func PlaceOf(what, now, former string, log io.Writer) string {
	if _, err := os.Lstat(now); err == nil {
		return now
	}
	if _, err := os.Lstat(former); err == nil {
		fmt.Fprintf(log, "fluid-ng-admin-acme: %s: %s does not exist, the former place %s is used; the migration did not happen\n", what, now, former)
		return former
	}
	return now
}
