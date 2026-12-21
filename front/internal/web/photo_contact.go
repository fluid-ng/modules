// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bufio"
	"errors"
	"io"
	"net/http"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// maxContactPhoto bounds a photo sent for a record: Zimbra's own bound by default
// (zimbraFileUploadMaxSize, 10 MB). The server scales it down to show it, or the front reduces it (mail.ContactImages).
const maxContactPhoto = 10 << 20

// photoTypes are what a record's photo may be, as Classic's dialog offers them
// (ZmEditContactViewImage.ALLOWED_IMG_EXTENSION), with their extension: never SVG, which runs
// scripts, nor anything a browser would read as something else.
var photoTypes = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif"}

// sniffLen is what net/http reads to tell a type.
const sniffLen = 512

// photoType tells a photo by its first bytes (http.DetectContentType), never by what it says it is.
func photoType(head []byte) (string, bool) {
	t := http.DetectContentType(head)
	_, ok := photoTypes[t]
	return t, ok
}

// contactPhoto shows a record's photo, as the server keeps it, or a directory entry's. It is
// served from the interface's origin: only a PNG, JPEG or GIF image, told by its bytes here, goes
// out, under that type and sandboxed; a photo of another kind, set elsewhere, is not shown.
func (s *Server) contactPhoto(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, part := r.PathValue("id"), mail.PhotoDirectory
	// A directory entry carries its photo: one search reads both.
	if r.PathValue("carnet") != mail.AddressBookDirectory {
		c, err := s.store.Contact(ctx, r.PathValue("carnet"), id)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		if c.Photo == "" {
			http.NotFound(w, r)
			return
		}
		id, part = c.ID, c.Photo
	}
	p, err := s.store.ContactPhoto(ctx, id, part)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	defer p.Body.Close()
	body := bufio.NewReaderSize(p.Body, sniffLen)
	head, _ := body.Peek(sniffLen)
	t, ok := photoType(head)
	if !ok {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", t)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, no-store")
	if _, err := io.Copy(w, io.LimitReader(body, maxContactPhoto)); err != nil {
		s.log.Info("photo interrupted", "err", err)
	}
}

// uploadContactPhoto makes the image sent the record's photo, in place of the one it had, as
// Classic's « Ajouter une image » does, then shows the record again. The body is the image itself;
// only a PNG, JPEG or GIF, told by its bytes, is taken.
func (s *Server) uploadContactPhoto(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	addressBook, id := r.PathValue("carnet"), r.PathValue("id")
	if addressBook == mail.AddressBookDirectory {
		s.refuse(w, r, lang(r).T("The directory cannot be edited from here."))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxContactPhoto)
	body := bufio.NewReaderSize(r.Body, sniffLen)
	head, err := body.Peek(sniffLen)
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		s.refuseWith(w, r, http.StatusRequestEntityTooLarge, lang(r).T("A photo of 10 MB at most."))
		return
	}
	t, ok := photoType(head)
	if !ok {
		s.refuseWith(w, r, http.StatusUnsupportedMediaType, lang(r).T("A PNG, JPEG or GIF photo."))
		return
	}
	ctx := r.Context()
	c, err := s.store.Contact(ctx, addressBook, id)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if c.Group {
		s.refuse(w, r, lang(r).T("A group has no photo."))
		return
	}
	// A source that keeps the photo in the record itself takes the image, which it reduces: nothing is uploaded to it.
	if s.photoSetter != nil {
		if err := s.photoSetter.SetContactImage(ctx, c.ID, body); errors.As(err, &tooLarge) {
			s.refuseWith(w, r, http.StatusRequestEntityTooLarge, lang(r).T("A photo of 10 MB at most."))
		} else if err != nil {
			s.failure(w, r, err)
		} else {
			s.cardTagged(w, r, addressBook, c.ID)
		}
		return
	}
	upload, err := s.store.Upload(ctx, "photo"+photoTypes[t], t, body)
	switch {
	case errors.As(err, &tooLarge) || errors.Is(err, mail.ErrTooLarge):
		s.refuseWith(w, r, http.StatusRequestEntityTooLarge, lang(r).T("A photo of 10 MB at most."))
		return
	case err != nil:
		s.failure(w, r, err)
		return
	}
	if err := s.store.SetContactPhoto(ctx, c.ID, upload); err != nil {
		s.failure(w, r, err)
		return
	}
	s.cardTagged(w, r, addressBook, c.ID)
}

// removeContactPhoto takes the photo away, as Classic's « Supprimer » beside it.
func (s *Server) removeContactPhoto(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	addressBook, id := r.PathValue("carnet"), r.PathValue("id")
	if addressBook == mail.AddressBookDirectory {
		s.refuse(w, r, lang(r).T("The directory cannot be edited from here."))
		return
	}
	if err := s.store.RemoveContactPhoto(r.Context(), id); err != nil {
		s.failure(w, r, err)
		return
	}
	s.cardTagged(w, r, addressBook, id)
}
