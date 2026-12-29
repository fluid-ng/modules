// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// ProposalView is the form that proposes another time to the organizer of an invitation, as
// Classic's « Proposer un nouvel horaire », then what it did. It opens in the calendar's dialog,
// or in the invitation card of a mail (FromMail).
type ProposalView struct {
	Ev                                     mail.Event
	When, Action, Occurrence               string
	DateStart, HourStart, DateEnd, HourEnd string
	Note, Error                            string
	FromMail                               bool
	Back                                   string // from a mail: the invitation card, as it was
}

// maxProposalNote bounds the note joined to a proposal.
const maxProposalNote = 4000

// proposable says whether the account can propose another time: an invitation it answers, that
// asks for an answer, not cancelled, in a calendar of its own (as it answers), out of the trash,
// as Classic offers it (ZmCalViewController, ZmInviteMsgView).
func proposable(f mail.Folder, known bool, e mail.Event) bool {
	return e.Invite() && e.Requested() && !e.Cancelled && known && !f.Share && !f.Trash
}

// proposalTarget loads the event, from the calendar, and says whether a time can be proposed.
func (s *Server) proposalTarget(r *http.Request, occurrence string) (*mail.Event, bool, error) {
	e, err := s.store.Event(r.Context(), r.PathValue("id"), occurrence)
	if err != nil {
		return nil, false, err
	}
	e.CalendarID = cmp.Or(r.FormValue("a"), e.CalendarID)
	f, known := s.calendarOf(r, e.CalendarID)
	return e, proposable(f, known, *e), nil
}

// proposalView fills the form with the event's time, as it is now.
func (s *Server) proposalView(r *http.Request, e *mail.Event, action string) ProposalView {
	loc := s.store.Timezone(r.Context())
	d, f := e.Start.In(loc), e.End.In(loc)
	if e.WholeDay {
		f = f.AddDate(0, 0, -1) // the form shows the last day, as the event's does
	}
	return ProposalView{Ev: *e, When: lowerFirst(lang(r), whenEvent(lang(r), *e, loc)), Action: action, Occurrence: e.Occurrence,
		DateStart: d.Format("2006-01-02"), HourStart: d.Format("15:04"), DateEnd: f.Format("2006-01-02"), HourEnd: f.Format("15:04")}
}

// readProposal reads the time proposed, and writes the message the organizer gets.
func readProposal(r *http.Request, v *ProposalView, loc *time.Location) (mail.Proposal, string) {
	v.DateStart, v.HourStart = r.PostFormValue("datedebut"), r.PostFormValue("heuredebut")
	v.DateEnd, v.HourEnd = r.PostFormValue("datefin"), r.PostFormValue("heurefin")
	v.Note = strings.TrimSpace(r.PostFormValue("note"))
	p := mail.Proposal{WholeDay: v.Ev.WholeDay}
	var err1, err2 error
	if p.WholeDay {
		p.Start, err1 = time.ParseInLocation("2006-01-02", v.DateStart, loc)
		p.End, err2 = time.ParseInLocation("2006-01-02", v.DateEnd, loc)
		p.End = p.End.AddDate(0, 0, 1)
	} else {
		p.Start, err1 = time.ParseInLocation("2006-01-02 15:04", v.DateStart+" "+v.HourStart, loc)
		p.End, err2 = time.ParseInLocation("2006-01-02 15:04", v.DateEnd+" "+v.HourEnd, loc)
	}
	switch {
	case err1 != nil || err2 != nil:
		return p, lang(r).T("These dates are not valid.")
	case !p.End.After(p.Start):
		return p, lang(r).T("The end must come after the start.")
	case len([]rune(v.Note)) > maxProposalNote:
		return p, lang(r).T("This message is too long.")
	}
	p.Text = mail.ProposalText(lang(r), v.Ev.Title, lowerFirst(lang(r), whenEvent(lang(r), mail.Event{Start: p.Start, End: p.End, WholeDay: p.WholeDay}, loc)), v.Note)
	return p, ""
}

// proposalForm shows the form, in the event's dialog. A date of a series is proposed alone.
func (s *Server) proposalForm(w http.ResponseWriter, r *http.Request) {
	e, ok, err := s.proposalTarget(r, r.URL.Query().Get("o"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if !ok {
		http.Error(w, lang(r).T("No other time can be proposed for this event."), http.StatusForbidden)
		return
	}
	occurrenceRequested(e, r)
	s.render(w, r, "form-proposition", s.proposalView(r, e, s.prefix+"/agenda/e/"+url.PathEscape(e.ID)+"/proposer"))
}

// proposeEvent sends the proposal, from the calendar.
func (s *Server) proposeEvent(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	occurrence := r.PostFormValue("o")
	e, ok, err := s.proposalTarget(r, occurrence)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if !ok {
		http.Error(w, lang(r).T("No other time can be proposed for this event."), http.StatusForbidden)
		return
	}
	e.Occurrence = occurrence
	v := s.proposalView(r, e, s.prefix+"/agenda/e/"+url.PathEscape(e.ID)+"/proposer")
	if !s.propose(w, r, &v, e.ID, occurrence) {
		return
	}
	s.render(w, r, "proposition-faite", v)
}

// propose reads the form and sends the proposal. When it does not go, it shows the form again and
// says false.
func (s *Server) propose(w http.ResponseWriter, r *http.Request, v *ProposalView, id, occurrence string) bool {
	loc := s.store.Timezone(r.Context())
	p, problem := readProposal(r, v, loc)
	if problem == "" {
		err := s.store.ProposeTime(r.Context(), id, occurrence, p)
		switch {
		case errors.Is(err, mail.ErrRefused):
			problem = lang(r).T("The server refuses this proposal.")
		case err != nil:
			s.failure(w, r, err)
			return false
		}
	}
	if problem != "" {
		v.Error = problem
		s.render(w, r, "form-proposition", *v)
		return false
	}
	v.When = lowerFirst(lang(r), whenEvent(lang(r), mail.Event{Start: p.Start, End: p.End, WholeDay: p.WholeDay}, loc))
	return true
}

// messageInvitation reads a mail's invitation, as the reading pane shows it, with its link and its
// sender.
func (s *Server) messageInvitation(r *http.Request) (*mail.Event, string, *mail.Message, error) {
	ctx := r.Context()
	msg := r.PathValue("msg")
	m, err := s.store.Message(ctx, msg)
	if err != nil {
		return nil, "", nil, err
	}
	if m.Invitation == nil {
		return nil, "", nil, mail.ErrNotFound
	}
	e := *m.Invitation
	in(s.store.Timezone(ctx), &e.Start, &e.End)
	return &e, s.prefix + "/d/" + url.PathEscape(r.PathValue("dossier")) + "/m/" + url.PathEscape(r.PathValue("id")) + "/msg/" + url.PathEscape(msg), m, nil
}

// invitationCard shows a mail's invitation card again, as the reading pane has it.
func (s *Server) invitationCard(w http.ResponseWriter, r *http.Request) {
	e, link, m, err := s.messageInvitation(r)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.render(w, r, "invitation", s.cardInvitation(lang(r), e, link, m.From, m.Email))
}

// proposalFormMessage shows the form in a mail's invitation card.
func (s *Server) proposalFormMessage(w http.ResponseWriter, r *http.Request) {
	e, link, _, err := s.messageInvitation(r)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if !s.cardInvitation(lang(r), e, link).Propose {
		http.Error(w, lang(r).T("No other time can be proposed for this invitation."), http.StatusForbidden)
		return
	}
	v := s.proposalView(r, e, link+"/invitation/proposer")
	v.FromMail, v.Back = true, link+"/invitation"
	s.render(w, r, "form-proposition", v)
}

// proposeFromMessage sends the proposal from a mail, then shows its invitation card again.
func (s *Server) proposeFromMessage(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	e, link, _, err := s.messageInvitation(r)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	card := s.cardInvitation(lang(r), e, link)
	if !card.Propose {
		http.Error(w, lang(r).T("No other time can be proposed for this invitation."), http.StatusForbidden)
		return
	}
	v := s.proposalView(r, e, link+"/invitation/proposer")
	v.FromMail, v.Back = true, link+"/invitation"
	if !s.propose(w, r, &v, r.PathValue("msg"), "") {
		return
	}
	card.Proposed = v.When
	announce(w, lang(r).T("New time proposed"))
	s.render(w, r, "invitation", card)
}

// acceptProposal opens the event's form with the time a proposal received offers, as Classic's
// « Accepté » (acceptProposedTime): nothing goes before the organizer saves, which tells all the
// participants; the proposal then goes to the trash.
func (s *Server) acceptProposal(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	msg := r.PathValue("msg")
	m, err := s.store.Message(ctx, msg)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if m.Invitation == nil || m.Invitation.Method != "COUNTER" {
		http.NotFound(w, r)
		return
	}
	id, occurrence, err := s.store.ProposalEvent(ctx, msg)
	if errors.Is(err, mail.ErrNotFound) {
		http.Error(w, lang(r).T("The event of this proposal is no longer in the calendar."), http.StatusNotFound)
		return
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	e, err := s.store.Event(ctx, id, occurrence)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if !e.Organizer {
		http.Error(w, lang(r).T("Only the organizer accepts another time."), http.StatusForbidden)
		return
	}
	calendars, err := s.calendarsWritten(r)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	p := m.Invitation
	e.Occurrence, e.Start, e.End, e.WholeDay = occurrence, p.Start, p.End, p.WholeDay
	form := s.eventForm(r, e, calendars, occurrence != "", s.store.Timezone(ctx))
	form.EventID, form.Proposal, form.ProposedBy = e.ID, msg, cmp.Or(m.From, m.Email)
	s.render(w, r, "form-evenement", form)
}

// trashProposal puts a proposal received in the trash, once accepted or declined, as Classic: only
// a mail whose invitation is a proposal. Failing, the proposal stays where it was, which is said in
// the log only: what was asked is done.
func (s *Server) trashProposal(ctx context.Context, msg string) {
	m, err := s.store.Message(ctx, msg)
	if err == nil && (m.Invitation == nil || m.Invitation.Method != "COUNTER") {
		return
	}
	if err == nil {
		err = s.store.TrashMessage(ctx, msg)
	}
	if err != nil {
		s.log.Warn("proposal not moved to the trash", "msg", msg, "err", err)
	}
}

// resendable says whether the organizer can send the invitation again, as Classic offers
// « Ré-inviter les participants »: an event the account organizes, with participants, not
// cancelled, in a calendar it writes, out of the trash.
func resendable(f mail.Folder, known bool, e mail.Event) bool {
	return e.Organizer && len(e.Participants) > 0 && !e.Cancelled && known && f.Writable() && !f.Trash
}

// resendInvitation sends the invitation again to all its participants, as it is: the series, or a
// date already modified, which has its own invitation.
func (s *Server) resendInvitation(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	occurrence := r.FormValue("o")
	e, err := s.store.Event(ctx, r.PathValue("id"), occurrence)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	e.CalendarID = cmp.Or(r.FormValue("a"), e.CalendarID)
	if f, known := s.calendarOf(r, e.CalendarID); !resendable(f, known, *e) || !s.resendOffered(ctx) {
		http.Error(w, lang(r).T("Only the organizer sends this invitation again."), http.StatusForbidden)
		return
	}
	l := lang(r)
	if c, ok := s.noAway.(mail.ResendCounter); ok {
		// The source says whom it told: « sent again » is said only when somebody was told.
		told, err := c.ResendInvitationCounted(ctx, e.ID, occurrence)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		announce(w, l.Nf(told, "Invitation sent again to %d participant", "Invitation sent again to %d participants"))
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := s.store.ResendInvitation(ctx, e.ID, occurrence); err != nil {
		s.failure(w, r, err)
		return
	}
	announce(w, l.T("Invitation sent again to the participants"))
	w.WriteHeader(http.StatusNoContent)
}

// resendOffered says whether the source sends an invitation again for this account (mail.ResendOffering): the page shows the button by it, and
// the request that the button makes asks it again, so that both say the same.
func (s *Server) resendOffered(ctx context.Context) bool {
	u, ok := s.noAway.(mail.ResendOffering)
	return !ok || u.ResendOffered(ctx)
}
