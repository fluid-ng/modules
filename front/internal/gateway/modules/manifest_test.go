// SPDX-License-Identifier: AGPL-3.0-or-later

package modules

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func testManifest(t testing.TB) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "module.json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// with gives the test manifest with one top-level name set to a raw JSON value, or left out when
// the value is empty.
func with(t testing.TB, name, raw string) []byte {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(testManifest(t), &m); err != nil {
		t.Fatal(err)
	}
	if raw == "" {
		delete(m, name)
	} else {
		m[name] = json.RawMessage(raw)
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDecodeTheTestModule(t *testing.T) {
	m, err := Decode(testManifest(t))
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "gateway-testmodule" || m.User != "gateway-testmodule" || m.Version != "0.1.0" ||
		m.Binary != "/usr/lib/gateway-testmodule/gateway-testmodule" ||
		!slices.Equal(m.Required, []Scope{ScopeMailSearch, ScopeMailRead}) ||
		!slices.Equal(m.Scopes(), []Scope{ScopeMailSearch, ScopeMailRead, ScopeContactsRead, ScopeUserConfirm}) ||
		len(m.UI) != 1 || m.UI[0] != (Slot{"message.panel", "Test module", "/panel"}) ||
		m.BinarySHA[0] != 0x5f || m.BinarySHA[31] != 0x09 || m.Data != (Data{false, "none"}) ||
		!m.Core.Holds(APIVersion) {
		t.Fatalf("%+v", m)
	}
}

func TestDecodeRefusals(t *testing.T) {
	base := string(testManifest(t))
	llm := `{"required":["mail.read","llm.use"],"optional":[]}`
	cases := map[string][]byte{
		"empty":                  nil,
		"not an object":          []byte(`[]`),
		"null":                   []byte(`null`),
		"something after":        []byte(base + "{}"),
		"not UTF-8":              []byte(strings.Replace(base, "Eyona", "Ey\xffna", 1)),
		"larger than 64 KiB":     []byte(base + strings.Repeat(" ", MaxManifest)),
		"an unknown name":        with(t, "egress", `[]`),
		"a name in another case": []byte(strings.Replace(base, `"id"`, `"ID"`, 1)),
		"a name twice": []byte(strings.Replace(base,
			`"name": "Test module",`, `"name": "A", "name": "B",`, 1)),
		"binary missing":              with(t, "binary", ""),
		"data missing":                with(t, "data", ""),
		"a null name":                 with(t, "name", `null`),
		"a number for a name":         with(t, "name", `7`),
		"id in capitals":              with(t, "id", `"Gateway"`),
		"id with a dash first":        with(t, "id", `"-gateway"`),
		"id with two dashes":          with(t, "id", `"gateway--x"`),
		"id with a dot":               with(t, "id", `"../x"`),
		"id too long":                 with(t, "id", `"`+strings.Repeat("a", maxID+1)+`"`),
		"name empty":                  with(t, "name", `""`),
		"name with a control":         with(t, "name", `"a\u0007b"`),
		"name with an invisible":      with(t, "name", `"a\u200bb"`),
		"name with spaces around":     with(t, "name", `" a "`),
		"publisher too long":          with(t, "publisher", `"`+strings.Repeat("é", maxText+1)+`"`),
		"version of two numbers":      with(t, "version", `"1.0"`),
		"version with a leading zero": with(t, "version", `"01.0.0"`),
		"core without bounds":         with(t, "core", `"1.0"`),
		"core upside down":            with(t, "core", `">=2.0 <1.0"`),
		"core of one version":         with(t, "core", `">=1.0 <1.0"`),
		"core with <=":                with(t, "core", `">=1.0 <=2.0"`),
		"core with two spaces":        with(t, "core", `">=1.0  <2.0"`),
		"core with a third bound":     with(t, "core", `">=1.0 <2.0 <3.0"`),
		"core with a leading zero":    with(t, "core", `">=01 <2"`),
		"kind empty":                  with(t, "kind", `[]`),
		"kind unknown":                with(t, "kind", `["protocol","ui"]`),
		"kind twice":                  with(t, "kind", `["ui","ui"]`),
		"user in capitals":            with(t, "user", `"Gateway"`),
		"user too long":               with(t, "user", `"`+strings.Repeat("u", maxUser+1)+`"`),
		"socket not under /run":       with(t, "socket", `"/tmp/front.sock"`),
		"socket not clean":            with(t, "socket", `"/run/../etc/front.sock"`),
		"binary relative":             with(t, "binary", `"usr/lib/x"`),
		"binary with a space":         with(t, "binary", `"/usr/lib/a b"`),
		"binary_sha256 in capitals":   with(t, "binary_sha256", `"`+strings.ToUpper(strings.Repeat("ab", 32))+`"`),
		"binary_sha256 too short":     with(t, "binary_sha256", `"`+strings.Repeat("a", 63)+`"`),
		"binary_sha256 not hex":       with(t, "binary_sha256", `"`+strings.Repeat("g", 64)+`"`),
		"scopes empty":                with(t, "scopes", `{"required":[],"optional":[]}`),
		"scopes, an unknown one":      with(t, "scopes", `{"required":["mail.send"],"optional":[]}`),
		"scopes, one twice":           with(t, "scopes", `{"required":["mail.read"],"optional":["mail.read"]}`),
		"scopes, an unknown name":     with(t, "scopes", `{"required":["mail.read"],"optional":[],"extra":[]}`),
		"scopes, optional missing":    with(t, "scopes", `{"required":["mail.read"]}`),
		"models without llm.use":      with(t, "models", `["local"]`),
		"models unknown":              with(t, "models", `["cloud"]`),
		"events":                      with(t, "events", `["mail.received"]`),
		"events null":                 with(t, "events", `null`),
		"routes":                      with(t, "routes", `["/x"]`),
		"an origin":                   with(t, "origin", `"https://module.example"`),
		"data, an unknown name":       with(t, "data", `{"stores_content":false,"retention":"none","where":"x"}`),
		"data, retention empty":       with(t, "data", `{"stores_content":false,"retention":""}`),
		"data, stores_content a word": with(t, "data", `{"stores_content":"no","retention":"none"}`),
		"ui embed":                    with(t, "ui", `[{"slot":"embed","title":"x","path":"/x"}]`),
		"ui link.preview":             with(t, "ui", `[{"slot":"link.preview","title":"x","path":"/x"}]`),
		"ui, an unknown name":         with(t, "ui", `[{"slot":"chat","title":"x","path":"/x","frame":true}]`),
		"ui, a path with a query":     with(t, "ui", `[{"slot":"chat","title":"x","path":"/x?a=b"}]`),
		"ui, a path that climbs":      with(t, "ui", `[{"slot":"chat","title":"x","path":"/a/../b"}]`),
		"ui, a path escaped":          with(t, "ui", `[{"slot":"chat","title":"x","path":"/a%2fb"}]`),
		"ui, a slot twice": with(t, "ui",
			`[{"slot":"chat","title":"x","path":"/x"},{"slot":"chat","title":"y","path":"/x"}]`),
		"ui empty, kind ui":   with(t, "ui", `[]`),
		"ui missing, kind ui": with(t, "ui", ""),
	}
	cases["llm.use without models"] = with(t, "scopes", llm)
	cases["slots, kind without ui"] = with(t, "kind", `["service"]`)
	for name, b := range cases {
		if _, err := Decode(b); !errors.Is(err, ErrManifest) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// Witnesses: what the refusals above are not.
	var m map[string]json.RawMessage
	if err := json.Unmarshal(with(t, "scopes", llm), &m); err != nil {
		t.Fatal(err)
	}
	m["models"] = json.RawMessage(`["local","external"]`)
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{
		"llm.use with its models":        b,
		"events, routes and origin left": with(t, "events", ""),
		"routes left out":                with(t, "routes", ""),
		"origin left out":                with(t, "origin", ""),
		"core in majors":                 with(t, "core", `">=1 <2"`),
		"a pre-release":                  with(t, "version", `"0.1.0-rc.1"`),
		"a name of 100 characters":       with(t, "name", `"`+strings.Repeat("é", maxText)+`"`),
		"a slot of each kind": with(t, "ui",
			`[{"slot":"chat","title":"x","path":"/x"},{"slot":"assistant.panel","title":"y","path":"/y"}]`),
		"data, content kept for 30 days": with(t, "data", `{"stores_content":true,"retention":"P30D"}`),
		"the test module, spaces around": []byte("\n " + base + " \n"),
		"the scopes in the other order":  with(t, "scopes", `{"optional":["user.confirm"],"required":["mail.read"]}`),
		"calendar scopes, consented only": with(t, "scopes",
			`{"required":["calendar.read","calendar.freebusy"],"optional":[]}`),
	} {
		if _, err := Decode(b); err != nil {
			t.Errorf("witness %s: %v", name, err)
		}
	}
}

func TestRange(t *testing.T) {
	cases := []struct {
		core, version string
		holds         bool
	}{
		{">=1.0 <2.0", "1.0", true},
		{">=1.0 <2.0", "1.9", true},
		{">=1.0 <2.0", "2.0", false},
		{">=1 <2", "1.0", true},
		{">=1 <2", "1.5", true},
		{">=1.2 <2", "1.0", false},
		{">=1.2 <2", "1.2", true},
		{">=0.9 <1.0", "1.0", false},
		{">=1.0 <2.0", "1", true},
		{">=1.0 <2.0", "x", false},
	}
	for _, c := range cases {
		r, err := ParseRange(c.core)
		if err != nil || r.Holds(c.version) != c.holds {
			t.Errorf("%s holds %s: %v %v", c.core, c.version, !c.holds, err)
		}
	}
}

// The refusal's text never carries more than a short, printable part of what the manifest says.
func TestRefusalIsShort(t *testing.T) {
	// A name of the manifest, in JSON: a thousand letters, then BEL escaped.
	long := strings.Repeat("x", 1000) + `\u0007`
	_, err := Decode(bytes.Replace(testManifest(t), []byte(`"id"`), []byte(`"`+long+`"`), 1))
	if err == nil || len(err.Error()) > 200 || strings.ContainsRune(err.Error(), 7) ||
		!strings.Contains(err.Error(), "is not a name of the manifest") {
		t.Fatalf("%q", err)
	}
}
