// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// freshFolders counts the lists of folders that asked for a fresh read.
type freshFolders struct {
	*demo.Store
	fresh *atomic.Int32
}

func (s freshFolders) Folders(ctx context.Context) ([]mail.Folder, error) {
	if mail.FreshFolders(ctx) {
		s.fresh.Add(1)
	}
	return s.Store.Folders(ctx)
}

// The form of a rule asks the source for a fresh read of its folders, once for the page; the other pages do not.
func TestOnlyTheFormOfARuleAsksForAFreshReadOfTheFolders(t *testing.T) {
	var fresh atomic.Int32
	_, h, _ := tasksAtTime(t, func(d *demo.Store) mail.Store { return freshFolders{d, &fresh} })
	for _, page := range []string{"/ng/", "/ng/agenda", "/ng/reglages/filtres", "/ng/contacts"} {
		get(t, h, page, nil)
	}
	if n := fresh.Load(); n != 0 {
		t.Fatalf("%d fresh read(s) asked by pages that are not the form of a rule", n)
	}
	for _, page := range []string{"/ng/reglages/regles/modifier", "/ng/reglages/regles/modifier"} {
		before := fresh.Load()
		if res, _ := get(t, h, page, nil); res.StatusCode != 200 {
			t.Fatalf("%s: %d", page, res.StatusCode)
		}
		if got := fresh.Load() - before; got != 1 {
			t.Errorf("%s: %d fresh read(s) asked, want one", page, got)
		}
	}
}
