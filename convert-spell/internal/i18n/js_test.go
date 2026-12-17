// SPDX-License-Identifier: AGPL-3.0-or-later

package i18n

import (
	"encoding/json"
	"html/template"
	"reflect"
	"strings"
	"testing"
)

func TestJSKeys(t *testing.T) {
	src := `
var a = T("Open");
var b = Tf('It is %s o\'clock', now) + Nf(n, "%d file", "%d files");
var c = N(items.length, "one|file", 'many "files"');
var d = x.T("not a call") + isT("nor this") + Tab("nor") + T("tab\tand é and \x41");
var e = T(name);
var f = T("a" + "b");
var g = Nf(count(a, b), "%d one", other);
var h = T(
  "Over two lines");
var i = Tf('in %s', a || T('inner'));
`
	keys, bad := JSKeys(src)
	want := []string{"Open", "It is %s o'clock", "%d file", "%d files", "one|file", `many "files"`, "tab\tand é and A", "Over two lines", "in %s", "inner"}
	if !reflect.DeepEqual(keys, want) {
		t.Errorf("keys %q, want %q", keys, want)
	}
	if !reflect.DeepEqual(bad, []int{6, 7, 8}) {
		t.Errorf("not literal at lines %v, want [6 7 8]", bad)
	}
}

// What a page hands its scripts is written by html/template, which escapes it: no key or translation can close the
// script block or open another.
func TestScriptTableIsEscaped(t *testing.T) {
	l := &Lang{code: "fr", table: map[string]string{
		"close</script><script>alert(1)</script>": "ferme</script><!-- <script>",
		"plain": "texte « d’un\nmessage » & <b>",
	}}
	tpl := template.Must(template.New("p").Parse(`<script type="application/json" id="i18n">{{.}}</script>`))
	var out strings.Builder
	if err := tpl.Execute(&out, l.ScriptTable([]string{"close</script><script>alert(1)</script>", "plain", "missing"})); err != nil {
		t.Fatal(err)
	}
	page := out.String()
	if strings.Count(strings.ToLower(page), "</script>") != 1 || strings.Contains(page, "<!--") || strings.Count(page, "<script") != 1 {
		t.Fatalf("the block is not closed once: %s", page)
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(page, `<script type="application/json" id="i18n">`), "</script>")
	var back struct {
		Lang string
		T    map[string]string
	}
	if err := json.Unmarshal([]byte(inner), &back); err != nil {
		t.Fatalf("%v: %s", err, inner)
	}
	if back.Lang != "fr" || len(back.T) != 2 || back.T["plain"] != "texte « d’un\nmessage » & <b>" ||
		back.T["close</script><script>alert(1)</script>"] != "ferme</script><!-- <script>" {
		t.Errorf("%+v", back)
	}
}

func TestScriptTableOfEnglish(t *testing.T) {
	for _, l := range []*Lang{nil, English} {
		table := l.ScriptTable([]string{"Open"})
		if table["lang"] != "en" || len(table["t"].(map[string]string)) != 0 {
			t.Errorf("%+v", table)
		}
	}
}
