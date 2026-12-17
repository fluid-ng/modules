// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"flag"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The names before the renaming, -etat and -marqueur, still set -status and -marker; the help names only the new
// ones, in the language asked.
func TestOptionsOldNames(t *testing.T) {
	for _, args := range [][]string{{"-etat", "unix:/x.sock", "-marqueur", "/m"}, {"-status=unix:/x.sock", "-marker", "/m"}} {
		fs := flag.NewFlagSet("convert", flag.ContinueOnError)
		o := newOptions(fs, i18n.English)
		if err := fs.Parse(args); err != nil {
			t.Fatal(err)
		}
		if o.status != "unix:/x.sock" || o.marker != "/m" {
			t.Fatalf("%v: %+v", args, o)
		}
	}
	fr, ok := i18n.Lookup("fr")
	if !ok {
		t.Fatal("no French")
	}
	for _, c := range []struct {
		l    *i18n.Lang
		says string
	}{{i18n.English, "path to the LibreOffice launcher"}, {fr, "chemin du lanceur de LibreOffice"}} {
		fs := flag.NewFlagSet("convert", flag.ContinueOnError)
		newOptions(fs, c.l)
		var help bytes.Buffer
		fs.SetOutput(&help)
		fs.Usage()
		s := help.String()
		if !strings.Contains(s, "-status") || !strings.Contains(s, "-marker") || !strings.Contains(s, c.says) ||
			strings.Contains(s, "-etat") || strings.Contains(s, "-marqueur") {
			t.Errorf("%s", s)
		}
	}
}
