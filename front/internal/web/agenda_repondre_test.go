// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// answeringSource is a source that answers an invitation its calendar does not hold (mail.InvitationReplier): what it was asked is kept.
type answeringSource struct {
	*cardSource
	asked               []string
	eventID, occurrence string
	err                 error
}

func (a *answeringSource) AnswerInvitation(_ context.Context, msg, verb string, send bool) (string, string, error) {
	a.asked = append(a.asked, msg+"|"+verb+"|"+map[bool]string{true: "send", false: "silent"}[send])
	return a.eventID, a.occurrence, a.err
}

func fromFile(reason string, answerable bool) mail.Event {
	e := invited()
	e.FromFile, e.ID, e.NotApplied, e.Answerable = true, "", reason, answerable
	return e
}

// The card says why the invitation is not in the calendar, and offers the three answers where the source says it takes them: the answer goes to the
// organizer the file names, whose address is written; the old sentence « no answer is offered » goes with the answers.
func TestTheCardOfAnInvitationNotInTheCalendarOffersTheAnswerWhereTheSourceTakesIt(t *testing.T) {
	e := fromFile("dmarc", true)
	page := cardOf(t, &cardSource{card: &e, missing: true})
	for _, want := range []string{"le serveur n’a pas pu confirmer que le message vient bien de son expéditeur", "Vous pouvez répondre quand même", "prof@example.org",
		`hx-post="/ng/d/2/m/1/msg/1/invitation/repondre"`, `"verbe":"ACCEPT"`, `"verbe":"TENTATIVE"`, `"verbe":"DECLINE"`, `data-repondre`, `name="silence"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the card lacks %q", want)
		}
	}
	if strings.Contains(page, "aucune réponse n’est offerte d’ici") {
		t.Error("the card offers the answers and says that none is offered")
	}
	// No reason (a message put back in the inbox from junk): the answer, without « quand même ».
	e = fromFile("", true)
	page = cardOf(t, &cardSource{card: &e, missing: true})
	if !strings.Contains(page, "Vous pouvez répondre :") || strings.Contains(page, "quand même") || !strings.Contains(page, `"verbe":"ACCEPT"`) {
		t.Errorf("no reason, an answer:\n%s", page)
	}
	// A reason with no answer (the core would refuse it again): the reason, no button, the old sentence.
	e = fromFile("refused", false)
	page = cardOf(t, &cardSource{card: &e, missing: true})
	if !strings.Contains(page, "votre agenda n’a pas pu garder la réunion") || strings.Contains(page, `"verbe"`) || !strings.Contains(page, "aucune réponse n’est offerte d’ici") {
		t.Errorf("a reason with no answer:\n%s", page)
	}
	// A code that a later core may give: a reason all the same, no button.
	e = fromFile("a-code-from-later", false)
	page = cardOf(t, &cardSource{card: &e, missing: true})
	if !strings.Contains(page, "Cette invitation n’a pas été mise dans votre agenda.") || strings.Contains(page, `"verbe"`) {
		t.Errorf("an unknown code:\n%s", page)
	}
	// A source that says nothing (no reason, nothing offered): the card as it was.
	e = fromFile("", false)
	page = cardOf(t, &cardSource{card: &e, missing: true})
	if strings.Contains(page, "Cette invitation n’a pas été mise") || strings.Contains(page, `"verbe"`) {
		t.Errorf("a source that says nothing:\n%s", page)
	}
}

// The click is one call to the source, the answer and whether to send it; what comes back is the calendar's own card, or, for a refusal that
// leaves nothing, the line that says so; a refusal of the source is a refusal; a source without the method has no such route.
func TestTheClickAnswersAnInvitationTheCalendarDoesNotHold(t *testing.T) {
	e := fromFile("dmarc", true)
	post := func(a *answeringSource, form url.Values) (int, string, map[string]string) {
		_, h, _ := tasksAtTime(t, func(d *demo.Store) mail.Store { a.cardSource.Store = d; return a })
		res, body := postScript(t, h, "/ng/d/2/m/1/msg/1/invitation/repondre", form)
		var trigger map[string]string
		_ = json.Unmarshal([]byte(res.Header.Get("HX-Trigger")), &trigger)
		return res.StatusCode, body, trigger
	}
	a := &answeringSource{cardSource: &cardSource{card: &e, missing: true}, eventID: "n7"}
	status, body, trigger := post(a, url.Values{"verbe": {"ACCEPT"}})
	if status != 200 || len(a.asked) != 1 || a.asked[0] != "1|ACCEPT|send" || !strings.Contains(body, "Cours") || strings.Contains(body, "Vous pouvez répondre") ||
		!strings.Contains(trigger["annoncer"], "accept") && !strings.Contains(trigger["annoncer"], "Accept") {
		t.Errorf("answer: %d %v %v\n%s", status, a.asked, trigger, body)
	}
	a = &answeringSource{cardSource: &cardSource{card: &e, missing: true}, eventID: "n7"}
	if status, _, _ := post(a, url.Values{"verbe": {"TENTATIVE"}, "silence": {"1"}}); status != 200 || len(a.asked) != 1 || a.asked[0] != "1|TENTATIVE|silent" {
		t.Errorf("silent: %d %v", status, a.asked)
	}
	a = &answeringSource{cardSource: &cardSource{card: &e, missing: true}}
	if status, body, _ := post(a, url.Values{"verbe": {"DECLINE"}}); status != 200 || !strings.Contains(body, "pas dans votre agenda") {
		t.Errorf("a refusal that leaves nothing: %d\n%s", status, body)
	}
	a = &answeringSource{cardSource: &cardSource{card: &e, missing: true}, err: mail.ErrNotOffered}
	if status, _, _ := post(a, url.Values{"verbe": {"ACCEPT"}}); status < 400 {
		t.Errorf("a refusal of the source: %d", status)
	}
	a = &answeringSource{cardSource: &cardSource{card: &e, missing: true}}
	if status, _, _ := post(a, url.Values{"verbe": {"MAYBE"}}); status != 400 || len(a.asked) != 0 {
		t.Errorf("a verb that is none: %d, %v", status, a.asked)
	}
	// A source that does not answer so: no such route.
	c := &cardSource{card: &e, missing: true}
	_, h, _ := tasksAtTime(t, func(d *demo.Store) mail.Store { c.Store = d; return c })
	if res, _ := postScript(t, h, "/ng/d/2/m/1/msg/1/invitation/repondre", url.Values{"verbe": {"ACCEPT"}}); res.StatusCode != 404 {
		t.Errorf("a source that does not answer: %d", res.StatusCode)
	}
}

// Each reason the core gives has a sentence of its own; a code it does not know, the plain fact; none, nothing.
func TestEachReasonHasASentence(t *testing.T) {
	seen := map[string]string{}
	for _, code := range []string{"dmarc", "wrongSender", "bounds", "notVouched", "notInvited", "organizes", "noObject", "outdated", "unsupported", "unreadable", "refused"} {
		s := unappliedText(i18n.English, code, "REQUEST")
		if s == "" || seen[s] != "" {
			t.Errorf("%s: %q (the same as %s)", code, s, seen[s])
		}
		seen[s] = code
	}
	if unappliedText(i18n.English, "", "REQUEST") != "" || unappliedText(i18n.English, "later", "REQUEST") != "This invitation was not put in your calendar." {
		t.Error("none says nothing, an unknown code the plain fact")
	}
}

// A cancellation or an answer that was not applied is not « this invitation »: the sentence says « this message », for every code, and a code
// that is not known is a message that was not applied, plain.
func TestAMessageThatIsNotAnInvitationIsNotCalledOne(t *testing.T) {
	for _, method := range []string{"CANCEL", "REPLY"} {
		for _, code := range []string{"noObject", "notInvited", "outdated", "later"} {
			s := unappliedText(i18n.English, code, method)
			if !strings.HasPrefix(s, "This message was not applied to your calendar") {
				t.Errorf("%s %s: %q", method, code, s)
			}
			if strings.HasPrefix(s, "This invitation") {
				t.Errorf("%s %s calls the message an invitation: %q", method, code, s)
			}
		}
	}
	if got := unappliedText(i18n.English, "noObject", "REQUEST"); got != "This invitation was not put in your calendar: the file answers or cancels a meeting that your calendar does not hold." {
		t.Errorf("an invitation: %q", got)
	}
}
