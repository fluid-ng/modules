// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// An invitation the core did not apply to the calendar: the message says why (Email invitationNotApplied, written when it was delivered), and the
// account may still answer it (CalendarEvent/answerOffered), as a mail program answers from the message. The core answers for the event it makes
// from the message: it refuses what it would refuse at delivery, so the card offers the answer only where it can succeed.

// answerReasons are the reasons the core gave for which the answer is still taken: the sender could not be vouched for (dmarc) or is not the
// organizer (wrongSender), the work was cut short (bounds), and « no reason » (an invitation that was filed as junk by mistake, and put back in the
// inbox, has none). Not the others: the answer does the same work as the delivery and would be refused each time (unreadable, unsupported,
// refused), or judges the organizer and not the sender (notVouched), or is not for the account (notInvited, organizes, noObject, outdated).
var answerReasons = map[string]bool{"": true, "dmarc": true, "wrongSender": true, "bounds": true}

// notAppliedReason reads why the core did not apply the invitation of a message: "" when it gives none, an error when it cannot be read (the card
// then stays what it was). It is asked of the account that has the scheduling capability, in a call of its own and for a message that carries a
// calendar file only: asked with the capability in using and not offered, the whole read of a message would fail.
func (s *Store) notAppliedReason(ctx context.Context, j *jmapSession, id string) (string, error) {
	_, rs, err := s.api(ctx, []string{capCore, capMail, capScheduling},
		call("Email/get", map[string]any{"accountId": j.mailAccount(), "ids": []string{id}, "properties": []string{"invitationNotApplied"}}, "n"))
	if err != nil {
		return "", err
	}
	var got struct {
		List []struct {
			NotApplied *struct {
				Reason string `json:"reason"`
			} `json:"invitationNotApplied"`
		} `json:"list"`
	}
	if err := decode(rs[0], "Email/get", &got); err != nil {
		return "", err
	}
	if len(got.List) != 1 || got.List[0].NotApplied == nil {
		return "", nil
	}
	return got.List[0].NotApplied.Reason, nil
}

// unapplied says what the card says of a message whose invitation the calendar does not hold: the reason the core gave, and whether the account may
// answer anyway. It is what is shown and what a click is checked against, by the same reading.
func (s *Store) unapplied(ctx context.Context, e coreMessage, r *invitationRead) (reason string, answerable bool) {
	if e.acct != "" || r == nil || r.held != nil {
		return "", false
	}
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return "", false
	}
	account := j.calendarsAccount()
	if _, ok := j.Capabilities[capScheduling]; !ok {
		return "", false
	}
	if _, ok := j.Accounts[j.mailAccount()].Capabilities[capScheduling]; !ok {
		return "", false
	}
	reason, err = s.notAppliedReason(ctx, j, e.ID)
	if err != nil {
		return "", false
	}
	return reason, s.mayAnswer(ctx, j, account, e, r, reason)
}

// mayAnswer says whether CalendarEvent/answerOffered can take the answer to the invitation of a message: the server follows it for the account, the
// file is a REQUEST that is not cancelled, for a meeting the account does not organize and is invited to, from a message that is not in the junk
// folder, and the calendar holds nothing under the file's UID (an event of another organizer, or a series without that date, would be answered
// instead: the core answers for the event it keeps).
func (s *Store) mayAnswer(ctx context.Context, j *jmapSession, account string, e coreMessage, r *invitationRead, reason string) bool {
	if !j.scheduling(account, "answerOffered") || !answerReasons[reason] || r.uidHeld || r.method != "REQUEST" || strings.EqualFold(r.file.Status, "cancelled") {
		return false
	}
	self, err := s.identities(ctx, j)
	if err != nil {
		return false
	}
	organizer := r.file.organizerOf()
	if organizer == "" || slices.Contains(self, organizer) {
		return false
	}
	invited := false
	for _, p := range r.file.Participants {
		invited = invited || !p.IsOwner && p.isMine(self)
	}
	if !invited {
		return false
	}
	_, m, err := s.mailboxes(ctx)
	if err != nil {
		return false
	}
	roleOf, _ := m.roles(j.mailAccount())
	for id := range e.MailboxIDs {
		if roleOf[id] == "junk" {
			return false
		}
	}
	return true
}

// What the core says of an answer it refuses (CalendarEvent/answerOffered), each in words of its own: nothing is written, nothing is sent. notVouched
// is also what it says, by design, of an answer to an organizer who is an account of the same server whose own calendar does not hold the meeting:
// the delivery says the first fault it found (the sender is not the organizer) and only the answer judges the organizer's own object. The card
// offers the answer there (the front cannot know that the organizer is of the server), and the click is refused in these words.
var (
	errAnswerNotInvitation = mail.Say(i18n.New("This message carries no invitation that can be answered from here."))
	errAnswerNotInvited    = mail.Say(i18n.New("You are not invited to this meeting."))
	errAnswerOrganizes     = mail.Say(i18n.New("You organize this meeting: there is nothing to answer."))
	errAnswerCancelled     = mail.Say(i18n.New("This meeting is cancelled."))
	errAnswerOutdated      = mail.Say(i18n.New("Your calendar holds a more recent version of this meeting."))
	errAnswerNotVouched    = mail.Say(i18n.New("The sender of this invitation could not be vouched for: it cannot be answered from here."))
	errAnswerNoDate        = mail.Say(i18n.New("This date is not in the meeting."))
	errAnswerOverQuota     = mail.Say(i18n.New("Your mailbox is full: nothing was written."))
	errAnswerNotSeen       = mail.Say(i18n.New("The answer was taken, but the meeting is not in your calendar yet: open the message again."))
)

// answerError says what a refusal of CalendarEvent/answerOffered is, by the type the core gives it.
func answerError(err error) error {
	var me *MethodError
	if !errors.As(err, &me) {
		return err
	}
	switch me.Type {
	case "notFound":
		return mail.ErrNotFound
	case "notAnInvitation":
		return errAnswerNotInvitation
	case "notInvited":
		return errAnswerNotInvited
	case "organizes":
		return errAnswerOrganizes
	case "cancelled":
		return errAnswerCancelled
	case "outdated":
		return errAnswerOutdated
	case "notVouched":
		return errAnswerNotVouched
	case "noSuchOccurrence":
		return errAnswerNoDate
	case "overQuota":
		return errAnswerOverQuota
	case "forbidden", "accountNotSupportedByMethod":
		return mail.ErrNotOffered
	}
	return setError(err)
}

// verbStatus is the participationStatus of the answer a verb of the page gives.
var verbStatus = map[string]string{"ACCEPT": "accepted", "TENTATIVE": "tentative", "DECLINE": "declined"}

// AnswerInvitation answers the invitation of a message that the calendar does not hold: the core makes the meeting in the calendar with the
// answer, and, when send is true, sends the REPLY to the organizer. eventID is the event it made, "" when the answer is a refusal that leaves
// nothing in the calendar. Everything the card checked is checked again here, by the same reading; a click is one call, and a second one answers
// again (a second REPLY): the page keeps the button from a second click. The core keeps no trace of a refusal that leaves nothing, and its reason
// stays that of the delivery: a card opened again after a refusal offers the answer again (nothing is hidden by what was done).
func (s *Store) AnswerInvitation(ctx context.Context, msg, verb string, send bool) (eventID, occurrence string, err error) {
	status, ok := verbStatus[verb]
	if !ok {
		return "", "", mail.ErrNotOffered
	}
	acct, raw, err := s.accountOf(ctx, msg)
	if err != nil {
		return "", "", err
	}
	if acct != "" {
		return "", "", mail.ErrNotOffered
	}
	es, _, err := s.emails(ctx, acct, []string{raw}, []string{"mailboxIds", "attachments", "textBody", "htmlBody"})
	if err != nil {
		return "", "", err
	}
	if len(es) == 0 {
		return "", "", mail.ErrNotFound
	}
	r, err := s.readInvitation(ctx, es[0])
	if err != nil || r == nil {
		return "", "", mail.ErrNotOffered
	}
	if _, may := s.unapplied(ctx, es[0], r); !may {
		return "", "", mail.ErrNotOffered
	}
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return "", "", err
	}
	args := map[string]any{"accountId": j.calendarsAccount(), "emailId": raw, "participationStatus": status, "sendSchedulingMessages": send}
	// The date of a series the file names, as the file wrote it (a local time and its zone, if it has one).
	if r.file.RecurrenceID != nil && *r.file.RecurrenceID != "" {
		args["recurrenceId"] = *r.file.RecurrenceID
		if r.file.RecurrenceIDZone != nil && *r.file.RecurrenceIDZone != "" {
			args["recurrenceIdTimeZone"] = *r.file.RecurrenceIDZone
		}
	}
	_, rs, err := s.api(ctx, []string{capCore, capCalendars, capScheduling}, call("CalendarEvent/answerOffered", args, "a"))
	if err != nil {
		return "", "", answerError(err)
	}
	var got struct {
		EventID *string `json:"eventId"`
	}
	if err := decode(rs[0], "CalendarEvent/answerOffered", &got); err != nil {
		return "", "", answerError(err)
	}
	if got.EventID == nil {
		return "", "", nil
	}
	// The event the core says it made is read where the calendar shows it, by the message, as the card does: the page also needs the date the
	// answer is of (the key of an occurrence, in the zone the series is kept in, or none for an event of one date of its own), which the file and
	// the calendar give together and the core's answer does not. The id the core gives (eventId, one that CalendarEvent/get knows: the date
	// answered when it has an event of its own, else the series) is the id this reading finds.
	after, err := s.readInvitation(ctx, es[0])
	if err != nil || after == nil || after.held == nil {
		return "", "", errAnswerNotSeen
	}
	return after.held.ID, after.held.Occurrence, nil
}
