// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build unix

package modules

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/fluid-ng/modules/front/internal/fakeexec"
)

// installed is a module laid out under a test's directory, as a package would lay it under /:
// its binary, its manifest naming it, and the key that signs. The tests run as no root: the
// rules take the test's uid for root's, and stop at the test's directory.
type installed struct {
	rules    fileRules
	binary   string
	manifest []byte
	key      Key
	priv     ed25519.PrivateKey
}

func install(t *testing.T, edit func(map[string]json.RawMessage)) *installed {
	t.Helper()
	top := t.TempDir()
	dir := filepath.Join(top, "usr", "lib", "gateway-testmodule")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for d := dir; ; d = filepath.Dir(d) { // the top too: t.TempDir makes it by the umask
		if err := os.Chmod(d, 0o755); err != nil { // whatever the umask
			t.Fatal(err)
		}
		if d == top {
			break
		}
	}
	bin := filepath.Join(dir, "gateway-testmodule")
	content := []byte("#!/bin/sh\nexit 0\n")
	if err := fakeexec.WriteFile(bin, content, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	var m map[string]json.RawMessage
	if err := json.Unmarshal(testManifest(t), &m); err != nil {
		t.Fatal(err)
	}
	m["binary"], _ = json.Marshal(bin)
	m["binary_sha256"], _ = json.Marshal(hex.EncodeToString(sum[:]))
	if edit != nil {
		edit(m)
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	key, priv := newKey(t)
	return &installed{rules: fileRules{owner: os.Getuid(), top: top}, binary: bin, manifest: b, key: key, priv: priv}
}

func (in *installed) sig() []byte { return goodEnvelope(in.key).sign(in.manifest, in.priv) }

func (in *installed) vouch() (Manifest, error) {
	return in.rules.vouch(in.manifest, in.sig(), []Key{in.key})
}

func TestVouch(t *testing.T) {
	in := install(t, nil)
	m, err := in.vouch()
	if err != nil || m.ID != "gateway-testmodule" || m.Binary != in.binary {
		t.Fatalf("witness: %+v %v", m, err)
	}
}

// A manifest changed by one byte, signed by another key, or not signed, is refused; and
// the signature is judged before anything of the manifest is decoded.
func TestVouchSignature(t *testing.T) {
	in := install(t, nil)
	sig := in.sig()
	changed := append([]byte(nil), in.manifest...)
	changed[len(changed)/2] ^= 1
	if _, err := in.rules.vouch(changed, sig, []Key{in.key}); !errors.Is(err, ErrSignature) {
		t.Fatalf("one byte changed: %v", err)
	}
	other, otherPriv := newKey(t)
	if _, err := in.rules.vouch(in.manifest, goodEnvelope(other).sign(in.manifest, otherPriv),
		[]Key{in.key}); !errors.Is(err, ErrSignature) {
		t.Fatalf("another key: %v", err)
	}
	for _, none := range [][]byte{nil, []byte("\n")} {
		if _, err := in.rules.vouch(in.manifest, none, []Key{in.key}); !errors.Is(err, ErrSignature) {
			t.Fatalf("not signed: %v", err)
		}
	}
	// What is not JSON: refused for its signature when unsigned, for itself when signed.
	junk := []byte("{not json")
	if _, err := in.rules.vouch(junk, nil, []Key{in.key}); !errors.Is(err, ErrSignature) ||
		errors.Is(err, ErrManifest) {
		t.Fatalf("junk, unsigned: %v", err)
	}
	if _, err := in.rules.vouch(junk, goodEnvelope(in.key).sign(junk, in.priv), []Key{in.key}); !errors.Is(err,
		ErrManifest) {
		t.Fatalf("junk, signed: %v", err)
	}
}

func TestVouchCore(t *testing.T) {
	for core, ok := range map[string]bool{`">=1.0 <2.0"`: true, `">=2.0 <3.0"`: false, `">=0.1 <1.0"`: false} {
		in := install(t, func(m map[string]json.RawMessage) { m["core"] = json.RawMessage(core) })
		_, err := in.vouch()
		if ok != (err == nil) || !ok && !errors.Is(err, ErrCore) {
			t.Errorf("core %s: %v", core, err)
		}
	}
}

// A binary changed, or one that its group may write, is refused; so is one whose path a
// group may write, a link, or a file root does not own.
func TestVouchBinary(t *testing.T) {
	cases := map[string]func(t *testing.T, in *installed){
		"one byte changed": func(t *testing.T, in *installed) {
			if err := fakeexec.WriteFile(in.binary, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"group may write":  func(t *testing.T, in *installed) { chmod(t, in.binary, 0o775) },
		"others may write": func(t *testing.T, in *installed) { chmod(t, in.binary, 0o757) },
		"its directory, group may write": func(t *testing.T, in *installed) {
			chmod(t, filepath.Dir(in.binary), 0o775)
		},
		"a directory above, others may write": func(t *testing.T, in *installed) {
			chmod(t, filepath.Join(in.rules.top, "usr"), 0o757)
		},
		"the top, others may write": func(t *testing.T, in *installed) { chmod(t, in.rules.top, 0o777) },
		"a link": func(t *testing.T, in *installed) {
			moved := in.binary + ".real"
			if err := os.Rename(in.binary, moved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(moved, in.binary); err != nil {
				t.Fatal(err)
			}
		},
		"a directory, a link": func(t *testing.T, in *installed) {
			dir := filepath.Dir(in.binary)
			if err := os.Rename(dir, dir+".real"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(dir+".real", dir); err != nil {
				t.Fatal(err)
			}
		},
		"missing": func(t *testing.T, in *installed) {
			if err := os.Remove(in.binary); err != nil {
				t.Fatal(err)
			}
		},
		"not root's":      func(t *testing.T, in *installed) { in.rules.owner++ },
		"outside the top": func(t *testing.T, in *installed) { in.rules.top = filepath.Join(in.rules.top, "x") },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			in := install(t, nil)
			if _, err := in.vouch(); err != nil {
				t.Fatalf("witness: %v", err)
			}
			edit(t, in)
			if _, err := in.vouch(); !errors.Is(err, ErrBinary) {
				t.Fatalf("got %v", err)
			}
		})
	}
	// A named pipe in the binary's place is refused without waiting for a writer.
	in := install(t, nil)
	if err := os.Remove(in.binary); err != nil {
		t.Fatal(err)
	}
	if err := mkfifo(in.binary); err != nil {
		t.Skip("no named pipe here:", err)
	}
	chmod(t, in.binary, 0o755)
	if _, err := in.vouch(); !errors.Is(err, ErrBinary) {
		t.Fatalf("a named pipe: %v", err)
	}
}

func mkfifo(name string) error { return syscall.Mkfifo(name, 0o755) }

func chmod(t *testing.T, name string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(name, mode); err != nil {
		t.Fatal(err)
	}
}

// One uid per module. The module's user is refused when it is root, the gateway's, the
// front's or another active module's, and when it does not resolve.
func TestCheckUser(t *testing.T) {
	m, err := Decode(testManifest(t))
	if err != nil {
		t.Fatal(err)
	}
	taken := map[int]string{990: "the gateway", 991: "the front", 992: "the module other-module"}
	for uid, ok := range map[int]bool{0: false, 990: false, 991: false, 992: false, 993: true} {
		lookup := func(name string) (int, error) {
			if name != m.User {
				t.Fatalf("looked up %q", name)
			}
			return uid, nil
		}
		got, err := CheckUser(m, lookup, taken)
		if ok != (err == nil) || ok && got != uid || !ok && !errors.Is(err, ErrUser) {
			t.Errorf("uid %d: %d %v", uid, got, err)
		}
	}
	unknown := func(string) (int, error) { return 0, errors.New("unknown user") }
	if _, err := CheckUser(m, unknown, nil); !errors.Is(err, ErrUser) {
		t.Errorf("a user that does not resolve: %v", err)
	}
}
