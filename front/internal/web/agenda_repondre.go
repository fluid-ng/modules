// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// answerFromMessage answers an invitation that the calendar does not hold, from the message that carries it (mail.InvitationReplier): the source
// makes the meeting from the message, with the answer, and says its event; the card is then the calendar's own. A click is one call to the source
// (a second one answers again, and the source sends another reply), so the button keeps itself from a second click, and the page
// does not keep a guard of its own for it: the one of the forms is the same for every gesture. The source judges the request again
// as it judged the card: what the card did not offer is refused here.
func (s *Server) answerFromMessage(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	verb := r.PostFormValue("verbe")
	if !mail.VerbValid(verb) {
		http.Error(w, lang(r).T("unknown reply"), http.StatusBadRequest)
		return
	}
	if s.answerer == nil {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	folderID, id, msg := r.PathValue("dossier"), r.PathValue("id"), r.PathValue("msg")
	// « Do not notify the organizer » is the checkbox of every answer of the card: ticked, the meeting is made and nothing is sent.
	eventID, occurrence, err := s.answerer.AnswerInvitation(ctx, msg, verb, r.PostFormValue("silence") != "1")
	if err != nil {
		s.failure(w, r, err)
		return
	}
	announce(w, lang(r).T(announcementResponse[verb]))
	if eventID == "" { // a refusal that leaves nothing in the calendar
		s.render(w, r, "invitation-refusee", nil)
		return
	}
	e, err := s.store.Event(ctx, eventID, occurrence)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	e.Response = codesResponse[verb]
	in(s.store.Timezone(ctx), &e.Start, &e.End)
	s.render(w, r, "invitation", s.cardInvitation(lang(r), e, s.prefix+"/d/"+url.PathEscape(folderID)+"/m/"+url.PathEscape(id)+"/msg/"+url.PathEscape(msg)))
}

// unappliedText is what the card says of the reason a source gave for not putting a message's file in the calendar: a clause for each code of the core,
// and, for a code it does not know, the plain fact. "" says nothing (the source gave none). The file is an invitation (a REQUEST), or a message that
// answers one, or cancels it (a REPLY, a CANCEL): the sentence says which. It says what the core did, not what any other server does.
func unappliedText(l *i18n.Lang, code, method string) string {
	if code == "" {
		return ""
	}
	invitation := method == "" || method == "REQUEST" || method == "PUBLISH"
	var why string
	switch code {
	case "dmarc":
		why = l.T("the server could not confirm that the message comes from its sender")
	case "wrongSender":
		why = l.T("the message does not come from the organizer the file names")
	case "bounds":
		why = l.T("the server did not have the time to read the file")
	case "notVouched":
		why = l.T("the file does not say what the sender's calendar says")
	case "notInvited":
		why = l.T("you are not among those it is addressed to")
	case "organizes":
		why = l.T("you organize this meeting")
	case "noObject":
		why = l.T("the file answers or cancels a meeting that your calendar does not hold")
	case "outdated":
		why = l.T("your calendar holds a more recent version of this meeting")
	case "unsupported":
		why = l.T("the server does not handle this file")
	case "unreadable":
		why = l.T("the server could not read the file")
	case "refused":
		why = l.T("your calendar could not keep the meeting")
	}
	switch {
	case why == "" && invitation:
		return l.T("This invitation was not put in your calendar.")
	case why == "":
		return l.T("This message was not applied to your calendar.")
	case invitation:
		return l.Tf("This invitation was not put in your calendar: %s.", why)
	}
	return l.Tf("This message was not applied to your calendar: %s.", why)
}
