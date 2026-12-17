// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"errors"
	"net/http"
	"slices"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// maxRemoved bounds the parts one request names: a message lists them, and lists few.
const maxRemoved = 100

// removeAttachments takes attachments out of a received message, for good, as Classic's
// « Supprimer » on an attachment and « Retirer toutes les pièces jointes » do. The button asks a
// second time (data-confirme). Only parts the message lists as its attachments go; a draft's are
// taken out in the composer. The message, written anew by the server, opens again.
func (s *Server) removeAttachments(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	id, folderID, msg := r.PathValue("id"), r.PathValue("dossier"), r.PathValue("msg")
	m, err := s.store.Message(ctx, msg)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if m.Draft {
		s.refuse(w, r, lang(r).T("The attachments of a draft are removed in the composer."))
		return
	}
	wanted := r.PostForm["pj"]
	if len(wanted) == 0 || len(wanted) > maxRemoved {
		http.Error(w, lang(r).T("No attachments."), http.StatusBadRequest)
		return
	}
	var parts []string
	for _, p := range wanted {
		if !slices.ContainsFunc(m.Attachments, func(a mail.Attachment) bool { return a.Part == p }) {
			http.Error(w, lang(r).T("Unknown attachment."), http.StatusBadRequest)
			return
		}
		if !slices.Contains(parts, p) {
			parts = append(parts, p)
		}
	}
	newMsg, newConv, err := s.store.RemoveAttachments(ctx, msg, parts)
	switch {
	case errors.Is(err, mail.ErrRefused):
		s.refuse(w, r, lang(r).T("This folder does not let you change this message."))
		return
	case err != nil:
		s.failure(w, r, err)
		return
	}
	v := View{Folder: mail.Folder{ID: folderID}, CSRF: tokenCSRF(w, r), ByMessage: mail.ByMessage(ctx)}
	if err := s.loadList(ctx, &v); err != nil {
		s.failure(w, r, err)
		return
	}
	open := cmp.Or(newConv, id)
	if v.ByMessage {
		open = cmp.Or(newMsg, id)
	}
	if len(parts) > 1 {
		announce(w, lang(r).T("Attachments removed."))
	} else {
		announce(w, lang(r).T("Attachment removed."))
	}
	s.showInReading(w, r, &v, folderID, open, true)
}
