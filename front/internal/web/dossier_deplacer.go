// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// targetRoot is the « vers » of a move to the top of the folders.
const targetRoot = "racine"

// movable says whether a mail folder can change place: a personal one, outside the trash, of this
// account. Classic offers the same (ZmFolderTreeController: MOVE on user folders).
func movable(f mail.Folder) bool {
	return f.Icon == "folder" && f.View == "" && !f.IsTag && !f.Share && !f.Link && !f.Trash && f.Path != ""
}

// parentPath is the path of the folder that holds this one; "" at the root.
func parentPath(path string) string {
	return path[:max(strings.LastIndexByte(path, '/'), 0)]
}

// takenAt says whether another folder of f's name already sits at path (Zimbra ignores case).
func takenAt(folders []mail.Folder, path string, f mail.Folder) bool {
	for _, d := range folders {
		if d.ID != f.ID && !d.IsTag && !d.Share && strings.EqualFold(d.Path, path+"/"+f.Short) {
			return true
		}
	}
	return false
}

// rootTakes says whether f can go to the root: it is not there already, and no folder there has its
// name.
func rootTakes(folders []mail.Folder, f mail.Folder) bool {
	return parentPath(f.Path) != "" && !takenAt(folders, "", f)
}

// placeFor says whether d is a place for f, names aside, with Classic's rules (ZmFolder.mayContain):
// neither f itself nor what it holds, nor where it already is, nor Brouillons and Indésirables. The
// trash is « Supprimer », and the front does not show what Archives holds: neither is offered. The
// server checks again.
func placeFor(d, f mail.Folder) bool {
	switch {
	case d.IsTag || d.Share || d.Link || d.Trash || d.View != "" || d.Path == "":
		return false
	case d.Icon != "inbox" && d.Icon != "sent" && d.Icon != "folder":
		return false
	}
	return d.ID != f.ID && !strings.HasPrefix(d.Path, f.Path+"/") && d.Path != parentPath(f.Path)
}

// canHold says whether d can receive f: a place for it, where no folder has its name.
func canHold(folders []mail.Folder, d, f mail.Folder) bool {
	return placeFor(d, f) && !takenAt(folders, d.Path, f)
}

// placeName names a place with its whole path, since a subfolder alone says little: « Projets /
// 2026 », « Boîte de réception / Clients ».
func placeName(l *i18n.Lang, d mail.Folder) string {
	if d.Icon != "folder" {
		return d.Name
	}
	parts := strings.Split(strings.TrimPrefix(d.Path, "/"), "/")
	if parts[0] == "Inbox" && len(parts) > 1 {
		parts[0] = l.T("Inbox")
	} else if parts[0] == "Sent" && len(parts) > 1 {
		parts[0] = l.T("Sent")
	}
	return strings.Join(parts, " / ")
}

// moveFolder files a personal mail folder under another, or at the root.
func (s *Server) moveFolder(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	folders, err := s.store.Folders(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	id, to := r.PathValue("id"), r.PostFormValue("vers")
	var f, d mail.Folder
	for _, e := range folders {
		if e.ID == id {
			f = e
		}
		if e.ID == to {
			d = e
		}
	}
	if !movable(f) {
		s.refuse(w, r, lang(r).T("This folder cannot be moved."))
		return
	}
	parent, place := d.ID, d.ID != "" && placeFor(d, f)
	if to == targetRoot {
		parent, place = "", parentPath(f.Path) != ""
	}
	if !place {
		s.refuse(w, r, lang(r).T("This folder cannot go there."))
		return
	}
	// A name taken there is the server's to say: it ignores case, as the palette does.
	switch err := s.store.MoveFolder(ctx, f.ID, parent); {
	case errors.Is(err, mail.ErrExistsAlready):
		s.refuse(w, r, lang(r).T("A folder already has this name there."))
	case errors.Is(err, mail.ErrRefused):
		s.refuse(w, r, lang(r).T("This folder cannot go there."))
	case err != nil:
		s.failure(w, r, err)
	default:
		s.goTo(w, r, s.back(r))
	}
}

// paletteFolderTargets offers the places a folder can go to, from its menu (« Déplacer ce
// dossier… »): the palette, filtered by typing, as for a message.
func (s *Server) paletteFolderTargets(w http.ResponseWriter, r *http.Request, q string) {
	folders, err := s.store.Folders(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	id := r.URL.Query().Get("dossier")
	l := lang(r)
	v := PaletteView{Query: q, TitleSection: l.T("Move to")}
	var f mail.Folder
	for _, e := range folders {
		if e.ID == id {
			f = e
		}
	}
	if !movable(f) {
		v.Empty = l.T("This folder cannot be moved.")
		s.render(w, r, "palette", v)
		return
	}
	v.TitleSection = l.Tf("Move “%s” to", f.Short)
	post := s.prefix + "/dossiers/" + url.PathEscape(f.ID) + "/deplacer"
	offer := func(title, icon, to string) {
		if q != "" && !strings.Contains(mail.Fold(title), mail.Fold(q)) {
			return
		}
		vals, _ := json.Marshal(map[string]string{"vers": to})
		v.Choice = append(v.Choice, Result{Title: highlight(title, q), Icon: icon, Post: post, Vals: string(vals), WithoutTarget: true})
	}
	if rootTakes(folders, f) {
		offer(l.T("Folders, at the root"), "folder", targetRoot)
	}
	for _, d := range folders {
		if canHold(folders, d, f) {
			offer(placeName(l, d), d.Icon, d.ID)
		}
	}
	if q == "" && len(v.Choice) == 0 {
		v.Empty = l.T("No other place can receive this folder.")
	}
	s.render(w, r, "palette", v)
}
