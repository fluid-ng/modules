package web

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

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
	Editing  bool   // the server announces document editing
	Done     string // confirmation shown after a full page change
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

// CanEdit says if the open file can go to the document editor.
func (v FilesView) CanEdit() bool {
	return v.Editing && v.Card != nil && v.Card.Editable() && !v.InTrash()
}

// LockThirdParty tells whether someone else has the file open.
func (v FilesView) LockThirdParty() bool {
	return v.Card != nil && v.Card.Lock != "" && !strings.EqualFold(v.Card.Lock, v.Account)
}

func (s *Server) loadFiles(w http.ResponseWriter, r *http.Request, folder string) (*FilesView, bool) {
	ctx := r.Context()
	v := &FilesView{View: s.view(w, r), Sort: mail.ReadSortFiles(r.URL.Query().Get("tri")), Prefix: s.prefix}
	v.Module, v.Folder = "fichiers", mail.Folder{ID: "fichiers", Name: "Fichiers"}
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
		v.Done = "Fichier supprimé."
	}
	if info, err := s.store.Info(ctx); err == nil {
		v.Info, v.Editing = info, info.EditingDocuments
	}
	v.Editing = v.Editing || s.office != nil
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
			s.render(w, "fichier-zone", v)
			return
		case "lignes":
			s.render(w, "lignes-fichiers", v)
			return
		}
	}
	s.render(w, "fichiers", v)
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
	if v.Versions, err = s.store.VersionsFile(ctx, id); err != nil {
		s.log.Info("versions illisibles", "err", err)
		v.Versions = nil // the file page remains useful without them
	}
	return true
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
	s.render(w, "fichiers-etat", v)
}

// filesContinued appends the rest of a folder when the bottom of the column is reached.
func (s *Server) filesContinued(w http.ResponseWriter, r *http.Request) {
	if v, ok := s.loadFiles(w, r, r.PathValue("dossier")); ok {
		s.render(w, "lignes-fichiers", v)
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
	Title  string
	Prefix string
}

// editFile opens a file in the document editor. The page lets only the document server's origin
// in, on top of the front's own: it runs the editor's script, and frames its screens.
func (s *Server) editFile(w http.ResponseWriter, r *http.Request) {
	ctx, id := r.Context(), r.PathValue("id")
	f, err := s.store.File(ctx, id)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if !f.Editable() {
		s.refuse(w, r, "Ce format de fichier ne s’ouvre pas dans l’éditeur.")
		return
	}
	var page *mail.EditorPage
	if s.office != nil {
		page, err = s.nativeEditorPage(r, f)
	} else {
		page, err = s.store.EditorPage(ctx, id)
	}
	switch {
	case errors.Is(err, mail.ErrNotFound):
		s.refuse(w, r, "L’édition de documents n’est pas disponible sur ce serveur.")
		return
	case errors.Is(err, mail.ErrRefused):
		s.refuse(w, r, "Vous n’avez pas le droit de modifier ce document.")
		return
	case err != nil:
		s.failure(w, r, err)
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
	s.render(w, "editor", EditorView{EditorPage: *page, Title: f.Name, Prefix: s.prefix})
}

// refuseFile explains a refusal from the server. False if the error is not one.
func (s *Server) refuseFile(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case errors.Is(err, mail.ErrExistsAlready):
		s.refuse(w, r, "Un fichier ou un dossier porte déjà ce nom ici.")
	case errors.Is(err, mail.ErrNameRefused):
		s.refuse(w, r, "Ce nom n’est pas accepté par le serveur.")
	case errors.Is(err, mail.ErrConflict):
		s.refuse(w, r, "Ce fichier vient de changer : rechargez la page, puis recommencez.")
	case errors.Is(err, mail.ErrRefused):
		s.refuse(w, r, "Vous n’avez pas le droit de modifier ce fichier, ou quelqu’un le tient réservé.")
	case errors.Is(err, mail.ErrTooLarge):
		s.refuse(w, r, "Ce fichier dépasse la taille acceptée par le serveur.")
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
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	folder, name := r.PathValue("dossier"), mail.NameFile(r.URL.Query().Get("nom"))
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
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	id := r.PathValue("id")
	f, err := s.store.File(ctx, id)
	if err != nil {
		s.failure(w, r, err)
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
	if err := s.store.NewVersion(ctx, id, version, upload, f.Name); err != nil {
		if !s.refuseFile(w, r, err) {
			s.failure(w, r, err)
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(uploadResponse{ID: id, Name: f.Name})
}

// nameOfFileInvalid checks a name before offering it to the server.
func nameOfFileInvalid(name string) string {
	return nameInvalid(name, "Donnez un nom.", "/:\"", "Un nom ne peut contenir ni /, ni :, ni guillemets.")
}

// renameFile changes a file's name, from the dialog.
func (s *Server) renameFile(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	name := strings.TrimSpace(r.PostFormValue("nom"))
	if pattern := nameOfFileInvalid(name); pattern != "" {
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

// newFolderFiles adds a folder in the open folder.
func (s *Server) newFolderFiles(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	name := strings.TrimSpace(r.PostFormValue("nom"))
	if pattern := nameOfFileInvalid(name); pattern != "" {
		s.refuse(w, r, pattern)
		return
	}
	folder := r.PathValue("dossier")
	if err := s.store.CreateFolder(r.Context(), name, folder, "document"); err != nil {
		s.errorName(w, r, err, "Un dossier porte déjà ce nom ici.")
		return
	}
	s.goTo(w, r, s.prefix+"/fichiers/d/"+url.PathEscape(folder))
}

// actFile applies a gesture to a file, and refreshes the column and the list.
func (s *Server) actFile(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	folder, id, op := r.PathValue("dossier"), r.PathValue("id"), r.PostFormValue("op")
	var err error
	announcement, rest := "", true
	switch op {
	case "trash":
		err, announcement, rest = s.store.TrashFile(ctx, id), "Fichier mis à la corbeille.", false
	case "restore":
		err, announcement, rest = s.store.MoveFile(ctx, id, mail.FolderFiles), "Fichier remis dans Fichiers.", false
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
		target := r.PostFormValue("cible")
		if target == "" {
			http.Error(w, "cible manquante", http.StatusBadRequest)
			return
		}
		err, announcement, rest = s.store.MoveFile(ctx, id, target), "Fichier déplacé.", false
	case "lock", "unlock":
		err = s.store.LockFile(ctx, id, op == "lock")
	case "version":
		f, e := s.store.File(ctx, id)
		if e != nil {
			s.failure(w, r, e)
			return
		}
		version, e := strconv.Atoi(r.PostFormValue("ver"))
		if e != nil || version < 1 {
			http.Error(w, "version manquante", http.StatusBadRequest)
			return
		}
		err, announcement = s.store.RestoreVersion(ctx, id, f.Version, version), "Version restaurée : elle devient la dernière."
	default:
		http.Error(w, "action inconnue", http.StatusBadRequest)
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
	case rest:
		if !s.openFile(w, r, v, id) {
			return
		}
	case open != "" && open != id:
		// Dragging another row must not close the file being read.
		if !s.openFile(w, r, v, open) {
			return
		}
	default:
		w.Header().Set("HX-Push-Url", v.Base()+v.Continued())
	}
	if announcement != "" {
		announce(w, announcement)
	}
	s.render(w, "fichiers-apres", v)
}

// openFileID reads which file a page address shows.
func openFileID(p string) string {
	if i := strings.LastIndex(p, "/f/"); i >= 0 {
		return path.Base(p[i:])
	}
	return ""
}

// saveAttachment stores an attachment in Files.
func (s *Server) saveAttachment(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	name := mail.NameFile(r.PostFormValue("nom"))
	_, err := s.store.SaveAttachment(r.Context(), mail.FolderFiles, r.PathValue("msg"), r.PathValue("part"), name)
	if errors.Is(err, mail.ErrExistsAlready) {
		s.refuse(w, r, "Fichiers contient déjà un fichier nommé « "+name+" ».")
		return
	}
	if err != nil {
		if !s.refuseFile(w, r, err) {
			s.failure(w, r, err)
		}
		return
	}
	announce(w, "« "+name+" » est enregistré dans Fichiers.")
	w.WriteHeader(http.StatusNoContent)
}

// kindExtensions are the extensions the server gives to new documents.
var kindExtensions = map[string]string{mail.KindText: ".docx", mail.KindSpreadsheet: ".xlsx", mail.KindPresentation: ".pptx"}

// createDocument creates an empty document and opens its page.
func (s *Server) createDocument(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, "jeton CSRF absent ou invalide", http.StatusForbidden)
		return
	}
	kind := r.URL.Query().Get("genre")
	if kind != mail.KindText && kind != mail.KindSpreadsheet && kind != mail.KindPresentation {
		http.Error(w, "genre inconnu", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(r.PostFormValue("nom"))
	// The server appends the extension itself: « Note.docx » would become « Note.docx.docx ».
	if ext := kindExtensions[kind]; strings.EqualFold(path.Ext(name), ext) {
		name = strings.TrimSpace(name[:len(name)-len(ext)])
	}
	if pattern := nameOfFileInvalid(name); pattern != "" {
		s.refuse(w, r, pattern)
		return
	}
	folder := r.PathValue("dossier")
	id, err := s.store.CreateDocument(r.Context(), folder, name, kind)
	if err != nil {
		if !s.refuseFile(w, r, err) {
			s.failure(w, r, err)
		}
		return
	}
	s.goTo(w, r, s.prefix+"/fichiers/d/"+url.PathEscape(folder)+"/f/"+url.PathEscape(id))
}

// serveAttachment serves content that came from the server. It is served from the interface's
// origin: what is not safe to display goes out as a download, under a type that does not execute.
func (s *Server) serveAttachment(w http.ResponseWriter, r *http.Request, p *mail.AttachmentBlob) {
	defer p.Body.Close()
	ct, _, _ := mime.ParseMediaType(p.Type)
	ct = strings.ToLower(ct)
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, no-store")
	if typesDisplayable[ct] && r.URL.Query().Get("telecharger") == "" {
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
	if _, err := io.Copy(w, p.Body); err != nil {
		s.log.Info("contenu interrompu", "err", err)
	}
}
