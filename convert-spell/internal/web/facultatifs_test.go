// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Optional participants, Classic's « Facultatif » (role OPT): a field of their own, kept apart in
// the form, said on the record. An address in both lists stays required, once.
func TestOptionalParticipants(t *testing.T) {
	account, h := serverAccount(t)
	htmx := map[string]string{"HX-Request": "true"}
	form := formEventSoon("Revue facultative")
	form.Set("participants", "anne@exemple.fr")
	form.Set("facultatifs", "Bob <bob@exemple.fr>\nANNE@exemple.fr")
	if res, body := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", form); res.StatusCode != http.StatusNoContent {
		t.Fatalf("création : %d %.600s", res.StatusCode, body)
	}
	e := eventDemo(t, account, "Revue facultative")
	if len(e.Participants) != 2 || e.Participants[0] != (mail.Participant{Email: "anne@exemple.fr", Response: e.Participants[0].Response}) ||
		e.Participants[1].Email != "bob@exemple.fr" || !e.Participants[1].Optional || e.Participants[1].Name != "Bob" {
		t.Fatalf("%+v", e.Participants)
	}
	_, card := get(t, h, "/ng/agenda/e/"+e.ID, htmx)
	if !strings.Contains(card, `<span class="acces-nom">Bob</span><span class="secondaire">facultatif · `) || strings.Count(card, "facultatif · ") != 1 {
		t.Errorf("fiche : facultatif non dit, ou dit de trop :\n%.2000s", card)
	}
	_, edit := get(t, h, "/ng/agenda/e/"+e.ID+"/modifier", htmx)
	if !strings.Contains(edit, `<details class="form-plus ev-facultatifs" open>`) || !strings.Contains(edit, `data-participants placeholder="Une adresse par ligne">Bob &lt;bob@exemple.fr&gt;</textarea>`) ||
		!strings.Contains(edit, `data-participants>anne@exemple.fr</textarea>`) {
		t.Errorf("modification :\n%.3000s", edit)
	}
	// A wrong optional address is refused, the form kept.
	form.Set("facultatifs", "pas une adresse")
	form.Set("titre", "Revue refusée")
	if _, body := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", form); !strings.Contains(body, "Cette adresse n’est pas valide : pas une adresse") {
		t.Errorf("adresse facultative fausse : %.400s", body)
	}
}
