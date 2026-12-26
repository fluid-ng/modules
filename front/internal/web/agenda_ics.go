// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// calendarOwn says whether a calendar is the account's own and alive: those Classic exports and
// imports into (ZmImportExportController).
func calendarOwn(f mail.Folder) bool {
	return f.View == "appointment" && !f.Trash && !f.Share && !f.Link && !f.IsTag
}

// actionsCalendar adds Classic's export and import to an own calendar's actions.
func (s *Server) actionsCalendar(lg *i18n.Lang, f mail.Folder) []Result {
	if !calendarOwn(f) {
		return nil
	}
	l := []Result{
		{Title: []Segment{{Text: lg.T("Export (.ics)")}}, Icon: "down", Link: s.prefix + "/agenda/a/" + url.PathEscape(f.ID) + "/export.ics"},
		{Title: []Segment{{Text: lg.T("Import an .ics file…")}}, Icon: "up", Action: "agenda-importer", FolderID: f.ID, FolderName: cmp.Or(f.Short, f.Name)},
	}
	if f.Feed != "" { // a subscribed calendar (agenda_abonnement.go): Classic's « Synchroniser »
		l = append(l, Result{Title: []Segment{{Text: lg.T("Read again from its address")}}, Detail: f.Feed, Icon: "link",
			Post: s.prefix + "/agenda/a/" + url.PathEscape(f.ID) + "/actualiser", WithoutTarget: true})
	}
	return l
}

// ownCalendar finds an own calendar by its identifier.
func (s *Server) ownCalendar(ctx context.Context, id string) (mail.Folder, error) {
	l, err := s.store.Calendars(ctx)
	if err != nil {
		return mail.Folder{}, err
	}
	for _, f := range l {
		if f.ID == id && calendarOwn(f) {
			return f, nil
		}
	}
	return mail.Folder{}, mail.ErrNotFound
}

// exportCalendar downloads a calendar in iCalendar format, under its name.
func (s *Server) exportCalendar(w http.ResponseWriter, r *http.Request) {
	f, err := s.ownCalendar(r.Context(), r.PathValue("agenda"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	p, err := s.store.ExportCalendar(r.Context(), f.ID)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	defer p.Body.Close()
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": mail.NameFile(f.Name) + ".ics"}))
	_, _ = io.Copy(w, p.Body)
}

// importCalendar adds the events of a .ics file to an own calendar, then shows how many were
// taken. The server reads the file; the front only checks that it is one.
func (s *Server) importCalendar(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		s.refuse(w, r, lang(r).T("Choose an .ics file."))
		return
	}
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	f, err := s.ownCalendar(r.Context(), r.PathValue("agenda"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	file, _, err := r.FormFile("fichier")
	if err != nil {
		s.refuse(w, r, lang(r).T("Choose an .ics file."))
		return
	}
	defer file.Close()
	ics, err := io.ReadAll(io.LimitReader(file, maxImport+1))
	if err != nil || len(ics) > maxImport {
		s.refuse(w, r, lang(r).T("This file is too big."))
		return
	}
	if !bytes.Contains(bytes.ToUpper(ics), []byte("BEGIN:VCALENDAR")) {
		s.refuse(w, r, lang(r).T("This file is not a calendar in the iCalendar (.ics) format."))
		return
	}
	res, err := s.store.ImportCalendar(r.Context(), f.ID, ics)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("%s/agenda?importes=%d&sur=%d&existants=%d&refuses=%d", s.prefix, res.Taken, res.Total, res.Existing, res.Refused), http.StatusSeeOther)
}

// importDone says what an import did: the server may leave events aside, unreadable ones for
// instance; a source that counts the events it already had says them, and those it refused.
func importDone(l *i18n.Lang, r mail.CalendarImport) string {
	switch {
	case r.Total <= 0:
		return l.T("This file holds no event.")
	case r.Taken >= r.Total:
		return l.Nf(r.Taken, "%d event imported.", "%d events imported.")
	case r.Existing <= 0:
		return l.Tf("%s of %d: the server left the others aside.", l.Nf(r.Taken, "%d event imported", "%d events imported"), r.Total)
	}
	parts := []string{l.Nf(r.Existing, "%d already in the account", "%d already in the account")}
	if r.Refused > 0 {
		parts = append(parts, l.Nf(r.Refused, "%d event not imported", "%d events not imported"))
	}
	return l.Tf("%s of %d: %s.", l.Nf(r.Taken, "%d event imported", "%d events imported"), r.Total, strings.Join(parts, ", "))
}
