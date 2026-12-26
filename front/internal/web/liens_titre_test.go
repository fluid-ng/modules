// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/lecture"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The title of a link, and of anything inside one, may claim any address: none reaches the page. That of an element
// outside a link does, and the front's own on a misleading link is written after.
func TestATitleInALinkIsNotKept(t *testing.T) {
	raw := `<p><a href="https://evil.example/x" title="https://www.banque.fr/connexion">Votre banque</a>
		<a href="https://evil.example/y"><span title="https://www.banque.fr/s">s</span></a>
		<a href="https://evil.example/z"><img src="data:image/png;base64,iVBORw0KGgo=" title="https://www.banque.fr/i" alt="l"></a>
		<a href="https://verification.example/v" title="https://www.banque.fr/">www.banque.fr</a>
		<span title="note">n</span><img src="data:image/png;base64,iVBORw0KGgo=" title="logo" alt="l"></p>`
	propre, _ := lecture.Clean(raw, false)
	out := lecture.ForReading(context.Background(), propre, mail.Highlight{}, nil)
	if strings.Contains(out, `title="https://www.banque.fr`) || strings.Contains(out, "banque.fr/s") || strings.Contains(out, "banque.fr/i") {
		t.Errorf("un title de l'expéditeur dans un lien passe : %s", out)
	}
	if !strings.Contains(out, `title="note"`) || !strings.Contains(out, `title="logo"`) {
		t.Errorf("le title d'un élément hors d'un lien doit rester : %s", out)
	}
	if !strings.Contains(out, `data-ailleurs="verification.example"`) {
		t.Errorf("le lien trompeur n'a plus sa mise en garde : %s", out)
	}
}
