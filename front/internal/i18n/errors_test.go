// SPDX-License-Identifier: AGPL-3.0-or-later

package i18n

import (
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"testing"
)

// Error() is the English text, whatever language the error is later shown in.
func TestErrorIsEnglish(t *testing.T) {
	withTable(t, "xx", map[string]string{"cannot open %s: %w": "ouverture de %s impossible : %w"})
	err := Errorf("cannot open %s: %w", "a.json", fs.ErrNotExist)
	if got := err.Error(); got != "cannot open a.json: file does not exist" {
		t.Errorf("%q", got)
	}
	if got := New("Closed|door").Error(); got != "Closed" {
		t.Errorf("the context is not English: %q", got)
	}
}

// errors.Is and errors.As go through a %w, one or several.
func TestErrorsIsAndAsThroughWrap(t *testing.T) {
	closed := New("door closed")
	var pathErr *fs.PathError
	path := &fs.PathError{Op: "open", Path: "a.json", Err: fs.ErrPermission}
	err := Errorf("open: %w", Errorf("door: %w", closed))
	if !errors.Is(err, closed) {
		t.Errorf("Is: the sentinel two %%w down")
	}
	if errors.Is(err, New("door closed")) {
		t.Error("Is: another sentinel of the same text")
	}
	two := Errorf("%w, then %w", closed, path)
	if !errors.Is(two, closed) || !errors.As(two, &pathErr) || pathErr != path || !errors.Is(two, fs.ErrPermission) {
		t.Errorf("two %%w: %v", two)
	}
	if errors.Is(Errorf("door: %v", closed), closed) {
		t.Errorf("%%v does not wrap")
	}
}

// In gives the same error in two languages, and its Error() stays English.
func TestInTwoLanguages(t *testing.T) {
	withTable(t, "xx", map[string]string{"%d grant(s) not removed: %w": "%d autorisation(s) non retirée(s) : %w",
		"door closed": "porte fermée"})
	withTable(t, "yy", map[string]string{"%d grant(s) not removed: %w": "%d Freigabe(n) nicht entfernt: %w"})
	xx, _ := Lookup("xx")
	yy, _ := Lookup("yy")
	err := Errorf("%d grant(s) not removed: %w", 2, New("door closed"))
	for _, c := range []struct {
		l    *Lang
		want string
	}{
		{xx, "2 autorisation(s) non retirée(s) : porte fermée"},
		{yy, "2 Freigabe(n) nicht entfernt: door closed"},
		{English, "2 grant(s) not removed: door closed"},
		{nil, "2 grant(s) not removed: door closed"},
	} {
		if got := In(c.l, err); got != c.want {
			t.Errorf("%s: %q, want %q", c.l.Code(), got, c.want)
		}
	}
	if got := err.Error(); got != "2 grant(s) not removed: door closed" {
		t.Errorf("Error() after In: %q", got)
	}
}

// An Error inside an Error is given in the language too, at every depth, whether wrapped or only
// formatted.
func TestInNested(t *testing.T) {
	withTable(t, "xx", map[string]string{"open: %w": "ouverture : %w", "door of %s: %v": "porte de %s : %v",
		"closed to all": "fermée pour tous"})
	xx, _ := Lookup("xx")
	err := Errorf("open: %w", Errorf("door of %s: %v", "example.org", New("closed to all")))
	if got := In(xx, err); got != "ouverture : porte de example.org : fermée pour tous" {
		t.Errorf("%q", got)
	}
	if got := err.Error(); got != "open: door of example.org: closed to all" {
		t.Errorf("%q", got)
	}
}

// An error of another type is shown as it is, even when it wraps an Error: In does not look into it.
func TestInOtherErrors(t *testing.T) {
	withTable(t, "xx", map[string]string{"door closed": "porte fermée", "state: %w": "état : %w"})
	xx, _ := Lookup("xx")
	if got := In(xx, fs.ErrNotExist); got != "file does not exist" {
		t.Errorf("%q", got)
	}
	if got := In(xx, fmt.Errorf("mcp: %w", New("door closed"))); got != "mcp: door closed" {
		t.Errorf("%q", got)
	}
	if got := In(xx, Errorf("state: %w", fs.ErrNotExist)); got != "état : file does not exist" {
		t.Errorf("an argument of another type: %q", got)
	}
	if got := In(xx, nil); got != "" {
		t.Errorf("nil: %q", got)
	}
}

// refusal is another package's error that says itself: its kind is for errors.Is, not written.
type refusal struct {
	said error
	kind error
}

func (r *refusal) Error() string           { return r.said.Error() }
func (r *refusal) In(l *Lang) string       { return In(l, r.said) }
func (r *refusal) Unwrap() error           { return r.kind }
func refused(kind error, said error) error { return &refusal{said: said, kind: kind} }

// An error of another package with its own In is asked, alone and as an argument; its kind stays
// reachable.
func TestInAsksASayer(t *testing.T) {
	withTable(t, "xx", map[string]string{"the door is closed for %s": "la porte est fermée pour %s", "nothing is asked: %w": "rien n'est demandé : %w"})
	xx, _ := Lookup("xx")
	kind := errors.New("door closed")
	r := refused(kind, Errorf("the door is closed for %s", "a@example.org"))
	if got := In(xx, r); got != "la porte est fermée pour a@example.org" {
		t.Errorf("alone: %q", got)
	}
	err := Errorf("nothing is asked: %w", r)
	if got := In(xx, err); got != "rien n'est demandé : la porte est fermée pour a@example.org" {
		t.Errorf("as an argument: %q", got)
	}
	if got := err.Error(); got != "nothing is asked: the door is closed for a@example.org" || !errors.Is(err, kind) {
		t.Errorf("%q, Is %v", got, errors.Is(err, kind))
	}
	var nilErr *Error
	if got := In(xx, Errorf("nothing is asked: %w", nilErr)); got != "rien n'est demandé : <nil>" {
		t.Errorf("a nil Error as an argument: %q", got)
	}
}

// New's text is not a format: a % in it is kept, in English and translated.
func TestNewIsNotAFormat(t *testing.T) {
	withTable(t, "xx", map[string]string{"100% of the quota": "100 % du quota"})
	xx, _ := Lookup("xx")
	err := New("100% of the quota")
	if err.Error() != "100% of the quota" || In(xx, err) != "100 % du quota" || In(English, err) != "100% of the quota" {
		t.Errorf("%q %q", err.Error(), In(xx, err))
	}
}

func TestWrapAsValue(t *testing.T) {
	for in, want := range map[string]string{
		"no verb":                "no verb",
		"%w":                     "%v",
		"a: %w; b: %w":           "a: %v; b: %v",
		"%[2]w then %[1]s":       "%[2]v then %[1]s",
		"100%% %w":               "100%% %v",
		"%%w is not a verb":      "%%w is not a verb",
		"%-10w|%d":               "%-10v|%d",
		"%s : %w, %q":            "%s : %v, %q",
		"ends with a lone %":     "ends with a lone %",
		"word %wwith letters %w": "word %vwith letters %v",
	} {
		if got := wrapAsValue(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// The verbs check of the language files sees %w: a translation must keep it, not write %v.
func TestVerbsCheckSeesWrap(t *testing.T) {
	if reflect.DeepEqual(verbs("open: %w"), verbs("ouverture : %v")) {
		t.Errorf("%%w and %%v must differ")
	}
	if !reflect.DeepEqual(verbs("%d grant(s): %w"), verbs("%d autorisation(s) : %w")) {
		t.Error("same verbs")
	}
}
