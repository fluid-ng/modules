// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import "testing"

func TestIsTrustedComparesTheDomainsAsTheListKeepsThem(t *testing.T) {
	for _, c := range []struct {
		list  []string
		email string
		want  bool
	}{
		{[]string{"a@x.example"}, "A@X.example", true},
		{[]string{"x.example"}, "a@x.example", true},
		{[]string{"@x.example"}, "a@x.example", true},
		{[]string{"x.example"}, "a@sub.x.example", false},
		{[]string{"a@x.example"}, "b@x.example", false},
		// The core keeps a domain as A-labels; the sender is written with its accents.
		{[]string{"xn--bcher-kva.example"}, "a@bücher.example", true},
		{[]string{"a@xn--bcher-kva.example"}, "a@bücher.example", true},
		{[]string{"bücher.example"}, "a@xn--bcher-kva.example", true},
		{[]string{"xn--bcher-kva.example"}, "a@bucher.example", false},
		{nil, "a@x.example", false},
		{[]string{"x.example"}, "", false},
	} {
		if got := IsTrusted(c.list, c.email); got != c.want {
			t.Errorf("IsTrusted(%v, %q) = %v", c.list, c.email, got)
		}
	}
}

func TestTrustedShownWritesTheAccents(t *testing.T) {
	for in, want := range map[string]string{
		"xn--bcher-kva.example":   "bücher.example",
		"a@xn--bcher-kva.example": "a@bücher.example",
		"x.example":               "x.example",
		"not a domain!":           "not a domain!",
	} {
		if got := TrustedShown(in); got != want {
			t.Errorf("TrustedShown(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestImagesOfAJunkMessageStayBlockedForATrustedSender(t *testing.T) {
	p := ImagePolicy{Trusted: []string{"x.example"}}
	if !p.Shows(Message{Email: "a@x.example", FolderID: FolderInbox}) {
		t.Error("a trusted sender in the inbox shows")
	}
	if p.Shows(Message{Email: "a@x.example", FolderID: FolderSpam}) {
		t.Error("in the junk, never")
	}
}
