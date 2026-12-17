// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Classic's reply to an appointment: the organizer, unless the account is it; to all, the
// participants too, the optional ones in copy; never the account, never twice.
func TestEventRecipients(t *testing.T) {
	e := mail.Event{OrganizerName: "Claire Martin", OrganizerEmail: "claire.martin@exemple.fr", Participants: []mail.Participant{
		{Name: "Camille", Email: "Camille.Bernard@exemple.fr"}, {Name: "Julien Roux", Email: "julien.roux@exemple.fr"},
		{Name: "Claire", Email: "CLAIRE.martin@exemple.fr"}, {Name: "Sarah Benali", Email: "sarah.benali@exemple.fr", Optional: true}, {Email: ""}}}
	me := "camille.bernard@exemple.fr"
	to, cc := eventRecipients(e, me, false)
	if !slices.Equal(to, []mail.Address{{Name: "Claire Martin", Email: "claire.martin@exemple.fr"}}) || cc != nil {
		t.Errorf("à l'organisateur : %v %v", to, cc)
	}
	to, cc = eventRecipients(e, me, true)
	if !slices.Equal(to, []mail.Address{{Name: "Claire Martin", Email: "claire.martin@exemple.fr"}, {Name: "Julien Roux", Email: "julien.roux@exemple.fr"}}) ||
		!slices.Equal(cc, []mail.Address{{Name: "Sarah Benali", Email: "sarah.benali@exemple.fr"}}) {
		t.Errorf("à tous : %v %v", to, cc)
	}
	if to, _ = eventRecipients(e, "CAMILLE.Bernard@exemple.fr", true); slices.ContainsFunc(to, func(a mail.Address) bool { return a.Name == "Camille" }) {
		t.Error("le compte, en d'autres capitales, s'écrit à lui-même")
	}
	e.Organizer = true
	if to, cc = eventRecipients(e, me, false); to != nil || cc != nil {
		t.Errorf("l'organisateur ne s'écrit pas : %v %v", to, cc)
	}
}

// The record offers to write when there is someone to write to; the composer comes filled, the
// description quoted under the signature.
func TestWriteAboutEvent(t *testing.T) {
	account, h := serverAccount(t)
	htmx := map[string]string{"HX-Request": "true"}
	_, card := get(t, h, "/ng/agenda/e/8", htmx)
	if !strings.Contains(card, `href="/ng/nouveau?rdv=8" hx-get="/ng/nouveau?rdv=8" hx-target="#redaction-zone" data-ecrire>`) || strings.Contains(card, "Écrire aux participants") {
		t.Errorf("invité seul, il écrit à l'organisatrice :\n%s", card)
	}
	_, card = get(t, h, "/ng/agenda/e/ev1", htmx)
	if strings.Contains(card, "Écrire à l’organisateur") || !strings.Contains(card, "Écrire aux participants") || !strings.Contains(card, "rdv=ev1&amp;tous=1") {
		t.Errorf("organisatrice, elle écrit aux participants :\n%s", card)
	}
	if _, card = get(t, h, "/ng/agenda/e/ev1?o=20261109T080000Z", htmx); !strings.Contains(card, "/ng/nouveau?o=20261109T080000Z&amp;rdv=ev1&amp;tous=1") {
		t.Error("une date de la série garde sa date")
	}
	_, body := get(t, h, "/ng/nouveau?rdv=ev1&tous=1", htmx)
	for _, want := range []string{`name="a" value="claire.martin@exemple.fr|Claire Martin"`, `name="a" value="julien.roux@exemple.fr|Julien Roux"`,
		`value="Re: Point d’équipe"`, "<p>« Point d’équipe », ", ", Salle Monet :</p><blockquote><p>Tour de table, puis planning de la semaine.</p></blockquote>", "Écrire aux participants"} {
		if !strings.Contains(body, want) {
			t.Errorf("rédaction sans %q", want)
		}
	}
	if strings.Contains(body, `name="a" value="camille.bernard@exemple.fr|`) || strings.Contains(body, `name="cc" value="camille.bernard@exemple.fr|`) {
		t.Error("le compte s'écrit à lui-même")
	}
	if _, body = get(t, h, "/ng/nouveau?rdv=8", htmx); !strings.Contains(body, `name="a" value="claire.martin@exemple.fr|Claire Martin"`) || !strings.Contains(body, "Présentation du planning de l’année.") ||
		!strings.Contains(body, "Écrire à l’organisateur") {
		t.Error("à l'organisatrice")
	}
	if _, body = get(t, h, "/ng/nouveau?rdv=11", htmx); strings.Contains(body, "<blockquote>") || strings.Contains(body, "« Point de l’équipe »") {
		t.Error("sans description, rien n'est cité")
	}
	if res, _ := get(t, h, "/ng/nouveau?rdv=inconnu", htmx); res.StatusCode != http.StatusNotFound {
		t.Errorf("événement inconnu : %d", res.StatusCode)
	}
	if err := account.WriteComposeFormat(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if _, body = get(t, h, "/ng/nouveau?rdv=8", htmx); !strings.Contains(body, ", Grande salle :\n&gt; Présentation du planning de l’année.") {
		t.Errorf("en texte brut :\n%s", body)
	}
	if _, body = get(t, h, "/ng/nouveau?rdv=8&m=31&type=copie", htmx); strings.Contains(body, "Présentation du planning") {
		t.Error("un message rouvert ne devient pas un mot sur l'événement")
	}
}
