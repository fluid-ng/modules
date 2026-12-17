// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// FormFile is a file of an event's or a task's form, ticked: unticked, it leaves. Field says
// where it comes from: « garder », the record's own (part|name); « pj-mail », a part of the mail
// the record is made from (msg|part|name); « pj », an upload (aid|name).
type FormFile struct {
	Field, Value, Name, Size string
}

// FilesBlock is the files block of a form, an event's or a task's: ID prefixes its elements'.
type FilesBlock struct {
	ID    string
	Files []FormFile
}

// filesOfRecord lists a record's files, an event's or a task's, in its form.
func filesOfRecord(l []mail.Attachment) []FormFile {
	var out []FormFile
	for _, a := range l {
		out = append(out, FormFile{"garder", a.Part + "|" + a.Name, a.Name, a.Size})
	}
	return out
}

// filesOfMail lists a mail's files in the form of an event or a task made from it: they go along,
// as in Classic, unless unticked.
func filesOfMail(m *mail.Message) []FormFile {
	var out []FormFile
	for _, a := range m.Attachments {
		out = append(out, FormFile{"pj-mail", m.ID + "|" + a.Part + "|" + a.Name, a.Name, a.Size})
	}
	return out
}

// filesOfForm reads what a form, an event's or a task's, keeps and adds: the uploads (files), the
// parts carried (reuse), whether it chose them (chose), and the files to show it again with. The
// form always says it chose (pj-choix): a record written otherwise, an event dragged in the grid or
// a task checked in the list, keeps its files.
func filesOfForm(r *http.Request) (files []string, reuse []mail.Reuse, chose bool, shown []FormFile) {
	chose = r.PostFormValue("pj-choix") == "1"
	for _, v := range r.PostForm["garder"] {
		if part, name, ok := strings.Cut(v, "|"); ok && chose {
			reuse = append(reuse, mail.Reuse{Part: part})
			shown = append(shown, FormFile{Field: "garder", Value: v, Name: name})
		}
	}
	for _, v := range r.PostForm["pj-mail"] {
		msg, rest, _ := strings.Cut(v, "|")
		if part, name, ok := strings.Cut(rest, "|"); ok && msg != "" && chose {
			reuse = append(reuse, mail.Reuse{Msg: msg, Part: part})
			shown = append(shown, FormFile{Field: "pj-mail", Value: v, Name: name})
		}
	}
	for _, v := range r.PostForm["pj"] {
		if aid, name, ok := strings.Cut(v, "|"); ok && aid != "" {
			files = append(files, aid)
			shown = append(shown, FormFile{Field: "pj", Value: v, Name: name})
		}
	}
	return files, reuse, chose, shown
}

// eventAttachment serves one of an event's files, as a message's; a private one's as its original.
func (s *Server) eventAttachment(w http.ResponseWriter, r *http.Request) {
	id, occurrence := r.PathValue("id"), r.URL.Query().Get("o")
	e, err := s.store.Event(r.Context(), id, occurrence)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if !s.eventShown(r, e) {
		s.refuseWith(w, r, http.StatusForbidden, lang(r).T("This event is private: its files stay with its owner."))
		return
	}
	p, err := s.store.EventAttachment(r.Context(), id, occurrence, r.PathValue("part"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.serveAttachment(w, r, p)
}
