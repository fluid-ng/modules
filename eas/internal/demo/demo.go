// Package demo provides a fictitious account, to work on the interface without a Zimbra server.
package demo

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Store is an in-memory demonstration account. Actions modify it: a mutex protects it,
// since the HTTP server handles several requests at once.
type Store struct {
	mu             sync.Mutex
	Rules_         []mail.Rule
	outgoingRules  []mail.Rule
	trustedSenders []string
	personas       []mail.Persona
	signatures     []mail.Signature
	absence        mail.Absence
	folders        []mail.Folder            // personal folders, in sidebar order
	parents        map[string]string        // parent of each personal folder, "" at the root
	tags           []mail.Folder            // account labels
	access         map[string][]mail.Access // who sees each folder of the account
	received       []mail.ShareReceived     // what the other accounts share
	files          []fileDemo
	depots         map[string]upload
	contacts       []mail.Contact
	tasks          []mail.Task

	events     []mail.Event
	exceptions map[string]mail.Event // modified occurrences of a series
	cancelled  map[string]bool       // deleted occurrences of a series
	loc        *time.Location
	convs      []mail.Thread // each conversation with all its messages, in full
	next       int           // to number what is created
}

// letter is an HTML message deliberately booby-trapped (script, event handler, javascript:
// link, remote image): it serves to show and test the sanitization.
const letter = `<html><head><style>body{background:#fff}</style><script>alert('piège')</script></head>
<body><table width="100%" style="font-family: Georgia, serif; color: #1f2937">
<tr><td style="padding: 16px; background-color: #eef2ff"><h1 style="margin: 0; font-size: 22px">Lettre d’information — novembre</h1></td></tr>
<tr><td style="padding: 16px">
<p>Bonjour,</p>
<p>Au programme ce mois-ci : la <b>nouvelle convention</b> de remplacement, le calendrier des formations et le bilan de l’assemblée générale.</p>
<p><img src="https://images.exemple.fr/bandeau.jpg" alt="Bandeau de la lettre" width="560" onerror="alert(1)"></p>
<p><img src="cid:logo@exemple" alt="Logo de la fédération" width="160"></p>
<p><a href="https://www.exemple.fr/lettre/novembre">Lire la lettre en ligne</a> · <a href="javascript:alert(2)">Se désinscrire</a></p>
</td></tr></table></body></html>`

// New builds the demonstration account, dated relative to now.
func New(now time.Time) *Store {
	j := func(d, h, m int) time.Time {
		y, mo, da := now.Date()
		return time.Date(y, mo, da-d, h, m, 0, 0, now.Location())
	}
	c := func(id, from, email, ini, subj, snip string, t time.Time) mail.Conversation {
		return mail.Conversation{ID: id, FolderID: "2", From: from, Email: email, Initials: ini, Subject: subj, Snippet: snip, Date: t}
	}
	// single makes a single-message thread, which takes over the conversation header.
	single := func(c mail.Conversation, m mail.Message) mail.Thread {
		m.ID, m.FolderID, m.From, m.Email, m.Initials, m.Snippet, m.Date = c.ID, c.FolderID, c.From, c.Email, c.Initials, c.Snippet, c.Date
		return mail.Thread{Conversation: c, Messages: []mail.Message{m}}
	}
	me := func(id, snip string, t time.Time) mail.Message {
		return mail.Message{ID: id, FolderID: "5", From: "Camille Bernard", Email: "camille.bernard@exemple.fr", Initials: "CB", Snippet: snip, Date: t, ReplyTo: meDemo}
	}
	m := []mail.Thread{
		single(c("1", "Claire Martin", "claire.martin@exemple.fr", "CM", "Planning des remplacements — semaine 46",
			"Bonjour à tous, voici le planning consolidé pour la semaine prochaine.", j(0, 9, 42)), mail.Message{
			To: "moi, équipe planning",
			Paragraphs: []string{"Bonjour à tous,",
				"Voici le planning consolidé des remplacements pour la semaine 46. Trois exploitations restent à couvrir le jeudi : merci de me signaler vos disponibilités avant mercredi midi.",
				"Les modifications de dernière minute passent toujours par moi, pour que tout le monde voie la même version.",
				"Bonne journée,\nClaire"},
			Attachments: []mail.Attachment{{Name: "planning-s46.xlsx", Size: "84 Ko", Ext: "XLS", Part: "2", Type: "application/vnd.ms-excel"}}}),
		single(c("2", "Comptabilité", "compta@exemple.fr", "CO", "Facture d’octobre à valider",
			"Peux-tu valider la facture n° 2026-1031 avant vendredi ?", j(0, 9, 15)), mail.Message{
			To:          "moi",
			Paragraphs:  []string{"Bonjour,", "Peux-tu valider la facture n° 2026-1031 avant vendredi ? Le détail des prestations est en pièce jointe.", "Merci !"},
			Attachments: []mail.Attachment{{Name: "facture-2026-1031.pdf", Size: "212 Ko", Ext: "PDF", Part: "2", Type: "application/pdf"}}}),
		{Conversation: c("3", "Julien Roux, Sarah Benali", "julien.roux@exemple.fr", "JR", "Formation sécurité au travail",
			"Ça me va pour jeudi 14 h, je réserve la salle.", j(0, 8, 58)),
			Messages: []mail.Message{
				{ID: "31", FolderID: "2", From: "Sarah Benali", Email: "sarah.benali@exemple.fr", Initials: "SB",
					Snippet: "Il faut caler la formation sécurité des nouveaux arrivants.", Date: j(1, 17, 5),
					To: "moi, Julien Roux", Cc: "ressources humaines",
					Paragraphs: []string{"Bonjour,", "Il faut caler la formation sécurité des nouveaux arrivants avant la fin du mois. Vous seriez disponibles quand ?"}},
				func() mail.Message {
					r := me("32", "Jeudi après-midi me conviendrait, à partir de 14 h.", j(1, 17, 40))
					r.To, r.Paragraphs = "Sarah Benali, Julien Roux", []string{"Jeudi après-midi me conviendrait, à partir de 14 h."}
					return r
				}(),
				{ID: "33", FolderID: "2", From: "Julien Roux", Email: "julien.roux@exemple.fr", Initials: "JR",
					Snippet: "Ça me va pour jeudi 14 h, je réserve la salle.", Date: j(0, 8, 58),
					To:         "moi, Sarah Benali",
					Paragraphs: []string{"Ça me va pour jeudi 14 h, je réserve la salle du premier étage.", "Sarah, tu peux prévenir les nouveaux arrivants ?"},
					Quoted:     []string{"Le 4 novembre à 17:40, Camille Bernard a écrit :\n> Jeudi après-midi me conviendrait, à partir de 14 h."}},
			}},
		single(c("7", "Fédération régionale", "lettre@exemple.fr", "FR", "Lettre d’information — novembre",
			"Au programme : la nouvelle convention, les formations et le bilan de l’AG.", j(0, 7, 30)), mail.Message{
			To: "moi", HTML: letter, Inline: map[string]string{"logo@exemple": "3"}}),
		{Conversation: c("4", "Marc Lefèvre", "marc.lefevre@exemple.fr", "ML", "Contrat de prestation",
			"J’ai intégré tes remarques sur l’article 7, dis-moi si ça te va.", j(1, 16, 30)),
			Messages: []mail.Message{
				func() mail.Message {
					r := me("41", "Quelques remarques sur l’article 7 : durée et préavis.", j(2, 10, 12))
					r.To, r.Paragraphs = "Marc Lefèvre", []string{"Bonjour Marc,", "Quelques remarques sur l’article 7 : la durée me paraît courte, et le préavis devrait être de trois mois."}
					return r
				}(),
				{ID: "42", FolderID: "2", From: "Marc Lefèvre", Email: "marc.lefevre@exemple.fr", Initials: "ML",
					Snippet: "J’ai intégré tes remarques sur l’article 7, dis-moi si ça te va.", Date: j(1, 16, 30),
					To:          "moi",
					Paragraphs:  []string{"J’ai intégré tes remarques sur l’article 7 (durée et préavis). Le reste est inchangé.", "Dis-moi si ça te va, je l’envoie ensuite pour signature."},
					Attachments: []mail.Attachment{{Name: "contrat-prestation-v2.docx", Size: "58 Ko", Ext: "DOC", Part: "2", Type: "application/msword"}}},
			}},
		single(c("5", "Agenda", "agenda@exemple.fr", "AG", "Rappel : comité de direction, lundi 10 h",
			"Salle du conseil — ordre du jour joint à l’invitation.", j(3, 8, 0)), mail.Message{
			To: "moi", Paragraphs: []string{"Rappel : comité de direction lundi à 10 h, salle du conseil."}}),
		single(c("6", "Nadia Ferreira", "nadia.ferreira@exemple.fr", "NF", "Photos de l’événement",
			"Le lien vers l’album partagé est dans le message.", j(4, 11, 20)), mail.Message{
			To: "tous", Paragraphs: []string{"Merci à tous pour samedi ! Le lien vers l’album partagé est dans ce message."},
			Attachments: []mail.Attachment{{Name: "photo-groupe.png", Size: "12 Ko", Ext: "IMG", Part: "2", Type: "image/png"}}}),
	}
	m[0].Unread, m[0].HasAtt, m[0].Tags = true, true, []mail.Tag{{Name: "Planning", Color: "bleu"}}
	m[1].Unread, m[1].HasAtt, m[1].Flagged, m[1].Tags = true, true, true, []mail.Tag{{Name: "Finance", Color: "orange"}}
	m[2].Tags = []mail.Tag{{Name: "RH", Color: "sarcelle"}}
	m[3].Unread = true
	m[4].HasAtt = true
	m[6].HasAtt = true
	for i := range m {
		m[i].Count = len(m[i].Messages)
		m[i].Messages[len(m[i].Messages)-1].Unread = m[i].Unread
		for j := range m[i].Messages {
			x := &m[i].Messages[j]
			x.Subject = m[i].Subject
			if x.ReplyTo.Email == "" {
				x.ReplyTo = mail.Address{Name: x.From, Email: x.Email}
			}
			x.ListTo = []mail.Address{meDemo}
		}
	}
	evs := eventsDemo(now, meDemo)
	m = append(m, invitationDemo(evs))
	received := receivedDemo()
	m = append(m, noticeShareDemo(now, &received[3]))
	return &Store{convs: m, events: evs, loc: now.Location(), next: 1000, Rules_: rulesDemo(), personas: demoPersonas(), signatures: demoSignatures("<p>Camille Bernard<br>Service de remplacement</p>"),
		folders: append(append([]mail.Folder{{ID: "257", Name: "Projets", Short: "Projets", Path: "/Projets", Icon: "folder"}}, calendarsDemo()...), append(listsDemo(), foldersFilesDemo()...)...), parents: map[string]string{"257": "", "10": "", "258": "", "16": "", "280": "16", "281": "16"}, received: received, files: filesDemo(now), depots: map[string]upload{}, contacts: contactsDemo(), tasks: tasksDemo(now), tags: []mail.Folder{
			{ID: "t-planning", Name: "Planning", Icon: "tag", Color: "bleu", IsTag: true},
			{ID: "t-finance", Name: "Finance", Icon: "tag", Color: "orange", IsTag: true},
			{ID: "t-rh", Name: "RH", Icon: "tag", Color: "sarcelle", IsTag: true},
		}}
}

var meDemo = mail.Address{Name: "Camille Bernard", Email: "camille.bernard@exemple.fr"}

var addressBook = []mail.Address{
	{Name: "Claire Martin", Email: "claire.martin@exemple.fr"},
	{Name: "Julien Roux", Email: "julien.roux@exemple.fr"},
	{Name: "Sarah Benali", Email: "sarah.benali@exemple.fr"},
	{Name: "Marc Lefèvre", Email: "marc.lefevre@exemple.fr"},
	{Name: "Comptabilité", Email: "compta@exemple.fr"},
	{Name: "Équipe planning", Email: "planning@exemple.fr", Group: true},
	{Name: "Équipe direction", Email: "direction@exemple.fr", Group: true},
}

func (s *Store) newID() string {
	s.next++
	return strconv.Itoa(s.next)
}

// messageOf turns a draft into a message of the account.
func messageOf(id, folder string, r *mail.Compose, when time.Time) mail.Message {
	names := make([]string, 0, len(r.To))
	for _, a := range r.To {
		names = append(names, a.Label())
	}
	body, _ := mail.Split(r.Text)
	excerpt := r.Text
	if len(body) > 0 {
		excerpt = body[0]
	}
	from := meDemo
	if r.From != nil {
		from = mail.Address{Name: r.From.Name, Email: r.From.Email}
	}
	return mail.Message{ID: id, FolderID: folder, Subject: r.Subject, From: from.Name, Email: from.Email, Initials: from.Initials(),
		Snippet: excerpt, Date: when, Draft: folder == "6", To: strings.Join(names, ", "), ReplyTo: meDemo,
		ListTo: r.To, ListCc: r.Cc, HTML: r.HTML}
}

// Save stores a draft in its folder, like a one-message conversation.
func (s *Store) Save(_ context.Context, r *mail.Compose) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	id := r.ID
	if id == "" {
		id = s.newID()
	}
	m := messageOf(id, "6", r, now)
	f := mail.Thread{Conversation: mail.Conversation{ID: id, FolderID: "6", From: "Brouillon", Email: meDemo.Email, Initials: meDemo.Initials(),
		Subject: r.Subject, Snippet: m.Snippet, Date: now, Count: 1}, Messages: []mail.Message{m}}
	if f.Subject == "" {
		f.Subject = "(sans objet)"
	}
	if i := s.index(id); i >= 0 {
		s.convs[i] = f
	} else {
		s.convs = append([]mail.Thread{f}, s.convs...)
	}
	return id, nil
}

// Send stores the message in its thread if it replies to a known message, otherwise in sent.
// The demo writes to no one.
func (s *Store) Send(_ context.Context, r *mail.Compose) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.index(r.ID); i >= 0 {
		s.convs = slices.Delete(s.convs, i, i+1)
	}
	m := messageOf(s.newID(), "5", r, time.Now())
	for i := range s.convs {
		for _, x := range s.convs[i].Messages {
			if x.ID == r.Origin && r.ReplyType == "r" {
				s.convs[i].Messages = append(s.convs[i].Messages, m)
				s.convs[i].Count = len(s.convs[i].Messages)
				s.convs[i].Date, s.convs[i].Snippet = m.Date, m.Snippet
				return nil
			}
		}
	}
	id := s.newID()
	s.convs = append([]mail.Thread{{Conversation: mail.Conversation{ID: id, FolderID: "5", From: m.To, Email: meDemo.Email, Initials: meDemo.Initials(),
		Subject: r.Subject, Snippet: m.Snippet, Date: m.Date, Count: 1}, Messages: []mail.Message{m}}}, s.convs...)
	return nil
}

// Abandon discards a draft.
func (s *Store) Abandon(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.index(id); i >= 0 {
		s.convs[i].FolderID = "3"
	}
	return nil
}

// TrashMessage moves a message to the trash. Alone in its conversation, it takes it along.
func (s *Store) TrashMessage(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.convs {
		for j := range s.convs[i].Messages {
			if s.convs[i].Messages[j].ID != id {
				continue
			}
			if len(s.convs[i].Messages) == 1 {
				s.convs[i].FolderID = "3"
				s.convs[i].Messages[j].Share = nil // in the trash, a notice no longer offers anything
			} else {
				s.convs[i].Messages = slices.Delete(s.convs[i].Messages, j, j+1)
			}
			return nil
		}
	}
	return mail.ErrNotFound
}

// Contacts completes from the fictitious address book.
func (s *Store) Contacts(_ context.Context, start string) ([]mail.Address, error) {
	var out []mail.Address
	d := mail.Fold(start)
	for _, a := range addressBook {
		if strings.Contains(mail.Fold(a.Name+" "+a.Email), d) {
			out = append(out, a)
		}
	}
	return out, nil
}

// Upload reads the file and forgets it.
func (s *Store) Upload(_ context.Context, name, typeMIME string, body io.Reader) (string, error) {
	read, err := io.ReadAll(body)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(read) > sizeMaxUpload {
		return "", mail.ErrTooLarge
	}
	aid := "depot-" + s.newID()
	s.depots[aid] = upload{name, typeMIME, read}
	return aid, nil
}

// WaitForChange never reports anything: nobody else writes to a demo account.
func (s *Store) WaitForChange(ctx context.Context, _ *mail.WaitState) (bool, error) {
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-time.After(30 * time.Second):
		return false, nil
	}
}

// Identity describes the fictitious account.
func (s *Store) Identity(context.Context) (mail.Identity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return mail.Identity{Name: meDemo.Name, Email: meDemo.Email, Account: meDemo.Email, Signature: s.ownSignature()}, nil
}

// Absence reads the automatic reply.
func (s *Store) Absence(context.Context) (mail.Absence, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.absence, nil
}

// WriteAbsence modifies it.
func (s *Store) WriteAbsence(_ context.Context, a mail.Absence) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.absence = a
	return nil
}

// CreateFolder adds a folder to the fictitious account.
func (s *Store) CreateFolder(_ context.Context, name, parent, view string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nameTaken(name, parent, "") {
		return mail.ErrExistsAlready
	}
	f := mail.Folder{ID: s.newID(), Name: name, Short: name, Icon: "folder", View: view}
	i := len(s.folders)
	if p := s.position(parent); p >= 0 {
		f.Depth, f.Trash, i = s.folders[p].Depth+1, s.folders[p].Trash, p+1
	}
	s.parents[f.ID] = parent
	s.folders = slices.Insert(s.folders, i, f)
	return nil
}

func (s *Store) position(id string) int {
	return slices.IndexFunc(s.folders, func(f mail.Folder) bool { return f.ID == id })
}

// nameTaken says whether a folder other than sauf has this name at the same level. Zimbra ignores
// case.
func (s *Store) nameTaken(name, parent, except string) bool {
	return slices.ContainsFunc(s.folders, func(f mail.Folder) bool {
		return f.ID != except && s.parents[f.ID] == parent && strings.EqualFold(f.Short, name)
	})
}

// family returns a folder and everything it contains.
func (s *Store) family(id string) []string {
	out := []string{id}
	for i := 0; i < len(out); i++ {
		for _, f := range s.folders {
			if s.parents[f.ID] == out[i] {
				out = append(out, f.ID)
			}
		}
	}
	return out
}

// RenameFolder changes a folder's name.
func (s *Store) RenameFolder(_ context.Context, id, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.position(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	if s.nameTaken(name, s.parents[id], id) {
		return mail.ErrExistsAlready
	}
	s.folders[i].Short = name
	if s.parents[id] == "3" {
		s.folders[i].Name = "Corbeille / " + name
	} else {
		s.folders[i].Name = name
	}
	return nil
}

// ActFolder applies an action to the whole folder.
func (s *Store) ActFolder(_ context.Context, id string, op mail.OpFolder) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if op == mail.FolderEmpty {
		for _, f := range slices.Clone(s.folders) {
			if id == "3" && s.parents[f.ID] == "3" {
				s.destroy(f.ID)
			}
		}
		s.convs = slices.DeleteFunc(s.convs, func(c mail.Thread) bool { return c.FolderID == id })
		return nil
	}
	i := s.position(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	switch op {
	case mail.FolderRemove:
		s.removeShare(id)
	case mail.FolderDestroy:
		s.destroy(id)
	case mail.FolderTrash, mail.FolderRestore, mail.RestoreToFiles:
		in := op == mail.FolderTrash
		parent, name := "", s.folders[i].Short
		depth := 0
		if op == mail.RestoreToFiles {
			parent, depth = mail.FolderFiles, 1
		}
		if in {
			parent, name = "3", "Corbeille / "+name
		}
		if s.nameTaken(s.folders[i].Short, parent, id) {
			return mail.ErrExistsAlready
		}
		gap := s.folders[i].Depth
		for _, m := range s.family(id) {
			j := s.position(m)
			s.folders[j].Trash = in
			s.folders[j].Depth += depth - gap
		}
		s.parents[id], s.folders[i].Name = parent, name
	default:
		return mail.ErrNotFound
	}
	return nil
}

// destroy removes a folder, what it contains and its messages.
func (s *Store) destroy(id string) {
	family := s.family(id)
	s.folders = slices.DeleteFunc(s.folders, func(f mail.Folder) bool { return slices.Contains(family, f.ID) })
	s.convs = slices.DeleteFunc(s.convs, func(c mail.Thread) bool { return slices.Contains(family, c.FolderID) })
}

// MarkRead marks a folder as read.
func (s *Store) MarkRead(_ context.Context, folder string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.convs {
		if s.convs[i].FolderID == folder {
			s.convs[i].Unread = false
			for j := range s.convs[i].Messages {
				s.convs[i].Messages[j].Unread = false
			}
		}
	}
	return nil
}

// Original builds a message source.
func (s *Store) Original(ctx context.Context, msg string) (*mail.AttachmentBlob, error) {
	m, err := s.Message(ctx, msg)
	if err != nil {
		return nil, err
	}
	rawSource := "From: " + m.From + " <" + m.Email + ">\r\nSubject: " + m.Subject + "\r\n\r\n" + strings.Join(m.Paragraphs, "\r\n\r\n")
	return &mail.AttachmentBlob{Name: "message-" + msg + ".eml", Type: "message/rfc822", Body: io.NopCloser(strings.NewReader(rawSource))}, nil
}

// Me returns the fictitious account's address, for the bar.
func (s *Store) Me() string { return "camille.bernard@exemple.fr" }

// Folders returns the account's folders and labels, counters up to date.
func (s *Store) Folders(context.Context) ([]mail.Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	unreadCounts := map[string]int{}
	for _, c := range s.convs {
		if c.Unread {
			unreadCounts[c.FolderID]++
			if c.Flagged {
				unreadCounts["flag"]++
			}
		}
	}
	out := []mail.Folder{
		{ID: "2", Name: "Boîte de réception", Path: "/Inbox", Icon: "inbox", Unread: unreadCounts["2"]},
		{ID: "flag", Name: "Suivis", Icon: "flag", Unread: unreadCounts["flag"]},
		{ID: "6", Name: "Brouillons", Icon: "draft"},
		{ID: "5", Name: "Envoyés", Icon: "sent"},
		{ID: "archive", Name: "Archives", Path: "/Archives", Icon: "archive", Unread: unreadCounts["archive"]},
		{ID: "4", Name: "Indésirables", Icon: "junk", Unread: unreadCounts["4"]},
		{ID: "3", Name: "Corbeille", Icon: "trash", Unread: unreadCounts["3"]},
	}
	for _, d := range s.folders {
		if d.View == "" {
			out = append(out, d)
		}
	}
	return append(out, s.tags...), nil
}

// hasTag says whether a conversation carries the label of this folded name.
func hasTag(c mail.Conversation, folded string) bool {
	return slices.ContainsFunc(c.Tags, func(t mail.Tag) bool { return mail.Fold(t.Name) == folded })
}

func (s *Store) indexTag(id string) int {
	return slices.IndexFunc(s.tags, func(t mail.Folder) bool { return t.ID == id })
}

// CreateTag adds a label to the account.
func (s *Store) CreateTag(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nameTagTaken(name, "") {
		return mail.ErrExistsAlready
	}
	tints := []string{"violet", "rose", "bleu", "orange", "sarcelle"}
	s.tags = append(s.tags, mail.Folder{ID: "t-" + mail.Fold(name), Name: name, Icon: "tag", Color: tints[len(s.tags)%len(tints)], IsTag: true})
	return nil
}

func (s *Store) nameTagTaken(name, except string) bool {
	return slices.ContainsFunc(s.tags, func(t mail.Folder) bool { return t.ID != except && strings.EqualFold(t.Name, name) })
}

// RenameTag changes a label's name, down to its conversations.
func (s *Store) RenameTag(_ context.Context, id, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexTag(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	if s.nameTagTaken(name, id) {
		return mail.ErrExistsAlready
	}
	old := s.tags[i].Name
	s.tags[i].ID, s.tags[i].Name = "t-"+mail.Fold(name), name
	for c := range s.convs {
		for t := range s.convs[c].Tags {
			if s.convs[c].Tags[t].Name == old {
				s.convs[c].Tags[t].Name = name
			}
		}
	}
	return nil
}

// DeleteTag removes a label from the account and from its conversations.
func (s *Store) DeleteTag(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexTag(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	name := s.tags[i].Name
	s.tags = slices.Delete(s.tags, i, i+1)
	for c := range s.convs {
		s.convs[c].Tags = slices.DeleteFunc(s.convs[c].Tags, func(t mail.Tag) bool { return t.Name == name })
	}
	return nil
}

// List returns a folder's conversations, most recent first.
func (s *Store) List(_ context.Context, folderID string, f mail.Filter, offset, limit int) ([]mail.Conversation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []mail.Conversation
	for _, c := range s.convs {
		inside := c.FolderID == folderID
		if strings.HasPrefix(folderID, "t-") {
			inside = hasTag(c.Conversation, strings.TrimPrefix(folderID, "t-"))
		}
		if folderID == "flag" {
			inside = c.Flagged && c.FolderID != "3"
		}
		if inside && (f != mail.UnreadOnly || c.Unread) && (f != mail.WithAttachment || c.HasAtt) {
			out = append(out, c.Conversation)
		}
	}
	if offset >= len(out) {
		return nil, nil
	}
	return out[offset:min(len(out), offset+limit)], nil
}

// Thread opens a conversation: as with Zimbra, only the messages to open right away arrive
// in full.
func (s *Store) Thread(_ context.Context, id, _ string) (*mail.Thread, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	if i < 0 {
		return nil, mail.ErrNotFound
	}
	f := s.convs[i]
	f.Messages = slices.Clone(f.Messages)
	opened := mail.ToUnfold(f.Messages)
	for j := range f.Messages {
		m := &f.Messages[j]
		if slices.Contains(opened, j) {
			m.Charge = true
		} else {
			m.To, m.Cc, m.Paragraphs, m.HTML, m.Attachments = "", "", nil, "", nil
		}
	}
	return &f, nil
}

// Message loads a message, whatever its conversation.
func (s *Store) Message(_ context.Context, id string) (*mail.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.convs {
		for _, m := range s.convs[i].Messages {
			if m.ID == id {
				m.Charge = true
				return &m, nil
			}
		}
	}
	return nil, mail.ErrNotFound
}

// Act applies an action, as ConvAction would, to one or more conversations.
func (s *Store) Act(_ context.Context, ids string, a mail.Action, target string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range strings.Split(ids, ",") {
		i := s.index(id)
		if i < 0 {
			return mail.ErrNotFound
		}
		c := &s.convs[i]
		if s.rightRefused(c.FolderID) {
			return mail.ErrRefused
		}
		switch a {
		case mail.Read:
			c.Unread = false
			for j := range c.Messages {
				c.Messages[j].Unread = false
			}
		case mail.Unread:
			c.Unread = true
			c.Messages[len(c.Messages)-1].Unread = true
		case mail.Flag:
			c.Flagged = true
		case mail.Unflag:
			c.Flagged = false
		case mail.Archive:
			c.FolderID = "archive"
		case mail.Trash:
			c.FolderID = "3"
		case mail.Destroy:
			if c.FolderID == "3" { // as « tcon=t » does: what is elsewhere stays
				s.convs = slices.Delete(s.convs, i, i+1)
			}
		case mail.Spam:
			c.FolderID = "4"
		case mail.NotSpam:
			c.FolderID = "2"
		case mail.Move, mail.Restore:
			c.FolderID = target
		case mail.ApplyTag:
			if !hasTag(c.Conversation, mail.Fold(target)) {
				color := "violet"
				if t := s.indexTag("t-" + mail.Fold(target)); t >= 0 {
					color = s.tags[t].Color
				}
				c.Tags = append(slices.Clone(c.Tags), mail.Tag{Name: target, Color: color})
			}
		case mail.RemoveTag:
			c.Tags = slices.DeleteFunc(slices.Clone(c.Tags), func(t mail.Tag) bool { return t.Name == target })
		default:
			return mail.ErrNotFound
		}
	}
	return nil
}

func (s *Store) index(id string) int {
	for i := range s.convs {
		if s.convs[i].ID == id {
			return i
		}
	}
	return -1
}

// AttachmentBlob builds an attachment's content: a real image for images, and a short text for the
// rest.
func (s *Store) AttachmentBlob(ctx context.Context, msg, part string) (*mail.AttachmentBlob, error) {
	m, err := s.Message(ctx, msg)
	if err != nil {
		return nil, err
	}
	for cid, p := range m.Inline {
		if p == part {
			return &mail.AttachmentBlob{Name: cid + ".png", Type: "image/png", Body: imageDemo(160, 48)}, nil
		}
	}
	for _, a := range m.Attachments {
		if a.Part == part {
			if a.Image() {
				return &mail.AttachmentBlob{Name: a.Name, Type: a.Type, Body: imageDemo(640, 360)}, nil
			}
			return &mail.AttachmentBlob{Name: a.Name, Type: a.Type, Body: io.NopCloser(strings.NewReader("Pièce jointe de démonstration : " + a.Name))}, nil
		}
	}
	return nil, mail.ErrNotFound
}

func imageDemo(l, h int) io.ReadCloser {
	img := image.NewRGBA(image.Rect(0, 0, l, h))
	for y := range h {
		for x := range l {
			img.Set(x, y, color.RGBA{uint8(59 + 120*x/l), uint8(91 + 80*y/h), 219, 255})
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return io.NopCloser(&b)
}

// Info describes the fictitious account.
func (s *Store) Info(context.Context) (mail.Info, error) {
	return mail.Info{EditingDocuments: true, Used: 2_576_980_378, Quota: 10_737_418_240}, nil
}

// Search applies a subset of the Zimbra syntax: free words (all required, in the sender,
// the subject or the snippet), « de: », « a:pj » and « est:nonlu ». The trash is
// excluded, as in Zimbra.
func (s *Store) Search(_ context.Context, query string, limit int) ([]mail.Conversation, error) {
	var words, from []string
	var attachment, unread bool
	var before, after time.Time
	folder, tag := "", ""
	for _, t := range strings.Fields(mail.Fold(query)) {
		switch {
		case strings.HasPrefix(t, "de:") && len(t) > 3:
			from = append(from, t[3:])
		case t == "a:pj" || t == "has:attachment":
			attachment = true
		case t == "est:nonlu" || t == "is:unread":
			unread = true
		case strings.HasPrefix(t, "avant:"):
			before, _ = mail.ReadDate(t[len("avant:"):], time.Now())
		case strings.HasPrefix(t, "apres:"):
			after, _ = mail.ReadDate(t[len("apres:"):], time.Now())
		case strings.HasPrefix(t, "inid:"):
			folder = t[len("inid:"):]
		case strings.HasPrefix(t, "etiquette:"):
			tag = t[len("etiquette:"):]
		default:
			words = append(words, t)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []mail.Conversation
	for _, f := range s.convs {
		c := f.Conversation
		if c.FolderID == "3" {
			continue
		}
		text := mail.Fold(c.From + " " + c.Subject + " " + c.Snippet)
		ok := (!attachment || c.HasAtt) && (!unread || c.Unread) && (folder == "" || c.FolderID == folder) &&
			(tag == "" || hasTag(c, tag)) && (before.IsZero() || c.Date.Before(before)) && (after.IsZero() || c.Date.After(after))
		for _, d := range from {
			ok = ok && strings.Contains(mail.Fold(c.From+" "+c.Email), d)
		}
		for _, w := range words {
			ok = ok && strings.Contains(text, w)
		}
		if ok {
			out = append(out, c)
			if len(out) == limit {
				break
			}
		}
	}
	return out, nil
}
