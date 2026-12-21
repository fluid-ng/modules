// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// stepFiles is the number of files loaded at once.
const stepFiles = 200

// FilesView is the Files module.
type FilesView struct {
	View
	Tree     []mail.Folder
	Opened   mail.Folder
	Files    []mail.File
	Sort     mail.SortFiles
	Plus     int
	Card     *mail.File
	Versions []mail.VersionFile
	Prefix   string
	Editing  bool        // an office document opens in an editor: Document Server, or the server's own
	Creating bool        // the « Nouveau » menu offers office documents (officeOffered)
	Done     string      // confirmation shown after a full page change
	Editor   *TextEditor // the open file, in the front's text editor
	CanCopy  bool        // a copy of the open file can be filed: its folder is writable, and, for a share, mounted here (filingFolder)
	Preview  *FilePreview
}

// FilePreview is what the file page shows of a plain-text file.
type FilePreview struct {
	Markdown bool
	HTML     template.HTML // the Markdown, rendered
	Text     string        // plain text, as it is
	Cut      bool          // only the beginning is shown
	Empty    bool
}

// TextEditor is the front's plain-text editor, in the reading pane.
type TextEditor struct {
	Text    string
	Version int          // the version the text is built upon
	CRLF    bool         // the file ends its lines Windows-style, and keeps doing so
	Problem string       // why the last save did not go through; the typed text stays
	Preview *FilePreview // a Markdown file: the text rendered, shown beside it and kept up to date while typing
}

// newTextEditor holds a text in the editor. A Markdown file comes with its preview already rendered:
// the page needs no request to show it.
func newTextEditor(l *i18n.Lang, f *mail.File, text string, version int, crlf bool) *TextEditor {
	e := &TextEditor{Text: text, Version: version, CRLF: crlf}
	if f.Markdown() {
		e.Preview = previewMarkdown(l, text)
	}
	return e
}

// FilesNavView is a folder of the column.
type FilesNavView struct {
	mail.Folder
	Current  bool
	AActions bool
}

func viewNavFiles(f mail.Folder, current string) FilesNavView {
	return FilesNavView{Folder: f, Current: f.ID == current, AActions: f.ID != mail.FolderTrashFiles && len(actionsFolder(f)) > 0}
}

// InTrash tells whether the open folder is the trash.
func (v FilesView) InTrash() bool {
	return v.Opened.ID == mail.FolderTrashFiles || v.Opened.Trash
}

// Editable tells whether the open folder accepts changes.
func (v FilesView) Editable() bool { return !v.InTrash() && v.Opened.Writable() }

// CanRemove tells whether a file can leave the folder: for the owner of a share, deleting or moving
// takes the right to delete, not only the right to add.
func (v FilesView) CanRemove() bool {
	return v.Editable() && (!v.Opened.Share || strings.Contains(v.Opened.Rights, "d"))
}

// Base is the address of the open folder.
func (v FilesView) Base() string { return v.Prefix + "/fichiers/d/" + url.PathEscape(v.Opened.ID) }

// Continued keeps the chosen order in an address.
func (v FilesView) Continued() string {
	if v.Sort == mail.SortName {
		return ""
	}
	return "?tri=" + string(v.Sort)
}

// Link is the address of a file's page.
func (v FilesView) Link(id string) string {
	return v.Base() + "/f/" + url.PathEscape(id)
}

// SortLink changes the order without closing the open file.
func (v FilesView) SortLink(order string) string {
	link := v.Base()
	if v.Card != nil {
		link = v.Link(v.Card.ID)
	}
	if order != "" {
		link += "?tri=" + order
	}
	return link
}

// UploadTarget is the folder a new file or folder goes to. Where nothing can be added, the
// sidebar stays the same and its actions fall back to the Files root.
func (v FilesView) UploadTarget() string {
	if v.Editable() {
		return v.Opened.ID
	}
	return mail.FolderFiles
}

// NameSort tells the chosen order, for the tabs.
func (v FilesView) NameSort() string { return string(v.Sort) }

// CanEdit says if the open file can go to the document editor. Plain text goes to the front's
// own editor instead.
func (v FilesView) CanEdit() bool {
	return v.Editing && v.Card != nil && v.Card.Editable() && !v.Card.PlainText() && !v.InTrash()
}

// CanEditText says if the open file can go to the front's text editor.
func (v FilesView) CanEditText() bool {
	return v.Card != nil && v.Card.PlainText() && v.Editable() && !v.LockThirdParty()
}

// LockThirdParty tells whether someone else has the file open.
func (v FilesView) LockThirdParty() bool {
	return v.Card != nil && v.Card.Lock != "" && !strings.EqualFold(v.Card.Lock, v.Account)
}

func (s *Server) loadFiles(w http.ResponseWriter, r *http.Request, folder string) (*FilesView, bool) {
	ctx := r.Context()
	v := &FilesView{View: s.view(w, r), Sort: mail.ReadSortFiles(r.URL.Query().Get("tri")), Prefix: s.prefix}
	v.Module, v.Folder = "fichiers", mail.Folder{ID: "fichiers", Name: lang(r).T("Files")}
	var err error
	if v.Tree, err = s.store.FoldersFiles(ctx); err != nil {
		s.failure(w, r, err)
		return nil, false
	}
	i := slices.IndexFunc(v.Tree, func(f mail.Folder) bool { return f.ID == folder })
	if i < 0 {
		s.failure(w, r, mail.ErrNotFound)
		return nil, false
	}
	v.Opened = v.Tree[i]
	v.Folder.Name = v.Opened.Name
	if r.URL.Query().Get("supprime") != "" {
		v.Done = lang(r).T("File deleted.")
	}
	if info, err := s.store.Info(ctx); err == nil {
		v.Info, v.Editing = info, info.EditingDocuments
	}
	v.Editing = v.Editing || s.office != nil
	v.Creating = s.officeOffered()
	start, _ := strconv.Atoi(r.URL.Query().Get("debut"))
	start = max(start, 0)
	l, rest, err := s.store.ListFiles(ctx, folder, v.Sort, start, stepFiles)
	if err != nil {
		s.failure(w, r, err)
		return nil, false
	}
	v.Files = l
	if rest {
		v.Plus = start + stepFiles
	}
	return v, true
}

func (s *Server) renderFiles(w http.ResponseWriter, r *http.Request, v *FilesView) {
	if r.Header.Get("HX-Request") == "true" {
		switch r.Header.Get("HX-Target") {
		case "lecture":
			s.render(w, r, "fichier-zone", v)
			return
		case "lignes":
			s.render(w, r, "lignes-fichiers", v)
			return
		}
	}
	s.render(w, r, "fichiers", v)
}

// openFile fills in the file page and its versions.
func (s *Server) openFile(w http.ResponseWriter, r *http.Request, v *FilesView, id string) bool {
	ctx := r.Context()
	f, err := s.store.File(ctx, id)
	if err != nil {
		s.failure(w, r, err)
		return false
	}
	v.Card = f
	_, mount := s.filingFolder(ctx, f)
	v.CanCopy = v.Editable() && mount == nil
	if v.Versions, err = s.store.VersionsFile(ctx, id); err != nil {
		s.log.Info("unreadable versions", "err", err)
		v.Versions = nil // the file page remains useful without them
	}
	if f.PlainText() && v.Editor == nil {
		v.Preview = s.previewText(ctx, f)
	}
	return true
}

// maxTextPreview bounds what the file page shows of a text file.
const maxTextPreview = 256 << 10

// previewText reads the beginning of a plain-text file for its page. Nothing is shown of a file that
// is not UTF-8, nor when it cannot be read: the page remains useful without it.
func (s *Server) previewText(ctx context.Context, f *mail.File) *FilePreview {
	p, err := s.store.ReadFile(ctx, f.ID, 0)
	if err != nil {
		s.log.Info("preview unreadable", "file", f.ID, "err", err)
		return nil
	}
	defer p.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(p.Body, maxTextPreview+1))
	if err != nil {
		return nil
	}
	raw, cut := beginningText(raw)
	if !utf8.Valid(raw) {
		return nil
	}
	v := &FilePreview{Markdown: f.Markdown(), Cut: cut, Empty: len(bytes.TrimSpace(raw)) == 0}
	if v.Markdown {
		v.HTML = renderMarkdown(i18n.From(ctx), raw)
	} else {
		v.Text = string(raw)
	}
	return v
}

// beginningText keeps the first maxTextPreview bytes of a text, and says whether it cut.
func beginningText(raw []byte) ([]byte, bool) {
	if len(raw) <= maxTextPreview {
		return raw, false
	}
	raw = raw[:maxTextPreview]
	// The cut may fall inside a character.
	for i := 0; i < utf8.UTFMax && len(raw) > 0 && !utf8.Valid(raw); i++ {
		raw = raw[:len(raw)-1]
	}
	return raw, true
}

// previewMarkdown renders a text being written as the file page renders a file: the same Markdown,
// the same policy, the same bound.
func previewMarkdown(l *i18n.Lang, text string) *FilePreview {
	raw, cut := beginningText([]byte(strings.ToValidUTF8(text, "\uFFFD")))
	return &FilePreview{Markdown: true, HTML: renderMarkdown(l, raw), Cut: cut, Empty: len(bytes.TrimSpace(raw)) == 0}
}

// previewTyped renders the text editor's Markdown for the preview beside it, while it is typed. Only
// the posted text is read: no file, nothing asked of the server.
func (s *Server) previewTyped(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	s.render(w, r, "apercu-md", previewMarkdown(lang(r), strings.ReplaceAll(r.PostFormValue("texte"), "\r\n", "\n")))
}

func (s *Server) filesHome(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, s.prefix+"/fichiers/d/"+mail.FolderFiles, http.StatusSeeOther)
}

func (s *Server) folderFiles(w http.ResponseWriter, r *http.Request) {
	if v, ok := s.loadFiles(w, r, r.PathValue("dossier")); ok {
		s.renderFiles(w, r, v)
	}
}

// filesState refreshes the list out of band. The open file is reloaded only if a new version came
// in: the browser passes the one it shows.
func (s *Server) filesState(w http.ResponseWriter, r *http.Request) {
	v, ok := s.loadFiles(w, r, r.PathValue("dossier"))
	if !ok {
		return
	}
	if id := r.URL.Query().Get("ouvert"); id != "" {
		f, err := s.store.File(r.Context(), id)
		if err == nil {
			v.Card = f // keeps its row highlighted
			if strconv.Itoa(f.Version) != r.URL.Query().Get("ver") {
				w.Header().Set("HX-Trigger", "fiche-changee")
			}
		}
	}
	s.render(w, r, "fichiers-etat", v)
}

// filesContinued appends the rest of a folder when the bottom of the column is reached.
func (s *Server) filesContinued(w http.ResponseWriter, r *http.Request) {
	if v, ok := s.loadFiles(w, r, r.PathValue("dossier")); ok {
		s.render(w, r, "lignes-fichiers", v)
	}
}

func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	v, ok := s.loadFiles(w, r, r.PathValue("dossier"))
	if !ok || !s.openFile(w, r, v, r.PathValue("id")) {
		return
	}
	// A file that left this folder must not show the actions of this folder. In a share, the
	// file reports the owner's folder id, so the comparison would mean nothing.
	if !v.Opened.Share && v.Card.FolderID != v.Opened.ID {
		s.goTo(w, r, s.prefix+"/fichiers/d/"+url.PathEscape(v.Card.FolderID)+"/f/"+url.PathEscape(v.Card.ID))
		return
	}
	s.renderFiles(w, r, v)
}

// contentFile serves a file's content, with the same protections as an attachment.
func (s *Server) contentFile(w http.ResponseWriter, r *http.Request) {
	version, _ := strconv.Atoi(r.URL.Query().Get("ver"))
	p, err := s.store.ReadFile(r.Context(), r.PathValue("id"), version)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.serveAttachment(w, r, p)
}

// EditorView is the editor's own page.
type EditorView struct {
	mail.EditorPage
	Title   string
	Prefix  string
	Refresh string // where the page asks for a new configuration (onRequestRefreshFile)
	Copy    string // where « Save Copy as… » (onRequestSaveAs) goes; empty: the front is not the one to talk to Document Server
	Rename  string // where « Rename… » (onRequestRename) goes
	CSRF    string // the token the page's script sends back
	Color   string // the account's accent color (mail.FrontPrefs.Color); empty, blue
}

// editFile opens a file in the document editor. The page lets only the document server's origin
// in, on top of the front's own: it runs the editor's script, and frames its screens.
func (s *Server) editFile(w http.ResponseWriter, r *http.Request) {
	f, page, ok := s.editorPage(w, r)
	if !ok {
		return
	}
	script, err := url.Parse(page.ScriptURL)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	origin := script.Scheme + "://" + script.Host
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' "+origin+"; style-src 'self' 'unsafe-inline' "+origin+
		"; img-src 'self' data: "+origin+"; font-src 'self' "+origin+"; connect-src 'self' "+origin+"; frame-src "+origin+
		"; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	v := EditorView{EditorPage: *page, Title: f.Name, Prefix: s.prefix, Refresh: r.URL.Path + "/config", Rename: r.URL.Path + "/renommer",
		CSRF: tokenCSRF(w, r), Color: frontOf(r.Context()).Color}
	if _, mount := s.filingFolder(r.Context(), f); s.office != nil && mount == nil {
		// Not offered where the copy could not be filed, nor where the account may not write: the copy would be refused.
		if ok, err := s.canWriteIn(r.Context(), f); err == nil && ok {
			v.Copy = r.URL.Path + "/copie"
		}
	}
	s.render(w, r, "editor", v)
}

// editorPage prepares a file for the editor, or says why it cannot.
func (s *Server) editorPage(w http.ResponseWriter, r *http.Request) (*mail.File, *mail.EditorPage, bool) {
	ctx, id := r.Context(), r.PathValue("id")
	f, err := s.store.File(ctx, id)
	if err != nil {
		s.failure(w, r, err)
		return nil, nil, false
	}
	if !f.Editable() {
		s.refuse(w, r, lang(r).T("This file format does not open in the editor."))
		return nil, nil, false
	}
	var page *mail.EditorPage
	if s.office != nil {
		page, err = s.nativeEditorPage(r, f)
	} else {
		page, err = s.store.EditorPage(ctx, id)
	}
	switch {
	case errors.Is(err, mail.ErrNotFound):
		s.refuse(w, r, lang(r).T(noEditing)+".")
		return nil, nil, false
	case errors.Is(err, mail.ErrRefused):
		s.refuse(w, r, lang(r).T("You do not have the right to edit this document."))
		return nil, nil, false
	case err != nil:
		s.failure(w, r, err)
		return nil, nil, false
	}
	return f, page, true
}

// editorConfig gives the editor's page a new configuration, signed as the page's, when Document
// Server asks for it (onRequestRefreshFile): its session closed while the page slept, a hidden
// tab for instance, and the editor stays read-only until it gets one. The configuration names the
// latest version, and the key of the session open on it, or a new one. Only the page's own script
// asks for it.
func (s *Server) editorConfig(w http.ResponseWriter, r *http.Request) {
	if !fromThisSite(r) || !askedAs(r, "empty") {
		http.Error(w, lang(r).T("reserved to the editor page"), http.StatusForbidden)
		return
	}
	_, page, ok := s.editorPage(w, r)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(page.Config)
}

// refuseFile explains a refusal from the server. False if the error is not one.
func (s *Server) refuseFile(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case errors.Is(err, mail.ErrExistsAlready):
		s.refuse(w, r, lang(r).T("A file or a folder already has this name here."))
	case errors.Is(err, mail.ErrNameRefused):
		s.refuse(w, r, lang(r).T("The server does not accept this name."))
	case errors.Is(err, mail.ErrConflict):
		s.refuse(w, r, lang(r).T("This file has just changed: reload the page, then try again."))
	case errors.Is(err, mail.ErrRefused):
		s.refuse(w, r, lang(r).T("You do not have the right to edit this file, or someone has it checked out."))
	case errors.Is(err, mail.ErrTooLarge):
		s.refuse(w, r, lang(r).T("This file is over the size the server accepts."))
	default:
		return false
	}
	return true
}

// uploadResponse is the response to an upload. On a name already taken, the upload remains valid on
// the server side: it can become a new version without sending the file again.
type uploadResponse struct {
	ID      string `json:"id,omitempty"`
	Upload  string `json:"depot,omitempty"`
	Version int    `json:"version,omitempty"`
	Name    string `json:"nom,omitempty"`
	Address string `json:"adresse,omitempty"`
}

// uploadFile passes a file on to Zimbra as it is received: the front keeps nothing of it.
func (s *Server) uploadFile(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	raw, err := uploadName(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	folder, name := r.PathValue("dossier"), mail.NameItem(raw)
	upload, err := s.store.Upload(ctx, name, r.Header.Get("Content-Type"), r.Body)
	if err != nil {
		if !s.refuseFile(w, r, err) {
			s.failure(w, r, err)
		}
		return
	}
	id, err := s.store.SaveFile(ctx, folder, upload, name)
	if errors.Is(err, mail.ErrExistsAlready) {
		f, errName := s.store.FileNamed(ctx, folder, name)
		if errName != nil {
			s.refuseFile(w, r, err) // a folder has this name: no version possible
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(uploadResponse{ID: f.ID, Upload: upload, Version: f.Version, Name: f.Name,
			Address: s.prefix + "/fichiers/d/" + url.PathEscape(folder) + "/f/" + url.PathEscape(f.ID)})
		return
	}
	if err != nil {
		if !s.refuseFile(w, r, err) {
			s.failure(w, r, err)
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(uploadResponse{ID: id, Name: name})
}

// versionFile adds a version: an upload already done, otherwise the request body.
func (s *Server) versionFile(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	id := r.PathValue("id")
	// The note comes in a header, percent-encoded: in the address, a proxy's access log would keep
	// it. It is checked before the file is read: refused, nothing was sent to the server.
	// Past what maxVersionNote characters can weigh encoded, the request is malformed: refused
	// before decoding.
	encoded := r.Header.Get(headerVersionNote)
	if len(encoded) > maxVersionNote*encodedPerChar {
		http.Error(w, lang(r).T("version note far too long"), http.StatusBadRequest)
		return
	}
	raw, err := url.PathUnescape(encoded)
	if err != nil {
		http.Error(w, lang(r).T("Unreadable version note."), http.StatusBadRequest)
		return
	}
	note, ok := versionNote(raw)
	if !ok {
		s.refuse(w, r, lang(r).Tf("The version note is over %d characters.", maxVersionNote))
		return
	}
	f, err := s.store.File(ctx, id)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	// A file another account holds takes no version here, and is not released: refused by its name
	// before anything is sent, as the selection's gestures do. Its button was already disabled.
	if f.Lock != "" && !strings.EqualFold(f.Lock, s.account(r)) {
		s.refuse(w, r, lang(r).Tf("\"%s\" is checked out by %s: nothing has changed.", f.Name, f.Lock))
		return
	}
	upload := r.URL.Query().Get("depot")
	if upload == "" {
		if upload, err = s.store.Upload(ctx, f.Name, r.Header.Get("Content-Type"), r.Body); err != nil {
			if !s.refuseFile(w, r, err) {
				s.failure(w, r, err)
			}
			return
		}
	}
	// Without an expected version, the latest one is used: this is the « remplacer » gesture.
	version, errVer := strconv.Atoi(r.URL.Query().Get("ver"))
	if errVer != nil {
		version = f.Version
	}
	if _, err := s.store.NewVersion(ctx, id, version, upload, f.Name, note); err != nil {
		if !s.refuseFile(w, r, err) {
			s.failure(w, r, err)
		}
		return
	}
	// Classic's « Enregistrer le fichier » of an extracted file: its new version, then the file is
	// released (ZmBriefcaseController._doneCheckin). Not extracted, there is nothing to release.
	if r.URL.Query().Get("liberer") == "1" && f.Lock != "" {
		if err := s.store.LockFile(ctx, id, false); err != nil {
			s.log.Warn("files: release after the new version", "err", err)
			s.refuse(w, r, lang(r).T("The new version is saved, but the file could not be released."))
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(uploadResponse{ID: id, Name: f.Name})
}

// maxVersionNote bounds a version's note, in characters.
const maxVersionNote = 500

// headerVersionNote carries a new version's note, percent-encoded (encodeURIComponent).
const headerVersionNote = "X-Version-Note"

// headerFileName carries an uploaded file's name, percent-encoded (encodeURIComponent). In the
// address, a proxy's access log would keep it, and a name may say much (« licenciement-dupont.pdf »):
// nothing the user writes goes in an address.
const headerFileName = "X-File-Name"

// maxFileName bounds an uploaded file's name, in characters: the server's limit for an item's name.
const maxFileName = 255

// encodedPerChar is the most a character weighs percent-encoded: four bytes, three characters each.
const encodedPerChar = 12

// uploadName reads it: an encoding that does not read, or a name past maxFileName characters, is
// refused, in words.
func uploadName(r *http.Request) (string, error) {
	name, err := url.PathUnescape(r.Header.Get(headerFileName))
	if err != nil {
		return "", errors.New(lang(r).T("unreadable file name"))
	}
	if utf8.RuneCountInString(name) > maxFileName {
		return "", errors.New(lang(r).Tf("The file name is over %d characters.", maxFileName))
	}
	return name, nil
}

// versionNote cleans a version's note: lines kept, other control characters out (a carriage return
// among them), blanks around trimmed. Too long, it is refused.
func versionNote(raw string) (string, bool) {
	note := strings.TrimSpace(strings.Map(func(r rune) rune {
		if r != '\n' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, raw))
	return note, utf8.RuneCountInString(note) <= maxVersionNote
}

// nameOfFileInvalid checks a name before offering it to the server.
func nameOfFileInvalid(l *i18n.Lang, name string) string {
	return nameInvalid(l, name, l.T("Give a name."), "/:\"", l.T("A name cannot contain slashes, colons or quotation marks."))
}

// renameFile changes a file's name, from the dialog.
func (s *Server) renameFile(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	name := strings.TrimSpace(r.PostFormValue("nom"))
	if pattern := nameOfFileInvalid(lang(r), name); pattern != "" {
		s.refuse(w, r, pattern)
		return
	}
	folder, id := r.PathValue("dossier"), r.PathValue("id")
	if err := s.store.RenameFile(r.Context(), id, name); err != nil {
		if !s.refuseFile(w, r, err) {
			s.failure(w, r, err)
		}
		return
	}
	s.goTo(w, r, s.prefix+"/fichiers/d/"+url.PathEscape(folder)+"/f/"+url.PathEscape(id))
}

// maxCopies is how many numbered names a copy tries before it gives up: « x (copy) », « x (copy 2) »…
const maxCopies = 99

// copyName is the name of a copy: « x (copy).docx », then « x (copy 2).docx » when that one is taken. The name is cut in its
// stem, never in its extension, to stay within maxFileName characters.
func copyName(l *i18n.Lang, name string, n int) string {
	ext := path.Ext(name)
	if ext == name { // a name that is only an extension (« .profile ») has a stem of its own
		ext = ""
	}
	stem := strings.TrimSuffix(name, ext)
	suffix := l.T("(copy)")
	if n > 1 {
		suffix = l.Tf("(copy %d)", n)
	}
	for utf8.RuneCountInString(stem)+1+utf8.RuneCountInString(suffix)+utf8.RuneCountInString(ext) > maxFileName && stem != "" {
		_, size := utf8.DecodeLastRuneInString(stem)
		stem = stem[:len(stem)-size]
	}
	return stem + " " + suffix + ext
}

// saveCopy files an upload in a folder under the first name that is free: name itself when asIs, then its copy names. The upload is
// kept from one try to the next: a name taken refuses it without using it up.
func (s *Server) saveCopy(ctx context.Context, folder, upload, name string, asIs bool) (id, saved string, err error) {
	l := i18n.From(ctx)
	for n := 0; n <= maxCopies; n++ {
		switch {
		case n == 0 && asIs:
			saved = name
		case n == 0:
			continue
		default:
			saved = copyName(l, name, n)
		}
		if id, err = s.store.SaveFile(ctx, folder, upload, saved); !errors.Is(err, mail.ErrExistsAlready) {
			return id, saved, err
		}
	}
	return "", "", mail.ErrExistsAlready
}

// filingFolder is the folder a copy of f is filed in, as this account reaches it. A file of a share mounted here reports the number
// of its folder at the owner, bare: the same number may be a folder of this account, which a copy filed under it would reach. The
// mount is the folder of the list whose Remote is the file's (as the link of a file finds it): that is where an upload goes too.
// With none, the share is not one this account lists (a folder under it, which the column does not show): the copy is refused.
func (s *Server) filingFolder(ctx context.Context, f *mail.File) (string, error) {
	if f.Remote == "" {
		return f.FolderID, nil
	}
	folders, err := s.store.FoldersFiles(ctx)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(folders, func(d mail.Folder) bool { return d.Remote == f.Remote })
	if i < 0 {
		return "", mail.ErrNotFound
	}
	return folders[i].ID, nil
}

// duplicateFile makes a copy of a file in its folder: its latest content, byte for byte, under a copy name, with neither the
// lock nor the labels of the original. It reads the content and files it again, as an upload does, which every store offers, rather
// than ask the server to copy an item: the copy then has the same rules of name and of right as any file put in the folder.
func (s *Server) duplicateFile(ctx context.Context, f *mail.File) (string, error) {
	folder, err := s.filingFolder(ctx, f)
	if err != nil {
		return "", err
	}
	blob, err := s.store.ReadFile(ctx, f.ID, 0)
	if err != nil {
		return "", err
	}
	defer blob.Body.Close()
	upload, err := s.store.Upload(ctx, f.Name, cmp.Or(blob.Type, "application/octet-stream"), blob.Body)
	if err != nil {
		return "", err
	}
	id, _, err := s.saveCopy(ctx, folder, upload, f.Name, false)
	return id, err
}

// newFolderFiles adds a folder in the open folder.
func (s *Server) newFolderFiles(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	name := strings.TrimSpace(r.PostFormValue("nom"))
	if pattern := nameOfFileInvalid(lang(r), name); pattern != "" {
		s.refuse(w, r, pattern)
		return
	}
	folder := r.PathValue("dossier")
	if err := s.store.CreateFolder(r.Context(), name, folder, "document"); err != nil {
		s.errorName(w, r, err, lang(r).T("A folder already has this name here."))
		return
	}
	s.goTo(w, r, s.prefix+"/fichiers/d/"+url.PathEscape(folder))
}

// actFile applies a gesture to a file, and refreshes the column and the list.
func (s *Server) actFile(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx := r.Context()
	folder, id, op := r.PathValue("dossier"), r.PathValue("id"), r.PostFormValue("op")
	// Several files, from the list's selection: separated by commas, as many as a zip takes; only
	// what Classic's selection does in the briefcase.
	ids := strings.Split(id, ",")
	several := len(ids) > 1
	if len(ids) > maxArchiveFiles || slices.Contains(ids, "") || several && !slices.Contains([]string{"trash", "move", "tag", "!tag", "lock", "unlock"}, op) {
		http.Error(w, lang(r).T("unreadable selection"), http.StatusBadRequest)
		return
	}
	// each acts on the files one after the other, as far as the first refusal.
	each := func(do func(id string) error) error {
		for _, id := range ids {
			if err := do(id); err != nil {
				return err
			}
		}
		return nil
	}
	var err error
	announcement, rest := "", true
	switch op {
	case "trash":
		err, announcement, rest = each(func(id string) error { return s.store.TrashFile(ctx, id) }), lang(r).T("File moved to the trash."), false
	case "restore":
		err, announcement, rest = s.store.MoveFile(ctx, id, mail.FolderFiles), lang(r).T("File put back in Files."), false
	case "delete":
		// Sent by the confirmation dialog, which only follows a redirect.
		if err := s.store.DestroyFile(ctx, id); err != nil {
			if !s.refuseFile(w, r, err) {
				s.failure(w, r, err)
			}
			return
		}
		s.goTo(w, r, s.prefix+"/fichiers/d/"+url.PathEscape(folder)+"?supprime=1")
		return
	case "move":
		// What the palette offers, the handler accepts: a folder of the tree, writable, out of the
		// trash. The server still has the last word.
		target := r.PostFormValue("cible")
		tree, e := s.store.FoldersFiles(ctx)
		if e != nil {
			s.failure(w, r, e)
			return
		}
		if !slices.ContainsFunc(tree, func(f mail.Folder) bool {
			return f.ID == target && f.ID != mail.FolderTrashFiles && !f.Trash && f.Writable()
		}) {
			s.refuse(w, r, lang(r).T("You cannot move a file into this folder."))
			return
		}
		err, announcement, rest = each(func(id string) error { return s.store.MoveFile(ctx, id, target) }), lang(r).T("File moved."), false
	case "copy":
		f, e := s.store.File(ctx, id)
		if e != nil {
			s.failure(w, r, e)
			return
		}
		if ok, e := s.canWriteIn(ctx, f); e != nil {
			s.failure(w, r, e)
			return
		} else if !ok {
			s.refuse(w, r, lang(r).T("You cannot copy a file here."))
			return
		}
		var made string
		switch made, err = s.duplicateFile(ctx, f); {
		case errors.Is(err, mail.ErrNotFound):
			s.refuse(w, r, lang(r).T("You cannot copy a file here."))
			return
		case err == nil:
			id, announcement = made, lang(r).T("File copied.") // the copy opens, in the list
		}
	case "lock", "unlock":
		// One file or several, as Classic's selection: extracted, or released; the record's own
		// button then downloads it. A file another account holds refuses them all, by its name,
		// before anything changes; the others change only if they must.
		me := s.account(r)
		var change []string
		for _, x := range ids {
			f, e := s.store.File(ctx, x)
			if e != nil {
				s.failure(w, r, e)
				return
			}
			if f.Lock != "" && !strings.EqualFold(f.Lock, me) {
				s.refuse(w, r, lang(r).Tf("\"%s\" is checked out by %s: nothing has changed.", f.Name, f.Lock))
				return
			}
			if (f.Lock != "") != (op == "lock") {
				change = append(change, x)
			}
		}
		for _, x := range change {
			if err = s.store.LockFile(ctx, x, op == "lock"); err != nil {
				break
			}
		}
	case "tag", "!tag":
		target := r.PostFormValue("cible")
		if target == "" {
			http.Error(w, lang(r).T("Missing target."), http.StatusBadRequest)
			return
		}
		// What the record offers, the handler accepts: the server still has the last word.
		tree, e := s.store.FoldersFiles(ctx)
		if e != nil {
			s.failure(w, r, e)
			return
		}
		if i := slices.IndexFunc(tree, func(f mail.Folder) bool { return f.ID == folder }); i < 0 || !(FilesView{Opened: tree[i]}).Editable() {
			s.refuse(w, r, lang(r).T("You cannot label this file."))
			return
		}
		if op == "tag" {
			var ok bool
			if target, ok = s.tagTyped(w, r, target); !ok {
				return
			}
		}
		err, announcement = each(func(id string) error { return s.store.TagFile(ctx, id, target, op == "tag") }), map[bool]string{true: lang(r).T("Label applied."), false: lang(r).T("Label removed.")}[op == "tag"]
	case "version":
		f, e := s.store.File(ctx, id)
		if e != nil {
			s.failure(w, r, e)
			return
		}
		version, e := strconv.Atoi(r.PostFormValue("ver"))
		if e != nil || version < 1 {
			http.Error(w, lang(r).T("Missing version."), http.StatusBadRequest)
			return
		}
		err, announcement = s.store.RestoreVersion(ctx, id, f.Version, version), lang(r).T("Version restored: it becomes the latest.")
	case "supprimer-version":
		// As Classic's « Supprimer » in the versions (ZmBriefcaseItem.deleteVersion, PurgeRevision):
		// one version, never the older ones with it, and never the latest, which is the file.
		f, e := s.store.File(ctx, id)
		if e != nil {
			s.failure(w, r, e)
			return
		}
		version, e := strconv.Atoi(r.PostFormValue("ver"))
		if e != nil || version < 1 {
			http.Error(w, lang(r).T("Missing version."), http.StatusBadRequest)
			return
		}
		if version >= f.Version {
			s.refuse(w, r, lang(r).T("The latest version is the file itself: move it to the trash to remove it."))
			return
		}
		err, announcement = s.store.PurgeVersion(ctx, id, version), lang(r).Tf("Version %d deleted.", version)
	default:
		http.Error(w, lang(r).T("Unknown action."), http.StatusBadRequest)
		return
	}
	if err != nil {
		if !s.refuseFile(w, r, err) {
			s.failure(w, r, err)
		}
		return
	}
	// The request carries the page address: the list order lives there.
	open := ""
	if u, e := url.Parse(r.Header.Get("HX-Current-URL")); e == nil {
		r.URL.RawQuery = u.RawQuery
		open = openFileID(u.Path)
	}
	v, ok := s.loadFiles(w, r, folder)
	if !ok {
		return
	}
	switch {
	case rest && !several:
		if !s.openFile(w, r, v, id) {
			return
		}
	case open != "" && (rest || !slices.Contains(ids, open)):
		// Dragging or tagging other rows must not close the file being read.
		if !s.openFile(w, r, v, open) {
			return
		}
	default:
		w.Header().Set("HX-Push-Url", v.Base()+v.Continued())
	}
	if several {
		announcement = lang(r).Tf(map[string]string{"trash": i18n.Mark("%d files moved to the trash."), "move": i18n.Mark("%d files moved."),
			"tag": i18n.Mark("Label applied to %d files."), "!tag": i18n.Mark("Label removed from %d files."),
			"lock": i18n.Mark("%d files checked out."), "unlock": i18n.Mark("Check-out cancelled for %d files.")}[op], len(ids))
	}
	if announcement != "" {
		announce(w, announcement)
	}
	s.render(w, r, "fichiers-apres", v)
}

// openFileID reads which file a page address shows, in its page or in the text editor.
func openFileID(p string) string {
	if i := strings.LastIndex(p, "/f/"); i >= 0 {
		id, _, _ := strings.Cut(p[i+len("/f/"):], "/")
		return id
	}
	return ""
}

// saveAttachment stores an attachment in Files, under its name made one the server takes
// (mail.NameItem: « Rapport : final.eml » goes as « Rapport - final.eml »). A file there with the
// same name keeps it: this one takes « nom (2) », « nom (3) »… The announcement says the name kept.
func (s *Server) saveAttachment(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	ctx, msg, part := r.Context(), r.PathValue("msg"), r.PathValue("part")
	asked := strings.TrimSpace(r.PostFormValue("nom"))
	name := mail.NameItem(asked)
	_, err := s.store.SaveAttachment(ctx, mail.FolderFiles, msg, part, name)
	taken := false
	if errors.Is(err, mail.ErrExistsAlready) {
		// The name of a file there: the next free one. Of a folder, it stays refused.
		if free, errFree := s.freeFileName(ctx, mail.FolderFiles, name); errFree == nil && free != name {
			name, taken = free, true
			_, err = s.store.SaveAttachment(ctx, mail.FolderFiles, msg, part, name)
		}
	}
	if errors.Is(err, mail.ErrExistsAlready) {
		s.refuse(w, r, lang(r).Tf("Files already holds a file or a folder named \"%s\".", name))
		return
	}
	if err != nil {
		if !s.refuseFile(w, r, err) {
			s.failure(w, r, err)
		}
		return
	}
	l := lang(r)
	said := l.Tf("\"%s\" is saved in Files.", name)
	switch {
	case taken:
		said = l.Tf("\"%s\" is saved in Files: a file there already had this name.", name)
	case name != asked && asked != "":
		said = l.Tf("\"%s\" is saved in Files under this name: the server accepts no colons, slashes or quotation marks, and no more than 255 characters.", name)
	}
	announce(w, said)
	w.WriteHeader(http.StatusNoContent)
}

// kindExtensions are the extensions of new documents. The server gives the office ones; the front
// writes the plain-text ones itself.
var kindExtensions = map[string]string{mail.KindText: ".docx", mail.KindSpreadsheet: ".xlsx", mail.KindPresentation: ".pptx",
	mail.KindPlainText: ".txt", mail.KindMarkdown: ".md"}

// textType is the type a plain-text file is stored under.
func textType(f mail.File) string {
	if f.Markdown() {
		return "text/markdown; charset=utf-8"
	}
	return "text/plain; charset=utf-8"
}

// noEditing says why an office document is not offered.
var noEditing = i18n.Mark("Editing documents is not available on this server")

// officeOffered is the one rule for new office documents, in the « Nouveau » menu as on the route
// that creates them: an editor is really there, Document Server set up for the front. The front's
// configuration alone decides it. A document already there still opens without it, through the
// server's own editor where the server announces one (FilesView.Editing, editorPage).
func (s *Server) officeOffered() bool {
	return s.office != nil
}

// createDocument creates an empty document and opens its page.
func (s *Server) createDocument(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	kind := r.URL.Query().Get("genre")
	ext, known := kindExtensions[kind]
	if !known {
		http.Error(w, lang(r).T("Unknown kind."), http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(r.PostFormValue("nom"))
	// The extension is added below: « Note.docx » would become « Note.docx.docx ».
	if strings.EqualFold(path.Ext(name), ext) {
		name = strings.TrimSpace(name[:len(name)-len(ext)])
	}
	if pattern := nameOfFileInvalid(lang(r), name); pattern != "" {
		s.refuse(w, r, pattern)
		return
	}
	folder := r.PathValue("dossier")
	plain := kind == mail.KindPlainText || kind == mail.KindMarkdown
	if !plain && !s.officeOffered() {
		// An office document only where the menu offers one, by the same rule.
		s.refuse(w, r, lang(r).T(noEditing)+lang(r).T(": create a text or a Markdown."))
		return
	}
	var id string
	var err error
	if plain {
		id, err = s.createText(r, folder, name+ext)
	} else {
		id, err = s.store.CreateDocument(r.Context(), folder, name, kind)
	}
	if err != nil {
		if !s.refuseFile(w, r, err) {
			s.failure(w, r, err)
		}
		return
	}
	target := s.prefix + "/fichiers/d/" + url.PathEscape(folder) + "/f/" + url.PathEscape(id)
	if plain {
		target += "/texte" // straight to writing
	}
	s.goTo(w, r, target)
}

// createText stores a new plain-text file. A Markdown one starts with its title.
func (s *Server) createText(r *http.Request, folder, name string) (string, error) {
	f := mail.File{Name: name}
	content := ""
	if f.Markdown() {
		content = "# " + strings.TrimSpace(strings.TrimSuffix(name, path.Ext(name))) + "\n"
	}
	upload, err := s.store.Upload(r.Context(), name, textType(f), strings.NewReader(content))
	if err != nil {
		return "", err
	}
	return s.store.SaveFile(r.Context(), folder, upload, name)
}

// maxTextEdit bounds what the text editor opens: beyond that, a text area gets slow, and the file is
// better downloaded.
const maxTextEdit = 1 << 20

// openTextEditor loads the file page with the file in the text editor, or explains why it cannot be.
//
// Opened by a GET, a refusal has no request content to be about (RFC 9110, 15.5.21): the file is not text (409) or is
// not to be edited by this account (403); written by a POST, it stays the 422 of a form that cannot be processed.
func (s *Server) openTextEditor(w http.ResponseWriter, r *http.Request) (*FilesView, bool) {
	notText, readOnly := http.StatusUnprocessableEntity, http.StatusUnprocessableEntity
	if r.Method == http.MethodGet {
		notText, readOnly = http.StatusConflict, http.StatusForbidden
	}
	v, ok := s.loadFiles(w, r, r.PathValue("dossier"))
	if !ok {
		return nil, false
	}
	v.Editor = &TextEditor{} // filled in by the caller; the page shows no preview under it
	if !s.openFile(w, r, v, r.PathValue("id")) {
		return nil, false
	}
	// The rights shown are the folder's: the file must really be in it. A share names the owner's folder.
	if !v.Opened.Share && v.Card.FolderID != v.Opened.ID {
		s.failure(w, r, mail.ErrNotFound)
		return nil, false
	}
	switch {
	case !v.Card.PlainText():
		s.refuseWith(w, r, notText, lang(r).T("Only text files (.txt, .md) can be written here."))
		return nil, false
	case !v.CanEditText():
		s.refuseWith(w, r, readOnly, lang(r).T("This file cannot be edited: the folder is read-only, or someone has it checked out."))
		return nil, false
	}
	return v, true
}

// editText opens a plain-text file in the front's editor. Only UTF-8 is accepted: written back, any
// other encoding would be damaged.
func (s *Server) editText(w http.ResponseWriter, r *http.Request) {
	v, ok := s.openTextEditor(w, r)
	if !ok {
		return
	}
	p, err := s.store.ReadFile(r.Context(), v.Card.ID, 0)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	defer p.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(p.Body, maxTextEdit+1))
	switch {
	case err != nil:
		s.failure(w, r, err)
		return
	case len(raw) > maxTextEdit:
		s.refuseWith(w, r, http.StatusConflict, lang(r).T("This file is over 1 MB: download it to edit it."))
		return
	case !utf8.Valid(raw):
		s.refuseWith(w, r, http.StatusConflict, lang(r).T("This file is not encoded in UTF-8: the editor would damage it. Download it to edit it."))
		return
	}
	text := string(raw)
	v.Editor = newTextEditor(lang(r), v.Card, strings.ReplaceAll(text, "\r\n", "\n"), v.Card.Version, strings.Contains(text, "\r\n"))
	s.renderFiles(w, r, v)
}

// conflict keeps the typed text over a version saved by someone else in between.
func (e *TextEditor) conflict(l *i18n.Lang, latest int) {
	e.Problem = l.Tf("Someone saved version %d in the meantime. Your text is still there; saving it will replace theirs, which will stay in the versions.", latest)
	e.Version = latest
}

// saveText keeps the editor's text as a new version, and leaves the editor open. When someone saved
// in between, nothing is written: the text stays, and saving again replaces their version, which
// the history keeps.
func (s *Server) saveText(w http.ResponseWriter, r *http.Request) {
	// Once encoded, a byte of text takes up to six: a new line goes out as %0D%0A.
	r.Body = http.MaxBytesReader(w, r.Body, 6*maxTextEdit)
	if err := r.ParseForm(); err != nil {
		s.refuse(w, r, lang(r).T("This text is over 1 MB: it cannot be saved here."))
		return
	}
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	v, ok := s.openTextEditor(w, r)
	if !ok {
		return
	}
	ctx, f := r.Context(), v.Card
	version, err := strconv.Atoi(r.PostFormValue("ver"))
	if err != nil || version < 1 {
		http.Error(w, lang(r).T("Missing version."), http.StatusBadRequest)
		return
	}
	// Browsers send the lines of a text area ended by CRLF.
	text := strings.ReplaceAll(r.PostFormValue("texte"), "\r\n", "\n")
	if len(text) > maxTextEdit {
		s.refuse(w, r, lang(r).T("This text is over 1 MB: it cannot be saved here."))
		return
	}
	editor := newTextEditor(lang(r), f, text, version, r.PostFormValue("fins") == "crlf")
	v.Editor = editor
	if f.Version != version {
		editor.conflict(lang(r), f.Version)
		s.renderFiles(w, r, v)
		return
	}
	stored := text
	if editor.CRLF {
		stored = strings.ReplaceAll(text, "\n", "\r\n")
	}
	upload, err := s.store.Upload(ctx, f.Name, textType(*f), strings.NewReader(stored))
	if err == nil {
		_, err = s.store.NewVersion(ctx, f.ID, version, upload, f.Name, "")
	}
	if errors.Is(err, mail.ErrConflict) {
		if latest, e := s.store.File(ctx, f.ID); e == nil {
			editor.conflict(lang(r), latest.Version)
			s.renderFiles(w, r, v)
			return
		}
	}
	if err != nil {
		if !s.refuseFile(w, r, err) {
			s.failure(w, r, err)
		}
		return
	}
	if !s.openFile(w, r, v, f.ID) {
		return
	}
	editor.Version = v.Card.Version
	announce(w, lang(r).Tf("Saved: version %d.", v.Card.Version))
	s.renderFiles(w, r, v)
}

// serveAttachment serves content that came from the server. It is served from the interface's
// origin: what is not safe to display goes out as a download, under a type that does not execute.
// A PDF shows without a sandbox, which Chrome's viewer refuses: whatever type the sender wrote, only
// content that really begins with %PDF- shows as one.
func (s *Server) serveAttachment(w http.ResponseWriter, r *http.Request, p *mail.AttachmentBlob) {
	defer p.Body.Close()
	ct, _, _ := mime.ParseMediaType(p.Type)
	ct = strings.ToLower(ct)
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, no-store")
	body := bufio.NewReader(p.Body)
	inline := typesDisplayable[ct] && r.URL.Query().Get("telecharger") == ""
	if inline && ct == "application/pdf" {
		head, _ := body.Peek(len(pdfMagic))
		inline = string(head) == pdfMagic
	}
	if inline {
		h.Set("Content-Type", ct)
		h.Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": mail.NameFile(p.Name)}))
		csp := "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'self'"
		if ct != "application/pdf" {
			csp += "; sandbox" // Chrome's PDF viewer refuses to open in a sandboxed document
		}
		h.Set("Content-Security-Policy", csp)
	} else {
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": mail.NameFile(p.Name)}))
		h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	}
	if _, err := io.Copy(w, body); err != nil {
		s.log.Info("content interrupted", "err", err)
	}
}

// pdfMagic begins every PDF file.
const pdfMagic = "%PDF-"
