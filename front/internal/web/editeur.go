// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/httpsec"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/office"
)

// What the editor's own page asks of the front: « Save Copy as… » (onRequestSaveAs) and « Rename… » (onRequestRename), which
// Document Server shows only to a page that declares them. The two answer in JSON, to the page's script.

// maxEditorRequest bounds what the editor's script sends: a title, a type, an address.
const maxEditorRequest = 64 << 10

// maxSaveAs bounds the document that « Save Copy as… » has the front fetch: what Document Server itself converts (100 MB). A var for
// the tests, which lower it.
var maxSaveAs int64 = 100 << 20

// editorAnswer is what the editor's script reads back.
type editorAnswer struct {
	Name    string `json:"nom,omitempty"`
	Address string `json:"adresse,omitempty"`
	Error   string `json:"erreur,omitempty"`
}

func (s *Server) editorJSON(w http.ResponseWriter, status int, a editorAnswer) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(a)
}

// errTooLarge is a document over maxSaveAs.
var errTooLarge = errors.New("document too large")

// boundedBody stops with errTooLarge when more than left bytes come.
type boundedBody struct {
	r    io.Reader
	left int64
	over bool
}

func (b *boundedBody) Read(p []byte) (int, error) {
	if b.over {
		return 0, errTooLarge
	}
	if int64(len(p)) > b.left+1 {
		p = p[:b.left+1]
	}
	n, err := b.r.Read(p)
	b.left -= int64(n)
	if b.left < 0 {
		b.over = true
		return n - int(-b.left), errTooLarge
	}
	return n, err
}

var fileTypeName = regexp.MustCompile(`^[a-z0-9]{1,10}$`)

// editorRequest reads the script's request, from the editor page of this site, and the file it is about, writable by the account.
func (s *Server) editorRequest(w http.ResponseWriter, r *http.Request, in any) (*mail.File, bool) {
	l := lang(r)
	if !verifyCSRF(r) {
		s.editorJSON(w, http.StatusForbidden, editorAnswer{Error: l.T("CSRF token missing or invalid")})
		return nil, false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEditorRequest))
	dec.DisallowUnknownFields()
	if err := dec.Decode(in); err != nil {
		s.editorJSON(w, http.StatusBadRequest, editorAnswer{Error: l.T("The request was not understood.")})
		return nil, false
	}
	f, err := s.store.File(r.Context(), r.PathValue("id"))
	if err != nil {
		s.editorJSON(w, http.StatusNotFound, editorAnswer{Error: l.T("This file is not there any more.")})
		return nil, false
	}
	if ok, err := s.canWriteIn(r.Context(), f); err != nil || !ok {
		s.editorJSON(w, http.StatusForbidden, editorAnswer{Error: l.T("You do not have the right to do this here.")})
		return nil, false
	}
	return f, true
}

// editorName makes a name of what Document Server gives: the title, with the extension of its type unless it has it.
func editorName(l *i18n.Lang, title, ext string) (string, string) {
	if title = strings.TrimSpace(title); title == "" {
		return "", l.T("Give a name.")
	}
	if ext != "" && !strings.EqualFold(path.Ext(title), "."+ext) {
		title += "." + ext
	}
	if utf8.RuneCountInString(title) > maxFileName {
		return "", l.Tf("The file name is over %d characters.", maxFileName)
	}
	return title, nameOfFileInvalid(l, title)
}

// saveEditorCopy files, next to the file open, the copy that « Save Copy as… » asks: Document Server names the address of what
// it made, which the front fetches from Document Server alone (DownloadAddress), up to maxSaveAs bytes. The copy takes the title
// chosen, or its copy name if the folder has it.
func (s *Server) saveEditorCopy(w http.ResponseWriter, r *http.Request) {
	if s.office == nil {
		http.NotFound(w, r)
		return
	}
	var in struct {
		Title    string `json:"title"`
		FileType string `json:"fileType"`
		URL      string `json:"url"`
	}
	f, ok := s.editorRequest(w, r, &in)
	if !ok {
		return
	}
	ctx, l := r.Context(), lang(r)
	fileType := strings.ToLower(strings.TrimPrefix(in.FileType, "."))
	if !fileTypeName.MatchString(fileType) {
		s.editorJSON(w, http.StatusBadRequest, editorAnswer{Error: l.T("The request was not understood.")})
		return
	}
	name, problem := editorName(l, in.Title, fileType)
	if problem != "" {
		s.editorJSON(w, http.StatusBadRequest, editorAnswer{Error: problem})
		return
	}
	// The address comes from the browser, not from a call Document Server signed: it must name Document Server, as the browser sees it.
	folder, err := s.filingFolder(ctx, f)
	if errors.Is(err, mail.ErrNotFound) {
		s.editorJSON(w, http.StatusForbidden, editorAnswer{Error: l.T("You do not have the right to do this here.")})
		return
	} else if err != nil {
		s.log.Warn("office: folders not readable", "file", f.ID, "err", err)
		s.editorJSON(w, http.StatusBadGateway, editorAnswer{Error: l.T("The copy could not be saved.")})
		return
	}
	address, err := s.office.DownloadAddress(in.URL)
	if err == nil && !s.office.NamesDocumentServer(in.URL) {
		err = office.ErrRefused
	}
	if err != nil {
		s.log.Info("office: copy address refused", "file", f.ID)
		s.editorJSON(w, http.StatusForbidden, editorAnswer{Error: l.T("Refused.")})
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		s.editorJSON(w, http.StatusBadRequest, editorAnswer{Error: l.T("The request was not understood.")})
		return
	}
	res, err := httpsec.Do(s.officeClient, req)
	if err != nil {
		s.log.Warn("office: copy not fetched", "file", f.ID, "err", err)
		s.editorJSON(w, http.StatusBadGateway, editorAnswer{Error: l.T(noEditing)})
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		s.log.Warn("office: copy not fetched", "file", f.ID, "status", res.StatusCode)
		s.editorJSON(w, http.StatusBadGateway, editorAnswer{Error: l.T(noEditing)})
		return
	}
	tooLarge := editorAnswer{Error: l.Tf("The copy is over %d MB.", maxSaveAs>>20)}
	if res.ContentLength > maxSaveAs {
		s.editorJSON(w, http.StatusRequestEntityTooLarge, tooLarge)
		return
	}
	body := &boundedBody{r: res.Body, left: maxSaveAs}
	upload, err := s.store.Upload(ctx, name, res.Header.Get("Content-Type"), body)
	switch {
	case body.over:
		s.editorJSON(w, http.StatusRequestEntityTooLarge, tooLarge)
		return
	case err != nil:
		s.log.Warn("office: copy not kept", "file", f.ID, "err", err)
		s.editorJSON(w, http.StatusBadGateway, editorAnswer{Error: l.T("The copy could not be saved.")})
		return
	}
	id, saved, err := s.saveCopy(ctx, folder, upload, name, true)
	if err != nil {
		s.log.Warn("office: copy not filed", "file", f.ID, "err", err)
		s.editorJSON(w, http.StatusBadGateway, editorAnswer{Error: l.T("The copy could not be saved.")})
		return
	}
	s.editorJSON(w, http.StatusOK, editorAnswer{Name: saved, Address: s.prefix + "/fichiers/d/" + url.PathEscape(folder) + "/f/" + url.PathEscape(id)})
}

// renameEditor renames the file open, as Files does, and has Document Server show the new title to everyone who has it open.
func (s *Server) renameEditor(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title string `json:"title"`
	}
	f, ok := s.editorRequest(w, r, &in)
	if !ok {
		return
	}
	ctx, l := r.Context(), lang(r)
	// Document Server gives the title without the extension of the document, as Classic's name: it stays.
	name, problem := editorName(l, in.Title, strings.TrimPrefix(path.Ext(f.Name), "."))
	if problem != "" {
		s.editorJSON(w, http.StatusBadRequest, editorAnswer{Error: problem})
		return
	}
	if err := s.store.RenameFile(ctx, f.ID, name); err != nil {
		if errors.Is(err, mail.ErrExistsAlready) {
			s.editorJSON(w, http.StatusConflict, editorAnswer{Error: l.T("A file or a folder already has this name here.")})
			return
		}
		s.log.Warn("office: rename refused", "file", f.ID, "err", err)
		s.editorJSON(w, http.StatusBadGateway, editorAnswer{Error: l.T("The file could not be renamed.")})
		return
	}
	if s.office != nil {
		// The key names the file's version, not its name: the same before and after. A title that Document Server does not take
		// leaves the editor on the old name until the file is opened again, which the answer says nothing of: the name is changed.
		if me, err := s.store.Identity(ctx); err == nil {
			endpoint, body, err := s.office.RenameCommand(s.office.Key(s.officeFile(ctx, f, me.Account)), name)
			if err == nil {
				var req *http.Request
				if req, err = http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body)); err == nil {
					req.Header.Set("Content-Type", "application/json")
					var res *http.Response
					if res, err = httpsec.Do(s.officeClient, req); err == nil {
						// Document Server answers 200 whatever it did: its refusal is in the body's « error ».
						var said struct {
							Error int `json:"error"`
						}
						if err = json.NewDecoder(io.LimitReader(res.Body, maxOfficeCallback)).Decode(&said); err == nil && said.Error != 0 {
							err = fmt.Errorf("Document Server: command error %d", said.Error)
						}
						res.Body.Close()
					}
				}
			}
			if err != nil {
				s.log.Info("office: new title not given to Document Server", "file", f.ID, "err", err)
			}
		}
	}
	s.editorJSON(w, http.StatusOK, editorAnswer{Name: name})
}
