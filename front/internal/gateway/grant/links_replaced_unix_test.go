//go:build unix

package grant

import (
	"os"
	"testing"
)

// A file a write has just replaced, read at the instant its old name goes, can be found with no
// name left (the kernel answers the name, then the count, around the rename): it is a file
// replaced, read again, never a corrupt one.
func TestReadOfAFileJustReplacedIsReadAgain(t *testing.T) {
	s, _ := testStore(t)
	_, g, err := s.Create(testTerms(), []byte("pw"), Lifetime{Until: "2026-11-21"})
	if err != nil {
		t.Fatal(err)
	}
	once := true
	old := linked
	t.Cleanup(func() { linked = old })
	linked = func(info os.FileInfo) uint64 {
		if once {
			once = false
			return 0
		}
		return old(info)
	}
	got, err := s.load(g.ID)
	if err != nil || got.ID != g.ID {
		t.Fatalf("load: %v", err)
	}
}
