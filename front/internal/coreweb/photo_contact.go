// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"slices"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The photo of a card is a data: address in its media (RFC 9553, 2.6.2): the core refuses a media that is a blob, and keeps a card
// within 128 KiB. The core reduces nothing, so the front does: the image is read, turned as its EXIF says, put on a white ground,
// reduced to 256 points at most on a side and written as a JPEG, that fits the bound.
const (
	photoSide      = 256      // points on the longest side once reduced
	photoMaxPoints = 4096     // points on a side of what is read
	photoMaxUpload = 10 << 20 // of what is read
	photoMaxMemory = 64 << 20 // points times the octets of a point of what is decoded: 4096 x 4096 in four octets
	photoDecoders  = 2        // images decoded at once, for all the sessions
)

var (
	errPhotoKind = mail.Say(i18n.New("A PNG, JPEG or GIF photo."))
	errPhotoSize = mail.Say(i18n.New("This image is too large to be reduced: 4096 by 4096 points at most."))
	// errPhotoMemory is for what is heavy to decode though it is not large (a 16-bit PNG, a progressive JPEG), and for a file too big to read:
	// no size is named, as none is the cause.
	errPhotoMemory = mail.Say(i18n.New("This image would take too much memory to be reduced: save it as a smaller or simpler image."))
	errPhotoHeavy  = mail.Say(i18n.New("This photo is still too heavy once reduced: choose a simpler image."))
)

// photoMaxBytes is the most octets of the JPEG: its text in base64 and the rest of the card are within the core's 128 KiB (a variable for the
// tests of a photo that stays too heavy).
var photoMaxBytes = 90 << 10

// decoding holds the places of the images that are being decoded.
var decoding = make(chan struct{}, photoDecoders)

// pointBytes is what a point of an image costs once decoded, by its color model.
func pointBytes(m color.Model) int {
	switch m {
	case color.GrayModel, color.AlphaModel:
		return 1
	case color.Gray16Model, color.Alpha16Model:
		return 2
	case color.YCbCrModel:
		return 3
	case color.RGBAModel, color.NRGBAModel, color.CMYKModel:
		return 4
	case color.RGBA64Model, color.NRGBA64Model:
		return 8
	}
	if _, ok := m.(color.Palette); ok {
		return 1
	}
	return 8
}

// reducePhoto reads an image (PNG, JPEG or GIF, told by its bytes), and gives the JPEG that is the photo.
func reducePhoto(ctx context.Context, r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, photoMaxUpload+1))
	if err != nil {
		return nil, err
	}
	if len(data) > photoMaxUpload {
		return nil, errPhotoMemory
	}
	// What it is, and how large, before anything is decoded.
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg" && format != "gif") {
		return nil, errPhotoKind
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > photoMaxPoints || cfg.Height > photoMaxPoints {
		return nil, errPhotoSize
	}
	if cfg.Width*cfg.Height*pointBytes(cfg.ColorModel)+progressiveCost(format, data) > photoMaxMemory {
		return nil, errPhotoMemory
	}
	select {
	case decoding <- struct{}{}:
		defer func() { <-decoding }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	var img image.Image
	switch format {
	case "png":
		img, err = png.Decode(bytes.NewReader(data))
	case "jpeg":
		img, err = jpeg.Decode(bytes.NewReader(data))
	default:
		img, err = gif.Decode(bytes.NewReader(data)) // the first image of an animated one
	}
	if err != nil {
		return nil, errPhotoKind
	}
	small := reduce(img, orientation(format, data))
	for _, q := range []int{85, 70, 55, 40} {
		var out bytes.Buffer
		if err := jpeg.Encode(&out, small, &jpeg.Options{Quality: q}); err != nil {
			return nil, err
		}
		if out.Len() <= photoMaxBytes {
			return out.Bytes(), nil
		}
	}
	return nil, errPhotoHeavy
}

// reduce turns an image as its orientation says (EXIF, 1 to 8), puts it on a white ground and gives it at 256 points on its longer side
// at most, each point the mean of those of the image it stands for.
func reduce(img image.Image, orient int) *image.RGBA {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	ow, oh := w, h // the size once turned
	if orient >= 5 {
		ow, oh = h, w
	}
	scale := max(1, float64(max(ow, oh))/photoSide)
	rw, rh := max(1, int(float64(ow)/scale+0.5)), max(1, int(float64(oh)/scale+0.5))
	out := image.NewRGBA(image.Rect(0, 0, rw, rh))
	// The point of the image that the point (u, v) of the turned one is.
	at := func(u, v int) (int, int) {
		switch orient {
		case 2:
			return w - 1 - u, v
		case 3:
			return w - 1 - u, h - 1 - v
		case 4:
			return u, h - 1 - v
		case 5:
			return v, u
		case 6:
			return v, h - 1 - u
		case 7:
			return w - 1 - v, h - 1 - u
		case 8:
			return w - 1 - v, u
		}
		return u, v
	}
	for y := range rh {
		v0, v1 := int(float64(y)*scale), min(oh, max(int(float64(y)*scale)+1, int(float64(y+1)*scale)))
		for x := range rw {
			u0, u1 := int(float64(x)*scale), min(ow, max(int(float64(x)*scale)+1, int(float64(x+1)*scale)))
			var r, g, bl, n uint64
			for v := v0; v < v1; v++ {
				for u := u0; u < u1; u++ {
					sx, sy := at(u, v)
					cr, cg, cb, ca := img.At(b.Min.X+sx, b.Min.Y+sy).RGBA()
					// The color is premultiplied: the white ground shows through what is not opaque.
					r, g, bl, n = r+uint64(cr)+uint64(0xffff-ca), g+uint64(cg)+uint64(0xffff-ca), bl+uint64(cb)+uint64(0xffff-ca), n+1
				}
			}
			if n == 0 {
				n = 1
			}
			out.SetRGBA(x, y, color.RGBA{uint8(r / n >> 8), uint8(g / n >> 8), uint8(bl / n >> 8), 0xff})
		}
	}
	return out
}

// progressiveCost is what a progressive JPEG keeps besides its points while it is decoded: its coefficients, 256 octets (a block of 64
// int32) for each block of 8 by 8 of each component, so about 7.5 octets a point in 4:2:0 and 12 or more in 4:4:4, and a few Ko of file
// may ask for hundreds of MiB. 0 for what is not one.
func progressiveCost(format string, data []byte) int {
	if format != "jpeg" || len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		return 0
	}
	for i := 2; i+4 <= len(data); {
		if data[i] != 0xff {
			return 0
		}
		marker := data[i+1]
		if marker == 0xff {
			i++
			continue
		}
		if marker == 0xda || marker == 0xd9 {
			return 0
		}
		size := int(binary.BigEndian.Uint16(data[i+2:]))
		if size < 2 || i+2+size > len(data) {
			return 0
		}
		if marker == 0xc2 { // SOF2: progressive, Huffman
			seg := data[i+4 : i+2+size]
			if len(seg) < 6 {
				return 0
			}
			h, w, n := int(binary.BigEndian.Uint16(seg[1:])), int(binary.BigEndian.Uint16(seg[3:])), int(seg[5])
			if len(seg) < 6+3*n {
				return 0
			}
			hmax, vmax := 1, 1
			for c := range n {
				hmax, vmax = max(hmax, int(seg[7+3*c]>>4)), max(vmax, int(seg[7+3*c]&15))
			}
			blocks := 0
			for c := range n {
				hc, vc := int(seg[7+3*c]>>4), int(seg[7+3*c]&15)
				// the blocks of the component over the image: its share of the points, in blocks of 64
				blocks += ((w*hc+hmax*8-1)/(hmax*8) + 1) * ((h*vc+vmax*8-1)/(vmax*8) + 1)
			}
			return blocks * 256
		}
		i += 2 + size
	}
	return 0
}

// orientation is the EXIF orientation (tag 0x0112) of a JPEG, 1 to 8; 1 for what has none, and for any image that is not a JPEG.
func orientation(format string, data []byte) int {
	if format != "jpeg" || len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		return 1
	}
	for i := 2; i+4 <= len(data); {
		if data[i] != 0xff {
			return 1
		}
		marker := data[i+1]
		if marker == 0xff { // padding
			i++
			continue
		}
		if marker == 0xda || marker == 0xd9 { // the image itself, or its end: no more markers
			return 1
		}
		size := int(binary.BigEndian.Uint16(data[i+2:]))
		if size < 2 || i+2+size > len(data) {
			return 1
		}
		seg := data[i+4 : i+2+size]
		if marker == 0xe1 && bytes.HasPrefix(seg, []byte("Exif\x00\x00")) {
			return tiffOrientation(seg[6:])
		}
		i += 2 + size
	}
	return 1
}

// tiffOrientation reads the orientation in the first directory of an Exif block (a TIFF).
func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 1
	}
	if order.Uint16(t[2:]) != 42 {
		return 1
	}
	dir := int(order.Uint32(t[4:]))
	if dir < 8 || dir+2 > len(t) {
		return 1
	}
	n := int(order.Uint16(t[dir:]))
	for i := range n {
		e := dir + 2 + 12*i
		if e+12 > len(t) {
			return 1
		}
		if order.Uint16(t[e:]) == 0x0112 && order.Uint16(t[e+2:]) == 3 && order.Uint32(t[e+4:]) == 1 {
			if o := int(order.Uint16(t[e+8:])); o >= 1 && o <= 8 {
				return o
			}
			return 1
		}
	}
	return 1
}

// SetContactImage makes an image the photo of a record, in place of the one it had: reduced (reducePhoto), written as the data: address
// of the card's one media of kind photo; the others (a logo, a sound) are not touched.
func (s *Store) SetContactImage(ctx context.Context, id string, r io.Reader) error {
	jpg, err := reducePhoto(ctx, r)
	if err != nil {
		return err
	}
	uri := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpg)
	return s.photoPatch(ctx, id, func(p *cardPatch, photos []entry) {
		if len(photos) == 0 {
			p.addEntry("media", map[string]any{"@type": "Media", "kind": "photo", "uri": uri, "mediaType": "image/jpeg"})
			return
		}
		at := photos[0]
		if i := slices.IndexFunc(photos, func(e entry) bool { _, _, ok := dataURI(strOf(e.obj["uri"])); return ok }); i >= 0 {
			at = photos[i]
		}
		p.put(uri, "media", at.key, "uri")
		p.put("image/jpeg", "media", at.key, "mediaType")
	})
}

// RemoveContactPhoto takes the photo away: the media of kind photo, and only those.
func (s *Store) RemoveContactPhoto(ctx context.Context, id string) error {
	return s.photoPatch(ctx, id, func(p *cardPatch, photos []entry) {
		for _, e := range photos {
			p.drop("media", e.key)
		}
	})
}

// photoPatch reads the media of a card and writes the patch that fill makes of it.
func (s *Store) photoPatch(ctx context.Context, id string, fill func(p *cardPatch, photos []entry)) error {
	j, err := s.contactsSession(ctx)
	if err != nil {
		return err
	}
	acct, raw, err := j.contactAccountOf(id)
	if err != nil {
		return err
	}
	_, rs, err := s.api(ctx, []string{capCore, capContacts}, call("ContactCard/get", map[string]any{"accountId": acct, "ids": []string{raw}, "properties": []string{"media"}}, "g"))
	if err != nil {
		return err
	}
	cards, err := cardsOf(rs[0])
	if err != nil {
		return err
	}
	if len(cards) == 0 {
		return mail.ErrNotFound
	}
	var photos []entry
	for _, e := range orderedEntries(cards[0].obj("media")) {
		if strOf(e.obj["kind"]) == "photo" {
			photos = append(photos, e)
		}
	}
	p := newPatch(cards[0])
	fill(p, photos)
	patch := p.done()
	if len(patch) == 0 {
		return nil
	}
	ans, err := s.cardSet(ctx, acct, map[string]any{"update": map[string]any{raw: patch}})
	if err != nil {
		return err
	}
	if r, bad := ans.NotUpdated[raw]; bad {
		return cardRefusal(r)
	}
	return nil
}

var _ mail.ContactImages = (*Store)(nil)
