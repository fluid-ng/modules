package web

import (
	"context"
	"errors"
	"net/http"
	netmail "net/mail"
	"slices"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// ShareView is the content of a folder's sharing dialog.
type ShareView struct {
	Folder   mail.Folder
	Access   []mail.Access
	Error    string
	Done     string
	Input    string // address to keep in case of refusal
	External bool   // the address is not an account on the server: we ask before opening
}

// shareable tells whether a folder can be shared. The views and the pass-through folders match no
// folder that could be opened to someone.
func shareable(f mail.Folder) bool {
	if f.IsTag || f.Share || f.Trash || f.Icon == "junk" || f.Icon == "trash" || f.Icon == "draft" {
		return false
	}
	_, err := strconv.Atoi(f.ID)
	return err == nil
}

// shareRequest finds the request's folder, if it can be shared.
func (s *Server) shareRequest(w http.ResponseWriter, r *http.Request) (mail.Folder, bool) {
	f, ok := s.folderRequest(w, r)
	if ok && !shareable(f) {
		s.refuse(w, r, "Ce dossier ne se partage pas.")
		return f, false
	}
	return f, ok
}

func (s *Server) renderShare(w http.ResponseWriter, r *http.Request, v ShareView) {
	access, err := s.store.Access(r.Context(), v.Folder.ID)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	v.Access = access
	s.render(w, "partage", v)
}

// sharePage shows who sees a folder, and what is needed to add more.
func (s *Server) sharePage(w http.ResponseWriter, r *http.Request) {
	if f, ok := s.shareRequest(w, r); ok {
		s.renderShare(w, r, ShareView{Folder: f})
	}
}

// share grants access. A refusal comes back in the dialog, with the input.
func (s *Server) share(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	f, ok := s.shareRequest(w, r)
	if !ok {
		return
	}
	input, rights := strings.TrimSpace(r.PostFormValue("adresse")), r.PostFormValue("droits")
	v := ShareView{Folder: f, Input: input}
	a, err := netmail.ParseAddress(input)
	switch {
	case err != nil:
		v.Error = "Cette adresse n’est pas valide."
	case strings.EqualFold(a.Address, s.account(r)):
		v.Error = "C’est votre propre compte."
	case !mail.ValidRight(rights):
		v.Error = "Choisissez les droits à donner."
	}
	// The confirmation carries the address: if corrected in the meantime, it is asked again.
	if v.Error == "" && strings.EqualFold(r.PostFormValue("externe"), a.Address) {
		switch err := s.store.ShareExternal(r.Context(), f.ID, a.Address); {
		case errors.Is(err, mail.ErrRefused):
			v.Error = "Le serveur n’autorise pas le partage vers cette adresse."
		case err != nil:
			s.failure(w, r, err)
			return
		default:
			v.Done, v.Input = "Invitation envoyée à "+a.Address+", en lecture seule.", ""
		}
		s.renderShare(w, r, v)
		return
	}
	if v.Error == "" {
		switch err := s.store.Share(r.Context(), f.ID, a.Address, rights); {
		case errors.Is(err, mail.ErrUnknown):
			v.External, v.Input = true, a.Address
		case errors.Is(err, mail.ErrRefused):
			v.Error = "Le serveur n’autorise pas le partage vers cette adresse."
		case err != nil:
			s.failure(w, r, err)
			return
		default:
			v.Done, v.Input = "Accès donné à "+a.Address+".", ""
		}
	}
	s.renderShare(w, r, v)
}

// removeAccess takes back a grantee's access.
func (s *Server) removeAccess(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	f, ok := s.shareRequest(w, r)
	if !ok {
		return
	}
	if err := s.store.RemoveAccess(r.Context(), f.ID, r.PostFormValue("zid")); err != nil {
		s.failure(w, r, err)
		return
	}
	s.renderShare(w, r, ShareView{Folder: f, Done: "Accès retiré."})
}

// ReceivedView is a row of the received shares.
type ReceivedView struct {
	mail.ShareReceived
}

// Title names what is shared: the raw path speaks English.
func (v ReceivedView) Title() string {
	switch v.Path {
	case "/", "":
		return "Toute la boîte"
	case "/Inbox":
		return "Boîte de réception"
	case "/Sent":
		return "Envoyés"
	case "/Drafts":
		return "Brouillons"
	case "/Briefcase":
		return "Fichiers"
	case "/Calendar":
		return "Agenda"
	case "/Contacts":
		return "Contacts"
	}
	return v.Path[strings.LastIndex(v.Path, "/")+1:]
}

// Kind tells what it is.
func (v ReceivedView) Kind() string {
	switch v.View {
	case "contact":
		return "Contacts"
	case "appointment":
		return "Agenda"
	case "document":
		return "Fichiers"
	}
	return "Courrier"
}

// From tells whose it is.
func (v ReceivedView) From() string {
	if v.NameOwner != "" {
		return v.NameOwner
	}
	return v.Owner
}

// Right tells what can be done with it.
func (v ReceivedView) Right() string { return mail.RightsLabel(v.Rights) }

// addShare finds a received share according to the server, never according to what the browser
// sends, and mounts it.
func (s *Server) addShare(ctx context.Context, r *http.Request) error {
	received, err := s.store.SharesOf(ctx, r.PostFormValue("zid"))
	if err != nil {
		return err
	}
	for _, p := range received {
		if p.IDFolder == r.PostFormValue("rid") {
			return s.store.Mount(ctx, p)
		}
	}
	return mail.ErrNotFound
}

// ShareNoticeView is the card of a share announced by a mail.
type ShareNoticeView struct {
	ReceivedView
	Action string
}

// Icon tells which icon the card carries.
func (v ShareNoticeView) Icon() string {
	switch v.View {
	case "contact":
		return "user"
	case "appointment":
		return "cal"
	case "document":
		return "fichiers"
	}
	return "folder"
}

// cardShare prepares the card; lien is the address of the message that announces it.
func cardShare(p *mail.ShareReceived, link string) ShareNoticeView {
	return ShareNoticeView{ReceivedView{*p}, link + "/partage"}
}

// announcementShare tells where to look for what was just added.
func announcementShare(v ReceivedView) string {
	switch v.View {
	case "contact":
		return "Carnet ajouté à vos contacts."
	case "appointment":
		return "Agenda ajouté à votre liste."
	case "document":
		return "Dossier ajouté à vos fichiers."
	}
	return "Dossier ajouté à votre liste."
}

// acceptShare adds to the account's list the share that a mail announces, then moves that mail to
// the trash, like the Classic client: the notice has served. The share is re-read from the message
// on the server side, never from the request.
func (s *Server) acceptShare(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	id, folderID, msg := r.PathValue("id"), r.PathValue("dossier"), r.PathValue("msg")
	m, err := s.store.Message(ctx, msg)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if m.Share == nil {
		s.refuse(w, r, "Ce partage n’est plus proposé.")
		return
	}
	v := View{Folder: mail.Folder{ID: folderID}, Selection: id, CSRF: tokenCSRF(w, r)}
	if err := s.loadList(ctx, &v); err != nil {
		s.failure(w, r, err)
		return
	}
	after := next(v.List, id)
	if !m.Share.Mounted {
		if err := s.store.Mount(ctx, *m.Share); errors.Is(err, mail.ErrExistsAlready) {
			s.refuse(w, r, "Un dossier porte déjà ce nom : renommez-le, puis recommencez.")
			return
		} else if err != nil {
			s.failure(w, r, err)
			return
		}
	}
	if err := s.store.TrashMessage(ctx, msg); err != nil {
		s.failure(w, r, err)
		return
	}
	if err := s.loadList(ctx, &v); err != nil {
		s.failure(w, r, err)
		return
	}
	announce(w, announcementShare(ReceivedView{*m.Share}))
	if slices.ContainsFunc(v.List, func(c mail.Conversation) bool { return c.ID == id }) {
		// The conversation has other messages: only the card goes away.
		if err := s.autocomplete(ctx, &v); err != nil {
			s.failure(w, r, err)
			return
		}
		s.render(w, "liste-a-jour", v)
		return
	}
	s.afterDeparture(w, r, &v, folderID, after)
}
