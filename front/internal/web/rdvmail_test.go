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
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Classic's « Créer un rendez-vous »: the conversation's actions open the agenda on a new event
// filled from the mail; its people are offered, the account left out, and nothing is written.
func TestEventFromMail(t *testing.T) {
	account, h := serverAccount(t)
	if _, body := get(t, h, "/ng/palette?mode=plus&dossier=2&conv=2", nil); !strings.Contains(body, `href="/ng/agenda?fil=2&amp;conv=2"`) {
		t.Fatalf("action absente :\n%s", body)
	}
	if _, body := get(t, h, "/ng/palette?mode=plus&dossier=2&conv=2,3", nil); strings.Contains(body, "Créer un rendez-vous") {
		t.Error("une sélection n'a pas de mail d'où partir")
	}
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"camille.bernard@exemple.fr|Camille Bernard", "marc.lefevre@exemple.fr|Marc Lefèvre"},
		"cc": {"sarah.benali@exemple.fr|Sarah Benali", "Marc.Lefevre@exemple.fr|Marc"}, "objet": {"RE: Point budget"}, "format": {"html"}, "corps": {"<p>On en parle jeudi ?</p>"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("envoi : %d", res.StatusCode)
	}
	l, err := account.Search(t.Context(), "Point budget", 1)
	if err != nil || len(l) == 0 {
		t.Fatalf("reçu : %v %v", l, err)
	}
	events := func() int {
		cals, _ := account.Calendars(t.Context())
		l, _ := account.Events(t.Context(), cals, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
		return len(l)
	}
	before := events()
	_, body := get(t, h, "/ng/agenda/nouveau?fil=2&conv="+l[0].ID, nil)
	for _, want := range []string{`name="titre" value="Point budget"`, "De : Camille Bernard &lt;camille.bernard@exemple.fr&gt;", "On en parle jeudi ?",
		// Classic's order, the copy before the recipients: Marc is offered once, as the copy names him.
		"Du mail : Sarah Benali, Marc</span>", `data-inviter="Sarah Benali &lt;sarah.benali@exemple.fr&gt;` + "\n" + `Marc &lt;Marc.Lefevre@exemple.fr&gt;"`} {
		if !strings.Contains(body, want) {
			t.Errorf("formulaire sans %q :\n%s", want, body)
		}
	}
	if strings.Contains(body, `id="e-participants" name="participants" rows="3" spellcheck="false" autocomplete="off" aria-controls="ev-sugs" data-participants>Sarah`) {
		t.Error("les participants sont ajoutés sans qu'on le demande")
	}
	if events() != before {
		t.Error("le formulaire a écrit un événement")
	}
	if _, body = get(t, h, "/ng/agenda/nouveau?fil=2&conv=2", nil); !strings.Contains(body, "Du mail : Comptabilité</span>") {
		t.Error("l'expéditeur n'est pas proposé")
	}
	if res, _ := get(t, h, "/ng/agenda/nouveau?fil=2&conv=99999", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("conversation inconnue : %d", res.StatusCode)
	}
	if _, body = get(t, h, "/ng/agenda/nouveau", nil); strings.Contains(body, "data-inviter") || strings.Contains(body, "De : ") {
		t.Error("un événement ordinaire ne vient d'aucun mail")
	}
}

// noGroupCalendar is the demo under a class of service whose events invite no one.
type noGroupCalendar struct{ *demo.Store }

func (n noGroupCalendar) Info(ctx context.Context) (mail.Info, error) {
	i, err := n.Store.Info(ctx)
	i.GroupCalendar = false
	return i, err
}

// Without zimbraFeatureGroupCalendarEnabled, Classic offers no one: the event takes the subject
// and the text only.
func TestEventFromMailNoGroupCalendar(t *testing.T) {
	s, err := New(noGroupCalendar{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	_, body := get(t, s.Handler(), "/ng/agenda/nouveau?fil=2&conv=2", nil)
	if !strings.Contains(body, `name="titre" value="Facture d’octobre à valider"`) || strings.Contains(body, "data-inviter") {
		t.Errorf("formulaire :\n%s", body)
	}
}

// anonymous is the demo whose messages come without a sender, as a malformed mail can, with
// someone in copy.
type anonymous struct{ *demo.Store }

func (a anonymous) Message(ctx context.Context, id string) (*mail.Message, error) {
	m, err := a.Store.Message(ctx, id)
	if m != nil {
		m.From, m.Email, m.ListCc = "", "", []mail.Address{{Name: "Sarah Benali", Email: "sarah.benali@exemple.fr"}}
	}
	return m, err
}

// A mail without a sender offers those it went to, and no empty participant.
func TestEventFromMailWithoutSender(t *testing.T) {
	s, err := New(anonymous{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if _, body := get(t, s.Handler(), "/ng/agenda/nouveau?fil=2&conv=2", nil); !strings.Contains(body, "Du mail : Sarah Benali</span>") ||
		!strings.Contains(body, `data-inviter="Sarah Benali &lt;sarah.benali@exemple.fr&gt;"`) {
		t.Errorf("formulaire :\n%s", body)
	}
}
