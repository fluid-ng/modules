// SPDX-License-Identifier: AGPL-3.0-or-later

package garde

import (
	"bufio"
	"encoding/json"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// waiting.txt is the French the sources still hold, one line for each literal: the file, a tab, the text
// as Go quotes it (a text twice in a file is two lines). It only shrinks. A literal that is not in it fails
// here, named; a line of it with no literal left fails too, until the list is written again
// (GARDE_ECRIRE=1 go test ./internal/i18n/garde), so that what was won cannot be lost. The day the list
// is empty, the sources have no French left.
const waiting = "waiting.txt"

// exemptions.txt is French that stays, with its reason and the date it was written: the file, a tab,
// the text as Go quotes it, a tab, the reason, a tab, the date. A literal named there is not French
// waiting to go; one that is not in the sources any more fails here, so that an exemption does not
// outlive what it covered. A text twice in a file is two lines.
const exemptions = "exemptions.txt"

func entries(hits []Hit) []string {
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.File + "\t" + strconv.Quote(h.Text)
	}
	sort.Strings(out)
	return out
}

func readWaiting(t *testing.T) map[string]int {
	f, err := os.Open(waiting)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	m := map[string]int{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "#") || strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		m[sc.Text()]++
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return m
}

// readExemptions reads exemptions.txt as readWaiting reads the list, but keeps only the first two
// fields of each line; a line without a reason or a date is an error.
func readExemptions(t *testing.T) map[string]int {
	f, err := os.Open(exemptions)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	m := map[string]int{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "#") || strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		fields := strings.Split(sc.Text(), "\t")
		if len(fields) != 4 || fields[2] == "" || len(fields[3]) != len("2006-01-02") {
			t.Errorf("%s: a line needs a file, a text, a reason and a date: %q", exemptions, sc.Text())
			continue
		}
		m[fields[0]+"\t"+fields[1]]++
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return m
}

// learnFrench gives the guard the words of the French catalogue for the length of a test.
func learnFrench(t *testing.T) {
	b, err := os.ReadFile("../locales/fr.json")
	if err != nil {
		t.Fatal(err)
	}
	var fr map[string]string
	if err := json.Unmarshal(b, &fr); err != nil {
		t.Fatal(err)
	}
	Learn(fr)
	t.Cleanup(func() { Learn(nil) })
}

// The words that N111 found in the sources, French and alone, are seen once the catalogue is learned: a
// label of one word is as French as a sentence. English ones that look alike are not.
func TestSeesTheLabelsOfOneWord(t *testing.T) {
	learnFrench(t)
	for _, w := range []string{"Agenda", "Refuser", "Provisoire", "Accepter", "Bleu", "Principal", "Suppr", "Courrier"} {
		if !French(w) {
			t.Errorf("not seen: %q", w)
		}
	}
	for _, w := range []string{"Calendar", "Decline", "Blue", "Mail", "agenda", "ID"} {
		if French(w) {
			t.Errorf("seen as French: %q", w)
		}
	}
}

func TestNoNewFrenchInTheSources(t *testing.T) {
	learnFrench(t)
	hits, err := Scan("../../..", "cmd", "internal")
	if err != nil {
		t.Fatal(err)
	}
	exempt := readExemptions(t)
	var have []string
	for _, e := range entries(hits) {
		if exempt[e] > 0 {
			exempt[e]--
			continue
		}
		have = append(have, e)
	}
	var outlived []string
	for e, n := range exempt {
		for ; n > 0; n-- {
			outlived = append(outlived, e)
		}
	}
	sort.Strings(outlived)
	for _, e := range outlived {
		t.Errorf("exempted, and no longer in the sources: %s", e)
	}
	if os.Getenv("GARDE_ECRIRE") == "1" {
		b := "# French left in the sources, a line for each literal: see attente_test.go. Only to shrink.\n" +
			strings.Join(have, "\n") + "\n"
		if err := os.WriteFile(waiting, []byte(b), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want := readWaiting(t)
	for _, e := range have {
		if want[e] > 0 {
			want[e]--
			continue
		}
		t.Errorf("French not in the list: %s", e)
	}
	var gone []string
	for e, n := range want {
		for ; n > 0; n-- {
			gone = append(gone, e)
		}
	}
	sort.Strings(gone)
	for _, e := range gone {
		t.Errorf("no longer in the sources, the list still names it (write it again, GARDE_ECRIRE=1): %s", e)
	}
}
