// SPDX-License-Identifier: AGPL-3.0-or-later

package tools

import (
	"fmt"
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/fakecore"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/perimeter"
)

// A message may sit in several folders on the Go core. One outside the perimeter keeps it out of a
// search and of a read, whatever the others, as an excluded folder would. One whose folders are
// all inside is found, from each of them, and read.
func TestSeveralFolders(t *testing.T) {
	for _, c := range cores {
		t.Run(c.name, func(t *testing.T) {
			f := c.new(t, perimeter.Perimeter{})
			add := func(subject string, folders ...string) string {
				return f.core.AddMessage(f.acctA, core.Message{Header: core.Header{Folder: folders[0], Folders: folders,
					Subject: subject, Date: testNow, From: core.Address{Address: "alice@example.test"}}, Text: "Bonjour"})
			}
			out := add("Deux dossiers, la corbeille", fakecore.InboxID, fakecore.TrashID)
			in := add("Deux dossiers, l'archive", fakecore.InboxID, fakecore.ArchiveID)
			search := func(args string) []string { return f.coreIDs(t, f.search(t, args).Items) }
			readArgs := func(id string) string { return fmt.Sprintf(`{"id":%q}`, f.seal(opaque.Message, id)) }
			if got := search(`{"subject":"Deux dossiers"}`); !slices.Equal(got, []string{in}) {
				t.Errorf("search: %v, want %v", got, []string{in})
			}
			// Narrowed to one of its folders, the other one inside too: found all the same.
			for _, folder := range []string{fakecore.InboxID, fakecore.ArchiveID} {
				args := `{"subject":"Deux dossiers","folders":["` + f.seal(opaque.Folder, folder) + `"]}`
				if got := search(args); !slices.Equal(got, []string{in}) {
					t.Errorf("search in %s: %v, want %v", folder, got, []string{in})
				}
			}
			if _, p := call(t, f.env, NameRead, readArgs(out)); p == nil || p.Code != CodeNotFound {
				t.Errorf("read, one folder outside: %+v", p)
			}
			f.read(t, readArgs(in)) // witness
			if len(f.alarms) != 0 {
				t.Errorf("alarms on a sound core: %v", f.alarms)
			}
		})
	}
}
