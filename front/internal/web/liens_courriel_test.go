// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"regexp"
	"testing"

	"github.com/fluid-ng/modules/front/internal/lecture"
	"github.com/fluid-ng/modules/front/internal/mail"
)

var markValue = regexp.MustCompile(`data-ailleurs="([^"]*)"`)

// A mail link whose text shows an address, and which writes to another, is marked in the pane as
// the gateway's text counts it: the site it writes to, or, within the same site, the address.
func TestMailLinkMarkedInThePane(t *testing.T) {
	cases := []struct {
		name, html, want string // want: the value of the mark, empty when the link is not marked
	}{
		{"another site", `<a href="mailto:help@example.net">support@example.org</a>`, "example.net"},
		{"same site, another address", `<a href="mailto:other@example.org">support@example.org</a>`, "other@example.org"},
		{"an address that is not plain", `<a href="mailto:a%20b@example.org">support@example.org</a>`, "another address"},
		// What the sender writes in an address is not repeated: with a zero width space the title
		// would show two addresses alike, with a right-to-left override the sender would choose what
		// reads.
		{"a zero width space in the address", "<a href=\"mailto:support@example.org" + "\u200b" + "@example.org\">support@example.org</a>", "another address"},
		{"a right-to-left override in the address", "<a href=\"mailto:support@example.org" + "\u202e" + "gro.elpmaxe\">support@example.org</a>", "another address"},
		{"the address shown", `<a href="mailto:support@example.org">support@example.org</a>`, ""},
		{"the address shown, with a subject", `<a href="mailto:support@example.org?subject=Hi">write to support@example.org</a>`, ""},
		{"no address in the text", `<a href="mailto:help@example.net">Write to us</a>`, ""},
		{"no address in the text, a web link", `<a href="https://example.net/">Write to us</a>`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := lecture.ForReading(context.Background(), `<p>`+c.html+`</p>`, mail.Highlight{}, nil)
			m := markValue.FindStringSubmatch(got)
			switch {
			case c.want == "" && m != nil:
				t.Fatalf("marked %q, want no mark: %s", m[1], got)
			case c.want != "" && (m == nil || m[1] != c.want):
				t.Fatalf("mark %v, want %q: %s", m, c.want, got)
			}
		})
	}
}
