// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"os"
	"sync"
	"testing"
)

// seed writes under an account what an older version kept for a device: a registry line and a sync
// state with this key.
func seed(t *testing.T, m *StateStore, account, device, key string) {
	t.Helper()
	if err := m.Record(account, device, "iPhone"); err != nil {
		t.Fatal(err)
	}
	seedState(t, m, account, device, key)
}

func seedState(t *testing.T, m *StateStore, account, device, key string) {
	t.Helper()
	a, write, release, err := m.Open(account, device)
	if err != nil {
		t.Fatal(err)
	}
	a.Key = key
	err = write()
	release()
	if err != nil {
		t.Fatal(err)
	}
}

// kept says what the store keeps for a device of an account: its registry line, if any, and the key
// of its state file, "" when there is none.
func kept(t *testing.T, m *StateStore, account, device string) (line *Registration, key string) {
	t.Helper()
	lines, err := m.Devices(account)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range lines {
		if l.DeviceID == device {
			line = &l.Registration
		}
	}
	if found, err := exists(m.path(account, device)); err != nil {
		t.Fatal(err)
	} else if found {
		a, err := m.Read(account, device)
		if err != nil {
			t.Fatal(err)
		}
		key = a.Key
	}
	return line, key
}

const oldName = "C.Martin@example.org"

func TestAdoptMovesLineAndState(t *testing.T) {
	m, err := NewStateStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seed(t, m, oldName, "TEL1", "7")
	seed(t, m, oldName, "TEL2", "3")
	if err := m.RequestWipe(oldName, "TEL1", WipeFull); err != nil {
		t.Fatal(err)
	}
	before, _ := kept(t, m, oldName, "TEL1")

	if moved, err := m.Adopt(oldName, accountName, "TEL1"); err != nil || !moved {
		t.Fatalf("moved %v, %v", moved, err)
	}
	line, key := kept(t, m, accountName, "TEL1")
	if line == nil || key != "7" {
		t.Fatalf("under the account's name: line %v, key %q, want a line and key 7", line, key)
	}
	if line.Wipe != WipeFull || !line.FirstSeen.Equal(before.FirstSeen) || line.DeviceType != "iPhone" {
		t.Errorf("the line changed on the way: %+v, was %+v", *line, *before)
	}
	if line, key := kept(t, m, oldName, "TEL1"); line != nil || key != "" {
		t.Errorf("left under the old name: line %v, key %q", line, key)
	}
	// The old name's other device is not touched.
	if line, key := kept(t, m, oldName, "TEL2"); line == nil || key != "3" {
		t.Errorf("other device: line %v, key %q", line, key)
	}

	// Its last device gone, the old name's registry file goes too.
	if _, err := m.Adopt(oldName, accountName, "TEL2"); err != nil {
		t.Fatal(err)
	}
	if found, _ := exists(m.regPath(oldName)); found {
		t.Error("an empty registry is left under the old name")
	}
	if lines, _ := m.Devices(accountName); len(lines) != 2 {
		t.Errorf("account's name lists %d devices, want 2", len(lines))
	}
}

// TestAdoptLeavesTheAccountNameAlone: what the account's name has for the device is the newer, and
// nothing under the old name replaces it, nor goes away.
func TestAdoptLeavesTheAccountNameAlone(t *testing.T) {
	for name, under := range map[string]func(*testing.T, *StateStore){
		"line and state": func(t *testing.T, m *StateStore) { seed(t, m, accountName, "TEL1", "12") },
		"line only": func(t *testing.T, m *StateStore) {
			if err := m.Record(accountName, "TEL1", "iPhone"); err != nil {
				t.Fatal(err)
			}
		},
		// A wiped device leaves the registry, its state stays: it must not be replaced either.
		"state only": func(t *testing.T, m *StateStore) { seedState(t, m, accountName, "TEL1", "12") },
	} {
		t.Run(name, func(t *testing.T) {
			m, err := NewStateStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			seed(t, m, oldName, "TEL1", "7")
			under(t, m)
			wantLine, wantKey := kept(t, m, accountName, "TEL1")
			if moved, err := m.Adopt(oldName, accountName, "TEL1"); err != nil || moved {
				t.Fatalf("moved %v, %v", moved, err)
			}
			if line, key := kept(t, m, accountName, "TEL1"); (line == nil) != (wantLine == nil) || key != wantKey {
				t.Errorf("account's name: line %v, key %q, want line %v, key %q", line, key, wantLine, wantKey)
			}
			if line, key := kept(t, m, oldName, "TEL1"); line == nil || key != "7" {
				t.Errorf("old name: line %v, key %q, want both kept", line, key)
			}
		})
	}
}

func TestAdoptPartOfIt(t *testing.T) {
	t.Run("state only", func(t *testing.T) {
		m, err := NewStateStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		seedState(t, m, oldName, "TEL1", "7")
		if moved, err := m.Adopt(oldName, accountName, "TEL1"); err != nil || !moved {
			t.Fatalf("moved %v, %v", moved, err)
		}
		if _, key := kept(t, m, accountName, "TEL1"); key != "7" {
			t.Errorf("key %q, want 7", key)
		}
		if found, _ := exists(m.regPath(accountName)); found {
			t.Error("a registry was written for a device without a line")
		}
	})
	t.Run("line only", func(t *testing.T) {
		m, err := NewStateStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Record(oldName, "TEL1", "iPhone"); err != nil {
			t.Fatal(err)
		}
		if moved, err := m.Adopt(oldName, accountName, "TEL1"); err != nil || !moved {
			t.Fatalf("moved %v, %v", moved, err)
		}
		if line, key := kept(t, m, accountName, "TEL1"); line == nil || key != "" {
			t.Errorf("line %v, key %q, want a line and no state", line, key)
		}
	})
}

func TestAdoptNothingToMove(t *testing.T) {
	dir := t.TempDir()
	m, err := NewStateStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if moved, err := m.Adopt(oldName, accountName, "TEL1"); err != nil || moved {
		t.Fatalf("moved %v, %v", moved, err)
	}
	seed(t, m, accountName, "TEL1", "4")
	if moved, err := m.Adopt(accountName, accountName, "TEL1"); err != nil || moved {
		t.Fatalf("moved %v, %v", moved, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 { // the account's registry and the device's state, nothing else
		t.Errorf("%d files, want 2", len(entries))
	}
	if line, key := kept(t, m, accountName, "TEL1"); line == nil || key != "4" {
		t.Errorf("line %v, key %q", line, key)
	}
}

// TestAdoptRace: a device known under two old names, both adopted at once. One of them wins, whole;
// the other stays where it was, whole. Run with -race.
func TestAdoptRace(t *testing.T) {
	m, err := NewStateStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const other = "Camille@Example.ORG"
	seed(t, m, oldName, "TEL1", "5")
	seed(t, m, other, "TEL1", "9")
	var wg sync.WaitGroup
	for i := range 16 {
		from := oldName
		if i%2 == 1 {
			from = other
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := m.Adopt(from, accountName, "TEL1"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	line, key := kept(t, m, accountName, "TEL1")
	if line == nil {
		t.Fatal("no line under the account's name")
	}
	winner, loser, loserKey := oldName, other, "9"
	if key == "9" {
		winner, loser, loserKey = other, oldName, "5"
	} else if key != "5" {
		t.Fatalf("key %q under the account's name", key)
	}
	if line, key := kept(t, m, winner, "TEL1"); line != nil || key != "" {
		t.Errorf("%s still has line %v, key %q", winner, line, key)
	}
	if line, key := kept(t, m, loser, "TEL1"); line == nil || key != loserKey {
		t.Errorf("%s lost its line or state: %v, %q", loser, line, key)
	}
}
