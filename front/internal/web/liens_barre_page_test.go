// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"os"
	"strings"
	"testing"
)

// linkBarSource is the part of front.js that shows the address of a link, between its two marks.
func linkBarSource(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("static/front.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	a, b := strings.Index(src, "// THE LINK BAR."), strings.Index(src, "// END LINK BAR")
	if a < 0 || b < a {
		t.Fatal("front.js has no link bar between its marks")
	}
	return src[a:b]
}

// What the sender wrote reaches the page as text and nothing else: no markup is made of it, nothing is decoded for
// display, and the frame's window and document are never read by name, where an id of the message could stand in.
func TestTheLinkBarIsTextOnly(t *testing.T) {
	// The comment that explains the rules names none of what it forbids: strip it first.
	var code []string
	for _, line := range strings.Split(linkBarSource(t), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		code = append(code, line)
	}
	src := strings.Join(code, "\n")
	for _, forbidden := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "createContextualFragment",
		"DOMParser", "decodeURI", "unescape", "eval(", "Function(", ".contentWindow", "defaultView", "d.querySelector", "d.body.", "frames[", "window["} {
		if strings.Contains(src, forbidden) {
			t.Errorf("la barre des liens lit ou écrit par %q", forbidden)
		}
	}
	for _, want := range []string{"textContent", "Document.prototype.querySelector", "HTMLAnchorElement.prototype", ":focus-visible", ":hover"} {
		if !strings.Contains(src, want) {
			t.Errorf("la barre des liens n'a plus %q", want)
		}
	}
	// Only http(s), mailto and tel are shown.
	if !strings.Contains(src, "u.protocol === 'tel:'") {
		t.Error("la barre des liens ne dit pas le numéro composé")
	}
	for _, scheme := range []string{"javascript:", "data:"} {
		if strings.Contains(src, scheme) {
			t.Errorf("%s est cité dans la barre", scheme)
		}
	}
}

// The frame stays without script: the sandbox does not give allow-scripts, and the policy of the body names no script
// source.
func TestTheFrameStaysWithoutScript(t *testing.T) {
	for _, name := range []string{"templates/page.html"} {
		raw, err := templatesFS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.Contains(line, `data-corps`) && strings.Contains(line, "sandbox=") && strings.Contains(line, "allow-scripts") {
				t.Errorf("%s : un cadre de corps a allow-scripts : %s", name, line)
			}
		}
	}
	raw, err := os.ReadFile("corps.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, "Content-Security-Policy") && strings.Contains(line, "script-src") {
			t.Errorf("corps.go : la politique du corps nomme une source de script : %s", line)
		}
	}
}
