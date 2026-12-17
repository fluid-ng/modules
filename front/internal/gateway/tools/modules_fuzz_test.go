// SPDX-License-Identifier: AGPL-3.0-or-later

package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/perimeter"
)

// FuzzModuleCall throws any arguments at every tool of a module, as the bodies of the modules'
// routes and of their /v1/mcp bring them, on the Go core: no crash, only known problems, nothing
// outside the perimeter, nothing of the other account.
func FuzzModuleCall(f *testing.F) {
	fx := newGoFixture(f, perimeter.Perimeter{}, allScopes...)
	fx.core.AddCard(fx.acctA, map[string]any{"name": map[string]any{"full": "Jeanne Dupont"}})
	fx.core.AddCard(fx.acctB, map[string]any{"name": map[string]any{"full": "Carte-de-B"},
		"emails": map[string]any{"e": map[string]any{"address": "carte-de-b@example.test"}}})
	fx.core.AddEntry(core.Entry{Kind: core.EntryGroup, Name: "Achats", Address: "achats@example.test"})
	for _, s := range []string{`{}`, `null`, `[]`, `{"id":7}`, `{"id":"thr_x"}`, `{"id":"ctc_x"}`,
		idArg(fx.seal(opaque.Message, fx.seed.Ordinary)), idArg(fx.seal(opaque.Thread, "-"+fx.seed.Ordinary)),
		`{"text":"dupont","limit":2}`, `{"text":"achats","cursor":"cur_x"}`, `{"limit":51}`, `{"text":"carte"}`,
		`{"text":"` + strings.Repeat("a ", 33) + `"}`, `{"max_chars":100,"id":""}`,
		`{"text":"` + string(rune(0x202e)) + `"}`} {
		f.Add(s)
	}
	outside := map[string]bool{}
	for _, id := range fx.outside() {
		outside[fx.seal(opaque.Message, id)] = true
	}
	f.Fuzz(func(t *testing.T, args string) {
		for _, tool := range ModuleCatalog(allScopes) {
			out, p := ModuleCall(context.Background(), fx.env, tool.Name, json.RawMessage(args))
			if p != nil {
				if _, ok := statuses[p.Code]; !ok {
					t.Fatalf("%s: unknown code %q", tool.Name, p.Code)
				}
				continue
			}
			b, err := json.Marshal(out.Value)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(b, []byte("Carte-de-B")) || bytes.Contains(b, []byte("carte-de-b@")) {
				t.Fatalf("%s %s: the other account's card", tool.Name, args)
			}
			for id := range outside {
				if bytes.Contains(b, []byte(id)) {
					t.Fatalf("%s %s: a message outside the perimeter", tool.Name, args)
				}
			}
		}
		if len(fx.alarms) != 0 {
			t.Fatalf("alarms on a sound core: %v", fx.alarms)
		}
	})
}

// FuzzStrict throws any body at Strict, as a proposal's: a body it takes is one JSON object, whose
// names are among those allowed, as written; what it reads is what encoding/json reads of it.
func FuzzStrict(f *testing.F) {
	for _, s := range []string{`{"kind":"reply","text":"a"}`, `{"Kind":"reply"}`, `{"kind":"a","kind":"b"}`,
		`{} x`, `[]`, `{"text":"a"} {}`, `{"message":null}`, ` {"text":"a"} `, `{"text":1}`,
		"{}\f", "\f{}", "{}\v", "{}\u00a0", "\n{}\r\n"} {
		f.Add([]byte(s))
	}
	allowed := map[string]bool{"kind": true, "message": true, "text": true}
	type body struct {
		Kind    string `json:"kind"`
		Message string `json:"message"`
		Text    string `json:"text"`
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		var v body
		if !Strict(b, allowed, &v) {
			return
		}
		var m map[string]json.RawMessage
		if !json.Valid(b) || json.Unmarshal(b, &m) != nil {
			t.Fatalf("taken, not one object: %q", b)
		}
		for k := range m {
			if !allowed[k] {
				t.Fatalf("taken with the name %q: %q", k, b)
			}
		}
		var w body
		if json.Unmarshal(b, &w) != nil || w != v {
			t.Fatalf("read %+v, encoding/json %+v: %q", v, w, b)
		}
	})
}
