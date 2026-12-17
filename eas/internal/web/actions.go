package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// action applies an operation (read, followed, archive, trash...) to a conversation, then returns
// the reading pane and, out of band, the updated list and sidebar: a single
// request, and the whole screen stays right.
func (s *Server) action(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	id, folderID := r.PathValue("id"), r.PathValue("dossier")
	a, target := mail.Action(r.FormValue("op")), r.FormValue("cible")
	if !a.Valid() {
		http.Error(w, "action inconnue", http.StatusBadRequest)
		return
	}
	if a == mail.Move && target == "archive" {
		a = mail.Archive // the archive folder may not exist yet
	}
	if (a == mail.Move || a == mail.ApplyTag || a == mail.RemoveTag) && target == "" {
		http.Error(w, "cible manquante", http.StatusBadRequest)
		return
	}
	// In the trash, a delete would move nothing, and the screen would still say it was deleted.
	if a == mail.Trash && folderID == mail.FolderTrashed {
		s.refuse(w, r, "Déjà dans la corbeille.")
		return
	}
	// A final delete has one way in: the trash. A forged or stale request must not reach it elsewhere.
	if a == mail.Destroy && folderID != mail.FolderTrashed {
		s.refuse(w, r, "Seul ce qui est dans la corbeille peut être supprimé définitivement.")
		return
	}
	// Archive files into the account's archives: from a share, the message would leave its owner's
	// mailbox for ours, with nothing announcing it.
	if a == mail.Archive {
		if f, err := s.findFolder(ctx, folderID); err == nil && f.Share {
			s.refuse(w, r, "L’archivage n’est pas proposé dans un dossier partagé.")
			return
		}
	}
	// Typing an unknown name in Étiqueter creates the label, then applies it.
	if a == mail.ApplyTag && r.FormValue("creer") != "" {
		name, pattern := nameTag(target)
		if pattern != "" {
			s.refuse(w, r, pattern)
			return
		}
		if err := s.store.CreateTag(ctx, name); err != nil && !errors.Is(err, mail.ErrExistsAlready) {
			s.errorName(w, r, err, "")
			return
		}
		target = name
	}
	ids := strings.Split(id, ",")
	// A selection, or a gesture from the list, leaves the reading pane as it is.
	group := len(ids) > 1 || r.FormValue("liste") == "1"
	v := View{Folder: mail.Folder{ID: folderID}, Selection: id, Filter: mail.ReadFilter(r.URL.Query().Get("f")),
		Query: strings.TrimSpace(r.FormValue("r")), CSRF: tokenCSRF(w, r)}
	openLeft := false // the reading pane closes on what was open: there is nothing to replace it
	if a == mail.Restore && r.FormValue("rouvrir") == "1" {
		// Undo: we get back the conversation we were reading, not the one that had taken its place.
		v.Selection = id
	} else if group {
		v.Selection = r.FormValue("ouverte")
		if a.Leaves() && slices.Contains(ids, v.Selection) {
			v.Selection, openLeft = "", true
		}
	} else if a.Leaves() {
		// The next one is chosen before acting: afterwards, the conversation is no longer in the
		// list.
		if err := s.loadList(ctx, &v); err != nil {
			s.failure(w, r, err)
			return
		}
		v.Selection = next(v.List, id)
	}
	if err := s.store.Act(ctx, id, a, target); err != nil {
		s.failure(w, r, err)
		return
	}
	// Nothing changes in the open message: it is not sent again, otherwise its body reloads
	// before one's eyes. Only the button, the label, the list and the counters follow.
	discreet := (!a.Leaves() || (group && v.Selection != "")) && r.FormValue("rouvrir") != "1"
	if r.FormValue("rouvrir") == "1" {
		if _, err := s.open(ctx, &v); err != nil {
			s.failure(w, r, err)
			return
		}
		w.Header().Set("HX-Push-Url", s.prefix+"/d/"+v.Folder.ID+"/m/"+v.Selection+v.continued())
	} else if a.Leaves() && !group && v.Selection != "" {
		// In a search, the next one may be filed elsewhere.
		if i := slices.IndexFunc(v.List, func(c mail.Conversation) bool { return c.ID == v.Selection }); i >= 0 && v.Query != "" {
			v.Folder.ID = v.List[i].FolderID
		}
		// The conversation leaves the folder: the next one really opens (and so becomes read).
		if _, err := s.open(ctx, &v); err != nil {
			s.failure(w, r, err)
			return
		}
		w.Header().Set("HX-Push-Url", s.prefix+"/d/"+v.Folder.ID+"/m/"+v.Selection+v.continued())
	} else if a.Leaves() && (!group || openLeft) {
		// Nothing comes next: the address must not go on naming what has left.
		list := s.prefix + "/d/" + folderID + v.continued()
		if v.Query != "" {
			list = s.prefix + "/recherche?q=" + url.QueryEscape(v.Query)
		}
		w.Header().Set("HX-Push-Url", list)
	}
	// Undoable only from a real folder: Suivis or a label do not say where to
	// put the conversation back. The header carries only a code: the text is written browser-side.
	if a == mail.Destroy {
		// Nothing to undo: the browser only says how many went.
		b, _ := json.Marshal(map[string]any{"detruit": map[string]int{"n": len(ids)}})
		w.Header().Set("HX-Trigger", string(b))
	} else if _, err := strconv.Atoi(folderID); err == nil && a.Leaves() {
		b, _ := json.Marshal(map[string]any{"annuler": map[string]string{"ids": id, "dossier": folderID, "op": string(a)}})
		w.Header().Set("HX-Trigger", string(b))
	}
	if err := s.autocomplete(ctx, &v); err != nil {
		s.failure(w, r, err)
		return
	}
	if !discreet {
		s.render(w, "apres-action", v)
		return
	}
	// The conversation whose state changes on screen: the one just handled, or, for a
	// selection, the open one if it is part of it.
	opened := id
	if group {
		opened = r.FormValue("ouverte")
	}
	if slices.Contains(ids, opened) {
		base := s.prefix + "/d/" + folderID + "/m/" + opened + "/action"
		if v.Filter != "" {
			base += "?f=" + string(v.Filter)
		}
		switch a {
		case mail.Flag, mail.Unflag:
			v.UpdateFlagged = &FlaggedView{Action: base, Flagged: a == mail.Flag, Outside: true}
		case mail.Read, mail.Unread:
			v.UpdateRead = &ReadView{Action: base, Unread: a == mail.Unread, Outside: true}
		case mail.ApplyTag, mail.RemoveTag:
			f, err := s.store.Thread(ctx, opened, folderID)
			if err != nil {
				s.failure(w, r, err)
				return
			}
			v.UpdateTag = &TagView{Action: base, Tags: f.Tags, Outside: true}
		}
	}
	w.Header().Set("HX-Reswap", "none")
	s.render(w, "liste-a-jour", v)
}

// FlaggedView is the « suivre » button of the open conversation.
type FlaggedView struct {
	Action  string
	Flagged bool
	Outside bool // returned out of band
}

// ReadView is the read / unread button of the open conversation.
type ReadView struct {
	Action  string
	Unread  bool
	Outside bool // returned out of band
}

// TagView are the labels displayed at the head of the thread.
type TagView struct {
	Action  string
	Tags    []mail.Tag
	Outside bool
}

// next chooses what opens when a conversation leaves the list: the one below,
// failing that the one above.
func next(list []mail.Conversation, id string) string {
	for i, c := range list {
		if c.ID != id {
			continue
		}
		switch {
		case i+1 < len(list):
			return list[i+1].ID
		case i > 0:
			return list[i-1].ID
		}
		return ""
	}
	if len(list) > 0 {
		return list[0].ID
	}
	return ""
}
