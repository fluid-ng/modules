// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import "testing"

// A commit given at the build is the one the console shows; without it, the go command's record is asked, which a test
// binary built without a clean tree does not hold as a commit.
func TestTheCommitGivenAtTheBuildIsTheOneShown(t *testing.T) {
	const given = "0123456789abcdef0123456789abcdef01234567"
	old := commit
	t.Cleanup(func() { commit = old })
	commit = given
	if got := binaryCommit(); got != given {
		t.Errorf("binaryCommit() = %q, want the commit given at the build", got)
	}
	commit = ""
	if got := binaryCommit(); got != "" && len(got) < 7 {
		t.Errorf("binaryCommit() = %q, not a commit", got)
	}
}
