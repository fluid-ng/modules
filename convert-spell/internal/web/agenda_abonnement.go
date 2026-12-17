// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Subscribing to an outside calendar, as Classic's « Ajouter un agenda externe » does for an
// iCalendar address (ZmExternalCalendarDialog, then ZmNewCalendarDialog): a calendar whose events
// the server reads from the address, at once and then again by itself; « Synchroniser » has it read
// again now (ZmCalendarTreeController, ZmOperation.SYNC). The address is checked as Classic checks
// it (ZmOrganizer.checkUrl), and only for the web's schemes: the server is the one that fetches.

// SubscriptionView is the form.
type SubscriptionView struct {
	View
	Name, Address string
	ExcludeBusy   bool
	Error         string
}

var messagesCalendar = map[string]string{"abonnement": i18n.Mark("Calendar added: the server will read it again by itself."), "actualise": i18n.Mark("Calendar read again from its address.")}

// addressFeed reads an iCalendar address: http, https, or webcal, which calendars give and the
// server reads as http.
func addressFeed(v string) (string, bool) {
	v = strings.TrimSpace(v)
	u, err := url.Parse(v)
	if err != nil || u.Host == "" {
		return v, false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "webcal":
		return v, true
	}
	return v, false
}

func (s *Server) subscriptionPage(w http.ResponseWriter, r *http.Request, v SubscriptionView, code int) {
	v.View = s.view(w, r)
	v.Module, v.Folder = "agenda", mail.Folder{ID: "agenda", Name: lang(r).T("Subscribe to a calendar")}
	if code != http.StatusOK {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(code)
	}
	s.render(w, r, "abonnement-agenda", v)
}

// subscriptionForm shows the form.
func (s *Server) subscriptionForm(w http.ResponseWriter, r *http.Request) {
	s.subscriptionPage(w, r, SubscriptionView{}, http.StatusOK)
}

// subscribeCalendar creates the subscribed calendar; a refusal comes back in the form, as typed.
func (s *Server) subscribeCalendar(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	v := SubscriptionView{Name: r.PostFormValue("nom"), Address: strings.TrimSpace(r.PostFormValue("adresse")), ExcludeBusy: r.PostFormValue("dispo") != ""}
	name, pattern := nameFolder(lang(r), v.Name)
	address, ok := addressFeed(v.Address)
	calendars, err := s.store.Calendars(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	switch {
	case pattern != "":
		v.Error = pattern
	case !ok:
		v.Error = lang(r).T("Give the full address of the calendar: it starts with https:// or webcal://.")
	case nameDisplayedTaken(calendars, name, ""):
		v.Error = lang(r).T(alreadyTaken)
	}
	if v.Error == "" {
		switch err := s.store.SubscribeCalendar(r.Context(), name, colorFree(calendars), address, v.ExcludeBusy); {
		case errors.Is(err, mail.ErrUnreadable):
			s.log.Info("calendar subscription", "err", err)
			v.Error = lang(r).T("The server could not read this calendar: check the address, and that it opens without a password.")
		case errors.Is(err, mail.ErrExistsAlready):
			v.Error = lang(r).T(alreadyTaken)
		case errors.Is(err, mail.ErrNameRefused):
			v.Error = lang(r).T("The server does not accept this name.")
		case err != nil:
			s.failure(w, r, err)
			return
		}
	}
	if v.Error != "" {
		s.subscriptionPage(w, r, v, http.StatusUnprocessableEntity)
		return
	}
	http.Redirect(w, r, s.prefix+"/agenda?ok=abonnement", http.StatusSeeOther)
}

// syncCalendar has the server read a subscribed calendar again.
func (s *Server) syncCalendar(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	f, err := s.ownCalendar(r.Context(), r.PathValue("agenda"))
	if err == nil && f.Feed == "" {
		err = mail.ErrNotFound
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	switch err := s.store.SyncCalendar(r.Context(), f.ID); {
	case errors.Is(err, mail.ErrUnreadable):
		s.log.Info("subscribed calendar read again", "err", err)
		s.refuse(w, r, lang(r).T("The server could not read this calendar again: its address no longer answers."))
		return
	case err != nil:
		s.failure(w, r, err)
		return
	}
	s.goTo(w, r, s.prefix+"/agenda?ok=actualise")
}
