package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/office"
)

const (
	// maxOfficeCallback bounds a report from Document Server: it is a few lines of JSON.
	maxOfficeCallback = 1 << 20
	// officeDownloadTimeout bounds fetching an edited file.
	officeDownloadTimeout = 5 * time.Minute
)

// UseOffice makes the front talk to Document Server itself, instead of going through Zimbra's
// editing extension. A server uses one or the other: two parties handing out document keys for
// the same file could keep its editors from seeing each other.
func (s *Server) UseOffice(o *office.Office) {
	s.office = o
	s.officeClient = &http.Client{
		Timeout: officeDownloadTimeout,
		// CheckDownload vetted the address: a redirect must not take the front somewhere else.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// nativeEditorPage prepares a file for the editor with the front's own office module.
func (s *Server) nativeEditorPage(r *http.Request, f *mail.File) (*mail.EditorPage, error) {
	ctx := r.Context()
	// What is signed here must come from the server: the cookie and the address are the browser's.
	me, err := s.store.Identity(ctx)
	if err != nil {
		return nil, err
	}
	user := me.Account
	writable, err := s.canWriteIn(ctx, f)
	if err != nil {
		return nil, err
	}
	free := f.Lock == "" || strings.EqualFold(f.Lock, user)
	editable := free && writable
	// Very old items may have no UUID: the key then stays private to the account, which only
	// costs them co-editing.
	uuid := cmp.Or(f.UUID, user+":"+f.ID)
	return s.office.Page(office.File{ID: f.ID, UUID: uuid, Name: f.Name, Version: f.Version}, user, editable, mail.Token(ctx), s.now())
}

// canWriteIn tells whether the account may write in the folder a file is really in. In a share, the
// server gives the rights and names the folder by its owner's identifiers: that also covers the
// folders under a mount, which the sidebar does not list. A folder the server will not describe
// gives a read-only editor rather than an error.
func (s *Server) canWriteIn(ctx context.Context, f *mail.File) (bool, error) {
	if owner, _, shared := strings.Cut(f.ID, ":"); shared {
		rights, err := s.store.FolderRights(ctx, owner+":"+f.FolderID)
		switch {
		case errors.Is(err, mail.ErrNotFound), errors.Is(err, mail.ErrRefused):
			return false, nil
		case err != nil:
			return false, err
		}
		return strings.Contains(rights, "w"), nil
	}
	folder, err := s.findFolder(ctx, f.FolderID)
	if errors.Is(err, mail.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !folder.Trash && folder.ID != mail.FolderTrashFiles, nil
}

// officeContent gives Document Server the file it was told to open.
func (s *Server) officeContent(w http.ResponseWriter, r *http.Request) {
	if s.office == nil {
		http.NotFound(w, r)
		return
	}
	now := s.now()
	access, err := s.office.OpenAccess(r.PathValue("access"), now)
	if err != nil || s.office.CheckRequest(r.Header.Get("Authorization"), now) != nil {
		http.Error(w, "refusé", http.StatusForbidden)
		return
	}
	p, err := s.store.ReadFile(mail.WithToken(r.Context(), access.SessionToken), access.FileID, access.Version)
	if err != nil {
		s.log.Info("office: file not readable", "file", access.FileID, "err", err)
		http.Error(w, "fichier illisible", http.StatusNotFound)
		return
	}
	defer p.Body.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	if _, err := io.Copy(w, p.Body); err != nil {
		s.log.Info("office: transfer interrupted", "file", access.FileID, "err", err)
	}
}

// officeCallback hears from Document Server about an open document. It must answer {"error":0}: any
// other answer keeps the document pending, and an HTTP 500 makes Document Server try again.
func (s *Server) officeCallback(w http.ResponseWriter, r *http.Request) {
	if s.office == nil {
		http.NotFound(w, r)
		return
	}
	now := s.now()
	body, err := io.ReadAll(io.LimitReader(r.Body, maxOfficeCallback))
	if err != nil {
		http.Error(w, "lecture impossible", http.StatusBadRequest)
		return
	}
	report, err := s.office.ReadCallback(body, r.Header.Get("Authorization"), now)
	if err != nil {
		http.Error(w, "refusé", http.StatusForbidden)
		return
	}
	access, err := s.office.OpenAccess(r.PathValue("access"), now)
	if err != nil || report.Key != access.Key {
		http.Error(w, "refusé", http.StatusForbidden)
		return
	}
	switch {
	case report.MustSave():
		if err := s.saveEdited(mail.WithToken(r.Context(), access.SessionToken), access, report.URL); err != nil {
			s.log.Error("office: version not saved", "file", access.FileID, "err", err)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]int{"error": 1})
			return
		}
	case report.Status == office.StatusSaveError || report.Status == office.StatusForceError:
		s.log.Error("office: Document Server could not save", "file", access.FileID, "status", report.Status)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]int{"error": 0})
}

// saveEdited keeps what Document Server produced as a new version. The file may have gained a
// version since it was opened: co-editing saves as a whole, so the latest one is the base.
func (s *Server) saveEdited(ctx context.Context, access office.Access, address string) error {
	if err := s.office.CheckDownload(address); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	res, err := s.officeClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("Document Server : HTTP %d", res.StatusCode)
	}
	f, err := s.store.File(ctx, access.FileID)
	if err != nil {
		return err
	}
	upload, err := s.store.Upload(ctx, f.Name, res.Header.Get("Content-Type"), res.Body)
	if err != nil {
		return err
	}
	return s.store.NewVersion(ctx, f.ID, f.Version, upload, f.Name)
}
