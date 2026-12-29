// Copyright (C) 2026 Christophe BAILLON <cb@eyona.com> and <dev@fluid-ng.com>
// SPDX-License-Identifier: AGPL-3.0-or-later

package i18n

import (
	"encoding/json"
	"strconv"
	"testing"
)

// A language that can be chosen has a translation for every key French has: French is checked against the
// sources (internal/i18n/garde), so it is the list of what the programs say. A draft language is not held
// to it: it enters this list by the commit that removes it from drafts.
func TestVisibleLanguagesAreComplete(t *testing.T) {
	table := func(code string) map[string]string {
		raw, err := files.ReadFile("locales/" + code + ".json")
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]string{}
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("%s: %v", code, err)
		}
		return m
	}
	fr := table("fr")
	for _, code := range Available() {
		if code == "en" || code == "fr" {
			continue
		}
		have := table(code)
		var missing []string
		for k := range fr {
			if have[k] == "" {
				missing = append(missing, strconv.Quote(k))
			}
		}
		if len(missing) > 0 {
			t.Errorf("%s: %d texts missing, among them %v", code, len(missing), missing[:min(5, len(missing))])
		}
	}
}
