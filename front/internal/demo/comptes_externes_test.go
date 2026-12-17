// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// As the server does: a new account fills a new folder at the root, of its name, numbered when the
// name is taken; a change keeps its folder, direction and collection.
func TestExternalDemo(t *testing.T) {
	s := New(time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC))
	ctx := t.Context()
	if err := s.CreateFolder(ctx, "Bureau", "", ""); err != nil {
		t.Fatal(err)
	}
	a := mail.ExternalAccount{Name: "Bureau", Kind: mail.ExternalIMAP, Host: "imap.exemple.fr", Port: 993, Security: mail.SecuritySSL, Username: "c", Enabled: true}
	id, err := s.SaveExternal(ctx, a, "p")
	if err != nil {
		t.Fatal(err)
	}
	l, _ := s.ExternalAccounts(ctx)
	if len(l) != 2 || l[1].ID != id || l[1].Folder == "" {
		t.Fatalf("%+v", l)
	}
	folders, _ := s.Folders(ctx)
	for _, f := range folders {
		if f.ID == l[1].Folder && f.Short != "Bureau_2" {
			t.Errorf("dossier %q", f.Short)
		}
	}
	if _, err := s.SaveExternal(ctx, mail.ExternalAccount{Name: "bureau", Kind: mail.ExternalPOP}, "p"); !errors.Is(err, mail.ErrExistsAlready) {
		t.Errorf("nom pris : %v", err)
	}
	b := l[1]
	b.Name, b.Folder, b.TwoWay, b.Interval = "Bureau principal", "2", true, time.Hour
	if _, err := s.SaveExternal(ctx, b, ""); err != nil {
		t.Fatal(err)
	}
	l, _ = s.ExternalAccounts(ctx)
	if l[1].Name != "Bureau principal" || l[1].Folder == "2" || l[1].TwoWay || l[1].Interval != 0 {
		t.Errorf("%+v", l[1])
	}
	if _, err := s.SaveExternal(ctx, mail.ExternalAccount{ID: "ds-x", Name: "x"}, ""); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("inconnu : %v", err)
	}
	for i := len(l); i < maxExternalDemo; i++ {
		if _, err := s.SaveExternal(ctx, mail.ExternalAccount{Name: "c" + strconv.Itoa(i), Kind: mail.ExternalPOP}, "p"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SaveExternal(ctx, mail.ExternalAccount{Name: "trop", Kind: mail.ExternalPOP}, "p"); !errors.Is(err, mail.ErrTooManyExternal) {
		t.Errorf("au-delà de %d : %v", maxExternalDemo, err)
	}
	// A collection brings a message into the folder, and runs a moment.
	before := countIn(t, s, l[1].Folder)
	if err := s.ImportExternal(ctx, id); err != nil {
		t.Fatal(err)
	}
	if got := countIn(t, s, l[1].Folder); got != before+1 {
		t.Errorf("%d messages, attendu %d", got, before+1)
	}
	if st, _ := s.ImportStatus(ctx, id); !st.Running {
		t.Errorf("relève : %+v", st)
	}
	if st, err := s.ImportStatus(ctx, "ds-1"); err != nil || !st.Success {
		t.Errorf("ds-1 : %+v %v", st, err)
	}
	if err := s.DeleteExternal(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteExternal(ctx, id); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("deux fois : %v", err)
	}
	// The demo's tests fail as the front must say it.
	if err := s.TestExternal(ctx, mail.ExternalAccount{Host: "imap.injoignable.exemple.fr"}, "p"); !errors.Is(err, mail.ErrExternalUnreachable) {
		t.Errorf("injoignable : %v", err)
	}
	if err := s.TestExternal(ctx, a, "mauvais"); !errors.Is(err, mail.ErrExternalLogin) {
		t.Errorf("mauvais : %v", err)
	}
	if addrs, _ := Resolve(ctx, "imap.interne.exemple.fr"); len(addrs) != 1 || !addrs[0].IsPrivate() {
		t.Errorf("interne : %v", addrs)
	}
}
