// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// proposalReceived is the demo where mail 8 is a proposal received for « Revue du contrat » (ev2),
// which the account organizes: Sarah Benali proposes Thursday from 15:00 to 16:30. It keeps what
// goes to the trash.
type proposalReceived struct {
	*demo.Store
	event, occurrence string // what ProposalEvent finds
	refused           error  // what TrashMessage answers
	plain             bool   // mail 8 stays the invitation it is in the demo
	mu                sync.Mutex
	trashed           []string
}

func (p *proposalReceived) counter(m *mail.Message) {
	if m.ID != "8" || m.Invitation == nil || p.plain {
		return
	}
	inv := *m.Invitation
	inv.Method, inv.Title, inv.Organizer = "COUNTER", "Revue du contrat", true
	inv.Start, inv.End = time.Date(2026, 11, 5, 15, 0, 0, 0, time.UTC), time.Date(2026, 11, 5, 16, 30, 0, 0, time.UTC)
	inv.Description = mail.ProposalText(french, "Revue du contrat", "jeudi 5 novembre 2026, de 15:00 à 16:30", "Je suis pris le matin.")
	m.Invitation, m.Subject, m.From, m.Email = &inv, "Nouvelle heure proposée: Revue du contrat", "Sarah Benali", "sarah.benali@exemple.fr"
	m.ReplyTo = mail.Address{Name: m.From, Email: m.Email}
}

func (p *proposalReceived) Message(ctx context.Context, id string) (*mail.Message, error) {
	m, err := p.Store.Message(ctx, id)
	if err == nil {
		p.counter(m)
	}
	return m, err
}

func (p *proposalReceived) Thread(ctx context.Context, id, folder string) (*mail.Thread, error) {
	t, err := p.Store.Thread(ctx, id, folder)
	if err == nil {
		for i := range t.Messages {
			p.counter(&t.Messages[i])
		}
	}
	return t, err
}

func (p *proposalReceived) ProposalEvent(_ context.Context, msg string) (string, string, error) {
	if msg != "8" || p.event == "" {
		return "", "", mail.ErrNotFound
	}
	return p.event, p.occurrence, nil
}

func (p *proposalReceived) TrashMessage(ctx context.Context, id string) error {
	if p.refused != nil {
		return p.refused
	}
	p.mu.Lock()
	p.trashed = append(p.trashed, id)
	p.mu.Unlock()
	return p.Store.TrashMessage(ctx, id)
}

func (p *proposalReceived) gone() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.trashed)
}

func serverProposal(t *testing.T, event string) (*proposalReceived, http.Handler) {
	t.Helper()
	p := &proposalReceived{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), event: event}
	s, err := New(p, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return p, s.Handler()
}

// A proposal received shows who proposes, the time and the note, with Classic's « Accepté » and
// « Refusé », and nothing of an invitation to answer.
func TestProposalReceivedCard(t *testing.T) {
	_, h := serverProposal(t, "ev2")
	_, page := get(t, h, "/ng/d/2/m/8", nil)
	for _, want := range []string{"Sarah Benali a proposé un nouvel horaire pour cette réunion.", "Je suis pris le matin.", "Horaire proposé",
		`<a class="btn btn-accent" href="/ng/agenda?vue=jour&amp;d=2026-11-05&amp;proposition=8">Accepter</a>`,
		`<a class="btn" href="/ng/nouveau?m=8&amp;type=refus" hx-get="/ng/nouveau?m=8&amp;type=refus" hx-target="#redaction-zone" data-ecrire>Refuser</a>`} {
		if !strings.Contains(page, want) {
			t.Fatalf("carte sans %q :\n%s", want, page)
		}
	}
	if strings.Contains(page, `"verbe"`) || strings.Contains(page, "/proposer") || strings.Contains(page, "Sujet : ") {
		t.Error("une proposition reçue ne se répond pas comme une invitation")
	}
	// The card read again says the same.
	if _, card := get(t, h, "/ng/d/2/m/8/msg/8/invitation", map[string]string{"HX-Request": "true"}); !strings.Contains(card, "Sarah Benali a proposé") {
		t.Errorf("carte relue :\n%s", card)
	}
}

// What is not a proposal, or a request, shows the invitation without answers.
func TestInvitationNotRequested(t *testing.T) {
	s, err := New(demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	for method, want := range map[string]bool{"REPLY": false, "CANCEL": false, "COUNTER": false, "": true, "REQUEST": true} {
		e := mail.Event{ID: "1", OrganizerEmail: "c@exemple.fr", Method: method, Start: time.Date(2026, 11, 5, 15, 0, 0, 0, time.UTC)}
		v := s.cardInvitation(french, &e, "/ng/d/2/m/1/msg/1", "Sarah")
		if v.Propose != want || v.Counter != (method == "COUNTER") {
			t.Errorf("%q : %+v", method, v)
		}
		var b strings.Builder
		if err := s.tpl.For(french).ExecuteTemplate(&b, "invitation", v); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(b.String(), `"verbe"`) != want {
			t.Errorf("%q : réponses %v\n%s", method, !want, b.String())
		}
	}
	// A proposal cancelled since is not accepted.
	e := mail.Event{ID: "1", Method: "COUNTER", Cancelled: true}
	if v := s.cardInvitation(french, &e, "/x"); v.Counter || v.Accept != "" {
		t.Errorf("annulée : %+v", v)
	}
	// Without a name, the address; without either, someone.
	e = mail.Event{ID: "1", Method: "COUNTER"}
	if v := s.cardInvitation(french, &e, "/x", "", "sarah@exemple.fr"); v.Proposer != "sarah@exemple.fr" {
		t.Errorf("adresse : %q", v.Proposer)
	}
	if v := s.cardInvitation(french, &e, "/x"); v.Proposer != "Un participant" {
		t.Errorf("personne : %q", v.Proposer)
	}
}

// « Accepter » opens the event's form with the time proposed; saving it tells everyone and puts
// the proposal in the trash, as Classic. Nothing goes before.
func TestAcceptProposal(t *testing.T) {
	p, h := serverProposal(t, "ev2")
	htmx := map[string]string{"HX-Request": "true"}
	_, form := get(t, h, "/ng/agenda/proposition/8", htmx)
	for _, want := range []string{`hx-post="/ng/agenda/e/ev2"`, `name="titre" value="Revue du contrat"`, `name="datedebut" type="date" value="2026-11-05"`,
		`name="heuredebut" type="time" value="15:00"`, `name="heurefin" type="time" value="16:30"`, `name="proposition" value="8"`,
		`name="propositionde" value="Sarah Benali"`, "L’horaire proposé par Sarah Benali est reporté ici : enregistrez pour l’envoyer à tous les participants."} {
		if !strings.Contains(form, want) {
			t.Fatalf("formulaire sans %q :\n%s", want, form)
		}
	}
	if len(p.gone()) != 0 {
		t.Fatal("rien ne part avant l'enregistrement")
	}
	if e, _ := p.Event(t.Context(), "ev2", ""); e.Start.Day() != 3 {
		t.Fatalf("l'événement n'a pas encore bougé : %v", e.Start)
	}
	f := url.Values{"titre": {"Revue du contrat"}, "agenda": {"10"}, "agendaorigine": {"10"}, "datedebut": {"2026-11-05"}, "heuredebut": {"15:00"},
		"datefin": {"2026-11-05"}, "heurefin": {"16:30"}, "dispo": {"B"}, "rappel": {"0"}, "proposition": {"8"}, "propositionde": {"Sarah Benali"}}
	// A refusal keeps the proposal, which goes once saved.
	f.Set("heurefin", "14:00")
	if _, body := sendForm(t, h, "/ng/agenda/e/ev2", f); !strings.Contains(body, `name="proposition" value="8"`) || !strings.Contains(body, "par Sarah Benali") || len(p.gone()) != 0 {
		t.Fatalf("refus :\n%s", body)
	}
	f.Set("heurefin", "16:30")
	if res, _ := sendForm(t, h, "/ng/agenda/e/ev2", f); res.StatusCode >= 400 {
		t.Fatalf("enregistrement : %d", res.StatusCode)
	}
	if e, _ := p.Event(t.Context(), "ev2", ""); e.Start.Day() != 5 || e.Start.Hour() != 15 {
		t.Errorf("l'événement à l'horaire proposé : %v", e.Start)
	}
	if got := p.gone(); !slices.Equal(got, []string{"8"}) {
		t.Errorf("à la corbeille : %v", got)
	}
	// A new event never takes a proposal to the trash, nor a mail that is not one.
	f.Set("titre", "Autre")
	sendForm(t, h, "/ng/agenda/evenements", f)
	f.Set("proposition", "2")
	sendForm(t, h, "/ng/agenda/e/ev2", f)
	if got := p.gone(); len(got) != 1 {
		t.Errorf("à la corbeille : %v", got)
	}
}

// What cannot be accepted: a mail that is no proposal, an event gone, an event the account does
// not organize.
func TestAcceptProposalRefused(t *testing.T) {
	htmx := map[string]string{"HX-Request": "true"}
	p, h := serverProposal(t, "ev2")
	p.plain = true
	if res, body := get(t, h, "/ng/agenda/proposition/8", htmx); res.StatusCode != http.StatusNotFound || strings.Contains(body, "n’est plus") {
		t.Errorf("une invitation : %d %q", res.StatusCode, body)
	}
	_, h = serverProposal(t, "")
	if res, body := get(t, h, "/ng/agenda/proposition/8", htmx); res.StatusCode != http.StatusNotFound || !strings.Contains(body, "n’est plus dans l’agenda") {
		t.Errorf("événement disparu : %d %q", res.StatusCode, body)
	}
	_, h = serverProposal(t, "8")
	if res, _ := get(t, h, "/ng/agenda/proposition/8", htmx); res.StatusCode != http.StatusForbidden {
		t.Errorf("pas l'organisateur : %d", res.StatusCode)
	}
	if res, _ := get(t, h, "/ng/agenda/proposition/inconnu", htmx); res.StatusCode != http.StatusNotFound {
		t.Errorf("inconnu : %d", res.StatusCode)
	}
}

// For a date of a series, the form is that date's.
func TestAcceptProposalOccurrence(t *testing.T) {
	p, h := serverProposal(t, "ev1")
	p.occurrence = "20261109T090000Z"
	_, form := get(t, h, "/ng/agenda/proposition/8", map[string]string{"HX-Request": "true"})
	if !strings.Contains(form, "Modifier cette date") || !strings.Contains(form, `name="occurrence" value="20261109T090000Z"`) ||
		!strings.Contains(form, `value="2026-11-05"`) {
		t.Errorf("une date :\n%s", form)
	}
}

// « Refuser » answers who proposed, « Refusé - » before the subject; once it is sent, the proposal
// goes to the trash. A trash refused does not fail what was sent.
func TestDeclineProposal(t *testing.T) {
	p, h := serverProposal(t, "ev2")
	_, panel := get(t, h, "/ng/nouveau?m=8&type=refus", map[string]string{"HX-Request": "true"})
	for _, want := range []string{"Refuser la proposition", `value="Refusé - Nouvelle heure proposée: Revue du contrat"`, `name="proposition" value="8"`, "sarah.benali@exemple.fr"} {
		if !strings.Contains(panel, want) {
			t.Fatalf("rédaction sans %q :\n%s", want, panel)
		}
	}
	// « Répondre » to a proposal stays a reply.
	if _, panel = get(t, h, "/ng/nouveau?m=8", map[string]string{"HX-Request": "true"}); !strings.Contains(panel, `value="Re: Nouvelle heure proposée: Revue du contrat"`) || strings.Contains(panel, `name="proposition"`) {
		t.Errorf("réponse :\n%s", panel)
	}
	// The same, on a mail that is no proposal: an ordinary reply.
	if _, panel = get(t, h, "/ng/nouveau?m=2&type=refus", map[string]string{"HX-Request": "true"}); strings.Contains(panel, "Refusé - ") || strings.Contains(panel, `name="proposition"`) {
		t.Errorf("réponse ordinaire :\n%s", panel)
	}
	send := url.Values{"a": {"sarah.benali@exemple.fr|Sarah Benali"}, "objet": {"Refusé - Nouvelle heure proposée: Revue du contrat"}, "corps": {"<p>Non.</p>"}, "proposition": {"8"}}
	if res, _ := sendForm(t, h, "/ng/redaction/envoyer", send); res.StatusCode >= 400 {
		t.Fatalf("envoi : %d", res.StatusCode)
	}
	if got := p.gone(); !slices.Equal(got, []string{"8"}) {
		t.Errorf("à la corbeille : %v", got)
	}
	send.Set("proposition", "2")
	sendForm(t, h, "/ng/redaction/envoyer", send)
	if got := p.gone(); len(got) != 1 {
		t.Errorf("un mail ordinaire reste : %v", got)
	}
	// An invitation that is no proposal is neither declined so nor trashed.
	p.plain = true
	if _, panel = get(t, h, "/ng/nouveau?m=8&type=refus", map[string]string{"HX-Request": "true"}); strings.Contains(panel, "Refusé - ") || strings.Contains(panel, `name="proposition"`) {
		t.Errorf("une invitation :\n%s", panel)
	}
	send.Set("proposition", "8")
	sendForm(t, h, "/ng/redaction/envoyer", send)
	if got := p.gone(); len(got) != 1 {
		t.Errorf("une invitation reste : %v", got)
	}
	p.plain = false
	p.refused = errors.New("refusé")
	send.Set("proposition", "8")
	if res, _ := sendForm(t, h, "/ng/redaction/envoyer", send); res.StatusCode >= 400 {
		t.Errorf("corbeille refusée : %d", res.StatusCode)
	}
}
