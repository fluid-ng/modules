package web

import (
	"cmp"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// SettingsSection is an entry of the left column of the preferences.
type SettingsSection struct {
	ID, Title, Icon string
	Active          bool
}

var settingsSections = []SettingsSection{
	{ID: "general", Title: "Général", Icon: "gear"},
	{ID: "personas", Title: "Personas", Icon: "user"},
	{ID: "signatures", Title: "Signatures", Icon: "pen"},
	{ID: "filtres", Title: "Filtres", Icon: "tagicon"},
	{ID: "absence", Title: "Réponse automatique", Icon: "reply"},
	{ID: "partages", Title: "Partages reçus", Icon: "fichiers"},
	{ID: "confiance", Title: "Expéditeurs de confiance", Icon: "valide"},
	{ID: "securite", Title: "Sécurité", Icon: "bouclier"},
	{ID: "aide", Title: "Aide", Icon: "search"},
}

// SettingsHeader is what every preferences page shows around its articles.
type SettingsHeader struct {
	CSRF, Done, Error string
	Section           string
	Sections          []SettingsSection
}

func (s *Server) settingsHeader(w http.ResponseWriter, r *http.Request, section string) SettingsHeader {
	e := SettingsHeader{CSRF: tokenCSRF(w, r), Section: section, Sections: slices.Clone(settingsSections)}
	for i := range e.Sections {
		e.Sections[i].Active = e.Sections[i].ID == section
	}
	return e
}

// SettingsView is what the settings page receives.
type SettingsView struct {
	SettingsHeader
	HelpPalette    []HelpRow
	HelpOperators  []HelpOperator
	HelpGroups     []HelpGroup
	Personas       []PersonaRow
	Signatures     []SignatureRow
	Absence        mail.Absence
	From, To       string
	Direction      string // "envoi" for rules on sent mail
	Rules          []RuleView
	TrustedSenders []string
	Received       []ReceivedView
	Security       SecurityView
}

var (
	markupTags = regexp.MustCompile(`<[^>]+>`)
	jumpsHTML  = regexp.MustCompile(`(?i)<br\s*/?>|</p>\s*<p[^>]*>`)
)

func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	section := cmp.Or(r.PathValue("section"), settingsSections[0].ID)
	if !slices.ContainsFunc(settingsSections, func(e SettingsSection) bool { return e.ID == section }) {
		http.NotFound(w, r)
		return
	}
	if v, ok := s.viewSettings(w, r, section); ok {
		s.render(w, "reglages", v)
	}
}

// refuseSetting redisplays the page with the reason for the refusal. keep puts the input back in
// it: nobody is made to retype a text because a date was wrong.
func (s *Server) refuseSetting(w http.ResponseWriter, r *http.Request, section, pattern string, keep func(*SettingsView)) {
	v, ok := s.viewSettings(w, r, section)
	if !ok {
		return
	}
	v.Done, v.Error = "", pattern
	keep(&v)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusUnprocessableEntity)
	s.render(w, "reglages", v)
}

var messagesSettings = map[string]string{"double-auth-desactivee": "Double authentification désactivée.",
	"application-revoquee": "Mot de passe d’application révoqué.", "appareil-revoque": "Confiance retirée.", "signature": "Signature enregistrée.", "signature-supprimee": "Signature supprimée.",
	"persona": "Persona enregistré.", "persona-supprime": "Persona supprimé.", "absence": "Réponse automatique enregistrée.", "regle": "Règle enregistrée.", "regle-supprimee": "Règle supprimée.", "confiance": "Adresse retirée.", "monter": "Partage ajouté à votre liste."}

func settingsMessage(ok string) string {
	if n, found := strings.CutPrefix(ok, "appliquee-"); found {
		switch n {
		case "0":
			return "Règle appliquée : aucun message ne correspondait."
		case "1":
			return "Règle appliquée à 1 message."
		}
		if _, err := strconv.Atoi(n); err == nil {
			return "Règle appliquée à " + n + " messages."
		}
		return ""
	}
	return messagesSettings[ok]
}

// viewSettings reads what one section shows, and nothing else: a section that cannot be read must
// not keep the others from opening.
func (s *Server) viewSettings(w http.ResponseWriter, r *http.Request, section string) (SettingsView, bool) {
	ctx := r.Context()
	v := SettingsView{SettingsHeader: s.settingsHeader(w, r, section)}
	v.Done = settingsMessage(r.URL.Query().Get("ok"))
	var err error
	switch section {
	case "securite":
		v.Security, err = s.securityView(r)
	case "personas":
		v.Personas, err = s.personaRows(r)
	case "signatures":
		v.Signatures, err = s.signatureRows(r)
	case "absence":
		if v.Absence, err = s.store.Absence(ctx); err == nil {
			if !v.Absence.From.IsZero() {
				v.From = v.Absence.From.In(s.now().Location()).Format("2006-01-02")
			}
			if !v.Absence.To.IsZero() {
				v.To = v.Absence.To.In(s.now().Location()).Format("2006-01-02")
			}
		}
	case "filtres":
		var rules []mail.Rule
		var set mail.FilterSet
		set, v.Direction = filterSetOf(r)
		if rules, err = s.store.Rules(ctx, set); err == nil {
			names := s.namesFolders(ctx)
			for _, e := range rules {
				v.Rules = append(v.Rules, RuleView{Rule: e, If: ifRule(e), Then: thenRule(e, names)})
			}
		}
	case "partages":
		var received []mail.ShareReceived
		if received, err = s.store.SharesReceived(ctx); err == nil {
			for _, p := range received {
				v.Received = append(v.Received, ReceivedView{p})
			}
		}
	case "confiance":
		v.TrustedSenders, err = s.store.TrustedSenders(ctx)
	case "aide":
		v.HelpPalette, v.HelpOperators, v.HelpGroups = helpPalette, helpOperators, helpGroups
	}
	if err != nil && !s.readSettingFailed(w, r, err) {
		return v, false
	}
	return v, true
}

// readSettingFailed: an unreadable section does not prevent opening the others, except lost
// session.
func (s *Server) readSettingFailed(w http.ResponseWriter, r *http.Request, err error) bool {
	if errors.Is(err, mail.ErrSession) {
		s.failure(w, r, err)
		return false
	}
	s.log.Warn("réglages", "err", err)
	return true
}

func (s *Server) writeSettings(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	section := r.PathValue("section")
	var err error
	switch section {
	case "absence":
		a, pattern := s.absenceOfForm(r)
		if pattern != "" {
			s.refuseSetting(w, r, "absence", pattern, func(v *SettingsView) {
				v.Absence, v.From, v.To = a, r.PostFormValue("du"), r.PostFormValue("au")
			})
			return
		}
		err = s.store.WriteAbsence(ctx, a)
	case "confiance":
		err = s.store.RemoveTrustedSender(ctx, r.PostFormValue("adresse"))
	case "monter":
		if err = s.addShare(ctx, r); errors.Is(err, mail.ErrExistsAlready) {
			s.refuseSetting(w, r, "partages", "Ce partage est déjà dans votre liste, ou un dossier porte son nom.", func(*SettingsView) {})
			return
		}
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	page := map[string]string{"monter": "partages"}[section]
	http.Redirect(w, r, s.prefix+"/reglages/"+cmp.Or(page, section)+"?ok="+url.QueryEscape(section), http.StatusSeeOther)
}

// absenceOfForm reads the automatic reply, and says what is wrong with the input.
func (s *Server) absenceOfForm(r *http.Request) (mail.Absence, string) {
	a := mail.Absence{Active: r.PostFormValue("active") != "", Message: r.PostFormValue("message")}
	read := func(field string) (time.Time, error) {
		v := r.PostFormValue(field)
		if v == "" {
			return time.Time{}, nil
		}
		return time.ParseInLocation("2006-01-02", v, s.now().Location())
	}
	var errOf, errTo error
	a.From, errOf = read("du")
	a.To, errTo = read("au")
	switch {
	case errOf != nil || errTo != nil:
		return a, "Ces dates ne sont pas valides."
	case !a.From.IsZero() && !a.To.IsZero() && a.To.Before(a.From):
		return a, "La date de fin précède la date de début."
	case a.Active && strings.TrimSpace(a.Message) == "":
		return a, "Écrivez le message à envoyer, ou décochez la réponse automatique."
	}
	return a, ""
}

// nameInvalid says why a name is not suitable. Zimbra also refuses these characters: saying so here
// avoids a more obscure error.
func nameInvalid(name, empty, forbidden, explanation string) string {
	switch {
	case name == "":
		return empty
	case utf8.RuneCountInString(name) > 128:
		return "Ce nom est trop long : 128 caractères au plus."
	case name == "." || name == ".." || strings.ContainsAny(name, forbidden) || strings.IndexFunc(name, unicode.IsControl) >= 0:
		return explanation
	}
	return ""
}

func nameFolder(rawSource string) (name, pattern string) {
	name = strings.TrimSpace(rawSource)
	return name, nameInvalid(name, "Donnez un nom au dossier.", "/:\"", "Un nom de dossier ne peut contenir ni /, ni :, ni guillemets.")
}

// nameTag: the comma separates labels in Zimbra's responses.
func nameTag(rawSource string) (name, pattern string) {
	name = strings.TrimSpace(rawSource)
	return name, nameInvalid(name, "Donnez un nom à l’étiquette.", "/:\",", "Un nom d’étiquette ne peut contenir ni /, ni :, ni virgule, ni guillemets.")
}

// errorName explains refusals due to the chosen name; the rest is an ordinary failure.
func (s *Server) errorName(w http.ResponseWriter, r *http.Request, err error, alreadyTaken string) {
	switch {
	case errors.Is(err, mail.ErrExistsAlready):
		s.refuse(w, r, alreadyTaken)
	case errors.Is(err, mail.ErrNameRefused):
		s.refuse(w, r, "Le serveur n’accepte pas ce nom.")
	default:
		s.failure(w, r, err)
	}
}

// back is the page the request comes from.
func (s *Server) back(r *http.Request) string {
	if u, err := url.Parse(r.Referer()); err == nil && strings.HasPrefix(u.Path, s.prefix+"/") {
		// The calendar view and date are in the request.
		if strings.HasPrefix(u.Path, s.prefix+"/agenda") {
			return u.RequestURI()
		}
		return u.Path
	}
	return s.prefix + "/"
}

// trust adds a sender to the trust list, from a message's banner.
func (s *Server) trust(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	address := strings.TrimSpace(r.PostFormValue("adresse"))
	if !strings.Contains(address, "@") || strings.ContainsAny(address, " \r\n") {
		s.refuse(w, r, "Cette adresse n’est pas valide.")
		return
	}
	if err := s.store.AddTrustedSender(r.Context(), address); err != nil {
		s.failure(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// newFolder creates a folder, at the root or under parent.
func (s *Server) newFolder(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	name, pattern := nameFolder(r.PostFormValue("nom"))
	if pattern != "" {
		s.refuse(w, r, pattern)
		return
	}
	if err := s.store.CreateFolder(r.Context(), name, r.PostFormValue("parent"), ""); err != nil {
		s.errorName(w, r, err, "Un dossier porte déjà ce nom à cet endroit.")
		return
	}
	s.goTo(w, r, s.back(r))
}

// folderRequest finds the request's folder, whatever its module.
func (s *Server) folderRequest(w http.ResponseWriter, r *http.Request) (mail.Folder, bool) {
	f, err := s.findFolder(r.Context(), r.PathValue("id"))
	if err != nil {
		s.failure(w, r, err)
		return mail.Folder{}, false
	}
	return f, true
}

// findFolder looks for a folder in the mail, then in the other modules: for Zimbra, they are all
// folders, and they are managed the same way.
func (s *Server) findFolder(ctx context.Context, id string) (mail.Folder, error) {
	for _, read := range []func(context.Context) ([]mail.Folder, error){s.store.Folders, s.store.AddressBooks, s.store.ListsTasks, s.store.FoldersFiles, s.store.Calendars} {
		folders, err := read(ctx)
		if err != nil {
			return mail.Folder{}, err
		}
		for _, f := range folders {
			if f.ID == id || f.Remote == id {
				return f, nil
			}
		}
	}
	return mail.Folder{}, mail.ErrNotFound
}

// renameFolder changes the name of a personal folder.
func (s *Server) renameFolder(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	f, ok := s.folderRequest(w, r)
	if !ok {
		return
	}
	if f.Icon != "folder" || f.Share {
		s.refuse(w, r, "Ce dossier ne se renomme pas.")
		return
	}
	name, pattern := nameFolder(r.PostFormValue("nom"))
	if pattern != "" {
		s.refuse(w, r, pattern)
		return
	}
	if read := map[string]func(context.Context) ([]mail.Folder, error){"appointment": s.store.Calendars, "contact": s.store.AddressBooks}[f.View]; read != nil {
		l, err := read(r.Context())
		if err != nil {
			s.failure(w, r, err)
			return
		}
		if nameDisplayedTaken(l, name, f.ID) {
			s.refuse(w, r, alreadyTaken)
			return
		}
	}
	if err := s.store.RenameFolder(r.Context(), f.ID, name); err != nil {
		s.errorName(w, r, err, "Un dossier porte déjà ce nom à cet endroit.")
		return
	}
	s.goTo(w, r, s.back(r))
}

// allowed tells whether an action applies to this folder. The browser offers only those; the server
// checks it, because some are final.
func allowed(f mail.Folder, op mail.OpFolder) bool {
	switch op {
	case mail.FolderEmpty:
		return f.Icon == "trash" || f.Icon == "junk"
	case mail.FolderRemove:
		return f.Link
	case mail.FolderTrash:
		return f.Icon == "folder" && !f.Trash && !f.Share
	case mail.FolderRestore, mail.FolderDestroy:
		return f.Icon == "folder" && f.Trash && !f.Share
	}
	return false
}

// actFolder applies an action to the whole folder. The displayed page may disappear with it.
func (s *Server) actFolder(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	f, ok := s.folderRequest(w, r)
	if !ok {
		return
	}
	op := mail.OpFolder(r.PostFormValue("op"))
	if !allowed(f, op) {
		s.refuse(w, r, "Cette action n’est pas possible sur ce dossier.")
		return
	}
	if op == mail.FolderRestore && f.View == "document" {
		op = mail.RestoreToFiles // the root would put it beside Files, not inside
	}
	if err := s.store.ActFolder(r.Context(), f.ID, op); err != nil {
		s.errorName(w, r, err, "Un dossier porte déjà ce nom à cet endroit.")
		return
	}
	if op == mail.FolderEmpty {
		s.goTo(w, r, s.back(r))
		return
	}
	s.goTo(w, r, s.withoutThisPage(r, f.ID))
}

// newTag creates a label, from the sidebar.
func (s *Server) newTag(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	name, pattern := nameTag(r.PostFormValue("nom"))
	if pattern != "" {
		s.refuse(w, r, pattern)
		return
	}
	if err := s.store.CreateTag(r.Context(), name); err != nil {
		s.errorName(w, r, err, "Une étiquette porte déjà ce nom.")
		return
	}
	s.goTo(w, r, s.back(r))
}

// tagRequested finds the request's label.
func (s *Server) tagRequested(w http.ResponseWriter, r *http.Request) (mail.Folder, bool) {
	f, ok := s.folderRequest(w, r)
	if ok && !f.IsTag {
		s.refuse(w, r, "Ce n’est pas une étiquette.")
		return f, false
	}
	return f, ok
}

// withoutThisPage redirects to the home page if the originating page shows what has just
// disappeared.
func (s *Server) withoutThisPage(r *http.Request, id string) string {
	target := s.back(r)
	for _, m := range []struct{ page, fold string }{{"/d/", "/"}, {"/contacts/c/", "/contacts"}, {"/taches/l/", "/taches"}, {"/fichiers/d/", "/fichiers"}, {"/agenda/a/", "/agenda"}} {
		page := s.prefix + m.page + id
		if target == page || strings.HasPrefix(target, page+"/") {
			return s.prefix + m.fold
		}
	}
	return target
}

// renameTag changes the name of a label.
func (s *Server) renameTag(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	f, ok := s.tagRequested(w, r)
	if !ok {
		return
	}
	name, pattern := nameTag(r.PostFormValue("nom"))
	if pattern != "" {
		s.refuse(w, r, pattern)
		return
	}
	if err := s.store.RenameTag(r.Context(), f.ID, name); err != nil {
		s.errorName(w, r, err, "Une étiquette porte déjà ce nom.")
		return
	}
	// The demo's identifier follows the name: we do not stay on a page that no longer exists.
	s.goTo(w, r, s.withoutThisPage(r, f.ID))
}

// deleteTag removes a label from the account. Its messages remain.
func (s *Server) deleteTag(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	f, ok := s.tagRequested(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteTag(r.Context(), f.ID); err != nil {
		s.failure(w, r, err)
		return
	}
	s.goTo(w, r, s.withoutThisPage(r, f.ID))
}

// allRead marks a folder as read.
func (s *Server) allRead(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	// A share is marked on its owner's side: the local link has no unread count of its own.
	target := r.PathValue("dossier")
	if f, err := s.findFolder(r.Context(), target); err == nil && f.Remote != "" {
		target = f.Remote
	}
	if err := s.store.MarkRead(r.Context(), target); err != nil {
		s.failure(w, r, err)
		return
	}
	v := View{Folder: mail.Folder{ID: r.PathValue("dossier")}, Selection: r.URL.Query().Get("sel")}
	if err := s.autocomplete(r.Context(), &v); err != nil {
		s.failure(w, r, err)
		return
	}
	s.render(w, "liste-a-jour", v)
}

// original shows the message as it was received, in plain text: never interpreted by the browser,
// since it comes from outside and is displayed on the interface's origin.
func (s *Server) original(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.Original(r.Context(), r.PathValue("msg"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	defer p.Body.Close()
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": mail.NameFile(p.Name)}))
	if _, err := io.Copy(w, p.Body); err != nil {
		s.log.Info("original interrompu", "err", err)
	}
}
