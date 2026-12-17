// SPDX-License-Identifier: AGPL-3.0-or-later

package grant

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func testFiles(t *testing.T) (*Store, *Files) {
	t.Helper()
	s, err := Open(privateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	f, err := s.Files("modules", "modules/active", "consents")
	if err != nil {
		t.Fatal(err)
	}
	return s, f
}

func TestFilesDirs(t *testing.T) {
	s, _ := testFiles(t)
	for _, d := range []string{"modules", "modules/active", "consents"} {
		info, err := os.Lstat(filepath.Join(s.dir, d))
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
			t.Fatalf("%s: %v %v", d, info, err)
		}
	}
	// Made again: kept as they are.
	if _, err := s.Files("modules", "modules/active", "consents"); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"", ".", "..", "../x", "/abs", "grants", "grants/x", "activations", "door.json", "lock",
		"opaque.key", ".hidden", "modules/.tmp", "modules//active", "modules/"} {
		if _, err := s.Files(d); err == nil {
			t.Errorf("%q: taken", d)
		}
	}
	// A parent named after its child is not made.
	if _, err := s.Files("other/child"); err == nil {
		t.Error("a child before its parent")
	}
}

func TestFilesReadWrite(t *testing.T) {
	_, f := testFiles(t)
	if _, err := f.Read("modules/available.json"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
	if ok, err := f.Exists("modules/off"); ok || err != nil {
		t.Fatalf("missing: %v %v", ok, err)
	}
	write := func(name string, data []byte) error {
		return f.Locked(func() error { return f.Write(name, data) })
	}
	if err := write("modules/available.json", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if b, err := f.Read("modules/available.json"); err != nil || string(b) != `{}` {
		t.Fatalf("%q %v", b, err)
	}
	if err := write("modules/off", nil); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.Exists("modules/off"); !ok || err != nil {
		t.Fatalf("written: %v %v", ok, err)
	}
	// 1 MiB is written and read; one byte more is not written.
	big := bytes.Repeat([]byte{' '}, MaxStateFile)
	if err := write("consents/big.json", big); err != nil {
		t.Fatal(err)
	}
	if b, err := f.Read("consents/big.json"); err != nil || len(b) != MaxStateFile {
		t.Fatalf("1 MiB: %d %v", len(b), err)
	}
	if err := write("consents/big.json", append(big, ' ')); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("one byte more: %v", err)
	}
	for _, name := range []string{"available.json", "modules/active/../x.json", "modules/.tmp-1", "door.json",
		"grants/x.json", "other/x.json", "modules/a b.json", "modules/active/x/y.json", "consents"} {
		if err := write(name, []byte("{}")); !errors.Is(err, ErrStateName) {
			t.Errorf("write %q: %v", name, err)
		}
		if _, err := f.Read(name); !errors.Is(err, ErrStateName) {
			t.Errorf("read %q: %v", name, err)
		}
	}
	if err := f.Locked(func() error { return f.Remove("modules/off") }); err != nil {
		t.Fatal(err)
	}
	if err := f.Locked(func() error { return f.Remove("modules/off") }); err != nil {
		t.Fatalf("removed twice: %v", err)
	}
	if ok, _ := f.Exists("modules/off"); ok {
		t.Fatal("still there")
	}
}

// What the store would not write is refused as it reads it: a link, a file of several names.
func TestFilesRefusesLinks(t *testing.T) {
	s, f := testFiles(t)
	outside := filepath.Join(t.TempDir(), "x.json")
	if err := os.WriteFile(outside, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(s.dir, "modules", "linked.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Read("modules/linked.json"); err == nil {
		t.Fatal("a link read")
	}
	if err := os.WriteFile(filepath.Join(s.dir, "consents", "a.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a, b := filepath.Join(s.dir, "consents", "a.json"), filepath.Join(s.dir, "consents", "b.json")
	if err := os.Link(a, b); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Read("consents/a.json"); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("two names: %v", err)
	}
}

func TestFilesList(t *testing.T) {
	s, f := testFiles(t)
	for _, name := range []string{"b.json", "a.json", ".tmp-0123", "c d.json"} {
		if err := os.WriteFile(filepath.Join(s.dir, "modules", "active", name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	names, err := f.List("modules/active")
	if err != nil || !slices.Equal(names, []string{"modules/active/a.json", "modules/active/b.json"}) {
		t.Fatalf("%q %v", names, err)
	}
	if _, err := f.List("grants"); !errors.Is(err, ErrStateName) {
		t.Fatalf("the grants: %v", err)
	}
}
