// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newStore(t *testing.T) *StateStore {
	t.Helper()
	s, err := NewStateStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRegistryRecordAndList(t *testing.T) {
	s := newStore(t)
	acct := "user@example.test"
	if err := s.Record(acct, "devA", "iPhone"); err != nil {
		t.Fatal(err)
	}
	if err := s.Record(acct, "devB", "Android"); err != nil {
		t.Fatal(err)
	}
	lines, err := s.Devices(acct)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 {
		t.Fatalf("want 2 devices, got %d", len(lines))
	}
	if lines[0].DeviceID != "devB" { // newest activity first
		t.Errorf("want devB first, got %q", lines[0].DeviceID)
	}
	byID := map[string]DeviceLine{}
	for _, l := range lines {
		byID[l.DeviceID] = l
	}
	if byID["devA"].DeviceType != "iPhone" {
		t.Errorf("devA type: %q", byID["devA"].DeviceType)
	}
	if byID["devA"].FirstSeen.IsZero() || byID["devA"].LastSeen.IsZero() {
		t.Error("devA has no timestamps")
	}
}

func TestRegistryThrottleKeepsFirstSeen(t *testing.T) {
	s := newStore(t)
	acct := "user@example.test"
	_ = s.Record(acct, "devA", "iPhone")
	first, _ := s.Devices(acct)
	_ = s.Record(acct, "devA", "iPhone") // within the throttle, same type: must not rewrite
	again, _ := s.Devices(acct)
	if !again[0].FirstSeen.Equal(first[0].FirstSeen) || !again[0].LastSeen.Equal(first[0].LastSeen) {
		t.Error("throttle rewrote an unchanged device")
	}
	_ = s.Record(acct, "devA", "iPad") // a changed type forces an update even within the throttle
	changed, _ := s.Devices(acct)
	if changed[0].DeviceType != "iPad" {
		t.Errorf("type not updated: %q", changed[0].DeviceType)
	}
	if !changed[0].FirstSeen.Equal(first[0].FirstSeen) {
		t.Error("FirstSeen changed on a type update")
	}
}

func TestRegistryUnknownAccountEmpty(t *testing.T) {
	s := newStore(t)
	lines, err := s.Devices("nobody@example.test")
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 0 {
		t.Errorf("want empty, got %d", len(lines))
	}
}

func TestRegistryAccountsIsolated(t *testing.T) {
	s := newStore(t)
	_ = s.Record("a@example.test", "dev1", "iPhone")
	_ = s.Record("b@example.test", "dev2", "Android")
	a, _ := s.Devices("a@example.test")
	b, _ := s.Devices("b@example.test")
	if len(a) != 1 || a[0].DeviceID != "dev1" {
		t.Errorf("account a: %+v", a)
	}
	if len(b) != 1 || b[0].DeviceID != "dev2" {
		t.Errorf("account b: %+v", b)
	}
}

func TestRegistryAccountNotOnDisk(t *testing.T) {
	// The account must not be written in the clear: only the device id, type and times are.
	dir := t.TempDir()
	s, err := NewStateStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	acct := "secret-user@example.test"
	_ = s.Record(acct, "dev1", "iPhone")
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		if strings.Contains(string(b), acct) || strings.Contains(string(b), "secret-user") {
			t.Errorf("account name leaked into %s", e.Name())
		}
	}
}

func TestRegistryEmptyDeviceIgnored(t *testing.T) {
	s := newStore(t)
	if err := s.Record("user@example.test", "", "iPhone"); err != nil {
		t.Fatal(err)
	}
	lines, _ := s.Devices("user@example.test")
	if len(lines) != 0 {
		t.Errorf("an empty device id must record nothing, got %d", len(lines))
	}
}

func TestRequestWipeAccountOnlyLocked(t *testing.T) {
	s := newStore(t)
	_ = s.Record("u@x.test", "dev", "iPhone")
	if err := s.RequestWipe("u@x.test", "dev", WipeAccount); !errors.Is(err, ErrWipeKindLocked) {
		t.Errorf("account-only must be refused explicitly, got %v", err)
	}
	if k, _ := s.WipePending("u@x.test", "dev"); k != "" {
		t.Errorf("account-only must not be queued, got %q", k)
	}
}

func TestRequestWipeUnknownDevice(t *testing.T) {
	s := newStore(t)
	if err := s.RequestWipe("u@x.test", "ghost", WipeFull); !errors.Is(err, ErrUnknownDevice) {
		t.Errorf("want ErrUnknownDevice, got %v", err)
	}
}

func TestRequestWipeBadKind(t *testing.T) {
	s := newStore(t)
	_ = s.Record("u@x.test", "dev", "iPhone")
	if err := s.RequestWipe("u@x.test", "dev", "nonsense"); !errors.Is(err, ErrBadWipeKind) {
		t.Errorf("want ErrBadWipeKind, got %v", err)
	}
}

func TestWipePendingAndClear(t *testing.T) {
	s := newStore(t)
	_ = s.Record("u@x.test", "dev", "iPhone")
	if err := s.RequestWipe("u@x.test", "dev", WipeFull); err != nil {
		t.Fatal(err)
	}
	if k, _ := s.WipePending("u@x.test", "dev"); k != WipeFull {
		t.Errorf("want full pending, got %q", k)
	}
	// A later Record of the same device must not clobber the pending wipe.
	_ = s.Record("u@x.test", "dev", "iPad")
	if k, _ := s.WipePending("u@x.test", "dev"); k != WipeFull {
		t.Errorf("Record cleared the pending wipe, got %q", k)
	}
	if err := s.ClearWipe("u@x.test", "dev"); err != nil {
		t.Fatal(err)
	}
	if k, _ := s.WipePending("u@x.test", "dev"); k != "" {
		t.Errorf("not cleared, got %q", k)
	}
	// A wiped device leaves the registry: the console no longer lists it.
	devices, _ := s.Devices("u@x.test")
	for _, d := range devices {
		if d.DeviceID == "dev" {
			t.Error("the device is still listed after its wipe was acknowledged")
		}
	}
}

func TestValidDeviceID(t *testing.T) {
	ok := []string{"a", "ApplDMPGHX9XF0GP", "androidc1234567890", "0f8e-7a:11.22", strings.Repeat("a", maxDeviceID)}
	for _, s := range ok {
		if !validDeviceID(s) {
			t.Errorf("%q should be valid", s)
		}
	}
	bad := []string{"", "with space", "slash/here", "quote\"x", "ctrl\x01", "newline\nx", "unicodé", strings.Repeat("a", maxDeviceID+1)}
	for _, s := range bad {
		if validDeviceID(s) {
			t.Errorf("%q should be rejected", s)
		}
	}
}

func TestCleanDeviceType(t *testing.T) {
	if got := cleanDeviceType("iPhone"); got != "iPhone" {
		t.Errorf("iPhone changed: %q", got)
	}
	if got := cleanDeviceType("iP\x00ho\x1fne\x7f"); got != "iPhone" {
		t.Errorf("control chars not stripped: %q", got)
	}
	long := strings.Repeat("z", 100)
	if got := cleanDeviceType(long); len(got) != 64 {
		t.Errorf("not bounded to 64: %d", len(got))
	}
}
