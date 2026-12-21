// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"cmp"
	"context"
	"errors"
	"html"
	"net/http"
	netmail "net/mail"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// ShareView is the content of a folder's sharing dialog.
type ShareView struct {
	Folder   mail.Folder
	Access   []mail.Access
	Offered  []Choice // the rights the source gives
	Notifies bool     // the source tells the grantee itself: no word, no message
	Error    string
	Done     string
	Input    string // address to keep in case of refusal
	Note     string // the note for the notice, kept the same way
	Silent   bool   // no message about the share, as Classic offers
	External bool   // the address is not an account on the server: we ask before opening
	// The public access (partage_public.go): the one in force, its addresses; or whether it can be
	// offered, and the step that asks, with the subfolders it opens too.
	Public        *mail.Access
	Links         []PublicLink
	Publishable   bool
	ConfirmPublic bool
	Below         []string
}

// shareable tells whether a folder can be shared. The views and the pass-through folders match no
// folder that could be opened to someone.
func shareable(f mail.Folder) bool {
	if f.IsTag || f.Share || f.Trash || f.Icon == "junk" || f.Icon == "trash" || f.Icon == "draft" ||
		(f.ID == mail.FolderFilesShared && f.View == "document") {
		return false
	}
	if f.CanShare {
		return true
	}
	_, err := strconv.Atoi(f.ID)
	return err == nil
}

// shareRequest finds the request's folder, if it can be shared.
func (s *Server) shareRequest(w http.ResponseWriter, r *http.Request) (mail.Folder, bool) {
	f, ok := s.folderRequest(w, r)
	if ok && !shareable(f) {
		s.refuse(w, r, lang(r).T("This folder cannot be shared."))
		return f, false
	}
	return f, ok
}

func (s *Server) renderShare(w http.ResponseWriter, r *http.Request, v ShareView) {
	ctx := r.Context()
	access, err := s.store.Access(ctx, v.Folder.ID)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	loc := s.store.Timezone(ctx)
	for i := range access {
		access[i].Expires = access[i].Expires.In(loc)
	}
	v.Access = access
	v.Offered, v.Notifies = s.shareChoices(ctx), s.notifiesItself()
	if i := slices.IndexFunc(access, func(a mail.Access) bool { return a.Type == mail.GranteePublic }); i >= 0 {
		v.Public = &access[i]
		v.Links = s.publicLinks(ctx, v.Folder)
	} else if !v.ConfirmPublic {
		v.Publishable = s.publicRefusal(ctx, v.Folder, access) == ""
	}
	s.render(w, r, "partage", v)
}

// offeredRights are the rights the source gives in a share: all three, unless it says otherwise.
func (s *Server) offeredRights(ctx context.Context) []string {
	if s.terms != nil {
		return s.terms.ShareRights(ctx)
	}
	return []string{mail.ReadRight, mail.WriteRight, mail.ManageRight}
}

// notifiesItself says whether the source tells the grantee of a share itself, in the grantee's account.
func (s *Server) notifiesItself() bool { return s.terms != nil && s.terms.ShareNotifies() }

// shareChoices are the rights of the sharing dialog, in the words of the dialog.
func (s *Server) shareChoices(ctx context.Context) []Choice {
	l := i18n.From(ctx)
	var out []Choice
	for _, d := range s.offeredRights(ctx) {
		label := l.T(mail.RightsKey(d))
		switch d {
		case mail.ReadRight:
			label = l.T("Read|right")
		case mail.ManageRight:
			label = l.T("Manage")
		}
		out = append(out, Choice{Value: d, Label: label})
	}
	return out
}

// externalAllowed says whether the account may share with an address outside the server
// (zimbraExternalSharingEnabled); an attribute the front cannot read counts as a refusal.
func (s *Server) externalAllowed(ctx context.Context) bool {
	info, err := s.store.Info(ctx)
	return err == nil && info.ExternalSharing
}

var externalRefused = i18n.Mark("Sharing with an outside address is not allowed for this account.")

// sharePage shows who sees a folder, and what is needed to add more.
func (s *Server) sharePage(w http.ResponseWriter, r *http.Request) {
	if f, ok := s.shareRequest(w, r); ok {
		s.renderShare(w, r, ShareView{Folder: f})
	}
}

// share grants access. A refusal comes back in the dialog, with the input.
func (s *Server) share(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	f, ok := s.shareRequest(w, r)
	if !ok {
		return
	}
	input, rights := strings.TrimSpace(r.PostFormValue("adresse")), r.PostFormValue("droits")
	// A note in the notice, as Classic's « Ajouter une note au mail standard », or no message at
	// all, « Ne pas envoyer de mail à propos de ce partage ».
	note := strings.TrimSpace(strings.ReplaceAll(r.PostFormValue("mot"), "\r\n", "\n"))
	silent := r.PostFormValue("silence") == "1"
	if silent {
		note = ""
	}
	l := lang(r)
	v := ShareView{Folder: f, Input: input, Note: note, Silent: silent}
	a, err := netmail.ParseAddress(input)
	switch {
	case err != nil:
		v.Error = l.T("This address is not valid.")
	case strings.EqualFold(a.Address, s.account(r)):
		v.Error = l.T("This is your own account.")
	case !mail.ValidRight(rights):
		v.Error = l.T("Choose the rights to give.")
	case utf8.RuneCountInString(note) > maxNoteShare:
		v.Error = l.T("The note is over 2000 characters: shorten it.")
	}
	// The confirmation carries the address: if corrected in the meantime, it is asked again.
	if v.Error == "" && strings.EqualFold(r.PostFormValue("externe"), a.Address) {
		if !s.externalAllowed(r.Context()) {
			v.Error = l.T(externalRefused)
			s.renderShare(w, r, v)
			return
		}
		switch err := s.store.ShareExternal(r.Context(), f.ID, a.Address, note); {
		case errors.Is(err, mail.ErrRefused):
			v.Error = l.T("The server does not allow sharing with this address.")
		case err != nil:
			s.failure(w, r, err)
			return
		default:
			v.Done, v.Input, v.Note = l.Tf("Invitation sent to %s, read-only.", a.Address), "", ""
		}
		s.renderShare(w, r, v)
		return
	}
	if v.Error == "" {
		var said *mail.Said
		switch err := s.store.Share(r.Context(), f.ID, a.Address, rights); {
		case errors.Is(err, mail.ErrUnknown) && !s.externalAllowed(r.Context()):
			v.Error = l.Tf("%s has no account on this server.", a.Address) + " " + l.T(externalRefused)
		case errors.Is(err, mail.ErrUnknown):
			v.External, v.Input = true, a.Address
		case errors.Is(err, mail.ErrRefused):
			v.Error = l.T("The server does not allow sharing with this address.")
		case errors.As(err, &said):
			// What the source says in its own words (the core does not give the right to manage a share): said as it is.
			v.Error = i18n.In(l, said.Err)
		case errors.Is(err, mail.ErrGuestLeft):
			v.Error = l.Tf("%s has no account on this server, and the access opened for them could not be taken back. Remove it in Settings > Sharing, \"Shared by me\".", a.Address)
		case err != nil:
			s.failure(w, r, err)
			return
		default:
			v.Done, v.Input, v.Note, v.Silent = l.Tf("Access given to %s.", a.Address), "", "", false
			if s.notifiesItself() {
				// The source tells accounts; a list is not told (its members are not).
				v.Done = l.Tf("Access given to %s. They are told in their account.", a.Address)
				if access, err := s.store.Access(r.Context(), f.ID); err == nil && slices.ContainsFunc(access, func(g mail.Access) bool {
					return g.Type == mail.GranteeGroup && strings.EqualFold(g.Name, a.Address)
				}) {
					v.Done = l.Tf("Access given to %s.", a.Address)
				}
			} else if silent {
				v.Done = l.Tf("Access given to %s, without a mail.", a.Address)
			} else if err := s.store.NotifyShare(r.Context(), f.ID, a.Address, mail.ShareNew, note); err != nil {
				// The access is there all the same: it shows in their received shares.
				s.log.Warn("share: notice", "err", err)
				v.Done = l.Tf("Access given to %s. The mail announcing it could not be sent.", a.Address)
			}
		}
	}
	s.renderShare(w, r, v)
}

// removeAccess takes back a grantee's access.
func (s *Server) removeAccess(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	f, ok := s.shareRequest(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	access, err := s.store.Access(ctx, f.ID)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	zid := r.PostFormValue("zid")
	if !slices.ContainsFunc(access, func(a mail.Access) bool { return a.ID == zid }) {
		s.refuse(w, r, lang(r).T("This access no longer exists."))
		return
	}
	switch err := s.revokeAccess(ctx, f.ID, zid); {
	case errors.Is(err, errAccessKept):
		s.refuse(w, r, lang(r).T(accessKept))
		return
	case err != nil:
		s.failure(w, r, err)
		return
	}
	s.renderShare(w, r, ShareView{Folder: f, Done: lang(r).T("Access removed.")})
}

// errAccessKept is an access the server still lists once taken back.
var errAccessKept = errors.New("access still there after its removal")

var accessKept = i18n.Mark("The access is still there: the server did not remove it. Try again.")

// revokeAccess takes an access back, then reads the folder's accesses again: one still listed is
// said, never announced as removed.
func (s *Server) revokeAccess(ctx context.Context, folder, zid string) error {
	if err := s.store.RemoveAccess(ctx, folder, zid); err != nil {
		return err
	}
	after, err := s.store.Access(ctx, folder)
	if err != nil {
		return err
	}
	if i := slices.IndexFunc(after, func(a mail.Access) bool { return a.ID == zid }); i >= 0 {
		s.log.Warn("share: access still there after its removal", "folder", folder, "type", after[i].Type)
		return errAccessKept
	}
	return nil
}

// ReceivedView is a row of the received shares.
type ReceivedView struct {
	mail.ShareReceived
	lang *i18n.Lang // the language of the page; English when nil
}

// Title names what is shared: the raw path speaks English.
func (v ReceivedView) Title() string { return v.TitleIn(v.lang) }

// TitleIn is Title in the language l.
func (v ReceivedView) TitleIn(l *i18n.Lang) string {
	switch v.Path {
	case "/", "":
		return l.T("Whole mailbox")
	case "/Inbox":
		return l.T("Inbox")
	case "/Sent":
		return l.T("Sent")
	case "/Drafts":
		return l.T("Drafts")
	case "/Briefcase":
		return l.T("Files")
	case "/Calendar":
		return l.T("Calendar")
	case "/Contacts":
		return l.T("Contacts")
	}
	return v.Path[strings.LastIndex(v.Path, "/")+1:]
}

// Kind tells what it is.
func (v ReceivedView) Kind() string { return v.lang.T(kindOfView(v.View)) }

// From tells whose it is.
func (v ReceivedView) From() string {
	if v.NameOwner != "" {
		return v.NameOwner
	}
	return v.Owner
}

// Right tells what can be done with it.
func (v ReceivedView) Right() string { return mail.RightsTextIn(v.lang.T, v.Rights) }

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
	Action  string
	Decline string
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
func cardShare(l *i18n.Lang, p *mail.ShareReceived, link string) ShareNoticeView {
	return ShareNoticeView{ReceivedView{*p, l}, link + "/partage", link + "/partage/refuser"}
}

// announcementShare tells where to look for what was just added.
func announcementShare(l *i18n.Lang, v ReceivedView) string {
	switch v.View {
	case "contact":
		return l.T("Address book added to your contacts.")
	case "appointment":
		return l.T("Calendar added to your list.")
	case "document":
		return l.T("Folder added to your files.")
	}
	return l.T("Folder added to your list.")
}

// acceptShare adds to the account's list the share that a mail announces, then moves that mail to
// the trash, like the Classic client: the notice has served. The share is re-read from the message
// on the server side, never from the request.
func (s *Server) acceptShare(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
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
		s.refuse(w, r, lang(r).T("This share is no longer offered."))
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
			s.refuse(w, r, lang(r).T("A folder already has this name: rename it, then try again."))
			return
		} else if err != nil {
			s.failure(w, r, err)
			return
		}
	}
	s.leaveNotice(w, r, &v, folderID, id, after, msg, announcementShare(lang(r), ReceivedView{*m.Share, lang(r)}))
}

// leaveNotice moves a share's notice to the trash once it has served, says what was done, and
// shows the list without it: the next conversation, or the same one when it holds other messages.
func (s *Server) leaveNotice(w http.ResponseWriter, r *http.Request, v *View, folderID, id, after, msg, said string) {
	ctx := r.Context()
	if err := s.store.TrashMessage(ctx, msg); err != nil {
		s.failure(w, r, err)
		return
	}
	if err := s.loadList(ctx, v); err != nil {
		s.failure(w, r, err)
		return
	}
	announce(w, said)
	if slices.ContainsFunc(v.List, func(c mail.Conversation) bool { return c.ID == id }) {
		// The conversation has other messages: only the card goes away.
		if err := s.autocomplete(ctx, v); err != nil {
			s.failure(w, r, err)
			return
		}
		s.render(w, r, "liste-a-jour", *v)
		return
	}
	s.afterDeparture(w, r, v, folderID, after)
}

// declineShare declines the share that a mail announces, as Classic does (ZmDeclineShareDialog):
// a message tells its owner, with the account's note, unless the account asks to send none; then
// the notice goes to the trash. The share stays granted, only its owner takes it back; a share
// already in the account's list is not offered. The share is re-read from the message on the
// server side, never from the request.
func (s *Server) declineShare(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	id, folderID, msg := r.PathValue("id"), r.PathValue("dossier"), r.PathValue("msg")
	note := strings.TrimSpace(strings.ReplaceAll(r.PostFormValue("mot"), "\r\n", "\n"))
	if utf8.RuneCountInString(note) > maxNoteShare {
		s.refuse(w, r, lang(r).T("The note is over 2000 characters: shorten it."))
		return
	}
	m, err := s.store.Message(ctx, msg)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if m.Share == nil {
		s.refuse(w, r, lang(r).T("This share is no longer offered."))
		return
	}
	shared := ReceivedView{*m.Share, lang(r)}
	if m.Share.Mounted {
		s.refuse(w, r, lang(r).T("This share is already in your list."))
		return
	}
	v := View{Folder: mail.Folder{ID: folderID}, Selection: id, CSRF: tokenCSRF(w, r)}
	if err := s.loadList(ctx, &v); err != nil {
		s.failure(w, r, err)
		return
	}
	after := next(v.List, id)
	l := lang(r)
	said := l.T("Share declined, without a mail.")
	if r.PostFormValue("silence") != "1" {
		me, err := s.store.Identity(ctx)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		if err := s.store.DeclineShare(ctx, declineMessage(l, shared, me, m.Email, note)); err != nil {
			s.failure(w, r, err)
			return
		}
		said = l.Tf("Share declined; a mail tells %s.", shared.From())
	}
	s.leaveNotice(w, r, &v, folderID, id, after, msg, said)
}

// declineMessage writes the message that declines a share in Classic's words (ZmMsg
// shareDeclinedSubject, shareDeclinedText, shareDeclinedHtml, shareNotesHtml). It goes to the
// owner, and to whoever sent the notice for them.
func declineMessage(l *i18n.Lang, v ReceivedView, me mail.Identity, sender, note string) mail.ShareDecline {
	grantee := cmp.Or(me.Name, me.Account)
	role, actions := classicRole(l, v.Rights)
	to := []mail.Address{{Name: v.NameOwner, Email: v.Owner}}
	if sender != "" && !strings.EqualFold(sender, v.Owner) {
		to = append(to, mail.Address{Email: sender})
	}
	// The labels are Classic's, with the space that French puts before a colon where French is the language.
	colon := func(label string) string { return label + l.T(":") }
	title := l.Tf("%s declined the share of \"%s\"", grantee, v.TitleIn(l))
	text := colon(l.T("Declined")) + " " + title + "\n\n" +
		"----------------------------------------------\n\n" +
		colon(l.T("Shared item")) + " " + v.TitleIn(l) + "\n" + colon(l.T("Owner")) + " " + v.From() + "\n" + colon(l.T("Grantee")) + " " + grantee +
		"\n" + colon(l.T("Role")) + " " + role + "\n" + colon(l.T("Allowed actions")) + " " + actions
	e := html.EscapeString
	nbsp := func(s string) string { return strings.ReplaceAll(e(s), "\u00a0", "&nbsp;") }
	row := func(label, value string) string {
		return `<tr><th align="right">` + nbsp(colon(label)) + `</th><td>` + e(value) + `</td></tr>` + "\n"
	}
	page := `<div style="font-family:sans-serif;">` + "\n" +
		`<h1 style="font-size:1.3em;">` + nbsp(colon(l.T("Declined"))) + ` ` + l.Tf("%s declined the share of \"%s\"", e(grantee), e(v.TitleIn(l))) + `</h1>` + "\n<hr>\n" +
		`<table border="0" cellpadding="3" cellspacing="0" style="color:#333;font-size:1em;">` + "\n" +
		row(l.T("Shared item"), v.TitleIn(l)) + row(l.T("Owner"), v.From()) + row(l.T("Grantee"), grantee) + row(l.T("Role"), role) +
		strings.TrimSuffix(row(l.T("Allowed actions"), actions), "\n") + "\n</tr>\n</table>\n</div>"
	if note != "" {
		text += "\n*~*~*~*~*~*~*~*~*~*\n" + note
		page += "<hr>\n" + `<table border="0" cellpadding="3" cellspacing="0" style="color:#333;font:1em sans-serif;">` + "\n" +
			`<tr valign="top"><th align="right">` + nbsp(colon(l.T("Notes"))) + `</th><td>` + strings.ReplaceAll(e(note), "\n", "<br>") + `</td></tr>` + "\n</table>"
	}
	return mail.ShareDecline{Share: v.ShareReceived, To: to, Subject: l.Tf("Share declined: %s shared by %s", v.TitleIn(l), v.From()),
		Text: text, HTML: page, Note: note}
}

// classicRole names the role a share gives, and what it allows, as Classic writes them
// (ZmShare.getRoleFromPerm, getRoleName, getRoleActions): administration first, then managing
// (x), then reading.
func classicRole(l *i18n.Lang, rights string) (role, actions string) {
	switch {
	case strings.Contains(rights, "a"):
		return l.T("Admin"), l.T("View, Edit, Add, Delete, Administer")
	case strings.Contains(rights, "x"):
		return l.T("Manager"), l.T("View, Edit, Add, Delete")
	case strings.Contains(rights, "r"):
		return l.T("Viewer"), l.T("View")
	}
	return l.T("None"), l.T("None")
}
