// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// traceN writes n lines, their detail being their number.
func (ta *testAgent) traceN(t *testing.T, from, n int, detail string) {
	t.Helper()
	for i := from; i < from+n; i++ {
		if err := ta.Trace(Event{Action: "essai.ligne", Detail: strconv.Itoa(i) + detail}); err != nil {
			t.Fatal(err)
		}
	}
}

func appendRaw(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

func details(events []Event) []string {
	var out []string
	for _, e := range events {
		out = append(out, e.Detail)
	}
	return out
}

// The last whole lines of the journal, the latest first. A line that is not one of the journal is
// counted; a last line without its line break is left.
func TestTail(t *testing.T) {
	ta := newTestAgent(t, newMailboxd(t, granting(infoOK, nil)))
	if got, unread, err := ta.Journal.Tail(MaxEvents); err != nil || got == nil || len(got) != 0 || unread != 0 {
		t.Fatalf("vide : %v %d %v", got, unread, err)
	}
	ta.traceN(t, 0, 3, "")
	got, unread, err := ta.Journal.Tail(MaxEvents)
	if err != nil || unread != 0 || strings.Join(details(got), ",") != "2,1,0" {
		t.Fatalf("trois : %v %d %v", details(got), unread, err)
	}
	if e := got[0]; e.T == "" || e.ID == "" || e.Prev == "" || e.Action != "essai.ligne" {
		t.Errorf("ligne : %+v", e)
	}

	ta.traceN(t, 3, 57, "")
	got, unread, err = ta.Journal.Tail(MaxEvents)
	if err != nil || unread != 0 || len(got) != MaxEvents || got[0].Detail != "59" || got[MaxEvents-1].Detail != "10" {
		t.Fatalf("soixante : %v %d %v", details(got), unread, err)
	}

	// Lines that are not lines of the journal: counted, not given.
	appendRaw(t, ta.journal, "pas une ligne\n{\"a\":1}\n\n{\"action\":\"essai.ligne\"}\n{\"t\":\"2026-11-30T03:00:00.000Z\"}\n")
	ta.traceN(t, 60, 1, "")
	got, unread, err = ta.Journal.Tail(MaxEvents)
	if err != nil || unread != 5 || len(got) != MaxEvents || got[0].Detail != "60" || got[1].Detail != "59" {
		t.Fatalf("illisibles : %v %d %v", details(got), unread, err)
	}
	// Fewer asked: the reading stops there, and what comes before is not read.
	if got, unread, err := ta.Journal.Tail(1); err != nil || unread != 0 || len(got) != 1 || got[0].Detail != "60" {
		t.Fatalf("une : %v %d %v", details(got), unread, err)
	}

	// A last line being written is left, and not counted.
	appendRaw(t, ta.journal, `{"t":"2026-11-30T03:00:00.000Z","id":"x","prec":"y","action":"essai.ligne","detail":"coupée"}`)
	got, unread, err = ta.Journal.Tail(MaxEvents)
	if err != nil || unread != 5 || got[0].Detail != "60" {
		t.Fatalf("en cours : %v %d %v", details(got), unread, err)
	}
}

// At most tailBytes are read at the end: the line cut at the start of the block is left, and not
// counted.
func TestTailBounded(t *testing.T) {
	ta := newTestAgent(t, newMailboxd(t, granting(infoOK, nil)))
	long := " " + strings.Repeat("x", 2000)
	ta.traceN(t, 0, 150, long)
	fi, err := os.Stat(ta.journal)
	if err != nil || fi.Size() <= tailBytes {
		t.Fatalf("journal de %d octets, %v", fi.Size(), err)
	}
	got, unread, err := ta.Journal.Tail(1000)
	if err != nil || unread != 0 || len(got) == 0 || len(got) >= 150 || got[0].Detail != "149"+long {
		t.Fatalf("%d lignes, %d illisibles, %v", len(got), unread, err)
	}
	var size int
	for _, e := range got {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		size += len(b) + 1
	}
	if size > tailBytes {
		t.Errorf("%d octets lus", size)
	}
	// The oldest line given follows the one cut, which is not given.
	first := got[len(got)-1].Detail
	n, err := strconv.Atoi(strings.TrimSuffix(first, long))
	if err != nil || n == 0 || len(got) != 150-n {
		t.Errorf("la plus ancienne : %q, %d lignes", first[:5], len(got))
	}
	if got, _, err := ta.Journal.Tail(MaxEvents); err != nil || len(got) != MaxEvents || got[MaxEvents-1].Detail != "100"+long {
		t.Errorf("cinquante : %d %v", len(got), err)
	}
}

// The journal is read without following a link, and a journal that is not there is an error.
func TestTailRefuses(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "vrai.jsonl")
	if err := os.WriteFile(real, []byte(`{"t":"2026-11-30T03:00:00.000Z","id":"x","prec":"y","action":"a"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "acme.jsonl")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if got, _, err := (&Journal{path: link}).Tail(MaxEvents); err == nil {
		t.Errorf("lien suivi : %+v", got)
	}
	if got, _, err := (&Journal{path: real}).Tail(MaxEvents); err != nil || len(got) != 1 {
		t.Errorf("fichier : %+v %v", got, err)
	}
	if _, _, err := (&Journal{path: filepath.Join(dir, "absent")}).Tail(MaxEvents); err == nil {
		t.Error("absent lu")
	}
	// Nothing but lines that are not the journal's: no line, not none.
	bad := filepath.Join(dir, "illisible.jsonl")
	if err := os.WriteFile(bad, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, unread, err := (&Journal{path: bad}).Tail(MaxEvents); err != nil || got == nil || len(got) != 0 || unread != 1 {
		t.Errorf("illisible : %v %d %v", got, unread, err)
	}
}

// GET /evenements: the last lines, under the right to read. A reading writes nothing; a refusal
// is written, as everywhere.
func TestReadEvents(t *testing.T) {
	ta := newTestAgent(t, newMailboxd(t, granting(infoOK, nil)))
	w := ta.do("GET", "/evenements", "jeton-essai", "")
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"evenements":[],"illisibles":0}` {
		t.Fatalf("vide : %d %s", w.Code, w.Body)
	}
	ta.traceN(t, 0, 2, "")
	before := len(ta.lines(t))
	w = ta.do("GET", "/evenements", "jeton-essai", "")
	var ans struct {
		Events []Event `json:"evenements"`
		Unread *int    `json:"illisibles"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &ans); err != nil || w.Code != http.StatusOK || ans.Unread == nil || *ans.Unread != 0 ||
		strings.Join(details(ans.Events), ",") != "1,0" {
		t.Fatalf("%d %s %v", w.Code, w.Body, err)
	}
	if after := len(ta.lines(t)); after != before {
		t.Errorf("lecture écrite : %d lignes, puis %d", before, after)
	}
	// Past 50 lines, the last 50; a line that is not the journal's is counted.
	ta.traceN(t, 2, 58, "")
	appendRaw(t, ta.journal, "pas une ligne\n")
	ans.Events, ans.Unread = nil, nil
	w = ta.do("GET", "/evenements", "jeton-essai", "")
	if err := json.Unmarshal(w.Body.Bytes(), &ans); err != nil || len(ans.Events) != MaxEvents || ans.Events[0].Detail != "59" ||
		ans.Unread == nil || *ans.Unread != 1 {
		t.Fatalf("soixante : %d %v %v", len(ans.Events), ans.Unread, err)
	}
	if w := ta.do("GET", "/evenements", "", ""); w.Code != http.StatusUnauthorized || refusalOf(t, w).Reason != ReasonSession {
		t.Errorf("sans jeton : %d %s", w.Code, w.Body)
	}
	if w := ta.do("POST", "/evenements", "jeton-essai", ""); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST : %d", w.Code)
	}

	// A journal that no longer reads: 500 lecture, and the agent goes on.
	if err := os.Remove(ta.journal); err != nil {
		t.Fatal(err)
	}
	w = ta.do("GET", "/evenements", "jeton-essai", "")
	if rf := refusalOf(t, w); w.Code != http.StatusInternalServerError || rf.Reason != ReasonRead ||
		!strings.HasPrefix(rf.Message, "the agent's journal cannot be read") || len(ta.stopCalls()) != 0 {
		t.Errorf("illisible : %d %s", w.Code, w.Body)
	}
}

func TestReadEventsRight(t *testing.T) {
	m := newMailboxd(t, granting(infoOK, map[string]string{RightRead: `{"Body":{"CheckRightResponse":{"allow":false}}}`}))
	ta := newTestAgent(t, m)
	ta.traceN(t, 0, 2, "")
	w := ta.do("GET", "/evenements", "jeton-essai", "")
	if rf := refusalOf(t, w); w.Code != http.StatusForbidden || rf.Reason != ReasonRight || rf.Right != RightRead {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), `"evenements"`) {
		t.Errorf("événements donnés : %s", w.Body)
	}
	lines := ta.lines(t)
	if e := lines[len(lines)-1]; e.Action != ActionRead || e.Result != ResultRefused || e.Admin == nil {
		t.Errorf("refus : %+v", e)
	}
}
