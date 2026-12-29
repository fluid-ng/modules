// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The time proposed in the tests, and the message the organizer gets for it.
var (
	proposedForm = url.Values{"a": {"10"}, "datedebut": {"2026-11-05"}, "heuredebut": {"15:00"}, "datefin": {"2026-11-05"}, "heurefin": {"16:30"},
		"note": {"  Je suis pris le matin.  "}}
	proposedText = "Nouvelle heure proposée\n\nSujet : Réunion de rentrée\nHeure : jeudi 5 novembre 2026, de 15:00 à 16:30\n\n*~*~*~*~*~*~*~*~*~*\n\nJe suis pris le matin."
)

// Classic's « Proposer un nouvel horaire », from the calendar: the record of an invitation offers
// it, the form starts from the event's time, and the organizer gets the time proposed and a note;
// the event does not change.
func TestProposeTime(t *testing.T) {
	account, h := serverAccount(t)
	htmx := map[string]string{"HX-Request": "true"}
	if _, card := get(t, h, "/ng/agenda/e/8?a=10", htmx); !strings.Contains(card, `hx-get="/ng/agenda/e/8/proposer?a=10"`) {
		t.Fatalf("fiche sans « Proposer un autre horaire » :\n%s", card)
	}
	_, form := get(t, h, "/ng/agenda/e/8/proposer?a=10", htmx)
	for _, want := range []string{"Proposer un autre horaire", "« Réunion de rentrée », mercredi 4 novembre 2026, de 10:00 à 11:30. Claire Martin recevra la proposition",
		`name="datedebut" type="date" value="2026-11-04"`, `name="heuredebut" type="time" value="10:00"`, `name="heurefin" type="time" value="11:30"`, `hx-target="#evenement-contenu"`} {
		if !strings.Contains(form, want) {
			t.Fatalf("formulaire sans %q :\n%s", want, form)
		}
	}
	if strings.Contains(form, "cette date seulement") {
		t.Error("un événement seul n'a pas de date à part")
	}
	res, body := sendForm(t, h, "/ng/agenda/e/8/proposer", proposedForm)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Votre proposition pour « Réunion de rentrée », jeudi 5 novembre 2026, de 15:00 à 16:30, est partie vers Claire Martin.") {
		t.Fatalf("proposition : %d\n%s", res.StatusCode, body)
	}
	loc := time.UTC
	want := demo.Proposed{ID: "8", Proposal: mail.Proposal{Start: time.Date(2026, 11, 5, 15, 0, 0, 0, loc), End: time.Date(2026, 11, 5, 16, 30, 0, 0, loc), Text: proposedText}}
	if got := account.Proposals(); len(got) != 1 || got[0].ID != want.ID || got[0].Occurrence != "" || !got[0].Start.Equal(want.Start) ||
		!got[0].End.Equal(want.End) || got[0].WholeDay || got[0].Text != want.Text {
		t.Errorf("proposé : %+v", got)
	}
	if e, err := account.Event(t.Context(), "8", ""); err != nil || e.Start.Hour() != 10 {
		t.Errorf("l'événement ne change pas : %v %v", e, err)
	}

	// A date of a series goes alone.
	_, form = get(t, h, "/ng/agenda/e/11/proposer?a=10&o=20261109T140000Z", htmx)
	if !strings.Contains(form, "cette date seulement") || !strings.Contains(form, `name="o" value="20261109T140000Z"`) {
		t.Fatalf("une date de série :\n%s", form)
	}
	occurrence := url.Values{"o": {"20261109T140000Z"}}
	for k, v := range proposedForm {
		occurrence[k] = v
	}
	if res, _ = sendForm(t, h, "/ng/agenda/e/11/proposer", occurrence); res.StatusCode != http.StatusOK {
		t.Fatal(res.StatusCode)
	}
	if got := account.Proposals(); len(got) != 2 || got[1].ID != "11" || got[1].Occurrence != "20261109T140000Z" {
		t.Errorf("une date : %+v", got)
	}

	// A refusal keeps the date of the series.
	occurrence.Set("heurefin", "14:00")
	if _, body = sendForm(t, h, "/ng/agenda/e/11/proposer", occurrence); !strings.Contains(body, `name="o" value="20261109T140000Z"`) || !strings.Contains(body, "cette date seulement") {
		t.Errorf("refus d'une date :\n%s", body)
	}
	// A note is counted without the spaces around it.
	f := url.Values{}
	for k, v := range proposedForm {
		f[k] = v
	}
	f.Set("note", "  "+strings.Repeat("é", maxProposalNote)+"\n")
	if res, body = sendForm(t, h, "/ng/agenda/e/8/proposer", f); !strings.Contains(body, "Nouvel horaire proposé") {
		t.Fatalf("mot à la borne : %d\n%s", res.StatusCode, body)
	}
	if got := account.Proposals(); len(got) != 3 || !strings.HasSuffix(got[2].Text, "*~*~*\n\n"+strings.Repeat("é", maxProposalNote)) {
		t.Errorf("mot à la borne : %d", len(got))
	}

	// What is refused shows the form again, as it was typed.
	for change, words := range map[string]string{"heurefin=14:00": "La fin doit venir après le début", "datedebut=hier": "Ces dates ne sont pas valides",
		"note=" + strings.Repeat("a", maxProposalNote+1): "Ce message est trop long"} {
		f := url.Values{}
		for k, v := range proposedForm {
			f[k] = v
		}
		k, v, _ := strings.Cut(change, "=")
		f.Set(k, v)
		res, body = sendForm(t, h, "/ng/agenda/e/8/proposer", f)
		if res.StatusCode != http.StatusOK || !strings.Contains(body, words) || !strings.Contains(body, "Proposer un autre horaire") || !strings.Contains(body, `value="`+f.Get("datefin")+`"`) {
			t.Errorf("%s : %d\n%s", change, res.StatusCode, body)
		}
	}
	if len(account.Proposals()) != 3 {
		t.Error("un refus a proposé")
	}

	// Not to oneself, nor what is unknown, nor without the token.
	if _, card := get(t, h, "/ng/agenda/e/ev1?a=10", htmx); strings.Contains(card, "/proposer") {
		t.Error("l'organisateur se propose un horaire")
	}
	for _, u := range []string{"/ng/agenda/e/ev1/proposer?a=10", "/ng/agenda/e/8/proposer?a=99"} {
		if res, _ = get(t, h, u, htmx); res.StatusCode != http.StatusForbidden {
			t.Errorf("%s : %d", u, res.StatusCode)
		}
	}
	if res, _ = sendForm(t, h, "/ng/agenda/e/ev1/proposer", proposedForm); res.StatusCode != http.StatusForbidden {
		t.Errorf("organisateur : %d", res.StatusCode)
	}
	if res, _ = get(t, h, "/ng/agenda/e/inconnu/proposer", htmx); res.StatusCode != http.StatusNotFound {
		t.Errorf("inconnu : %d", res.StatusCode)
	}
	if res, _ = submit(t, h, http.MethodPost, "/ng/agenda/e/8/proposer", nil, proposedForm, nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("sans jeton : %d", res.StatusCode)
	}
	if len(account.Proposals()) != 3 {
		t.Error("un refus a proposé")
	}
}

// A mail whose invitation asks for nothing (a proposal received, a reply) offers no proposal, and
// refuses one.
func TestProposeTimeFromMailRefused(t *testing.T) {
	account := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	s, err := New(counterMail{account}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	if _, card := get(t, h, "/ng/d/2/m/8/msg/8/invitation", map[string]string{"HX-Request": "true"}); strings.Contains(card, "/proposer") {
		t.Error("« Proposer un autre horaire » sur une proposition reçue")
	}
	if res, _ := get(t, h, "/ng/d/2/m/8/msg/8/invitation/proposer", map[string]string{"HX-Request": "true"}); res.StatusCode != http.StatusForbidden {
		t.Errorf("formulaire : %d", res.StatusCode)
	}
	if res, _ := sendScript(t, h, "/ng/d/2/m/8/msg/8/invitation/proposer", "/ng/d/2/m/8", proposedForm); res.StatusCode != http.StatusForbidden || len(account.Proposals()) != 0 {
		t.Errorf("proposition : %d", res.StatusCode)
	}
}

// counterMail is the demo where the mail that invites is a proposal received (COUNTER).
type counterMail struct{ *demo.Store }

func (c counterMail) Message(ctx context.Context, id string) (*mail.Message, error) {
	m, err := c.Store.Message(ctx, id)
	if err == nil && m.Invitation != nil {
		inv := *m.Invitation
		inv.Method = "COUNTER"
		m.Invitation = &inv
	}
	return m, err
}

// An event of whole days is proposed in whole days: the form shows its last day.
func TestProposalViewWholeDay(t *testing.T) {
	s, err := New(demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	e := mail.Event{Title: "Séminaire", WholeDay: true, Start: time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC), End: time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)}
	if v := s.proposalView(formRequest(nil), &e, "/x"); v.DateStart != "2026-11-10" || v.DateEnd != "2026-11-11" {
		t.Errorf("%+v", v)
	}
}

// From the mail that invites: the invitation card offers it, the form takes the card's place,
// « Annuler » brings the card back, and once sent the card says what was proposed.
func TestProposeTimeFromMail(t *testing.T) {
	account, h := serverAccount(t)
	htmx := map[string]string{"HX-Request": "true"}
	if _, page := get(t, h, "/ng/d/2/m/8", nil); !strings.Contains(page, `hx-get="/ng/d/2/m/8/msg/8/invitation/proposer" hx-target="closest .invitation"`) {
		t.Fatalf("invitation sans « Proposer un autre horaire » :\n%s", page)
	}
	_, form := get(t, h, "/ng/d/2/m/8/msg/8/invitation/proposer", htmx)
	if !strings.Contains(form, `<form class="invitation ev-form" hx-post="/ng/d/2/m/8/msg/8/invitation/proposer" hx-target="this" hx-swap="outerHTML"`) ||
		!strings.Contains(form, `hx-get="/ng/d/2/m/8/msg/8/invitation" hx-target="closest form"`) {
		t.Fatalf("formulaire :\n%s", form)
	}
	if _, card := get(t, h, "/ng/d/2/m/8/msg/8/invitation", htmx); !strings.Contains(card, `<div class="invitation">`) || !strings.Contains(card, "Proposer un autre horaire") {
		t.Fatalf("la carte revient :\n%s", card)
	}
	f := url.Values{}
	for k, v := range proposedForm {
		f[k] = v
	}
	f.Set("datefin", "2026-11-04")
	if _, body := sendScript(t, h, "/ng/d/2/m/8/msg/8/invitation/proposer", "/ng/d/2/m/8", f); !strings.Contains(body, "La fin doit venir après le début") || !strings.Contains(body, `class="invitation ev-form"`) {
		t.Fatalf("refus :\n%s", body)
	}
	res, body := sendScript(t, h, "/ng/d/2/m/8/msg/8/invitation/proposer", "/ng/d/2/m/8", proposedForm)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `<div class="invitation">`) || !strings.Contains(body, "Vous avez proposé jeudi 5 novembre 2026, de 15:00 à 16:30 à l’organisateur.") ||
		!strings.Contains(res.Header.Get("HX-Trigger"), strconv.QuoteToASCII("Nouvel horaire proposé")) {
		t.Fatalf("proposition : %d %v\n%s", res.StatusCode, res.Header, body)
	}
	if got := account.Proposals(); len(got) != 1 || got[0].ID != "8" || got[0].Occurrence != "" || got[0].Text != proposedText {
		t.Errorf("proposé : %+v", got)
	}
	for _, u := range []string{"/ng/d/2/m/2/msg/2/invitation/proposer", "/ng/d/2/m/2/msg/2/invitation"} {
		if res, _ := get(t, h, u, htmx); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s : %d", u, res.StatusCode)
		}
	}
	if res, _ := submit(t, h, http.MethodPost, "/ng/d/2/m/8/msg/8/invitation/proposer", nil, proposedForm, nil); res.StatusCode != http.StatusForbidden || len(account.Proposals()) != 1 {
		t.Errorf("sans jeton : %d", res.StatusCode)
	}
}

// Only an invitation that asks for an answer, to someone else than its organizer, not cancelled;
// and, from the calendar, in a calendar of one's own, out of the trash.
func TestProposable(t *testing.T) {
	invite := mail.Event{OrganizerEmail: "claire.martin@exemple.fr"}
	mine := mail.Folder{ID: "10"}
	for name, c := range map[string]struct {
		e     mail.Event
		f     mail.Folder
		known bool
		want  bool
	}{
		"invitation":        {invite, mine, true, true},
		"REQUEST":           {mail.Event{OrganizerEmail: "c@exemple.fr", Method: "REQUEST"}, mine, true, true},
		"PUBLISH":           {mail.Event{OrganizerEmail: "c@exemple.fr", Method: "PUBLISH"}, mine, true, true},
		"COUNTER":           {mail.Event{OrganizerEmail: "c@exemple.fr", Method: "COUNTER"}, mine, true, false},
		"REPLY":             {mail.Event{OrganizerEmail: "c@exemple.fr", Method: "REPLY"}, mine, true, false},
		"organisateur":      {mail.Event{OrganizerEmail: "c@exemple.fr", Organizer: true}, mine, true, false},
		"sans organisateur": {mail.Event{}, mine, true, false},
		"annulé":            {mail.Event{OrganizerEmail: "c@exemple.fr", Cancelled: true}, mine, true, false},
		"inconnu":           {invite, mine, false, false},
		"partagé":           {invite, mail.Folder{ID: "u:1", Share: true, Rights: "rwidx"}, true, false},
		"corbeille":         {invite, mail.Folder{ID: "3", Trash: true}, true, false},
	} {
		if got := proposable(c.f, c.known, c.e); got != c.want {
			t.Errorf("%s : %v", name, got)
		}
		s := &Server{prefix: "/ng"}
		if c.f.ID == "10" && c.known {
			if got := s.cardInvitation(french, &c.e, "/ng/d/2/m/1/msg/1").Propose; got != c.want {
				t.Errorf("%s, dans un mail : %v", name, got)
			}
		}
	}
}

// A whole day proposed ends, as an event's, the next midnight.
func TestReadProposalWholeDay(t *testing.T) {
	v := ProposalView{Ev: mail.Event{Title: "Séminaire", WholeDay: true}}
	r := formRequest(url.Values{"datedebut": {"2026-11-10"}, "datefin": {"2026-11-11"}, "heuredebut": {"09:00"}})
	p, problem := readProposal(r, &v, time.UTC)
	if problem != "" || !p.WholeDay || !p.Start.Equal(time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)) || !p.End.Equal(time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)) ||
		!strings.Contains(p.Text, "Heure : du mardi 10 novembre 2026 au mercredi 11 novembre 2026\n") {
		t.Errorf("%q : %+v", problem, p)
	}
	r = formRequest(url.Values{"datedebut": {"2026-11-10"}, "datefin": {"2026-11-09"}})
	if _, problem = readProposal(r, &v, time.UTC); problem != "La fin doit venir après le début." {
		t.Errorf("%q", problem)
	}
}

// Classic's « Ré-inviter les participants »: the organizer's record offers it, and the invitation
// goes again, unchanged; for a date, that date as the store decides.
func TestResendInvitation(t *testing.T) {
	account, h := serverAccount(t)
	htmx := map[string]string{"HX-Request": "true"}
	if _, card := get(t, h, "/ng/agenda/e/ev1?a=10&o=20261109T080000Z", htmx); !strings.Contains(card, `hx-post="/ng/agenda/e/ev1/renvoyer?a=10&amp;o=20261109T080000Z" hx-swap="none"`) {
		t.Fatalf("fiche sans « Renvoyer l’invitation » :\n%s", card)
	}
	for _, u := range []string{"/ng/agenda/e/ev2?a=10", "/ng/agenda/e/8?a=10"} {
		if _, card := get(t, h, u, htmx); strings.Contains(card, "/renvoyer") {
			t.Errorf("%s : sans participant, ou pas l'organisateur", u)
		}
	}
	res, _ := sendScript(t, h, "/ng/agenda/e/ev1/renvoyer?a=10&o=20261109T080000Z", "/ng/agenda", nil)
	if res.StatusCode != http.StatusNoContent || !strings.Contains(res.Header.Get("HX-Trigger"), strconv.QuoteToASCII("Invitation renvoyée aux participants")) {
		t.Fatalf("renvoi : %d %v", res.StatusCode, res.Header)
	}
	if got := account.Resent(); len(got) != 1 || got[0].ID != "ev1" || got[0].Occurrence != "20261109T080000Z" {
		t.Errorf("renvoyé : %+v", got)
	}
	for _, u := range []string{"/ng/agenda/e/ev2/renvoyer?a=10", "/ng/agenda/e/8/renvoyer?a=10", "/ng/agenda/e/ev1/renvoyer?a=99"} {
		if res, _ := sendScript(t, h, u, "/ng/agenda", nil); res.StatusCode != http.StatusForbidden {
			t.Errorf("%s : %d", u, res.StatusCode)
		}
	}
	if res, _ := submit(t, h, http.MethodPost, "/ng/agenda/e/ev1/renvoyer?a=10", nil, url.Values{}, nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("sans jeton : %d", res.StatusCode)
	}
	if len(account.Resent()) != 1 {
		t.Error("un refus a renvoyé")
	}
}

// Only the organizer, with participants, of an event not cancelled, in a calendar it writes, out of
// the trash.
func TestResendable(t *testing.T) {
	mine := mail.Folder{ID: "10"}
	org := mail.Event{Organizer: true, Participants: []mail.Participant{{Email: "c@exemple.fr"}}}
	for name, c := range map[string]struct {
		e     mail.Event
		f     mail.Folder
		known bool
		want  bool
	}{
		"organisateur":     {org, mine, true, true},
		"invité":           {mail.Event{Participants: org.Participants}, mine, true, false},
		"seul":             {mail.Event{Organizer: true}, mine, true, false},
		"annulé":           {mail.Event{Organizer: true, Participants: org.Participants, Cancelled: true}, mine, true, false},
		"inconnu":          {org, mine, false, false},
		"partagé lecture":  {org, mail.Folder{ID: "u:1", Share: true, Rights: "r"}, true, false},
		"partagé écriture": {org, mail.Folder{ID: "u:1", Share: true, Rights: "rwidx"}, true, true},
		"corbeille":        {org, mail.Folder{ID: "3", Trash: true}, true, false},
	} {
		if got := resendable(c.f, c.known, c.e); got != c.want {
			t.Errorf("%s : %v", name, got)
		}
	}
}

// resendCore is a source as the core is for sending again: the server says whether the account has it, and the source says whom it told.
type resendCore struct {
	*demo.Store
	offered bool
	told    int
	calls   int
}

func (c *resendCore) ResendOffered(context.Context) bool { return c.offered }
func (c *resendCore) ResendInvitationCounted(_ context.Context, _, _ string) (int, error) {
	c.calls++
	return c.told, nil
}

// The button is shown, and the request answered, by what the source says for the account, and both say the same; the answer says whom it told
// and the button keeps itself from a second click and says that a series goes whole.
func TestResendIsOfferedByTheAccountAndSaysWhomItTold(t *testing.T) {
	htmx := map[string]string{"HX-Request": "true"}
	for _, offered := range []bool{false, true} {
		c := &resendCore{offered: offered, told: 2}
		_, h, _ := tasksAtTime(t, func(d *demo.Store) mail.Store { c.Store = d; return c })
		_, card := get(t, h, "/ng/agenda/e/ev1?a=10&o=20261109T080000Z", htmx)
		res, _ := sendScript(t, h, "/ng/agenda/e/ev1/renvoyer?a=10&o=20261109T080000Z", "/ng/agenda", nil)
		if offered {
			if !strings.Contains(card, "/renvoyer") || !strings.Contains(card, "toute la série") || !strings.Contains(card, "hx-disabled-elt=\"this\" title=") {
				t.Errorf("the account has it, the page does not offer it, or does not say that a series goes whole:\n%s", card)
			}
			var trigger map[string]string
			_ = json.Unmarshal([]byte(res.Header.Get("HX-Trigger")), &trigger)
			say := trigger["annoncer"]
			if res.StatusCode != http.StatusNoContent || c.calls != 1 || !strings.Contains(say, "renvoyée à 2 participants") {
				t.Errorf("sent again: %d %q, %d calls", res.StatusCode, say, c.calls)
			}
			continue
		}
		if strings.Contains(card, "/renvoyer") || res.StatusCode != http.StatusForbidden || c.calls != 0 {
			t.Errorf("the account has not got it: card %v, request %d, %d calls", strings.Contains(card, "/renvoyer"), res.StatusCode, c.calls)
		}
	}
}
