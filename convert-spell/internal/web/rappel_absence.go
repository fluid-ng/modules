// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"html"
	"net/http"
)

// absenceReminder answers the banner of the reminder at login, as Classic's « Alerte d'absence »
// does: the reply stopped, inside and outside the domain; the reminder turned off; or the banner
// closed. Without htmx, back to the inbox.
func (s *Server) absenceReminder(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	var err error
	done := ""
	switch r.PostFormValue("op") {
	case "couper":
		err, done = s.store.StopAbsence(r.Context()), lang(r).T("Automatic reply turned off.")
	case "plus":
		err, done = s.store.WriteAbsenceReminder(r.Context(), false), lang(r).T("This reminder will not come again. Settings › Automatic reply brings it back.")
	case "fermer":
	default:
		http.Error(w, lang(r).T("Unknown choice."), http.StatusBadRequest)
		return
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if r.Header.Get("HX-Request") != "true" {
		http.Redirect(w, r, s.prefix+"/d/2", http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if done != "" {
		_, _ = w.Write([]byte(`<p class="confirme bandeau-haut" role="status">` + html.EscapeString(done) + `</p>`))
	}
}
