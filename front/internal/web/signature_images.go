// SPDX-License-Identifier: AGPL-3.0-or-later
package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	_ "image/gif" // image.DecodeConfig reads the three formats a signature takes
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/microcosm-cc/bluemonday"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Images of a signature, kept as Classic keeps them (ZmSignaturesPage, ZmHtmlEditor._imageUploaded):
// a file of the briefcase, which the signature names by its path, <img dfsrc="doc:Briefcase/logo.png">,
// without an address of its own. A signature made in either client thus works in the other.
//
// The front shows such an image from a path of its own (docImageLink), the only one the composer's
// frame may load besides data:. It never sends it by an address, a data: or a path of the briefcase:
// the image goes in the message itself, a part of a multipart/related beside the HTML, called by
// cid: (RFC 2387, RFC 2392). Not the way Classic sends it, <attach><doc path>, which Zimbra writes
// as an attachment (ParseMimeMessage.attachDocument): the front reads the file and sends it as an
// upload, which Zimbra writes inline, with its file name, in base64 (attachUpload), under the type
// the front read from its bytes. Each image of the message the same way, an image put in as data:
// included: a signature written before, or HTML pasted with its images.

const (
	// maxSignatureImage bounds an image put in a signature: it goes with each message.
	maxSignatureImage = 256 << 10
	// maxImageSent bounds what is read of an image of the briefcase to send it: one a signature of
	// Classic, which has no bound, may name.
	maxImageSent = 2 << 20
	// folderSignatureImages is where an image goes, as in Classic: the briefcase's root.
	folderSignatureImages = mail.FolderFiles
	// pathFiles is the briefcase's path from the root, in Classic's doc: addresses.
	pathFiles = "Briefcase"
)

// docSource is a doc: address as a signature keeps it.
var docSource = regexp.MustCompile(`^doc:[^\x00-\x1f"'<>\\]{1,500}$`)

// signaturePolicy is the policy of the account's signatures: remote images allowed, as the account
// writes them, and Classic's doc: addresses.
func signaturePolicy() *bluemonday.Policy {
	p := basePolicy(true, allowedStyles)
	p.AllowAttrs("dfsrc").Matching(docSource).OnElements("img")
	return p
}

// prepareSignatureImage is where an image put in a signature is made ready before it goes to the
// briefcase. Today it comes out as it went in; the re-encoding engine, once there is one, takes this
// place.
var prepareSignatureImage = func(body []byte, kind string) ([]byte, string, error) {
	return body, kind, nil
}

// docImageLink is the front's address of an image of the briefcase, by its path. Under /enligne/,
// the composer's frame may load it (zonePolicy).
func (s *Server) docImageLink(docPath string) string {
	parts := strings.Split(docPath, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return s.prefix + "/enligne/doc/f/" + strings.Join(parts, "/")
}

// docImage serves an image of the briefcase, for the signature editor and the composer: a PNG, JPEG
// or GIF told by its bytes, nothing else, so that no file of the briefcase is served as a page.
func (s *Server) docImage(w http.ResponseWriter, r *http.Request) {
	body, kind, _, err := s.readDocImage(r.Context(), r.PathValue("path"))
	if err != nil {
		if errors.Is(err, errNotImage) {
			http.NotFound(w, r)
			return
		}
		s.failure(w, r, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", kind)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, no-store")
	_, _ = w.Write(body)
}

var errNotImage = errors.New("not a PNG, JPEG or GIF image")

// readDocImage reads an image of the briefcase by its path, with its type and its name.
func (s *Server) readDocImage(ctx context.Context, docPath string) ([]byte, string, string, error) {
	f, err := s.store.FileAt(ctx, docPath)
	if err != nil {
		return nil, "", "", err
	}
	blob, err := s.store.ReadFile(ctx, f.ID, 0)
	if err != nil {
		return nil, "", "", err
	}
	defer blob.Body.Close()
	body, err := io.ReadAll(io.LimitReader(blob.Body, maxImageSent+1))
	if err != nil {
		return nil, "", "", err
	}
	kind, ok := photoType(body[:min(len(body), sniffLen)])
	if !ok || len(body) > maxImageSent {
		return nil, "", "", errNotImage
	}
	return body, kind, f.Name, nil
}

// SignatureImage is what the editor receives of an image put in a signature.
type SignatureImage struct {
	Doc    string `json:"doc"` // the doc: address the signature keeps
	Src    string `json:"src"` // where the editor shows it from
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Alt    string `json:"alt"`
}

// uploadSignatureImage puts an image sent by the signature editor in the briefcase, as Classic's
// « Insérer une image » does: a PNG, JPEG or GIF told by its bytes, 256 KB at most, under its name,
// made free if taken. The body is the image itself.
func (s *Server) uploadSignatureImage(w http.ResponseWriter, r *http.Request) {
	if !verifyCSRF(r) {
		http.Error(w, lang(r).T("CSRF token missing or invalid"), http.StatusForbidden)
		return
	}
	name, err := uploadName(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// The body is the image itself, as reglages.js sends the file: the bound is on the image alone.
	if r.ContentLength > maxSignatureImage {
		s.tooHeavy(w, r, r.ContentLength)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxSignatureImage))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		s.tooHeavy(w, r, r.ContentLength)
		return
	case err != nil:
		http.Error(w, lang(r).T("incomplete image"), http.StatusBadRequest)
		return
	}
	kind, ok := photoType(body[:min(len(body), sniffLen)])
	if !ok {
		http.Error(w, lang(r).T("A PNG, JPEG or GIF image."), http.StatusUnsupportedMediaType)
		return
	}
	if body, kind, err = prepareSignatureImage(body, kind); err != nil {
		http.Error(w, lang(r).T("This image could not be prepared."), http.StatusUnprocessableEntity)
		return
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(body))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		http.Error(w, lang(r).T("This image is unreadable."), http.StatusUnsupportedMediaType)
		return
	}
	ctx := r.Context()
	name, err = s.freeFileName(ctx, folderSignatureImages, imageFileName(name, kind))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	aid, err := s.store.Upload(ctx, name, kind, bytes.NewReader(body))
	if err == nil {
		_, err = s.store.SaveFile(ctx, folderSignatureImages, aid, name)
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	doc := pathFiles + "/" + name
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(SignatureImage{Doc: "doc:" + doc, Src: s.docImageLink(doc), Width: cfg.Width, Height: cfg.Height,
		Alt: strings.TrimSuffix(name, path.Ext(name))})
}

// tooHeavy refuses an image above maxSignatureImage, with its size when the request gave it, and says
// so in the journal: the editor refuses it before sending, but a refusal the account missed is found
// there.
func (s *Server) tooHeavy(w http.ResponseWriter, r *http.Request, size int64) {
	l := lang(r)
	said := l.Tf("Image too heavy: %s at most", weightSaid(l, maxSignatureImage))
	var got any = "beyond, size not given"
	if size > maxSignatureImage {
		said += " " + l.Tf("(yours: %s)", weightSaid(l, size))
		got = size
	}
	s.log.Info("signature image refused: too heavy", "bytes", got, "ceiling", int64(maxSignatureImage))
	http.Error(w, said+".", http.StatusRequestEntityTooLarge)
}

// weightSaid is a size as the signature editor says it: in KB, rounded up, below a megabyte, so that
// an image over the bound never reads as the bound itself; in MB with one decimal above. reglages.js
// says it the same way.
func weightSaid(l *i18n.Lang, n int64) string {
	if n < 1<<20 {
		return l.KB((n + 1023) >> 10)
	}
	return l.MB(l.Decimal(float64(n) / (1 << 20)))
}

// withoutEmptyImages takes away the images of sanitized signature HTML that have nothing left to
// show, neither an address nor a doc: one: a picture pasted from a document, whose file: address the
// policy dropped, would otherwise stay as an empty frame in each message.
func withoutEmptyImages(propre string) string {
	if !strings.Contains(propre, "<img") {
		return propre
	}
	body := parseBody(propre)
	if body == nil {
		return propre
	}
	removed := false
	for _, img := range allOf(body, atom.Img) {
		if strings.TrimSpace(attr(img, "src")) == "" && strings.TrimSpace(attr(img, "dfsrc")) == "" {
			img.Parent.RemoveChild(img)
			removed = true
		}
	}
	if !removed {
		return propre
	}
	out, err := renderChildren(body)
	if err != nil {
		return propre
	}
	return out
}

// imageFileName is the name an image goes to the briefcase under: the one it came with, without a
// path, with the extension of its type.
func imageFileName(name, kind string) string {
	name = strings.TrimSpace(name[strings.LastIndexAny(name, `/\`)+1:])
	base := strings.TrimSpace(strings.TrimSuffix(name, path.Ext(name)))
	if base == "" {
		base = "signature"
	}
	return mail.NameItem(base + photoTypes[kind])
}

// freeFileName is name, or « name (2) », « name (3) »… when a file of the folder already has it.
func (s *Server) freeFileName(ctx context.Context, folder, name string) (string, error) {
	ext := path.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 1; i <= 50; i++ {
		candidate := name
		if i > 1 {
			candidate = base + " (" + strconv.Itoa(i) + ")" + ext
		}
		_, err := s.store.FileNamed(ctx, folder, candidate)
		if errors.Is(err, mail.ErrNotFound) {
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", mail.ErrExistsAlready
}

// shownImages gives the doc: images of sanitized signature HTML the front's address to be shown
// from, keeping the doc: one beside it.
func (s *Server) shownImages(propre string) string {
	if !strings.Contains(propre, "dfsrc=") {
		return propre
	}
	body := parseBody(propre)
	if body == nil {
		return propre
	}
	for _, img := range allOf(body, atom.Img) {
		if doc, ok := strings.CutPrefix(attr(img, "dfsrc"), "doc:"); ok {
			img.Attr = append(withoutAttr(img.Attr, "src"), html.Attribute{Key: "src", Val: s.docImageLink(doc)})
		}
	}
	out, err := renderChildren(body)
	if err != nil {
		return propre
	}
	return out
}

// allOf lists the elements of a kind under n, in the order of the document.
func allOf(n *html.Node, kind atom.Atom) []*html.Node {
	var out []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.DataAtom == kind {
			out = append(out, n)
		}
		for e := n.FirstChild; e != nil; e = e.NextSibling {
			walk(e)
		}
	}
	walk(n)
	return out
}

// dataImage is an image written in a data: address, as the sanitizer lets it pass.
var dataImage = regexp.MustCompile(`^(?i)data:image/(png|gif|jpe?g|webp);base64,`)

// imagesInMessage puts in the message itself the images that the body being sent calls by the
// briefcase (doc:, or the front's address of it) or by a data: address: each is read, checked by
// its bytes, uploaded, and called by a new Content-ID. An image that cannot be read goes out of the
// body, as Classic's optional doc does. The images get the width and height they are drawn at, if
// they do not say it, and those of the briefcase an alt, their file's name: a client that blocks
// images keeps the layout, and says what is missing. domain is the account's, the right side of
// the Content-IDs.
func (s *Server) imagesInMessage(ctx context.Context, source, domain string) (string, []mail.InlineUpload) {
	shown := s.prefix + "/enligne/doc/f/"
	if !strings.Contains(source, shown) && !strings.Contains(source, "dfsrc=") && !strings.Contains(strings.ToLower(source), "data:image/") {
		return source, nil
	}
	body := parseBody(source)
	if body == nil {
		return source, nil
	}
	var out []mail.InlineUpload
	changed := false
	for _, img := range allOf(body, atom.Img) {
		src := attr(img, "src")
		var raw []byte
		var kind, name string
		var err error
		switch {
		case strings.HasPrefix(attr(img, "dfsrc"), "doc:"), strings.HasPrefix(src, shown):
			docPath := strings.TrimPrefix(attr(img, "dfsrc"), "doc:")
			if docPath == "" {
				docPath, err = url.PathUnescape(strings.TrimPrefix(src, shown))
			}
			if err == nil {
				raw, kind, name, err = s.readDocImage(ctx, docPath)
			}
			if err == nil && attr(img, "alt") == "" {
				img.Attr = append(withoutAttr(img.Attr, "alt"), html.Attribute{Key: "alt", Val: strings.TrimSuffix(name, path.Ext(name))})
			}
		case dataImage.MatchString(src):
			raw, err = base64.StdEncoding.DecodeString(strings.TrimSpace(src[strings.IndexByte(src, ',')+1:]))
			if err == nil {
				var ok bool
				if kind, ok = sentType(raw); !ok {
					err = errNotImage
				}
			}
			name = "image" + extensionOf(kind)
		default:
			continue
		}
		changed = true
		var aid string
		if err == nil {
			aid, err = s.store.Upload(ctx, name, kind, bytes.NewReader(raw))
		}
		if err != nil {
			s.log.Info("message image left aside", "err", err)
			img.Parent.RemoveChild(img)
			continue
		}
		sized(img, raw)
		cid := newContentID(domain)
		img.Attr = append(withoutAttr(withoutAttr(img.Attr, "src"), "dfsrc"), html.Attribute{Key: "src", Val: "cid:" + cid})
		out = append(out, mail.InlineUpload{Upload: aid, CID: cid})
	}
	if !changed {
		return source, nil
	}
	rendered, err := renderChildren(body)
	if err != nil {
		return source, nil
	}
	return rendered, out
}

// sentType tells an image of a data: address by its bytes: the signature's formats, and WebP, which
// the composer takes.
func sentType(raw []byte) (string, bool) {
	kind, ok := photoType(raw[:min(len(raw), sniffLen)])
	if !ok && http.DetectContentType(raw[:min(len(raw), sniffLen)]) == "image/webp" {
		return "image/webp", true
	}
	return kind, ok
}

func extensionOf(kind string) string {
	if e, ok := photoTypes[kind]; ok {
		return e
	}
	return ".webp"
}

// sized gives an image the width and height it is drawn at, when neither its attributes nor its
// style say them.
func sized(img *html.Node, raw []byte) {
	style := declarations(attr(img, "style"))
	if attr(img, "width") != "" || attr(img, "height") != "" || style["width"] != "" || style["height"] != "" {
		return
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return
	}
	img.Attr = append(img.Attr, html.Attribute{Key: "width", Val: strconv.Itoa(cfg.Width)}, html.Attribute{Key: "height", Val: strconv.Itoa(cfg.Height)})
}

// newContentID makes a Content-ID unique in the world (RFC 2392): twelve random bytes, at the
// account's domain; nothing of the file's name.
func newContentID(domain string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	if domain == "" || !hostSafe.MatchString(domain) {
		domain = "fluid-ng"
	}
	return hex.EncodeToString(b) + "@" + strings.ToLower(domain)
}
