// SPDX-License-Identifier: AGPL-3.0-or-later

package i18n

import (
	"html/template"
	"strings"
	"testing"
)

// The point of one set per language: t works in a range, a with and a sub-template called with other data.
func TestSetTranslatesEverywhere(t *testing.T) {
	withTable(t, "xx", map[string]string{"Open": "Ouvrir", "%d failure": "%d échec", "%d failures": "%d échecs", "<b>": "<i>"})
	const page = `{{define "row"}}[{{t "Open"}}]{{end}}` +
		`{{range .Rows}}{{t "Open"}}{{end}}|{{with .One}}{{t "Open"}}{{end}}|{{template "row" .One}}|{{nf .N "%d failure" "%d failures"}}|{{t "<b>"}}`
	set, err := NewSet(func(f template.FuncMap) (*template.Template, error) {
		return template.New("").Funcs(f).Parse(page)
	})
	if err != nil {
		t.Fatal(err)
	}
	data := map[string]any{"Rows": []int{1, 2}, "One": 7, "N": 2}
	run := func(l *Lang) string {
		var b strings.Builder
		if err := set.For(l).Execute(&b, data); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	xx, _ := Lookup("xx")
	if got, want := run(xx), "OuvrirOuvrir|Ouvrir|[Ouvrir]|2 échecs|&lt;i&gt;"; got != want {
		t.Errorf("xx: %q, want %q (a translation is text, escaped)", got, want)
	}
	if got, want := run(English), "OpenOpen|Open|[Open]|2 failures|&lt;b&gt;"; got != want {
		t.Errorf("en: %q, want %q", got, want)
	}
	if got := run(nil); got != run(English) {
		t.Errorf("nil: %q", got)
	}
}

func TestSetFailsOnABadTemplate(t *testing.T) {
	if _, err := NewSet(func(f template.FuncMap) (*template.Template, error) {
		return template.New("").Funcs(f).Parse("{{")
	}); err == nil {
		t.Error("a template that does not parse is an error at start")
	}
}
