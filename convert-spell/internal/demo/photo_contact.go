// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"slices"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// photoDemo is a small portrait drawn at start: a disc on a two-tone background, nothing taken
// from elsewhere.
func photoDemo() []byte {
	const side = 96
	img := image.NewRGBA(image.Rect(0, 0, side, side))
	for y := range side {
		for x := range side {
			c := color.RGBA{R: 74, G: 108, B: 182, A: 255}
			if y > side*2/3 {
				c = color.RGBA{R: 52, G: 78, B: 140, A: 255}
			}
			if dx, dy := x-side/2, y-side*2/5; dx*dx+dy*dy < (side/5)*(side/5) {
				c = color.RGBA{R: 236, G: 200, B: 170, A: 255}
			}
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

// ContactPhoto reads a record's photo; the demo keeps one part per record, and a directory entry's
// as the directory would.
func (s *Store) ContactPhoto(_ context.Context, id, part string) (*mail.AttachmentBlob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if part == mail.PhotoDirectory {
		b, ok := s.directoryPhotos[id]
		if !ok {
			return nil, mail.ErrNotFound
		}
		return &mail.AttachmentBlob{Name: "photo", Body: io.NopCloser(bytes.NewReader(b))}, nil
	}
	i := slices.IndexFunc(s.contacts, func(x mail.Contact) bool { return x.ID == id })
	p, ok := s.contactPhotos[id]
	if i < 0 || !ok || s.contacts[i].Photo != part {
		return nil, mail.ErrNotFound
	}
	return &mail.AttachmentBlob{Name: "photo", Type: p.typeMIME, Body: io.NopCloser(bytes.NewReader(p.body))}, nil
}

// SetContactPhoto keeps an upload as the record's photo, as the server keeps any image.
func (s *Store) SetContactPhoto(_ context.Context, id, upload string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.contacts, func(x mail.Contact) bool { return x.ID == id })
	if i < 0 {
		return mail.ErrNotFound
	}
	if s.rightRefused(s.contacts[i].AddressBookID) {
		return mail.ErrRefused
	}
	u, ok := s.depots[upload]
	if !ok {
		return mail.ErrNotFound
	}
	delete(s.depots, upload)
	s.contactPhotos[id] = u
	s.contacts[i].Photo = "1"
	return nil
}

func (s *Store) RemoveContactPhoto(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.contacts, func(x mail.Contact) bool { return x.ID == id })
	if i < 0 {
		return mail.ErrNotFound
	}
	if s.rightRefused(s.contacts[i].AddressBookID) {
		return mail.ErrRefused
	}
	delete(s.contactPhotos, id)
	s.contacts[i].Photo = ""
	return nil
}

// SetDirectoryPhoto gives a directory entry a photo, as its directory would hold it.
func (s *Store) SetDirectoryPhoto(address string, b []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.directoryPhotos[address] = b
}
