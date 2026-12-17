// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Remote wipe is an option a domain turns on, not a default (a project decision: an option of
// the domain). No LDAP attribute of the FOSS carries it (nothing domain-scoped fits, and extending the
// schema would tie us to a migration), so EAS keeps it in its own store, one file per domain, named
// by a hash of the domain. Absent means off: a domain must opt in before any wipe it allows.

// DomainSetting is what EAS keeps for a domain.
type DomainSetting struct {
	AllowWipe bool `json:"EffacementAutorise"`
}

func (m *StateStore) domainPath(domain string) string {
	h := sha256.Sum256([]byte("domaine\x00" + domain))
	return filepath.Join(m.dir, hex.EncodeToString(h[:16])+".dom.json")
}

// DomainSetting reads a domain's settings; an unset domain reads as the zero value (wipe off).
func (m *StateStore) DomainSetting(domain string) (DomainSetting, error) {
	path := m.domainPath(domain)
	v := m.lock(path)
	v.Lock()
	defer v.Unlock()
	var s DomainSetting
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("unreadable domain setting: %w", err)
	}
	return s, nil
}

// SetDomainSetting writes a domain's settings.
func (m *StateStore) SetDomainSetting(domain string, s DomainSetting) error {
	path := m.domainPath(domain)
	v := m.lock(path)
	v.Lock()
	defer v.Unlock()
	return writeJSON(path, s)
}
