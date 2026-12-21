// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/httpsec"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/office"
)

const (
	// maxOfficeCallback bounds a report from Document Server: it is a few lines of JSON.
	maxOfficeCallback = 1 << 20
	// maxOfficeCallbacks bounds the reports read at once, for the whole front: Document Server
	// sends a few at a time, and each holds up to maxOfficeCallback for the reading time of a form.
	maxOfficeCallbacks = 8
	// officeDownloadTimeout bounds fetching an edited file.
	officeDownloadTimeout = 5 * time.Minute
)

// UseOffice makes the front talk to Document Server itself, instead of going through Zimbra's
// editing extension. A server uses one or the other: two parties handing out document keys for
// the same file could keep its editors from seeing each other. roots are the authorities the
// front trusts for Zimbra (-zimbra-ca; nil, the system's): Document Server's call backs name its
// public address, behind the same proxy and certificate. They widen no address: DownloadAddress
// puts what Document Server names back on -office. dial, when given (-office-dial), is where the
// front connects to reach -office, the server's own proxy on the loopback: the name of -office
// stays, for TLS and in Host.
func (s *Server) UseOffice(o *office.Office, roots *x509.CertPool, dial string) {
	s.office = o
	s.refused = newQuietLog(s.log, "office: callback refused", func() time.Time { return s.now() })
	s.officeClient = &http.Client{
		Timeout:   officeDownloadTimeout,
		Transport: httpsec.TransportVia(roots, dial),
		// DownloadAddress made the address: a redirect must not take the front somewhere else.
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
	file := s.officeFile(ctx, f, user)
	return s.office.Page(file, user, editable, mail.Token(ctx), s.now())
}

// officeFile is the file as Document Server is told of it, and so its key.
func (s *Server) officeFile(ctx context.Context, f *mail.File, user string) office.File {
	// Very old items may have no UUID: the key then stays private to the account, which only
	// costs them co-editing.
	uuid := cmp.Or(f.UUID, user+":"+f.ID)
	file := office.File{ID: f.ID, UUID: uuid, Name: f.Name, Version: f.Version}
	// A session that saved while still open goes on under the key of its base: whoever opens the
	// file while that save is still the latest version joins it, rather than starting another one
	// that the last save would overwrite. A version put there otherwise gets its own key.
	if note, err := s.store.OfficeNote(ctx, f.ID); err != nil {
		s.log.Info("office: session note not readable", "file", f.ID, "err", err)
	} else if s.noteSealed(f, note) && note.Forced == f.Version {
		file.Base = note.Base
	}
	return file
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
	if err != nil || s.office.CheckRequest(r.Header.Get("Authorization"), r.PathValue("access"), now) != nil {
		http.Error(w, lang(r).T("Refused."), http.StatusForbidden)
		return
	}
	ctx := mail.WithToken(r.Context(), access.SessionToken)
	var body io.ReadCloser
	if access.Msg != "" { // an attachment, for a preview
		blob, err := s.store.AttachmentBlob(ctx, access.Msg, access.Part)
		if err != nil {
			s.log.Info("office: attachment not readable", "msg", access.Msg, "part", access.Part, "err", err)
			http.Error(w, lang(r).T("Unreadable attachment."), http.StatusNotFound)
			return
		}
		body = blob.Body
	} else {
		p, err := s.store.ReadFile(ctx, access.FileID, access.Version)
		if err != nil {
			s.log.Info("office: file not readable", "file", access.FileID, "err", err)
			http.Error(w, lang(r).T("Unreadable file."), http.StatusNotFound)
			return
		}
		body = p.Body
	}
	defer body.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	if _, err := io.Copy(w, body); err != nil {
		s.log.Info("office: transfer interrupted", "file", access.FileID, "msg", access.Msg, "err", err)
	}
}

// officeConvertTimeout bounds a preview: the conversion, then fetching the PDF.
const officeConvertTimeout = 90 * time.Second

// previewAttachment shows an office attachment as a PDF: fluid-ng-convert's, or Document Server's when
// the front has no fluid-ng-convert. The browser displays the PDF itself: no script of Document Server
// in the page.
func (s *Server) previewAttachment(w http.ResponseWriter, r *http.Request) {
	if s.convert != nil || s.office == nil {
		s.previewConverted(w, r) // fluid-ng-convert first: Document Server only without it
		return
	}
	ctx := r.Context()
	msg, part := r.PathValue("msg"), r.PathValue("part")
	a, err := s.attachmentOf(ctx, msg, part)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if a.Part == "" || !office.Convertible(a.Name) {
		http.NotFound(w, r)
		return
	}
	me, err := s.store.Identity(ctx)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	key := s.office.PreviewKey(me.Account, msg, part, a.Size)
	pdf, err := s.convertToPDF(ctx, func() (string, []byte, error) {
		return s.office.ConvertAttachment(msg, part, a.Name, key, mail.Token(ctx), s.now())
	})
	if err != nil {
		s.log.Warn("office: preview failed", "msg", msg, "part", part, "err", err)
		http.Error(w, lang(r).T("The preview of this document could not be prepared."), http.StatusBadGateway)
		return
	}
	s.serveAttachment(w, r, &mail.AttachmentBlob{Name: strings.TrimSuffix(a.Name, path.Ext(a.Name)) + ".pdf", Type: "application/pdf", Body: pdf})
}

// convertToPDF asks Document Server for a conversion until it is over, then opens the PDF. What
// Document Server answers is read under a size bound, and the PDF only from its own address.
func (s *Server) convertToPDF(parent context.Context, request func() (string, []byte, error)) (io.ReadCloser, error) {
	ctx, cancel := context.WithTimeout(parent, officeConvertTimeout)
	for {
		endpoint, body, err := request()
		if err != nil {
			cancel()
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			cancel()
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		res, err := httpsec.Do(s.officeClient, req)
		if err != nil {
			cancel()
			return nil, err
		}
		answer, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		res.Body.Close()
		if err != nil || res.StatusCode != http.StatusOK {
			cancel()
			return nil, fmt.Errorf("office: conversion, code %d: %v", res.StatusCode, err)
		}
		address, err := s.office.ReadConversion(answer)
		if errors.Is(err, office.ErrPending) {
			select {
			case <-ctx.Done():
				cancel()
				return nil, ctx.Err()
			case <-time.After(time.Second):
			}
			continue
		}
		if err != nil {
			cancel()
			return nil, err
		}
		get, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			cancel()
			return nil, err
		}
		res, err = httpsec.Do(s.officeClient, get)
		if err != nil {
			cancel()
			return nil, err
		}
		if res.StatusCode != http.StatusOK {
			res.Body.Close()
			cancel()
			return nil, fmt.Errorf("office: PDF, code %d", res.StatusCode)
		}
		return cancelOnClose{res.Body, cancel}, nil
	}
}

// cancelOnClose keeps the request's context alive while the PDF is read.
type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c cancelOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

// officeCallback hears from Document Server about an open document. It must answer {"error":0}: any
// other answer keeps the document pending, and an HTTP 500 makes Document Server try again.
func (s *Server) officeCallback(w http.ResponseWriter, r *http.Request) {
	if s.office == nil {
		http.NotFound(w, r)
		return
	}
	// The address is the front's own seal: it opens before a byte of the body is read. A refusal
	// says its reason, the file and the status once known, never an address nor the key; at most
	// once a minute for each reason (journal_tu.go).
	now := s.now()
	access, err := s.office.OpenAccess(r.PathValue("access"), now)
	if err != nil {
		s.refused.refuse("access")
		http.Error(w, lang(r).T("Refused."), http.StatusForbidden)
		return
	}
	if !s.callbacks.take("") {
		s.refused.refuse("busy", "file", access.FileID)
		http.Error(w, lang(r).T("Too many reports at once."), http.StatusTooManyRequests)
		return
	}
	defer s.callbacks.give("")
	body, err := io.ReadAll(io.LimitReader(r.Body, maxOfficeCallback))
	if err != nil {
		s.refused.refuse("read", "file", access.FileID)
		http.Error(w, lang(r).T("Cannot read."), http.StatusBadRequest)
		return
	}
	report, err := s.office.ReadCallback(body, r.Header.Get("Authorization"), now)
	if err != nil {
		s.refused.refuse("token", "file", access.FileID)
		http.Error(w, lang(r).T("Refused."), http.StatusForbidden)
		return
	}
	if report.Key != access.Key {
		s.refused.refuse("key", "file", access.FileID, "status", report.Status)
		http.Error(w, lang(r).T("Refused."), http.StatusForbidden)
		return
	}
	ctx := mail.WithToken(r.Context(), access.SessionToken)
	switch {
	case report.MustSave():
		if err := s.saveEdited(ctx, access, report); err != nil {
			s.log.Error("office: version not saved", "file", access.FileID, "err", err)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]int{"error": 1})
			return
		}
	case report.Status == office.StatusClosed:
		// Closed without changes since its last save: the session is over.
		if f, err := s.store.File(ctx, access.FileID); err != nil {
			s.log.Info("office: closed file not readable", "file", access.FileID, "err", err)
		} else if s.sessionNote(ctx, f, access).Valid() {
			s.eraseNote(ctx, f.ID)
		}
	case report.Status == office.StatusSaveError || report.Status == office.StatusForceError:
		s.log.Error("office: Document Server could not save", "file", access.FileID, "status", report.Status)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]int{"error": 0})
}

// saveEdited keeps what Document Server produced as a new version. The file may have gained a
// version since it was opened: co-editing saves as a whole, so the latest one is the base.
//
// A save made while the session is still open (status 6) is noted on the file, so that whoever
// opens it joins the session. The last save (status 2) erases the note: the next opening starts
// afresh on that version. Each save holds the whole document: once it is kept, the session's
// previous forced version goes, if it is still the latest before it, and a session leaves only its
// last version. Past the new version, nothing fails the callback: what is kept is kept, and
// Document Server must not send it again.
func (s *Server) saveEdited(ctx context.Context, access office.Access, report office.Callback) error {
	address, err := s.office.DownloadAddress(report.URL)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	res, err := httpsec.Do(s.officeClient, req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("Document Server: HTTP %d", res.StatusCode)
	}
	f, err := s.store.File(ctx, access.FileID)
	if err != nil {
		return err
	}
	// Read before the save, which the note may not outlive.
	note := s.sessionNote(ctx, f, access)
	upload, err := s.store.Upload(ctx, f.Name, res.Header.Get("Content-Type"), res.Body)
	if err != nil {
		return err
	}
	made, err := s.store.NewVersion(ctx, f.ID, f.Version, upload, f.Name, "")
	if err != nil {
		return err
	}
	s.log.Info("office: version saved", "file", f.ID, "version", made, "status", report.Status)
	if report.Status == office.StatusForceSave {
		base := access.SessionBase()
		if err := s.store.WriteOfficeNote(ctx, f.ID, mail.OfficeNote{Base: base, Forced: made, Seal: s.office.SealNote(noteFile(f), base, made)}); err != nil {
			s.log.Error("office: session note not written", "file", f.ID, "err", err)
		}
	} else if note.Valid() {
		s.eraseNote(ctx, f.ID)
	}
	if note.Forced == f.Version {
		if err := s.store.PurgeVersion(ctx, f.ID, note.Forced); err != nil {
			s.log.Warn("office: previous forced version kept", "file", f.ID, "version", note.Forced, "err", err)
		}
	}
	return nil
}

// sessionNote is the note on the file of the session access belongs to: the zero note when the
// file holds none, another session's, or one the front did not seal.
func (s *Server) sessionNote(ctx context.Context, f *mail.File, access office.Access) mail.OfficeNote {
	n, err := s.store.OfficeNote(ctx, f.ID)
	if err != nil {
		s.log.Info("office: session note not readable", "file", f.ID, "err", err)
		return mail.OfficeNote{}
	}
	if n.Base != access.SessionBase() || !s.noteSealed(f, n) {
		return mail.OfficeNote{}
	}
	return n
}

// noteSealed says whether the front wrote that note on that file: it seals only notes that name a
// session.
func (s *Server) noteSealed(f *mail.File, n mail.OfficeNote) bool {
	return hmac.Equal([]byte(n.Seal), []byte(s.office.SealNote(noteFile(f), n.Base, n.Forced)))
}

// noteFile names a file for its note's seal: its UUID, the same for every account that reaches it.
// Without one, an old item's note holds only for the account that wrote it.
func noteFile(f *mail.File) string { return cmp.Or(f.UUID, f.ID) }

// eraseNote ends a session's note. Left behind after the last save, it names a version that a later
// one replaces: the next opening gets that version's own key all the same. Left behind after a close
// without changes, the next opening takes the session's key again, on the latest version, which
// holds everything the session wrote.
func (s *Server) eraseNote(ctx context.Context, id string) {
	if err := s.store.WriteOfficeNote(ctx, id, mail.OfficeNote{}); err != nil {
		s.log.Warn("office: session note not erased", "file", id, "err", err)
	}
}
