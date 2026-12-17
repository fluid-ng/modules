// SPDX-License-Identifier: AGPL-3.0-or-later

package marque

import (
	"regexp"
	"runtime/debug"
)

// SourceAddress is where the source of Fluid-NG is published: the root of the public repository, which stays right
// whatever the layout inside it. The AGPL asks a server to offer its users the source it runs; the webmail and the
// console both show this address.
const SourceAddress = "https://github.com/fluid-ng/modules"

// CommitPattern is what a commit written in a page or in an address looks like: 7 to 64 hexadecimal digits, in lower
// case.
var CommitPattern = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// BuildCommit is the commit the go command recorded in the binary, or "" when it recorded none (-buildvcs=false,
// go run) or when the tree had changes: no published commit holds that source.
func BuildCommit() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	return CommitOf(info.Settings)
}

// CommitOf is the commit that build settings name, or "" under the same conditions as BuildCommit.
func CommitOf(settings []debug.BuildSetting) string {
	revision, modified := "", false
	for _, s := range settings {
		switch s.Key {
		case "vcs.revision":
			revision = s.Value
		case "vcs.modified":
			modified = s.Value == "true"
		}
	}
	if modified || !CommitPattern.MatchString(revision) {
		return ""
	}
	return revision
}

// ShortCommit is a commit as the pages show it: its first 12 digits.
func ShortCommit(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}
