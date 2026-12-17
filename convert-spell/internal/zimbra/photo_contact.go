// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/url"
	"regexp"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// photoSide is the largest side the server scales a photo down to: the record shows it at 64 px,
// twice that and a half for dense screens.
const photoSide = "160"

// maxDirectoryPhoto bounds a directory photo, before it is decoded: the front shows none larger.
const maxDirectoryPhoto = 10 << 20

// partNumber is a contact's part, as the server numbers them.
var partNumber = regexp.MustCompile(`^\d{1,4}(\.\d{1,4}){0,3}$`)

// photo is the part of the record's photo. The image attribute arrives as an object, {part, ct, s,
// filename}, as Classic reads it (ZmContact.getImageUrl); imagepart is its older name.
func (z *contactZ) photo() string {
	var image struct {
		Part string `json:"part"`
	}
	part := ""
	if v, ok := z.Attrs["image"]; ok && json.Unmarshal(v, &image) == nil {
		part = image.Part
	}
	if part == "" {
		part = z.attr("imagepart")
	}
	if !partNumber.MatchString(part) {
		return ""
	}
	return part
}

// ContactPhoto reads a record's photo, scaled down by the server (max_width, max_height); a
// directory entry's, from the entry.
func (s *Store) ContactPhoto(ctx context.Context, id, part string) (*mail.AttachmentBlob, error) {
	if part == mail.PhotoDirectory {
		return s.directoryPhoto(ctx, id)
	}
	return s.c.read(ctx, mail.Token(ctx), "/service/home/~/?auth=co&id="+url.QueryEscape(id)+"&part="+url.QueryEscape(part)+
		"&max_width="+photoSide+"&max_height="+photoSide, "photo")
}

// SetContactPhoto makes an upload the record's photo (ModifyContact, image with aid): the server
// replaces the one it had, and checks that it is an image.
func (s *Store) SetContactPhoto(ctx context.Context, id, upload string) error {
	return s.call(ctx, "ModifyContact", map[string]any{"_jsns": nsMail, "replace": 0, "verbose": 0,
		"cn": map[string]any{"id": id, "a": []any{map[string]any{"n": "image", "aid": upload}}}}, nil)
}

// RemoveContactPhoto takes it away: an empty image removes the attachment of that name, as
// Classic's « Supprimer » does.
func (s *Store) RemoveContactPhoto(ctx context.Context, id string) error {
	return s.call(ctx, "ModifyContact", map[string]any{"_jsns": nsMail, "replace": 0, "verbose": 0,
		"cn": map[string]any{"id": id, "a": []any{map[string]any{"n": "image", "_content": ""}}}}, nil)
}

// directoryPhoto reads a directory entry's thumbnailPhoto, base64 in the entry (SearchGal), as
// Classic shows it (ZmContact.getImageUrl). Its type is not said: the front tells it by its bytes.
func (s *Store) directoryPhoto(ctx context.Context, address string) (*mail.AttachmentBlob, error) {
	var rep struct {
		CN []contactZ `json:"cn"`
	}
	if err := s.call(ctx, "SearchGal", map[string]any{"_jsns": "urn:zimbraAccount", "name": address, "type": "account", "limit": 10}, &rep); err != nil {
		return nil, err
	}
	for i := range rep.CN {
		if !strings.EqualFold(rep.CN[i].toFront().Email(), address) {
			continue
		}
		coded := rep.CN[i].attr("thumbnailPhoto")
		if base64.StdEncoding.DecodedLen(len(coded)) > maxDirectoryPhoto+3 { // +3: a line break or two
			return nil, mail.ErrNotFound
		}
		b, err := base64.StdEncoding.DecodeString(coded) // its line breaks are skipped
		if err != nil || len(b) == 0 {
			return nil, mail.ErrNotFound
		}
		return &mail.AttachmentBlob{Name: "photo", Body: io.NopCloser(bytes.NewReader(b))}, nil
	}
	return nil, mail.ErrNotFound
}
