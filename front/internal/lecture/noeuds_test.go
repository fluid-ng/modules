// SPDX-License-Identifier: AGPL-3.0-or-later

package lecture

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
	"golang.org/x/net/html"
)

// patchedXNet is the version of golang.org/x/net whose parser carries the change of vendor/golang.org/x/net/html/PATCH-FLUID-NG.
const patchedXNet = "v0.64.0"

// A document past the bound is not parsed: html.Parse ends with an error, and BodyOf gives no tree, or the flat one.
func TestParserBoundsItsNodes(t *testing.T) {
	big := "<html><body>" + strings.Repeat("<p>x", 110000) + "</body></html>" // two nodes a unit
	_, err := html.Parse(strings.NewReader(big))
	if err == nil || !strings.Contains(err.Error(), "exceeds 200000 nodes") {
		t.Errorf("a document of 220000 nodes: %v", err)
	}
	if body, flat := BodyOf(big); body != nil && !flat {
		t.Error("BodyOf gives the whole tree of a document past the bound")
	}
	// Elements with many attributes reach the bound sooner.
	var names strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&names, " a%d", i)
	}
	wide := "<html><body>" + strings.Repeat("<p"+names.String()+">x", 3000) + "</body></html>" // 3000 * 102 units
	if _, err := html.Parse(strings.NewReader(wide)); err == nil || !strings.Contains(err.Error(), "exceeds 200000 nodes") {
		t.Errorf("a document of 3000 elements of 100 attributes: %v", err)
	}
	// A long ordinary document is not touched.
	doc := "<html><body>" + strings.Repeat("<p><b>x</b> <a href=y>z</a></p>", 15000) + "</body></html>"
	if _, err := html.Parse(strings.NewReader(doc)); err != nil {
		t.Errorf("a document of 60000 nodes: %v", err)
	}
}

// The change is for one version of x/net: another version in go.mod fails here until it is applied again to it and
// patchedXNet, PATCH-FLUID-NG and this test say the same version.
func TestPatchedXNetIsTheVersionOfGoMod(t *testing.T) {
	root := filepath.Join("..", "..")
	mod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Skip(err)
	}
	if !strings.Contains(string(mod), "golang.org/x/net "+patchedXNet+"\n") {
		t.Errorf("go.mod does not name golang.org/x/net %s: apply vendor/golang.org/x/net/html/PATCH-FLUID-NG again", patchedXNet)
	}
	mods, err := os.ReadFile(filepath.Join(root, "vendor", "modules.txt"))
	if err == nil && !strings.Contains(string(mods), "# golang.org/x/net "+patchedXNet+"\n") {
		t.Errorf("vendor/modules.txt does not name golang.org/x/net %s", patchedXNet)
	}
	parse, err := os.ReadFile(filepath.Join(root, "vendor", "golang.org", "x", "net", "html", "parse.go"))
	if err == nil {
		if n := strings.Count(string(parse), "p.countCopy("); n != 3 {
			t.Errorf("parse.go counts %d copies, want 3 (PATCH-FLUID-NG)", n)
		}
		if n := strings.Count(string(parse), "p.countNode("); n != 4 {
			t.Errorf("parse.go counts %d nodes, want 4 (PATCH-FLUID-NG)", n)
		}
	}
	patch, err := os.ReadFile(filepath.Join(root, "vendor", "golang.org", "x", "net", "html", "PATCH-FLUID-NG"))
	if err == nil && !strings.HasPrefix(string(patch), "golang.org/x/net/html "+patchedXNet+",") {
		t.Errorf("PATCH-FLUID-NG does not name golang.org/x/net %s", patchedXNet)
	}
}

// A message past the bound is still shown: as it is, with a word that its misleading links were not marked.
func TestMessagePastTheBoundIsShown(t *testing.T) {
	big := "<p>BONJOUR</p>" + strings.Repeat("<p>x</p>", 220000)
	if body, _ := BodyOf(big); body != nil {
		t.Fatal("a body of 440000 nodes is read")
	}
	got := ForReading(context.Background(), big, mail.Highlight{}, nil)
	if !strings.Contains(got, "BONJOUR") || !strings.Contains(got, "<em>") || len(got) < len(big) {
		t.Errorf("the message is not shown: %d bytes, %.80q", len(got), got)
	}
}

// Past the bound the message is shown without the titles of its links, and what is shown is not larger than the message and its word.
func TestMessagePastTheBoundHasNoLinkTitles(t *testing.T) {
	big := `<p><a href="https://example.org/" title="CIBLE">lien</a></p>` + strings.Repeat("<p>x</p>", 220000)
	got := ForReading(context.Background(), big, mail.Highlight{}, nil)
	if strings.Contains(got, "title=") || strings.Contains(got, "CIBLE") || !strings.Contains(got, "lien") {
		t.Errorf("the titles of the links are kept: %.120q", got)
	}
	if len(got) > len(big)+1024 {
		t.Errorf("%d bytes shown for a message of %d", len(got), len(big))
	}
}

// What is written of a large document with large attributes is bounded by the source, not by the tree.
func TestRenderedSizeFollowsTheSource(t *testing.T) {
	doc := `<p title="` + strings.Repeat("t", 1<<20) + `">a</p>` + strings.Repeat(`<p><a href="https://example.org/x" title="y">l</a></p>`, 20000)
	got := ForReading(context.Background(), doc, mail.Highlight{}, nil)
	if len(got) > 2*len(doc)+(8<<20) {
		t.Errorf("%d bytes written for a source of %d", len(got), len(doc))
	}
}
