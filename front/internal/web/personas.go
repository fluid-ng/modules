// SPDX-License-Identifier: AGPL-3.0-or-later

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

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/lecture"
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

func personaLabel(l *i18n.Lang, p zmail.Persona) string {
	if p.Default {
		return l.T("Primary|persona")
	}
	if p.Name == "" { // an identity has no name of its own
		return p.FromAddress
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
		row := PersonaRow{Persona: p, Label: personaLabel(lang(r), p), Signature: signatureName(signatures, p.SignatureID),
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
				row.UsedBy = append(row.UsedBy, personaLabel(lang(r), p))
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
	var folders []zmail.Folder
	if !s.identityBased() {
		if folders, err = s.store.Folders(ctx); err != nil {
			s.failure(w, r, err)
			return
		}
	}
	for _, d := range folders {
		if mailFolder(d) {
			f.Folders = append(f.Folders, FolderChoice{Option{Value: d.ID, Name: d.Name, Chosen: slices.Contains(f.Persona.FolderIDs, d.ID)}, d.Depth})
		}
	}
	problem := f.Error
	f.SettingsHeader = s.settingsHeader(w, r, "personas")
	f.Error = problem
	if f.Identities {
		f.Title = lang(r).T("New identity")
		if f.Persona.ID != "" {
			f.Title = personaLabel(lang(r), f.Persona)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(code)
		s.render(w, r, "persona-form", f)
		return
	}
	f.AnyAddress = addresses.Any
	for _, a := range addresses.Addresses {
		f.Addresses = append(f.Addresses, Option{Value: a, Name: a, Chosen: strings.EqualFold(a, f.Persona.FromAddress)})
	}
	if current := f.Persona.FromAddress; current != "" && !slices.ContainsFunc(f.Addresses, func(o Option) bool { return o.Chosen }) {
		f.Addresses = append(f.Addresses, Option{Value: current, Name: lang(r).Tf("%s (not allowed)", current), Chosen: true})
	}
	f.Signatures, f.ReplySignatures = optionsOf(signatures, f.Persona.SignatureID), optionsOf(signatures, f.Persona.ReplySignatureID)
	f.Title = lang(r).T("New persona")
	if f.Persona.ID != "" {
		f.Title = personaLabel(lang(r), f.Persona)
	}
	if f.AutoText == "" {
		f.AutoText = strings.Join(f.Persona.AutoAddresses, "\n")
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	s.render(w, r, "persona-form", f)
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
		return p, autoText, lang(r).T("Give this persona a name.")
	case utf8.RuneCountInString(p.Name) > 128:
		return p, autoText, lang(r).T("The name is too long: 128 characters at most.")
	case strings.EqualFold(p.Name, "DEFAULT") && !p.Default,
		slices.ContainsFunc(others, func(o zmail.Persona) bool { return o.ID != p.ID && strings.EqualFold(o.Name, p.Name) }):
		return p, autoText, lang(r).T("A persona already has this name.")
	case !validAddress(p.FromAddress):
		return p, autoText, lang(r).T("The sending address is not valid.")
	case !addresses.Allows(p.FromAddress) && !strings.EqualFold(p.FromAddress, stored.FromAddress):
		return p, autoText, lang(r).T("This address is not allowed on this account: the server would send from the main address, without a warning.")
	case p.ReplyToAddress != "" && !validAddress(p.ReplyToAddress):
		return p, autoText, lang(r).T("The reply address is not valid.")
	}
	for _, a := range p.AutoAddresses {
		if !validAddress(a) {
			return p, autoText, lang(r).Tf("Invalid receiving address: %s", a)
		}
	}
	if p.FolderRule && len(p.FolderIDs) == 0 {
		return p, autoText, lang(r).T("Choose at least one folder for this persona.")
	}
	return p, autoText, ""
}

func (s *Server) savePersona(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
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
	identities := s.identityBased()
	var folders []zmail.Folder
	if !identities {
		if folders, err = s.store.Folders(ctx); err != nil {
			s.failure(w, r, err)
			return
		}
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
	var p zmail.Persona
	var autoText, problem string
	if identities {
		p, autoText, problem = identityFromForm(r, stored)
	} else {
		p, autoText, problem = personaFromForm(r, stored, addresses, personas, folders)
	}
	if problem == "" {
		err := s.store.SavePersona(ctx, p)
		var said *zmail.Said
		switch {
		case identities && errors.As(err, &said):
			problem = i18n.In(lang(r), said.Err)
		case errors.Is(err, zmail.ErrExistsAlready):
			problem = lang(r).T("A persona already has this name.")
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
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	id := r.PostFormValue("id")
	p, ok, err := s.findPersona(r, id)
	if err != nil || !ok {
		s.failure(w, r, cmpError(err))
		return
	}
	if p.Default {
		http.Error(w, lang(r).T("The main persona cannot be deleted."), http.StatusBadRequest)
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
	Cards     []CardChoice // the contacts whose card can go with the signature
	// The bound of an image, said before it is chosen (« 256 Ko ») and given to reglages.js in bytes.
	ImageMax      string
	ImageMaxBytes int64
}

// CardChoice is a contact offered as the signature's card.
type CardChoice struct{ ID, Label string }

// maxCards bounds the contacts the signature's card is chosen among: the first of « Contacts », by
// name, and the one already chosen.
const maxCards = 500

func (s *Server) renderSignatureForm(w http.ResponseWriter, r *http.Request, f SignatureForm, code int) {
	problem := f.Error
	f.SettingsHeader = s.settingsHeader(w, r, "signatures")
	f.Error = problem
	f.Signature.HTML = sanitize(lecture.PolicySignature, f.Signature.HTML)
	f.Body = template.HTML(s.shownImages(f.Signature.HTML))
	if !f.Identities {
		f.Cards = s.cardChoices(r.Context(), f.Signature.ContactID)
	}
	f.ImageMax, f.ImageMaxBytes = weightSaid(lang(r), maxSignatureImage), maxSignatureImage
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	s.render(w, r, "signature-form", f)
}

// cardChoices lists the contacts offered as a signature's card; unreadable, only the one chosen, so
// that saving keeps it.
func (s *Server) cardChoices(ctx context.Context, chosen string) []CardChoice {
	l, err := s.store.ListContacts(ctx, zmail.AddressBookContacts, "", 0, maxCards)
	if err != nil {
		s.log.Warn("signature: contacts", "err", err)
	}
	var out []CardChoice
	for _, c := range l {
		if !c.Group {
			out = append(out, CardChoice{ID: c.ID, Label: strings.TrimSpace(c.LabelIn(i18n.From(ctx)) + " " + angle(c.Email()))})
		}
	}
	if chosen != "" && !slices.ContainsFunc(out, func(c CardChoice) bool { return c.ID == chosen }) {
		label := i18n.From(ctx).T("The chosen contact")
		if c, err := s.store.Contact(ctx, zmail.AddressBookContacts, chosen); err == nil {
			label = c.LabelIn(i18n.From(ctx))
		}
		out = append([]CardChoice{{ID: chosen, Label: label}}, out...)
	}
	return out
}

// angle writes an address as « <address> », nothing when there is none.
func angle(a string) string {
	if a == "" {
		return ""
	}
	return "<" + a + ">"
}

func (s *Server) signatureForm(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		if s.identityBased() {
			s.failure(w, r, zmail.ErrNotFound) // a signature belongs to an identity: it is not made alone
			return
		}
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
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	sig := zmail.Signature{ID: r.PostFormValue("id"), Name: strings.TrimSpace(r.PostFormValue("nom")),
		HTML: withoutEmptyImages(sanitize(lecture.PolicySignature, r.PostFormValue("html"))), ContactID: strings.TrimSpace(r.PostFormValue("carte"))}
	problem := ""
	if s.identityBased() {
		s.saveIdentitySignature(w, r, sig)
		return
	}
	// The card is a contact of the account's Contacts, what the editor offers: read there, it exists;
	// gone, the server would refuse each message that takes the signature. One from elsewhere, a
	// mounted share say, would send someone else's record with each of them.
	if sig.ContactID != "" {
		switch c, err := s.store.Contact(r.Context(), zmail.AddressBookContacts, sig.ContactID); {
		case errors.Is(err, zmail.ErrNotFound), err == nil && c.AddressBookID != zmail.AddressBookContacts:
			problem = lang(r).T("This contact is no longer in your Contacts: choose another.")
		case err != nil:
			s.failure(w, r, err)
			return
		}
	}
	switch {
	case problem != "":
	case sig.Name == "":
		problem = lang(r).T("Give this signature a name.")
	case utf8.RuneCountInString(sig.Name) > 128:
		problem = lang(r).T("The name is too long: 128 characters at most.")
	case utf8.RuneCountInString(sig.HTML) > maxSignatureHTML:
		problem = lang(r).T("The signature is too long: 10,240 characters at most, formatting included.")
	}
	if problem == "" {
		err := s.store.SaveSignature(r.Context(), sig)
		switch {
		case errors.Is(err, zmail.ErrExistsAlready):
			problem = lang(r).T("A signature already has this name.")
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
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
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

// maxIdentityName is what the core takes of the display name of an identity, in bytes.
const maxIdentityName = 256

// identityFromForm reads the form of an identity over what is stored: the display name and the reply address. The address of an
// existing identity is the stored one, whatever the form says; the rest (signature, copy) is not on this page and stays.
func identityFromForm(r *http.Request, stored zmail.Persona) (zmail.Persona, string, string) {
	p := stored
	p.FromName = strings.TrimSpace(r.PostFormValue("affichage"))
	p.ReplyToName = strings.TrimSpace(r.PostFormValue("repondreanom"))
	p.ReplyToAddress = strings.TrimSpace(r.PostFormValue("repondrea"))
	if stored.ID == "" {
		p.FromAddress = strings.TrimSpace(r.PostFormValue("adresse"))
	}
	if p.ReplyToAddress == "" {
		p.ReplyToName = ""
	}
	switch {
	case !validAddress(p.FromAddress):
		return p, "", lang(r).T("The sending address is not valid.")
	case len(p.FromName) > maxIdentityName, len(p.ReplyToName) > maxIdentityName:
		return p, "", lang(r).Tf("The name is too long: %d bytes at most.", maxIdentityName)
	case strings.ContainsAny(p.FromName+p.ReplyToName, "\r\n"):
		return p, "", lang(r).T("The name must be on one line.")
	case p.ReplyToAddress != "" && !validAddress(p.ReplyToAddress):
		return p, "", lang(r).T("The reply address is not valid.")
	}
	return p, "", ""
}

// maxIdentitySignature is what the core keeps of a signature, in bytes, for each form.
const maxIdentitySignature = 65536

// saveIdentitySignature writes the signature of an identity: the HTML as cleaned, and its text, which the core does not derive. The
// bound is the core's, in bytes, and it is said here, after the cleaning, for each form: the core only says that a property is invalid.
func (s *Server) saveIdentitySignature(w http.ResponseWriter, r *http.Request, sig zmail.Signature) {
	sig.Name, sig.ContactID = "", ""
	sig.Text = ""
	if sig.HTML != "" {
		sig.Text = strings.TrimSpace(inText(`<div class="signature">` + sig.HTML + `</div>`))
	}
	problem := ""
	switch {
	case sig.ID == "":
		s.failure(w, r, zmail.ErrNotFound)
		return
	case len(sig.HTML) > maxIdentitySignature || len(sig.Text) > maxIdentitySignature:
		problem = lang(r).T("The signature is too long: 64 KiB at most, formatting included.")
	default:
		err := s.store.SaveSignature(r.Context(), sig)
		var said *zmail.Said
		switch {
		case errors.As(err, &said):
			problem = i18n.In(lang(r), said.Err)
		case err != nil:
			s.failure(w, r, err)
			return
		}
	}
	if problem != "" {
		signatures, _ := s.store.Signatures(r.Context())
		if i := slices.IndexFunc(signatures, func(x zmail.Signature) bool { return x.ID == sig.ID }); i >= 0 {
			sig.Name = signatures[i].Name
		}
		s.renderSignatureForm(w, r, SignatureForm{SettingsHeader: SettingsHeader{Error: problem}, Signature: sig}, http.StatusUnprocessableEntity)
		return
	}
	http.Redirect(w, r, s.prefix+"/reglages/signatures?ok=signature", http.StatusSeeOther)
}

// identityBased says whether the personas of this source are identities (mail.IdentityBased).
func (s *Server) identityBased() bool { return s.identities != nil && s.identities.IdentityBased() }

// plainAbsence says whether the automatic reply of this source is a message and its dates (mail.PlainAbsence).
func (s *Server) plainAbsence() bool { return s.plain != nil && s.plain.PlainAbsence() }
