// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// completionDemo gives the completion what a name written by someone else can hold.
type completionDemo struct{ *demo.Store }

func (completionDemo) Contacts(_ context.Context, _ string) ([]mail.Address, error) {
	return []mail.Address{{Name: `<b>Ada</b> "x" <script>1</script>`, Email: "ada@example.org"}}, nil
}

// A name of a contact or of the directory is text in the proposals, never markup.
func TestAProposedNameStaysText(t *testing.T) {
	_, h, _ := tasksAtTime(t, func(d *demo.Store) mail.Store { return completionDemo{d} })
	_, page := get(t, h, "/ng/suggestions?q=ad", map[string]string{"HX-Request": "true"})
	if !strings.Contains(page, "ada@example.org") || strings.Contains(page, "<b>Ada</b>") || strings.Contains(page, "<script>") || !strings.Contains(page, "&lt;b&gt;Ada&lt;/b&gt;") {
		t.Errorf("the proposal: %s", page)
	}
}
