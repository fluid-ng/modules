// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The order of a folder's list: a menu at the head of the list, whose choice is kept for the
// folder in Classic's preference (zimbraPrefSortOrder), where Classic keeps it too. A search,
// a label, the followed and a shared folder stay in the usual order: Classic keeps none for
// them either.

// order reads the order of the list about to load, for the menu and for the search.
func (s *Server) order(ctx context.Context, v *View) context.Context {
	if v.Query != "" || !mail.KeepsOrder(v.Folder.ID) {
		return ctx
	}
	o, err := s.store.FolderOrder(ctx, v.Folder.ID)
	if err != nil {
		s.log.Warn("list order", "err", err)
	}
	// An order this list cannot take (by sender, kept by Classic for a list by message, shown now
	// by conversation) gives way to the usual one, as in Classic.
	byMessage, outbound := mail.ByMessage(ctx), mail.Outbound(v.Folder.ID)
	if !o.Allowed(byMessage, outbound) {
		o = mail.OrderUsual
	}
	v.Order, v.Orders = o, mail.Orders(byMessage, outbound, o)
	return mail.WithOrder(ctx, o)
}

// sortFolder keeps the order chosen in the menu, then shows the folder again in that order.
func (s *Server) sortFolder(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx, id := r.Context(), r.PathValue("dossier")
	o := mail.Order(r.PostFormValue("tri"))
	if !mail.KeepsOrder(id) || !o.Allowed(mail.ByMessage(ctx), mail.Outbound(id)) {
		http.Error(w, lang(r).T("Unknown order."), http.StatusBadRequest)
		return
	}
	if err := s.store.WriteFolderOrder(ctx, id, o); err != nil {
		s.failure(w, r, err)
		return
	}
	http.Redirect(w, r, s.sortedBack(id, r.PostFormValue("retour")), http.StatusSeeOther)
}

// sortedBack is where the list comes back: the page it was on, opened conversation and filter
// included, when it is that folder's; the folder otherwise. The rank in the list is not kept: the
// new order starts from the top.
func (s *Server) sortedBack(id, back string) string {
	folder := s.prefix + "/d/" + url.PathEscape(id)
	u, err := url.Parse(back)
	if err != nil {
		return folder
	}
	path := u.EscapedPath() // the path and the filter only: never a host
	if path != folder && !strings.HasPrefix(path, folder+"/m/") || strings.Contains(u.Path, "..") {
		return folder
	}
	if f := mail.ReadFilter(u.Query().Get("f")); f != mail.WithoutFilter {
		path += "?f=" + string(f)
	}
	return path
}
