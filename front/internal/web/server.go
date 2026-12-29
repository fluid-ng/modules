// SPDX-License-Identifier: AGPL-3.0-or-later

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
	"log/slog"
	"math"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/httpauth"
	"github.com/fluid-ng/modules/front/internal/httpsec"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/lecture"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/marque"
	"github.com/fluid-ng/modules/front/internal/office"
)

//go:embed templates/*.html
var templatesFS embed.FS

//go:embed static
var staticFS embed.FS

// Server serves the front under a prefix (for example « /ng »).
type Server struct {
	step        int // conversations loaded at a time
	store       mail.Store
	undoer      mail.UndoSender        // the source, when it holds what it sends for the writer to take back
	reorder     mail.FolderReorderer   // the source, when it keeps an order of its own for the folders
	vcardFile   mail.VCardFile         // the source, when it imports a whole vCard file at once
	csvFile     mail.CSVFile           // the source, when it says what became of the records of a CSV file
	hooks       mail.Hooks             // the source, when plugins have points in the client (plugins.go)
	hookRate    hookLimiter            // the calls to plugins, by session
	asides      *asides                // the names of the columns an import left aside, for one reading (aparte.go)
	hookStreams *holds                 // the answers of plugins open at once, by account and in all
	hookTimes   hookTimes              // the delays of a call (plugins.go)
	unsent      mail.InvitationsUnsent // the source, when the attendees of the events it writes are not told
	noAway      any                    // the source, for mail.NoAway, and for mail.NoAnswerNote
	invitedBy   mail.InvitationEvent   // the source when its messages are not events (the core): which event of the calendar an invitation is
	answerer    mail.InvitationReplier // the source when it answers an invitation its calendar does not hold (the core): see the card of a message
	identities  mail.IdentityBased     // the source when its personas are identities (the core's)
	plain       mail.PlainAbsence      // the source when its automatic reply is a message and dates (the core's)
	sieve       mail.SieveRules        // the source when its sorting rules are a Sieve script (the core's)
	cards       mail.SettingsOffered   // the source when it keeps only some of the settings (the core's)
	terms       mail.ShareTerms        // the source, when it says what its shares offer (the rights, and whether it tells the grantee itself)
	photoSetter mail.ContactImages     // the source, when it keeps a record's photo in the record and takes the image itself
	auth        mail.Auth              // nil when the source has no session (demo)
	prefix      string
	now         func() time.Time
	tpl         *i18n.Set
	log         *slog.Logger

	office       *office.Office // nil: editing goes through Zimbra's extension, if it has one
	convert      *http.Client   // fluid-ng-convert, by its socket (convert.go): the preview, before Document Server
	gateway      *http.Client   // fluid-ng-gateway, by its socket front.sock (passerelle.go): the connected applications
	previews     *previewCache  // the PDFs fluid-ng-convert made, kept a moment
	converting   *convertSlots  // the conversions in flight
	images       *imageProxy    // nil: remote images, once asked for, load from their server
	static       staticFiles    // the interface's files, with their ETag and their gzipped copy (statiques.go)
	officeClient *http.Client
	eventPace    time.Duration
	importMax    int64     // the largest archive an import takes (tgz.go)
	streams      *holds    // event streams (events.go), per account (plafonds.go)
	uploads      *holds    // raw bodies but archives
	imports      *holds    // archive imports
	callbacks    *holds    // Document Server's reports, for the whole front (office.go)
	refused      *quietLog // Document Server's refused reports, at most a line a minute for each reason

	proxies      []netip.Prefix // reverse proxies allowed to name the client
	trustUnix    bool           // and whoever comes by a local socket (-proxy unix)
	proxyWarning sync.Once
	reauth       mail.Reauther               // the source asks a recent proof for some gestures: nil if it never does
	keepLoopback bool                        // KeepLoopback
	upstream     func(context.Context) error // says whether the mail server answers: /healthz/zimbra
	kept         upstreamKept                // its answer, kept for the health socket (sante.go)
	seal         *httpsec.Seal               // the session's cookie (session.go)
	https        bool                        // reached over HTTPS only (UseHTTPS)
	measure      bool                        // each answer says its calls to Zimbra (UseMeasure)
	logins       *httpsec.LoginLimiter
	names        signedNames           // the forms of names that signed in here (limiter.go)
	sources      sourcePolicy          // the servers external accounts may reach (sources.go)
	remote       *httpsec.LoginLimiter // how often they are made to (comptes_externes.go)

	classic string     // where the sign-in page sends people who want the Classic client; empty: no link
	source  SourceLink // the « Code source » link of the help and of the sign-in page (source.go)
	version string     // the front's version, shown in the help to a signed-in user only; empty: none (source.go)

	clients *Clients // the server's public names, for the mail clients' profiles (clients.go); nil: none
}

// UseClassic offers a link to Zimbra's Classic client on the sign-in page. The address is a path
// on the same origin (the front then shares Zimbra's host, under its prefix): a link elsewhere
// would make the page a way to send people to another site.
func (s *Server) UseClassic(path string) error {
	if path == "" {
		s.classic = ""
		return nil
	}
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "\\\r\n\t ") {
		return fmt.Errorf("%q: a path on the same origin, starting with a single /", path)
	}
	s.classic = path
	return nil
}

// New prepares the server. The templates are parsed once, at startup.
func New(store mail.Store, prefix string, log *slog.Logger) (*Server, error) {
	s := &Server{step: 100, eventPace: eventPace, importMax: defaultImportMax, store: zonedStore{store}, prefix: strings.TrimRight(prefix, "/"), now: time.Now, log: slog.New(quiet{log.Handler()})}
	s.auth, _ = store.(mail.Auth)
	s.undoer, _ = store.(mail.UndoSender)
	s.reorder, _ = store.(mail.FolderReorderer)
	s.photoSetter, _ = store.(mail.ContactImages)
	s.terms, _ = store.(mail.ShareTerms)
	s.vcardFile, _ = store.(mail.VCardFile)
	s.csvFile, _ = store.(mail.CSVFile)
	s.hooks, _ = store.(mail.Hooks)
	s.unsent, _ = store.(mail.InvitationsUnsent)
	s.noAway = store
	s.invitedBy, _ = store.(mail.InvitationEvent)
	s.answerer, _ = store.(mail.InvitationReplier)
	s.identities, _ = store.(mail.IdentityBased)
	s.plain, _ = store.(mail.PlainAbsence)
	s.sieve, _ = store.(mail.SieveRules)
	s.cards, _ = store.(mail.SettingsOffered)
	s.reauth, _ = store.(mail.Reauther)
	if err := s.UseSessionKeys(newSessionKey()); err != nil {
		return nil, err
	}
	s.logins = newLoginLimiter(func() time.Time { return s.now() })
	s.streams = newHolds(maxStreams, maxAllStreams)
	s.uploads = newHolds(maxUploads, maxAllUploads)
	s.imports = newHolds(maxImports, maxAllImports)
	s.callbacks = newHolds(maxOfficeCallbacks, maxOfficeCallbacks)
	s.hookStreams = newHolds(maxHookStreams, maxAllHookStreams)
	s.asides = newAsides()
	s.hookTimes = defaultHookTimes
	s.sources = newSourcePolicy()
	s.remote = httpsec.NewLoginLimiter(remoteRules, maxRemoteEntries, func() time.Time { return s.now() })
	s.source, _ = sourceLink(DefaultSource, "")
	t, err := i18n.NewSetLang(func(l *i18n.Lang) (*template.Template, error) {
		t, err := template.New("").Funcs(s.funcMap(l)).Funcs(l.Funcs()).ParseFS(templatesFS, "templates/*.html")
		if err != nil {
			return nil, err
		}
		return t.Parse(lecture.CorpsTemplate())
	})
	if err != nil {
		return nil, err
	}
	s.tpl = t
	if s.static, err = staticSet(); err != nil {
		return nil, err
	}
	return s, nil
}

// Handler returns the router, security headers included.
func (s *Server) Handler() http.Handler {
	return s.measured(s.servedOverHTTPS(s.withLanguage(s.withClient(security(s.prefix, s.limitForms(s.routes()))))))
}

// UseHTTPS says that browsers reach the front over HTTPS only, whatever the proxy writes or
// empties: cookies are then always Secure, and HSTS always sent. The package sets it.
func (s *Server) UseHTTPS(on bool) { s.https = on }

// servedOverHTTPS writes, for the handlers, what UseHTTPS knows: they read it where a proxy says it.
func (s *Server) servedOverHTTPS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.https {
			r.Header.Set("X-Forwarded-Proto", "https")
		}
		next.ServeHTTP(w, r)
	})
}

// routes are the front's routes, without what wraps them.
func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+s.prefix+"/static/logo.svg", marque.ServeFavicon) // the logo, and the favicon drawn from it
	mux.Handle("GET "+s.prefix+"/static/", http.StripPrefix(s.prefix+"/static/", s.static))
	// Liveness, for the package's configuration tool and for supervision. Outside the prefix,
	// so nginx does not publish it; no session, no call to Zimbra: it only says that the
	// process serves.
	mux.HandleFunc("GET /healthz", s.liveness)
	// Readiness, for the package's configuration tool: the mail server answers the front, its
	// certificate verified. Outside the prefix too, so that only the machine asks it.
	mux.HandleFunc("GET /healthz/zimbra", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		answerHealth(w, s.checkUpstream(ctx))
	})
	mux.HandleFunc("GET "+s.prefix+"/connexion", s.signIn)
	mux.HandleFunc("POST "+s.prefix+"/connexion", s.signIn)
	mux.HandleFunc("POST "+s.prefix+"/connexion/code", s.secondFactor)
	mux.HandleFunc("POST "+s.prefix+"/connexion/activation", s.finishEnrolment)
	mux.HandleFunc("POST "+s.prefix+"/connexion/mot-de-passe", s.passwordAtLogin)
	mux.HandleFunc("POST "+s.prefix+"/deconnexion", s.signOut)
	// A mail client's profile (clients.go): its link is its own credential, without a session.
	mux.HandleFunc("GET "+s.prefix+"/profil/{scelle}", s.profilePage)
	mux.HandleFunc("POST "+s.prefix+"/profil/{scelle}", s.profileInstall)
	mux.HandleFunc("GET "+s.prefix+"/classique", s.require(s.openClassic))
	mux.HandleFunc("POST "+s.prefix+"/classique", s.require(s.openClassic))
	mux.HandleFunc("GET "+s.prefix+"/{$}", s.require(s.box))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}", s.require(s.box))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/plus", s.require(s.plus))
	mux.HandleFunc("POST "+s.prefix+"/d/{dossier}/tri", s.require(s.sortFolder))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/m/{id}", s.require(s.box))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/m/{id}/conversation", s.require(s.showConversation))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}", s.require(s.message))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/corps", s.require(s.body))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/joint/{part}/corps", s.require(s.attachedBody))
	mux.HandleFunc("POST "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/invitation", s.require(s.respondFromMessage))
	mux.HandleFunc("POST "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/invitation/repondre", s.require(s.answerFromMessage))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/invitation", s.require(s.invitationCard))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/invitation/proposer", s.require(s.proposalFormMessage))
	mux.HandleFunc("POST "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/invitation/proposer", s.require(s.proposeFromMessage))
	mux.HandleFunc("POST "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/partage", s.require(s.acceptShare))
	mux.HandleFunc("POST "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/partage/refuser", s.require(s.declineShare))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/pj/{part}", s.require(s.attachment))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/pj.zip", costly(s.require(s.attachmentsArchive)))
	mux.HandleFunc("POST "+s.prefix+"/d/{dossier}/m/{id}/action", s.require(s.action))
	mux.HandleFunc("POST "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/action", s.require(s.messageAction))
	mux.HandleFunc("POST "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/accuse", s.require(s.receipt))
	mux.HandleFunc("POST "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/rediriger", s.require(s.redirect))
	mux.HandleFunc("POST "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/pj/retirer", s.require(s.removeAttachments))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/m/{id}/imprimer", s.require(s.printPage))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/imprimer", s.require(s.printPage))
	mux.HandleFunc("GET "+s.prefix+"/nouveau", s.require(s.newItem))
	mux.HandleFunc("POST "+s.prefix+"/nouveau", s.require(s.newItem)) // recipients of a selection, in the body
	mux.HandleFunc("POST "+s.prefix+"/redaction/brouillon", s.require(s.save))
	mux.HandleFunc("POST "+s.prefix+"/redaction/envoyer", s.require(s.submit))
	mux.HandleFunc("POST "+s.prefix+"/redaction/rapide", s.require(s.quick))
	mux.HandleFunc("POST "+s.prefix+"/redaction/annuler", s.require(s.undo))
	mux.HandleFunc("POST "+s.prefix+"/absence/rappel", s.require(s.absenceReminder))
	mux.HandleFunc("POST "+s.prefix+"/redaction/abandonner", s.require(s.abandon))
	mux.HandleFunc("POST "+s.prefix+"/redaction/joindre", s.require(s.attach))
	mux.HandleFunc("POST "+s.prefix+"/redaction/format", s.require(s.convertFormat))
	mux.HandleFunc("GET "+s.prefix+"/redaction/zone", s.composeZone)
	mux.HandleFunc("GET "+s.prefix+"/enligne/{msg}/pj/{part}", s.require(s.attachment))
	mux.HandleFunc("GET "+s.prefix+"/enligne/doc/f/{path...}", s.require(s.docImage))
	mux.HandleFunc("GET "+s.prefix+"/mini", s.require(s.miniCalendar))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/pj/{part}/apercu", costly(s.require(s.previewAttachment)))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/pj/{part}/texte", costly(s.require(s.textAttachment)))
	mux.HandleFunc("GET "+s.prefix+"/suggestions", s.require(s.contacts))
	mux.HandleFunc("GET "+s.prefix+"/redaction/liste", s.require(s.expandList))
	mux.HandleFunc("GET "+s.prefix+"/redaction/carnets", s.require(s.bookSources))
	mux.HandleFunc("GET "+s.prefix+"/redaction/carnet", s.require(s.bookSearch))
	mux.HandleFunc("POST "+s.prefix+"/regle", s.require(s.rule))
	mux.HandleFunc("GET "+s.prefix+"/reglages", s.require(s.settings))
	mux.HandleFunc("GET "+s.prefix+"/reglages/{section}", s.require(s.settings))
	mux.HandleFunc("POST "+s.prefix+"/reglages/{section}", s.require(s.writeSettings))
	mux.HandleFunc("GET "+s.prefix+"/reglages/archive/exporter", costly(s.require(s.exportArchive)))
	mux.HandleFunc("POST "+s.prefix+"/agenda/ressources", s.require(s.searchResources))
	mux.HandleFunc("POST "+s.prefix+"/reglages/archive/importer", s.require(s.importArchive))
	mux.HandleFunc("GET "+s.prefix+"/reglages/comptes/modifier", s.require(s.externalForm))
	mux.HandleFunc("POST "+s.prefix+"/reglages/comptes", s.require(s.saveExternal))
	mux.HandleFunc("POST "+s.prefix+"/reglages/comptes/tester", s.require(s.testExternal))
	mux.HandleFunc("POST "+s.prefix+"/reglages/comptes/relever", s.require(s.collectExternal))
	mux.HandleFunc("GET "+s.prefix+"/reglages/comptes/releve", s.require(s.collectionStatus))
	mux.HandleFunc("GET "+s.prefix+"/reglages/comptes/supprimer", s.require(s.externalDeletePage))
	mux.HandleFunc("POST "+s.prefix+"/reglages/comptes/supprimer", s.require(s.deleteExternal))
	mux.HandleFunc("GET "+s.prefix+"/reglages/securite/mot-de-passe", s.require(s.passwordPage))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/mot-de-passe", s.require(s.passwordChange))
	mux.HandleFunc("GET "+s.prefix+"/reglages/securite/prouver", s.require(s.confirmPage))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/prouver", s.require(s.confirmProof))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/activer", s.require(s.securityEnable))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/confirmer", s.require(s.securityConfirm))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/desactiver", s.require(s.securityDisable))
	mux.HandleFunc("GET "+s.prefix+"/reglages/securite/codes", s.require(s.securityCodes))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/codes", s.require(s.securityNewCodes))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/applications", s.require(s.securityNewApp))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/applications/revoquer", s.require(s.securityRevokeApp))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/appareils", s.require(s.securityDevices))
	mux.HandleFunc("GET "+s.prefix+"/reglages/securite/clients", s.require(s.clientsPage))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/clients", s.require(s.clientsCreate))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/applications-connectees/visite", s.require(s.connectedVisit))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/applications-connectees/retirer", s.require(s.connectedRevoke))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/applications-connectees/activer", s.require(s.connectedActivate))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/applications-connectees/desactiver", s.require(s.connectedDeactivate))
	mux.HandleFunc("GET "+s.prefix+"/reglages/securite/applications-connectees/nouvelle", s.require(s.connectNew))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/applications-connectees/nouvelle", s.require(s.connectPassword))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/applications-connectees/code", s.require(s.connectCode))
	mux.HandleFunc("GET "+s.prefix+"/reglages/securite/applications-connectees/renouveler", s.require(s.renewNew))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/applications-connectees/renouveler", s.require(s.renewPassword))
	mux.HandleFunc("POST "+s.prefix+"/reglages/securite/applications-connectees/renouveler/code", s.require(s.renewCode))
	mux.HandleFunc("GET "+s.prefix+"/l/{id}", s.require(s.openLink)) // a link of the tools of fluid-ng-gateway
	mux.HandleFunc("GET "+s.prefix+"/reglages/personas/modifier", s.require(s.personaForm))
	mux.HandleFunc("POST "+s.prefix+"/reglages/personas", s.require(s.savePersona))
	mux.HandleFunc("POST "+s.prefix+"/reglages/personas/supprimer", s.require(s.deletePersona))
	mux.HandleFunc("GET "+s.prefix+"/reglages/signatures/modifier", s.require(s.signatureForm))
	mux.HandleFunc("POST "+s.prefix+"/reglages/signatures", s.require(s.saveSignature))
	mux.HandleFunc("POST "+s.prefix+"/reglages/signatures/supprimer", s.require(s.deleteSignature))
	mux.HandleFunc("POST "+s.prefix+"/reglages/signatures/image", s.require(s.uploadSignatureImage))
	mux.HandleFunc("GET "+s.prefix+"/reglages/regles/modifier", s.require(s.formRule))
	mux.HandleFunc("POST "+s.prefix+"/reglages/regles", s.require(s.saveRule))
	mux.HandleFunc("POST "+s.prefix+"/reglages/regles/action", s.require(s.actRule))
	mux.HandleFunc("GET "+s.prefix+"/reglages/regles/appliquer", s.require(s.applyRuleForm))
	mux.HandleFunc("POST "+s.prefix+"/reglages/regles/appliquer", s.require(s.applyRule))
	mux.HandleFunc("POST "+s.prefix+"/confiance", s.require(s.trust))
	mux.HandleFunc("POST "+s.prefix+"/dossiers", s.require(s.newFolder))
	mux.HandleFunc("POST "+s.prefix+"/dossiers/{id}/renommer", s.require(s.renameFolder))
	mux.HandleFunc("POST "+s.prefix+"/dossiers/{id}/action", s.require(s.actFolder))
	mux.HandleFunc("POST "+s.prefix+"/dossiers/{id}/deplacer", s.require(s.moveFolder))
	mux.HandleFunc("POST "+s.prefix+"/dossiers/{id}/ordre", s.require(s.reorderFolder))
	mux.HandleFunc("POST "+s.prefix+"/dossiers/{id}/replier", s.require(s.foldFolder))
	mux.HandleFunc("POST "+s.prefix+"/couleur/{id}", s.require(s.colorFolder))
	mux.HandleFunc("GET "+s.prefix+"/contacts", s.require(s.contactsHome))
	mux.HandleFunc("POST "+s.prefix+"/contacts/carnets", s.require(s.newAddressBook))
	mux.HandleFunc("GET "+s.prefix+"/contacts/c/{carnet}", s.require(s.addressBook))
	mux.HandleFunc("GET "+s.prefix+"/contacts/listes", s.require(s.lists))
	mux.HandleFunc("GET "+s.prefix+"/contacts/listes/{adresse}", s.require(s.lists))
	mux.HandleFunc("POST "+s.prefix+"/contacts/listes/{adresse}/abonnement", s.require(s.subscribeList))
	mux.HandleFunc("POST "+s.prefix+"/contacts/listes/{adresse}/membres", s.require(s.changeMembers))
	mux.HandleFunc("GET "+s.prefix+"/contacts/c/{carnet}/plus", s.require(s.contactsContinued))
	mux.HandleFunc("POST "+s.prefix+"/contacts/c/{carnet}", s.require(s.saveContact))
	mux.HandleFunc("GET "+s.prefix+"/contacts/c/{carnet}/nouveau", s.require(s.formContact))
	mux.HandleFunc("GET "+s.prefix+"/contacts/c/{carnet}/export.vcf", costly(s.require(s.exportAddressBook)))
	mux.HandleFunc("GET "+s.prefix+"/contacts/c/{carnet}/export.csv", costly(s.require(s.exportAddressBookCSV)))
	mux.HandleFunc("POST "+s.prefix+"/contacts/c/{carnet}/import", s.require(s.importAddressBook))
	mux.HandleFunc("GET "+s.prefix+"/contacts/c/{carnet}/f/{id}", s.require(s.card))
	mux.HandleFunc("POST "+s.prefix+"/contacts/c/{carnet}/f/{id}", s.require(s.saveContact))
	mux.HandleFunc("GET "+s.prefix+"/contacts/c/{carnet}/f/{id}/modifier", s.require(s.formContact))
	mux.HandleFunc("POST "+s.prefix+"/contacts/c/{carnet}/f/{id}/action", s.require(s.actContact))
	mux.HandleFunc("POST "+s.prefix+"/contacts/c/{carnet}/f/{id}/groupe", s.require(s.addToGroup))
	mux.HandleFunc("POST "+s.prefix+"/contacts/c/{carnet}/f/{id}/nouveau-groupe", s.require(s.newGroupFrom))
	mux.HandleFunc("POST "+s.prefix+"/contacts/carte", s.require(s.personCard))
	mux.HandleFunc("GET "+s.prefix+"/contacts/c/{carnet}/f/{id}/photo", s.require(s.contactPhoto))
	mux.HandleFunc("GET "+s.prefix+"/contacts/c/{carnet}/f/{id}/imprimer", s.require(s.printContact))
	mux.HandleFunc("GET "+s.prefix+"/contacts/c/{carnet}/imprimer", s.require(s.printAddressBook))
	mux.HandleFunc("POST "+s.prefix+"/contacts/c/{carnet}/f/{id}/photo", s.require(s.uploadContactPhoto))
	mux.HandleFunc("POST "+s.prefix+"/contacts/c/{carnet}/f/{id}/photo/retirer", s.require(s.removeContactPhoto))
	mux.HandleFunc("GET "+s.prefix+"/rappels", s.require(s.reminders))
	mux.HandleFunc("GET "+s.prefix+"/compte/jeton", s.token)
	mux.HandleFunc("POST "+s.prefix+"/rappels/{geste}", s.require(s.reminderAction))
	mux.HandleFunc("POST "+s.prefix+"/rappels/{id}/{geste}", s.require(s.reminderAction))
	mux.HandleFunc("GET "+s.prefix+"/agenda", s.require(s.calendar))
	mux.HandleFunc("GET "+s.prefix+"/agenda/nouveau", s.require(s.newEvent))
	mux.HandleFunc("GET "+s.prefix+"/agenda/imprimer", s.require(s.printCalendar))
	mux.HandleFunc("GET "+s.prefix+"/agenda/a/{agenda}/export.ics", costly(s.require(s.exportCalendar)))
	mux.HandleFunc("POST "+s.prefix+"/agenda/a/{agenda}/import", s.require(s.importCalendar))
	mux.HandleFunc("POST "+s.prefix+"/agenda/evenements", s.require(s.saveEvent))
	mux.HandleFunc("POST "+s.prefix+"/agenda/agendas", s.require(s.newCalendar))
	mux.HandleFunc("GET "+s.prefix+"/agenda/abonnement", s.require(s.subscriptionForm))
	mux.HandleFunc("POST "+s.prefix+"/agenda/abonnement", s.require(s.subscribeCalendar))
	mux.HandleFunc("POST "+s.prefix+"/agenda/a/{agenda}/actualiser", s.require(s.syncCalendar))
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
	mux.HandleFunc("GET "+s.prefix+"/fichiers/d/{dossier}/zip", costly(s.require(s.filesArchive)))
	mux.HandleFunc("POST "+s.prefix+"/fichiers/d/{dossier}/dossier", s.require(s.newFolderFiles))
	mux.HandleFunc("POST "+s.prefix+"/fichiers/d/{dossier}/creer", s.require(s.createDocument))
	mux.HandleFunc("GET "+s.prefix+"/fichiers/d/{dossier}/etat", s.require(s.filesState))
	mux.HandleFunc("GET "+s.prefix+"/fichiers/d/{dossier}/f/{id}", s.require(s.file))
	mux.HandleFunc("GET "+s.prefix+"/fichiers/d/{dossier}/f/{id}/contenu", s.require(s.contentFile))
	mux.HandleFunc("GET "+s.prefix+"/fichiers/d/{dossier}/f/{id}/editer", s.require(s.editFile))
	mux.HandleFunc("GET "+s.prefix+"/fichiers/d/{dossier}/f/{id}/editer/config", s.require(s.editorConfig))
	mux.HandleFunc("POST "+s.prefix+"/fichiers/d/{dossier}/f/{id}/editer/copie", s.require(s.saveEditorCopy))
	mux.HandleFunc("POST "+s.prefix+"/fichiers/d/{dossier}/f/{id}/editer/renommer", s.require(s.renameEditor))
	mux.HandleFunc("GET "+s.prefix+"/fichiers/d/{dossier}/f/{id}/texte", s.require(s.editText))
	mux.HandleFunc("POST "+s.prefix+"/fichiers/d/{dossier}/f/{id}/texte", s.require(s.saveText))
	mux.HandleFunc("POST "+s.prefix+"/fichiers/apercu", s.require(s.previewTyped))
	mux.HandleFunc("POST "+s.prefix+"/fichiers/d/{dossier}/f/{id}/version", s.require(s.versionFile))
	mux.HandleFunc("POST "+s.prefix+"/fichiers/d/{dossier}/f/{id}/renommer", s.require(s.renameFile))
	mux.HandleFunc("POST "+s.prefix+"/fichiers/d/{dossier}/f/{id}/action", s.require(s.actFile))
	mux.HandleFunc("POST "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/pj/{part}/fichiers", s.require(s.saveAttachment))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/pj/{part}/importer", s.require(s.importPart))
	mux.HandleFunc("POST "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/pj/{part}/importer", s.require(s.importPart))
	mux.HandleFunc("GET "+s.prefix+"/plugins/menu", s.require(s.pluginMenu))
	mux.HandleFunc("GET "+s.prefix+"/plugins/panneaux", s.require(s.pluginPanels))
	mux.HandleFunc("POST "+s.prefix+"/plugins/{plugin}/{hook}", s.require(s.pluginCall))
	mux.HandleFunc("GET "+s.prefix+"/taches", s.require(s.tasksHome))
	mux.HandleFunc("POST "+s.prefix+"/taches/listes", s.require(s.newList))
	mux.HandleFunc("GET "+s.prefix+"/taches/l/{liste}", s.require(s.listTasks))
	mux.HandleFunc("POST "+s.prefix+"/taches/l/{liste}", s.require(s.saveTask))
	mux.HandleFunc("GET "+s.prefix+"/taches/l/{liste}/nouvelle", s.require(s.newTask))
	mux.HandleFunc("GET "+s.prefix+"/taches/l/{liste}/t/{id}", s.require(s.task))
	mux.HandleFunc("POST "+s.prefix+"/taches/l/{liste}/t/{id}", s.require(s.persistTask))
	mux.HandleFunc("GET "+s.prefix+"/taches/l/{liste}/t/{id}/modifier", s.require(s.editTask))
	mux.HandleFunc("GET "+s.prefix+"/taches/l/{liste}/t/{id}/imprimer", s.require(s.printTask))
	mux.HandleFunc("GET "+s.prefix+"/taches/l/{liste}/t/{id}/original", s.require(s.taskOriginal))
	mux.HandleFunc("GET "+s.prefix+"/taches/l/{liste}/imprimer", s.require(s.printTaskList))
	mux.HandleFunc("GET "+s.prefix+"/taches/l/{liste}/t/{id}/pj/{part}", s.require(s.taskAttachment))
	mux.HandleFunc("POST "+s.prefix+"/taches/l/{liste}/t/{id}/action", s.require(s.actTask))
	mux.HandleFunc("POST "+s.prefix+"/taches/l/{liste}/tri", s.require(s.sortTasks))
	mux.HandleFunc("POST "+s.prefix+"/agenda/dispos", s.require(s.availabilities))
	mux.HandleFunc("POST "+s.prefix+"/agenda/a/{id}/coche", s.require(s.tickCalendar))
	mux.HandleFunc("POST "+s.prefix+"/agenda/cocher", s.require(s.tickAll))
	mux.HandleFunc("GET "+s.prefix+"/agenda/e/{id}", s.require(s.cardEvent))
	mux.HandleFunc("GET "+s.prefix+"/agenda/e/{id}/transferer", s.require(s.forwardForm))
	mux.HandleFunc("GET "+s.prefix+"/agenda/e/{id}/pj/{part}", s.require(s.eventAttachment))
	mux.HandleFunc("GET "+s.prefix+"/agenda/e/{id}/original", s.require(s.eventOriginal))
	mux.HandleFunc("GET "+s.prefix+"/agenda/e/{id}/imprimer", s.require(s.printEvent))
	mux.HandleFunc("POST "+s.prefix+"/agenda/e/{id}/transferer", s.require(s.forwardEvent))
	mux.HandleFunc("POST "+s.prefix+"/agenda/e/{id}", s.require(s.saveEvent))
	mux.HandleFunc("GET "+s.prefix+"/agenda/e/{id}/modifier", s.require(s.editEvent))
	mux.HandleFunc("GET "+s.prefix+"/agenda/e/{id}/dupliquer", s.require(s.duplicateEvent))
	mux.HandleFunc("POST "+s.prefix+"/agenda/e/{id}/horaire", s.require(s.moveEvent))
	mux.HandleFunc("POST "+s.prefix+"/agenda/e/{id}/supprimer", s.require(s.deleteEvent))
	mux.HandleFunc("POST "+s.prefix+"/agenda/e/{id}/etiquette", s.require(s.tagEvent))
	mux.HandleFunc("POST "+s.prefix+"/agenda/e/{id}/reponse", s.require(s.respondEvent))
	mux.HandleFunc("GET "+s.prefix+"/agenda/e/{id}/proposer", s.require(s.proposalForm))
	mux.HandleFunc("POST "+s.prefix+"/agenda/e/{id}/proposer", s.require(s.proposeEvent))
	mux.HandleFunc("GET "+s.prefix+"/agenda/proposition/{msg}", s.require(s.acceptProposal))
	mux.HandleFunc("POST "+s.prefix+"/agenda/e/{id}/renvoyer", s.require(s.resendInvitation))
	mux.HandleFunc("GET "+s.prefix+"/partage/{id}", s.require(s.sharePage))
	mux.HandleFunc("POST "+s.prefix+"/partage/{id}", s.require(s.share))
	mux.HandleFunc("POST "+s.prefix+"/partage/{id}/retirer", s.require(s.removeAccess))
	mux.HandleFunc("POST "+s.prefix+"/partage/{id}/public", s.require(s.sharePublic))
	mux.HandleFunc("POST "+s.prefix+"/etiquettes", s.require(s.newTag))
	mux.HandleFunc("POST "+s.prefix+"/etiquettes/{id}/renommer", s.require(s.renameTag))
	mux.HandleFunc("POST "+s.prefix+"/etiquettes/{id}/supprimer", s.require(s.deleteTag))
	mux.HandleFunc("POST "+s.prefix+"/d/{dossier}/lu", s.require(s.allRead))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/etat", s.require(s.state))
	mux.HandleFunc("GET "+s.prefix+"/d/{dossier}/m/{id}/msg/{msg}/original", s.require(s.original))
	mux.HandleFunc("GET "+s.prefix+"/image/{scelle}", s.require(s.image))
	mux.HandleFunc("GET "+s.prefix+"/palette", s.require(s.palette))
	mux.HandleFunc("GET "+s.prefix+"/recherche", s.require(s.search))
	mux.HandleFunc("POST "+s.prefix+"/contacts/rapide", s.require(s.quickContact))
	mux.HandleFunc("POST "+s.prefix+"/recherches", s.require(s.saveSearch))
	mux.HandleFunc("POST "+s.prefix+"/recherches/{id}/renommer", s.require(s.renameSearch))
	mux.HandleFunc("POST "+s.prefix+"/recherches/{id}/supprimer", s.require(s.deleteSearch))
	mux.HandleFunc("POST "+s.prefix+"/recherches/{id}/requete", s.require(s.modifySearch))
	mux.HandleFunc("POST "+s.prefix+"/recherches/{id}/deplacer", s.require(s.moveSearch))
	return mux
}

// View is what the templates receive.
type View struct {
	ByMessage       bool               // the list shows messages one by one: the words follow
	AbsenceReminder string             // the banner of the reminder at login (cookieAbsence); empty, none
	Searches        []mail.SavedSearch // kept under a name, in the column
	Saved           *mail.SavedSearch  // the saved search shown, if the results are one
	SearchFilters   *SearchFiltersView // the filters of a search's results (recherche_filtres.go)
	SearchRefused   string             // what the search page says when the source cannot make the search (a word it has no filter for)
	Folders         []mail.Folder
	Folder          mail.Folder
	List            []mail.Conversation
	Current         *mail.Thread
	QuickHeld       int             // how many seconds the source holds what the quick reply sends (zero: the browser does)
	NewestFirst     bool            // the thread shows its most recent message first, the quick reply above
	Front           mail.FrontPrefs // the front's own settings of the account: the quick reply (QuickAbove, QuickBelow)
	MiniCalendar    bool            // the small calendar at the bottom of Courrier's folders (mini_calendrier.go)
	Folded          []string        // the folders of Courrier's column folded one by one (plis.go)
	Selection       string
	Filter          mail.Filter
	Fingerprint     string             // changes when the list changes: see state
	Order           mail.Order         // the folder's list order (tri.go)
	ReadAfter       int                // seconds the open conversation stays unread before the browser marks it
	DeferRead       bool               // set before open: marking at once is left to the browser (ReadSoon)
	ReadSoon        bool               // the browser marks the open conversation as read once it shows
	Orders          []mail.OrderChoice // the menu that changes it; none when the list keeps no order
	Start           int                // rank of the first conversation of the list
	Plus            int                // rank of the continuation, if there is one
	Query           string
	Module          string // agenda, contacts, tasks or files; empty for mail
	CSRF            string
	Info            mail.Info
	Compose         *ComposeView // panel open from the start (without JavaScript, or direct link)
	// What changes in the open message without having to send it again.
	UpdateFlagged *FlaggedView
	UpdateRead    *ReadView
	UpdateTag     *TagView
	Account       string // account address, for the bar
	TabAccount    string // identifier of the account of the session, carried by the page (data-compte)
	Initials      string
	Session       bool         // a session to close: logout button
	Theme         string       // chosen in this browser (chosenTheme); empty, the page follows the system
	Color         string       // the accent color of the account (mail.FrontPrefs.Color); empty, blue
	Plugins       PluginPoints // which places of the plugins the pages draw: what the source offers to this account now (plugins.go)
}

// ListID tells what the list shows: a folder, or the results of a search. The View's folder remains
// that of the open conversation, which can come from anywhere.
func (v View) ListID() string {
	if v.Query != "" {
		return "recherche"
	}
	return v.Folder.ID
}

// ListNameIn is the title of the list, in the language l.
func (v View) ListNameIn(l *i18n.Lang) string {
	if v.Saved != nil {
		return v.Saved.Name
	}
	if v.Query != "" {
		return titleSearch(l, v.Query, v.List)
	}
	return v.Folder.Name
}

// ShowsConversation says whether the list is a conversation shown from one of its mails: its query
// is the front's, which no one typed, and is neither shown nor offered to save or refine.
func (v View) ShowsConversation() bool { return conversationQuery(v.Query) }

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
// Search is the query it was opened from: its words are marked in the body.
type MessageView struct {
	mail.Message
	Link       string
	PluginMenu bool // the core offers points on a message: the menu draws the place of their entries
	Search     string
	found      mail.Highlight
	detect     *lecture.Detection // its numbers and dates as links (cliquables.go); nil, none
}

// Mark is a plain text paragraph, its numbers and dates as links, the search's words marked.
func (v MessageView) Mark(text string) template.HTML { return linkText(v.detect, v.found, text) }

// FoundIn says whether one of the paragraphs holds a word of the search: the quote then opens.
func (v MessageView) FoundIn(paragraphs []string) bool {
	return slices.ContainsFunc(paragraphs, func(p string) bool { return len(v.found.Find(p)) > 0 })
}

// RcpView is a recipient badge.
type RcpView struct {
	Field    string
	Identity bool // the copy an identity brings: the page takes it away when the sender changes
	mail.Address
}

// Value is what its hidden field carries.
func (v RcpView) Value() string { return valueAddress(v.Address) }

func viewMessage(base, search string, m mail.Message) MessageView {
	return MessageView{Message: m, Link: base + "/msg/" + m.ID, Search: search, found: mail.HighlightOf(search)}
}

// view prepares a view with what every whole page displays: CSRF token, account, theme.
func (s *Server) view(w http.ResponseWriter, r *http.Request) View {
	c := s.account(r)
	return View{CSRF: tokenCSRF(w, r), Account: c, TabAccount: s.tabAccount(r), Initials: initialsAccount(c), Session: s.auth != nil, ByMessage: mail.ByMessage(r.Context()),
		Theme: chosenTheme(r), MiniCalendar: frontOf(r.Context()).MiniCalendar, Color: frontOf(r.Context()).Color, Folded: frontOf(r.Context()).Folded,
		Plugins: s.pluginPoints(r.Context())}
}

// chosenTheme is the theme chosen in this browser, which front.js tells the server by the
// front_theme cookie: "dark", "light", or "" to follow the system. A page served in it is drawn
// in it from the start: before its style sheet and its scripts come, the browser paints the
// page's background by the color-scheme the server wrote.
func chosenTheme(r *http.Request) string {
	if c, err := r.Cookie("front_theme"); err == nil && (c.Value == "dark" || c.Value == "light") {
		return c.Value
	}
	return ""
}

// open loads the selected conversation and marks it as read. It says whether it has just turned
// read: the list and the counters have then changed.
func (s *Server) open(ctx context.Context, v *View, navigation bool) (bool, error) {
	f, err := s.store.Thread(ctx, v.Selection, v.Folder.ID)
	if err != nil {
		return false, err
	}
	v.Current, v.NewestFirst, v.Front = f, mail.NewestFirst(ctx), frontOf(ctx)
	v.QuickHeld = s.heldSeconds(ctx)
	s.markTrustedSenders(ctx, f.Messages)
	s.markReceipts(ctx, f.Messages)
	if err := s.loadAttached(ctx, f.Messages); err != nil {
		return false, err
	}
	if !f.Unread || !navigation {
		return false, nil
	}
	// As Classic (zimbraPrefMarkMsgRead): at once, or after a delay the browser counts while the
	// conversation stays open (data-lire-apres), or never. Unreadable, at once, as before.
	delay, err := s.store.MarkReadDelay(ctx)
	if err != nil {
		s.log.Warn("reading: delay before read", "err", err)
		delay = 0
	}
	if delay != 0 {
		v.ReadAfter = max(delay, 0)
		return false, nil
	}
	if v.DeferRead {
		// The reading does not wait for the mark: the browser asks for it once the reading
		// shows, as for a delay, and the keys only once they rest (front.js, countRead).
		v.ReadSoon = true
		return false, nil
	}
	if err := s.store.Act(ctx, f.ID, mail.Read, ""); err != nil {
		if errors.Is(err, mail.ErrRefused) || errors.Is(err, mail.ErrNotOffered) {
			// A read-only share, or a source that does not mark yet: it can be read, without being marked.
			return false, nil
		}
		return false, err
	}
	f.Unread = false
	return true, nil
}

// userNavigation says whether a request comes from the user: a page opened from the front itself,
// or the script of the interface (htmx). A mail's image or stylesheet that names the address of a
// conversation is not one, nor a link followed from another site: neither marks it as read. Every
// current browser sends Sec-Fetch-Dest and Sec-Fetch-Site; without them, the request is taken as a
// navigation, as before.
func userNavigation(r *http.Request) bool {
	return fromThisSite(r) && askedAs(r, "document", "empty")
}

// fromThisSite says another site did not start the request: the browser says same-origin, or none
// for an address typed or a bookmark.
func fromThisSite(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
		return true
	}
	return false
}

// askedAs says the browser fetches the response as one of dests (Sec-Fetch-Dest).
func askedAs(r *http.Request, dests ...string) bool {
	d := r.Header.Get("Sec-Fetch-Dest")
	return d == "" || slices.Contains(dests, d)
}

// costly guards a GET that makes the server work (an export, an archive, a conversion): it runs
// only for a page, a script's request or a frame of the interface, from the front itself. An image
// or a stylesheet that names its address, or a link from another site, gets a 403 at once.
func costly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !fromThisSite(r) || !askedAs(r, "document", "empty", "iframe") {
			http.Error(w, lang(r).T("This address opens from the webmail."), http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

// box renders the whole page, or only the reading panel for an htmx request.
// Opening an unread conversation marks it as read, only when the user opens it (userNavigation):
// in a folder, the browser asks for it once the reading shows, and the list and the counters
// follow that mark; elsewhere at once, the list and the counters sent back out of band.
func (s *Server) box(w http.ResponseWriter, r *http.Request) {
	// A session opened before the view, what follows a deletion or the order of a conversation was
	// kept: what is missing is read once from the account; what the browser has stays.
	_, knownView := viewKept(r)
	_, knownAfter := afterKept(r)
	// The front's own settings, read from the account for this request (require): kept for the
	// session, once.
	if read, _ := r.Context().Value(frontReadKey{}).(bool); read {
		s.keepFront(w, r, frontOf(r.Context()))
	}
	if _, knownOrder := orderKept(r); !knownView || !knownAfter || !knownOrder {
		if info, err := s.store.Info(r.Context()); err == nil {
			if !knownView {
				s.keepView(w, r, info.ByMessage)
				r = r.WithContext(mail.WithMessages(r.Context(), info.ByMessage))
			}
			if !knownAfter {
				s.keepAfter(w, r, info.AfterDelete)
			}
			if !knownOrder {
				s.keepOrder(w, r, info.NewestFirst)
				r = r.WithContext(mail.WithNewestFirst(r.Context(), info.NewestFirst))
			}
		}
	}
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
		// In a folder, the reading panel shows first, and is marked after (ReadSoon). A search,
		// a whole page and the update after a send mark at once, as before.
		v.DeferRead = fragment && !update && v.Query == ""
		becomesRead, err := s.open(ctx, &v, userNavigation(r))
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
			s.render(w, r, "lecture", v)
			return
		}
	}
	if fragment {
		if err := s.autocomplete(ctx, &v); err != nil {
			s.failure(w, r, err)
			return
		}
		s.render(w, r, "apres-action", v)
		return
	}
	if err := s.autocomplete(ctx, &v); err != nil {
		s.failure(w, r, err)
		return
	}
	s.loadInfo(ctx, &v)
	if c, err := r.Cookie(cookieAbsence); err == nil {
		if c.Value == "rappel" || c.Value == "arret" || c.Value == "simple" {
			v.AbsenceReminder = c.Value
		}
		s.setCookie(w, r, cookieAbsence, "", -1)
	}
	s.render(w, r, "page", v)
}

// loadInfo reads the quota, for the whole page. Its failure must not prevent reading one's mail:
// the quota is not displayed, that is all.
func (s *Server) loadInfo(ctx context.Context, v *View) {
	i, err := s.store.Info(ctx)
	if err != nil {
		s.log.Warn("account info", "err", err)
		return
	}
	v.Info = i
}

// unfold loads a collapsed message of the thread; without an identifier, it does nothing.
func (s *Server) unfold(ctx context.Context, f *mail.Thread, id string) error {
	for i := range f.Messages {
		if m := &f.Messages[i]; id != "" && m.ID == id && !m.Charge {
			full, err := s.store.Message(mail.WithBody(ctx), id)
			if err != nil {
				return err
			}
			*m = *full
			s.markTrustedSenders(ctx, f.Messages[i:i+1])
			s.markReceipts(ctx, f.Messages[i:i+1])
			if err := s.loadAttached(ctx, f.Messages[i:i+1]); err != nil {
				return err
			}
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
	p, err := s.store.ImagePolicy(ctx)
	if err != nil {
		s.log.Warn("trusted senders", "err", err)
		return
	}
	for i := range l {
		l[i].Trusted = p.Shows(l[i])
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
	m, err := s.store.Message(mail.WithBody(r.Context()), r.PathValue("msg"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	un := []mail.Message{*m}
	s.markTrustedSenders(r.Context(), un)
	s.markReceipts(r.Context(), un)
	if err := s.loadAttached(r.Context(), un); err != nil {
		s.failure(w, r, err)
		return
	}
	v := s.readMessage(lang(r), r.PathValue("dossier"), r.PathValue("id"), strings.TrimSpace(r.URL.Query().Get("r")), un[0])
	v.PluginMenu = s.pluginPoints(r.Context()).Menu // a message opened from the folded ones has the place of the plugins too
	s.render(w, r, "contenu", v)
}

// autocomplete loads the sidebar and the list of the view's folder.
func (s *Server) autocomplete(ctx context.Context, v *View) error {
	folderID := v.Folder.ID
	var err error
	if v.Folders, err = s.store.Folders(ctx); err != nil {
		return err
	}
	s.loadSearches(ctx, v)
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
		v.Folder.Name = i18n.From(ctx).T("Mail")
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
	ctx = s.order(ctx, v)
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
	s.render(w, r, "liste-a-jour", v)
}

// plus serves the rest of the list, when the bottom is reached.
func (s *Server) plus(w http.ResponseWriter, r *http.Request) {
	v := View{Folder: mail.Folder{ID: r.PathValue("dossier")}, Filter: mail.ReadFilter(r.URL.Query().Get("f")), Start: max(0, wholeOf(r.URL.Query().Get("debut")))}
	if err := s.loadList(r.Context(), &v); err != nil {
		s.failure(w, r, err)
		return
	}
	s.render(w, r, "lignes", v)
}

func wholeOf(t string) int {
	n, _ := strconv.Atoi(t)
	return n
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, name string, v any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tpl.For(lang(r)).ExecuteTemplate(w, name, v); err != nil {
		s.log.Error("rendu", "gabarit", name, "err", err)
	}
}

// scripted says that the interface asked, and says the answer itself: htmx, or the front's own
// requests (X-Front: the composer's fetch). Anything else gets the page.
func scripted(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true" || r.Header.Get("X-Front") != ""
}

func (s *Server) failure(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, mail.ErrSession) {
		s.toSignIn(w, r)
		return
	}
	if errors.Is(err, mail.ErrReauth) && !scripted(r) {
		// A recent proof is asked: the password and the code again, then the gesture is done again.
		http.Redirect(w, r, s.prefix+"/reglages/securite/prouver", http.StatusSeeOther)
		return
	}
	var refused requestError
	if errors.As(err, &refused) {
		s.badRequest(w, r, string(refused))
		return
	}
	// The browser gave up, most often because a keystroke replaced the request.
	if errors.Is(err, context.Canceled) {
		return
	}
	code := http.StatusInternalServerError
	title := lang(r).T("The mail server could not answer")
	var kept *mail.SendRefused
	if errors.As(err, &kept) && kept.Draft != "" {
		// The text of a message the server did not take is in this draft: the composer takes it as its own.
		w.Header().Set("X-Draft", kept.Draft)
	}
	var said *mail.Said
	if errors.As(err, &said) {
		// What the person asked is refused, with a reason in the front's own words: said as it is, not a failure.
		code, title = http.StatusUnprocessableEntity, i18n.In(lang(r), said.Err)
	} else if errors.As(err, &kept) && kept.Said {
		// What the person asked is refused, with a reason of the front's own words: not a failure.
		code, title = http.StatusUnprocessableEntity, i18n.In(lang(r), kept.Err)
	} else if errors.Is(err, mail.ErrAddressSuspended) {
		// The filter of failed sign-ins of the mail server refuses this address for a while (minutes): not « a moment », and no advice to retry soon.
		s.log.Warn("request", "path", r.URL.Path, "code", http.StatusServiceUnavailable, "err", err)
		code, title = http.StatusServiceUnavailable, lang(r).T(addressSuspended)
	} else if errors.Is(err, mail.ErrUnreached) {
		// The mail server is cut (an update, a restart): not a fault of this page, and it comes back by itself.
		w.Header().Set("Retry-After", "5")
		s.log.Warn("request", "path", r.URL.Path, "code", http.StatusServiceUnavailable, "err", err) // the only trace of the cause (a failed TLS handshake counts here too)
		code, title = http.StatusServiceUnavailable, lang(r).T("The mail server does not answer. Try again in a moment.")
	} else if errors.Is(err, mail.ErrNotFound) {
		code, title = http.StatusNotFound, lang(r).T("This page no longer exists")
	} else if errors.Is(err, mail.ErrRefused) {
		code, title = http.StatusForbidden, lang(r).T("You do not have this right on this shared folder.")
	} else if errors.Is(err, mail.ErrHasSecondFactor) {
		code, title = http.StatusConflict, lang(r).T("Two-factor authentication is already on.")
	} else if errors.Is(err, mail.ErrNoSecondFactor) {
		code, title = http.StatusConflict, lang(r).T("There is no second factor to turn off.")
	} else if errors.Is(err, mail.ErrBadSearch) {
		// What the person typed, not a failure: said in the page, with the words of the source.
		code, title = http.StatusBadRequest, i18n.In(lang(r), mail.ErrBadSearch)
	} else if errors.Is(err, mail.ErrNotOffered) {
		// Not a failure: the source does not give this yet.
		code, title = http.StatusNotImplemented, lang(r).T("This is not offered to this account.")
	} else {
		s.log.Warn("request", "path", r.URL.Path, "code", code, "err", err)
	}
	if scripted(r) {
		http.Error(w, title, code) // announced by the interface
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	s.render(w, r, "erreur", errorPage{Title: title, Gone: code == http.StatusNotFound})
}

// errorPage is the page of an error: its title, and whether it says that what was asked for may have been deleted or moved, which only
// a page that is not found can say.
type errorPage struct {
	Title string
	Gone  bool
}

// refuse says why a request is not accepted: in the interface when it comes from a script, on a
// page otherwise.
func (s *Server) refuse(w http.ResponseWriter, r *http.Request, message string) {
	s.refuseWith(w, r, http.StatusUnprocessableEntity, message)
}

// requestError is a request refused for its size or its shape, before any work on it: failure answers
// it with a 400, in its words.
type requestError string

func (e requestError) Error() string { return string(e) }

// badRequest refuses a request for its size or its shape, before any work on it.
func (s *Server) badRequest(w http.ResponseWriter, r *http.Request, message string) {
	s.refuseWith(w, r, http.StatusBadRequest, message)
}

func (s *Server) refuseWith(w http.ResponseWriter, r *http.Request, code int, message string) {
	message = lang(r).Say(message)
	if scripted(r) {
		http.Error(w, message, code)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	s.render(w, r, "erreur", errorPage{Title: message})
}

// maxQuery bounds a search, or a filter, as typed: nobody types 2 000 characters into one, and
// everything that reads it (translation, filters, Zimbra) then stays cheap.
const maxQuery = 2000

// queryTooLong refuses a search longer than maxQuery, before anything reads it.
func (s *Server) queryTooLong(w http.ResponseWriter, r *http.Request, q string) bool {
	if len(q) <= maxQuery {
		return false
	}
	s.badRequest(w, r, lang(r).Tf("This search exceeds %d characters: shorten it.", maxQuery))
	return true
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
func (s *Server) when(l *i18n.Lang, t time.Time) string {
	days := s.daysAgo(t)
	switch {
	case days == 0:
		return t.Format("15:04")
	case days == 1:
		return l.T("Yesterday")
	case days < 7:
		return dayAbbr(l, t.Weekday())
	default:
		return t.Format("2") + " " + monthAbbr(l, t.Month())
	}
}

// whenLong writes a date in full, for a message's header.
func (s *Server) whenLong(l *i18n.Lang, t time.Time) string {
	days, ay := s.daysAgo(t), s.now().In(t.Location()).Year()
	ty := t.Year()
	hour := t.Format("15:04")
	switch {
	case days == 0:
		return l.Tf("Today, %s", hour)
	case days == 1:
		return l.Tf("Yesterday, %s", hour)
	case days > 1 && days < 7:
		return dayName(l, t.Weekday()) + ", " + hour
	case ty == ay:
		return t.Format("2") + " " + monthName(l, t.Month()) + ", " + hour
	}
	return t.Format("2") + " " + monthName(l, t.Month()) + " " + t.Format("2006") + ", " + hour
}

// daysAgo counts the days from t's to today, today taken where t is: the store gives mail dates
// in the account's time zone (zonedStore), and « Hier » is the account's yesterday. Rounded, as a
// day around a change of hour lasts 23 or 25 hours.
func (s *Server) daysAgo(t time.Time) int {
	n := s.now().In(t.Location())
	return int(math.Round(midnight(n).Sub(midnight(t)).Hours() / 24))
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
	Movable  bool // it can be dragged onto another folder (dossier_deplacer.go)
	Fold          // its subfolders folded one by one (plis.go)
}

func viewNav(f mail.Folder, current string) NavView {
	v := NavView{Folder: f, Current: f.ID == current, AActions: len(actionsFolder(f)) > 0, Movable: movable(f)}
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

// inGo writes a size in GB, MB or KB, truncated, in the language l: the unit and the decimal
// separator are the language's.
func inGo(l *i18n.Lang, o int64) string {
	switch {
	case o >= 1<<30:
		return l.GB(l.Decimal(float64(o) / (1 << 30)))
	case o >= 1<<20:
		return l.MB(strconv.FormatInt(o>>20, 10))
	}
	return l.KB(o >> 10)
}

// Bodies, route by route. A body is bounded at what its route needs, and a form is read only once
// the session is known (require, then readForm): before that, nothing of it is read. A multipart
// form takes up to 1 MB of memory and goes on to the disk beyond, and a body can stall. Raw uploads
// are left alone: they flow through to Zimbra, which bounds them, or have their own bound (the
// import of an archive, -import-max).
const (
	formSmall   = 64 << 10 // a few fields, or a selection of a few thousand items
	formText    = 1 << 20  // what someone writes: an event, a task, a contact, a setting, a rule
	formFile    = 32 << 20 // an address book or a calendar imported (.vcf, .csv, .ics)
	formCompose = 33 << 20 // the composer takes 32 MB (verifyWrite)
	rawBody     = -1
	maxFormTime = 3 * time.Minute
	maxRawTime  = time.Hour // 2 GB at 0.6 MB/s
)

// formLimits gives the routes whose body may exceed formSmall, by the pattern of their route.
func (s *Server) formLimits() map[string]int64 {
	limits := map[string]int64{
		// the composer
		"/redaction/brouillon":  formCompose,
		"/redaction/envoyer":    formCompose,
		"/redaction/rapide":     formCompose,
		"/redaction/abandonner": formCompose,
		"/redaction/format":     formCompose,
		// raw bodies: Zimbra bounds them, or the import its own way
		"/redaction/joindre":                   rawBody,
		"/fichiers/d/{dossier}/deposer":        rawBody,
		"/fichiers/d/{dossier}/f/{id}/version": rawBody,
		"/contacts/c/{carnet}/f/{id}/photo":    rawBody, // bounded by the route itself (maxContactPhoto)
		"/reglages/signatures/image":           rawBody, // bounded by the route itself (maxSignatureImage)
		"/reglages/archive/importer":           rawBody,
		// files read here
		"/fichiers/d/{dossier}/f/{id}/texte": 6*maxTextEdit + formSmall, // a byte of text takes up to six, encoded
		"/fichiers/apercu":                   6*maxTextEdit + formSmall, // the editor's text, for its preview
		"/contacts/c/{carnet}/import":        formFile,
		"/agenda/a/{agenda}/import":          formFile,
		"/office/callback/{access}":          maxOfficeCallback,
		// what someone writes
		"/agenda/evenements":                                formText,
		"/agenda/e/{id}":                                    formText,
		"/agenda/dispos":                                    formText,
		"/agenda/ressources":                                formText,
		"/agenda/e/{id}/transferer":                         formText,
		"/agenda/e/{id}/reponse":                            formText,
		"/agenda/e/{id}/proposer":                           formText,
		"/d/{dossier}/m/{id}/msg/{msg}/invitation/proposer": formText,
		"/d/{dossier}/m/{id}/msg/{msg}/invitation":          formText,
		"/d/{dossier}/m/{id}/msg/{msg}/invitation/repondre": formText,
		"/taches/l/{liste}":                                 formText,
		"/taches/l/{liste}/t/{id}":                          formText,
		"/nouveau":                                          formText, // a selection's recipients
		"/contacts/c/{carnet}":                              formText,
		"/contacts/c/{carnet}/f/{id}":                       formText,
		"/contacts/listes/{adresse}/membres":                formText,
		"/reglages/{section}":                               formText,
		"/reglages/signatures":                              formText,
		"/reglages/personas":                                formText,
		"/regle":                                            formText,
		"/reglages/regles":                                  formText,
	}
	out := make(map[string]int64, len(limits))
	for route, limit := range limits {
		out["POST "+s.prefix+route] = limit
	}
	return out
}

// rawKey marks a raw body in its request's context, with what bounds how many an account sends at
// once (*holds): require takes its place once the session is known.
type rawKey struct{}

// limitForms bounds each body at its route's need, without reading anything of it.
func (s *Server) limitForms(mux *http.ServeMux) http.Handler {
	limits := s.formLimits()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			mux.ServeHTTP(w, r)
			return
		}
		_, pattern := mux.Handler(r)
		limit, ok := limits[pattern]
		if !ok {
			limit = formSmall
		}
		if limit == rawBody {
			pool := s.uploads
			if pattern == "POST "+s.prefix+"/reglages/archive/importer" {
				pool = s.imports
			}
			r = r.WithContext(context.WithValue(r.Context(), rawKey{}, pool))
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(maxRawTime))
		} else {
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			// Not ReadTimeout: it would also end the event streams, which hold no body.
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(maxFormTime))
		}
		mux.ServeHTTP(w, r)
	})
}

// readForm reads a form within its route's bound: beyond, 413, said in words, and nothing else is
// done. A raw body is not a form, whatever it says it is.
func (s *Server) readForm(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Context().Value(rawKey{}) != nil {
		return true
	}
	var err error
	switch kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); kind {
	case "application/x-www-form-urlencoded":
		err = r.ParseForm()
	case "multipart/form-data":
		err = r.ParseMultipartForm(1 << 20)
	default:
		return true
	}
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		s.refuseWith(w, r, http.StatusRequestEntityTooLarge, lang(r).Tf("This form exceeds %s: it is not read.", inGo(lang(r), tooLarge.Limit)))
		return false
	case err != nil:
		s.badRequest(w, r, lang(r).T("This form is unreadable."))
		return false
	}
	return true
}

// selectStyle is the one inline style the page lets through, to the character: text-overflow:inherit,
// which WebKit puts of its own accord inside each <select> it builds, then checks against the page's
// policy and reports when refused, on every page that has a list, without any script or style of
// ours. Any other style attribute stays refused. The browser probe styles-en-ligne.json says when
// WebKit stops doing it: the hash then goes.
const selectStyle = "'sha256-3oFxofzq3N//6J8H86e9ul4WT2OkJrtonB66gn/TLJw='"

// csp is the application page's policy: no inline script, no inline style, no third-party domain.
const csp = "default-src 'self'; script-src 'self'; style-src 'self'; style-src-attr 'unsafe-hashes' " + selectStyle + "; img-src 'self' data:; " +
	"frame-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// security sets the common headers: a strict CSP (no inline script, no third-party domain), no
// iframe of our interface elsewhere, no type sniffing.
func security(prefix string, next http.Handler) http.Handler {
	return httpauth.Challenge("webmail", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		// htmx and the whole page share their addresses: without Vary, going back can bring out a
		// fragment. And mail has no business in a disk cache.
		if !strings.HasPrefix(r.URL.Path, prefix+"/static/") {
			h.Set("Vary", "HX-Request, HX-Target")
			h.Set("Cache-Control", "no-store")
		}
		h.Set("Content-Security-Policy", csp)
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
	}))
}

// funcMap is the template functions for the language l: those that say a word of the interface say it in l.
func (s *Server) funcMap(l *i18n.Lang) template.FuncMap {
	return template.FuncMap{
		"plusun": func(i int) int { return i + 1 },
		// unsent says that the attendees of an event written here are not told of it (mail.InvitationsUnsent).
		// noaway says that the source has no word for « away » (mail.NoAway): the form does not offer it.
		// blocde gives the template of a block the message the call was about.
		"blocde": blocde,
		"noaway": func() bool { u, ok := s.noAway.(mail.NoAway); return ok && u.NoAway() },
		// noproposal says that proposing another time is not offered (mail.NoProposal).
		"noproposal": func() bool { u, ok := s.noAway.(mail.NoProposal); return ok && u.NoProposal() },
		// noanswernote says that an answer to an invitation cannot carry a word (mail.NoAnswerNote).
		"noanswernote": func() bool { u, ok := s.noAway.(mail.NoAnswerNote); return ok && u.NoAnswerNote() },
		// nodedupe says that the copy sent to oneself is no choice (mail.NoDedupe); noreceiptalways, that « always send a read receipt » is not offered (mail.NoReceiptAlways).
		"nodedupe":  func() bool { u, ok := s.noAway.(mail.NoDedupe); return ok && u.NoDedupe() },
		"noclassic": func() bool { u, ok := s.noAway.(mail.NoClassic); return ok && u.NoClassic() },
		// offered says that a module or a section of the settings is in the menus: a source that does not hold it yet leaves it out (mail.Unoffering).
		"offered":         s.offeredKey,
		"noreceiptalways": func() bool { u, ok := s.noAway.(mail.NoReceiptAlways); return ok && u.NoReceiptAlways() },
		"unsent":          func() bool { return s.unsent != nil && s.unsent.InvitationsUnsent() },
		// dav says that the profiles of the Apple devices also carry the calendar and the contacts, by CalDAV and CardDAV (-clients dav=).
		"dav": func() bool { return s.clients != nil && s.clients.DAV.Host != "" },
		// lang is the code of the language of the page, for the lang attribute of its html element.
		"lang": l.Code,
		// say translates a key, and leaves a text already made as it is.
		"say":          l.Say,
		"contactLabel": func(c mail.Contact) string { return c.LabelIn(l) },
		// joinsay joins the names of a list, each translated when it is a key.
		"joinsay": func(list []string, sep string) string {
			out := make([]string, len(list))
			for i, s := range list {
				out[i] = l.Say(s)
			}
			return strings.Join(out, sep)
		},
		// nomAcces names the grantee of an access.
		"nomAcces": func(a interface{ Label(*i18n.Lang) string }) string { return a.Label(l) },
		// pixelsSaid is the line that tells the tracking pixels taken out of a message.
		"pixelsSaid": func(n int) string { return l.Nf(n, "%d tracking pixel removed", "%d tracking pixels removed") },
		// jourLong and jourCourt write a day in full words, and as a column head.
		"jourLong":  func(t time.Time) string { return dateLongue(l, t) },
		"jourCourt": func(t time.Time) string { return dayAbbr(l, t.Weekday()) },
		// listName is the title of the list a page shows.
		"listName": func(v interface{ ListNameIn(*i18n.Lang) string }) string { return v.ListNameIn(l) },
		// i18nJS is what the page hands its scripts: the language, and the translations of the keys they use.
		"i18nJS":     func() map[string]any { return l.ScriptTable(scriptKeys()) },
		"marque":     marque.HTML,
		"p":          func(path string) string { return s.prefix + path },
		"classique":  func() string { return s.classic },
		"codesource": func() SourceLink { return s.source },
		"version":    func() string { return s.version },
		// apercubureau: an office attachment can be previewed, through fluid-ng-convert or Document Server.
		"apercubureau": s.previewOffice,
		"corbeille":    func(folder string) bool { return folder == mail.FolderTrashed },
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
		"quand":     func(t time.Time) string { return s.when(l, t) },
		"quandLong": func(t time.Time) string { return s.whenLong(l, t) },
		"avatar":    avatar,
		"noms":      names,
		"droits":    func(d string) string { return mail.RightsTextIn(l.T, d) },
		"jusqua":    func(t time.Time) string { return fmt.Sprintf("%d %s %d", t.Day(), monthName(l, t.Month()), t.Year()) },
		"initiales": func(a string) string { return mail.Initials("", a) },
		"valsnom": func(name string) string {
			b, _ := json.Marshal(map[string]string{"nom": name})
			return string(b)
		},
		"valsacces": func(id string) string {
			b, _ := json.Marshal(map[string]string{"zid": id})
			return string(b)
		},
		"nav":        viewNav,
		"navroot":    navRoot,
		"plis":       folds,
		"navpli":     navFold,
		"navrootpli": navRootFold,
		"intrash":    inTrash,
		"navcarnet":  viewNavAddressBook,
		"navliste":   viewNavList,
		"requeteMembres": func(l []mail.Member) template.URL {
			q := url.Values{}
			for _, m := range l {
				if m.Email != "" {
					q.Add("a", valueAddress(mail.Address{Name: m.Name, Email: m.Email}))
				}
			}
			return template.URL(q.Encode())
		},
		"reponse":       func(r string) string { return mail.LabelResponse(l, r) },
		"rappelLibelle": func(m int) string { return mail.ReminderLabel(l, m) },
		"repetition":    func(e interface{ Recurrence(*i18n.Lang) string }) string { return e.Recurrence(l) },
		"choixRappels":  func(current int) []Choice { return reminderChoices(l, current) },
		"court3": func(s string) string {
			r := []rune(s)
			return string(r[:min(len(r), 3)])
		},
		"carte": func(e *mail.Event, link string, from ...string) InvitationView {
			return s.cardInvitation(l, e, link, from...)
		},
		"cartepartage":   func(p *mail.ShareReceived, link string) ShareNoticeView { return cardShare(l, p, link) },
		"navfichiers":    viewNavFiles,
		"octets":         func(n int64) string { return mail.SizeIn(l, n) },
		"boutonsreponse": buttonsResponse,
		"unapplied":      func(code, method string) string { return unappliedText(l, code, method) },
		"repondu":        repliedTo,
		"dispo": func(d string) string {
			return l.T(map[string]string{"F": i18n.Mark("Free"), "T": i18n.Mark("Tentative"), "O": i18n.Mark("Away")}[d])
		},
		"contient":   func(l []string, v string) bool { return slices.Contains(l, v) },
		"initialesM": func(m mail.Member) string { return mail.Initials(m.Name, m.Email) },
		"dateCourte": func(d string) string {
			if t, err := time.Parse("2006-01-02", d); err == nil {
				return t.Format("02/01/2006")
			}
			return d
		},
		"importable":     importKind,
		"valeurA":        func(c mail.Contact) string { return valueAddress(mail.Address{Name: c.Label(), Email: c.Email()}) },
		"choixTel":       func(k string) []Choice { return choicesOf(l, mail.PhoneKinds, k) },
		"choixAdresse":   func(k string) []Choice { return choicesOf(l, mail.AddressKinds, k) },
		"choixSite":      func(k string) []Choice { return choicesOf(l, mail.SiteKinds, k) },
		"choixDate":      func(k string) []Choice { return choicesOf(l, mail.DateKinds, k) },
		"libelleFiche":   func(k string) string { return l.T(cardLabels[k]) },
		"libelleAdresse": func(k string) string { return l.T(addressLabels[k]) },
		"siteWeb": func(u string) bool {
			u = strings.ToLower(u)
			return strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://")
		},
		"emailDe": func(l []string, i int) string {
			if i < len(l) {
				return l[i]
			}
			return ""
		},
		// adressesFiche: whom a record of the list's selection writes to, one per line: its address,
		// or a group's members.
		"adressesFiche": func(c mail.Contact) string {
			var l []string
			for _, m := range c.Members {
				if m.Email != "" {
					l = append(l, valueAddress(mail.Address{Name: m.Name, Email: m.Email}))
				}
			}
			if !c.Group && c.Email() != "" {
				l = []string{valueAddress(mail.Address{Name: c.Label(), Email: c.Email()})}
			}
			return strings.Join(l, "\n")
		},
		"go":      func(o int64) string { return inGo(l, o) },
		"icone":   icon,
		"polices": func() []choice { return named(l, composeFonts) },
		"tailles": func() []string { return composeSizes },
		"teintes": func() []choice { return named(l, composePalette) },
		"sauf":    func(a, b string) bool { return a != b },
		"egal":    func(a, b string) bool { return a == b },
		"join":    strings.Join,
		"pluriel": func(n int) bool { return n > 1 },
		// lire is a message of the thread; plugins says whether the menu of its « More » has an entry for the plugins (View.Plugins.Menu).
		"lire": func(folder, conv, search string, plugins bool, m mail.Message) MessageView {
			v := s.readMessage(l, folder, conv, search, m)
			v.PluginMenu = plugins
			return v
		},
		// lignepj is an attachment of the list, served from the message read, removable or not.
		"lignepj": func(link string, a mail.Attachment, removable bool) AttachmentRow {
			return AttachmentRow{Attachment: a, Link: link, Removable: removable}
		},
		"rcp":         func(field string, a mail.Address) RcpView { return RcpView{Field: field, Address: a} },
		"rcpIdentity": func(field string, a mail.Address) RcpView { return RcpView{Field: field, Identity: true, Address: a} },
		// enordre gives a thread's messages in the order shown: the most recent first, or as read.
		"enordre": func(ms []mail.Message, newest bool) []mail.Message {
			if !newest {
				return ms
			}
			out := slices.Clone(ms)
			slices.Reverse(out)
			return out
		},
		"feuille":   hasItsSheet,
		"suivi":     func(action string, f bool) FlaggedView { return FlaggedView{Action: action, Flagged: f} },
		"blocpj":    func(id string, l []FormFile) FilesBlock { return FilesBlock{ID: id, Files: l} },
		"boutonlu":  func(action string, n bool) ReadView { return ReadView{Action: action, Unread: n} },
		"lignelu":   func(id string, n, outside bool) RowReadView { return RowReadView{ID: id, Unread: n, Outside: outside} },
		"etiquette": func(action string, t []mail.Tag) TagView { return TagView{Action: action, Tags: t} },
		"etiquettevers": func(action, target string, t []mail.Tag) TagView {
			return TagView{Action: action, Tags: t, Target: target}
		},
		"nomstags": namesTags,
		"valstag":  valsRetrait,
		"imagesmail": func(html string) lecture.RemoteImages {
			_, im := lecture.Clean(html, false)
			if low := strings.ToLower(html); strings.Contains(low, "<style") && strings.Contains(low, "url(") {
				_, n := lecture.SheetsCounted(html, true) // a counter alone in a stylesheet counts too
				im.Pixels += n
			}
			return im
		},
	}
}

// offers says whether the menus, the palette, the help and the shortcuts list a module or a section of the settings (mail.Unoffered…): a source that does not hold it yet says so
// (mail.Unoffering); without that word, everything is offered.
func (s *Server) offers(key string) bool {
	u, ok := s.noAway.(mail.Unoffering)
	return !ok || !u.Unoffered(key)
}

// offeredKey is the template function « offered »: a key misspelt in a template would be offered without a word, so it is refused.
func (s *Server) offeredKey(key string) (bool, error) {
	if !slices.Contains(mail.UnofferedKeys, key) {
		return false, fmt.Errorf("offered: %q is not a key of mail.Unoffering", key)
	}
	return s.offers(key), nil
}
