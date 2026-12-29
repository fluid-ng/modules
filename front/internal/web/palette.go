// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Segment is a piece of text, highlighted or not, to mark a match without producing HTML by hand
// (the template escapes each piece).
type Segment struct {
	Text string
	Mark bool
}

// highlight splits text according to the words of the query, ignoring case and accents. Fold keeps
// the rune count: a position in the folded text is the same in the original.
func highlight(text, query string) []Segment {
	folded := []rune(mail.Fold(text))
	orig := []rune(text)
	if len(folded) != len(orig) {
		return []Segment{{Text: text}}
	}
	mark := make([]bool, len(orig))
	for _, word := range strings.Fields(mail.Fold(query)) {
		if strings.Contains(word, ":") {
			continue // search operator, not a word to highlight
		}
		m := []rune(word)
		for i := 0; i+len(m) <= len(folded); i++ {
			if string(folded[i:i+len(m)]) == word {
				for j := i; j < i+len(m); j++ {
					mark[j] = true
				}
			}
		}
	}
	var out []Segment
	start := 0
	for i := 1; i <= len(orig); i++ {
		if i == len(orig) || mark[i] != mark[start] {
			out = append(out, Segment{Text: string(orig[start:i]), Mark: mark[start]})
			start = i
		}
	}
	return out
}

// Result is a row of the palette.
type Result struct {
	Title         []Segment
	Detail        string
	Link          string
	Initials      string
	Icon          string
	Keys          []string
	Action        string // client-side data-action (« theme »), otherwise a link
	Post          string // address of an action on the open conversation
	Vals          string // its parameters, as JSON
	WithoutTarget bool   // the action changes nothing on screen
	Announcement  string // what it announces when it succeeded
	Color         string // badge of a label
	Avatar        string // address, for the avatar's tint
	Note          string // detail on the right (« filtre »)
	Panel         bool   // the link opens in place, in the default compose panel
	Target        string // other location of a Panel link, or of a Post's answer
	RGB           string // with Color: a label's free color, shown as is
	Refine        string // what ⇥ writes in the field
	Copy          string // what the « copier » action puts in the clipboard
	URL           string // where a client-side action goes (data-url)

	FolderID, FolderName string // folder targeted by an action on folders
	FolderCount          int    // its mails, for the confirmation that empties it

	ConversationID string // conversations targeted by a final delete, comma-separated
	ListOnly       bool   // that delete comes from a row and leaves the reading pane alone
}

// PaletteView is what the palette fragment receives.
type PaletteView struct {
	Query    string
	Search   []Result
	Messages []Result
	Contacts []Result
	Files    []Result
	Actions  []Result
	Folders  []Result
	// Choice of the target of an action on the open conversation.
	TitleSection string
	Choice       []Result
	Empty        string // what is said when there is nothing to choose
}

// palette answers each keystroke: matching messages, actions and folders.
func (s *Server) palette(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if utf8.RuneCountInString(q) > 200 {
		http.Error(w, lang(r).T("query too long"), http.StatusRequestURITooLong)
		return
	}
	l := lang(r)
	v := PaletteView{Query: q}
	mode := r.URL.Query().Get("mode")
	if mode == "etiquettes" {
		s.paletteTags(w, r, q)
		return
	}
	if mode == "dossier" {
		s.paletteFolder(w, r, q)
		return
	}
	if mode == "adresse" {
		s.paletteAddress(w, r, q)
		return
	}
	if mode == "carnets" {
		s.paletteAddressBooks(w, r, q)
		return
	}
	if mode == "groupes" {
		s.paletteGroups(w, r, q)
		return
	}
	if mode == "mails-fiche" {
		s.paletteRecordMails(w, r, q)
		return
	}
	if mode == "exporter" {
		s.paletteExport(w, r, q)
		return
	}
	if mode == "joindre-fichiers" {
		s.paletteAttachFiles(w, r, q)
		return
	}
	if mode == "joindre-element" {
		s.paletteAttachItems(w, r, q)
		return
	}
	if mode == "dossiers-fichiers" {
		s.paletteFoldersFiles(w, r, q)
		return
	}
	if mode == "listes" {
		s.paletteLists(w, r, q)
		return
	}
	if mode == "couleur" {
		s.paletteColor(w, r, q)
		return
	}
	if mode == "etiqueter-element" {
		s.paletteTagItem(w, r, q)
		return
	}
	if mode == "dossier-vers" {
		s.paletteFolderTargets(w, r, q)
		return
	}
	if mode != "" {
		s.paletteConversation(w, r, mode, q)
		return
	}
	folders, err := s.store.Folders(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	names := map[string]string{}
	for _, d := range folders {
		names[d.ID] = d.Name
	}
	var scope []Result
	currentModule := r.URL.Query().Get("module")
	if q != "" && currentModule == "fichiers" {
		v.Files = s.filesForPalette(ctx, q)
	}
	if q != "" {
		convs, err := s.store.Search(ctx, q, 6)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		for _, c := range convs {
			detail := c.From + " · " + strings.Replace(s.whenLong(l, c.Date), ", ", " ", 1)
			if c.HasAtt {
				detail += " · " + l.T("attachment")
			}
			if name := names[c.FolderID]; name != "" && c.FolderID != "2" {
				detail += " · " + name
			}
			v.Messages = append(v.Messages, Result{Title: highlight(c.Subject, q), Detail: detail, Avatar: c.Email,
				Link: s.prefix + "/d/" + c.FolderID + "/m/" + c.ID + "?r=" + url.QueryEscape(q), Initials: c.Initials, Refine: "de:" + c.Email + " "})
		}
		scope = s.actionsContextual(l, q, convs)
		v.Contacts = s.contactsPalette(ctx, q)
	}
	folderCurrent := r.URL.Query().Get("dossier")
	module := r.URL.Query().Get("module")
	actions := []Result{{Title: []Segment{{Text: l.T("New message")}}, Link: s.prefix + "/nouveau", Icon: "pen", Keys: []string{"C"}, Panel: true}}
	// C creates what the module shows: it comes first, with its key.
	switch module {
	case "agenda":
		actions[0].Keys = nil
		actions = append([]Result{{Title: []Segment{{Text: l.T("New event")}}, Link: s.prefix + "/agenda/nouveau", Icon: "cal", Keys: []string{"C"}, Panel: true, Target: "#evenement-contenu"}}, actions...)
		// Classic's « Cocher tout » and « Décocher tout », on the calendars' header.
		actions = append(actions,
			Result{Title: []Segment{{Text: l.T("Tick all calendars")}}, Post: s.prefix + "/agenda/cocher", Vals: `{"coche":"1"}`, Icon: "valide", WithoutTarget: true},
			Result{Title: []Segment{{Text: l.T("Untick all calendars")}}, Post: s.prefix + "/agenda/cocher", Vals: `{"coche":""}`, Icon: "min", WithoutTarget: true})
	case "taches":
		actions[0].Keys = nil
		actions = append([]Result{{Title: []Segment{{Text: l.T("New task")}}, Link: s.prefix + "/taches/l/" + mail.TaskList + "/nouvelle", Icon: "tache", Keys: []string{"C"}, Panel: true, Target: "#lecture"}}, actions...)
	case "fichiers":
		actions[0].Keys = nil
		// What can be done with the file open comes right after what creates.
		actions = slices.Concat([]Result{{Title: []Segment{{Text: l.T("Drop files")}}, Action: "fichiers-choisir", Icon: "up", Keys: []string{"C"}}},
			s.actionsFile(ctx, cmp.Or(folderCurrent, mail.FolderFiles), r.URL.Query().Get("fichier")), actions)
	case "contacts":
		actions[0].Keys = nil
		actions = append([]Result{{Title: []Segment{{Text: l.T("New contact")}}, Link: s.prefix + "/contacts/c/" + mail.AddressBookContacts + "/nouveau", Icon: "user", Keys: []string{"C"}}}, actions...)
	}
	// With a conversation open, what can be done with it comes right after.
	if req := r.URL.Query(); req.Get("conv") != "" && req.Get("fil") != "" {
		actions = append(actions, s.actionsConversation(r.Context(), req.Get("fil"), req.Get("conv"), false, req.Get("nonlu") == "1")...)
	}
	actions = append(actions,
		Result{Title: []Segment{{Text: l.T("Settings")}}, Link: s.prefix + "/reglages", Icon: "gear", Keys: []string{"G", "R"}},
		Result{Title: []Segment{{Text: l.T("Help: search and shortcuts")}}, Link: s.prefix + "/reglages/aide", Icon: "search", Keys: []string{"?"}},
		Result{Title: []Segment{{Text: l.T("Show unread messages")}}, Link: s.prefix + "/recherche?q=est:nonlu", Icon: "search"},
		Result{Title: []Segment{{Text: l.T("Show messages with attachments")}}, Link: s.prefix + "/recherche?q=a:pj", Icon: "clip"},
		Result{Title: []Segment{{Text: l.T("Switch between the light and the dark theme")}}, Action: "theme", Icon: "moon"},
		Result{Title: []Segment{{Text: l.T("Create a folder")}}, Action: "dossier", Icon: "folder"},
		Result{Title: []Segment{{Text: l.T("Create a label")}}, Action: "etiquette", Icon: "tagicon"},
		Result{Title: []Segment{{Text: l.T("See the shares received")}}, Link: s.prefix + "/reglages/partages", Icon: "user"},
		Result{Title: []Segment{{Text: l.T("Open mail")}}, Link: s.prefix + "/", Icon: "inbox", Keys: []string{"G", "1"}},
		Result{Title: []Segment{{Text: l.T("Open the calendar")}}, Link: s.prefix + "/agenda", Icon: "cal", Keys: []string{"G", "2"}},
		Result{Title: []Segment{{Text: l.T("Open contacts")}}, Link: s.prefix + "/contacts", Icon: "user", Keys: []string{"G", "3"}},
	)
	// What the source holds only: no line that leads to « not offered ».
	if s.offers(mail.UnofferedFiles) {
		actions = append(actions, Result{Title: []Segment{{Text: l.T("Open files")}}, Link: s.prefix + "/fichiers", Icon: "fichiers", Keys: []string{"G", "4"}})
	}
	if s.offers(mail.UnofferedTasks) {
		actions = append(actions, Result{Title: []Segment{{Text: l.T("Open tasks")}}, Link: s.prefix + "/taches", Icon: "tache", Keys: []string{"G", "5"}})
	}
	if module == "" {
		// Grouping is the account's setting: the palette offers the other one.
		title, by := i18n.Mark("Show one message per line"), "message"
		if mail.ByMessage(ctx) {
			title, by = i18n.Mark("Group by conversation"), "conversation"
		}
		vals, _ := json.Marshal(map[string]string{"par": by, "dossier": cmp.Or(folderCurrent, "2")})
		actions = append(actions, Result{Title: []Segment{{Text: l.T(title)}}, Icon: "inbox", Post: s.prefix + "/reglages/liste", Vals: string(vals), WithoutTarget: true})
	}
	if (isFolderNumber(folderCurrent) || strings.HasPrefix(folderCurrent, "t-")) && module == "" {
		actions = append(actions, Result{Title: []Segment{{Text: l.T("Mark everything as read")}}, Icon: "inbox", Post: s.prefix + "/d/" + folderCurrent + "/lu", Vals: "{}", WithoutTarget: true, Announcement: l.T("Folder marked as read.")})
	}
	for _, d := range folders {
		if d.ID == folderCurrent {
			actions = append(actions, actionsFolderIn(l, d)...)
		}
	}
	if module == "fichiers" {
		// From Files, « Créer un dossier » means a folder of files, in the open folder.
		for i := range actions {
			if actions[i].Action == "dossier" {
				actions[i].Action, actions[i].FolderID = "fichiers-dossier", cmp.Or(folderCurrent, mail.FolderFiles)
			}
		}
	}
	// What the typing designates comes before what the search suggests.
	for _, a := range actions {
		if q == "" || strings.Contains(mail.Fold(a.Title[0].Text), mail.Fold(q)) {
			a.Title = highlight(a.Title[0].Text, q)
			v.Actions = append(v.Actions, a)
		}
	}
	v.Actions = append(v.Actions, scope...)
	if q != "" {
		// ↵ on typed text searches: opening the first hit would drop what was asked for.
		v.Search = []Result{s.searchEverywhere(l, q)}
	}
	for _, d := range folders {
		if q == "" || strings.Contains(mail.Fold(d.Name), mail.Fold(q)) {
			ic, keys, refine := d.Icon, keysFolder(d), s.folderRefine(d)
			if d.IsTag {
				ic = "tagicon"
			}
			name := d.Name
			if d.IsTag {
				name = l.Tf("Label %s", d.Name)
			}
			v.Folders = append(v.Folders, Result{Title: highlight(name, q), Link: s.prefix + "/d/" + d.ID, Icon: ic, Color: d.Color, RGB: d.RGB,
				Keys: keys, Refine: refine})
		}
	}
	s.render(w, r, "palette", v)
}

func (s *Server) searchEverywhere(l *i18n.Lang, q string) Result {
	return Result{Title: []Segment{{Text: l.Tf("Search everywhere for \"%s\"", q)}},
		Link: s.prefix + "/recherche?q=" + url.QueryEscape(q), Icon: "search", Keys: []string{"↵"}}
}

// showConversation lists the mails of a mail's conversation, as Classic's « Afficher la conversation »
// from the list by message (ZmTradController._showConvListener): a search conv:, which keeps each
// row a mail, with a mail's actions. Zimbra gives the conversation with the mail; a mail alone has
// a virtual one, negative, which the search takes too.
func (s *Server) showConversation(w http.ResponseWriter, r *http.Request) {
	m, err := s.store.Message(r.Context(), r.PathValue("id"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if !convID.MatchString(m.ConvID) {
		s.failure(w, r, mail.ErrNotFound)
		return
	}
	s.goTo(w, r, s.prefix+"/recherche?q="+url.QueryEscape("conv:"+m.ConvID))
}

// convID is a conversation's identifier as the sources give it: a number (Zimbra: negative for a mail alone) or a UUID (the core), in a
// share after its owner's account.
var convID = regexp.MustCompile(`^(?:[0-9a-fA-F-]{36}:)?(?:-?[0-9]{1,10}|[0-9a-fA-F-]{36})$`)

// actionsConversation lists what can be done with a conversation, beyond the toolbar buttons: ⋯,
// right click on a row, or ⌘K when it is open. unread gives its state.
func (s *Server) actionsConversation(ctx context.Context, folder, conv string, list, unread bool) []Result {
	l := i18n.From(ctx)
	post := s.prefix + "/d/" + url.PathEscape(folder) + "/m/" + url.PathEscape(conv) + "/action"
	vals := func(a mail.Action) string {
		m := map[string]string{"op": string(a)}
		if list {
			m["liste"] = "1"
		}
		b, _ := json.Marshal(m)
		return string(b)
	}
	title, icon, op := i18n.Mark("Mark as unread"), "nonlu", mail.Unread
	if unread {
		title, icon, op = i18n.Mark("Mark as read"), "lu", mail.Read
	}
	spam := Result{Title: []Segment{{Text: l.T("Mark as junk")}}, Icon: "junk", Post: post, Vals: vals(mail.Spam)}
	if folder == mail.FolderSpam {
		spam = Result{Title: []Segment{{Text: l.T("Take out of the junk")}}, Icon: "inbox", Post: post, Vals: vals(mail.NotSpam)}
	}
	actions := []Result{
		{Title: []Segment{{Text: l.T("Archive")}}, Icon: "archive", Post: post, Vals: vals(mail.Archive), Keys: []string{"E"}},
		{Title: []Segment{{Text: l.T("Delete")}}, Icon: "trash", Post: post, Vals: vals(mail.Trash), Keys: []string{l.T("Delete|key")}},
		{Title: []Segment{{Text: l.T(title)}}, Icon: icon, Post: post, Vals: vals(op), Keys: []string{"U"}},
		spam,
		{Title: []Segment{{Text: l.T("Move…")}}, Icon: "folder", Action: "palette-deplacer", Keys: []string{"V"}},
		{Title: []Segment{{Text: l.T("Label…")}}, Icon: "tagicon", Action: "palette-etiqueter", Keys: []string{"L"}},
	}
	if folder == mail.FolderTrashed {
		// Final, so it opens the confirmation instead of posting.
		actions[1] = Result{Title: []Segment{{Text: l.T("Delete for good")}}, Icon: "trash",
			Action: "conversation-detruire", ConversationID: conv, ListOnly: list, Keys: []string{l.T("Delete|key")}}
	}
	// A selection has no single mail to take a task or an event from.
	if !strings.Contains(conv, ",") {
		// The message again, as a new draft with all it carried; first in Sent, where it is wanted.
		again := Result{Title: []Segment{{Text: l.T("Send again")}}, Icon: "forward", Panel: true,
			Link: s.prefix + "/nouveau?" + url.Values{"type": {"copie"}, "m": {conv}}.Encode()}
		if !mail.ByMessage(ctx) {
			again.Link = s.prefix + "/nouveau?" + url.Values{"type": {"copieconv"}, "m": {conv}, "d": {folder}}.Encode()
		}
		if folder == mail.FolderSent {
			actions = append([]Result{again}, actions...)
		} else {
			actions = append(actions, again)
		}
		if !mail.ByMessage(ctx) {
			// Each of its messages, whole, in a new one (Classic's FORWARD_CONV).
			actions = append(actions, Result{Title: []Segment{{Text: l.T("Forward the conversation")}}, Icon: "forward", Panel: true,
				Link: s.prefix + "/nouveau?" + url.Values{"type": {"fconv"}, "m": {conv}, "d": {folder}}.Encode()})
		} else {
			// The list by message: the mail's conversation, as Classic's SHOW_CONV (ZmTradController).
			actions = append(actions, Result{Title: []Segment{{Text: l.T("Show the conversation")}}, Icon: "inbox",
				Link: s.prefix + "/d/" + url.PathEscape(folder) + "/m/" + url.PathEscape(conv) + "/conversation"})
		}
		if s.offers(mail.UnofferedTasks) {
			actions = append(actions, Result{Title: []Segment{{Text: l.T("Create a task")}}, Icon: "tache",
				Link: s.taskFromMailLink(folder, conv), Keys: []string{"T"}})
		}
		actions = append(actions,
			Result{Title: []Segment{{Text: l.T("Create an appointment")}}, Icon: "cal", Link: s.eventFromMailLink(folder, conv)},
			Result{Title: []Segment{{Text: l.T("Create a filter")}}, Icon: "list", Link: s.ruleFromMailLink(folder, conv)})
	}
	return actions
}

// actionsFolder lists what can be done with a folder. They open a dialog, client-side.
// actionsFolder is actionsFolderIn in English: callers that only count the actions need no language.
func actionsFolder(f mail.Folder) []Result { return actionsFolderIn(i18n.English, f) }

func actionsFolderIn(l *i18n.Lang, f mail.Folder) []Result {
	item := func(title, action, icon string) Result {
		name := f.Short
		if name == "" {
			name = f.Name
		}
		return Result{Title: []Segment{{Text: l.T(title)}}, Action: action, Icon: icon, FolderID: f.ID, FolderName: name}
	}
	switch {
	case f.IsTag:
		return []Result{item(i18n.Mark("Rename this label"), "etiquette-renommer", "pen"),
			item(i18n.Mark("Delete this label"), "etiquette-supprimer", "trash")}
	case f.Link:
		return []Result{item(i18n.Mark("Remove from my list"), "dossier-retirer", "close")}
	case f.Share:
		return nil
	case f.Icon == "trash":
		return []Result{item(i18n.Mark("Empty the trash"), "dossier-vider", "trash")}
	case f.Icon == "junk":
		return []Result{item(i18n.Mark("Empty the junk"), "dossier-vider", "trash")}
	case f.Icon != "folder":
		var out []Result
		if emptiable(f) {
			out = append(out, emptying(item(i18n.Mark("Empty this folder"), "dossier-vider-mails", "trash"), f))
		}
		if shareable(f) {
			if f.View != "" {
				return append(out, item(i18n.Mark("Share…"), "dossier-partager", "user"))
			}
			return append(out, item(i18n.Mark("Share this folder…"), "dossier-partager", "user"))
		}
		return out
	case f.Trash:
		restore, destroy := i18n.Mark("Restore this folder"), i18n.Mark("Delete this folder for good")
		switch f.View {
		case "contact":
			restore, destroy = i18n.Mark("Restore this address book"), i18n.Mark("Delete this address book for good")
		case "appointment":
			restore, destroy = i18n.Mark("Restore this calendar"), i18n.Mark("Delete this calendar for good")
		case "task":
			restore, destroy = i18n.Mark("Restore this list"), i18n.Mark("Delete this list for good")
		}
		return []Result{item(restore, "dossier-restaurer", "folder"), item(destroy, "dossier-detruire", "trash")}
	}
	if f.View != "" {
		return []Result{item(i18n.Mark("Rename"), "dossier-renommer", "pen"), item(i18n.Mark("Share…"), "dossier-partager", "user"),
			item(i18n.Mark("Delete"), "dossier-jeter", "trash")}
	}
	actions := []Result{item(i18n.Mark("Rename this folder"), "dossier-renommer", "pen"),
		item(i18n.Mark("Create a subfolder"), "dossier-sous", "folder")}
	if movable(f) {
		actions = append(actions, item(i18n.Mark("Move this folder…"), "dossier-deplacer", "folder"))
		// A source that keeps an order for its folders says where this one can go (Folder.CanMoveUp and CanMoveDown).
		if f.CanMoveUp {
			actions = append(actions, item(i18n.Mark("Move this folder up"), "folder-up", "folder"))
		}
		if f.CanMoveDown {
			actions = append(actions, item(i18n.Mark("Move this folder down"), "folder-down", "folder"))
		}
	}
	actions = append(actions, item(i18n.Mark("Share this folder…"), "dossier-partager", "user"))
	if emptiable(f) {
		actions = append(actions, emptying(item(i18n.Mark("Empty this folder"), "dossier-vider-mails", "trash"), f))
	}
	return append(actions, item(i18n.Mark("Delete this folder"), "dossier-supprimer", "trash"))
}

// emptiable says whether « Vider ce dossier » applies, as in Classic's mail tree
// (ZmFolderTreeController.resetOperations): a folder of the account's own that holds mail, Archives
// included once it exists; never Boîte de réception, Envoyés, Brouillons (bug 66656), nor what lies
// in the trash, nor a share, whose owner's mail would go for good (section 4 of iso-classic). The
// trash and Indésirables have their own.
func emptiable(f mail.Folder) bool {
	own := isFolderNumber(f.ID)
	return (f.Icon == "folder" || f.Icon == "archive") && f.View == "" && !f.IsTag && !f.Trash && !f.Share && f.Count > 0 && own
}

// emptying carries the folder's count to the confirmation.
func emptying(r Result, f mail.Folder) Result {
	r.FolderCount = f.Count
	return r
}

// namesColors are Classic's names for its colors (ZmMsg: blue, cyan, green…), « none » first.
var namesColors = map[string]string{"": i18n.Mark("None"), "bleu": i18n.Mark("Blue"), "cyan": i18n.Mark("Cyan"), "vert": i18n.Mark("Green"), "violet": i18n.Mark("Purple"),
	"rouge": i18n.Mark("Red"), "jaune": i18n.Mark("Yellow"), "rose": i18n.Mark("Pink"), "gris": i18n.Mark("Grey"), "orange": i18n.Mark("Orange")}

// colorable says whether a folder takes a color here: a label, a folder of the account, the mount
// point of a share, all with a number for identifier. Not what the server keeps as no folder
// (Suivis, the directory, Archives before it exists), nor a shared folder's subfolder, its owner's
// (« zid:id »), nor the trash, the junk, or what lies in the trash. The core keeps a colour for a label and none for a folder, and its
// folders that have no number (the archive, the personal ones) are not offered it.
func colorable(f mail.Folder) bool {
	if f.IsTag {
		return true
	}
	if f.Trash || f.Icon == "trash" || f.Icon == "junk" {
		return false
	}
	_, err := strconv.Atoi(f.ID)
	return err == nil
}

// noneOffered: Classic's menu offers « Aucune » to a folder, not to a label nor to a calendar, which
// always have a color (ZmTagTree.COLOR_LIST, ZmCalendarApp.COLORS).
func noneOffered(f mail.Folder) bool { return !f.IsTag && f.View != "appointment" }

// actionColor offers « Couleur… » where a color can be chosen.
func actionColor(l *i18n.Lang, f mail.Folder) []Result {
	if !colorable(f) {
		return nil
	}
	return []Result{{Title: []Segment{{Text: l.T("Colour…")}}, Action: "dossier-couleur", Icon: "textcolor", FolderID: f.ID, FolderName: cmp.Or(f.Short, f.Name)}}
}

// paletteColor offers Classic's colors, in its order and by its names, for a folder or a label: the
// one it has is marked. A free color is not offered: choosing replaces it.
func (s *Server) paletteColor(w http.ResponseWriter, r *http.Request, q string) {
	f, err := s.findFolder(r.Context(), r.URL.Query().Get("dossier"))
	if errors.Is(err, mail.ErrNotFound) || (err == nil && !colorable(f)) {
		http.Error(w, lang(r).T("folder missing"), http.StatusBadRequest)
		return
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	l := lang(r)
	v := PaletteView{Query: q, TitleSection: l.Tf("Colour of \"%s\"", cmp.Or(f.Short, f.Name))}
	if f.RGB != "" {
		v.TitleSection += l.T(": a free colour, which your choice will replace")
	}
	colors := mail.ColorsClassic
	if noneOffered(f) {
		colors = append([]string{""}, colors...)
	}
	post := s.prefix + "/couleur/" + url.PathEscape(f.ID)
	for _, c := range colors {
		name := l.T(namesColors[c])
		if q != "" && !strings.Contains(mail.Fold(name), mail.Fold(q)) {
			continue
		}
		vals, _ := json.Marshal(map[string]string{"couleur": c})
		choice := Result{Title: highlight(name, q), Color: c, Post: post, Vals: string(vals), WithoutTarget: true}
		if c == "" {
			choice.Icon = "close"
		}
		if f.RGB == "" && c == f.Color {
			choice.Note = l.T("current|feminine")
		}
		v.Choice = append(v.Choice, choice)
	}
	s.render(w, r, "palette", v)
}

// colorFolder writes the color chosen in the palette, then shows the page again, where the folder
// appears in it.
func (s *Server) colorFolder(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	f, err := s.findFolder(r.Context(), r.PathValue("id"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	color := r.PostFormValue("couleur")
	switch {
	case !colorable(f):
		s.refuse(w, r, lang(r).T("This folder takes no colour."))
		return
	case color == "" && !noneOffered(f):
		s.refuse(w, r, lang(r).T("Choose a colour."))
		return
	case color != "" && !slices.Contains(mail.ColorsClassic, color):
		http.Error(w, lang(r).T("unknown colour"), http.StatusBadRequest)
		return
	}
	if err := s.store.ColorFolder(r.Context(), f.ID, color); err != nil {
		s.failure(w, r, err)
		return
	}
	s.goTo(w, r, s.back(r))
}

// paletteFolder offers the actions on a sidebar folder.
func (s *Server) paletteFolder(w http.ResponseWriter, r *http.Request, q string) {
	l := lang(r)
	v := PaletteView{Query: q, TitleSection: l.T("Folder")}
	d, err := s.findFolder(r.Context(), r.URL.Query().Get("dossier"))
	switch {
	case errors.Is(err, mail.ErrNotFound):
	case err != nil:
		s.failure(w, r, err)
		return
	default:
		v.TitleSection = d.Name
		for _, a := range slices.Concat(s.actionTagRead(l, d), actionsFolderIn(l, d), s.actionsCalendar(l, d), actionColor(l, d)) {
			if q == "" || strings.Contains(mail.Fold(a.Title[0].Text), mail.Fold(q)) {
				a.Title = highlight(a.Title[0].Text, q)
				v.Choice = append(v.Choice, a)
			}
		}
	}
	s.render(w, r, "palette", v)
}

// actionTagRead marks read every mail of a label that has unread ones, as Classic's « Marquer tous
// les mails lus » on a tag (ZmTagTreeController).
func (s *Server) actionTagRead(l *i18n.Lang, d mail.Folder) []Result {
	if !d.IsTag || d.Unread == 0 {
		return nil
	}
	return []Result{{Title: []Segment{{Text: l.T("Mark all mails as read")}}, Icon: "inbox", Post: s.prefix + "/d/" + url.PathEscape(d.ID) + "/lu", Vals: "{}",
		WithoutTarget: true, Announcement: l.Tf("Mails of the label \"%s\" marked as read.", d.Name)}}
}

// filesForPalette finds files by name or content. A refused search only leaves the section empty.
func (s *Server) filesForPalette(ctx context.Context, q string) []Result {
	files, err := s.store.SearchFiles(ctx, q, 6)
	if err != nil {
		s.log.Info("file search failed", "err", err)
		return nil
	}
	out := make([]Result, len(files))
	for i, f := range files {
		out[i] = Result{Title: highlight(f.Name, q), Detail: mail.SizeIn(i18n.From(ctx), f.Size) + " · " + s.whenLong(i18n.From(ctx), f.Modified), Icon: "fichiers",
			Link: s.prefix + "/fichiers/d/" + url.PathEscape(f.FolderID) + "/f/" + url.PathEscape(f.ID)}
	}
	return out
}

// paletteAttachFiles offers files for the message being written: the most recent ones, or
// what the search finds.
func (s *Server) paletteAttachFiles(w http.ResponseWriter, r *http.Request, q string) {
	ctx := r.Context()
	var files []mail.File
	var err error
	if q == "" {
		files, _, err = s.store.ListFiles(ctx, mail.FolderFiles, mail.SortDate, 0, 12)
	} else {
		files, err = s.store.SearchFiles(ctx, q, 12)
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	l := lang(r)
	v := PaletteView{Query: q, TitleSection: l.T("Attach"), Empty: l.T("No file matches.")}
	for _, f := range files {
		v.Choice = append(v.Choice, Result{Title: highlight(f.Name, q), Detail: mail.SizeIn(lang(r), f.Size), Icon: "fichiers",
			Action: "joindre-fichier", FolderID: f.ID, FolderName: f.Name})
	}
	s.render(w, r, "palette", v)
}

// paletteAttachItems offers, for the message being written, a mail to attach whole and a contact
// of the address book to attach as a vCard, as Classic's « Joindre » menu: what the search finds,
// or the last mails of the inbox and the first contacts. Mails are always messages, never
// conversations, whatever the list shows.
func (s *Server) paletteAttachItems(w http.ResponseWriter, r *http.Request, q string) {
	ctx := mail.WithMessages(r.Context(), true)
	var msgs []mail.Conversation
	var err error
	if q == "" {
		msgs, err = s.store.List(ctx, mail.FolderInbox, mail.WithoutFilter, 0, attachOffered)
	} else {
		msgs, err = s.store.Search(ctx, q, attachOffered)
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	v := PaletteView{Query: q}
	for _, m := range msgs {
		v.Messages = append(v.Messages, Result{Title: highlight(m.Subject, q), Detail: m.From + " · " + strings.Replace(s.whenLong(lang(r), m.Date), ", ", " ", 1),
			Initials: m.Initials, Avatar: m.Email, Action: "joindre-mail", FolderID: m.ID, FolderName: mail.EmlName(m.Subject)})
	}
	contacts, err := s.store.ListContacts(ctx, mail.AddressBookContacts, q, 0, attachOffered)
	if err != nil {
		s.log.Warn("contacts to attach", "err", err)
	}
	for _, c := range contacts {
		if c.Group { // a list of members, not a card
			continue
		}
		v.Contacts = append(v.Contacts, Result{Title: highlight(c.LabelIn(lang(r)), q), Detail: c.Email(), Initials: c.Initials(), Avatar: c.Email(),
			Action: "joindre-contact", FolderID: c.ID, FolderName: c.LabelIn(lang(r)) + ".vcf"})
	}
	s.render(w, r, "palette", v)
}

// attachOffered is how many mails, and contacts, the attach palette offers at once.
const attachOffered = 8

// paletteFoldersFiles offers the folders where a file can be filed.
func (s *Server) paletteFoldersFiles(w http.ResponseWriter, r *http.Request, q string) {
	folders, err := s.store.FoldersFiles(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	v := PaletteView{Query: q, TitleSection: lang(r).T("Move to")}
	address, from := r.URL.Query().Get("adresse"), r.URL.Query().Get("dossier")
	if !strings.HasPrefix(address, s.prefix+"/fichiers/") {
		http.Error(w, lang(r).T("file missing"), http.StatusBadRequest)
		return
	}
	for _, d := range folders {
		if d.ID == mail.FolderTrashFiles || d.Trash || d.ID == from || !d.Writable() {
			continue
		}
		if q == "" || strings.Contains(mail.Fold(d.Name), mail.Fold(q)) {
			vals, _ := json.Marshal(map[string]string{"op": "move", "cible": d.ID})
			v.Choice = append(v.Choice, Result{Title: highlight(d.Name, q), Icon: d.Icon, Post: address, Vals: string(vals)})
		}
	}
	s.render(w, r, "palette", v)
}

// paletteAddressBooks offers the notebooks where a card can be filed.
func (s *Server) paletteLists(w http.ResponseWriter, r *http.Request, q string) {
	lists, err := s.store.ListsTasks(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	v := PaletteView{Query: q, TitleSection: lang(r).T("Move to")}
	address, from := r.URL.Query().Get("adresse"), r.URL.Query().Get("dossier")
	if !strings.HasPrefix(address, s.prefix+"/taches/") {
		http.Error(w, lang(r).T("task missing"), http.StatusBadRequest)
		return
	}
	for _, l := range lists {
		if l.ID == mail.ListTrashTasks || l.Trash || l.ID == from || !l.Writable() {
			continue
		}
		if q == "" || strings.Contains(mail.Fold(l.Name), mail.Fold(q)) {
			vals, _ := json.Marshal(map[string]string{"op": "move", "cible": l.ID})
			v.Choice = append(v.Choice, Result{Title: highlight(l.Name, q), Icon: l.Icon, Post: address, Vals: string(vals)})
		}
	}
	s.render(w, r, "palette", v)
}

func (s *Server) paletteAddressBooks(w http.ResponseWriter, r *http.Request, q string) {
	addressBooks, err := s.store.AddressBooks(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	v := PaletteView{Query: q, TitleSection: lang(r).T("Move to")}
	address, from := r.URL.Query().Get("adresse"), r.URL.Query().Get("dossier")
	if !strings.HasPrefix(address, s.prefix+"/contacts/") {
		http.Error(w, lang(r).T("record missing"), http.StatusBadRequest)
		return
	}
	for _, c := range addressBooks {
		if c.ID == mail.AddressBookDirectory || c.ID == mail.AddressBookTrash || c.Trash || c.ID == from || !c.Writable() {
			continue
		}
		if q == "" || strings.Contains(mail.Fold(c.Name), mail.Fold(q)) {
			vals, _ := json.Marshal(map[string]string{"op": string(mail.ContactMove), "cible": c.ID})
			v.Choice = append(v.Choice, Result{Title: highlight(c.Name, q), Icon: c.Icon, Post: address, Vals: string(vals), WithoutTarget: true})
		}
	}
	s.render(w, r, "palette", v)
}

// G then letter shortcuts, shown next to the folders.
var lettersFolders = map[string]string{"inbox": "I", "flag": "S", "draft": "B", "sent": "E", "archive": "A", "junk": "J", "trash": "C"}

func keysFolder(d mail.Folder) []string {
	if d.IsTag {
		return []string{"G", "L"}
	}
	if l, ok := lettersFolders[d.Icon]; ok {
		return []string{"G", l}
	}
	return nil
}

// actionsContextual offers what the query makes likely: filtering, writing to the sender found, and
// labelling by default whatever they send.
func (s *Server) actionsContextual(l *i18n.Lang, q string, convs []mail.Conversation) []Result {
	var out []Result
	if !strings.Contains(q, "a:pj") {
		out = append(out, Result{Title: []Segment{{Text: l.T("Show only messages with attachments")}}, Icon: "clip", Note: l.T("filter"),
			Link: s.prefix + "/recherche?q=" + url.QueryEscape(q+" a:pj")})
	}
	if len(convs) == 0 || convs[0].Email == "" {
		return out
	}
	c := convs[0]
	name, _, _ := strings.Cut(c.From, ",")
	out = append(out, Result{Title: []Segment{{Text: l.Tf("New message to %s", name)}}, Icon: "pen", Keys: []string{"C"}, Panel: true,
		Link: s.prefix + "/nouveau?a=" + url.QueryEscape(c.Email+"|"+name)})
	if len(c.Tags) > 0 {
		tag := c.Tags[0].Name
		out = append(out, Result{Title: []Segment{{Text: l.Tf("Create a rule: label \"%[2]s\" on the messages from %[1]s", name, tag)}}, Icon: "tagicon",
			Post: s.prefix + "/regle", Vals: valsRule(c.Email, tag), Announcement: l.T("Rule created."), WithoutTarget: true})
	}
	return out
}

func valsRule(email, tag string) string {
	b, _ := json.Marshal(map[string]string{"email": email, "tag": tag})
	return string(b)
}

// rule creates a sorting rule offered by the palette.
func (s *Server) rule(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	email, tag := strings.TrimSpace(r.FormValue("email")), strings.TrimSpace(r.FormValue("tag"))
	if email == "" || tag == "" {
		http.Error(w, lang(r).T("sender or label missing"), http.StatusBadRequest)
		return
	}
	name := lang(r).Tf("Label %s: %s", tag, email)
	rules, err := s.store.Rules(r.Context(), mail.Incoming)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if slices.ContainsFunc(rules, func(e mail.Rule) bool { return e.Name == name }) {
		s.refuse(w, r, lang(r).T("This rule already exists."))
		return
	}
	if err := s.store.CreateRule(r.Context(), name, email, tag); err != nil {
		s.failure(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// contactsPalette searches the account's address book. A palette must not fail because of it:
// without an answer, contacts are simply not offered.
func (s *Server) contactsPalette(ctx context.Context, q string) []Result {
	if utf8.RuneCountInString(q) < 2 || strings.Contains(q, ":") {
		return nil
	}
	l, err := s.store.ListContacts(ctx, mail.AddressBookContacts, q, 0, 4)
	if err != nil {
		s.log.Warn("palette contacts", "err", err)
		return nil
	}
	out := make([]Result, 0, len(l))
	for _, c := range l {
		out = append(out, Result{Title: highlight(c.LabelIn(i18n.From(ctx)), q), Detail: c.Email(), Initials: c.Initials(), Avatar: c.Email(), Icon: "user",
			Link: s.prefix + "/contacts/c/" + mail.AddressBookContacts + "/f/" + url.PathEscape(c.ID)})
	}
	return out
}

// paletteTags lists the labels to go to them (G then L).
func (s *Server) paletteTags(w http.ResponseWriter, r *http.Request, q string) {
	folders, err := s.store.Folders(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	v := PaletteView{Query: q, TitleSection: lang(r).T("Go to the label")}
	for _, d := range folders {
		if d.IsTag && (q == "" || strings.Contains(mail.Fold(d.Name), mail.Fold(q))) {
			v.Choice = append(v.Choice, Result{Title: highlight(d.Name, q), Color: d.Color, RGB: d.RGB, Link: s.prefix + "/d/" + d.ID})
		}
	}
	s.render(w, r, "palette", v)
}

// paletteConversation reuses the palette to choose the target of an action on the open
// conversation: a single list to know, entirely by keyboard.
func (s *Server) paletteConversation(w http.ResponseWriter, r *http.Request, mode, q string) {
	ctx, l := r.Context(), lang(r)
	req := r.URL.Query()
	folder, conv := req.Get("dossier"), req.Get("conv")
	if folder == "" || conv == "" {
		http.Error(w, lang(r).T("conversation missing"), http.StatusBadRequest)
		return
	}
	post := s.prefix + "/d/" + url.PathEscape(folder) + "/m/" + url.PathEscape(conv) + "/action"
	// For a selection, the reading panel does not move.
	list := strings.Contains(conv, ",") || req.Get("liste") == "1"
	valsJSON := func(op, target string) string {
		m := map[string]string{"op": op, "cible": target}
		if list {
			m["liste"] = "1"
		}
		b, _ := json.Marshal(m)
		return string(b)
	}
	folders, err := s.store.Folders(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	retained := func(name string) bool { return q == "" || strings.Contains(mail.Fold(name), mail.Fold(q)) }
	v := PaletteView{Query: q}
	switch mode {
	case "etiqueter":
		v.TitleSection = l.T("Apply a label")
		extra, announcement := map[string]string{}, ""
		// For a selection, nothing changes before the eyes: we say so.
		if list {
			extra["liste"], announcement = "1", l.T("Labels updated.")
		}
		offerTags(l, &v, folders, strings.Split(req.Get("tag"), ","), q, post, extra, announcement)
	case "deplacer":
		v.TitleSection = l.T("Move to")
		for _, d := range folders {
			// Neither the views, nor Brouillons and Envoyés: a received message has nothing to do
			// there.
			if d.IsTag || d.Trash || !d.Writable() || d.ID == "flag" || d.ID == folder || d.Icon == "draft" || d.Icon == "sent" || !retained(d.Name) {
				continue
			}
			v.Choice = append(v.Choice, Result{Title: highlight(d.Name, q), Icon: d.Icon,
				Post: post, Vals: valsJSON(string(mail.Move), d.ID)})
		}
	default:
		v.TitleSection = l.T("This conversation")
		for _, a := range s.actionsConversation(r.Context(), folder, conv, list, req.Get("nonlu") == "1") {
			if retained(a.Title[0].Text) {
				a.Title = highlight(a.Title[0].Text, q)
				v.Choice = append(v.Choice, a)
			}
		}
		// No action answers what was typed: it is a search.
		if q != "" && len(v.Choice) == 0 {
			v.Choice = []Result{s.searchEverywhere(l, q)}
		}
	}
	s.render(w, r, "palette", v)
}

// offerTags offers the account's labels for what post acts on: a label already set is removed, the
// others are applied, and an unknown name is created on the spot, the shortest path to a label.
// The operations are the conversation's, which contacts share (« tag », « !tag »). extra goes with
// each choice; announcement, if any, is said by the existing labels' choices.
func offerTags(l *i18n.Lang, v *PaletteView, folders []mail.Folder, set []string, q, post string, extra map[string]string, announcement string) {
	vals := func(op mail.Action, target string, create bool) string {
		m := map[string]string{"op": string(op), "cible": target}
		maps.Copy(m, extra)
		if create {
			m["creer"] = "1"
		}
		b, _ := json.Marshal(m)
		return string(b)
	}
	exists := false
	for _, d := range folders {
		if !d.IsTag {
			continue
		}
		exists = exists || strings.EqualFold(d.Name, q)
		if q != "" && !strings.Contains(mail.Fold(d.Name), mail.Fold(q)) {
			continue
		}
		if slices.Contains(set, d.Name) {
			v.Choice = append(v.Choice, Result{Title: []Segment{{Text: l.Tf("Remove \"%s\"", d.Name)}}, Color: d.Color, RGB: d.RGB,
				Post: post, Vals: vals(mail.RemoveTag, d.Name, false), Announcement: announcement})
			continue
		}
		v.Choice = append(v.Choice, Result{Title: highlight(d.Name, q), Color: d.Color, RGB: d.RGB,
			Post: post, Vals: vals(mail.ApplyTag, d.Name, false), Announcement: announcement})
	}
	if q != "" && !exists {
		// A refused name is reported right away: confirming would close the palette and lose
		// the input.
		if _, pattern := nameTag(l, q); pattern != "" {
			v.Empty = pattern
		} else {
			v.Choice = append(v.Choice, Result{Title: []Segment{{Text: l.Tf("Create the label \"%s\"", q)}}, Icon: "tagicon", Post: post, Vals: vals(mail.ApplyTag, q, true)})
		}
	}
	if q == "" && len(v.Choice) == 0 {
		v.Empty = l.T("No label yet. Type a name to create one.")
	}
}

// itemsTaggable are, under the prefix, the action addresses of what the palette labels apart from
// conversations: a record, a task, a file, an event. An event's carries the date it was opened on, so that
// it comes back the same.
var itemsTaggable = regexp.MustCompile(`^/((contacts/c/[^/]+/f|taches/l/[^/]+/t|fichiers/d/[^/]+/f)/[^/]+/action|agenda/e/[^/?]+/etiquette(\?[\w%=&.~+-]*)?)$`)

// paletteTagItem labels an item: its choices post to the item's action address, and the item comes
// back in the reading pane.
func (s *Server) paletteTagItem(w http.ResponseWriter, r *http.Request, q string) {
	req := r.URL.Query()
	address := req.Get("adresse")
	// The query allows no slash: path.Clean only changes the path.
	if !strings.HasPrefix(address, s.prefix) || !itemsTaggable.MatchString(address[len(s.prefix):]) || path.Clean(address) != address {
		http.Error(w, lang(r).T("item missing"), http.StatusBadRequest)
		return
	}
	folders, err := s.store.Folders(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	l := lang(r)
	v := PaletteView{Query: q, TitleSection: l.T("Apply a label")}
	offerTags(l, &v, folders, strings.Split(req.Get("tag"), ","), q, address, nil, "")
	// An event's record is in its dialog, not in the reading pane.
	if strings.HasPrefix(address, s.prefix+"/agenda/") {
		for i := range v.Choice {
			v.Choice[i].Target = "#evenement-contenu"
		}
	}
	s.render(w, r, "palette", v)
}

// titleSearch names a search, its results at hand. The views offered by the palette have a real
// title: it is an operator one would type, not what one is looking at. So has a conversation shown
// from a message, by its subject: its number means nothing to anyone.
func titleSearch(l *i18n.Lang, q string, list []mail.Conversation) string {
	switch q {
	case "est:nonlu":
		return l.T("Unread messages")
	case "a:pj":
		return l.T("Messages with attachments")
	}
	if conversationQuery(q) {
		if len(list) == 0 {
			return l.T("Conversation")
		}
		return l.Tf("Conversation: %s", shortLine(list[0].Subject, maxTitleSubject))
	}
	return l.Tf("Search: %s", q)
}

// maxTitleSubject bounds a subject in a title, as in the notices of new mail.
const maxTitleSubject = 100

// conversationQuery says whether a search is the one « Afficher la conversation » makes, conv:<id>.
func conversationQuery(q string) bool {
	id, ok := strings.CutPrefix(q, "conv:")
	return ok && convID.MatchString(id)
}

// search renders the whole page with the results of a query.
func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if s.queryTooLong(w, r, q) {
		return
	}
	v := s.view(w, r)
	v.Folder, v.Query = mail.Folder{ID: "recherche"}, q
	var err error
	if v.Folders, err = s.store.Folders(ctx); err != nil {
		s.failure(w, r, err)
		return
	}
	s.loadSearches(ctx, &v)
	// Opened from the column: the results bear the search's name, and can be renamed or removed.
	if id := r.URL.Query().Get("s"); id != "" {
		if i := slices.IndexFunc(v.Searches, func(x mail.SavedSearch) bool { return x.ID == id }); i >= 0 {
			v.Saved = &v.Searches[i]
			v.Folder.Name = v.Saved.Name
		}
	}
	if v.List, err = s.store.Search(ctx, q, 100); err != nil {
		if !errors.Is(err, mail.ErrNotOffered) {
			s.failure(w, r, err)
			return
		}
		// A word the source has no filter for: the page of the search says so, with the query kept in its field, and not a page of its own.
		v.List, v.SearchRefused = nil, lang(r).T("This search cannot be made here: one of its words has no filter on this account. Write it as plain text, or leave it out.")
	}
	if q != "" && !conversationQuery(q) {
		v.SearchFilters = s.searchFilters(lang(r), q, v.Folders, s.now().In(s.store.Timezone(ctx)))
	}
	s.loadInfo(ctx, &v)
	s.render(w, r, "page", v)
}

// actionsFile are the palette's actions on the file open or chosen in Files: to rename it, and to copy it beside itself. Neither is
// offered for a file the account cannot write in, nor one in the trash; the handlers refuse them all the same.
func (s *Server) actionsFile(ctx context.Context, folder, id string) []Result {
	if id == "" || strings.Contains(id, ",") {
		return nil
	}
	f, err := s.store.File(ctx, id)
	if err != nil {
		return nil
	}
	if ok, err := s.canWriteIn(ctx, f); err != nil || !ok {
		return nil
	}
	if _, err := s.filingFolder(ctx, f); err != nil {
		return nil
	}
	l := i18n.From(ctx)
	base := s.prefix + "/fichiers/d/" + url.PathEscape(folder) + "/f/" + url.PathEscape(f.ID)
	return []Result{
		{Title: []Segment{{Text: l.T("Rename this file")}}, Icon: "pen", Action: "file-rename", FolderID: f.ID, FolderName: f.Name, URL: base + "/renommer"},
		{Title: []Segment{{Text: l.T("Duplicate this file")}}, Icon: "clip", Post: base + "/action", Vals: `{"op":"copy"}`},
	}
}

// folderRefine is what ⇥ writes in the field on a folder of the palette: the folder itself, the label, the followed (a state and not a
// folder), or nothing for what a search cannot be narrowed to (a book, a calendar, a share's folder for a source that searches its account
// alone).
func (s *Server) folderRefine(d mail.Folder) string {
	switch {
	case d.IsTag:
		return "étiquette:" + quoteTerm(d.Name) + " "
	case d.ID == "flag":
		return "est:suivi "
	case d.View != "" || !folderSearchID.MatchString(d.ID):
		return ""
	case d.Share && !s.offers(mail.UnofferedSharedSearch):
		return ""
	}
	return "inid:" + d.ID + " "
}
