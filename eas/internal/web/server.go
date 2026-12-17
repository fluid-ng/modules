// Package web serves the interface: server-side rendered HTML, fragments for htmx.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"html/template"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/clientaddr"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/office"
)

//go:embed templates/*.html
var templatesFS embed.FS

//go:embed static
var staticFS embed.FS

// Server serves the front under a prefix (for example « /ng »).
type Server struct {
	step   int // conversations loaded at a time
	store  mail.Store
	auth   mail.Auth // nil when the source has no session (demo)
	prefix string
	now    func() time.Time
	tpl    *template.Template
	log    *slog.Logger

	office       *office.Office // nil: editing goes through Zimbra's extension, if it has one
	officeClient *http.Client
	eventPace    time.Duration
	streams      streamCount

	clients *clientaddr.Resolver // who the client is, behind reverse proxies
	logins  *loginLimiter
}

// New prepares the server. The templates are parsed once, at startup.
func New(store mail.Store, prefix string, log *slog.Logger) (*Server, error) {
	s := &Server{step: 100, eventPace: eventPace, store: store, prefix: strings.TrimRight(prefix, "/"), now: time.Now, log: log, clients: clientaddr.New(log)}
	s.auth, _ = store.(mail.Auth)
	s.logins = newLoginLimiter(func() time.Time { return s.now() })
	t, err := template.New("").Funcs(template.FuncMap{
		"plusun":    func(i int) int { return i + 1 },
		"p":         func(path string) string { return s.prefix + path },
		"corbeille": func(folder string) bool { return folder == mail.FolderTrashed },
		// nouveaudepuis opens the composer from a folder: a persona's rule may name it.
		"nouveaudepuis": func(folder string) string {
			if folder == "" {
				return s.prefix + "/nouveau"
			}
			return s.prefix + "/nouveau?d=" + url.QueryEscape(folder)
		},
		"tacheDepuis": s.taskFromMailLink,
		// lien writes an address that ends with an identifier. That of a shared item contains
		// « : », which html/template would take for a URL scheme if it wrote it alone.
		"lien":      func(path, id string) template.URL { return template.URL(s.prefix + path + url.PathEscape(id)) },
		"quand":     s.when,
		"quandLong": s.whenLong,
		"avatar":    avatar,
		"noms":      names,
		"droits":    mail.RightsLabel,
		"initiales": func(a string) string { return mail.Initials("", a) },
		"valsnom": func(name string) string {
			b, _ := json.Marshal(map[string]string{"nom": name})
			return string(b)
		},
		"valsacces": func(id string) string {
			b, _ := json.Marshal(map[string]string{"zid": id})
			return string(b)
		},
		"nav":       viewNav,
		"navroot":   navRoot,
		"intrash":   inTrash,
		"navcarnet": viewNavAddressBook,
		"navliste":  viewNavList,
		"requeteMembres": func(l []mail.Member) template.URL {
			q := url.Values{}
			for _, m := range l {
				if m.Email != "" {
					q.Add("a", valueAddress(mail.Address{Name: m.Name, Email: m.Email}))
				}
			}
			return template.URL(q.Encode())
		},
		"reponse":        mail.LabelResponse,
		"carte":          s.cardInvitation,
		"cartepartage":   cardShare,
		"navfichiers":    viewNavFiles,
		"octets":         mail.Size,
		"boutonsreponse": buttonsResponse,
		"repondu":        repliedTo,
		"dispo": func(d string) string {
			return map[string]string{"F": "Libre", "T": "Provisoire", "O": "Absent"}[d]
		},
		"contient":   func(l []string, v string) bool { return slices.Contains(l, v) },
		"initialesM": func(m mail.Member) string { return mail.Initials(m.Name, m.Email) },
		"dateCourte": func(d string) string {
			if t, err := time.Parse("2006-01-02", d); err == nil {
				return t.Format("02/01/2006")
			}
			return d
		},
		"valeurA": func(c mail.Contact) string { return valueAddress(mail.Address{Name: c.Label(), Email: c.Email()}) },
		"emailDe": func(l []string, i int) string {
			if i < len(l) {
				return l[i]
			}
			return ""
		},
		"go":        inGo,
		"icone":     icon,
		"sauf":      func(a, b string) bool { return a != b },
		"egal":      func(a, b string) bool { return a == b },
		"join":      strings.Join,
		"pluriel":   func(n int) bool { return n > 1 },
		"msg":       viewMessage,
		"rcp":       func(field string, a mail.Address) RcpView { return RcpView{Field: field, Address: a} },
		"feuille":   hasItsSheet,
		"suivi":     func(action string, f bool) FlaggedView { return FlaggedView{Action: action, Flagged: f} },
		"boutonlu":  func(action string, n bool) ReadView { return ReadView{Action: action, Unread: n} },
		"etiquette": func(action string, t []mail.Tag) TagView { return TagView{Action: action, Tags: t} },
		"nomstags":  namesTags,
		"valstag":   valsRetrait,
		"bloquees": func(html string) bool {
			_, b := clean(html, false)
			return b
		},
	}).ParseFS(templatesFS, "templates/*.html")
	if err != nil {
		return nil, err
	}
	s.tpl = t
	return s, nil
}

// Handler returns the router, security headers included.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(staticFS, "static")
	mux.Handle("GET "+s.prefix+"/static/", http.StripPrefix(s.prefix+"/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET "+s.prefix+"/connexion", s.signIn)
	mux.HandleFunc("POST "+s.prefix+"/connexion", s.signIn)
	mux.HandleFunc("POST "+s.prefix+"/connexion/code", s.secondFactor)
	mux.HandleFunc("POST "+s.prefix+"/connexion/activation", s.finishEnrolment)
	mux.HandleFunc("POST "+s.prefix+"/deconnexion", s.signOut)
	mux.HandleFunc("GET "+s.prefix+"/{$}", s.require(s.box))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}", s.require(s.box))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/plus", s.require(s.plus))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/m/{id}", s.require(s.box))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}", s.require(s.message))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/corps", s.require(s.body))
	mux.HandleFunc("POST "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/invitation", s.require(s.respondFromMessage))
	mux.HandleFunc("POST "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/partage", s.require(s.acceptShare))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/pj/{part}", s.require(s.attachment))
	mux.HandleFunc("POST "+s.prefix+"/d/{dossier}/m/{id}/action", s.require(s.action))
	mux.HandleFunc("GET "+s.prefix+"/nouveau", s.require(s.newItem))
	mux.HandleFunc("POST "+s.prefix+"/redaction/brouillon", s.require(s.save))
	mux.HandleFunc("POST "+s.prefix+"/redaction/envoyer", s.require(s.submit))
	mux.HandleFunc("POST "+s.prefix+"/redaction/rapide", s.require(s.quick))
	mux.HandleFunc("POST "+s.prefix+"/redaction/abandonner", s.require(s.abandon))
	mux.HandleFunc("POST "+s.prefix+"/redaction/joindre", s.require(s.attach))
	mux.HandleFunc("GET "+s.prefix+"/suggestions", s.require(s.contacts))
	mux.HandleFunc("POST "+s.prefix+"/regle", s.require(s.rule))
	mux.HandleFunc("GET "+s.prefix+"/reglages", s.require(s.settings))
	mux.HandleFunc("GET "+s.prefix+"/reglages/{section}", s.require(s.settings))
	mux.HandleFunc("POST "+s.prefix+"/reglages/{section}", s.require(s.writeSettings))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/activer", s.require(s.securityEnable))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/confirmer", s.require(s.securityConfirm))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/desactiver", s.require(s.securityDisable))
	mux.HandleFunc("GET "+s.prefix+"/reglages/securite/codes", s.require(s.securityCodes))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/codes", s.require(s.securityNewCodes))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/applications", s.require(s.securityNewApp))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/applications/revoquer", s.require(s.securityRevokeApp))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/appareils", s.require(s.securityDevices))
	mux.HandleFunc("GET "+s.prefix+"/reglages/personas/modifier", s.require(s.personaForm))
	mux.HandleFunc("POST "+s.prefix+"/reglages/personas", s.require(s.savePersona))
	mux.HandleFunc("POST "+s.prefix+"/reglages/personas/supprimer", s.require(s.deletePersona))
	mux.HandleFunc("GET "+s.prefix+"/reglages/signatures/modifier", s.require(s.signatureForm))
	mux.HandleFunc("POST "+s.prefix+"/reglages/signatures", s.require(s.saveSignature))
	mux.HandleFunc("POST "+s.prefix+"/reglages/signatures/supprimer", s.require(s.deleteSignature))
	mux.HandleFunc("GET "+s.prefix+"/reglages/regles/modifier", s.require(s.formRule))
	mux.HandleFunc("POST "+s.prefix+"/reglages/regles", s.require(s.saveRule))
	mux.HandleFunc("POST "+s.prefix+"/reglages/regles/action", s.require(s.actRule))
	mux.HandleFunc("GET "+s.prefix+"/reglages/regles/appliquer", s.require(s.applyRuleForm))
	mux.HandleFunc("POST "+s.prefix+"/reglages/regles/appliquer", s.require(s.applyRule))
	mux.HandleFunc("POST "+s.prefix+"/confiance", s.require(s.trust))
	mux.HandleFunc("POST "+s.prefix+"/dossiers", s.require(s.newFolder))
	mux.HandleFunc("POST "+s.prefix+"/dossiers/{id}/renommer", s.require(s.renameFolder))
	mux.HandleFunc("POST "+s.prefix+"/dossiers/{id}/action", s.require(s.actFolder))
	mux.HandleFunc("GET "+s.prefix+"/contacts", s.require(s.contactsHome))
	mux.HandleFunc("POST "+s.prefix+"/contacts/carnets", s.require(s.newAddressBook))
	mux.HandleFunc("GET "+s.prefix+"/contacts/c/{carnet}", s.require(s.addressBook))
	mux.HandleFunc("GET "+s.prefix+"/contacts/c/{carnet}/plus", s.require(s.contactsContinued))
	mux.HandleFunc("POST "+s.prefix+"/contacts/c/{carnet}", s.require(s.saveContact))
	mux.HandleFunc("GET "+s.prefix+"/contacts/c/{carnet}/nouveau", s.require(s.formContact))
	mux.HandleFunc("GET "+s.prefix+"/contacts/c/{carnet}/export.vcf", s.require(s.exportAddressBook))
	mux.HandleFunc("POST "+s.prefix+"/contacts/c/{carnet}/import", s.require(s.importAddressBook))
	mux.HandleFunc("GET "+s.prefix+"/contacts/c/{carnet}/f/{id}", s.require(s.card))
	mux.HandleFunc("POST "+s.prefix+"/contacts/c/{carnet}/f/{id}", s.require(s.saveContact))
	mux.HandleFunc("GET "+s.prefix+"/contacts/c/{carnet}/f/{id}/modifier", s.require(s.formContact))
	mux.HandleFunc("POST "+s.prefix+"/contacts/c/{carnet}/f/{id}/action", s.require(s.actContact))
	mux.HandleFunc("GET "+s.prefix+"/agenda", s.require(s.calendar))
	mux.HandleFunc("GET "+s.prefix+"/agenda/nouveau", s.require(s.newEvent))
	mux.HandleFunc("POST "+s.prefix+"/agenda/evenements", s.require(s.saveEvent))
	mux.HandleFunc("POST "+s.prefix+"/agenda/agendas", s.require(s.newCalendar))
	mux.HandleFunc("POST "+s.prefix+"/agenda/corbeille/vider", s.require(s.emptyTrash(nil, s.store.Calendars)))
	mux.HandleFunc("POST "+s.prefix+"/contacts/corbeille/vider", s.require(s.emptyTrash(s.trashedContacts, s.store.AddressBooks)))
	mux.HandleFunc("POST "+s.prefix+"/taches/corbeille/vider", s.require(s.emptyTrash(s.trashedTasks, s.store.ListsTasks)))
	mux.HandleFunc("POST "+s.prefix+"/fichiers/corbeille/vider", s.require(s.emptyTrash(s.trashedFiles, s.store.FoldersFiles)))
	// Called by Document Server, without a session: the address itself is the proof.
	mux.HandleFunc("GET "+s.prefix+"/office/content/{access}", s.officeContent)
	mux.HandleFunc("POST "+s.prefix+"/office/callback/{access}", s.officeCallback)
	mux.HandleFunc("GET "+s.prefix+"/evenements", s.require(s.events))
	mux.HandleFunc("GET "+s.prefix+"/fichiers", s.require(s.filesHome))
	mux.HandleFunc("GET "+s.prefix+"/fichiers/d/{dossier}", s.require(s.folderFiles))
	mux.HandleFunc("GET "+s.prefix+"/fichiers/d/{dossier}/plus", s.require(s.filesContinued))
	mux.HandleFunc("POST "+s.prefix+"/fichiers/d/{dossier}/deposer", s.require(s.uploadFile))
	mux.HandleFunc("POST "+s.prefix+"/fichiers/d/{dossier}/dossier", s.require(s.newFolderFiles))
	mux.HandleFunc("POST "+s.prefix+"/fichiers/d/{dossier}/creer", s.require(s.createDocument))
	mux.HandleFunc("GET "+s.prefix+"/fichiers/d/{dossier}/etat", s.require(s.filesState))
	mux.HandleFunc("GET "+s.prefix+"/fichiers/d/{dossier}/f/{id}", s.require(s.file))
	mux.HandleFunc("GET "+s.prefix+"/fichiers/d/{dossier}/f/{id}/contenu", s.require(s.contentFile))
	mux.HandleFunc("GET "+s.prefix+"/fichiers/d/{dossier}/f/{id}/editer", s.require(s.editFile))
	mux.HandleFunc("POST "+s.prefix+"/fichiers/d/{dossier}/f/{id}/version", s.require(s.versionFile))
	mux.HandleFunc("POST "+s.prefix+"/fichiers/d/{dossier}/f/{id}/renommer", s.require(s.renameFile))
	mux.HandleFunc("POST "+s.prefix+"/fichiers/d/{dossier}/f/{id}/action", s.require(s.actFile))
	mux.HandleFunc("POST "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/pj/{part}/fichiers", s.require(s.saveAttachment))
	mux.HandleFunc("GET "+s.prefix+"/taches", s.require(s.tasksHome))
	mux.HandleFunc("POST "+s.prefix+"/taches/listes", s.require(s.newList))
	mux.HandleFunc("GET "+s.prefix+"/taches/l/{liste}", s.require(s.listTasks))
	mux.HandleFunc("POST "+s.prefix+"/taches/l/{liste}", s.require(s.saveTask))
	mux.HandleFunc("GET "+s.prefix+"/taches/l/{liste}/nouvelle", s.require(s.newTask))
	mux.HandleFunc("GET "+s.prefix+"/taches/l/{liste}/t/{id}", s.require(s.task))
	mux.HandleFunc("POST "+s.prefix+"/taches/l/{liste}/t/{id}", s.require(s.persistTask))
	mux.HandleFunc("GET "+s.prefix+"/taches/l/{liste}/t/{id}/modifier", s.require(s.editTask))
	mux.HandleFunc("POST "+s.prefix+"/taches/l/{liste}/t/{id}/action", s.require(s.actTask))
	mux.HandleFunc("POST "+s.prefix+"/agenda/dispos", s.require(s.availabilities))
	mux.HandleFunc("POST "+s.prefix+"/agenda/a/{id}/coche", s.require(s.tickCalendar))
	mux.HandleFunc("GET "+s.prefix+"/agenda/e/{id}", s.require(s.cardEvent))
	mux.HandleFunc("POST "+s.prefix+"/agenda/e/{id}", s.require(s.saveEvent))
	mux.HandleFunc("GET "+s.prefix+"/agenda/e/{id}/modifier", s.require(s.editEvent))
	mux.HandleFunc("POST "+s.prefix+"/agenda/e/{id}/horaire", s.require(s.moveEvent))
	mux.HandleFunc("POST "+s.prefix+"/agenda/e/{id}/supprimer", s.require(s.deleteEvent))
	mux.HandleFunc("POST "+s.prefix+"/agenda/e/{id}/reponse", s.require(s.respondEvent))
	mux.HandleFunc("GET "+s.prefix+"/partage/{id}", s.require(s.sharePage))
	mux.HandleFunc("POST "+s.prefix+"/partage/{id}", s.require(s.share))
	mux.HandleFunc("POST "+s.prefix+"/partage/{id}/retirer", s.require(s.removeAccess))
	mux.HandleFunc("POST "+s.prefix+"/etiquettes", s.require(s.newTag))
	mux.HandleFunc("POST "+s.prefix+"/etiquettes/{id}/renommer", s.require(s.renameTag))
	mux.HandleFunc("POST "+s.prefix+"/etiquettes/{id}/supprimer", s.require(s.deleteTag))
	mux.HandleFunc("POST "+s.prefix+"/d/{dossier}/lu", s.require(s.allRead))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/etat", s.require(s.state))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/original", s.require(s.original))
	mux.HandleFunc("GET "+s.prefix+"/palette", s.require(s.palette))
	mux.HandleFunc("GET "+s.prefix+"/recherche", s.require(s.search))
	return s.withClient(security(s.prefix, limitForms(mux)))
}

// View is what the templates receive.
type View struct {
	Folders     []mail.Folder
	Folder      mail.Folder
	List        []mail.Conversation
	Current     *mail.Thread
	Selection   string
	Filter      mail.Filter
	Fingerprint string // changes when the list changes: see state
	Start       int    // rank of the first conversation of the list
	Plus        int    // rank of the continuation, if there is one
	Query       string
	Module      string // agenda, contacts, tasks or files; empty for mail
	CSRF        string
	Info        mail.Info
	Compose     *ComposeView // panel open from the start (without JavaScript, or direct link)
	// What changes in the open message without having to send it again.
	UpdateFlagged *FlaggedView
	UpdateRead    *ReadView
	UpdateTag     *TagView
	Account       string // account address, for the bar
	Initials      string
	Session       bool // a session to close: logout button
}

// ListID tells what the list shows: a folder, or the results of a search. The View's folder remains
// that of the open conversation, which can come from anywhere.
func (v View) ListID() string {
	if v.Query != "" {
		return "recherche"
	}
	return v.Folder.ID
}

// ListName is the title of the list.
func (v View) ListName() string {
	if v.Query != "" {
		return titleSearch(v.Query)
	}
	return v.Folder.Name
}

// NameFolder gives the name of a folder: a search mixes several folders.
func (v View) NameFolder(id string) string {
	for _, d := range v.Folders {
		if d.ID == id {
			return d.Name
		}
	}
	return ""
}

// continued is what keeps the list's context in a conversation's address.
func (v View) continued() string {
	switch {
	case v.Query != "":
		return "?r=" + url.QueryEscape(v.Query)
	case v.Filter != "":
		return "?f=" + string(v.Filter)
	}
	return ""
}

// MessageView is a message of the thread, with the address used to expand it and to serve its body.
type MessageView struct {
	mail.Message
	Link string
}

// RcpView is a recipient badge.
type RcpView struct {
	Field string
	mail.Address
}

// Value is what its hidden field carries.
func (v RcpView) Value() string { return valueAddress(v.Address) }

func viewMessage(base string, m mail.Message) MessageView {
	return MessageView{Message: m, Link: base + "/msg/" + m.ID}
}

// view prepares a view with what every whole page displays: CSRF token and account.
func (s *Server) view(w http.ResponseWriter, r *http.Request) View {
	c := s.account(r)
	return View{CSRF: tokenCSRF(w, r), Account: c, Initials: initialsAccount(c), Session: s.auth != nil}
}

// open loads the selected conversation and marks it as read. It says whether it has just turned
// read: the list and the counters have then changed.
func (s *Server) open(ctx context.Context, v *View) (bool, error) {
	f, err := s.store.Thread(ctx, v.Selection, v.Folder.ID)
	if err != nil {
		return false, err
	}
	v.Current = f
	s.markTrustedSenders(ctx, f.Messages)
	if !f.Unread {
		return false, nil
	}
	if err := s.store.Act(ctx, f.ID, mail.Read, ""); err != nil {
		if errors.Is(err, mail.ErrRefused) {
			return false, nil // read-only share: it can be read, without being able to mark it
		}
		return false, err
	}
	f.Unread = false
	return true, nil
}

// box renders the whole page, or only the reading panel for an htmx request.
// Opening an unread conversation marks it as read: the list and the counters are then
// sent back out of band.
func (s *Server) box(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	folderID := r.PathValue("dossier")
	if folderID == "" {
		folderID = "2"
	}
	v := s.view(w, r)
	v.Selection, v.Folder = r.PathValue("id"), mail.Folder{ID: folderID}
	v.Filter = mail.ReadFilter(r.URL.Query().Get("f"))
	v.Query = strings.TrimSpace(r.URL.Query().Get("r")) // conversation opened from a search
	v.Start = max(0, wholeOf(r.URL.Query().Get("debut")))
	// maj=1: a send or a draft has just changed the list and the counters.
	update := r.URL.Query().Get("maj") == "1"
	fragment := r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-Target") == "lecture"
	if v.Selection != "" {
		becomesRead, err := s.open(ctx, &v)
		if update && errors.Is(err, mail.ErrNotFound) {
			// The draft being viewed has just been sent: we go back to the folder.
			v.Selection, err = "", nil
			w.Header().Set("HX-Push-Url", s.prefix+"/d/"+folderID)
		}
		if err != nil {
			s.failure(w, r, err)
			return
		}
		if v.Current != nil {
			if err := s.unfold(ctx, v.Current, r.PathValue("msg")); err != nil {
				s.failure(w, r, err)
				return
			}
		}
		if fragment && !becomesRead && !update {
			s.render(w, "lecture", v)
			return
		}
	}
	if fragment {
		if err := s.autocomplete(ctx, &v); err != nil {
			s.failure(w, r, err)
			return
		}
		s.render(w, "apres-action", v)
		return
	}
	if err := s.autocomplete(ctx, &v); err != nil {
		s.failure(w, r, err)
		return
	}
	s.loadInfo(ctx, &v)
	s.render(w, "page", v)
}

// loadInfo reads the quota, for the whole page. Its failure must not prevent reading one's mail:
// the quota is not displayed, that is all.
func (s *Server) loadInfo(ctx context.Context, v *View) {
	i, err := s.store.Info(ctx)
	if err != nil {
		s.log.Warn("infos du compte", "err", err)
		return
	}
	v.Info = i
}

// unfold loads a collapsed message of the thread; without an identifier, it does nothing.
func (s *Server) unfold(ctx context.Context, f *mail.Thread, id string) error {
	for i := range f.Messages {
		if m := &f.Messages[i]; id != "" && m.ID == id && !m.Charge {
			full, err := s.store.Message(ctx, id)
			if err != nil {
				return err
			}
			*m = *full
			s.markTrustedSenders(ctx, f.Messages[i:i+1])
		}
	}
	return nil
}

// markTrustedSenders flags trusted senders. Reading their images only matters for an open HTML
// message; an unreadable list simply leaves the images blocked.
func (s *Server) markTrustedSenders(ctx context.Context, l []mail.Message) {
	if !slices.ContainsFunc(l, func(m mail.Message) bool { return m.HTML != "" }) {
		return
	}
	trustedSenders, err := s.store.TrustedSenders(ctx)
	if err != nil {
		s.log.Warn("expéditeurs de confiance", "err", err)
		return
	}
	for i := range l {
		l[i].Trusted = mail.IsTrusted(trustedSenders, l[i].Email)
	}
}

// message expands a collapsed message of the thread. htmx receives its content, and the message
// remains collapsible without a new request; without JavaScript, the link remains a real link and
// the page comes back with this message open.
func (s *Server) message(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("HX-Request") != "true" {
		s.box(w, r)
		return
	}
	m, err := s.store.Message(r.Context(), r.PathValue("msg"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	un := []mail.Message{*m}
	s.markTrustedSenders(r.Context(), un)
	base := s.prefix + "/d/" + r.PathValue("dossier") + "/m/" + r.PathValue("id")
	s.render(w, "contenu", viewMessage(base, un[0]))
}

// autocomplete loads the sidebar and the list of the view's folder.
func (s *Server) autocomplete(ctx context.Context, v *View) error {
	folderID := v.Folder.ID
	var err error
	if v.Folders, err = s.store.Folders(ctx); err != nil {
		return err
	}
	found := false
	for _, d := range v.Folders {
		if d.ID == folderID {
			v.Folder, found = d, true
		}
	}
	// A list without a folder would be an empty page: a bookmark to a removed share, for example.
	if !found && v.Selection == "" && v.Query == "" {
		return mail.ErrNotFound
	}
	// An open conversation, on the other hand, is shown in the folder where it really is.
	if !found && v.Current != nil && v.Query == "" {
		if i := slices.IndexFunc(v.Folders, func(d mail.Folder) bool { return d.ID == v.Current.FolderID }); i >= 0 {
			v.Folder, folderID, found = v.Folders[i], v.Folders[i].ID, true
		}
	}
	if !found {
		v.Folder.Name = "Courrier"
	}
	v.Folder.ID = folderID
	return s.loadList(ctx, v)
}

// loadList reads one page of the list, plus one conversation: that is what says whether there is a
// continuation.
func (s *Server) loadList(ctx context.Context, v *View) error {
	if v.Query != "" {
		list, err := s.store.Search(ctx, v.Query, 100)
		if err != nil {
			return err
		}
		v.List, v.Fingerprint = list, fingerprint(list)
		return nil
	}
	list, err := s.store.List(ctx, v.Folder.ID, v.Filter, v.Start, s.step+1)
	if err != nil {
		return err
	}
	if len(list) > s.step {
		list, v.Plus = list[:s.step], v.Start+s.step
	}
	v.List = list
	v.Fingerprint = fingerprint(list)
	return nil
}

// fingerprint summarizes what the list displays: it is sent back only if it has changed.
func fingerprint(l []mail.Conversation) string {
	h := fnv.New32a()
	for _, c := range l {
		_, _ = fmt.Fprintf(h, "%s|%t|%t|%d|%s;", c.ID, c.Unread, c.Flagged, c.Count, namesTags(c.Tags))
	}
	return strconv.FormatUint(uint64(h.Sum32()), 36)
}

// state answers the periodic poll: nothing if the list has not changed, otherwise the list, the
// sidebar and the counters, out of band. The reading in progress is never touched.
func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	v := View{Folder: mail.Folder{ID: r.PathValue("dossier")}, Filter: mail.ReadFilter(r.URL.Query().Get("f")), Selection: r.URL.Query().Get("sel")}
	if err := s.autocomplete(r.Context(), &v); err != nil {
		s.failure(w, r, err)
		return
	}
	if v.Fingerprint == r.URL.Query().Get("v") {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.render(w, "liste-a-jour", v)
}

// plus serves the rest of the list, when the bottom is reached.
func (s *Server) plus(w http.ResponseWriter, r *http.Request) {
	v := View{Folder: mail.Folder{ID: r.PathValue("dossier")}, Filter: mail.ReadFilter(r.URL.Query().Get("f")), Start: max(0, wholeOf(r.URL.Query().Get("debut")))}
	if err := s.loadList(r.Context(), &v); err != nil {
		s.failure(w, r, err)
		return
	}
	s.render(w, "lignes", v)
}

func wholeOf(t string) int {
	n, _ := strconv.Atoi(t)
	return n
}

func (s *Server) render(w http.ResponseWriter, name string, v any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tpl.ExecuteTemplate(w, name, v); err != nil {
		s.log.Error("rendu", "gabarit", name, "err", err)
	}
}

func (s *Server) failure(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, mail.ErrSession) {
		s.toSignIn(w, r)
		return
	}
	// The browser gave up, most often because a keystroke replaced the request.
	if errors.Is(err, context.Canceled) {
		return
	}
	code := http.StatusInternalServerError
	title := "Le serveur de messagerie n’a pas pu répondre"
	if errors.Is(err, mail.ErrNotFound) {
		code, title = http.StatusNotFound, "Cette page n’existe plus"
	} else if errors.Is(err, mail.ErrRefused) {
		code, title = http.StatusForbidden, "Vous n’avez pas ce droit sur ce dossier partagé."
	} else {
		s.log.Warn("requête", "err", err)
	}
	if r.Header.Get("HX-Request") == "true" {
		http.Error(w, title, code) // announced by the interface
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	s.render(w, "erreur", title)
}

// refuse says why a request is not accepted: in the interface when it comes from a script, on a
// page otherwise.
func (s *Server) refuse(w http.ResponseWriter, r *http.Request, message string) {
	if r.Header.Get("HX-Request") == "true" {
		http.Error(w, message, http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusUnprocessableEntity)
	s.render(w, "erreur", message)
}

// goTo sends the browser to a page once the request is done.
func (s *Server) goTo(w http.ResponseWriter, r *http.Request, target string) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", target)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// when displays a date like an inbox: the time today, « Hier », the day of the week, otherwise the
// short date.
func (s *Server) when(t time.Time) string {
	n := s.now()
	ay, am, ad := n.Date()
	ty, tm, td := t.Date()
	days := int(time.Date(ay, am, ad, 0, 0, 0, 0, n.Location()).Sub(time.Date(ty, tm, td, 0, 0, 0, 0, n.Location())).Hours() / 24)
	switch {
	case days == 0:
		return t.Format("15:04")
	case days == 1:
		return "Hier"
	case days < 7:
		return [...]string{"Dim.", "Lun.", "Mar.", "Mer.", "Jeu.", "Ven.", "Sam."}[t.Weekday()]
	default:
		return t.Format("2") + " " + [...]string{"janv.", "févr.", "mars", "avr.", "mai", "juin", "juil.", "août", "sept.", "oct.", "nov.", "déc."}[t.Month()-1]
	}
}

var (
	daysLong  = [...]string{"Dimanche", "Lundi", "Mardi", "Mercredi", "Jeudi", "Vendredi", "Samedi"}
	monthLong = [...]string{"janvier", "février", "mars", "avril", "mai", "juin", "juillet", "août", "septembre", "octobre", "novembre", "décembre"}
)

// whenLong writes a date in full, for a message's header.
func (s *Server) whenLong(t time.Time) string {
	n := s.now()
	ay, am, ad := n.Date()
	ty, tm, td := t.Date()
	days := int(time.Date(ay, am, ad, 0, 0, 0, 0, n.Location()).Sub(time.Date(ty, tm, td, 0, 0, 0, 0, n.Location())).Hours() / 24)
	hour := t.Format("15:04")
	switch {
	case days == 0:
		return "Aujourd’hui, " + hour
	case days == 1:
		return "Hier, " + hour
	case days > 1 && days < 7:
		return daysLong[t.Weekday()] + ", " + hour
	case ty == ay:
		return t.Format("2") + " " + monthLong[tm-1] + ", " + hour
	}
	return t.Format("2") + " " + monthLong[tm-1] + " " + t.Format("2006") + ", " + hour
}

// avatar chooses a stable tint for an address: someone is recognized from one row to the next.
func avatar(email string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.ToLower(email)))
	return "av-c" + strconv.Itoa(int(h.Sum32()%8))
}

// NavView is a folder row in the sidebar.
type NavView struct {
	mail.Folder
	Current  bool
	AActions bool
	Folds    bool // the line folds what stands under it
}

func viewNav(f mail.Folder, current string) NavView {
	v := NavView{Folder: f, Current: f.ID == current, AActions: len(actionsFolder(f)) > 0}
	if f.Trash && f.Short != "" {
		v.Name, v.Depth = f.Short, f.Depth+1 // under the Trash row, the path tells nothing
	}
	return v
}

// navRoot is a line at the top of the sidebar. The Trash folds the folders it holds.
func navRoot(f mail.Folder, current string, trashed []mail.Folder) NavView {
	v := viewNav(f, current)
	v.Folds = f.Icon == "trash" && len(trashed) > 0
	return v
}

// inTrash lists the folders under the Trash.
func inTrash(folders []mail.Folder) []mail.Folder {
	return slices.DeleteFunc(slices.Clone(folders), func(f mail.Folder) bool { return !f.Trash })
}

// namesTags writes the labels for the browser. The comma cannot be in a name.
func namesTags(t []mail.Tag) string {
	n := make([]string, len(t))
	for i, e := range t {
		n[i] = e.Name
	}
	return strings.Join(n, ",")
}

// valsRetrait are the parameters of a label's ×.
func valsRetrait(name string) string {
	b, _ := json.Marshal(map[string]string{"op": string(mail.RemoveTag), "cible": name})
	return string(b)
}

// names writes a list of recipients on one line.
func names(l []mail.Address) string {
	n := make([]string, len(l))
	for i, a := range l {
		n[i] = a.Label()
	}
	return strings.Join(n, ", ")
}

// inGo writes a size in Go or Mo, the French way.
func inGo(o int64) string {
	switch {
	case o >= 1<<30:
		return strings.Replace(strconv.FormatFloat(float64(o)/(1<<30), 'f', 1, 64), ".", ",", 1) + " Go"
	case o >= 1<<20:
		return strconv.FormatInt(o>>20, 10) + " Mo"
	}
	return strconv.FormatInt(o>>10, 10) + " Ko"
}

// A form is read as soon as something asks for one of its fields, and the CSRF check does, before
// anything else is known about the request. A multipart body then takes up to 32 MB of memory and
// goes on to the disk, and a body can stall. Raw uploads are left alone: they flow through to
// Zimbra, and nothing here keeps them.
const (
	maxMultipartBody = 33 << 20 // the composer takes 32 MB
	maxFormTime      = 3 * time.Minute
)

func limitForms(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		multipart := strings.HasPrefix(kind, "multipart/")
		if multipart || kind == "application/x-www-form-urlencoded" {
			// Not ReadTimeout: it would also end the event streams, which hold no body.
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(maxFormTime))
		}
		if multipart {
			r.Body = http.MaxBytesReader(w, r.Body, maxMultipartBody)
		}
		next.ServeHTTP(w, r)
	})
}

// security sets the common headers: a strict CSP (no inline script, no third-party domain), no
// iframe of our interface elsewhere, no type sniffing.
func security(prefix string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		// htmx and the whole page share their addresses: without Vary, going back can bring out a
		// fragment. And mail has no business in a disk cache.
		if !strings.HasPrefix(r.URL.Path, prefix+"/static/") {
			h.Set("Vary", "HX-Request, HX-Target")
			h.Set("Cache-Control", "no-store")
		}
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; "+
			"frame-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		// The mail body keeps its origin in its iframe (allow-same-origin): its images are not
		// cross-origin to the attachments, and the second policy leaves them alone.
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
		if onHTTPS(r) {
			// Six months, and this host only: subdomains belong to whoever runs them.
			h.Set("Strict-Transport-Security", "max-age=15552000")
		}
		next.ServeHTTP(w, r)
	})
}
