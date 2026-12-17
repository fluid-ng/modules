package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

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
	Target        string // other location of a Panel link
	Refine        string // what ⇥ writes in the field

	FolderID, FolderName string // folder targeted by an action on folders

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
		http.Error(w, "requête trop longue", http.StatusRequestURITooLong)
		return
	}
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
	if mode == "carnets" {
		s.paletteAddressBooks(w, r, q)
		return
	}
	if mode == "joindre-fichiers" {
		s.paletteAttachFiles(w, r, q)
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
			detail := c.From + " · " + strings.Replace(s.whenLong(c.Date), ", ", " ", 1)
			if c.HasAtt {
				detail += " · pièce jointe"
			}
			if name := names[c.FolderID]; name != "" && c.FolderID != "2" {
				detail += " · " + name
			}
			v.Messages = append(v.Messages, Result{Title: highlight(c.Subject, q), Detail: detail, Avatar: c.Email,
				Link: s.prefix + "/d/" + c.FolderID + "/m/" + c.ID + "?r=" + url.QueryEscape(q), Initials: c.Initials, Refine: "de:" + c.Email + " "})
		}
		scope = s.actionsContextual(q, convs)
		v.Contacts = s.contactsPalette(ctx, q)
	}
	folderCurrent := r.URL.Query().Get("dossier")
	module := r.URL.Query().Get("module")
	actions := []Result{{Title: []Segment{{Text: "Nouveau message"}}, Link: s.prefix + "/nouveau", Icon: "pen", Keys: []string{"C"}, Panel: true}}
	// C creates what the module shows: it comes first, with its key.
	switch module {
	case "agenda":
		actions[0].Keys = nil
		actions = append([]Result{{Title: []Segment{{Text: "Nouvel événement"}}, Link: s.prefix + "/agenda/nouveau", Icon: "cal", Keys: []string{"C"}, Panel: true, Target: "#evenement-contenu"}}, actions...)
	case "taches":
		actions[0].Keys = nil
		actions = append([]Result{{Title: []Segment{{Text: "Nouvelle tâche"}}, Link: s.prefix + "/taches/l/" + mail.TaskList + "/nouvelle", Icon: "tache", Keys: []string{"C"}, Panel: true, Target: "#lecture"}}, actions...)
	case "fichiers":
		actions[0].Keys = nil
		actions = append([]Result{{Title: []Segment{{Text: "Déposer des fichiers"}}, Action: "fichiers-choisir", Icon: "up", Keys: []string{"C"}}}, actions...)
	case "contacts":
		actions[0].Keys = nil
		actions = append([]Result{{Title: []Segment{{Text: "Nouveau contact"}}, Link: s.prefix + "/contacts/c/" + mail.AddressBookContacts + "/nouveau", Icon: "user", Keys: []string{"C"}}}, actions...)
	}
	// With a conversation open, what can be done with it comes right after.
	if req := r.URL.Query(); req.Get("conv") != "" && req.Get("fil") != "" {
		actions = append(actions, s.actionsConversation(req.Get("fil"), req.Get("conv"), false, req.Get("nonlu") == "1")...)
	}
	actions = append(actions,
		Result{Title: []Segment{{Text: "Réglages"}}, Link: s.prefix + "/reglages", Icon: "gear"},
		Result{Title: []Segment{{Text: "Aide : recherche et raccourcis"}}, Link: s.prefix + "/reglages/aide", Icon: "search"},
		Result{Title: []Segment{{Text: "Afficher les messages non lus"}}, Link: s.prefix + "/recherche?q=est:nonlu", Icon: "search"},
		Result{Title: []Segment{{Text: "Afficher les messages avec pièces jointes"}}, Link: s.prefix + "/recherche?q=a:pj", Icon: "clip"},
		Result{Title: []Segment{{Text: "Basculer le thème clair ou sombre"}}, Action: "theme", Icon: "moon"},
		Result{Title: []Segment{{Text: "Créer un dossier"}}, Action: "dossier", Icon: "folder"},
		Result{Title: []Segment{{Text: "Voir les partages reçus"}}, Link: s.prefix + "/reglages/partages", Icon: "user"},
		Result{Title: []Segment{{Text: "Ouvrir l’agenda"}}, Link: s.prefix + "/agenda", Icon: "cal"},
		Result{Title: []Segment{{Text: "Ouvrir les contacts"}}, Link: s.prefix + "/contacts", Icon: "user"},
		Result{Title: []Segment{{Text: "Ouvrir les fichiers"}}, Link: s.prefix + "/fichiers", Icon: "fichiers"},
		Result{Title: []Segment{{Text: "Ouvrir les tâches"}}, Link: s.prefix + "/taches", Icon: "tache"})
	if _, err := strconv.Atoi(folderCurrent); err == nil && module == "" {
		actions = append(actions, Result{Title: []Segment{{Text: "Tout marquer comme lu"}}, Icon: "inbox", Post: s.prefix + "/d/" + folderCurrent + "/lu", Vals: "{}", WithoutTarget: true, Announcement: "Dossier marqué comme lu."})
	}
	for _, d := range folders {
		if d.ID == folderCurrent {
			actions = append(actions, actionsFolder(d)...)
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
		v.Search = []Result{s.searchEverywhere(q)}
	}
	for _, d := range folders {
		if q == "" || strings.Contains(mail.Fold(d.Name), mail.Fold(q)) {
			ic, keys, refine := d.Icon, keysFolder(d), "inid:"+d.ID+" "
			if d.IsTag {
				ic, refine = "tagicon", "étiquette:"+d.Name+" "
			}
			name := d.Name
			if d.IsTag {
				name = "Étiquette " + d.Name
			}
			v.Folders = append(v.Folders, Result{Title: highlight(name, q), Link: s.prefix + "/d/" + d.ID, Icon: ic, Color: d.Color,
				Keys: keys, Refine: refine})
		}
	}
	s.render(w, "palette", v)
}

func (s *Server) searchEverywhere(q string) Result {
	return Result{Title: []Segment{{Text: "Rechercher « " + q + " » partout"}},
		Link: s.prefix + "/recherche?q=" + url.QueryEscape(q), Icon: "search", Keys: []string{"↵"}}
}

// actionsConversation lists what can be done with a conversation, beyond the toolbar buttons: ⋯,
// right click on a row, or ⌘K when it is open. unread gives its state.
func (s *Server) actionsConversation(folder, conv string, list, unread bool) []Result {
	post := s.prefix + "/d/" + url.PathEscape(folder) + "/m/" + url.PathEscape(conv) + "/action"
	vals := func(a mail.Action) string {
		m := map[string]string{"op": string(a)}
		if list {
			m["liste"] = "1"
		}
		b, _ := json.Marshal(m)
		return string(b)
	}
	title, icon, op := "Marquer comme non lu", "nonlu", mail.Unread
	if unread {
		title, icon, op = "Marquer comme lu", "lu", mail.Read
	}
	spam := Result{Title: []Segment{{Text: "Marquer comme indésirable"}}, Icon: "junk", Post: post, Vals: vals(mail.Spam)}
	if folder == mail.FolderSpam {
		spam = Result{Title: []Segment{{Text: "Retirer des indésirables"}}, Icon: "inbox", Post: post, Vals: vals(mail.NotSpam)}
	}
	actions := []Result{
		{Title: []Segment{{Text: "Archiver"}}, Icon: "archive", Post: post, Vals: vals(mail.Archive), Keys: []string{"E"}},
		{Title: []Segment{{Text: "Supprimer"}}, Icon: "trash", Post: post, Vals: vals(mail.Trash), Keys: []string{"Suppr"}},
		{Title: []Segment{{Text: title}}, Icon: icon, Post: post, Vals: vals(op), Keys: []string{"U"}},
		spam,
		{Title: []Segment{{Text: "Déplacer…"}}, Icon: "folder", Action: "palette-deplacer", Keys: []string{"V"}},
		{Title: []Segment{{Text: "Étiqueter…"}}, Icon: "tagicon", Action: "palette-etiqueter", Keys: []string{"L"}},
	}
	if folder == mail.FolderTrashed {
		// Final, so it opens the confirmation instead of posting.
		actions[1] = Result{Title: []Segment{{Text: "Supprimer définitivement"}}, Icon: "trash",
			Action: "conversation-detruire", ConversationID: conv, ListOnly: list, Keys: []string{"Suppr"}}
	}
	// A selection has no single mail to take a task from.
	if !strings.Contains(conv, ",") {
		actions = append(actions, Result{Title: []Segment{{Text: "Créer une tâche"}}, Icon: "tache",
			Link: s.taskFromMailLink(folder, conv), Keys: []string{"T"}},
			Result{Title: []Segment{{Text: "Créer un filtre"}}, Icon: "list", Link: s.ruleFromMailLink(folder, conv)})
	}
	return actions
}

// actionsFolder lists what can be done with a folder. They open a dialog, client-side.
func actionsFolder(f mail.Folder) []Result {
	item := func(title, action, icon string) Result {
		name := f.Short
		if name == "" {
			name = f.Name
		}
		return Result{Title: []Segment{{Text: title}}, Action: action, Icon: icon, FolderID: f.ID, FolderName: name}
	}
	switch {
	case f.IsTag:
		return []Result{item("Renommer cette étiquette", "etiquette-renommer", "pen"),
			item("Supprimer cette étiquette", "etiquette-supprimer", "trash")}
	case f.Link:
		return []Result{item("Retirer de ma liste", "dossier-retirer", "close")}
	case f.Share:
		return nil
	case f.Icon == "trash":
		return []Result{item("Vider la corbeille", "dossier-vider", "trash")}
	case f.Icon == "junk":
		return []Result{item("Vider les indésirables", "dossier-vider", "trash")}
	case f.Icon != "folder":
		if shareable(f) {
			if f.View != "" {
				return []Result{item("Partager…", "dossier-partager", "user")}
			}
			return []Result{item("Partager ce dossier…", "dossier-partager", "user")}
		}
		return nil
	case f.Trash:
		name := map[string]string{"contact": "ce carnet", "appointment": "cet agenda", "task": "cette liste"}[f.View]
		if name == "" {
			name = "ce dossier"
		}
		return []Result{item("Restaurer "+name, "dossier-restaurer", "folder"),
			item("Supprimer "+name+" définitivement", "dossier-detruire", "trash")}
	}
	if f.View != "" {
		return []Result{item("Renommer", "dossier-renommer", "pen"), item("Partager…", "dossier-partager", "user"),
			item("Supprimer", "dossier-jeter", "trash")}
	}
	return []Result{item("Renommer ce dossier", "dossier-renommer", "pen"),
		item("Créer un sous-dossier", "dossier-sous", "folder"),
		item("Partager ce dossier…", "dossier-partager", "user"),
		item("Supprimer ce dossier", "dossier-supprimer", "trash")}
}

// paletteFolder offers the actions on a sidebar folder.
func (s *Server) paletteFolder(w http.ResponseWriter, r *http.Request, q string) {
	v := PaletteView{Query: q, TitleSection: "Dossier"}
	d, err := s.findFolder(r.Context(), r.URL.Query().Get("dossier"))
	switch {
	case errors.Is(err, mail.ErrNotFound):
	case err != nil:
		s.failure(w, r, err)
		return
	default:
		v.TitleSection = d.Name
		for _, a := range actionsFolder(d) {
			if q == "" || strings.Contains(mail.Fold(a.Title[0].Text), mail.Fold(q)) {
				a.Title = highlight(a.Title[0].Text, q)
				v.Choice = append(v.Choice, a)
			}
		}
	}
	s.render(w, "palette", v)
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
		out[i] = Result{Title: highlight(f.Name, q), Detail: mail.Size(f.Size) + " · " + s.whenLong(f.Modified), Icon: "fichiers",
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
	v := PaletteView{Query: q, TitleSection: "Joindre", Empty: "Aucun fichier ne correspond."}
	for _, f := range files {
		v.Choice = append(v.Choice, Result{Title: highlight(f.Name, q), Detail: mail.Size(f.Size), Icon: "fichiers",
			Action: "joindre-fichier", FolderID: f.ID, FolderName: f.Name})
	}
	s.render(w, "palette", v)
}

// paletteFoldersFiles offers the folders where a file can be filed.
func (s *Server) paletteFoldersFiles(w http.ResponseWriter, r *http.Request, q string) {
	folders, err := s.store.FoldersFiles(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	v := PaletteView{Query: q, TitleSection: "Déplacer vers"}
	address, from := r.URL.Query().Get("adresse"), r.URL.Query().Get("dossier")
	if !strings.HasPrefix(address, s.prefix+"/fichiers/") {
		http.Error(w, "fichier manquant", http.StatusBadRequest)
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
	s.render(w, "palette", v)
}

// paletteAddressBooks offers the notebooks where a card can be filed.
func (s *Server) paletteLists(w http.ResponseWriter, r *http.Request, q string) {
	lists, err := s.store.ListsTasks(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	v := PaletteView{Query: q, TitleSection: "Déplacer vers"}
	address, from := r.URL.Query().Get("adresse"), r.URL.Query().Get("dossier")
	if !strings.HasPrefix(address, s.prefix+"/taches/") {
		http.Error(w, "tâche manquante", http.StatusBadRequest)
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
	s.render(w, "palette", v)
}

func (s *Server) paletteAddressBooks(w http.ResponseWriter, r *http.Request, q string) {
	addressBooks, err := s.store.AddressBooks(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	v := PaletteView{Query: q, TitleSection: "Déplacer vers"}
	address, from := r.URL.Query().Get("adresse"), r.URL.Query().Get("dossier")
	if !strings.HasPrefix(address, s.prefix+"/contacts/") {
		http.Error(w, "fiche manquante", http.StatusBadRequest)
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
	s.render(w, "palette", v)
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
func (s *Server) actionsContextual(q string, convs []mail.Conversation) []Result {
	var out []Result
	if !strings.Contains(q, "a:pj") {
		out = append(out, Result{Title: []Segment{{Text: "Ne montrer que les messages avec pièces jointes"}}, Icon: "clip", Note: "filtre",
			Link: s.prefix + "/recherche?q=" + url.QueryEscape(q+" a:pj")})
	}
	if len(convs) == 0 || convs[0].Email == "" {
		return out
	}
	c := convs[0]
	name, _, _ := strings.Cut(c.From, ",")
	out = append(out, Result{Title: []Segment{{Text: "Nouveau message à " + name}}, Icon: "pen", Keys: []string{"C"}, Panel: true,
		Link: s.prefix + "/nouveau?a=" + url.QueryEscape(c.Email+"|"+name)})
	if len(c.Tags) > 0 {
		tag := c.Tags[0].Name
		out = append(out, Result{Title: []Segment{{Text: "Créer une règle : étiqueter « " + tag + " » les messages de " + name}}, Icon: "tagicon",
			Post: s.prefix + "/regle", Vals: valsRule(c.Email, tag), Announcement: "Règle créée.", WithoutTarget: true})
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
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	email, tag := strings.TrimSpace(r.FormValue("email")), strings.TrimSpace(r.FormValue("tag"))
	if email == "" || tag == "" {
		http.Error(w, "expéditeur ou étiquette manquant", http.StatusBadRequest)
		return
	}
	name := "Étiqueter " + tag + " : " + email
	rules, err := s.store.Rules(r.Context(), mail.Incoming)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if slices.ContainsFunc(rules, func(e mail.Rule) bool { return e.Name == name }) {
		s.refuse(w, r, "Cette règle existe déjà.")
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
		s.log.Warn("contacts de la palette", "err", err)
		return nil
	}
	out := make([]Result, 0, len(l))
	for _, c := range l {
		out = append(out, Result{Title: highlight(c.Label(), q), Detail: c.Email(), Initials: c.Initials(), Avatar: c.Email(), Icon: "user",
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
	v := PaletteView{Query: q, TitleSection: "Aller à l’étiquette"}
	for _, d := range folders {
		if d.IsTag && (q == "" || strings.Contains(mail.Fold(d.Name), mail.Fold(q))) {
			v.Choice = append(v.Choice, Result{Title: highlight(d.Name, q), Color: d.Color, Link: s.prefix + "/d/" + d.ID})
		}
	}
	s.render(w, "palette", v)
}

// paletteConversation reuses the palette to choose the target of an action on the open
// conversation: a single list to know, entirely by keyboard.
func (s *Server) paletteConversation(w http.ResponseWriter, r *http.Request, mode, q string) {
	ctx := r.Context()
	req := r.URL.Query()
	folder, conv := req.Get("dossier"), req.Get("conv")
	if folder == "" || conv == "" {
		http.Error(w, "conversation manquante", http.StatusBadRequest)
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
		v.TitleSection = "Étiqueter"
		set := strings.Split(req.Get("tag"), ",")
		exists := false
		for _, d := range folders {
			if !d.IsTag {
				continue
			}
			exists = exists || strings.EqualFold(d.Name, q)
			if !retained(d.Name) {
				continue
			}
			if slices.Contains(set, d.Name) {
				v.Choice = append(v.Choice, Result{Title: []Segment{{Text: "Retirer « " + d.Name + " »"}}, Color: d.Color,
					Post: post, Vals: valsJSON(string(mail.RemoveTag), d.Name)})
				continue
			}
			v.Choice = append(v.Choice, Result{Title: highlight(d.Name, q), Color: d.Color,
				Post: post, Vals: valsJSON(string(mail.ApplyTag), d.Name)})
		}
		// For a selection, nothing changes before the eyes: we say so.
		if list {
			for i := range v.Choice {
				v.Choice[i].Announcement = "Étiquettes mises à jour."
			}
		}
		// An unknown name is created on the spot: it is the shortest path to a label.
		if q != "" && !exists {
			// A refused name is reported right away: confirming would close the palette and lose
			// the input.
			if _, pattern := nameTag(q); pattern != "" {
				v.Empty = pattern
			} else {
				create := map[string]string{"op": string(mail.ApplyTag), "cible": q, "creer": "1"}
				if list {
					create["liste"] = "1"
				}
				vals, _ := json.Marshal(create)
				v.Choice = append(v.Choice, Result{Title: []Segment{{Text: "Créer l’étiquette « " + q + " »"}}, Icon: "tagicon", Post: post, Vals: string(vals)})
			}
		}
		if q == "" && len(v.Choice) == 0 {
			v.Empty = "Aucune étiquette pour l’instant. Tapez un nom pour en créer une."
		}
	case "deplacer":
		v.TitleSection = "Déplacer vers"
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
		v.TitleSection = "Cette conversation"
		for _, a := range s.actionsConversation(folder, conv, list, req.Get("nonlu") == "1") {
			if retained(a.Title[0].Text) {
				a.Title = highlight(a.Title[0].Text, q)
				v.Choice = append(v.Choice, a)
			}
		}
		// No action answers what was typed: it is a search.
		if q != "" && len(v.Choice) == 0 {
			v.Choice = []Result{s.searchEverywhere(q)}
		}
	}
	s.render(w, "palette", v)
}

// titleSearch names a search. The views offered by the palette have a real title: it is an operator
// one would type, not what one is looking at.
func titleSearch(q string) string {
	switch q {
	case "est:nonlu":
		return "Messages non lus"
	case "a:pj":
		return "Messages avec pièces jointes"
	}
	return "Recherche : " + q
}

// search renders the whole page with the results of a query.
func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	v := s.view(w, r)
	v.Folder, v.Query = mail.Folder{ID: "recherche", Name: titleSearch(q)}, q
	var err error
	if v.Folders, err = s.store.Folders(ctx); err != nil {
		s.failure(w, r, err)
		return
	}
	if v.List, err = s.store.Search(ctx, q, 100); err != nil {
		s.failure(w, r, err)
		return
	}
	s.loadInfo(ctx, &v)
	s.render(w, "page", v)
}
