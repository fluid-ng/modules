// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build unix

package modules

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/grant"
)

const (
	testModule  = "gateway-testmodule"
	testUID     = 4242
	testAccount = "acc-1"
	testAddress = "user@example.org"
)

var discard = slog.New(slog.DiscardHandler)

// world is a gateway with the test module active: its package laid out under a test's directory,
// signed by a key the gateway trusts, its user resolved to testUID; offered on (+) to the domain of
// testAddress; and testAccount consented to its search and its reading. One session is open.
type world struct {
	t       *testing.T
	in      *installed
	lib     string
	keys    string
	files   *grant.Files
	state   *State
	reg     *Registry
	tickets *Tickets
	judge   *Judge
	now     time.Time
	alerts  []string
	session string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	return newWorldOf(t, nil)
}

// newWorldOf is newWorld with the test module's manifest edited, as install edits it.
func newWorldOf(t *testing.T, edit func(map[string]json.RawMessage)) *world {
	t.Helper()
	w := &world{t: t, now: time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)}
	w.in = install(t, edit)
	w.lib = filepath.Dir(filepath.Dir(w.in.binary))
	w.writeModule(w.in.manifest, w.in.sig())
	w.keys = t.TempDir()
	line := keyType + " " + base64.StdEncoding.EncodeToString(w.in.key) + " test\n"
	if err := os.WriteFile(filepath.Join(w.keys, "test.pub"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := grant.Open(privateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	if w.files, err = store.Files(StateDirs...); err != nil {
		t.Fatal(err)
	}
	w.state = NewState(w.files)
	w.reg, err = NewRegistry(RegistryConfig{State: w.state, Keys: w.keys,
		Taken: func() (map[int]string, error) { return map[int]string{990: "the gateway"}, nil },
		Alert: w.alert, Log: discard, lib: w.lib, rules: w.in.rules,
		lookup: func(name string) (int, error) {
			if name == testModule {
				return testUID, nil
			}
			return 0, errors.New("unknown user")
		}})
	if err != nil {
		t.Fatal(err)
	}
	m, err := Decode(w.in.manifest)
	if err != nil {
		t.Fatal(err)
	}
	w.activate(w.in.manifest, m.Scopes()...)
	w.put(availableFile, `{"domains":{"example.org":{"gateway-testmodule":"+"}},"accounts":{}}`)
	w.consent(ScopeMailSearch, ScopeMailRead)
	w.load()
	if _, ok := w.reg.Get(testModule); !ok {
		t.Fatalf("witness: the module is not active: %q", w.alerts)
	}
	w.tickets = NewTickets(func() time.Time { return w.now })
	w.judge = &Judge{Registry: w.reg, State: w.state, Log: discard}
	if w.session, err = w.tickets.OpenSession(testAccount, testAddress, "token-1"); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *world) alert(code, detail string) { w.alerts = append(w.alerts, code+": "+detail) }

func (w *world) load() {
	w.t.Helper()
	if err := w.reg.Load(); err != nil {
		w.t.Fatal(err)
	}
}

// writeModule puts a manifest and its signature where the gateway reads them.
func (w *world) writeModule(manifest, sig []byte) {
	w.t.Helper()
	dir := filepath.Join(w.lib, testModule)
	if err := os.WriteFile(filepath.Join(dir, "module.json"), manifest, 0o644); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "module.json.sig"), sig, 0o644); err != nil {
		w.t.Fatal(err)
	}
}

// put writes a file of the state, as the gateway's gestures will.
func (w *world) put(name, content string) {
	w.t.Helper()
	if err := w.files.Locked(func() error { return w.files.Write(name, []byte(content)) }); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) remove(name string) {
	w.t.Helper()
	if err := w.files.Locked(func() error { return w.files.Remove(name) }); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) json(v any) string {
	w.t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		w.t.Fatal(err)
	}
	return string(b)
}

// activate records the activation of the test module, of that manifest, with these scopes approved.
func (w *world) activate(manifest []byte, approved ...Scope) {
	sum := sha256.Sum256(manifest)
	w.put(recordFile(testModule), w.json(Record{ID: testModule, ManifestSHA: hex.EncodeToString(sum[:]),
		UID: testUID, Approved: approved, At: w.now, Gesture: "activate"}))
}

// consent records testAccount's consent to the test module, for these scopes.
func (w *world) consent(scopes ...Scope) {
	w.put(consentFile(testAccount), w.json(Consents{Account: testAccount, Modules: map[string]Consent{
		testModule: {Scopes: scopes, At: w.now, ProvedAt: w.now, TOTP: true}}}))
}

// issue gives a ticket of the test module for the session, for these scopes.
func (w *world) issue(scopes ...Scope) string {
	w.t.Helper()
	ticket, _, err := w.tickets.Issue(w.session, Mandate{Module: testModule, UID: testUID, Scopes: scopes,
		Purpose: PurposePanel})
	if err != nil {
		w.t.Fatal(err)
	}
	return ticket
}

// use gives the mandate of a ticket presented by the test module.
func (w *world) use(ticket string) Mandate {
	w.t.Helper()
	m, err := w.tickets.Use(ticket, testUID)
	if err != nil {
		w.t.Fatal(err)
	}
	return m
}
