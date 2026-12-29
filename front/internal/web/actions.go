// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// action applies an operation (read, followed, archive, trash...) to a conversation, then returns
// the reading pane and, out of band, the updated list and sidebar: a single
// request, and the whole screen stays right.
func (s *Server) action(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	id, folderID := r.PathValue("id"), r.PathValue("dossier")
	a, target := mail.Action(r.FormValue("op")), r.FormValue("cible")
	if !a.Valid() {
		http.Error(w, lang(r).T("Unknown action."), http.StatusBadRequest)
		return
	}
	if a == mail.Move && target == "archive" {
		a = mail.Archive // the archive folder may not exist yet
	}
	if (a == mail.Move || a == mail.ApplyTag || a == mail.RemoveTag) && target == "" {
		http.Error(w, lang(r).T("Missing target."), http.StatusBadRequest)
		return
	}
	ids := strings.Split(id, ",")
	groups, ok := groupsOf(folderID, ids, r.FormValue("dossiers"))
	if !ok {
		http.Error(w, lang(r).T("Missing folders."), http.StatusBadRequest)
		return
	}
	// From a search, what is already in the trash goes on to be deleted for good, as Classic does
	// (ZmList.deleteItems), once asked: its identifiers are set aside before anything is done.
	var destroyed []string
	if a == mail.Trash && folderID == searchList {
		if i := slices.IndexFunc(groups, func(g actionGroup) bool { return g.folder == mail.FolderTrashed }); i >= 0 {
			destroyed = groups[i].ids
			groups = slices.Delete(groups, i, i+1)
		}
	}
	// Put back from a search, each goes to the folder its row gave: never a share's item, whose row
	// may give its owner's folder as if it were ours.
	if a == mail.Restore && folderID == searchList && slices.ContainsFunc(ids, remote) {
		s.refuse(w, r, lang(r).T("A mail of a share is put back from the shared folder."))
		return
	}
	// Put back from a folder, a share's item goes back into a share, never into a folder of the
	// account's own: it would leave its owner's mailbox for this one.
	if a == mail.Restore && folderID != searchList && slices.ContainsFunc(ids, remote) {
		if f, err := s.findFolder(ctx, target); err != nil || !f.Share {
			s.refuse(w, r, lang(r).T("A mail of a share is put back from the shared folder."))
			return
		}
	}
	// Every group is judged before anything is done: a selection is done whole, or not at all.
	for _, g := range groups {
		if why := s.refusal(ctx, g.folder, g.ids, a); why != "" {
			s.refuse(w, r, why)
			return
		}
	}
	if why := s.refusal(ctx, mail.FolderTrashed, destroyed, mail.Destroy); len(destroyed) > 0 && why != "" {
		s.refuse(w, r, why)
		return
	}
	if len(destroyed) > 0 && r.FormValue("definitif") != "1" {
		// Nothing is done: the browser asks, then sends the same selection again (front.js).
		b, _ := json.Marshal(map[string]any{"definitif": map[string]any{"ids": id, "n": len(destroyed), "autres": len(ids) - len(destroyed)}})
		w.Header().Set("HX-Trigger", string(b))
		w.Header().Set("HX-Reswap", "none")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if a == mail.ApplyTag {
		var ok bool
		if target, ok = s.tagTyped(w, r, target); !ok {
			return
		}
	}
	// The mark the browser asks by itself names the one conversation open, whose identifier goes
	// into a selector of the answer: checked before anything is done.
	auto := a == mail.Read && r.FormValue("auto") == "1"
	if auto && !convID.MatchString(id) {
		http.Error(w, lang(r).T("Unknown conversation."), http.StatusBadRequest)
		return
	}
	// A selection, or a gesture from the list, leaves the reading pane as it is.
	group := len(ids) > 1 || r.FormValue("liste") == "1"
	// The list's filter and search come in the body (front.js, withList): never in the address.
	v := View{Folder: mail.Folder{ID: folderID}, Selection: id, Filter: mail.ReadFilter(r.FormValue("f")),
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
		rule, _ := afterKept(r)
		v.Selection = afterLeaving(v.List, id, rule, r.FormValue("sens") == "haut")
	}
	// What can be undone first, then what cannot: if the second fails, nothing is lost for good while
	// the rest stays in place.
	var err error
	for _, g := range groups {
		aim := target
		if a == mail.Restore && folderID == searchList {
			aim = g.folder // each one back to where its row said it was
		}
		if err = s.store.Act(ctx, strings.Join(g.ids, ","), a, aim); err != nil {
			break
		}
	}
	if err == nil && len(destroyed) > 0 {
		err = s.store.Act(ctx, strings.Join(destroyed, ","), mail.Destroy, "")
	}
	if err != nil {
		if auto && errors.Is(err, mail.ErrRefused) {
			// The mark the browser asks by itself, on a share read only: it can be read, without
			// being able to mark it. Nothing is said.
			w.Header().Set("HX-Reswap", "none")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		s.failure(w, r, err)
		return
	}
	// The mark the browser asks by itself once the reading shows (front.js, countRead): nothing is
	// read again. The two buttons come back out of band; the row and its folder's counter follow
	// in the browser (front:lu), which knows how many of its messages were unread there. The list
	// and the counters catch up at the next poll.
	if auto {
		base := s.prefix + "/d/" + folderID + "/m/" + id + "/action"
		if v.Filter != "" {
			base += "?f=" + string(v.Filter)
		}
		b, _ := json.Marshal(map[string]any{"front:lu": map[string]string{"conv": id, "dossier": folderID}})
		w.Header().Set("HX-Trigger", string(b))
		w.Header().Set("HX-Reswap", "none")
		s.render(w, r, "lu-auto", AutoReadView{Button: ReadView{Action: base, Outside: true}, Row: RowReadView{ID: id, Outside: true}})
		return
	}
	// Nothing changes in the open message: it is not sent again, otherwise its body reloads
	// before one's eyes. Only the button, the label, the list and the counters follow.
	discreet := (!a.Leaves() || (group && v.Selection != "")) && r.FormValue("rouvrir") != "1"
	if r.FormValue("rouvrir") == "1" {
		if _, err := s.open(ctx, &v, true); err != nil {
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
		if _, err := s.open(ctx, &v, true); err != nil {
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
	} else if len(destroyed) > 0 {
		b, _ := json.Marshal(map[string]any{"detruit": map[string]int{"n": len(destroyed), "corbeille": len(ids) - len(destroyed)}})
		w.Header().Set("HX-Trigger", string(b))
	} else if ownersBin(a, ids) {
		b, _ := json.Marshal(map[string]any{"sansretour": map[string]any{"n": len(ids), "op": string(a)}})
		w.Header().Set("HX-Trigger", string(b))
	} else if undo, spread := undoOf(folderID, groups, r.FormValue("dossiers")); undo != "" && a.Leaves() {
		b, _ := json.Marshal(map[string]any{"annuler": map[string]string{"ids": id, "dossier": undo, "op": string(a), "dossiers": spread}})
		w.Header().Set("HX-Trigger", string(b))
	}
	if err := s.autocomplete(ctx, &v); err != nil {
		s.failure(w, r, err)
		return
	}
	if !discreet {
		s.render(w, r, "apres-action", v)
		return
	}
	// The conversation whose state changes on screen: the one just handled, or, for a
	// selection, the open one if it is part of it.
	opened := id
	if group {
		opened = r.FormValue("ouverte")
	}
	if slices.Contains(ids, opened) {
		// From a search, the open one acts from its own folder, as its buttons do.
		in := folderID
		for _, g := range groups {
			if slices.Contains(g.ids, opened) {
				in = g.folder
			}
		}
		base := s.prefix + "/d/" + in + "/m/" + opened + "/action"
		if v.Filter != "" {
			base += "?f=" + string(v.Filter)
		}
		switch a {
		case mail.Flag, mail.Unflag:
			v.UpdateFlagged = &FlaggedView{Action: base, Flagged: a == mail.Flag, Outside: true}
		case mail.Read, mail.Unread:
			v.UpdateRead = &ReadView{Action: base, Unread: a == mail.Unread, Outside: true}
		case mail.ApplyTag, mail.RemoveTag:
			f, err := s.store.Thread(ctx, opened, in)
			if err != nil {
				s.failure(w, r, err)
				return
			}
			v.UpdateTag = &TagView{Action: base, Tags: f.Tags, Outside: true}
		}
	}
	w.Header().Set("HX-Reswap", "none")
	s.render(w, r, "liste-a-jour", v)
}

// searchList is the folder a search's list acts from: its rows come from several folders.
const searchList = "recherche"

// searchedFolder is a folder a search's row names: the account's, or, in a share, after its owner's
// account.
var searchedFolder = regexp.MustCompile(`^(?:[0-9a-fA-F-]{36}:)?(?:[0-9]{1,10}|[0-9a-fA-F-]{36})$`)

// actionGroup is what an action is done on at once: identifiers of one folder.
type actionGroup struct {
	folder string
	ids    []string
}

// groupsOf splits the identifiers acted on by folder. From a folder, they are all of it. From a
// search, the browser gives each row's folder (dossiers, in the same order): each folder is then
// judged and acted on as from its own list. false: they do not match.
func groupsOf(folderID string, ids []string, folders string) ([]actionGroup, bool) {
	if folderID != searchList {
		return []actionGroup{{folder: folderID, ids: ids}}, true
	}
	of := strings.Split(folders, ",")
	if len(of) != len(ids) {
		return nil, false
	}
	var groups []actionGroup
	at := map[string]int{} // a folder's group, found in one step whatever their number
	for i, f := range of {
		if !searchedFolder.MatchString(f) {
			return nil, false
		}
		j, known := at[f]
		if !known {
			j, at[f] = len(groups), len(groups)
			groups = append(groups, actionGroup{folder: f})
		}
		groups[j].ids = append(groups[j].ids, ids[i])
	}
	return groups, true
}

// remote says whether an identifier names an item of another mailbox: after its owner's account.
func remote(id string) bool { return strings.Contains(id, ":") }

// ownersBin says whether an action sends a share's item to its owner's trash or junk: the server
// takes an item out of a folder only with the right to delete in it, which the share of a folder
// does not give on its owner's trash. No undo is offered, wherever it was done from; the browser
// says why (« sansretour »).
func ownersBin(a mail.Action, ids []string) bool {
	return (a == mail.Trash || a == mail.Spam) && slices.ContainsFunc(ids, remote)
}

// refusal says why an action cannot be done on these items of this folder, "" if it can.
func (s *Server) refusal(ctx context.Context, folderID string, ids []string, a mail.Action) string {
	l := i18n.From(ctx)
	switch a {
	case mail.Trash:
		// In the trash, a delete would move nothing, and the screen would still say it was deleted.
		if folderID == mail.FolderTrashed {
			return l.T("Already in the trash.")
		}
	case mail.Destroy:
		// A final delete has one way in: the trash. A forged or stale request must not reach it
		// elsewhere, nor another mailbox's items.
		if folderID != mail.FolderTrashed {
			return l.T("Only what is in the trash can be deleted for good.")
		}
		if slices.ContainsFunc(ids, remote) {
			return l.T("A mail of a share cannot be deleted for good from here.")
		}
	case mail.Archive:
		// Archive files into the account's archives: from a share, the message would leave its
		// owner's mailbox for ours, with nothing announcing it. An item of a share is known by its
		// identifier too, whatever folder its row gives.
		if slices.ContainsFunc(ids, remote) {
			return l.T("Archiving is not offered in a shared folder.")
		}
		if f, err := s.findFolder(ctx, folderID); err == nil && f.Share {
			return l.T("Archiving is not offered in a shared folder.")
		}
	}
	return ""
}

// undoOf gives where an undo puts back what left: the folder, or, from a search, the folder of each
// (spread, as the browser gave them). Nothing for a list that is not a folder, nor for a share's
// items found by a search: their row may give the owner's folder as if it were ours.
func undoOf(folderID string, groups []actionGroup, folders string) (undo, spread string) {
	numeric := isFolderNumber
	if folderID != searchList {
		if numeric(folderID) {
			return folderID, ""
		}
		return "", ""
	}
	for _, g := range groups {
		if !numeric(g.folder) || slices.ContainsFunc(g.ids, remote) {
			return "", ""
		}
	}
	if len(groups) == 1 {
		return groups[0].folder, ""
	}
	return searchList, folders
}

// tagTyped creates the label typed in Étiqueter when it does not exist yet (creer), then gives its
// name: it is the shortest path to a label. false: the answer is already written.
func (s *Server) tagTyped(w http.ResponseWriter, r *http.Request, target string) (string, bool) {
	if r.FormValue("creer") == "" {
		return target, true
	}
	name, pattern := nameTag(lang(r), target)
	if pattern != "" {
		s.refuse(w, r, pattern)
		return "", false
	}
	if err := s.store.CreateTag(r.Context(), name); err != nil && !errors.Is(err, mail.ErrExistsAlready) {
		s.errorName(w, r, err, "")
		return "", false
	}
	return name, true
}

// messageAction applies a gesture to one message of a thread, as the buttons Classic puts on each
// message do: the conversation's other messages stay where they are (MsgAction). The thread is
// shown again; when nothing of it is left in the folder, the next conversation opens.
func (s *Server) messageAction(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	a := mail.Action(r.FormValue("op"))
	if a != mail.Trash && a != mail.Read && a != mail.Unread {
		http.Error(w, lang(r).T("Unknown action."), http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	id, folderID, msg := r.PathValue("id"), r.PathValue("dossier"), r.PathValue("msg")
	if a == mail.Trash && folderID == mail.FolderTrashed {
		s.refuse(w, r, lang(r).T("Already in the trash."))
		return
	}
	v := View{Folder: mail.Folder{ID: folderID}, Selection: id, CSRF: tokenCSRF(w, r), ByMessage: mail.ByMessage(ctx)}
	// The next one is chosen before acting: afterwards, the conversation may have left the list.
	if err := s.loadList(ctx, &v); err != nil {
		s.failure(w, r, err)
		return
	}
	rule, _ := afterKept(r)
	after := afterLeaving(v.List, id, rule, r.FormValue("sens") == "haut")
	if err := s.store.Act(mail.WithMessages(ctx, true), msg, a, ""); err != nil {
		s.failure(w, r, err)
		return
	}
	if err := s.loadList(ctx, &v); err != nil {
		s.failure(w, r, err)
		return
	}
	if a == mail.Trash {
		announce(w, lang(r).T("Message deleted."))
	}
	if slices.ContainsFunc(v.List, func(c mail.Conversation) bool { return c.ID == id }) {
		after = id
	}
	// Put back unread, the message must not be marked read again by showing it.
	s.showInReading(w, r, &v, folderID, after, a != mail.Unread)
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

// RowReadView is the read button of a row of the list, by its conversation.
type RowReadView struct {
	ID      string
	Unread  bool
	Outside bool // returned out of band, in place of the row's
}

// AutoReadView answers the mark the browser asks by itself: the reading's button and the row's.
type AutoReadView struct {
	Button ReadView
	Row    RowReadView
}

// TagView are the labels displayed at the head of the thread.
type TagView struct {
	Action  string
	Tags    []mail.Tag
	Outside bool
	Target  string // where the item comes back, when not in the reading pane: an event's dialog
}

// afterLeaving chooses what opens when a conversation leaves the list, as the account says
// (mail.SelectNext…): the one below, or the one above for SelectPrevious, and for SelectAdaptive when
// the reading went up (up); failing that, the other side.
func afterLeaving(list []mail.Conversation, id, rule string, up bool) string {
	if rule == mail.SelectPrevious || rule == mail.SelectAdaptive && up {
		for i, c := range list {
			if c.ID == id && i > 0 {
				return list[i-1].ID
			}
		}
	}
	return next(list, id)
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

// coreFolderUUID is the identifier the core gives its own folders that have no number (the archive, the personal folders).
var coreFolderUUID = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)

// isFolderNumber says whether a folder identifier is one of the account's own folders: a number (Zimbra's, and the five folders of the
// system on the core), or the core's UUID. A share's folder, after its owner's account, and a label or the followed are not.
func isFolderNumber(f string) bool {
	_, err := strconv.Atoi(f)
	return err == nil || coreFolderUUID.MatchString(f)
}
