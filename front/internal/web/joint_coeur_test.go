// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A message attached whose files the store does not offer (the core's: UnofferedFiles) says so, under its body; it shows no file, no
// link to a part of the carrying message, and no second block. One that has none (Zimbra's) says nothing of the kind.
func TestAnAttachedMessageSaysItsFilesAreNotOffered(t *testing.T) {
	for _, c := range []struct {
		n    int
		want bool
	}{{2, true}, {0, false}} {
		st := newAttachedStore([]mail.Attachment{eml("2")}, func(ctx context.Context, msg, part string) (*mail.Message, error) {
			return &mail.Message{Subject: "Budget", From: "Alice", Email: "alice@example.org", Paragraphs: []string{"Bonjour"}, UnofferedFiles: c.n}, nil
		})
		h := serverWith(t, st)
		res, page := get(t, h, "/ng/d/2/m/7", nil)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("code %d", res.StatusCode)
		}
		const line = "Ce message joint a des fichiers (2) qui ne sont pas offerts ici : son .eml les donne."
		if got := strings.Contains(page, line); got != c.want {
			t.Errorf("%d files: line present = %v, want %v", c.n, got, c.want)
		}
		if !strings.Contains(page, "Budget") || strings.Contains(page, "joint-absent") || strings.Contains(page, `/pj/2.`) {
			t.Errorf("%d files: the block is wrong: %.800s", c.n, page)
		}
	}
}
