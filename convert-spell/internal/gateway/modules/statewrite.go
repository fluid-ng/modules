// SPDX-License-Identifier: AGPL-3.0-or-later

package modules

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/gateway/perimeter"
)

// The writers of the state: the webmail's consents, through the gateway, and the administrator's
// gestures, through the command. Each one reads, changes and writes its file under the store's
// lock, and refuses what the readers would refuse: a file it writes is always read back.

// ErrStateValue says a value is not one the state keeps: a module's name, a scope, a domain or an
// address, a perimeter.
var ErrStateValue = errors.New("modules: not a value of the state")

// maxPerimeterFolders bounds the folders a perimeter names, kept and left out alike.
const maxPerimeterFolders = 256

// checkPerimeter refuses a perimeter that would mean nothing: an empty or unprintable folder
// identifier, too many of them, a negative window, a label identifier a search cannot carry.
func checkPerimeter(p perimeter.Perimeter) error {
	if len(p.Folders) > maxPerimeterFolders || len(p.Exclude) > maxPerimeterFolders {
		return fmt.Errorf("perimeter: %d folders at most", maxPerimeterFolders)
	}
	for _, ids := range [][]string{p.Folders, p.Exclude} {
		for _, id := range ids {
			if id == "" || len(id) > 128 || !printableID(id) {
				return fmt.Errorf("perimeter: folder identifier %q", printable(id))
			}
		}
	}
	if p.Window < 0 {
		return errors.New("perimeter: negative window")
	}
	if p.TagID != "" && (len(p.TagID) > 32 || !printableID(p.TagID) || strings.ContainsAny(p.TagID, " ,")) {
		return fmt.Errorf("perimeter: label identifier %q", printable(p.TagID))
	}
	return nil
}

// printableID: valid UTF-8 of printable characters, the plain space included.
func printableID(s string) bool {
	for _, r := range s {
		if r == utf8.RuneError || !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// write replaces a file by v, as indented JSON.
func (s *State) write(name string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return s.files.Write(name, append(raw, '\n'))
}

// PutConsent writes an account's consent to a module, in place of the one it had: it says whether
// there was one. The other modules' consents stay as they were.
func (s *State) PutConsent(account, module string, c Consent) (replaced bool, err error) {
	if account == "" || !ValidName(module) {
		return false, fmt.Errorf("%w: the account or the module", ErrStateValue)
	}
	if err := setOf("scopes", c.Scopes, knownScopes, true); err != nil {
		return false, fmt.Errorf("%w: %v", ErrStateValue, err)
	}
	if err := checkPerimeter(c.Perimeter); err != nil {
		return false, fmt.Errorf("%w: %v", ErrStateValue, err)
	}
	err = s.files.Locked(func() error {
		all, err := s.Consents(account)
		if err != nil {
			return err
		}
		_, replaced = all.Modules[module]
		all.Modules[module] = c
		return s.write(consentFile(account), all)
	})
	return replaced, err
}

// DropConsent removes an account's consent to a module: it says whether there was one. The file
// goes with the last consent.
func (s *State) DropConsent(account, module string) (dropped bool, err error) {
	if account == "" || !ValidName(module) {
		return false, fmt.Errorf("%w: the account or the module", ErrStateValue)
	}
	err = s.files.Locked(func() error {
		all, err := s.Consents(account)
		if err != nil {
			return err
		}
		if _, dropped = all.Modules[module]; !dropped {
			return nil
		}
		delete(all.Modules, module)
		if len(all.Modules) == 0 {
			return s.files.Remove(consentFile(account))
		}
		return s.write(consentFile(account), all)
	})
	return dropped, err
}

// PutRecord writes a module's activation, in place of the one it had.
func (s *State) PutRecord(r Record) error {
	if !ValidName(r.ID) {
		return fmt.Errorf("%w: %q is not a module's name", ErrStateValue, printable(r.ID))
	}
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if _, err := decodeRecord(r.ID, raw); err != nil {
		return fmt.Errorf("%w: %v", ErrStateValue, err)
	}
	return s.files.Locked(func() error { return s.files.Write(recordFile(r.ID), append(raw, '\n')) })
}

// UpdateRecord writes a module's activation as change makes it from the one it has, under the
// store's lock: what change read is what it replaces. had is nil when the module has none; when its
// file cannot be read, had is nil and unreadable says why. An error of change writes nothing.
func (s *State) UpdateRecord(id string, change func(had *Record, unreadable error) (Record, error)) (Record, error) {
	if !ValidName(id) {
		return Record{}, fmt.Errorf("%w: %q is not a module's name", ErrStateValue, printable(id))
	}
	var out Record
	err := s.files.Locked(func() error {
		had, unreadable := s.Record(id)
		r, err := change(had, unreadable)
		if err != nil {
			return err
		}
		if r.ID != id {
			return fmt.Errorf("%w: the activation of %q in place of %q's", ErrStateValue, printable(r.ID), id)
		}
		raw, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return err
		}
		if _, err := decodeRecord(id, raw); err != nil {
			return fmt.Errorf("%w: %v", ErrStateValue, err)
		}
		out = r
		return s.files.Write(recordFile(id), append(raw, '\n'))
	})
	return out, err
}

// RemoveRecord removes a module's activation: it says whether there was one.
func (s *State) RemoveRecord(id string) (removed bool, err error) {
	if !ValidName(id) {
		return false, fmt.Errorf("%w: %q is not a module's name", ErrStateValue, printable(id))
	}
	err = s.files.Locked(func() error {
		// A file that cannot be read is removed all the same: removing it is what repairs it.
		if _, err := s.files.Read(recordFile(id)); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		removed = true
		return s.files.Remove(recordFile(id))
	})
	return removed, err
}

// SetAvailable writes a module's line for a domain, or for an account when who is an address; ""
// removes the line. It gives the line it had, "" for none.
func (s *State) SetAvailable(module, who string, a Availability) (was Availability, err error) {
	who = strings.ToLower(who)
	if !ValidName(module) || who == "" || !text(who, 254) || strings.ContainsAny(who, " \t") {
		return "", fmt.Errorf("%w: the module, the domain or the address", ErrStateValue)
	}
	if a != "" && a != Mandatory && a != OnOffer && a != OffOffer {
		return "", fmt.Errorf("%w: %q is none of !, + and -", ErrStateValue, printable(string(a)))
	}
	err = s.files.Locked(func() error {
		v, err := s.available()
		if err != nil {
			return err
		}
		lines := &v.Domains
		if strings.Contains(who, "@") {
			lines = &v.Accounts
		}
		was = (*lines)[who][module]
		if a == "" {
			delete((*lines)[who], module)
			if len((*lines)[who]) == 0 {
				delete(*lines, who)
			}
		} else {
			if *lines == nil {
				*lines = map[string]map[string]Availability{}
			}
			if (*lines)[who] == nil {
				(*lines)[who] = map[string]Availability{}
			}
			(*lines)[who][module] = a
		}
		return s.write(availableFile, v)
	})
	return was, err
}

// SetOff cuts every module, or ends the cut: it says whether the cut was there.
func (s *State) SetOff(off bool) (was bool, err error) {
	err = s.files.Locked(func() error {
		if was, err = s.files.Exists(offFile); err != nil {
			return err
		}
		if off {
			return s.files.Write(offFile, []byte("every module is cut: fluid-ng-gateway modules on ends it\n"))
		}
		return s.files.Remove(offFile)
	})
	return was, err
}

// SetDomain writes a domain's rules, and gives those it had. Their zero value removes its line:
// a domain without a line has them.
func (s *State) SetDomain(domain string, rules DomainRules) (was DomainRules, err error) {
	domain = strings.ToLower(domain)
	if domain == "" || !text(domain, 253) || strings.ContainsAny(domain, "@ \t") {
		return DomainRules{}, fmt.Errorf("%w: %q is not a domain", ErrStateValue, printable(domain))
	}
	err = s.files.Locked(func() error {
		all, err := s.Domains()
		if err != nil {
			return err
		}
		was = all[domain]
		if rules == (DomainRules{}) {
			delete(all, domain)
		} else {
			all[domain] = rules
		}
		return s.write(domainsFile, all)
	})
	return was, err
}

// ValidName says whether s may name a module.
func ValidName(s string) bool { return len(s) <= maxID && idPattern.MatchString(s) }
