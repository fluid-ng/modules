// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	netmail "net/mail"
	"net/url"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// ForwardView is the form that forwards an invitation, then what it did.
type ForwardView struct {
	Ev                 mail.Event
	When, Action       string
	Occurrence         string // the date the record was opened on, within a series
	Typed, Note, Error string
	DateOnly           bool
	Recipients         string // done: who it went to
}

// forwardOffered says whether an event can be forwarded, as Classic's isForwardable: where
// events invite (zimbraFeatureGroupCalendarEnabled), from a calendar the account can write, not
// a cancelled one.
func (s *Server) forwardOffered(ctx context.Context, f mail.Folder, known bool, e mail.Event) bool {
	if !known || !f.Writable() || f.Trash || e.Cancelled {
		return false
	}
	info, err := s.store.Info(ctx)
	return err == nil && info.GroupCalendar
}

// forwardTarget loads the event and its calendar, and says whether it can be forwarded.
func (s *Server) forwardTarget(r *http.Request, occurrence string) (*mail.Event, bool, error) {
	e, err := s.store.Event(r.Context(), r.PathValue("id"), occurrence)
	if err != nil {
		return nil, false, err
	}
	// A private one leaves only as its original would: judged on the folder its record says.
	shown := s.eventShown(r, e)
	// The calendar the record was opened from, as the record reads it (a shared one included).
	e.CalendarID = cmp.Or(r.FormValue("a"), e.CalendarID)
	f, known := s.calendarOf(r, e.CalendarID)
	return e, shown && s.forwardOffered(r.Context(), f, known, *e), nil
}

func (s *Server) forwardView(r *http.Request, e *mail.Event) ForwardView {
	return ForwardView{Ev: *e, When: lowerFirst(lang(r), whenEvent(lang(r), *e, s.store.Timezone(r.Context()))), Occurrence: e.Occurrence,
		Action: s.prefix + "/agenda/e/" + url.PathEscape(e.ID) + "/transferer"}
}

// forwardForm shows the form, in the record's dialog.
func (s *Server) forwardForm(w http.ResponseWriter, r *http.Request) {
	e, offered, err := s.forwardTarget(r, r.URL.Query().Get("o"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if !offered {
		http.Error(w, lang(r).T("This invitation cannot be forwarded."), http.StatusForbidden)
		return
	}
	occurrenceRequested(e, r)
	s.render(w, r, "form-transfert", s.forwardView(r, e))
}

// forwardEvent sends it: the series, or the date alone when asked.
func (s *Server) forwardEvent(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	occurrence := ""
	dateOnly := r.PostFormValue("portee") == "date" && r.PostFormValue("o") != ""
	if dateOnly {
		occurrence = r.PostFormValue("o")
	}
	e, offered, err := s.forwardTarget(r, occurrence)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if !offered {
		http.Error(w, lang(r).T("This invitation cannot be forwarded."), http.StatusForbidden)
		return
	}
	v := s.forwardView(r, e)
	v.Occurrence, v.Typed, v.Note, v.DateOnly = r.PostFormValue("o"), r.PostFormValue("destinataires"), strings.TrimSpace(r.PostFormValue("note")), dateOnly
	to, problem := readRecipients(lang(r), v.Typed, s.account(r))
	if problem != "" {
		v.Error = problem
		s.render(w, r, "form-transfert", v)
		return
	}
	if err := s.store.ForwardEvent(r.Context(), e.ID, occurrence, to, v.Note); err != nil {
		if errors.Is(err, mail.ErrRefused) {
			v.Error = lang(r).T("The server refuses to forward this invitation.")
			s.render(w, r, "form-transfert", v)
			return
		}
		s.failure(w, r, err)
		return
	}
	var names []string
	for _, a := range to {
		names = append(names, a.Label())
	}
	v.Recipients = strings.Join(names, ", ")
	s.render(w, r, "transfert-fait", v)
}

// readRecipients reads the addresses to forward to, one per line or separated by commas, as the
// participants field: the account and repeats left out.
func readRecipients(l *i18n.Lang, typed, me string) ([]mail.Address, string) {
	var out []mail.Address
	seen := map[string]bool{strings.ToLower(me): true}
	for _, a := range mail.AddressesParticipants(typed) {
		if a = strings.TrimSpace(a); a == "" {
			continue
		}
		p, err := netmail.ParseAddress(a)
		if err != nil {
			return nil, l.Tf("This address is not valid: %s", a)
		}
		if k := strings.ToLower(p.Address); !seen[k] {
			seen[k] = true
			out = append(out, mail.Address{Name: p.Name, Email: p.Address})
		}
	}
	if len(out) == 0 {
		return nil, l.T("Give at least one address, other than yours.")
	}
	return out, ""
}
