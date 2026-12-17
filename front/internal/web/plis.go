// SPDX-License-Identifier: AGPL-3.0-or-later
package web

import (
	"net/http"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The folders of Courrier's column fold one by one, besides the sections that fold whole: a chevron
// before each folder that has subfolders hides them, those under them too, as Classic's tree does.
// All are open by default. The account keeps the folded ones (mail.FrontPrefs.Folded), so that the
// column comes back so on every device; the page is drawn folded by the server, nothing moves once
// it is there. The folder open in the list is never hidden: the folders above it show open on its
// page, as Classic opens the way to the folder it shows, and stay folded for the others.

// Fold is how a folder's line folds in the column.
type Fold struct {
	Parent    bool   // it has subfolders: a chevron before it
	Folded    bool   // they are hidden
	Hidden    bool   // a folder above it is folded
	Ancestors string // the folders above it, by identifier, for front.js
}

// folds gives each folder of the column its fold: its parent is the closest folder before it, one
// level up (the store flattens the tree, the subfolders right after their folder: mail.Folder.Depth).
// Labels have none.
func folds(folders []mail.Folder, current string, folded []string) map[string]Fold {
	out := map[string]Fold{}
	parent := map[string]string{}
	var stack []mail.Folder
	for _, f := range folders {
		if f.IsTag {
			continue
		}
		for len(stack) > 0 && stack[len(stack)-1].Depth >= f.Depth {
			stack = stack[:len(stack)-1]
		}
		if n := len(stack); n > 0 && stack[n-1].Depth == f.Depth-1 {
			parent[f.ID] = stack[n-1].ID
			p := out[stack[n-1].ID]
			p.Parent = true
			out[stack[n-1].ID] = p
		}
		stack = append(stack, f)
		out[f.ID] = out[f.ID]
	}
	// The way to the folder open: shown open on its page.
	open := map[string]bool{}
	for id := parent[current]; id != ""; id = parent[id] {
		open[id] = true
	}
	for id, v := range out {
		v.Folded = v.Parent && slices.Contains(folded, id) && !open[id]
		out[id] = v
	}
	for id, v := range out {
		var above []string
		for a := parent[id]; a != ""; a = parent[a] {
			above = append(above, a)
			v.Hidden = v.Hidden || out[a].Folded
		}
		v.Ancestors = strings.Join(above, " ")
		out[id] = v
	}
	return out
}

// navFold is a folder's line of Courrier's column, with its fold.
func navFold(f mail.Folder, current string, all map[string]Fold) NavView {
	v := viewNav(f, current)
	v.Fold = all[f.ID]
	return v
}

// navRootFold is a line at the top of the column, with its fold: the folder chosen to archive into
// has its subfolders among the others.
func navRootFold(f mail.Folder, current string, trashed []mail.Folder, all map[string]Fold) NavView {
	v := navRoot(f, current, trashed)
	v.Fold = all[f.ID]
	return v
}

// foldFolder folds or opens a folder of the column (replie=1 or 0), for the account: read from it,
// the folders gone taken out, written whole; the session's copy follows. 204: front.js has already
// changed the column.
func (s *Server) foldFolder(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	id, fold := r.PathValue("id"), r.PostFormValue("replie")
	if !mail.FolderIDKnown(id) || (fold != "0" && fold != "1") {
		http.Error(w, lang(r).T("unknown folder or state"), http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	p, err := s.store.FrontPrefs(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	folders, err := s.store.Folders(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	known := map[string]bool{} // a label's identifier, « t-… », is no folder's (mail.FolderIDKnown)
	for _, f := range folders {
		known[f.ID] = true
	}
	if !known[id] {
		s.failure(w, r, mail.ErrNotFound)
		return
	}
	kept := slices.DeleteFunc(slices.Clone(p.Folded), func(f string) bool { return !known[f] || f == id })
	if fold == "1" {
		kept = append(kept, id)
	}
	if len(kept) > mail.MaxFolded {
		s.refuseWith(w, r, http.StatusUnprocessableEntity, lang(r).T("Too many folders folded: unfold some first."))
		return
	}
	if err := s.store.WriteFolded(ctx, kept); err != nil {
		s.failure(w, r, err)
		return
	}
	p.Folded = kept
	s.keepFront(w, r, p)
	w.WriteHeader(http.StatusNoContent)
}
