// SPDX-License-Identifier: AGPL-3.0-or-later

// Package demo provides a fictitious account, to work on the interface without a Zimbra server.
package demo

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// Store is an in-memory demonstration account. Actions modify it: a mutex protects it,
// since the HTTP server handles several requests at once.
type Store struct {
	mu              sync.Mutex
	Rules_          []mail.Rule
	outgoingRules   []mail.Rule
	trustedSenders  []string
	personas        []mail.Persona
	signatures      []mail.Signature
	absence         mail.Absence
	absenceOff      bool                    // the class of service no longer offers the automatic reply
	absenceNoRemind bool                    // zimbraPrefOutOfOfficeStatusAlertOnLogin=FALSE
	composeText     bool                    // new messages in plain text
	noReminder      bool                    // the reminder of a forgotten attachment is off
	orders          map[string]mail.Order   // the order of a folder's list, when one is kept
	markRead        int                     // seconds before an opened conversation is read (-1 never)
	calendarPrefs   *mail.CalendarPrefs     // nil: the front's defaults
	blocked         []string                // senders whose mail goes to the junk
	allowed         []string                // senders whose mail never does
	forwarding      []string                // where incoming mail is forwarded
	forwardingOff   bool                    // the class of service no longer offers forwarding
	otherClients    mail.ExternalAccess     // POP and IMAP, as a new account has them
	popOff          bool                    // the class of service does not offer POP
	delegates       []mail.Delegate         // who may send for the account (delegues.go)
	forwarded       []Forwarded             // invitations forwarded (ForwardEvent)
	rights          []mail.ACE              // who may see the free/busy times and invite (WriteRights)
	noAutoAdd       bool                    // invitations are not added by themselves (invitations.go)
	deniedReply     bool                    // a refusal goes to who may not invite
	deniedTargets   string                  // whom it may go to, as the administrator chose
	forwardInvites  []string                // where invitations are copied
	client          string                  // the webmail chosen after login (client_choix.go)
	front           mail.FrontPrefs         // the front's own settings (reglages_front.go)
	proposals       []Proposed              // times proposed to organizers (ProposeTime)
	resent          []Forwarded             // invitations sent again (ResendInvitation)
	noLocalCopy     bool                    // and not kept here
	redirected      []Redirection           // the messages sent again, for the tests
	attached        map[string]mail.Message // the messages attached to others, by carrier and part (joint.go)
	absenceEvent    string                  // the appointment that blocks the calendar during an absence
	clockBase       time.Time               // the date the demo was given (New), and when it was given: its clock runs on from there
	clockStart      time.Time
	byMessage       bool                     // the list shows messages one by one
	afterDelete     string                   // what opens after a deletion
	noCopyToSent    bool                     // zimbraPrefSaveToSent off
	dedupe          string                   // the copies sent to oneself
	oldestFirst     bool                     // zimbraPrefConversationOrder=dateAsc
	delegatedSave   string                   // where the copy goes of what is sent for another
	signatureBelow  bool                     // zimbraPrefMailSignatureStyle=internet
	replyQuoting    string                   // zimbraPrefReplyIncludeOriginalText, as written; empty: the server's default
	forwardQuoting  string                   // zimbraPrefForwardIncludeOriginalText, likewise
	quotePrefix     string                   // zimbraPrefForwardReplyPrefixChar, likewise
	displayImages   bool                     // zimbraPrefDisplayExternalImages
	searches        []mail.SavedSearch       // kept under a name
	receipts        mail.ReceiptPolicy       // read receipts: what the account does with them
	receiptsSent    []string                 // the messages whose receipt « went »
	notices         mail.NoticePrefs         // how the account is told of new mail
	contactPrefs    mail.ContactPrefs        // the address book's preferences
	galWithheld     bool                     // the class of service gives no completion from the directory
	sharingWithheld bool                     // nor sharing
	searchPrefs     mail.SearchPrefs         // the folders a search of the account looks into
	spamWithheld    bool                     // the class of service has no antispam
	contactPhotos   map[string]upload        // the records' photos, by record
	directoryPhotos map[string][]byte        // the directory's photos, by address
	mailNotice      mail.MailNotice          // the notice by message, to another address
	mailNoticeOff   bool                     // the class of service does not offer it
	arrivals        []mail.Arrival           // the mail that came in since the demo started
	arrived         chan struct{}            // closed when one comes, then replaced
	alarmsFrom      time.Time                // alarms before it were « dismissed » before the demo
	dismissed       map[string]time.Time     // event → the last alarm dismissed
	snoozed         map[string]time.Time     // event → until when its alarm is put off
	folders         []mail.Folder            // personal folders, in sidebar order
	parents         map[string]string        // parent of each personal folder, "" at the root
	tags            []mail.Folder            // account labels
	rootColors      map[string]string        // colors of the folders written out each time: mail's system ones, address books' roots
	access          map[string][]mail.Access // who sees each folder of the account
	received        []mail.ShareReceived     // what the other accounts share
	declined        []mail.ShareDecline      // the messages that declined one
	shareNotices    []ShareNotice            // the messages about the account's shares
	files           []fileDemo
	officeNotes     map[string]mail.OfficeNote // by file: an editing session that saved still open
	depots          map[string]upload
	contacts        []mail.Contact
	tasks           []mail.Task
	lists           []listDemo             // the server's distribution lists the account sees (listes.go)
	exportDays      int                    // a class of service that limits exports to so many days (tgz.go)
	noExport        bool                   // or forbids them
	noImport        bool                   // a class of service without the import
	noDoubleBooking bool                   // nor a busy resource kept (ressources.go)
	externals       []mail.ExternalAccount // POP and IMAP accounts collected (comptes_externes.go)
	noExternal      bool                   // a class of service without them
	collected       map[string]time.Time   // when each was last collected

	events        []mail.Event
	exceptions    map[string]mail.Event // modified occurrences of a series
	itemFiles     map[string]itemFile   // files uploaded to events and tasks (agenda_pj.go)
	cancelled     map[string]bool       // deleted occurrences of a series
	loc           *time.Location        // the account's time zone, behind tzMu
	locale        string                // the account's language, as zimbraPrefLocale says it, behind tzMu
	tzMu          sync.RWMutex
	convs         []mail.Thread // each conversation with all its messages, in full
	next          int           // to number what is created
	cards         []card        // the tasks of the demo's kanban (hooks.go)
	kanbanConsent bool          // the user linked the kanban to the account
	hookPause     time.Duration // the demo's stream waits so long between two events (hooks.go)
	hookPauseSet  bool          // and 120 ms if no one said
	writes        int           // drafts and messages written, to number their parts as Zimbra does
}

// letter is an HTML message deliberately booby-trapped (script, event handler, javascript:
// link, remote image, a link whose text names another site than the one it leads to): it serves
// to show and test the sanitization. Its other address goes through the click counter of a
// mailing service, as newsletters do, and raises no alert. At its end, a tracking pixel, which the
// front takes out even when images are shown.
const letter = `<html><head><style>body{background:#fff}</style><script>alert('piège')</script></head>
<body><table width="100%" style="font-family: Georgia, serif; color: #1f2937">
<tr><td style="padding: 16px; background-color: #eef2ff"><h1 style="margin: 0; font-size: 22px">Lettre d’information — novembre</h1></td></tr>
<tr><td style="padding: 16px">
<p>Bonjour,</p>
<p>Au programme ce mois-ci : la <b>nouvelle convention</b> de remplacement, le calendrier des formations et le bilan de l’assemblée générale.</p>
<p>Prochaine réunion du bureau : le 28 novembre à 18 h. Une question ? Le secrétariat répond au 01 23 45 67 89.</p>
<p><img src="https://images.exemple.fr/bandeau.jpg" alt="Bandeau de la lettre" width="560" onerror="alert(1)"></p>
<p><img src="cid:logo@exemple" alt="Logo de la fédération" width="160"></p>
<p>Le site de la fédération : <a href="https://exemple.us1.list-manage.com/track/click?u=4f2a9c&amp;id=91c3e0">www.exemple.fr</a>. Pour renouveler votre adhésion, connectez-vous sur <a href="https://exemple-adhesion.net/connexion">www.exemple.fr/adherents</a>.</p>
<p><a href="https://exemple-adhesion.net/paiement" title="https://www.exemple.fr/paiement">Régler la cotisation</a></p>
<p><a href="https://www.exemple.fr/lettre/novembre">Lire la lettre en ligne</a> · <a href="javascript:alert(2)">Se désinscrire</a></p>
</td></tr></table><img src="https://lettre.exemple.fr/o/7c1e2a.gif" width="1" height="1" border="0" style="height:1px !important;width:1px !important" alt=""></body></html>`

// corpus is the language of the demo's own messages, written in French: the sizes of their
// attachments are said in it, like the ones written out by hand next to them.
var corpus = i18n.Choose("fr")

// quotedValue is an attribute value between double quotes, with its name.
var quotedValue = regexp.MustCompile(`\s[\w:-]+="[^"]*"`)

// zimbraHTML writes the @ of attribute values as &#64;, as the OWASP encoder does in the HTML
// of Zimbra's GetMsg, while the Content-ID of the part keeps it in clear: a cid: reference is
// never compared as written.
func zimbraHTML(s string) string {
	return quotedValue.ReplaceAllStringFunc(s, func(a string) string { return strings.ReplaceAll(a, "@", "&#64;") })
}

// New builds the demonstration account, dated relative to now.
func New(now time.Time) *Store {
	// Given the machine's clock, the demo lives in Paris: its account has a zone the server would
	// know, which « Local » is not.
	if now.Location() == time.Local {
		if paris, err := time.LoadLocation("Europe/Paris"); err == nil {
			now = now.In(paris)
		}
	}
	j := func(d, h, m int) time.Time {
		y, mo, da := now.Date()
		return time.Date(y, mo, da-d, h, m, 0, 0, now.Location())
	}
	forwarded, attached := forwardedDemo(j)
	c := func(id, from, email, ini, subj, snip string, t time.Time) mail.Conversation {
		return mail.Conversation{ID: id, FolderID: "2", From: from, Email: email, Initials: ini, Subject: subj, Snippet: snip, Date: t}
	}
	// single makes a single-message thread, which takes over the conversation header.
	single := func(c mail.Conversation, m mail.Message) mail.Thread {
		m.ID, m.FolderID, m.From, m.Email, m.Initials, m.Snippet, m.Date = c.ID, c.FolderID, c.From, c.Email, c.Initials, c.Snippet, c.Date
		return mail.Thread{Conversation: c, Messages: []mail.Message{m}}
	}
	me := func(id, snip string, t time.Time) mail.Message {
		return mail.Message{ID: id, FolderID: "5", From: "Camille Bernard", Email: "camille.bernard@exemple.fr", Initials: "CB", Snippet: snip, Date: t, ReplyTo: meDemo, FromMe: true}
	}
	m := []mail.Thread{
		single(c("1", "Claire Martin", "claire.martin@exemple.fr", "CM", "Planning des remplacements — semaine 46",
			"Bonjour à tous, voici le planning consolidé pour la semaine prochaine.", j(0, 9, 42)), mail.Message{
			To: "moi, équipe planning",
			Paragraphs: []string{"Bonjour à tous,",
				"Voici le planning consolidé des remplacements pour la semaine 46. Trois exploitations restent à couvrir le jeudi : merci de me signaler vos disponibilités avant mercredi midi.",
				"Les modifications de dernière minute passent toujours par moi, pour que tout le monde voie la même version.",
				"Bonne journée,\nClaire"},
			Attachments: []mail.Attachment{{Name: "planning-s46.xlsx", Size: "84 Ko", Ext: "XLS", Part: "2", Type: "application/vnd.ms-excel"},
				{Name: "disponibilites-jeudi.csv", Size: mail.SizeIn(corpus, int64(len(availabilitiesDemo))), Ext: "CSV", Part: "3", Type: "text/csv"},
				{Name: "permanences-s46.ics", Size: mail.SizeIn(corpus, int64(len(shiftsDemo))), Ext: "ICS", Part: "4", Type: "text/calendar"},
				{Name: "remplacants.vcf", Size: mail.SizeIn(corpus, int64(len(substitutesDemo))), Ext: "VCF", Part: "5", Type: "text/vcard"}}}),
		single(c("2", "Comptabilité", "compta@exemple.fr", "CO", "Facture d’octobre à valider",
			"Peux-tu valider la facture n° 2026-1031 avant vendredi ?", j(0, 9, 15)), mail.Message{
			To:         "moi",
			Paragraphs: []string{"Bonjour,", "Peux-tu valider la facture n° 2026-1031 avant vendredi ? Le détail des prestations est en pièce jointe.", "Merci !"},
			// A receipt asked to another address than the author's: always asked first.
			ReceiptTo: []mail.Address{{Email: "suivi.factures@exemple.fr"}},
			// Three kinds of attachment, for the viewer to go from one to the next.
			Attachments: []mail.Attachment{{Name: "facture-2026-1031.pdf", Size: "212 Ko", Ext: "PDF", Part: "2", Type: "application/pdf"},
				{Name: "detail-prestations.xlsx", Size: "31 Ko", Ext: "XLS", Part: "3", Type: "application/vnd.ms-excel"},
				{Name: "bon-de-livraison.png", Size: "48 Ko", Ext: "IMG", Part: "4", Type: "image/png"}}}),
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
			To: "moi", HTML: zimbraHTML(letter), Inline: map[string]string{"logo@exemple": "3"}}),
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
					ReceiptTo:   []mail.Address{{Name: "Marc Lefèvre", Email: "marc.lefevre@exemple.fr"}},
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
		single(c("9", "Sarah Benali", "sarah.benali@exemple.fr", "SB", "Fwd: Réservation confirmée — salle du conseil",
			"Je te transfère la confirmation de la salle pour le comité de lundi.", j(5, 10, 5)), forwarded),
	}
	m[0].Unread, m[0].HasAtt, m[0].Tags = true, true, []mail.Tag{{Name: "Planning", Color: "bleu"}}
	m[1].Unread, m[1].HasAtt, m[1].Flagged, m[1].Tags = true, true, true, []mail.Tag{{Name: "Finance", Color: "orange"}}
	m[1].Importance, m[1].Messages[0].Importance = mail.ImportanceHigh, mail.ImportanceHigh // asked for « avant vendredi »
	m[2].Tags = []mail.Tag{{Name: "RH", Color: "vert"}}
	m[3].Unread = true
	m[4].HasAtt = true
	m[6].HasAtt = true
	m[7].HasAtt = true
	for i := range m {
		m[i].Count = len(m[i].Messages)
		m[i].Messages[len(m[i].Messages)-1].Unread = m[i].Unread
		for j := range m[i].Messages {
			x := &m[i].Messages[j]
			x.Subject = m[i].Subject
			if x.ReplyTo.Email == "" {
				x.ReplyTo = mail.Address{Name: x.From, Email: x.Email}
			}
			if x.Email != meDemo.Email { // what the account sent went to others
				x.ListTo = []mail.Address{meDemo}
			}
		}
	}
	evs := eventsDemo(now, meDemo)
	m = append(m, invitationDemo(evs))
	received := receivedDemo()
	m = append(m, noticeShareDemo(now, &received[3]))
	normalize(m)
	return &Store{convs: m, events: evs, loc: now.Location(), clockBase: now, clockStart: time.Now(), next: 1000, Rules_: rulesDemo(), otherClients: mail.ExternalAccess{Pop: true, Imap: true},
		attached:        attached,
		receipts:        mail.ReceiptPolicy{Enabled: true, Send: mail.ReceiptsAsk},
		contactPrefs:    mail.ContactPrefs{Gal: true}, // the server's default (zimbra-attrs.xml)
		contactPhotos:   map[string]upload{"c1": {name: "photo.png", typeMIME: "image/png", body: photoDemo()}},
		directoryPhotos: map[string][]byte{"accueil@exemple.fr": photoDemo()},
		alarmsFrom:      now.Add(-30 * time.Minute), dismissed: map[string]time.Time{}, snoozed: map[string]time.Time{}, personas: demoPersonas(), signatures: demoSignatures("<p>Camille Bernard<br>Service de remplacement</p>"),
		folders: append(append([]mail.Folder{{ID: "257", Name: "Projets", Short: "Projets", Path: "/Projets", Icon: "folder", Color: "vert"}}, calendarsDemo()...), append(listsDemo(), foldersFilesDemo()...)...), parents: map[string]string{"257": "", "10": "", "258": "", "16": "", "280": "16", "281": "16"}, received: received, files: filesDemo(now), depots: map[string]upload{}, contacts: contactsDemo(), rootColors: map[string]string{mail.AddressBookEmailed: "jaune"}, lists: listsDistributionDemo(), externals: externalsDemo(), tasks: tasksDemo(now), tags: []mail.Folder{
			{ID: "t-planning", Name: "Planning", Icon: "tag", Color: "bleu", IsTag: true},
			{ID: "t-finance", Name: "Finance", Icon: "tag", Color: "orange", IsTag: true},
			{ID: "t-rh", Name: "RH", Icon: "tag", Color: "vert", IsTag: true},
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
	{Name: "Remplacements", Email: "remplacements@exemple.fr", Group: true},
	{Name: "Afterwork", Email: "afterwork@exemple.fr", Group: true},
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
	body, quoted := mail.Split(r.Text)
	excerpt := r.Text
	if len(body) > 0 {
		excerpt = body[0]
	}
	from := meDemo
	if r.From != nil {
		from = mail.Address{Name: r.From.Name, Email: r.From.Email}
	}
	m := mail.Message{ID: id, FolderID: folder, Subject: r.Subject, From: from.Name, Email: from.Email, Initials: from.Initials(),
		Snippet: excerpt, Date: when, Draft: folder == "6", To: strings.Join(names, ", "), ReplyTo: meDemo,
		ListTo: r.To, ListCc: r.Cc, ListBcc: r.Bcc, HTML: zimbraHTML(r.HTML), FromMe: true, Importance: r.Importance}
	if r.Receipt {
		m.ReceiptTo = []mail.Address{from}
	}
	if folder == "6" {
		m.Scheduled = r.Send
	}
	if r.Plain { // as Zimbra reads a text/plain body
		m.Paragraphs, m.Quoted = body, quoted
		m.Blocks = mail.TextBlocks(r.Text)
	}
	return m
}

// carryInline gives a message the body images it copies from others, as Zimbra does with
// <attach><mp mid part>: the part must exist (NO_SUCH_PART otherwise), and its copy is a new part.
// Each write numbers them anew, as Zimbra numbers a draft from the tree it rebuilds.
func (s *Store) carryInline(r *mail.Compose, m *mail.Message) error {
	s.writes++
	for i, x := range r.Inline {
		var found bool
		for _, c := range s.convs {
			for _, o := range c.Messages {
				if o.ID == x.Msg && slices.Contains(slices.Collect(maps.Values(o.Inline)), x.Part) {
					found = true
				}
			}
		}
		if !found {
			return fmt.Errorf("%w: part %s of message %s", mail.ErrNotFound, x.Part, x.Msg)
		}
		if m.Inline == nil {
			m.Inline = map[string]string{}
		}
		m.Inline[x.CID] = strconv.Itoa(s.writes) + "." + strconv.Itoa(i+2)
	}
	// Pasted images: uploads, used up as the attachments are.
	for j, x := range r.Images {
		if _, ok := s.depots[x.Upload]; !ok {
			return fmt.Errorf("%w: upload %s", mail.ErrNotFound, x.Upload)
		}
		if m.Inline == nil {
			m.Inline = map[string]string{}
		}
		m.Inline[x.CID] = strconv.Itoa(s.writes) + "." + strconv.Itoa(len(r.Inline)+j+2)
		delete(s.depots, x.Upload)
	}
	return nil
}

// carryAttachments gives a message what it attaches, as Zimbra's ParseMimeMessage does: the
// uploads, which are then used up, the files, and the parts of other messages, which must exist
// (NO_SUCH_PART otherwise). Parts are numbered by their place, the body being 1: a draft written
// again numbers its attachments anew, and one removed moves those after it.
func (s *Store) carryAttachments(ctx context.Context, r *mail.Compose, m *mail.Message) error {
	var out []mail.Attachment
	for _, aid := range r.Attachments {
		d, ok := s.depots[aid]
		if !ok {
			return fmt.Errorf("%w: upload %s", mail.ErrNotFound, aid)
		}
		out = append(out, mail.Attachment{Name: d.name, Size: mail.SizeIn(i18n.From(ctx), int64(len(d.body))), Ext: mail.File{Name: d.name}.Ext(), Type: d.typeMIME})
	}
	for _, id := range r.Documents {
		i := s.fileIndex(id)
		if i < 0 {
			return fmt.Errorf("%w: file %s", mail.ErrNotFound, id)
		}
		f := s.files[i].File
		out = append(out, mail.Attachment{Name: f.Name, Size: mail.SizeIn(i18n.From(ctx), f.Size), Ext: f.Ext(), Type: f.Type})
	}
	for _, x := range r.Reuses {
		a, ok := s.attachmentOf(x.Msg, x.Part)
		if !ok {
			return fmt.Errorf("%w: part %s of message %s", mail.ErrNotFound, x.Part, x.Msg)
		}
		out = append(out, a)
	}
	forwarded := map[string]mail.Message{}
	for _, id := range r.Messages {
		o, ok := s.findMessage(id)
		if !ok {
			return fmt.Errorf("%w: message %s", mail.ErrNotFound, id)
		}
		forwarded[strconv.Itoa(len(out)+2)] = o
		out = append(out, mail.Attachment{Name: mail.EmlName(o.Subject), Ext: "EML", Type: "message/rfc822",
			Size: mail.SizeIn(i18n.From(ctx), int64(len(o.Subject)+len(o.HTML)+512))})
	}
	for _, id := range r.Contacts {
		i := slices.IndexFunc(s.contacts, func(c mail.Contact) bool { return c.ID == id })
		if i < 0 {
			return fmt.Errorf("%w: contact %s", mail.ErrNotFound, id)
		}
		out = append(out, mail.Attachment{Name: s.contacts[i].LabelIn(i18n.From(ctx)) + ".vcf", Ext: "VCF", Type: "text/x-vcard", Size: mail.SizeIn(i18n.From(ctx), 512)})
	}
	for i := range out {
		out[i].Part = strconv.Itoa(i + 2)
	}
	m.Attachments = out
	s.carryAttached(m, forwarded)
	for _, aid := range r.Attachments {
		delete(s.depots, aid)
	}
	return nil
}

func (s *Store) attachmentOf(msg, part string) (mail.Attachment, bool) {
	for _, c := range s.convs {
		for _, o := range c.Messages {
			if o.ID == msg {
				i := slices.IndexFunc(o.Attachments, func(a mail.Attachment) bool { return a.Part == part })
				if i >= 0 {
					return o.Attachments[i], true
				}
			}
		}
	}
	return mail.Attachment{}, false
}

// Save stores a draft in its folder, like a one-message conversation.
func (s *Store) Save(ctx context.Context, r *mail.Compose) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	id := r.ID
	if id == "" {
		id = s.newID()
	}
	m := messageOf(id, "6", r, now)
	if err := s.carryInline(r, &m); err != nil {
		return "", err
	}
	if err := s.carryAttachments(ctx, r, &m); err != nil {
		return "", err
	}
	f := mail.Thread{Conversation: mail.Conversation{ID: id, FolderID: "6", From: "Brouillon", Email: meDemo.Email, Initials: meDemo.Initials(),
		Subject: r.Subject, Snippet: m.Snippet, Date: now, Count: 1, Importance: r.Importance}, Messages: []mail.Message{m}}
	if f.Subject == "" {
		f.Subject = i18n.From(ctx).T("(no subject)")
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
func (s *Store) Send(ctx context.Context, r *mail.Compose) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := messageOf(s.newID(), "5", r, time.Now())
	if err := s.carryInline(r, &m); err != nil {
		return err
	}
	if err := s.carryAttachments(ctx, r, &m); err != nil {
		return err
	}
	if i := s.index(r.ID); i >= 0 {
		s.convs = slices.Delete(s.convs, i, i+1)
	}
	s.deliverToSelf(r, m)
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
		Subject: r.Subject, Snippet: m.Snippet, Date: m.Date, Count: 1, Importance: r.Importance}, Messages: []mail.Message{m}}}, s.convs...)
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

// Contacts completes from the fictitious address book, then from the directory when the account
// asks for it (zimbraPrefGalAutoCompleteEnabled), as the server does.
func (s *Store) Contacts(_ context.Context, start string) ([]mail.Address, error) {
	var out []mail.Address
	d := mail.Fold(start)
	seen := map[string]bool{}
	for _, a := range addressBook {
		seen[a.Email] = true
		if strings.Contains(mail.Fold(a.Name+" "+a.Email), d) {
			out = append(out, a)
		}
	}
	s.mu.Lock()
	gal := s.contactPrefs.Gal && !s.galWithheld
	s.mu.Unlock()
	for _, c := range directoryDemo {
		if gal && !seen[c.Emails[0]] && strings.Contains(mail.Fold(c.NameFull+" "+c.Emails[0]), d) {
			out = append(out, mail.Address{Name: c.NameFull, Email: c.Emails[0]})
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
func (s *Store) WaitForChange(ctx context.Context, state *mail.WaitState) (bool, error) {
	return s.waitForArrival(ctx, state)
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
	a := s.absence
	a.Offered, a.Remind = !s.absenceOff, !s.absenceNoRemind
	return a, nil
}

// WriteAbsenceReminder keeps whether the account is reminded at login.
func (s *Store) WriteAbsenceReminder(_ context.Context, remind bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.absenceNoRemind = !remind
	return nil
}

// StopAbsence turns it off, to the domain and to the outside.
func (s *Store) StopAbsence(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.absence.Active = false
	if s.absence.Outside == mail.OutsideAll || s.absence.Outside == mail.OutsideUnknown {
		s.absence.Outside = mail.OutsideSame
	}
	return nil
}

// OfferAbsence says whether the class of service offers the automatic reply.
func (s *Store) OfferAbsence(offered bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.absenceOff = !offered
}

// WriteAbsence modifies it. The appointment that blocks the calendar is replaced, as Classic
// replaces it: the old one goes when it is not over, a new one comes when asked.
func (s *Store) WriteAbsence(ctx context.Context, a mail.Absence) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.indexEv(s.absenceEvent); s.absenceEvent != "" && i >= 0 && (s.absence.To.IsZero() || !s.absence.Ends().Before(s.clock())) {
		s.events = slices.Delete(s.events, i, i+1)
		s.absenceEvent = ""
	}
	if a.BlocksCalendar() {
		e := a.AbsenceEvent(i18n.From(ctx))
		e.ID, e.Organizer, e.CalendarID = "ev"+s.newID(), true, "10"
		s.events = append(s.events, e)
		s.absenceEvent = e.ID
	}
	a.Calendar = s.absenceEvent != "" && a.Active
	s.absence = a
	return nil
}

// WriteQuoting keeps how a reply and a forward quote, as the server would: the values written.
func (s *Store) WriteQuoting(_ context.Context, reply, forward mail.Quoting, prefix string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replyQuoting, s.forwardQuoting, s.quotePrefix = reply.Value(), forward.Value(), prefix
	return nil
}

// WriteSignatureBelow keeps where the signature goes in a reply.
func (s *Store) WriteSignatureBelow(_ context.Context, below bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.signatureBelow = below
	return nil
}

// WriteDelegatedSave keeps where the copy goes of what is sent for another.
func (s *Store) WriteDelegatedSave(_ context.Context, target string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delegatedSave = mail.ReadDelegatedSave(target)
	return nil
}

// WriteNewestFirst keeps the order of a conversation's messages, as Info gives it back.
func (s *Store) WriteNewestFirst(_ context.Context, newest bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.oldestFirst = !newest
	return nil
}

// WriteSending keeps the copy in Envoyés and the copies sent to oneself, as Info gives them back.
func (s *Store) WriteSending(_ context.Context, saveToSent bool, dedupe string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noCopyToSent, s.dedupe = !saveToSent, mail.ReadDedupe(dedupe)
	return nil
}

// WriteAfterDelete keeps what opens after a deletion, as Info gives it back.
func (s *Store) WriteAfterDelete(_ context.Context, rule string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.afterDelete = mail.ReadAfterDelete(rule)
	return nil
}

// WriteByMessage keeps how the list groups mail, as Info gives it back.
func (s *Store) WriteByMessage(_ context.Context, byMessage bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byMessage = byMessage
	return nil
}

// WriteComposeFormat keeps the format of new messages, as Info gives it back.
func (s *Store) WriteComposeFormat(_ context.Context, text bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.composeText = text
	return nil
}

// WriteAttachmentReminder keeps the reminder of a forgotten attachment on or off.
func (s *Store) WriteAttachmentReminder(_ context.Context, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noReminder = !on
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
	if found, err := s.actSearch(id, name, ""); found {
		return err
	}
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
	if found, err := s.actSearch(id, "", op); found {
		return err
	}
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

// MoveFolder files a mail folder, with what it contains, at the root, under Boîte de réception or
// Envoyés, or under another personal folder.
func (s *Store) MoveFolder(_ context.Context, id, parent string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if found, err := s.moveSearch(id, parent); found {
		return err
	}
	i := s.position(id)
	if i < 0 || s.folders[i].View != "" {
		return mail.ErrNotFound
	}
	prefix, onSystem := map[string]string{"": "", "2": "Boîte de réception / ", "5": "Envoyés / "}[parent]
	depth := 0
	if !onSystem {
		p := s.position(parent)
		if p < 0 || s.folders[p].View != "" || s.folders[p].Trash {
			return mail.ErrNotFound
		}
		depth = s.folders[p].Depth + 1
	}
	family := s.family(id)
	if s.folders[i].Trash || slices.Contains(family, parent) {
		return mail.ErrRefused
	}
	if s.nameTaken(s.folders[i].Short, parent, id) {
		return mail.ErrExistsAlready
	}
	// The folder and its subfolders follow each other in the list, the folder first.
	var block []mail.Folder
	for _, f := range s.folders {
		if slices.Contains(family, f.ID) {
			f.Depth += depth - s.folders[i].Depth
			if f.ID == id {
				f.Name = prefix + f.Short
			}
			block = append(block, f)
		}
	}
	s.folders = slices.DeleteFunc(s.folders, func(f mail.Folder) bool { return slices.Contains(family, f.ID) })
	at := len(s.folders)
	if !onSystem {
		holds := s.family(parent)
		for j, f := range s.folders {
			if slices.Contains(holds, f.ID) {
				at = j + 1
			}
		}
	}
	s.folders = slices.Insert(s.folders, at, block...)
	s.parents[id] = parent
	return nil
}

// pathOf is a personal folder's path as Zimbra writes it: /Inbox/Clients, /Projets/2026.
func (s *Store) pathOf(id string) string {
	path := ""
	for range len(s.folders) {
		i := s.position(id)
		if i < 0 {
			return path
		}
		path = "/" + s.folders[i].Short + path
		switch id = s.parents[id]; id {
		case "":
			return path
		case "2", "3", "5":
			return map[string]string{"2": "/Inbox", "3": "/Trash", "5": "/Sent"}[id] + path
		}
	}
	return path
}

// destroy removes a folder, what it contains and its messages.
func (s *Store) destroy(id string) {
	family := s.family(id)
	s.folders = slices.DeleteFunc(s.folders, func(f mail.Folder) bool { return slices.Contains(family, f.ID) })
	s.convs = slices.DeleteFunc(s.convs, func(c mail.Thread) bool { return slices.Contains(family, c.FolderID) })
}

// MarkRead marks a folder as read, or every mail a label is on.
func (s *Store) MarkRead(_ context.Context, folder string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.HasPrefix(folder, "t-") {
		for i := range s.convs {
			c := &s.convs[i]
			c.Unread = false
			for j := range c.Messages {
				if inFolder(c.Messages[j], folder) {
					c.Messages[j].Unread = false
				}
				c.Unread = c.Unread || c.Messages[j].Unread
			}
		}
		return nil
	}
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
func (s *Store) Folders(ctx context.Context) ([]mail.Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	chosen := s.archiveTarget(ctx)
	unreadCounts, counts := map[string]int{}, map[string]int{}
	for _, c := range s.convs {
		for _, m := range c.Messages {
			counts[m.FolderID]++
		}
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
		{ID: "6", Name: "Brouillons", Path: "/Drafts", Icon: "draft"},
		{ID: "5", Name: "Envoyés", Path: "/Sent", Icon: "sent"},
		{ID: "archive", Name: "Archives", Path: "/Archives", Icon: "archive", Unread: unreadCounts["archive"]},
		{ID: "4", Name: "Indésirables", Path: "/Junk", Icon: "junk", Unread: unreadCounts["4"]},
		{ID: "3", Name: "Corbeille", Path: "/Trash", Icon: "trash", Unread: unreadCounts["3"]},
	}
	// A folder chosen to archive into stays among the personal ones, with Archives' icon, in its
	// place; Archives is then a folder like the others, its mails still there.
	if chosen != "archive" {
		for i := range out {
			if out[i].ID == "archive" {
				out[i].Icon = "folder"
			}
		}
	}
	for _, d := range s.folders {
		if d.View == "" {
			d.Path = s.pathOf(d.ID)
			if d.ID == chosen {
				d.Icon = "archive"
			}
			out = append(out, d)
		}
	}
	for i := range out {
		out[i].Count = counts[out[i].ID]
	}
	s.colorRoots(out)
	// A label's unread mails, as Zimbra counts them (u of GetTag).
	tags := slices.Clone(s.tags)
	for i := range tags {
		for _, c := range s.convs {
			for _, m := range c.Messages {
				if m.Unread && inFolder(m, tags[i].ID) {
					tags[i].Unread++
				}
			}
		}
	}
	return append(out, tags...), nil
}

// colorRoots gives the folders the demo writes out each time, mail's system ones and the address
// books' roots, the color chosen for them.
func (s *Store) colorRoots(l []mail.Folder) {
	for i := range l {
		if c, ok := s.rootColors[l[i].ID]; ok {
			l[i].Color, l[i].RGB = c, ""
		}
	}
}

// ColorFolder gives a label or a folder one of Classic's colors, or none; a free color is gone.
func (s *Store) ColorFolder(_ context.Context, id, color string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.indexTag(id); i >= 0 {
		s.tags[i].Color, s.tags[i].RGB = color, ""
		name := s.tags[i].Name
		s.eachTag(func(t *mail.Tag) {
			if t.Name == name {
				t.Color, t.RGB = color, ""
			}
		})
		return nil
	}
	if i := s.position(id); i >= 0 {
		s.folders[i].Color, s.folders[i].RGB = color, ""
		return nil
	}
	if _, ok := s.rootColors[id]; ok || slices.Contains([]string{"2", "6", "5", "4", "3", mail.AddressBookContacts, mail.AddressBookEmailed}, id) {
		s.rootColors[id] = color
		return nil
	}
	return mail.ErrNotFound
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
	tints := []string{"violet", "rose", "bleu", "orange", "vert"}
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
	s.eachTag(func(t *mail.Tag) {
		if t.Name == old {
			t.Name = name
		}
	})
	return nil
}

// FreeColorTag gives a label a free color, as another client can (Classic's « Plus de
// couleurs »): rgb as #rrggbb, closest the palette color that goes with it. The front never sets one.
func (s *Store) FreeColorTag(id, rgb, closest string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexTag(id)
	if i < 0 {
		return mail.ErrNotFound
	}
	s.tags[i].RGB, s.tags[i].Color = rgb, closest
	name := s.tags[i].Name
	s.eachTag(func(t *mail.Tag) {
		if t.Name == name {
			t.RGB, t.Color = rgb, closest
		}
	})
	return nil
}

// eachTag passes every copy of a label the demo keeps on its items: a conversation and its
// messages, a record, a task, an event, a file.
func (s *Store) eachTag(f func(t *mail.Tag)) {
	each := func(l []mail.Tag) {
		for i := range l {
			f(&l[i])
		}
	}
	for c := range s.convs {
		each(s.convs[c].Tags)
		for j := range s.convs[c].Messages {
			each(s.convs[c].Messages[j].Tags)
		}
	}
	for c := range s.contacts {
		each(s.contacts[c].Tags)
	}
	for c := range s.tasks {
		each(s.tasks[c].Tags)
	}
	for c := range s.events {
		each(s.events[c].Tags)
	}
	for c := range s.files {
		each(s.files[c].Tags)
	}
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
	for c := range s.contacts {
		s.contacts[c].Tags = slices.DeleteFunc(s.contacts[c].Tags, func(t mail.Tag) bool { return t.Name == name })
	}
	for c := range s.tasks {
		s.tasks[c].Tags = slices.DeleteFunc(s.tasks[c].Tags, func(t mail.Tag) bool { return t.Name == name })
	}
	for c := range s.events {
		s.events[c].Tags = slices.DeleteFunc(s.events[c].Tags, func(t mail.Tag) bool { return t.Name == name })
	}
	for c := range s.files {
		s.files[c].Tags = slices.DeleteFunc(s.files[c].Tags, func(t mail.Tag) bool { return t.Name == name })
	}
	return nil
}

// List returns a folder's conversations, most recent first.
func (s *Store) List(ctx context.Context, folderID string, f mail.Filter, offset, limit int) ([]mail.Conversation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []mail.Conversation
	if mail.ByMessage(ctx) {
		out = s.messageRows(func(m mail.Message) bool {
			return inFolder(m, folderID) && (f != mail.UnreadOnly || m.Unread) && (f != mail.WithAttachment || len(m.Attachments) > 0)
		})
	}
	for _, c := range s.convs {
		if mail.ByMessage(ctx) {
			break
		}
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
	sortRows(out, mail.OrderOf(ctx))
	if offset >= len(out) {
		return nil, nil
	}
	return out[offset:min(len(out), offset+limit)], nil
}

// Thread opens a conversation: as with Zimbra, only the messages to open right away arrive
// in full.
func (s *Store) Thread(ctx context.Context, id, _ string) (*mail.Thread, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if mail.ByMessage(ctx) {
		return s.messageAlone(id)
	}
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
				m.Charge, m.ConvID = true, s.convs[i].ID
				return &m, nil
			}
		}
	}
	return nil, mail.ErrNotFound
}

// Act applies an action, as ConvAction would, to one or more conversations.
func (s *Store) Act(ctx context.Context, ids string, a mail.Action, target string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range strings.Split(ids, ",") {
		if a == mail.Archive {
			target = s.archiveTarget(ctx)
		}
		if mail.ByMessage(ctx) {
			if err := s.actMessage(id, a, target); err != nil {
				return err
			}
			continue
		}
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
		case mail.Flag, mail.Unflag:
			c.Flagged = a == mail.Flag
			for j := range c.Messages {
				c.Messages[j].Flagged = c.Flagged
			}
		case mail.Archive:
			c.FolderID = target
		case mail.Trash:
			c.FolderID = "3"
		case mail.Destroy:
			if c.FolderID == "3" { // as « tcon=t » does: what is elsewhere stays
				s.convs = slices.Delete(s.convs, i, i+1)
			}
			continue
		case mail.Spam:
			c.FolderID = "4"
		case mail.NotSpam:
			c.FolderID = "2"
		case mail.Move, mail.Restore:
			c.FolderID = target
		case mail.ApplyTag:
			if !hasTag(c.Conversation, mail.Fold(target)) {
				c.Tags = append(slices.Clone(c.Tags), s.tagOf(target))
			}
			for j := range c.Messages {
				if m := &c.Messages[j]; !slices.ContainsFunc(m.Tags, func(t mail.Tag) bool { return mail.Fold(t.Name) == mail.Fold(target) }) {
					m.Tags = append(slices.Clone(m.Tags), s.tagOf(target))
				}
			}
		case mail.RemoveTag:
			c.Tags = slices.DeleteFunc(slices.Clone(c.Tags), func(t mail.Tag) bool { return t.Name == target })
			for j := range c.Messages {
				c.Messages[j].Tags = slices.DeleteFunc(slices.Clone(c.Messages[j].Tags), func(t mail.Tag) bool { return t.Name == target })
			}
		default:
			return mail.ErrNotFound
		}
		// The received messages go where their conversation goes; sent and drafts stay (« -ds »).
		for j := range c.Messages {
			if !keptInPlace(c.Messages[j].FolderID) {
				c.Messages[j].FolderID = c.FolderID
			}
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
	// A part of a message attached to msg is one of msg's parts too.
	for _, x := range append([]mail.Message{*m}, s.attachedTo(msg)...) {
		if b := blobOf(x, part); b != nil {
			return b, nil
		}
	}
	return nil, mail.ErrNotFound
}

// blobOf opens the part part of m, nil if m has none.
func blobOf(m mail.Message, part string) *mail.AttachmentBlob {
	for cid, p := range m.Inline {
		if p == part {
			return &mail.AttachmentBlob{Name: cid + ".png", Type: "image/png", Body: imageDemo(160, 48)}
		}
	}
	for _, a := range m.Attachments {
		if a.Part == part {
			if a.Image() {
				return &mail.AttachmentBlob{Name: a.Name, Type: a.Type, Body: imageDemo(640, 360)}
			}
			if a.Type == "application/pdf" {
				return &mail.AttachmentBlob{Name: a.Name, Type: a.Type, Body: io.NopCloser(strings.NewReader(pdfDemo(a.Name)))}
			}
			switch a.Type {
			case "text/calendar":
				return &mail.AttachmentBlob{Name: a.Name, Type: a.Type, Body: io.NopCloser(strings.NewReader(shiftsDemo))}
			case "text/vcard":
				return &mail.AttachmentBlob{Name: a.Name, Type: a.Type, Body: io.NopCloser(strings.NewReader(substitutesDemo))}
			}
			if a.PlainText() {
				return &mail.AttachmentBlob{Name: a.Name, Type: a.Type, Body: io.NopCloser(strings.NewReader(availabilitiesDemo))}
			}
			return &mail.AttachmentBlob{Name: a.Name, Type: a.Type, Body: io.NopCloser(strings.NewReader("Pièce jointe de démonstration : " + a.Name))}
		}
	}
	return nil
}

// availabilitiesDemo is the text attachment of the demo, a CSV the viewer shows as it is.
// shiftsDemo and substitutesDemo are the planning's shifts and its substitutes, to add to the agenda
// and to the contacts from the mail.
const (
	shiftsDemo = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//exemple//planning//FR\r\n" +
		"BEGIN:VEVENT\r\nUID:permanence-1@exemple.fr\r\nDTSTART:20261112T070000Z\r\nDTEND:20261112T110000Z\r\nSUMMARY:Permanence\\, Ferme des Sources\r\nEND:VEVENT\r\n" +
		"BEGIN:VEVENT\r\nUID:permanence-2@exemple.fr\r\nDTSTART;VALUE=DATE:20261113\r\nSUMMARY:Permanence\\, GAEC du Val d’Aube\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	substitutesDemo = "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:Paul Girard\r\nN:Girard;Paul;;;\r\nEMAIL:paul.girard@exemple.fr\r\nTEL:06 22 33 44 55\r\nEND:VCARD\r\n" +
		"BEGIN:VCARD\r\nVERSION:3.0\r\nFN:Léa Morel\r\nN:Morel;Léa;;;\r\nEMAIL:lea.morel@exemple.fr\r\nEND:VCARD\r\n"
)

const availabilitiesDemo = "Exploitation;Créneau;Remplaçant\nFerme des Sources;matin;Claire Martin\nGAEC du Val d’Aube;après-midi;\n" +
	"Domaine des Chênes;journée;\n"

// pdfDemo is a one-page PDF that names the attachment, so that a browser's viewer opens it.
func pdfDemo(name string) string {
	var clean strings.Builder
	for _, r := range name {
		switch {
		case r == '(' || r == ')' || r == '\\':
			clean.WriteString(`\` + string(r))
		case r >= 32 && r < 127:
			clean.WriteRune(r)
		default:
			clean.WriteByte('?')
		}
	}
	text := fmt.Sprintf("BT /F1 22 Tf 72 760 Td (Pi\\350ce jointe de d\\351monstration) Tj 0 -34 Td /F1 14 Tf (%s) Tj ET", clean.String())
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(text), text),
	}
	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects))
	for i, o := range objects {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return b.String()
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
	s.mu.Lock()
	defer s.mu.Unlock()
	return mail.Info{EditingDocuments: true, Priority: true, GroupCalendar: true, Used: 2_576_980_378, Quota: 10_737_418_240, ComposeText: s.composeText, ByMessage: s.byMessage, AfterDelete: mail.ReadAfterDelete(s.afterDelete),
		SaveToSent: !s.noCopyToSent, DedupeSentToSelf: mail.ReadDedupe(s.dedupe), NewestFirst: !s.oldestFirst,
		DelegatedSave: mail.ReadDelegatedSave(s.delegatedSave), SignatureBelow: s.signatureBelow,
		AbsenceOn: s.absence.Active, AbsenceRemind: !s.absenceNoRemind, AbsenceOffered: !s.absenceOff, AbsenceFrom: s.absence.From, AbsenceUntil: s.absence.Ends(),
		ReplyQuoting: mail.ReadQuoting(s.replyQuoting), ForwardQuoting: mail.ReadForwardQuoting(s.forwardQuoting), QuotePrefix: mail.ReadQuotePrefix(s.quotePrefix),
		DirectionButtons: true, AttachmentReminder: !s.noReminder, PublicSharing: true, ExternalSharing: true}, nil
}

// Search applies a subset of the front's syntax: free words (all required, in the sender, the
// subject or the snippet), de:, à:, a:pj, est:, taille:, pj:, avant:, après:, inid:, étiquette:, conv:,
// each excludable by a minus. A state the demo does not keep (est:repondu…) finds nothing. The
// trash is excluded, as in Zimbra.
func (s *Store) Search(ctx context.Context, query string, limit int) ([]mail.Conversation, error) {
	var tests []func(f mail.Thread) bool
	for _, t := range strings.Fields(mail.Fold(query)) {
		rest, excluded := strings.CutPrefix(t, "-")
		if !excluded || rest == "" {
			rest = t
		}
		test := searchTest(rest)
		if excluded && rest != t {
			tests = append(tests, func(f mail.Thread) bool { return !test(f) })
		} else {
			tests = append(tests, test)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []mail.Conversation
	for _, f := range s.convs {
		c := f.Conversation
		if !s.searched(c.FolderID) || !all(tests, f) {
			continue
		}
		if mail.ByMessage(ctx) {
			for _, m := range f.Messages {
				if s.searched(m.FolderID) && len(out) < limit {
					out = append(out, rowOf(f, m))
				}
			}
		} else {
			out = append(out, c)
		}
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func all(tests []func(f mail.Thread) bool, f mail.Thread) bool {
	for _, t := range tests {
		if !t(f) {
			return false
		}
	}
	return true
}

// searchTest is what a folded word of a query asks of a conversation.
func searchTest(t string) func(f mail.Thread) bool {
	value := func(prefix string) (string, bool) {
		v, ok := strings.CutPrefix(t, prefix)
		return v, ok && v != ""
	}
	if v, ok := value("de:"); ok {
		return func(f mail.Thread) bool { return strings.Contains(mail.Fold(f.From+" "+f.Email), v) }
	}
	if v, ok := value("conv:"); ok { // the messages of a conversation, as Zimbra's ConvQuery
		return func(f mail.Thread) bool { return f.ID == v }
	}
	if t == "a:pj" || t == "has:attachment" {
		return func(f mail.Thread) bool { return f.HasAtt }
	}
	if v, ok := value("a:"); ok { // « à: », folded
		return func(f mail.Thread) bool { return strings.Contains(recipientsOf(f), v) }
	}
	if v, ok := value("tofrom:"); ok {
		return func(f mail.Thread) bool {
			return strings.Contains(mail.Fold(f.From+" "+f.Email), v) || strings.Contains(recipientsOf(f), v)
		}
	}
	if v, ok := value("est:"); ok {
		return stateTest(v)
	}
	if t == "is:unread" {
		return stateTest("nonlu")
	}
	if v, ok := value("taille:"); ok {
		n, smaller, ok := mail.ReadSize(v)
		return func(f mail.Thread) bool {
			size := sizeOf(f)
			return ok && (smaller && size < n || !smaller && size > n)
		}
	}
	if v, ok := value("pj:"); ok {
		return func(f mail.Thread) bool {
			for _, m := range f.Messages {
				if slices.ContainsFunc(m.Attachments, func(a mail.Attachment) bool { return kindOf(v, a.Type) }) {
					return true
				}
			}
			return false
		}
	}
	if v, ok := value("avant:"); ok {
		day, known := mail.ReadDate(v, time.Now())
		return func(f mail.Thread) bool { return !known || f.Date.Before(day) }
	}
	if v, ok := value("apres:"); ok {
		day, known := mail.ReadDate(v, time.Now())
		return func(f mail.Thread) bool { return !known || f.Date.After(day) }
	}
	if v, ok := value("inid:"); ok {
		return func(f mail.Thread) bool { return f.FolderID == v }
	}
	if v, ok := value("etiquette:"); ok {
		v = strings.Trim(v, `"`)
		return func(f mail.Thread) bool { return hasTag(f.Conversation, v) }
	}
	return func(f mail.Thread) bool { return strings.Contains(mail.Fold(f.From+" "+f.Subject+" "+f.Snippet), t) }
}

// stateTest is a state of est:, as far as the demo keeps it.
func stateTest(v string) func(f mail.Thread) bool {
	switch v {
	case "nonlu":
		return func(f mail.Thread) bool { return f.Unread }
	case "lu":
		return func(f mail.Thread) bool { return !f.Unread }
	case "suivi":
		return func(f mail.Thread) bool { return f.Flagged }
	case "nonsuivi":
		return func(f mail.Thread) bool { return !f.Flagged }
	case "brouillon":
		return func(f mail.Thread) bool {
			return slices.ContainsFunc(f.Messages, func(m mail.Message) bool { return m.Draft })
		}
	case "envoye":
		return func(f mail.Thread) bool {
			return slices.ContainsFunc(f.Messages, func(m mail.Message) bool { return m.FolderID == "5" })
		}
	case "recu":
		return func(f mail.Thread) bool {
			return slices.ContainsFunc(f.Messages, func(m mail.Message) bool { return m.FolderID != "5" && !m.Draft })
		}
	}
	return func(mail.Thread) bool { return false }
}

// sizeOf is a conversation's size, as far as the demo knows it: its attachments, its subjects and
// its snippets.
func sizeOf(f mail.Thread) int64 {
	var n int64
	for _, m := range f.Messages {
		n += int64(len(m.Subject) + len(m.Snippet))
		for _, a := range m.Attachments {
			if size, _, ok := mail.ReadSize(strings.ReplaceAll(a.Size, " ", "")); ok {
				n += size
			}
		}
	}
	return n
}

// kindOf says whether a MIME type is of a kind of pj:, as the server groups them
// (AttachmentQuery); another kind is a MIME type.
func kindOf(kind, mime string) bool {
	switch kind {
	case "pdf":
		return mime == "application/pdf"
	case "word":
		return strings.Contains(mime, "msword") || strings.Contains(mime, "wordprocessingml")
	case "excel":
		return strings.Contains(mime, "ms-excel") || strings.Contains(mime, "spreadsheetml")
	case "powerpoint", "ppt":
		return strings.Contains(mime, "powerpoint") || strings.Contains(mime, "presentationml")
	case "image", "images":
		return strings.HasPrefix(mime, "image/")
	case "texte":
		return strings.HasPrefix(mime, "text/")
	case "audio", "video":
		return strings.HasPrefix(mime, kind+"/")
	case "zip", "archive":
		return mime == "application/zip" || mime == "application/x-zip-compressed"
	case "mail":
		return mime == "message/rfc822"
	case "invitation":
		return mime == "text/calendar"
	}
	return mime == kind
}

// recipientsOf is what a conversation's messages were sent to, folded, for « à: ».
func recipientsOf(f mail.Thread) string {
	var b strings.Builder
	for _, m := range f.Messages {
		b.WriteString(m.To + " " + m.Cc + " ")
		for _, a := range append(slices.Clone(m.ListTo), m.ListCc...) {
			b.WriteString(a.Name + " " + a.Email + " ")
		}
	}
	return mail.Fold(b.String())
}

// clock is the demo's date: the one New was given, running on from then. A test that gives a date lives in it, whatever the day it runs.
func (s *Store) clock() time.Time { return s.clockBase.Add(time.Since(s.clockStart)) }
