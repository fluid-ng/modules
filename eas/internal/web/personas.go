package web

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"net/mail"
	"slices"
	"strings"
	"unicode/utf8"

	zmail "github.com/fluid-ng/modules/front/internal/mail"
)

// maxSignatureHTML is zimbraMailSignatureMaxLength by default, markup included.
const maxSignatureHTML = 10240

// PersonaRow is a persona in the list.
type PersonaRow struct {
	zmail.Persona
	Label, Signature, ReplySignature string
	Refused                          bool // the server would not send from this address
	FolderNames                      string
}

// SignatureRow is a signature in the list.
type SignatureRow struct {
	zmail.Signature
	Preview string
	UsedBy  []string
}

func personaLabel(p zmail.Persona) string {
	if p.Default {
		return "Principal"
	}
	return p.Name
}

func signatureName(l []zmail.Signature, id string) string {
	if i := slices.IndexFunc(l, func(s zmail.Signature) bool { return s.ID == id }); i >= 0 {
		return l[i].Name
	}
	return ""
}

func (s *Server) personaRows(r *http.Request) ([]PersonaRow, error) {
	ctx := r.Context()
	personas, err := s.store.Personas(ctx)
	if err != nil {
		return nil, err
	}
	signatures, err := s.store.Signatures(ctx)
	if err != nil {
		return nil, err
	}
	addresses, err := s.store.SendAddresses(ctx)
	if err != nil {
		return nil, err
	}
	names := s.ruledFolderNames(ctx, personas)
	rows := make([]PersonaRow, 0, len(personas))
	for _, p := range personas {
		row := PersonaRow{Persona: p, Label: personaLabel(p), Signature: signatureName(signatures, p.SignatureID),
			ReplySignature: signatureName(signatures, p.ReplySignatureID), Refused: !addresses.Allows(p.FromAddress)}
		var ruled []string
		for _, id := range p.FolderIDs {
			if name := names[id]; name != "" {
				ruled = append(ruled, name)
			}
		}
		row.FolderNames = strings.Join(ruled, ", ")
		rows = append(rows, row)
	}
	return rows, nil
}

// ruledFolderNames names the folders by ID, once a persona needs them. A folder list that cannot be
// read must not close the settings.
func (s *Server) ruledFolderNames(ctx context.Context, personas []zmail.Persona) map[string]string {
	names := map[string]string{}
	if !slices.ContainsFunc(personas, func(p zmail.Persona) bool { return p.FolderRule }) {
		return names
	}
	folders, err := s.store.Folders(ctx)
	if err != nil {
		s.log.Warn("dossiers", "err", err)
		return names
	}
	for _, d := range folders {
		names[d.ID] = d.Name
	}
	return names
}

func (s *Server) signatureRows(r *http.Request) ([]SignatureRow, error) {
	ctx := r.Context()
	signatures, err := s.store.Signatures(ctx)
	if err != nil {
		return nil, err
	}
	personas, err := s.store.Personas(ctx)
	if err != nil {
		return nil, err
	}
	rows := make([]SignatureRow, 0, len(signatures))
	for _, sig := range signatures {
		row := SignatureRow{Signature: sig, Preview: strings.Join(strings.Fields(markupTags.ReplaceAllString(jumpsHTML.ReplaceAllString(sig.HTML, " "), "")), " ")}
		for _, p := range personas {
			if p.SignatureID == sig.ID || p.ReplySignatureID == sig.ID {
				row.UsedBy = append(row.UsedBy, personaLabel(p))
			}
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// PersonaForm is the page of one persona.
type PersonaForm struct {
	SettingsHeader
	Persona         zmail.Persona
	Title           string
	AutoText        string
	AnyAddress      bool
	Addresses       []Option
	Signatures      []Option
	ReplySignatures []Option
	Folders         []FolderChoice
}

// FolderChoice is a folder a persona's rule can name.
type FolderChoice struct {
	Option
	Depth int
}

// mailFolder says whether a folder can be named in a rule: it holds this account's own mail.
func mailFolder(d zmail.Folder) bool {
	return d.Path != "" && d.View == "" && !d.Share && !d.Trash
}

// chosenFolders reads the folders of a rule. One the form does not offer, such as a shared folder
// named in Classic, stays: saving the rest must not erase it in silence.
func chosenFolders(posted, stored []string, folders []zmail.Folder) []string {
	offered := func(id string) bool {
		return slices.ContainsFunc(folders, func(d zmail.Folder) bool { return d.ID == id && mailFolder(d) })
	}
	var out []string
	for _, id := range stored {
		if !offered(id) {
			out = append(out, id)
		}
	}
	for _, id := range posted {
		if offered(id) {
			out = append(out, id)
		}
	}
	return out
}

func optionsOf(signatures []zmail.Signature, chosen string) []Option {
	out := make([]Option, 0, len(signatures))
	for _, sig := range signatures {
		out = append(out, Option{Value: sig.ID, Name: sig.Name, Chosen: sig.ID == chosen})
	}
	return out
}

func (s *Server) renderPersonaForm(w http.ResponseWriter, r *http.Request, f PersonaForm, code int) {
	ctx := r.Context()
	signatures, err := s.store.Signatures(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	addresses, err := s.store.SendAddresses(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	folders, err := s.store.Folders(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	for _, d := range folders {
		if mailFolder(d) {
			f.Folders = append(f.Folders, FolderChoice{Option{Value: d.ID, Name: d.Name, Chosen: slices.Contains(f.Persona.FolderIDs, d.ID)}, d.Depth})
		}
	}
	problem := f.Error
	f.SettingsHeader = s.settingsHeader(w, r, "personas")
	f.Error = problem
	f.AnyAddress = addresses.Any
	for _, a := range addresses.Addresses {
		f.Addresses = append(f.Addresses, Option{Value: a, Name: a, Chosen: strings.EqualFold(a, f.Persona.FromAddress)})
	}
	if current := f.Persona.FromAddress; current != "" && !slices.ContainsFunc(f.Addresses, func(o Option) bool { return o.Chosen }) {
		f.Addresses = append(f.Addresses, Option{Value: current, Name: current + " (non autorisée)", Chosen: true})
	}
	f.Signatures, f.ReplySignatures = optionsOf(signatures, f.Persona.SignatureID), optionsOf(signatures, f.Persona.ReplySignatureID)
	f.Title = "Nouveau persona"
	if f.Persona.ID != "" {
		f.Title = personaLabel(f.Persona)
	}
	if f.AutoText == "" {
		f.AutoText = strings.Join(f.Persona.AutoAddresses, "\n")
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	s.render(w, "persona-form", f)
}

func (s *Server) findPersona(r *http.Request, id string) (zmail.Persona, bool, error) {
	personas, err := s.store.Personas(r.Context())
	if err != nil {
		return zmail.Persona{}, false, err
	}
	i := slices.IndexFunc(personas, func(p zmail.Persona) bool { return p.ID == id })
	if i < 0 {
		return zmail.Persona{}, false, nil
	}
	return personas[i], true, nil
}

// personaForm opens a persona, or an empty form. A new one starts with the account's display name
// and chooses itself automatically: that is what a persona is mostly for.
func (s *Server) personaForm(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	f := PersonaForm{Persona: zmail.Persona{AutoReply: true}}
	if id != "" {
		p, ok, err := s.findPersona(r, id)
		if err != nil || !ok {
			s.failure(w, r, cmpError(err))
			return
		}
		f.Persona = p
	} else if personas, err := s.store.Personas(r.Context()); err == nil && len(personas) > 0 {
		f.Persona.FromName = personas[0].FromName
	}
	s.renderPersonaForm(w, r, f, http.StatusOK)
}

func cmpError(err error) error {
	if err != nil {
		return err
	}
	return zmail.ErrNotFound
}

func validAddress(a string) bool {
	parsed, err := mail.ParseAddress(a)
	return err == nil && parsed.Address == a
}

// personaFromForm reads the form over what is stored: the account's own persona keeps its name, and
// an address that was already there can stay, so that changing a signature is not refused for it.
func personaFromForm(r *http.Request, stored zmail.Persona, addresses zmail.SendAddresses, others []zmail.Persona, folders []zmail.Folder) (zmail.Persona, string, string) {
	p := stored
	autoText := r.PostFormValue("autoadresses")
	if !p.Default {
		p.Name = strings.TrimSpace(r.PostFormValue("nom"))
	}
	p.FromName = strings.TrimSpace(r.PostFormValue("affichage"))
	p.FromAddress = strings.TrimSpace(r.PostFormValue("adresse"))
	p.ReplyToName = strings.TrimSpace(r.PostFormValue("repondreanom"))
	p.ReplyToAddress = strings.TrimSpace(r.PostFormValue("repondrea"))
	p.SignatureID, p.ReplySignatureID = r.PostFormValue("signature"), r.PostFormValue("signaturereponse")
	p.AutoReply = r.PostFormValue("auto") != ""
	p.AutoAddresses = strings.FieldsFunc(autoText, func(c rune) bool { return c == ',' || c == ';' || c == ' ' || c == '\n' || c == '\r' || c == '\t' })
	if p.AutoReply && len(p.AutoAddresses) == 0 {
		p.AutoAddresses = []string{p.FromAddress}
	}
	p.FolderRule = r.PostFormValue("regledossier") != ""
	p.FolderIDs = chosenFolders(r.PostForm["dossier"], stored.FolderIDs, folders)
	if p.ReplyToAddress == "" {
		p.ReplyToName = ""
	}
	switch {
	case p.Name == "":
		return p, autoText, "Donnez un nom à ce persona."
	case utf8.RuneCountInString(p.Name) > 128:
		return p, autoText, "Le nom est trop long : 128 caractères au plus."
	case strings.EqualFold(p.Name, "DEFAULT") && !p.Default,
		slices.ContainsFunc(others, func(o zmail.Persona) bool { return o.ID != p.ID && strings.EqualFold(o.Name, p.Name) }):
		return p, autoText, "Un persona porte déjà ce nom."
	case !validAddress(p.FromAddress):
		return p, autoText, "L’adresse d’envoi n’est pas valide."
	case !addresses.Allows(p.FromAddress) && !strings.EqualFold(p.FromAddress, stored.FromAddress):
		return p, autoText, "Cette adresse n’est pas autorisée sur ce compte : le serveur enverrait depuis l’adresse principale, sans prévenir."
	case p.ReplyToAddress != "" && !validAddress(p.ReplyToAddress):
		return p, autoText, "L’adresse de réponse n’est pas valide."
	}
	for _, a := range p.AutoAddresses {
		if !validAddress(a) {
			return p, autoText, "Adresse de réception invalide : " + a
		}
	}
	if p.FolderRule && len(p.FolderIDs) == 0 {
		return p, autoText, "Choisissez au moins un dossier pour ce persona."
	}
	return p, autoText, ""
}

func (s *Server) savePersona(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	personas, err := s.store.Personas(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	addresses, err := s.store.SendAddresses(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	folders, err := s.store.Folders(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	var stored zmail.Persona
	if id := r.PostFormValue("id"); id != "" {
		i := slices.IndexFunc(personas, func(p zmail.Persona) bool { return p.ID == id })
		if i < 0 {
			s.failure(w, r, zmail.ErrNotFound)
			return
		}
		stored = personas[i]
	}
	p, autoText, problem := personaFromForm(r, stored, addresses, personas, folders)
	if problem == "" {
		err := s.store.SavePersona(ctx, p)
		switch {
		case errors.Is(err, zmail.ErrExistsAlready):
			problem = "Un persona porte déjà ce nom."
		case err != nil:
			s.failure(w, r, err)
			return
		}
	}
	if problem != "" {
		s.renderPersonaForm(w, r, PersonaForm{SettingsHeader: SettingsHeader{Error: problem}, Persona: p, AutoText: autoText}, http.StatusUnprocessableEntity)
		return
	}
	http.Redirect(w, r, s.prefix+"/reglages/personas?ok=persona", http.StatusSeeOther)
}

func (s *Server) deletePersona(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	id := r.PostFormValue("id")
	p, ok, err := s.findPersona(r, id)
	if err != nil || !ok {
		s.failure(w, r, cmpError(err))
		return
	}
	if p.Default {
		http.Error(w, "le persona principal ne se supprime pas", http.StatusBadRequest)
		return
	}
	if err := s.store.DeletePersona(r.Context(), id); err != nil {
		s.failure(w, r, err)
		return
	}
	http.Redirect(w, r, s.prefix+"/reglages/personas?ok=persona-supprime", http.StatusSeeOther)
}

// SignatureForm is the page of one signature.
type SignatureForm struct {
	SettingsHeader
	Signature zmail.Signature
	Body      template.HTML
}

func (s *Server) renderSignatureForm(w http.ResponseWriter, r *http.Request, f SignatureForm, code int) {
	problem := f.Error
	f.SettingsHeader = s.settingsHeader(w, r, "signatures")
	f.Error = problem
	f.Signature.HTML = sanitize(policySignature, f.Signature.HTML)
	f.Body = template.HTML(f.Signature.HTML)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	s.render(w, "signature-form", f)
}

func (s *Server) signatureForm(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		s.renderSignatureForm(w, r, SignatureForm{}, http.StatusOK)
		return
	}
	signatures, err := s.store.Signatures(r.Context())
	if err != nil {
		s.failure(w, r, err)
		return
	}
	i := slices.IndexFunc(signatures, func(sig zmail.Signature) bool { return sig.ID == id })
	if i < 0 {
		s.failure(w, r, zmail.ErrNotFound)
		return
	}
	s.renderSignatureForm(w, r, SignatureForm{Signature: signatures[i]}, http.StatusOK)
}

func (s *Server) saveSignature(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	sig := zmail.Signature{ID: r.PostFormValue("id"), Name: strings.TrimSpace(r.PostFormValue("nom")),
		HTML: sanitize(policySignature, r.PostFormValue("html"))}
	problem := ""
	switch {
	case sig.Name == "":
		problem = "Donnez un nom à cette signature."
	case utf8.RuneCountInString(sig.Name) > 128:
		problem = "Le nom est trop long : 128 caractères au plus."
	case utf8.RuneCountInString(sig.HTML) > maxSignatureHTML:
		problem = "La signature est trop longue : 10 240 caractères au plus, mise en forme comprise."
	}
	if problem == "" {
		err := s.store.SaveSignature(r.Context(), sig)
		switch {
		case errors.Is(err, zmail.ErrExistsAlready):
			problem = "Une signature porte déjà ce nom."
		case err != nil:
			s.failure(w, r, err)
			return
		}
	}
	if problem != "" {
		s.renderSignatureForm(w, r, SignatureForm{SettingsHeader: SettingsHeader{Error: problem}, Signature: sig}, http.StatusUnprocessableEntity)
		return
	}
	http.Redirect(w, r, s.prefix+"/reglages/signatures?ok=signature", http.StatusSeeOther)
}

// deleteSignature also takes it off the personas that use it: Zimbra would keep the dangling id.
func (s *Server) deleteSignature(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	ctx, id := r.Context(), r.PostFormValue("id")
	personas, err := s.store.Personas(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	for _, p := range personas {
		if p.SignatureID != id && p.ReplySignatureID != id {
			continue
		}
		if p.SignatureID == id {
			p.SignatureID = ""
		}
		if p.ReplySignatureID == id {
			p.ReplySignatureID = ""
		}
		if err := s.store.SavePersona(ctx, p); err != nil {
			s.failure(w, r, err)
			return
		}
	}
	if err := s.store.DeleteSignature(ctx, id); err != nil {
		s.failure(w, r, err)
		return
	}
	http.Redirect(w, r, s.prefix+"/reglages/signatures?ok=signature-supprimee", http.StatusSeeOther)
}
