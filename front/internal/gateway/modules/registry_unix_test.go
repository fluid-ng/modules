// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build unix

package modules

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/fakeexec"
)

// The vouching keeps the module; the uid of its user finds it, and its granted scopes are those
// of its manifest approved.
func TestRegistryLoad(t *testing.T) {
	w := newWorld(t)
	m, ok := w.reg.ByUID(testUID)
	if !ok || m.Record.ID != testModule || m.Manifest.ID != testModule || len(m.Granted()) != 4 {
		t.Fatalf("%+v %v", m, ok)
	}
	if _, ok := w.reg.ByUID(testUID + 1); ok {
		t.Fatal("another uid")
	}
	if len(w.alerts) != 0 {
		t.Fatalf("alerts: %q", w.alerts)
	}
}

// Each failure at a vouching takes the module out of the memory, with an alert that names it.
func TestRegistryRefuses(t *testing.T) {
	cases := map[string]func(w *world){
		"its manifest changed by one byte, signed again": func(w *world) {
			changed := bytes.Replace(w.in.manifest, []byte(`"Test module"`), []byte(`"Test modulE"`), 1)
			w.writeModule(changed, goodEnvelope(w.in.key).sign(changed, w.in.priv))
		},
		"its manifest changed, the signature kept": func(w *world) {
			changed := bytes.Replace(w.in.manifest, []byte(`"Test module"`), []byte(`"Test modulE"`), 1)
			w.writeModule(changed, w.in.sig())
		},
		"signed by a key not trusted": func(w *world) {
			key, priv := newKey(w.t)
			w.writeModule(w.in.manifest, goodEnvelope(key).sign(w.in.manifest, priv))
		},
		"not signed": func(w *world) {
			if err := os.Remove(filepath.Join(w.lib, testModule, "module.json.sig")); err != nil {
				w.t.Fatal(err)
			}
		},
		"its binary changed": func(w *world) {
			if err := fakeexec.WriteFile(w.in.binary, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
				w.t.Fatal(err)
			}
		},
		"its binary writable by its group": func(w *world) { chmod(w.t, w.in.binary, 0o775) },
		"its user has another uid": func(w *world) {
			w.reg.cfg.lookup = func(string) (int, error) { return testUID + 1, nil }
		},
		"its user is the gateway's": func(w *world) {
			w.reg.cfg.lookup = func(string) (int, error) { return 990, nil }
		},
		"its user is root": func(w *world) {
			w.reg.cfg.lookup = func(string) (int, error) { return 0, nil }
		},
		"activated under another manifest": func(w *world) {
			w.activate([]byte("{}"), ScopeMailRead)
		},
		"another module's manifest in its place": func(w *world) {
			var m map[string]json.RawMessage
			if err := json.Unmarshal(w.in.manifest, &m); err != nil {
				w.t.Fatal(err)
			}
			m["id"] = json.RawMessage(`"other-module"`)
			other, _ := json.Marshal(m)
			w.writeModule(other, goodEnvelope(w.in.key).sign(other, w.in.priv))
			w.activate(other, ScopeMailRead)
		},
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			edit(w)
			w.load()
			if _, ok := w.reg.Get(testModule); ok {
				t.Fatal("still active")
			}
			if _, ok := w.reg.ByUID(testUID); ok {
				t.Fatal("its uid still let in")
			}
			if len(w.alerts) != 1 || !strings.HasPrefix(w.alerts[0], AlertModule+": module "+testModule+": ") {
				t.Fatalf("alerts: %q", w.alerts)
			}
		})
	}
}

// Without the keys, or with a key that does not read, no module is active, and Load says why.
func TestRegistryWithoutKeys(t *testing.T) {
	w := newWorld(t)
	if err := os.WriteFile(filepath.Join(w.keys, "broken.pub"), []byte("ssh-rsa AAAA\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.reg.Load(); err == nil {
		t.Fatal("a key that does not read")
	}
	if _, ok := w.reg.Get(testModule); ok || len(w.alerts) != 1 {
		t.Fatalf("still active, or alerts %q", w.alerts)
	}
}

// An activation that does not read is said, and the other modules are vouched all the same.
func TestRegistryRecordUnreadable(t *testing.T) {
	w := newWorld(t)
	w.put(recordFile("broken-module"), `{"id":"broken-module"}`)
	w.load()
	if _, ok := w.reg.Get(testModule); !ok {
		t.Fatal("the test module left")
	}
	if len(w.alerts) != 1 || !strings.Contains(w.alerts[0], "broken-module") {
		t.Fatalf("alerts: %q", w.alerts)
	}
}

// Two modules whose users have the same uid: the second, in the order of their names, is refused.
func TestRegistryOneUIDPerModule(t *testing.T) {
	w := newWorld(t)
	taken := map[int]string{testUID: "the module a-module"}
	w.reg.cfg.Taken = func() (map[int]string, error) { return taken, nil }
	w.load()
	if _, ok := w.reg.Get(testModule); ok {
		t.Fatal("a uid taken")
	}
	if len(w.alerts) != 1 || !strings.Contains(w.alerts[0], "a-module") {
		t.Fatalf("alerts: %q", w.alerts)
	}
}

// Two activated modules whose user is the same: Load keeps the first in the order of their names,
// and refuses the second for the uid the first now holds.
func TestRegistryUIDHeldByAModule(t *testing.T) {
	w := newWorld(t)
	const first = "a-testmodule" // before gateway-testmodule
	var m map[string]json.RawMessage
	if err := json.Unmarshal(w.in.manifest, &m); err != nil {
		t.Fatal(err)
	}
	m["id"], _ = json.Marshal(first) // same user, same binary
	manifest, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(w.lib, first)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "module.json"), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	sig := goodEnvelope(w.in.key).sign(manifest, w.in.priv)
	if err := os.WriteFile(filepath.Join(dir, "module.json.sig"), sig, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(manifest)
	w.put(recordFile(first), w.json(Record{ID: first, ManifestSHA: hex.EncodeToString(sum[:]), UID: testUID,
		Approved: []Scope{ScopeMailSearch}, At: w.now, Gesture: "activate"}))
	w.load()
	if _, ok := w.reg.Get(first); !ok {
		t.Fatalf("the first module is not active: %q", w.alerts)
	}
	if _, ok := w.reg.Get(testModule); ok {
		t.Fatal("the second module kept a uid the first holds")
	}
	if len(w.alerts) != 1 || !strings.Contains(w.alerts[0], testModule) ||
		!strings.Contains(w.alerts[0], "the module "+first) {
		t.Fatalf("alerts: %q", w.alerts)
	}
}

// A gesture holds at the next ticket or call, without a signal: Current reads the activation again
// and vouches when it changed; Active lets in a module activated a moment ago.
func TestRegistryFollowsGestures(t *testing.T) {
	w := newWorld(t)
	if m, err := w.reg.Current(testModule); err != nil || m == nil || len(m.Granted()) != 4 {
		t.Fatalf("witness: %+v %v", m, err)
	}
	w.activate(w.in.manifest, ScopeMailSearch)
	if m, err := w.reg.Current(testModule); err != nil || m == nil ||
		!slices.Equal(m.Granted(), []Scope{ScopeMailSearch}) {
		t.Fatalf("a scope withdrawn: %+v %v", m, err)
	}
	if removed, err := w.state.RemoveRecord(testModule); !removed || err != nil {
		t.Fatalf("removed: %v %v", removed, err)
	}
	if m, err := w.reg.Current(testModule); err != nil || m != nil {
		t.Fatalf("removed, still current: %+v %v", m, err)
	}
	if _, ok := w.reg.Active(testUID); ok {
		t.Fatal("removed, still active")
	}
	if m, err := w.reg.Current("other-module"); err != nil || m != nil {
		t.Fatalf("no such module: %+v %v", m, err)
	}
	w.activate(w.in.manifest, ScopeMailSearch, ScopeMailRead)
	if m, ok := w.reg.Active(testUID); !ok || m.Record.ID != testModule || len(m.Granted()) != 2 {
		t.Fatalf("activated again: %+v %v", m, ok)
	}
	if len(w.alerts) != 0 {
		t.Fatalf("alerts: %q", w.alerts)
	}
}

// A module is vouched before its activation as at each vouching: its own activation's uid is its
// own; another module's is refused, as a package not signed.
func TestRegistryCandidate(t *testing.T) {
	w := newWorld(t)
	m, sum, uid, err := w.reg.Candidate(testModule)
	want := sha256.Sum256(w.in.manifest)
	if err != nil || m.ID != testModule || sum != hex.EncodeToString(want[:]) || uid != testUID {
		t.Fatalf("witness: %s %s %d %v", m.ID, sum, uid, err)
	}
	if _, _, _, err := w.reg.Candidate("Bad"); !errors.Is(err, ErrStateValue) {
		t.Fatalf("a name that is none: %v", err)
	}
	if _, _, _, err := w.reg.Candidate("other-module"); !errors.Is(err, ErrManifest) {
		t.Fatalf("no package: %v", err)
	}
	w.put(recordFile("a-module"), w.json(Record{ID: "a-module", ManifestSHA: strings.Repeat("ab", 32), UID: testUID,
		At: w.now, Gesture: "activate"}))
	_, _, _, err = w.reg.Candidate(testModule)
	if !errors.Is(err, ErrUser) || !strings.Contains(err.Error(), "a-module") {
		t.Fatalf("the uid of another module: %v", err)
	}
	w.remove(recordFile("a-module"))
	w.writeModule(w.in.manifest, []byte("not a signature"))
	if _, _, _, err := w.reg.Candidate(testModule); !errors.Is(err, ErrSignature) {
		t.Fatalf("not signed: %v", err)
	}
}
