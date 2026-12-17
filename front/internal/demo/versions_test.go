// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A version is purged alone, as the server does, and never the latest; the note of an editing
// session is kept per file, and the zero note erases it.
func TestPurgeVersionAndOfficeNote(t *testing.T) {
	s := New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	ctx := t.Context()
	for range 2 {
		f, err := s.File(ctx, "f3")
		if err != nil {
			t.Fatal(err)
		}
		up, err := s.Upload(ctx, f.Name, "application/octet-stream", strings.NewReader("suite"))
		if err != nil {
			t.Fatal(err)
		}
		if made, err := s.NewVersion(ctx, "f3", f.Version, up, f.Name, ""); err != nil || made != f.Version+1 {
			t.Fatal(made, err)
		}
	}
	if err := s.PurgeVersion(ctx, "f3", 3); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("la dernière version reste : %v", err)
	}
	if err := s.PurgeVersion(ctx, "f3", 2); err != nil {
		t.Fatal(err)
	}
	l, _ := s.VersionsFile(ctx, "f3")
	if len(l) != 2 || l[0].Version != 3 || l[1].Version != 1 {
		t.Errorf("versions : %+v", l)
	}
	if err := s.PurgeVersion(ctx, "f3", 2); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("déjà retirée : %v", err)
	}
	n := mail.OfficeNote{Base: 1, Forced: 3}
	if err := s.WriteOfficeNote(ctx, "f3", n); err != nil {
		t.Fatal(err)
	}
	if got, err := s.OfficeNote(ctx, "f3"); err != nil || got != n {
		t.Errorf("note : %+v %v", got, err)
	}
	if got, _ := s.OfficeNote(ctx, "f1"); got != (mail.OfficeNote{}) {
		t.Errorf("par fichier : %+v", got)
	}
	if err := s.WriteOfficeNote(ctx, "f3", mail.OfficeNote{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.OfficeNote(ctx, "f3"); got != (mail.OfficeNote{}) {
		t.Errorf("effacée : %+v", got)
	}
	if _, err := s.OfficeNote(ctx, "absent"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("fichier absent : %v", err)
	}
}
