// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
)

// keepingAccess answers a removal without removing anything.
type keepingAccess struct {
	*demo.Store
	removals int
}

func (s *keepingAccess) RemoveAccess(context.Context, string, string) error {
	s.removals++
	return nil
}

// An access the server still lists once taken back is said, from the dialog as from Réglages ›
// Partages; an access that is not the folder's is never asked for.
func TestRemoveAccessKept(t *testing.T) {
	account := &keepingAccess{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}
	s, err := New(account, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	if err := account.Share(t.Context(), "2", "julien.roux@exemple.fr", "r"); err != nil {
		t.Fatal(err)
	}
	res, body := sendScript(t, h, "/ng/partage/2/retirer", "/ng/", url.Values{"zid": {"zid-julien.roux@exemple.fr"}})
	if res.StatusCode != http.StatusUnprocessableEntity || strings.TrimSpace(body) != french.T(accessKept) || account.removals != 1 {
		t.Errorf("fenêtre : %d %q, %d retraits", res.StatusCode, body, account.removals)
	}
	res, body = sendScript(t, h, "/ng/partage/2/retirer", "/ng/", url.Values{"zid": {"zid-inconnu"}})
	if res.StatusCode != http.StatusUnprocessableEntity || strings.TrimSpace(body) != "Cet accès n’existe plus." || account.removals != 1 {
		t.Errorf("accès inconnu : %d %q, %d retraits", res.StatusCode, body, account.removals)
	}
	res, body = settingsPost(t, h, "partages", url.Values{"op": {"retirer"}, "dossier": {"2"}, "zid": {"zid-julien.roux@exemple.fr"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, french.T(accessKept)) || account.removals != 2 {
		t.Errorf("réglages : %d, %d retraits", res.StatusCode, account.removals)
	}
}
