// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Printing, as Classic's print page does: each message with its headers (from, to, cc, date,
// subject), then its body. The headers are written here; an HTML body stays in its sandboxed frame
// (the /corps route, its CSP, its images), sized to its content by imprimer.js before printing,
// with its quoted text unfolded: mail HTML never lands in a page of the front without its sandbox.

// PrintView is the print page.
type PrintView struct {
	Subject  string
	Account  string
	Messages []MessageView
	Auto     bool // print as soon as the page is ready
}

// printPage prints a conversation, or one of its messages.
func (s *Server) printPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	folderID, id, only := r.PathValue("dossier"), r.PathValue("id"), r.PathValue("msg")
	f, err := s.store.Thread(ctx, id, folderID)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	base := s.prefix + "/d/" + url.PathEscape(folderID) + "/m/" + url.PathEscape(id)
	v := PrintView{Subject: f.Subject, Account: s.account(r), Auto: r.URL.Query().Get("auto") != "0"}
	for _, m := range f.Messages {
		if only != "" && m.ID != only {
			continue
		}
		if !m.Charge {
			full, err := s.store.Message(mail.WithBody(ctx), m.ID)
			if err != nil {
				s.failure(w, r, err)
				return
			}
			m = *full
		}
		v.Messages = append(v.Messages, viewMessage(base, "", m))
	}
	if len(v.Messages) == 0 {
		s.failure(w, r, mail.ErrNotFound)
		return
	}
	if only != "" && v.Messages[0].Subject != "" {
		v.Subject = v.Messages[0].Subject
	}
	s.render(w, r, "impression", v)
}
