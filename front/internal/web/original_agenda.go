// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// folderOfItem finds, among folders, the one an item is in, from what the item's record says: one of
// the account's by its identifier; for an item of another mailbox (owner:item, as a share gives it),
// only a share mounted here, by its folder at the owner (zid:rid, which the record gives; bare, it is
// the owner's). Never one of the account's own folders by a coincidence of numbering.
func folderOfItem(folders []mail.Folder, item, folder string) (mail.Folder, bool) {
	match := func(f mail.Folder) bool { return f.ID == folder }
	if owner, _, other := strings.Cut(item, ":"); other {
		if !strings.Contains(folder, ":") {
			folder = owner + ":" + folder
		}
		match = func(f mail.Folder) bool { return f.Remote != "" && strings.EqualFold(f.Remote, folder) }
	}
	if i := slices.IndexFunc(folders, match); i >= 0 {
		return folders[i], true
	}
	return mail.Folder{}, false
}

// privateShown says whether an item's content may leave its record (its original, its files, a
// forward): as in Classic, a private one in a share only to whom the share gives the private items
// (right p). A private item whose folder is not recognised is shown only when it is the account's
// own: one of another mailbox is refused.
func privateShown(folders []mail.Folder, item, folder string, private bool) bool {
	if !private {
		return true
	}
	f, known := folderOfItem(folders, item, folder)
	if !known {
		return !strings.Contains(item, ":")
	}
	return !f.Share || strings.Contains(f.Rights, "p")
}

// eventShown is privateShown for an event as read: the invitation read, the folder its record says.
// The calendars unread, a private event is refused.
func (s *Server) eventShown(r *http.Request, e *mail.Event) bool {
	if !e.Private {
		return true
	}
	l, err := s.store.Calendars(r.Context())
	if err != nil {
		s.log.Warn("calendar: the calendars, for a private event", "err", err)
		return false
	}
	return privateShown(l, cmp.Or(e.Read, e.ID), e.CalendarID, true)
}

// namesInvitation says whether an identifier names an invitation, an event's or a task's
// (apptId-invId), as the server reads it: a dash in what follows the owner, whatever the owner's
// form. A message's identifier never has one there.
func namesInvitation(id string) bool {
	if _, item, other := strings.Cut(id, ":"); other {
		id = item
	}
	return strings.Contains(id, "-")
}

// maxInvitationsCarried bounds the invitations a form may carry parts of, each read to be judged:
// duplicating an event, or writing from it, names one.
const maxInvitationsCarried = 10

// reusePrivate says why a part, or a message, is not carried.
var reusePrivate = i18n.Mark("A part of a private item of a share stays with its owner.")

// reusesShown says whether what a form carries by its identifier (a part of a message or of an
// invitation, a message attached whole) may join what the account writes. One of an invitation
// leaves only as its original would: the invitation is read, and privateShown judges it. A message
// is no private item. Unread, it is refused.
func (s *Server) reusesShown(r *http.Request, ids []string) bool {
	var folders []mail.Folder
	read := false
	judged := map[string]bool{}
	for _, id := range ids {
		if !namesInvitation(id) || judged[id] {
			continue
		}
		// Each invitation costs a reading: a form names few, the same one as often as it likes.
		if judged[id] = true; len(judged) > maxInvitationsCarried {
			return false
		}
		e, err := s.store.Event(r.Context(), id, "")
		if err != nil {
			return false
		}
		if !e.Private {
			continue
		}
		if !read {
			calendars, err1 := s.store.Calendars(r.Context())
			lists, err2 := s.store.ListsTasks(r.Context())
			if err1 != nil || err2 != nil {
				return false
			}
			folders, read = append(calendars, lists...), true
		}
		if !privateShown(folders, cmp.Or(e.Read, id), e.CalendarID, true) {
			return false
		}
	}
	return true
}

// reusedIDs are the identifiers the parts carried name.
func reusedIDs(l []mail.Reuse) []string {
	out := make([]string, 0, len(l))
	for _, x := range l {
		out = append(out, x.Msg)
	}
	return out
}

// OriginalShown says whether the open task offers its original.
func (v TasksView) OriginalShown() bool {
	return v.Card != nil && privateShown(v.Lists, v.Card.ID, v.Card.ListID, v.Card.Private)
}

// serveOriginal sends an original as text, never interpreted by the browser: it comes from outside
// and is displayed on the interface's origin.
func (s *Server) serveOriginal(w http.ResponseWriter, p *mail.AttachmentBlob) {
	defer p.Body.Close()
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": mail.NameFile(p.Name)}))
	if _, err := io.Copy(w, p.Body); err != nil {
		s.log.Info("original interrupted", "err", err)
	}
}

// eventOriginal shows an event's invitation as the server keeps it, the date's own when it has
// one, as Classic's « Afficher l'original » in the calendar.
func (s *Server) eventOriginal(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, occurrence := r.PathValue("id"), r.URL.Query().Get("o")
	e, err := s.store.Event(ctx, id, occurrence)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if !s.eventShown(r, e) {
		s.refuseWith(w, r, http.StatusForbidden, lang(r).T("This event is private: its original stays with its owner."))
		return
	}
	p, err := s.store.EventOriginal(ctx, id, occurrence)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.serveOriginal(w, p)
}

// taskOriginal shows a task as the server keeps it, as Classic's « Afficher l'original » in the
// tasks.
func (s *Server) taskOriginal(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, err := s.store.Task(ctx, r.PathValue("id"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if !s.taskShown(r, t) {
		s.refuseWith(w, r, http.StatusForbidden, lang(r).T("This task is private: its original stays with its owner."))
		return
	}
	p, err := s.store.TaskOriginal(ctx, t.ID)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.serveOriginal(w, p)
}

// taskShown is privateShown for a task as read. The lists unread, a private task is refused.
func (s *Server) taskShown(r *http.Request, t *mail.Task) bool {
	if !t.Private {
		return true
	}
	lists, err := s.store.ListsTasks(r.Context())
	if err != nil {
		s.log.Warn("tasks: the lists, for a private task", "err", err)
		return false
	}
	return privateShown(lists, t.ID, t.ListID, true)
}

// PrintEventView is one event, printed.
type PrintEventView struct {
	CardView
	Account string
	Auto    bool
}

// printEvent prints one event, the date asked for when it is one of a series, as Classic's
// « Imprimer » on an appointment.
func (s *Server) printEvent(w http.ResponseWriter, r *http.Request) {
	e, err := s.store.Event(r.Context(), r.PathValue("id"), r.URL.Query().Get("o"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.render(w, r, "impression-evenement", PrintEventView{CardView: s.viewCard(r, e), Account: s.account(r), Auto: r.URL.Query().Get("auto") != "0"})
}
