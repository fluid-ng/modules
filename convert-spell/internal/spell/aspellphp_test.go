// SPDX-License-Identifier: AGPL-3.0-or-later

package spell

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// TestSameAsAspellPHP replays answers recorded from the real aspell.php (testdata/aspell-php.json)
// against the handler and a real aspell. It needs the dictionaries of the recording (aspell-fr
// 0.50-3, aspell-en 2018.04.16), so it runs only when SPELL_ASPELL names the aspell program:
//
//	SPELL_ASPELL=/usr/bin/aspell go test -run TestSameAsAspellPHP ./internal/spell
//
// Expected differences, and only those: at most MaxSuggestions suggestions; the failure message;
// the typographic apostrophe, which aspell.php split on (cases fr-apostrophe-*).
func TestSameAsAspellPHP(t *testing.T) {
	path := os.Getenv("SPELL_ASPELL")
	if path == "" {
		t.Skip("SPELL_ASPELL not set: no real aspell to compare with")
	}
	raw, err := os.ReadFile("testdata/aspell-php.json")
	if err != nil {
		t.Fatal(err)
	}
	var rec struct {
		Cases []struct {
			ID, Dictionary, Text, Ignore string
			IgnoreAllCaps                bool
			Status                       int
			Body                         string
		}
	}
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatal(err)
	}
	checker, err := NewChecker(Engine{Kind: "aspell", Path: path}, []string{"fr", "fr_FR", "en", "en_US"}, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer checker.Close()
	h := NewHandler(Handler{Speller: checker})

	for _, c := range rec.Cases {
		t.Run(c.ID, func(t *testing.T) {
			if strings.HasPrefix(c.ID, "fr-apostrophe") {
				t.Skip("aspell.php split on the typographic apostrophe; we do not")
			}
			var ignore []string
			if c.Ignore != "" {
				ignore = strings.Split(c.Ignore, ",")
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, mailboxdForm(c.Dictionary, c.Text, ignore, c.IgnoreAllCaps))
			if w.Code != c.Status {
				t.Fatalf("status %d, aspell.php gave %d", w.Code, c.Status)
			}
			if c.Status != http.StatusOK {
				return
			}
			if got, want := w.Body.String(), capSuggestions(c.Body, h.MaxSuggestions); got != want {
				t.Errorf("body\n%q\naspell.php, capped\n%q", got, want)
			}
		})
	}
}

// capSuggestions keeps the first n suggestions of each "word:s1,s2" line.
func capSuggestions(body string, n int) string {
	var b strings.Builder
	for line := range strings.SplitSeq(body, "\n") {
		if line == "" {
			continue
		}
		word, list, _ := strings.Cut(line, ":")
		sugs := strings.Split(list, ",")
		if list == "" {
			sugs = nil
		}
		if len(sugs) > n {
			sugs = sugs[:n]
		}
		b.WriteString(word)
		b.WriteByte(':')
		b.WriteString(strings.Join(sugs, ","))
		b.WriteByte('\n')
	}
	return b.String()
}
