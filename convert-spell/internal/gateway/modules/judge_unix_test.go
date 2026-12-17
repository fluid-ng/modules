// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build unix

package modules

import (
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/tools"
)

// The scopes in force: those of the manifest the administrator approved and the account consented
// to; then a call is judged for its scope, against them and against the ticket's.
func TestInForce(t *testing.T) {
	w := newWorld(t)
	_, _, scopes, p := w.judge.InForce(testModule, testAccount, testAddress)
	if p != nil || !slices.Equal(scopes, []Scope{ScopeMailSearch, ScopeMailRead}) {
		t.Fatalf("witness: %v %v", scopes, p)
	}
	m := w.use(w.issue(scopes...))
	if _, _, p := w.judge.Check(m, ScopeMailRead); p != nil {
		t.Fatalf("witness, a call: %v", p)
	}
	// Approved, consented, but not in the manifest: never in force.
	w.activate(w.in.manifest, ScopeMailSearch, ScopeMailRead, ScopeDirectorySearch)
	w.consent(ScopeMailSearch, ScopeMailRead, ScopeDirectorySearch)
	w.load()
	if _, _, scopes, _ := w.judge.InForce(testModule, testAccount, testAddress); slices.Contains(scopes,
		ScopeDirectorySearch) {
		t.Fatalf("a scope outside the manifest: %v", scopes)
	}
}

// A scope the manifest asks, approved, but not consented to: scope_not_granted, even under a
// ticket that names it.
func TestScopeNotConsented(t *testing.T) {
	w := newWorld(t)
	m := w.use(w.issue(ScopeMailSearch, ScopeMailRead, ScopeContactsRead))
	if _, _, p := w.judge.Check(m, ScopeMailSearch); p != nil {
		t.Fatalf("witness: %v", p)
	}
	if _, _, p := w.judge.Check(m, ScopeContactsRead); p == nil || p.Code != tools.CodeScopeNotGranted {
		t.Fatalf("contacts.read not consented: %v", p)
	}
	// Consented now, but approved no more: refused at the next call, the ticket still live.
	w.consent(ScopeMailSearch, ScopeMailRead, ScopeContactsRead)
	if _, _, p := w.judge.Check(m, ScopeContactsRead); p != nil {
		t.Fatalf("witness, consented: %v", p)
	}
	w.activate(w.in.manifest, ScopeMailSearch, ScopeMailRead)
	w.load()
	if _, _, p := w.judge.Check(m, ScopeContactsRead); p == nil || p.Code != tools.CodeScopeNotGranted {
		t.Fatalf("approval withdrawn: %v", p)
	}
	// A scope in force now, but not when the ticket was issued.
	m2 := w.use(w.issue(ScopeMailSearch))
	if _, _, p := w.judge.Check(m2, ScopeMailRead); p == nil || p.Code != tools.CodeScopeNotGranted {
		t.Fatalf("outside the ticket: %v", p)
	}
}

// Every refusal of the order, each after its witness: the first check that fails is the answer.
func TestCheckOrder(t *testing.T) {
	cases := []struct {
		name string
		code string
		edit func(w *world)
	}{
		{"every module cut", tools.CodeUnavailable, func(w *world) { w.put(offFile, "") }},
		{"not active", tools.CodeUnauthenticated, func(w *world) { w.remove(recordFile(testModule)); w.load() }},
		{"no line for the domain", tools.CodeUnauthenticated, func(w *world) {
			w.put(availableFile, `{"domains":{"example.net":{"gateway-testmodule":"+"}},"accounts":{}}`)
		}},
		{"offered off to the domain", tools.CodeUnauthenticated, func(w *world) {
			w.put(availableFile, `{"domains":{"example.org":{"gateway-testmodule":"-"}},"accounts":{}}`)
		}},
		{"offered off to the account", tools.CodeUnauthenticated, func(w *world) {
			w.put(availableFile, `{"domains":{"example.org":{"gateway-testmodule":"!"}},`+
				`"accounts":{"user@example.org":{"gateway-testmodule":"-"}}}`)
		}},
		{"no consent", tools.CodeConsentRequired, func(w *world) { w.remove(consentFile(testAccount)) }},
		{"another module's consent", tools.CodeConsentRequired, func(w *world) {
			w.put(consentFile(testAccount), w.json(Consents{Account: testAccount, Modules: map[string]Consent{
				"other-module": {Scopes: []Scope{ScopeMailRead}, At: w.now}}}))
		}},
		{"availability unreadable", tools.CodeUnavailable, func(w *world) { w.put(availableFile, `{"domains":[]}`) }},
		{"consents unreadable", tools.CodeUnavailable, func(w *world) { w.put(consentFile(testAccount), `{`) }},
		{"consents of another account", tools.CodeUnavailable, func(w *world) {
			w.put(consentFile(testAccount), w.json(Consents{Account: "acc-2", Modules: map[string]Consent{}}))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			m := w.use(w.issue(ScopeMailRead))
			if _, _, p := w.judge.Check(m, ScopeMailRead); p != nil {
				t.Fatalf("witness: %v", p)
			}
			c.edit(w)
			if _, _, p := w.judge.Check(m, ScopeMailRead); p == nil || p.Code != c.code {
				t.Fatalf("got %v, want %s", p, c.code)
			}
		})
	}
}

// Mandatory or on, by the account's line or its domain's: offered. The account's line wins.
func TestAvailableLines(t *testing.T) {
	for name, file := range map[string]string{
		"mandatory for the domain": `{"domains":{"example.org":{"gateway-testmodule":"!"}},"accounts":{}}`,
		"on for the account, off for the domain": `{"domains":{"example.org":{"gateway-testmodule":"-"}},` +
			`"accounts":{"user@example.org":{"gateway-testmodule":"+"}}}`,
		"on for the account alone": `{"domains":{},"accounts":{"user@example.org":{"gateway-testmodule":"+"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.put(availableFile, file)
			if _, _, _, p := w.judge.InForce(testModule, testAccount, testAddress); p != nil {
				t.Fatal(p)
			}
		})
	}
}

// A ticket issued to the module's uid, whose user has another uid at the next vouching: refused.
func TestCheckUIDChanged(t *testing.T) {
	w := newWorld(t)
	m := w.use(w.issue(ScopeMailRead))
	m.UID++
	if _, _, p := w.judge.Check(m, ScopeMailRead); p == nil || p.Code != tools.CodeUnauthenticated {
		t.Fatalf("got %v", p)
	}
}
