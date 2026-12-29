// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// cardSource is a source as the core is for the invitation a message carries: it says the event of the calendar the message's invitation is
// (mail.InvitationEvent), and gives the message the card it is told to, which the tests set.
type cardSource struct {
	*demo.Store
	card       *mail.Event
	target     string // the event InvitationEvent says
	occurrence string
	missing    bool // the calendar holds no such event
	answered   []string
}

func (c *cardSource) InvitationsUnsent() bool { return false }
func (c *cardSource) NoAway() bool            { return true }
func (c *cardSource) NoAnswerNote() bool      { return true }
func (c *cardSource) NoProposal() bool        { return true }

func (c *cardSource) InvitationEvent(_ context.Context, msg string) (string, string, error) {
	if c.missing {
		return "", "", mail.ErrNotFound
	}
	return c.target, c.occurrence, nil
}

func (c *cardSource) give(m *mail.Message) {
	if c.card != nil {
		e := *c.card
		m.Invitation = &e
	}
}

func (c *cardSource) Message(ctx context.Context, id string) (*mail.Message, error) {
	m, err := c.Store.Message(ctx, id)
	if m != nil {
		c.give(m)
	}
	return m, err
}

func (c *cardSource) Thread(ctx context.Context, id, folder string) (*mail.Thread, error) {
	t, err := c.Store.Thread(ctx, id, folder)
	if t != nil {
		for i := range t.Messages {
			c.give(&t.Messages[i])
		}
	}
	return t, err
}

func (c *cardSource) RespondInvitation(_ context.Context, id, occurrence, verb string, _ mail.InviteReply) error {
	c.answered = append(c.answered, id+"|"+occurrence+"|"+verb)
	return nil
}

func (c *cardSource) Event(_ context.Context, id, occurrence string) (*mail.Event, error) {
	start := time.Date(2026, 12, 21, 18, 0, 0, 0, time.UTC)
	return &mail.Event{ID: id, Occurrence: occurrence, Title: "Cours", Start: start, End: start.Add(time.Hour), OrganizerEmail: "prof@example.org"}, nil
}

func cardOf(t *testing.T, c *cardSource) string {
	t.Helper()
	_, h, _ := tasksAtTime(t, func(d *demo.Store) mail.Store { c.Store = d; return c })
	_, msg := get(t, h, "/ng/d/2/m/1/msg/1", map[string]string{"HX-Request": "true"})
	return msg
}

func invited() mail.Event {
	start := time.Date(2026, 12, 21, 18, 0, 0, 0, time.UTC)
	return mail.Event{ID: "iv", Title: "Cours", Start: start, End: start.Add(time.Hour), OrganizerEmail: "prof@example.org", OrganizerName: "Prof", Method: "REQUEST"}
}

// The card of an invitation the calendar holds offers the answers; one drawn from the file alone says whose word it is, offers none, and
// shows the file's text as text.
func TestTheCardSaysWhoseWordItIs(t *testing.T) {
	// Held: the answers, and nothing of the file's word.
	held := invited()
	page := cardOf(t, &cardSource{card: &held, target: "iv"})
	if !strings.Contains(page, `hx-vals='{"verbe":"ACCEPT"}'`) || strings.Contains(page, "Tiré du message") || strings.Contains(page, "Proposer un autre horaire") {
		t.Errorf("an invitation the calendar holds: the answers are offered, nothing is said of the file")
	}
	// The file alone: the line, no answer, the title as text, the organizer next to the sender when they differ.
	alone := invited()
	alone.FromFile, alone.ID, alone.Title = true, "", `<b>Cours</b> <a href="https://example.org/x">x</a>`
	page = cardOf(t, &cardSource{card: &alone, missing: true})
	switch {
	case !strings.Contains(page, "Tiré du message, pas de votre agenda"):
		t.Errorf("a card from the file does not say so")
	case strings.Contains(page, `"verbe"`) || strings.Contains(page, "Réponse") && strings.Contains(page, "hx-post"):
		t.Errorf("a card from the file offers an answer")
	case strings.Contains(page, "<b>Cours</b>") || strings.Contains(page, `href="https://example.org/x"`):
		t.Errorf("the title of the file is markup or a link")
	case !strings.Contains(page, "&lt;b&gt;Cours&lt;/b&gt;"):
		t.Errorf("the title of the file is not shown as text")
	case !strings.Contains(page, "Le fichier nomme Prof comme organisateur"):
		t.Errorf("the organizer of the file is not named next to the sender")
	}
}

// What the file claims and the calendar does not carry is given as the sender's word.
func TestTheFilesClaimsAreSaidAsTheSendersWord(t *testing.T) {
	cancel := invited()
	cancel.Method, cancel.FileCancels = "CANCEL", true
	page := cardOf(t, &cardSource{card: &cancel, target: "iv"})
	if !strings.Contains(page, "l’évènement de votre agenda n’est pas annulé") || strings.Contains(page, "Cet évènement est annulé") {
		t.Errorf("a cancellation the event does not carry is affirmed or not said")
	}
	newer := invited()
	newer.FileNewer = true
	if page = cardOf(t, &cardSource{card: &newer, target: "iv"}); !strings.Contains(page, "version de cet évènement plus récente") {
		t.Errorf("a newer file is not said")
	}
	reply := invited()
	reply.Method = "REPLY"
	reply.FileReplies = []mail.Participant{{Name: "Zoé", Email: "zoe@example.org", Response: mail.ResponseAccepted}}
	reply.Replied = []mail.Participant{{Name: "Max", Email: "max@example.org", Response: mail.ResponseRefused}}
	page = cardOf(t, &cardSource{card: &reply, target: "iv"})
	if !strings.Contains(page, "Ce message dit que Zoé a répondu") || !strings.Contains(page, "Max a répondu") || strings.Contains(page, `"verbe"`) {
		t.Errorf("replies: the file's word and the event's are not told apart, or an answer is offered")
	}
}

// The click answers the event the source says, with its date, and not the message: the same resolution as the card.
func TestTheClickAnswersTheEventTheSourceSays(t *testing.T) {
	held := invited()
	c := &cardSource{card: &held, target: "iv", occurrence: "20261221T180000"}
	_, h, _ := tasksAtTime(t, func(d *demo.Store) mail.Store { c.Store = d; return c })
	res, _ := postScript(t, h, "/ng/d/2/m/1/msg/1/invitation", url.Values{"verbe": {"ACCEPT"}})
	if res.StatusCode >= 400 || len(c.answered) != 1 || c.answered[0] != "iv|20261221T180000|ACCEPT" {
		t.Errorf("status %d, answered %v: the event and its date, not the message", res.StatusCode, c.answered)
	}
	// A message whose invitation the calendar does not hold answers nothing.
	c = &cardSource{card: &held, missing: true}
	_, h, _ = tasksAtTime(t, func(d *demo.Store) mail.Store { c.Store = d; return c })
	res, _ = postScript(t, h, "/ng/d/2/m/1/msg/1/invitation", url.Values{"verbe": {"ACCEPT"}})
	if res.StatusCode < 400 || len(c.answered) != 0 {
		t.Errorf("status %d, answered %v: nothing to answer", res.StatusCode, c.answered)
	}
}

// The account's own meeting is shown, and no answer is offered on it.
func TestTheCardOfTheAccountsOwnMeetingOffersNoAnswer(t *testing.T) {
	own := invited()
	own.Organizer, own.NoAnswer = true, true
	page := cardOf(t, &cardSource{card: &own, target: "iv"})
	if strings.Contains(page, `"verbe"`) || strings.Contains(page, "Proposer un autre horaire") || !strings.Contains(page, "Voir dans l’agenda") {
		t.Errorf("an answer is offered on the account's own meeting, or the card has no link to it")
	}
}
