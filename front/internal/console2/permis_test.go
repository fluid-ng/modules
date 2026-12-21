// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The package's build stops on a binary of cmd/ that has no list in PERMIS (admin/paquet/construire.py): the
// fault is seen at the first build of the package, long after the binary was added. Here it is seen with the suite.
// The recipe is not in this Go module: admin/ sits next to front/ at the root of the repository, hence the ../../../ in the path.
func TestEveryCommandHasItsListOfWhatItMayLink(t *testing.T) {
	src, err := os.ReadFile("../../../admin/paquet/construire.py")
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("la recette du paquet n'est pas dans cet arbre : l'essai saute")
	}
	if err != nil {
		t.Fatal(err)
	}
	_, block, ok := strings.Cut(string(src), "PERMIS = {")
	if !ok {
		t.Fatal("PERMIS not found in construire.py")
	}
	block, _, _ = strings.Cut(block, "\n}")
	var listed []string
	for _, m := range regexp.MustCompile(`(?m)^    "([a-z0-9-]+)":`).FindAllStringSubmatch(block, -1) {
		listed = append(listed, m[1])
	}
	entries, err := os.ReadDir("../../cmd")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		n++
		if !slices.Contains(listed, e.Name()) {
			t.Errorf("cmd/%s has no list in PERMIS (admin/paquet/construire.py): the package's build would stop", e.Name())
		}
	}
	if n < 5 || len(listed) < 5 {
		t.Fatalf("read %d commands and %d lists: the reading is wrong", n, len(listed))
	}
	for _, l := range listed {
		if _, err := os.Stat(filepath.Join("../../cmd", l)); err != nil {
			t.Errorf("PERMIS lists %s, which is not in cmd/", l)
		}
	}
}
