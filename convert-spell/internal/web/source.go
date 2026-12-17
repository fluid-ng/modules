// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"fmt"
	"net/url"
	"regexp"
	"runtime/debug"
	"strings"

	"github.com/fluid-ng/modules/front/internal/marque"
)

// DefaultSource is where the front's source is published (marque.SourceAddress): the commit of the
// binary is shown next to the link, and an operator's own address may carry it with {commit}.
const DefaultSource = marque.SourceAddress

// SourceLink is the « Code source » link of the help and of the sign-in page.
type SourceLink struct {
	URL    string
	Commit string // the binary's commit, shortened; empty when unknown
}

var commitPattern = marque.CommitPattern

// sourceLink builds the link: {commit} in the address becomes the binary's commit, or HEAD, the
// repository's default branch, when it is unknown. Only an http or https address is accepted: the
// link is on every page, and anything else would make them a way to run a script or to leave.
func sourceLink(address, commit string) (SourceLink, error) {
	if commit != "" && !commitPattern.MatchString(commit) {
		return SourceLink{}, fmt.Errorf("commit %q: 7 to 64 hexadecimal digits, in lower case", commit)
	}
	ref := commit
	if ref == "" {
		ref = "HEAD"
	}
	link := strings.ReplaceAll(address, "{commit}", ref)
	u, err := url.Parse(link)
	if err != nil || strings.ContainsAny(link, " \t\r\n\\") || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return SourceLink{}, fmt.Errorf("%q: an http:// or https:// address, without space or credentials", address)
	}
	return SourceLink{URL: u.String(), Commit: marque.ShortCommit(commit)}, nil
}

// UseSource sets the « Code source » link. An empty address is refused: the link must stay.
func (s *Server) UseSource(address, commit string) error {
	l, err := sourceLink(address, commit)
	if err != nil {
		return err
	}
	s.source = l
	return nil
}

var versionPattern = regexp.MustCompile(`^[0-9]+(\.[0-9]+){2,3}([~+-][0-9A-Za-z.~+-]+)?$`)

// UseVersion sets the front's version, which the help shows to a signed-in user, and the sign-in
// page does not: the build gives it (-X main.version, the package's version). Empty: none shown.
func (s *Server) UseVersion(version string) error {
	if version != "" && !versionPattern.MatchString(version) {
		return fmt.Errorf("version %q: three or four numbers separated by dots (1.2.3), a suffix allowed", version)
	}
	s.version = version
	return nil
}

// ServedSource is the « Code source » address the front serves for that setting and commit: what
// the package's status shows.
func ServedSource(address, commit string) (string, error) {
	l, err := sourceLink(address, commit)
	return l.URL, err
}

// BuildCommit is the commit the go command recorded in the binary, or "" when it recorded none
// (-buildvcs=false, go run) or when the tree had changes: no published commit holds that source.
func BuildCommit() string { return marque.BuildCommit() }

func commitOf(settings []debug.BuildSetting) string { return marque.CommitOf(settings) }
