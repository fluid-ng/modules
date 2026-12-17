// SPDX-License-Identifier: AGPL-3.0-or-later

package auditchain

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testdata holds a log written by the console's audit code before this package existed (commit
// 4e6ab5d3): audit.jsonl-20261128, rotated, then audit.jsonl, with a line cut by an interrupted write
// and the journal.reprise line after it. It is frozen: the format must not move by a byte, and the
// logs already written must keep verifying.
var frozen = map[string]string{
	"audit.jsonl-20261128": "2682514eee437f314b4c2eefd63563d67c617ad5047affc0560086c8f04a9d74",
	"audit.jsonl":          "836da25964e3838ef82b269703b05c601df0877205da99363e1adfa0c1f598dd",
}

// frozenCopy copies the frozen log into a new directory, and returns the path of its current file.
func frozenCopy(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, sum := range frozen {
		b, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		if got := sha256.Sum256(b); hex.EncodeToString(got[:]) != sum {
			t.Fatalf("testdata/%s a changé", name)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "audit.jsonl")
}

func lines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

// event builds a line the way the console and the agent do: fields in order, "prec" third.
func event(id, action string) Line {
	return func(prev string) ([]byte, error) {
		return json.Marshal(struct {
			T      string `json:"t"`
			ID     string `json:"id"`
			Prev   string `json:"prec"`
			Action string `json:"action"`
			Detail string `json:"detail,omitempty"`
		}{"2026-11-29T21:00:00.000Z", id, prev, action, map[string]string{Resume: ResumeDetail}[action]})
	}
}

func TestFrozenVerifies(t *testing.T) {
	cur := frozenCopy(t)
	n, notes, err := Verify([]string{cur + "-20261128", cur})
	if err != nil || n != 10 || len(notes) != 1 || !strings.Contains(notes[0], "line 3: incomplete") {
		t.Fatalf("%d lignes, %q, %v", n, notes, err)
	}
	// Each line carries the hash of the one before it, computed here without Verify.
	all := append(lines(t, cur+"-20261128"), lines(t, cur)...)
	prev := ""
	for i, l := range all {
		var e struct {
			Prev string `json:"prec"`
		}
		if json.Unmarshal([]byte(l), &e) != nil {
			continue // the cut line
		}
		if i > 0 && e.Prev != prev {
			t.Errorf("ligne %d : prec %s, voulu %s", i+1, e.Prev, prev)
		}
		sum := sha256.Sum256([]byte(l))
		prev = hex.EncodeToString(sum[:])
		if Hash([]byte(l)) != prev {
			t.Errorf("Hash de la ligne %d", i+1)
		}
	}
	// What the console wrote after the cut line is what Resume and ResumeDetail say.
	if !strings.Contains(all[9], `"action":"`+FormerResume+`","detail":"la ligne précédente est incomplète : une écriture interrompue ; la chaîne reprend à la dernière ligne entière"`) {
		t.Errorf("ligne de reprise : %s", all[9])
	}
	if !strings.Contains(all[6], `"action":"`+FormerJoin+`"`) {
		t.Errorf("ligne de raccord : %s", all[6])
	}
}

func TestWriterContinuesFrozen(t *testing.T) {
	cur := frozenCopy(t)
	before := lines(t, cur)
	w, err := OpenWriter(cur, 0o640, event("reprise", Resume))
	if err != nil {
		t.Fatal(err)
	}
	line, hash, err := w.Append(event("e1", "essai"))
	if err != nil || hash != Hash(line) {
		t.Fatal(err)
	}
	w.Close()
	after := lines(t, cur)
	if len(after) != len(before)+1 || !strings.Contains(after[len(after)-1], `"prec":"`+Hash([]byte(before[len(before)-1]))+`"`) {
		t.Errorf("la ligne neuve ne suit pas la dernière du journal figé :\n%s", after[len(after)-1])
	}
	if n, notes, err := Verify([]string{cur + "-20261128", cur}); err != nil || n != 11 || len(notes) != 1 {
		t.Errorf("%d lignes, %q, %v", n, notes, err)
	}
}

func TestWriterResumesCutFrozen(t *testing.T) {
	cur := frozenCopy(t)
	f, _ := os.OpenFile(cur, os.O_WRONLY|os.O_APPEND, 0)
	f.WriteString(`{"t":"2026-11-29T21:00:00.000Z","id":"coupee2","prec":"`)
	f.Close()
	if _, _, err := Verify([]string{cur}); err == nil || !strings.Contains(err.Error(), "line 6: unreadable") {
		t.Errorf("une ligne coupée seule : %v", err)
	}
	w, err := OpenWriter(cur, 0o640, event("reprise", Resume))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.Append(event("e1", "essai")); err != nil {
		t.Fatal(err)
	}
	w.Close()
	l := lines(t, cur)
	if len(l) != 8 || !strings.HasSuffix(l[5], `"prec":"`) || !strings.Contains(l[6], `"action":"journal.resume"`) {
		t.Errorf("la reprise doit suivre la ligne coupée : %q", l[5:])
	}
	n, notes, err := Verify([]string{cur + "-20261128", cur})
	if err != nil || n != 12 || len(notes) != 2 || !strings.Contains(notes[1], "line 6: incomplete") {
		t.Errorf("%d lignes, %q, %v", n, notes, err)
	}
}

// Rotated while its writer was stopped: the new file is absent, and the chain goes on from the
// newest rotated file, the frozen current one here.
func TestWriterAfterRotationFrozen(t *testing.T) {
	cur := frozenCopy(t)
	if err := os.Rename(cur, cur+"-20261129"); err != nil {
		t.Fatal(err)
	}
	w, err := OpenWriter(cur, 0o640, event("reprise", Resume))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.Append(event("e1", "essai")); err != nil {
		t.Fatal(err)
	}
	w.Close()
	if n, _, err := Verify([]string{cur + "-20261128", cur + "-20261129", cur}); err != nil || n != 11 {
		t.Errorf("%d lignes, %v", n, err)
	}
	fi, err := os.Stat(cur)
	if err != nil || fi.Mode().Perm() != 0o640 {
		t.Errorf("%v %v", fi.Mode(), err)
	}
}

// SIGHUP: renamed under the writer, a new file opened, its first line a Join line.
func TestWriterReopen(t *testing.T) {
	cur := frozenCopy(t)
	w, err := OpenWriter(cur, 0o640, event("reprise", Resume))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := os.Rename(cur, cur+"-20261129"); err != nil {
		t.Fatal(err)
	}
	if err := w.Reopen(event("raccord", "essai")); err == nil {
		t.Error("un raccord qui n'est pas journal.join")
	}
	if _, _, err := w.Append(event("e0", "essai")); err != nil {
		t.Fatal(err) // the file is open, without its join line: nothing was written to it
	}
	if err := os.Rename(cur, cur+"-20261130"); err != nil {
		t.Fatal(err)
	}
	if err := w.Reopen(event("raccord", Join)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.Append(event("e1", "essai")); err != nil {
		t.Fatal(err)
	}
	files := []string{cur + "-20261128", cur + "-20261129", cur + "-20261130", cur}
	if n, _, err := Verify(files); err != nil || n != 13 {
		t.Errorf("%d lignes, %v", n, err)
	}
	if l := lines(t, cur); len(l) != 2 || !strings.Contains(l[0], `"action":"journal.join"`) {
		t.Errorf("%q", l)
	}
}

// One writer per log, and after a rotation the new file is held as the old one was.
func TestWriterBusy(t *testing.T) {
	cur := filepath.Join(t.TempDir(), "acme.jsonl")
	w, err := OpenWriter(cur, 0o640, event("reprise", Resume))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenWriter(cur, 0o640, event("reprise", Resume)); !errors.Is(err, ErrBusy) || !strings.Contains(err.Error(), cur) {
		t.Fatalf("second écrivain : %v", err)
	}
	if _, err := Open(cur, 0o640); err != ErrBusy {
		t.Fatalf("Open : %v", err)
	}
	os.Rename(cur, cur+"-20261201")
	if err := w.Reopen(event("raccord", Join)); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenWriter(cur, 0o640, event("reprise", Resume)); !errors.Is(err, ErrBusy) {
		t.Fatalf("après rotation : %v", err)
	}
	if f, err := Open(cur+"-20261201", 0o640); err != nil {
		t.Fatalf("l'ancien fichier doit être lâché : %v", err)
	} else {
		f.Close()
	}
	w.Close()
	if _, _, err := w.Append(event("e1", "essai")); err == nil {
		t.Error("écrit après Close")
	}
	v, err := OpenWriter(cur, 0o640, event("reprise", Resume))
	if err != nil {
		t.Fatalf("écrivain arrêté : le journal doit être libre : %v", err)
	}
	v.Close()
}

// A line that would not verify, or that the next pick-up could not read back, is not written, and the
// chain does not move.
func TestWriterRefuses(t *testing.T) {
	cur := frozenCopy(t)
	w, err := OpenWriter(cur, 0o640, event("reprise", Resume))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	before, _ := os.ReadFile(cur)
	fixed := func(s string) Line { return func(string) ([]byte, error) { return []byte(s), nil } }
	good := event("e1", "essai")
	cases := []struct {
		name string
		line Line
		has  string
	}{
		{"autre empreinte", func(string) ([]byte, error) { return good(strings.Repeat("0", 64)) }, "hash"},
		{"sans prec", fixed(`{"t":"x","id":"1","action":"essai"}`), "hash"},
		{"prec nul", fixed(`{"t":"x","id":"1","prec":null,"action":"essai"}`), "hash"},
		{"deux lignes", func(p string) ([]byte, error) {
			b, _ := good(p)
			return append(b[:len(b)-1:len(b)-1], []byte(",\n\"x\":1}")...), nil
		}, "one line"},
		{"espace final", func(p string) ([]byte, error) { b, _ := good(p); return append(b, ' '), nil }, "a single JSON object"},
		{"retour chariot", func(p string) ([]byte, error) { b, _ := good(p); return append(b, '\r'), nil }, "a single JSON object"},
		{"un tableau", fixed(`[1]`), "a single JSON object"},
		{"vide", fixed(``), "a single JSON object"},
		{"unreadable", fixed(`{"prec":}`), "unreadable"},
		{"deux objets", func(p string) ([]byte, error) { b, _ := good(p); return append(b, b...), nil }, "unreadable"},
		{"trop longue", func(p string) ([]byte, error) {
			return json.Marshal(map[string]string{"prec": p, "detail": strings.Repeat("x", tail)})
		}, "at most"},
		{"erreur", func(string) ([]byte, error) { return nil, errors.New("bâtie mal") }, "bâtie mal"},
	}
	for _, c := range cases {
		if _, _, err := w.Append(c.line); err == nil || !strings.Contains(err.Error(), c.has) {
			t.Errorf("%s : %v, voulu %q", c.name, err, c.has)
		}
	}
	if after, _ := os.ReadFile(cur); !bytes.Equal(before, after) {
		t.Errorf("une ligne refusée a été écrite")
	}
	if _, _, err := w.Append(good); err != nil {
		t.Errorf("la chaîne a bougé : %v", err)
	}
	if n, _, err := Verify([]string{cur + "-20261128", cur}); err != nil || n != 11 {
		t.Errorf("%d lignes, %v", n, err)
	}
	// After a cut line, the first line must be the resume line.
	f, _ := os.OpenFile(cur, os.O_WRONLY|os.O_APPEND, 0)
	f.WriteString(`{"t":"x`)
	f.Close()
	w.Close()
	if _, err := OpenWriter(cur, 0o640, event("e2", "essai")); err == nil || !strings.Contains(err.Error(), Resume) {
		t.Errorf("reprise qui n'en est pas une : %v", err)
	}
}

// A write that fails leaves the writer broken: nothing more is written, even once the file could
// take it again.
func TestWriterStopsAfterFailedWrite(t *testing.T) {
	cur := filepath.Join(t.TempDir(), "acme.jsonl")
	w, err := OpenWriter(cur, 0o640, event("reprise", Resume))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, _, err := w.Append(event("e1", "essai")); err != nil {
		t.Fatal(err)
	}
	good := w.f
	ro, err := os.Open(cur)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	w.mu.Lock()
	w.f = ro
	w.mu.Unlock()
	if _, _, err := w.Append(event("e2", "essai")); err == nil {
		t.Fatal("l'écriture devait échouer")
	}
	w.mu.Lock()
	w.f = good
	w.mu.Unlock()
	if _, _, err := w.Append(event("e3", "essai")); err == nil || !strings.Contains(err.Error(), "restart") {
		t.Errorf("après un échec, plus rien ne doit s'écrire : %v", err)
	}
}

func TestVerifyBreaks(t *testing.T) {
	cur := frozenCopy(t)
	old := cur + "-20261128"
	ls := lines(t, old)
	write := func(l []string) string {
		p := filepath.Join(t.TempDir(), "audit.jsonl")
		os.WriteFile(p, []byte(strings.Join(l, "\n")+"\n"), 0o600)
		return p
	}
	changed := append([]string(nil), ls...)
	changed[2] = strings.Replace(changed[2], "camille.bernard", "camille.bernarX", 1)
	inserted := append(append(append([]string(nil), ls[:3]...), ls[1]), ls[3:]...)
	removed := append(append([]string(nil), ls[:2]...), ls[3:]...)
	cases := []struct {
		name  string
		files []string
		has   string
	}{
		{"modifiée", []string{write(changed)}, "line 4: the chain is broken"},
		{"insérée", []string{write(inserted)}, "line 4: the chain is broken"},
		{"retirée", []string{write(removed)}, "line 3: the chain is broken"},
		{"coupée sans reprise", []string{write(append(append([]string(nil), ls[:2]...), `{"t":"x`, ls[2]))}, "line 3: unreadable"},
		{"coupée en fin", []string{write(append(append([]string(nil), ls...), `{"t":"x`))}, "line 7: unreadable"},
		{"deux illisibles", []string{write(append(append([]string(nil), ls[:2]...), `{"t":"x`, `{"t":"y`, ls[2]))}, "line 3: unreadable"},
		{"fichiers dans le désordre", []string{cur, old}, "line 1: the chain is broken"},
		{"un fichier manquant", []string{old, filepath.Join(t.TempDir(), "absent")}, "no such file"},
	}
	for _, c := range cases {
		if _, _, err := Verify(c.files); err == nil || !strings.Contains(err.Error(), c.has) {
			t.Errorf("%s : %v, voulu %q", c.name, err, c.has)
		}
	}
	// The first line of the first file is taken as it is: the files before it may be gone.
	if n, _, err := Verify([]string{write(ls[3:])}); err != nil || n != 3 {
		t.Errorf("début de journal effacé par la rétention : %d, %v", n, err)
	}
	// The longest line read is maxScan.
	long := fmt.Sprintf(`{"prec":"","detail":"%s"}`, strings.Repeat("x", maxScan))
	if _, _, err := Verify([]string{write([]string{long})}); err == nil {
		t.Error("une ligne au-delà de maxScan")
	}
}

func TestLast(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "acme.jsonl")
	want := func(name, want string, wantPartial bool) {
		t.Helper()
		h, partial, err := Last(p)
		if err != nil || h != want || partial != wantPartial {
			t.Errorf("%s : %q %v %v", name, h, partial, err)
		}
	}
	want("absent", "", false)
	os.WriteFile(p, nil, 0o600)
	want("vide", "", false)
	os.WriteFile(p, []byte(`{"t":"x`), 0o600)
	want("une ligne coupée seule", "", true)
	os.WriteFile(p, []byte("{\"a\":1}\n\n"), 0o600)
	want("lignes vides à la fin", Hash([]byte(`{"a":1}`)), false)
	os.WriteFile(p, []byte("{\"a\":1}\n{\"b\":2}\n{\"c"), 0o600)
	want("coupée après deux", Hash([]byte(`{"b":2}`)), true)
	os.WriteFile(p, []byte(strings.Repeat("x", tail+1)+"\n"), 0o600)
	if _, _, err := Last(p); err == nil || !strings.Contains(err.Error(), "last line longer") {
		t.Errorf("dernière ligne trop longue : %v", err)
	}
	os.WriteFile(p, []byte(strings.Repeat("x", tail+1)), 0o600)
	if _, _, err := Last(p); err == nil || !strings.Contains(err.Error(), "last line longer") {
		t.Errorf("ligne coupée trop longue : %v", err)
	}
	// Empty after a rotation: the newest rotated file, in name order, the seconds form last.
	os.WriteFile(p, nil, 0o600)
	os.WriteFile(p+"-20261201", []byte("{\"a\":1}\n"), 0o600)
	os.WriteFile(p+"-20261201-1795000000", []byte("{\"b\":2}\n"), 0o600)
	os.WriteFile(p+"-20261130", []byte("{\"c\":3}\n"), 0o600)
	os.WriteFile(p+"-ancien", []byte("{\"d\":4}\n"), 0o600)
	want("après rotation", Hash([]byte(`{"b":2}`)), false)
	os.WriteFile(p, []byte(`{"e`), 0o600)
	want("après rotation, une ligne coupée seule", Hash([]byte(`{"b":2}`)), true)
}

// testdata/english is the same log as the code writes it now: journal.join and journal.resume, and the
// English detail of the second. It verifies like the frozen one, which holds the former names.
func TestEnglishNamesVerify(t *testing.T) {
	n, notes, err := Verify([]string{"testdata/english/audit.jsonl-20261128", "testdata/english/audit.jsonl"})
	if err != nil || n != 10 || len(notes) != 1 || !strings.Contains(notes[0], "line 3: incomplete") {
		t.Fatalf("%d lines, %q, %v", n, notes, err)
	}
	b, err := os.ReadFile("testdata/english/audit.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"action":"journal.join"`, `"action":"journal.resume","detail":"` + ResumeDetail + `"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("testdata/english lacks %s", want)
		}
	}
	// The line that follows a cut one is a resume line, under the new name or the former one: another action is refused.
	cur := t.TempDir() + "/audit.jsonl"
	if err := os.WriteFile(cur, []byte(strings.Replace(string(b), `"journal.resume"`, `"console.arret"`, 1)), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Verify([]string{cur}); err == nil {
		t.Error("a cut line followed by another action passes")
	}
}
