// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func solid(w, h int, c color.Color) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, c)
		}
	}
	return img
}

func pngOf(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// pngHeader is the start of a PNG that says its size and its pixels and has no image: what image.DecodeConfig reads, and no decoder can read.
func pngHeader(w, h int, depth, colorType byte) []byte {
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr, uint32(w))
	binary.BigEndian.PutUint32(ihdr[4:], uint32(h))
	ihdr[8], ihdr[9] = depth, colorType
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	_ = binary.Write(&b, binary.BigEndian, uint32(len(ihdr)))
	chunk := append([]byte("IHDR"), ihdr...)
	b.Write(chunk)
	_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	return b.Bytes()
}

// jpegTurned is a JPEG that says in its EXIF block (a TIFF, big-endian) that it is to be shown turned as orientation says.
func jpegTurned(t *testing.T, img image.Image, orientation uint16) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	tiff := []byte{'M', 'M', 0, 42, 0, 0, 0, 8, 0, 1, 0x01, 0x12, 0, 3, 0, 0, 0, 1, byte(orientation >> 8), byte(orientation), 0, 0, 0, 0, 0, 0}
	seg := append([]byte("Exif\x00\x00"), tiff...)
	out := []byte{0xff, 0xd8, 0xff, 0xe1, byte((len(seg) + 2) >> 8), byte(len(seg) + 2)}
	out = append(out, seg...)
	return append(out, b.Bytes()[2:]...)
}

// photoOf is the JPEG that a card carries as its photo, from its data: address.
func photoOf(t *testing.T, card map[string]any) image.Image {
	t.Helper()
	for _, m := range jobj(card["media"]) {
		if o := jobj(m); o["kind"] == "photo" {
			uri := jstr(o["uri"])
			head, data, _ := strings.Cut(uri, ",")
			if head != "data:image/jpeg;base64" || o["mediaType"] != "image/jpeg" {
				t.Fatalf("the photo: %q %v", head, o["mediaType"])
			}
			raw, err := base64.StdEncoding.DecodeString(data)
			if err != nil {
				t.Fatal(err)
			}
			if len(raw) > photoMaxBytes {
				t.Errorf("the photo is %d octets", len(raw))
			}
			img, err := jpeg.Decode(bytes.NewReader(raw))
			if err != nil {
				t.Fatal(err)
			}
			return img
		}
	}
	t.Fatalf("no photo in %v", card["media"])
	return nil
}

func near(c color.Color, r, g, b int) bool {
	cr, cg, cb, _ := c.RGBA()
	d := func(x uint32, y int) bool { return int(x>>8)-y < 40 && y-int(x>>8) < 40 }
	return d(cr, r) && d(cg, g) && d(cb, b)
}

func withPhotoCards(f *fakeCore) {
	withContacts(f)
	f.Cards = append(f.Cards,
		newCard("ph1", "uph1", []string{"bk-main"}, map[string]any{"name": cardName("Pho", "To"),
			"media": map[string]any{"m1": map[string]any{"kind": "logo", "uri": "https://example.org/logo.png"},
				"m2": map[string]any{"kind": "photo", "uri": "data:image/png;base64,AAAA", "mediaType": "image/png"}}}),
		newCard("ph2", "uph2", []string{"bk-main"}, map[string]any{"name": cardName("No", "Photo")}))
}

// The photo is the card's one media of kind photo, written as a data: address; the other media are not touched, and the patch is that
// media's address and type alone. A card without media gets the whole map. The image is reduced to 256 points, as the core does not.
func TestSetContactImage(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withPhotoCards(f)
	if err := s.SetContactImage(ctx, "ph1", bytes.NewReader(pngOf(t, solid(600, 300, color.NRGBA{200, 0, 0, 255})))); err != nil {
		t.Fatal(err)
	}
	if got := patchKeys(f); !slices.Equal(got, []string{"media/m2/mediaType", "media/m2/uri"}) {
		t.Errorf("the patch: %q", got)
	}
	card := cardOf(t, f, "ph1")
	sameJSON(t, "logo", jobj(card["media"])["m1"], map[string]any{"kind": "logo", "uri": "https://example.org/logo.png"})
	img := photoOf(t, card)
	if b := img.Bounds(); b.Dx() != 256 || b.Dy() != 128 || !near(img.At(100, 60), 200, 0, 0) {
		t.Errorf("the photo: %v %v", b, img.At(100, 60))
	}
	// It is read as what the card carries.
	blob, err := s.ContactPhoto(ctx, "ph1", "photo")
	if err != nil {
		t.Fatal(err)
	}
	if head, _ := io.ReadAll(blob.Body); blob.Type != "image/jpeg" || !bytes.HasPrefix(head, []byte{0xff, 0xd8}) {
		t.Errorf("read back: %s %q", blob.Type, head[:min(4, len(head))])
	}
	if err := s.SetContactImage(ctx, "ph2", bytes.NewReader(pngOf(t, solid(40, 40, color.NRGBA{0, 0, 200, 255})))); err != nil {
		t.Fatal(err)
	}
	if got := patchKeys(f); !slices.Equal(got, []string{"media"}) {
		t.Errorf("a card without media: %q", got)
	}
	if img := photoOf(t, cardOf(t, f, "ph2")); img.Bounds().Dx() != 40 { // an image that is small is not enlarged
		t.Errorf("the photo: %v", img.Bounds())
	}
}

// Only the media of kind photo are taken away.
func TestRemoveContactPhoto(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withPhotoCards(f)
	cardOf(t, f, "ph1")["media"].(map[string]any)["m3"] = map[string]any{"kind": "photo", "uri": "https://example.org/other.png"}
	if err := s.RemoveContactPhoto(ctx, "ph1"); err != nil {
		t.Fatal(err)
	}
	if got := patchKeys(f); !slices.Equal(got, []string{"media/m2", "media/m3"}) {
		t.Errorf("the patch: %q", got)
	}
	sameJSON(t, "media", cardOf(t, f, "ph1")["media"], map[string]any{"m1": map[string]any{"kind": "logo", "uri": "https://example.org/logo.png"}})
	sets := f.Called["ContactCard/set"]
	if err := s.RemoveContactPhoto(ctx, "ph2"); err != nil || f.Called["ContactCard/set"] != sets {
		t.Errorf("a card without a photo: %v", err)
	}
	if err := s.RemoveContactPhoto(ctx, "nope"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a card that is not there: %v", err)
	}
}

// A transparent image is shown on white; an animated GIF gives its first image; an image turned by its EXIF is turned.
func TestPhotoGroundFramesAndOrientation(t *testing.T) {
	ctx := context.Background()
	jpg, err := reducePhoto(ctx, bytes.NewReader(pngOf(t, solid(30, 30, color.NRGBA{255, 0, 0, 0}))))
	if err != nil {
		t.Fatal(err)
	}
	if img, _ := jpeg.Decode(bytes.NewReader(jpg)); !near(img.At(5, 5), 255, 255, 255) {
		t.Errorf("the ground: %v", img.At(5, 5))
	}
	pal := color.Palette{color.RGBA{255, 0, 0, 255}, color.RGBA{0, 0, 255, 255}}
	first, second := image.NewPaletted(image.Rect(0, 0, 20, 20), pal), image.NewPaletted(image.Rect(0, 0, 20, 20), pal)
	for i := range second.Pix {
		second.Pix[i] = 1
	}
	var g bytes.Buffer
	if err := gif.EncodeAll(&g, &gif.GIF{Image: []*image.Paletted{first, second}, Delay: []int{5, 5}}); err != nil {
		t.Fatal(err)
	}
	jpg, err = reducePhoto(ctx, &g)
	if err != nil {
		t.Fatal(err)
	}
	if img, _ := jpeg.Decode(bytes.NewReader(jpg)); !near(img.At(5, 5), 255, 0, 0) {
		t.Errorf("the first image of the animation: %v", img.At(5, 5))
	}
	// Left half red, right half blue, 300 by 100.
	two := image.NewNRGBA(image.Rect(0, 0, 300, 100))
	for y := range 100 {
		for x := range 300 {
			two.Set(x, y, map[bool]color.NRGBA{true: {255, 0, 0, 255}, false: {0, 0, 255, 255}}[x < 150])
		}
	}
	for _, c := range []struct {
		orientation   uint16
		w, h          int
		first, second [2]int // a point in the red half, a point in the blue one
	}{
		{1, 256, 85, [2]int{30, 40}, [2]int{220, 40}}, // as it is
		{2, 256, 85, [2]int{220, 40}, [2]int{30, 40}}, // mirrored: the red is on the right
		{3, 256, 85, [2]int{220, 40}, [2]int{30, 40}}, // upside down
		{6, 85, 256, [2]int{40, 30}, [2]int{40, 220}}, // a quarter turn clockwise: the red is up
		{8, 85, 256, [2]int{40, 220}, [2]int{40, 30}}, // a quarter turn the other way: the red is down
	} {
		jpg, err := reducePhoto(ctx, bytes.NewReader(jpegTurned(t, two, c.orientation)))
		if err != nil {
			t.Fatal(err)
		}
		img, _ := jpeg.Decode(bytes.NewReader(jpg))
		if b := img.Bounds(); b.Dx() != c.w || b.Dy() != c.h {
			t.Errorf("orientation %d: %v", c.orientation, b)
			continue
		}
		if !near(img.At(c.first[0], c.first[1]), 255, 0, 0) || !near(img.At(c.second[0], c.second[1]), 0, 0, 255) {
			t.Errorf("orientation %d: %v %v", c.orientation, img.At(c.first[0], c.first[1]), img.At(c.second[0], c.second[1]))
		}
	}
}

// What is not a PNG, a JPEG or a GIF is refused, whatever it is called; the size is read before anything is decoded (a header with no
// image is a PNG that no decoder reads, and is refused as too large, not as unreadable), within the points and the memory; a photo of
// 4032 by 3024 passes; the heaviest that is still read; and a photo still too heavy once reduced is refused.
func TestPhotoBounds(t *testing.T) {
	ctx := context.Background()
	for name, in := range map[string][]byte{"text": []byte("hello"), "svg": []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), "empty": nil,
		"cut": pngOf(t, solid(30, 30, color.NRGBA{0, 0, 0, 255}))[:60]} {
		if _, err := reducePhoto(ctx, bytes.NewReader(in)); !errors.Is(err, errPhotoKind) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, in := range map[string][]byte{
		"too wide": pngHeader(4097, 10, 8, 0),
		"too high": pngHeader(10, 4097, 8, 0),
	} {
		if _, err := reducePhoto(ctx, bytes.NewReader(in)); !errors.Is(err, errPhotoSize) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// What is heavy to decode without being large says so, and names no size: 16 bits a point, a progressive JPEG, and a file too big to read.
	for name, in := range map[string][]byte{"16 bits": pngHeader(4000, 4000, 16, 6), "16 bits, 4096": pngHeader(4096, 4096, 16, 6),
		"progressive": progressiveHeader(4032, 3024, 0x22)} {
		if _, err := reducePhoto(ctx, bytes.NewReader(in)); !errors.Is(err, errPhotoMemory) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A progressive JPEG keeps its coefficients: a few octets of header ask for hundreds of MiB.
	if _, err := reducePhoto(ctx, bytes.NewReader(progressiveHeader(4096, 4096, 0x11))); !errors.Is(err, errPhotoMemory) {
		t.Errorf("progressive 4096 x 4096: %v", err)
	}
	if _, err := reducePhoto(ctx, bytes.NewReader(progressiveHeader(1000, 1000, 0x22))); errors.Is(err, errPhotoSize) || errors.Is(err, errPhotoMemory) {
		t.Errorf("progressive 1000 x 1000 is refused as too large")
	}
	// Within the bounds the decoder is tried: this header has no image behind it.
	for name, in := range map[string][]byte{"4032 x 3024": pngHeader(4032, 3024, 8, 6), "4096 x 4096": pngHeader(4096, 4096, 8, 6)} {
		if _, err := reducePhoto(ctx, bytes.NewReader(in)); !errors.Is(err, errPhotoKind) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := reducePhoto(ctx, io.MultiReader(bytes.NewReader(pngOf(t, solid(10, 10, color.NRGBA{}))), strings.NewReader(strings.Repeat("x", photoMaxUpload)))); !errors.Is(err, errPhotoMemory) {
		t.Errorf("an upload too large: %v", err)
	}
	jpg, err := reducePhoto(ctx, bytes.NewReader(pngOf(t, solid(4032, 3024, color.NRGBA{10, 120, 10, 255}))))
	if err != nil {
		t.Fatalf("4032 x 3024: %v", err)
	}
	if img, _ := jpeg.Decode(bytes.NewReader(jpg)); img.Bounds().Dx() != 256 || img.Bounds().Dy() != 192 {
		t.Errorf("4032 x 3024 reduced to %v", img.Bounds())
	}
	was := photoMaxBytes
	photoMaxBytes = 100
	t.Cleanup(func() { photoMaxBytes = was })
	if _, err := reducePhoto(ctx, bytes.NewReader(pngOf(t, solid(300, 300, color.NRGBA{9, 99, 200, 255})))); !errors.Is(err, errPhotoHeavy) {
		t.Errorf("a photo too heavy: %v", err)
	}
}

// Images are decoded two at a time, for all the sessions: one that has to wait leaves when its request is given up.
func TestPhotoDecodingWaits(t *testing.T) {
	for range photoDecoders {
		decoding <- struct{}{}
	}
	defer func() {
		for range photoDecoders {
			<-decoding
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := reducePhoto(ctx, bytes.NewReader(pngOf(t, solid(10, 10, color.NRGBA{0, 0, 0, 255})))); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("waiting: %v", err)
	}
}

// A card that holds much text may pass the core's bound with a photo that passes the front's: the core says tooLarge, and the front says
// it in its own words, and the card stays as it was.
func TestPhotoCardTooLarge(t *testing.T) {
	s, f, ctx := loggedIn(t)
	withPhotoCards(f)
	cardOf(t, f, "ph2")["notes"] = map[string]any{"n": map[string]any{"note": strings.Repeat("x", 128<<10-600)}}
	before := deepCopy(cardOf(t, f, "ph2"))
	err := s.SetContactImage(ctx, "ph2", bytes.NewReader(pngOf(t, solid(300, 200, color.NRGBA{200, 10, 10, 255}))))
	if !errors.Is(err, errCardTooLarge) {
		t.Fatalf("a card too large: %v", err)
	}
	sameJSON(t, "the card", cardOf(t, f, "ph2"), before)
}

// progressiveHeader is the start of a progressive JPEG of three components with this sampling, with no image: what DecodeConfig reads.
func progressiveHeader(w, h int, sampling byte) []byte {
	out := []byte{0xff, 0xd8, 0xff, 0xe0, 0, 16, 'J', 'F', 'I', 'F', 0, 1, 1, 0, 0, 1, 0, 1, 0, 0}
	sof := []byte{0xff, 0xc2, 0, 17, 8, byte(h >> 8), byte(h), byte(w >> 8), byte(w), 3, 1, sampling, 0, 2, 0x11, 0, 3, 0x11, 0}
	return append(out, sof...)
}
