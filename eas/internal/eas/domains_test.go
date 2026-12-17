// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDomainSettingDefaultOff(t *testing.T) {
	s := newStore(t)
	got, err := s.DomainSetting("example.test")
	if err != nil {
		t.Fatal(err)
	}
	if got.AllowWipe {
		t.Error("an unset domain must read as wipe off (opt-in)")
	}
}

func TestDomainSettingRoundTrip(t *testing.T) {
	s := newStore(t)
	if err := s.SetDomainSetting("example.test", DomainSetting{AllowWipe: true}); err != nil {
		t.Fatal(err)
	}
	got, err := s.DomainSetting("example.test")
	if err != nil {
		t.Fatal(err)
	}
	if !got.AllowWipe {
		t.Error("AllowWipe did not round-trip")
	}
	// A different domain is unaffected.
	other, _ := s.DomainSetting("autre.test")
	if other.AllowWipe {
		t.Error("setting leaked to another domain")
	}
}

func TestDomainSettingTurnBackOff(t *testing.T) {
	s := newStore(t)
	_ = s.SetDomainSetting("example.test", DomainSetting{AllowWipe: true})
	_ = s.SetDomainSetting("example.test", DomainSetting{AllowWipe: false})
	got, _ := s.DomainSetting("example.test")
	if got.AllowWipe {
		t.Error("wipe stayed on after being turned off")
	}
}

func TestDomainNotOnDisk(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStateStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.SetDomainSetting("secret-domain.test", DomainSetting{AllowWipe: true})
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		if strings.Contains(string(b), "secret-domain") {
			t.Errorf("domain name leaked into %s", e.Name())
		}
	}
}
