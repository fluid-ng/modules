// SPDX-License-Identifier: AGPL-3.0-or-later

package modules

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/perimeter"
)

// Files is where the state is kept, under the gateway's state directory: grant.Files, which reaches
// every file under the directory opened once, never through a link, and writes it whole, to a
// temporary file renamed over the old one, so that the gateway never reads a file half written.
type Files interface {
	Read(name string) ([]byte, error) // fs.ErrNotExist when missing
	Exists(name string) (bool, error)
	List(dir string) ([]string, error)
	Locked(fn func() error) error
	Write(name string, data []byte) error // under Locked
	Remove(name string) error             // under Locked; a missing file is no error
}

// The state, under the gateway's state directory:
//
//	modules/active/<id>.json     an active module: its manifest's digest, its uid, the scopes approved
//	modules/available.json       by domain and by account, each module mandatory, on or offered
//	modules/domains.json         by domain, its rules: require_second_factor
//	modules/off                  present, every module is cut
//	consents/<digest>.json       an account's consents, by module; the digest of its identifier
//
// A change is read at the next ticket or the next call, without a signal.
const (
	modulesDir    = "modules"
	activeDir     = "modules/active"
	consentsDir   = "consents"
	availableFile = "modules/available.json"
	domainsFile   = "modules/domains.json"
	offFile       = "modules/off"
)

// StateDirs are the directories of the state, parents first, as grant.Store.Files takes them.
var StateDirs = []string{modulesDir, activeDir, consentsDir}

// ErrState says a file of the state cannot be read as the gateway writes it. Until it is repaired
// or removed, what it holds is refused: no module, no availability, no consent.
var ErrState = errors.New("modules: a file of the state is unreadable")

// Record is a module's activation, modules/active/<id>.json: the digest of the manifest activated,
// the uid its user had then, the scopes the administrator approved, when, and by which gesture.
type Record struct {
	ID          string    `json:"id"`
	ManifestSHA string    `json:"manifest_sha256"`
	UID         uint32    `json:"uid"`
	Approved    []Scope   `json:"approved"`
	At          time.Time `json:"at"`
	Gesture     string    `json:"gesture"`
}

// Availability is what a module is for an account (4.6): mandatory, on, or offered and off. A
// module without a line for the account nor for its domain is cut.
type Availability string

const (
	Mandatory Availability = "!" // shown, and the user cannot turn it off; consent is still the user's
	OnOffer   Availability = "+" // on: the user consents, and may turn it off
	OffOffer  Availability = "-" // offered and off: no ticket
)

// Usable says whether an account may have tickets of a module so available.
func (a Availability) Usable() bool { return a == Mandatory || a == OnOffer }

// available is modules/available.json: by domain, then by account address, each module's line. An
// account's line wins over its domain's.
type available struct {
	Domains  map[string]map[string]Availability `json:"domains"`
	Accounts map[string]map[string]Availability `json:"accounts"`
}

// DomainRules are a domain's rules for its modules, modules/domains.json. Their zero value is
// what a domain without a line, or without a key, has.
type DomainRules struct {
	// RequireSecondFactor, on, asks a consent to come from a session that passed a second factor.
	// Off by default: without it, a password checked within five minutes is enough.
	RequireSecondFactor bool `json:"require_second_factor,omitempty"`
}

// Consents are an account's consents, consents/<digest>.json: by module, what it consented to.
type Consents struct {
	Account string             `json:"account"`
	Modules map[string]Consent `json:"modules"`
}

// Consent is one module's consent: its scopes and perimeter, when, and the proof it came with, as
// the front had it from the core (provedAt, totp).
type Consent struct {
	Scopes    []Scope             `json:"scopes"`
	Perimeter perimeter.Perimeter `json:"perimeter"`
	At        time.Time           `json:"at"`
	ProvedAt  time.Time           `json:"proved_at"`
	TOTP      bool                `json:"totp"`
}

// State reads the modules' state. It holds nothing in memory: each answer is the files' of the
// moment.
type State struct{ files Files }

// NewState is the state kept in files.
func NewState(files Files) *State { return &State{files: files} }

// Off says whether every module is cut (modules off).
func (s *State) Off() (bool, error) {
	on, err := s.files.Exists(offFile)
	if err != nil {
		return true, fmt.Errorf("%w: %s: %v", ErrState, offFile, err)
	}
	return on, nil
}

// recordFile is the file of an active module.
func recordFile(id string) string { return filepath.Join(activeDir, id+".json") }

// Record reads the activation of a module: nil when it is not active.
func (s *State) Record(id string) (*Record, error) {
	if !idPattern.MatchString(id) || len(id) > maxID {
		return nil, nil
	}
	raw, err := s.files.Read(recordFile(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrState, recordFile(id), err)
	}
	return decodeRecord(id, raw)
}

// Records reads every activation. One that cannot be read is named in problems, and the others are
// still read: its module stays inactive.
func (s *State) Records() (records []Record, problems []error, err error) {
	names, err := s.files.List(activeDir)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %s: %v", ErrState, activeDir, err)
	}
	for _, name := range names {
		id, ok := strings.CutSuffix(filepath.Base(name), ".json")
		if !ok {
			continue
		}
		r, err := s.Record(id)
		switch {
		case err != nil:
			problems = append(problems, err)
		case r == nil:
			problems = append(problems, fmt.Errorf("%w: %s: not a module's name", ErrState, name))
		default:
			records = append(records, *r)
		}
	}
	return records, problems, nil
}

// decodeRecord reads an activation strictly: the module it names is the file's, its digest is one,
// and its scopes are known, each once.
func decodeRecord(id string, raw []byte) (*Record, error) {
	var r Record
	err := strict(raw, &r)
	switch {
	case err != nil:
	case r.ID != id:
		err = fmt.Errorf("the activation of %q", r.ID)
	case len(r.ManifestSHA) != 64 || strings.ToLower(r.ManifestSHA) != r.ManifestSHA:
		err = errors.New("manifest_sha256: 64 lowercase hexadecimal digits")
	case r.UID == 0:
		err = errors.New("uid 0")
	case r.At.IsZero() || r.Gesture == "":
		err = errors.New("at and gesture are required")
	default:
		if _, herr := hex.DecodeString(r.ManifestSHA); herr != nil {
			err = errors.New("manifest_sha256: 64 lowercase hexadecimal digits")
		} else {
			err = setOf("approved", r.Approved, knownScopes, false)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrState, recordFile(id), err)
	}
	return &r, nil
}

// Available says what a module is for the account of that address: its line, or its domain's.
// Without either, ok is false: the module is cut for it.
func (s *State) Available(module, address string) (a Availability, ok bool, err error) {
	v, err := s.available()
	if err != nil {
		return "", false, err
	}
	address = strings.ToLower(address)
	if a, ok := v.Accounts[address][module]; ok {
		return a, true, nil
	}
	a, ok = v.Domains[domainOf(address)][module]
	return a, ok, nil
}

// Offered are the modules of a line for the account of that address, its own or its domain's, with
// what each is for it.
func (s *State) Offered(address string) (map[string]Availability, error) {
	v, err := s.available()
	if err != nil {
		return nil, err
	}
	address = strings.ToLower(address)
	out := map[string]Availability{}
	for id, a := range v.Domains[domainOf(address)] {
		out[id] = a
	}
	for id, a := range v.Accounts[address] {
		out[id] = a
	}
	return out, nil
}

// Lines are every line of modules/available.json: by domain, then by account address, each
// module's.
func (s *State) Lines() (domains, accounts map[string]map[string]Availability, err error) {
	v, err := s.available()
	if err != nil {
		return nil, nil, err
	}
	return v.Domains, v.Accounts, nil
}

// available reads modules/available.json: empty when it is missing, every module cut.
func (s *State) available() (*available, error) {
	raw, err := s.files.Read(availableFile)
	if errors.Is(err, fs.ErrNotExist) {
		return &available{}, nil
	}
	if err == nil {
		var v available
		if err = strict(raw, &v); err == nil {
			if err = checkAvailable(v); err == nil {
				return &v, nil
			}
		}
	}
	return nil, fmt.Errorf("%w: %s: %v", ErrState, availableFile, err)
}

// checkAvailable refuses a line whose module, domain, address or value the gateway does not write.
func checkAvailable(v available) error {
	for _, lines := range []map[string]map[string]Availability{v.Domains, v.Accounts} {
		for who, line := range lines {
			if who == "" || who != strings.ToLower(who) || !text(who, 254) {
				return fmt.Errorf("%q: not a domain or an address", printable(who))
			}
			for id, a := range line {
				if !idPattern.MatchString(id) || len(id) > maxID {
					return fmt.Errorf("%q: not a module's name", printable(id))
				}
				if a != Mandatory && a != OnOffer && a != OffOffer {
					return fmt.Errorf("%s: %q is none of !, + and -", id, printable(string(a)))
				}
			}
		}
	}
	return nil
}

// Domain reads the rules of a domain: their zero value when the domain has no line.
func (s *State) Domain(domain string) (DomainRules, error) {
	all, err := s.Domains()
	if err != nil {
		return DomainRules{}, err
	}
	return all[strings.ToLower(domain)], nil
}

// Domains reads the rules of every domain with a line, modules/domains.json: none when it is
// missing.
func (s *State) Domains() (map[string]DomainRules, error) {
	raw, err := s.files.Read(domainsFile)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]DomainRules{}, nil
	}
	var v map[string]DomainRules
	if err == nil {
		err = strict(raw, &v)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrState, domainsFile, err)
	}
	if v == nil {
		v = map[string]DomainRules{}
	}
	return v, nil
}

// consentFile is the file of an account's consents, named by a digest of its identifier: an
// identifier may hold any printable character, a slash included.
func consentFile(account string) string {
	sum := sha256.Sum256([]byte(account))
	return filepath.Join(consentsDir, hex.EncodeToString(sum[:])+".json")
}

// Consents reads an account's consents: none when it has no file.
func (s *State) Consents(account string) (Consents, error) {
	raw, err := s.files.Read(consentFile(account))
	if errors.Is(err, fs.ErrNotExist) {
		return Consents{Account: account, Modules: map[string]Consent{}}, nil
	}
	var c Consents
	if err == nil {
		err = strict(raw, &c)
	}
	if err == nil && c.Account != account {
		err = errors.New("the consents of another account")
	}
	if err == nil {
		for id, one := range c.Modules {
			if !idPattern.MatchString(id) || len(id) > maxID {
				err = fmt.Errorf("%q: not a module's name", printable(id))
				break
			}
			if err = setOf("scopes", one.Scopes, knownScopes, false); err != nil {
				break
			}
			if err = checkPerimeter(one.Perimeter); err != nil {
				break
			}
		}
	}
	if err != nil {
		return Consents{}, fmt.Errorf("%w: %s: %v", ErrState, consentFile(account), err)
	}
	if c.Modules == nil {
		c.Modules = map[string]Consent{}
	}
	return c, nil
}

// Consent reads an account's consent to a module: nil when it has none.
func (s *State) Consent(account, module string) (*Consent, error) {
	c, err := s.Consents(account)
	if err != nil {
		return nil, err
	}
	one, ok := c.Modules[module]
	if !ok {
		return nil, nil
	}
	return &one, nil
}

// domainOf is the domain of an address: what follows its last @.
func domainOf(address string) string {
	i := strings.LastIndexByte(address, '@')
	if i < 0 {
		return ""
	}
	return address[i+1:]
}

// strict decodes one JSON value, unknown fields refused, nothing after it.
func strict(raw []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("data after the value")
	}
	return nil
}

// intersect keeps the scopes of a found in every other list, in a's order.
func intersect(a []Scope, others ...[]Scope) []Scope {
	var out []Scope
	for _, s := range a {
		in := !slices.Contains(out, s)
		for _, o := range others {
			in = in && slices.Contains(o, s)
		}
		if in {
			out = append(out, s)
		}
	}
	return out
}
