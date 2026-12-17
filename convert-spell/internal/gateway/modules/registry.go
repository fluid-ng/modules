// SPDX-License-Identifier: AGPL-3.0-or-later

package modules

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// Module is an active module as the gateway holds it: its manifest, vouched, and its activation.
type Module struct {
	Manifest Manifest
	Record   Record
}

// Granted are the scopes the module may be granted now: those of its manifest the administrator
// approved. A scope the manifest no longer asks is gone at once; a new one waits for approval.
func (m *Module) Granted() []Scope { return intersect(m.Manifest.Scopes(), m.Record.Approved) }

// AlertModule is the alert of a module refused at its vouching: it leaves the memory, and every call
// of its tickets is refused until a vouching takes it again.
const AlertModule = "module_refused"

// Lib is where each module's package puts its manifest: /usr/lib/<id>/module.json, beside its
// signature, module.json.sig.
const Lib = "/usr/lib"

// maxSig bounds a signature's file: an armored ed25519 signature weighs some 300 bytes.
const maxSig = maxArmor

// vouchEvery is how often the active modules are vouched again, beside each start.
const vouchEvery = time.Hour

// RegistryConfig is what a registry needs.
type RegistryConfig struct {
	State *State
	// Keys is the directory of the trusted keys (LoadKeys), read at each vouching.
	Keys string
	// Taken gives the uids no module may have, with whose they are: the gateway's, the webmail's.
	Taken func() (map[int]string, error)
	// Alert writes an alert to the audit log; Log is the process log.
	Alert func(code, detail string)
	Log   *slog.Logger

	// The rest is for the tests: where the manifests are (Lib), the rules of the binary's files,
	// and the lookup of a user's uid (LookupUID).
	lib    string
	rules  fileRules
	lookup func(name string) (int, error)
}

// Registry holds the active modules, vouched: at the start, every hour, and whenever an activation
// changed since the last vouching (Current, Active). A module that fails leaves it, with an alert.
type Registry struct {
	cfg RegistryConfig

	loading sync.Mutex // one vouching at a time

	mu      sync.RWMutex
	modules map[string]*Module
	byUID   map[uint32]*Module
	seen    map[string]Record // the activations the last vouching read, passed or refused
}

// NewRegistry builds an empty registry: Load fills it.
func NewRegistry(cfg RegistryConfig) (*Registry, error) {
	if cfg.State == nil || cfg.Keys == "" || cfg.Taken == nil || cfg.Alert == nil || cfg.Log == nil {
		return nil, errors.New("modules: State, Keys, Taken, Alert and Log are required")
	}
	if cfg.lib == "" {
		cfg.lib, cfg.rules = Lib, system
	}
	if cfg.lookup == nil {
		cfg.lookup = LookupUID
	}
	return &Registry{cfg: cfg, modules: map[string]*Module{}, byUID: map[uint32]*Module{}, seen: map[string]Record{}},
		nil
}

// Current gives a module as its activation stands now: the activation is read again at each call,
// and the module vouched again when it changed since the last vouching. So a gesture holds at the
// next ticket or call, without a signal: a scope withdrawn, a module removed or activated again. A
// module not active, or refused, is nil; an activation that cannot be read is ErrState.
func (r *Registry) Current(id string) (*Module, error) {
	rec, err := r.cfg.State.Record(id)
	if err != nil {
		return nil, err
	}
	r.mu.RLock()
	seen, ok := r.seen[id]
	r.mu.RUnlock()
	if ok != (rec != nil) || rec != nil && !sameRecord(*rec, seen) {
		r.reload()
	}
	m, _ := r.Get(id)
	if m == nil || rec == nil || !sameRecord(m.Record, *rec) {
		return nil, nil
	}
	return m, nil
}

// Active gives the active module whose user has that uid. A uid no module has makes the registry
// read the activations again, and vouch them when one changed: a module activated a moment ago is
// let in.
func (r *Registry) Active(uid uint32) (*Module, bool) {
	if m, ok := r.ByUID(uid); ok {
		return m, true
	}
	if r.changed() {
		r.reload()
	}
	return r.ByUID(uid)
}

// changed says whether the activations differ from those the last vouching read. One that cannot
// be read is left out, as the vouching leaves it out; a directory that cannot be read is no change.
func (r *Registry) changed() bool {
	records, _, err := r.cfg.State.Records()
	if err != nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(records) != len(r.seen) {
		return true
	}
	for _, rec := range records {
		if seen, ok := r.seen[rec.ID]; !ok || !sameRecord(rec, seen) {
			return true
		}
	}
	return false
}

// reload vouches again, and says a failure in the process log: Load already said it in an alert.
func (r *Registry) reload() {
	if err := r.Load(); err != nil {
		r.cfg.Log.Error("modules: the vouching failed: no module is active", "error", err.Error())
	}
}

// sameRecord says whether two activations are the same, field by field.
func sameRecord(a, b Record) bool {
	return a.ID == b.ID && a.ManifestSHA == b.ManifestSHA && a.UID == b.UID && slices.Equal(a.Approved, b.Approved) &&
		a.At.Equal(b.At) && a.Gesture == b.Gesture
}

// Get gives an active module by its identifier.
func (r *Registry) Get(id string) (*Module, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	m, ok := r.modules[id]
	return m, ok
}

// ByUID gives the active module whose user has that uid.
func (r *Registry) ByUID(uid uint32) (*Module, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	m, ok := r.byUID[uid]
	return m, ok
}

// Load vouches every active module again and keeps those that pass: the signature of its manifest
// by a trusted key, the manifest, its core range, its binary, its user, and the digest and the uid
// its activation recorded. Each one that fails is said in an alert, and leaves the memory. Load
// fails only when it cannot read the state or the keys: then no module is kept.
func (r *Registry) Load() error {
	r.loading.Lock()
	defer r.loading.Unlock()
	records, problems, err := r.cfg.State.Records()
	if err == nil {
		for _, p := range problems {
			r.cfg.Alert(AlertModule, p.Error())
		}
	}
	var keys []Key
	if err == nil {
		keys, err = LoadKeys(r.cfg.Keys)
	}
	var taken map[int]string
	if err == nil {
		taken, err = r.cfg.Taken()
	}
	if err != nil {
		r.keep(nil, records)
		r.cfg.Alert(AlertModule, "no module is active: "+err.Error())
		return err
	}
	held := map[int]string{}
	maps.Copy(held, taken)
	slices.SortFunc(records, func(a, b Record) int { return cmp.Compare(a.ID, b.ID) })
	var kept []*Module
	for _, rec := range records {
		m, err := r.vouch(rec, keys, held)
		if err != nil {
			r.cfg.Alert(AlertModule, "module "+rec.ID+": "+err.Error())
			continue
		}
		held[int(rec.UID)] = "the module " + rec.ID
		kept = append(kept, m)
	}
	r.keep(kept, records)
	r.cfg.Log.Info("modules: vouched", "active", len(kept), "refused", len(records)-len(kept))
	return nil
}

// keep replaces the memory by these modules, vouched from those activations.
func (r *Registry) keep(kept []*Module, records []Record) {
	modules, byUID, seen := map[string]*Module{}, map[uint32]*Module{}, map[string]Record{}
	for _, m := range kept {
		modules[m.Record.ID], byUID[m.Record.UID] = m, m
	}
	for _, rec := range records {
		seen[rec.ID] = rec
	}
	r.mu.Lock()
	r.modules, r.byUID, r.seen = modules, byUID, seen
	r.mu.Unlock()
}

// vouch checks one active module.
func (r *Registry) vouch(rec Record, keys []Key, taken map[int]string) (*Module, error) {
	m, sum, err := r.signed(rec.ID, keys)
	if err != nil {
		return nil, err
	}
	if sum != rec.ManifestSHA {
		return nil, fmt.Errorf("%w: not the manifest activated", ErrManifest)
	}
	uid, err := CheckUser(m, r.cfg.lookup, taken)
	if err != nil {
		return nil, err
	}
	if uint32(uid) != rec.UID {
		return nil, fmt.Errorf("%w: %s has uid %d, %d at its activation", ErrUser, m.User, uid, rec.UID)
	}
	return &Module{Manifest: m, Record: rec}, nil
}

// signed reads the package of a module, and vouches it (Vouch): it gives its manifest, and the
// manifest's SHA-256 in hexadecimal.
func (r *Registry) signed(id string, keys []Key) (Manifest, string, error) {
	dir := filepath.Join(r.cfg.lib, id)
	manifest, err := readFile(filepath.Join(dir, "module.json"), MaxManifest)
	if err != nil {
		return Manifest{}, "", fmt.Errorf("%w: module.json: %v", ErrManifest, err)
	}
	sig, err := readFile(filepath.Join(dir, "module.json.sig"), maxSig)
	if err != nil {
		return Manifest{}, "", fmt.Errorf("%w: module.json.sig: %v", ErrSignature, err)
	}
	m, err := r.cfg.rules.vouch(manifest, sig, keys)
	if err != nil {
		return Manifest{}, "", err
	}
	if m.ID != id {
		return Manifest{}, "", fmt.Errorf("%w: the manifest is %s's", ErrManifest, m.ID)
	}
	sum := sha256.Sum256(manifest)
	return m, hex.EncodeToString(sum[:]), nil
}

// Candidate vouches a module before its activation, as Load vouches an active one: the signature of
// its manifest by a trusted key, the manifest, its core range, its binary, and its user, whose uid is
// none of the gateway's, the webmail's or another activated module's. It gives the manifest, the
// manifest's SHA-256 in hexadecimal and the uid, as an activation records them.
func (r *Registry) Candidate(id string) (m Manifest, sum string, uid uint32, err error) {
	if !ValidName(id) {
		return Manifest{}, "", 0, fmt.Errorf("%w: %q is not a module's name", ErrStateValue, printable(id))
	}
	keys, err := LoadKeys(r.cfg.Keys)
	if err != nil {
		return Manifest{}, "", 0, err
	}
	taken, err := r.cfg.Taken()
	if err != nil {
		return Manifest{}, "", 0, err
	}
	records, _, err := r.cfg.State.Records()
	if err != nil {
		return Manifest{}, "", 0, err
	}
	held := map[int]string{}
	maps.Copy(held, taken)
	for _, rec := range records {
		if rec.ID != id {
			held[int(rec.UID)] = "the module " + rec.ID
		}
	}
	if m, sum, err = r.signed(id, keys); err != nil {
		return Manifest{}, "", 0, err
	}
	n, err := CheckUser(m, r.cfg.lookup, held)
	if err != nil {
		return Manifest{}, "", 0, err
	}
	return m, sum, uint32(n), nil
}

// Run vouches the modules every hour, until ctx is done.
func (r *Registry) Run(ctx context.Context) {
	t := time.NewTicker(vouchEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := r.Load(); err != nil {
				r.cfg.Log.Error("modules: the hourly vouching failed: no module is active", "error", err.Error())
			}
		}
	}
}

// readFile reads a file of a module's package, of at most n bytes: a regular file, not through a
// link at the end of its name, opened without waiting on a named pipe.
func readFile(name string, n int) ([]byte, error) {
	f, err := os.OpenFile(name, os.O_RDONLY|noFollow|noBlock, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(n)+1))
	if err != nil {
		return nil, err
	}
	if len(b) > n {
		return nil, fmt.Errorf("larger than %d bytes", n)
	}
	return b, nil
}
