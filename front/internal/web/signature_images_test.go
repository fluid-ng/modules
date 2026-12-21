// SPDX-License-Identifier: AGPL-3.0-or-later
package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// recording keeps what the front uploads and sends.
type recording struct {
	*demo.Store
	uploads map[string]uploaded // by upload identifier
	sent    *mail.Compose
}

type uploaded struct {
	name, kind string
	body       []byte
}

func newRecording() *recording {
	return &recording{Store: demo.New(time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)), uploads: map[string]uploaded{}}
}

func (s *recording) Upload(ctx context.Context, name, kind string, body io.Reader) (string, error) {
	b, _ := io.ReadAll(body)
	aid, err := s.Store.Upload(ctx, name, kind, bytes.NewReader(b))
	s.uploads[aid] = uploaded{name, kind, b}
	return aid, err
}

func (s *recording) Send(ctx context.Context, r *mail.Compose) error {
	c := *r
	s.sent = &c
	return s.Store.Send(ctx, r)
}

// imageOf encodes an image of w×h in a format: png, jpeg or gif.
func imageOf(t *testing.T, format string, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	var err error
	switch format {
	case "png":
		err = png.Encode(&b, m)
	case "jpeg":
		err = jpeg.Encode(&b, m, nil)
	case "gif":
		err = gif.Encode(&b, m, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// putImage sends an image to the signature editor's route, as reglages.js does.
func putImage(t *testing.T, h http.Handler, name string, body []byte) (*http.Response, SignatureImage) {
	t.Helper()
	res, out := uploadTest(t, h, "/ng/reglages/signatures/image", string(body), headerFileName, url.PathEscape(name))
	var got SignatureImage
	if res.StatusCode == http.StatusOK {
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("%s : %v", out, err)
		}
	}
	return res, got
}

// An image put in a signature goes to the briefcase's root, as in Classic: a PNG, JPEG or GIF told by
// its bytes, 256 KB at most, under its name, made free if taken; the editor gets its doc: address,
// where to show it from, its size and an alt.
func TestSignatureImageUpload(t *testing.T) {
	st := newRecording()
	h := serverWith(t, st)
	res, got := putImage(t, h, "Logo essai.png", imageOf(t, "png", 120, 40))
	if res.StatusCode != http.StatusOK || got.Doc != "doc:Briefcase/Logo essai.png" || got.Src != "/ng/enligne/doc/f/Briefcase/Logo%20essai.png" ||
		got.Width != 120 || got.Height != 40 || got.Alt != "Logo essai" {
		t.Fatalf("%d %+v", res.StatusCode, got)
	}
	if f, err := st.FileAt(t.Context(), "Briefcase/Logo essai.png"); err != nil || f.FolderID != mail.FolderFiles || f.Type != "image/png" {
		t.Errorf("rangée dans Fichiers : %+v %v", f, err)
	}
	if _, again := putImage(t, h, "Logo essai.png", imageOf(t, "png", 10, 10)); again.Doc != "doc:Briefcase/Logo essai (2).png" {
		t.Errorf("nom pris : %+v", again)
	}
	// Its name follows its bytes: a JPEG sent as .png is a .jpg, a path is dropped.
	if _, j := putImage(t, h, `C:\Images\photo.png`, imageOf(t, "jpeg", 8, 8)); j.Doc != "doc:Briefcase/photo.jpg" {
		t.Errorf("jpeg : %+v", j)
	}
	if _, g := putImage(t, h, "", imageOf(t, "gif", 8, 8)); g.Doc != "doc:Briefcase/signature.gif" {
		t.Errorf("gif sans nom : %+v", g)
	}
	// A name the server would refuse is made one it takes.
	if _, q := putImage(t, h, `Logo "v2": final.png`, imageOf(t, "png", 8, 8)); q.Doc != "doc:Briefcase/Logo 'v2' - final.png" {
		t.Errorf("nom refusé par le serveur : %+v", q)
	}
	for _, c := range []struct {
		name string
		body []byte
		code int
	}{
		{"logo.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), http.StatusUnsupportedMediaType},
		{"logo.webp", []byte("RIFF\x24\x00\x00\x00WEBPVP8 \x18\x00\x00\x00"), http.StatusUnsupportedMediaType},
		{"page.png", []byte("<html><body>x</body></html>"), http.StatusUnsupportedMediaType},
		{"tronquee.png", imageOf(t, "png", 8, 8)[:30], http.StatusUnsupportedMediaType},
		{"grande.png", append(imageOf(t, "png", 8, 8), make([]byte, kb256)...), http.StatusRequestEntityTooLarge},
	} {
		if res, _ := putImage(t, h, c.name, c.body); res.StatusCode != c.code {
			t.Errorf("%s : %d, %d attendu", c.name, res.StatusCode, c.code)
		}
	}
	if _, said := uploadTest(t, h, "/ng/reglages/signatures/image", `<svg xmlns="http://www.w3.org/2000/svg"/>`, headerFileName, "logo.svg"); !strings.Contains(said, "Une image PNG, JPEG ou GIF.") {
		t.Errorf("le refus d'un SVG dit pourquoi : %q", said)
	}
	if _, err := st.FileAt(t.Context(), "Briefcase/logo.svg"); err == nil {
		t.Error("un refus a écrit")
	}
	// Exactly 256 KB passes.
	exact := imageOf(t, "png", 8, 8)
	exact = append(exact, make([]byte, kb256-len(exact))...)
	if res, _ := putImage(t, h, "juste.png", exact); res.StatusCode != http.StatusOK {
		t.Errorf("256 Ko tout juste : %d", res.StatusCode)
	}
	r, _ := http.NewRequest(http.MethodPost, "/ng/reglages/signatures/image", bytes.NewReader(imageOf(t, "png", 8, 8)))
	if res := serve(h, r); res.StatusCode != http.StatusForbidden {
		t.Errorf("sans jeton CSRF : %d", res.StatusCode)
	}
}

// kb256 is the bound the signature images were asked with: 256 KB.
const kb256 = 256 << 10

// An image above the bound: the editor says the bound before one is chosen; refused, the answer says
// the bound and its size, nothing is uploaded nor filed, and the journal keeps the size received. The
// bound is on the image alone: the body is the file itself.
func TestSignatureImageTooHeavy(t *testing.T) {
	st := newRecording()
	var logs bytes.Buffer
	s, err := New(st, "/ng", slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	_, page := get(t, h, "/ng/reglages/signatures/modifier", nil)
	for _, want := range []string{`data-max="262144"`, `<p class="secondaire" data-sig-aide hidden>Image : PNG, JPEG ou GIF, 256 Ko au plus,`,
		`<p class="erreur" role="alert" data-sig-erreur hidden></p>`, `title="Image : PNG, JPEG ou GIF, 256 Ko au plus"`} {
		if !strings.Contains(page, want) {
			t.Errorf("éditeur : manque %s", want)
		}
	}
	heavy := append(imageOf(t, "png", 8, 8), make([]byte, 1258291-len(imageOf(t, "png", 8, 8)))...)
	res, said := uploadTest(t, h, "/ng/reglages/signatures/image", string(heavy), headerFileName, "lourde.png")
	if res.StatusCode != http.StatusRequestEntityTooLarge || said != "Image trop lourde : 256 Ko au plus (la vôtre : 1,2 Mo).\n" {
		t.Errorf("refus : %d %q", res.StatusCode, said)
	}
	if !strings.Contains(logs.String(), `level=INFO msg="signature image refused: too heavy" bytes=1258291 ceiling=262144`) {
		t.Errorf("journal : %s", logs.String())
	}
	// Sent without its length: read up to the bound, refused all the same.
	r := httptest.NewRequest(http.MethodPost, "/ng/reglages/signatures/image", io.MultiReader(bytes.NewReader(heavy)))
	r.ContentLength = -1
	r.Header.Set(headerFileName, "lourde.png")
	r.Header.Set("Content-Type", "image/png")
	r.Header.Set("X-CSRF-Token", tokenTest)
	r.Header.Set("X-Front", "1")
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusRequestEntityTooLarge || w.Body.String() != "Image trop lourde : 256 Ko au plus.\n" ||
		!strings.Contains(logs.String(), `bytes="beyond, size not given"`) {
		t.Errorf("sans longueur : %d %q ; %s", w.Code, w.Body.String(), logs.String())
	}
	if _, err := st.FileAt(t.Context(), "Briefcase/lourde.png"); err == nil || len(st.uploads) != 0 {
		t.Errorf("un refus a écrit : %v, %d dépôts", err, len(st.uploads))
	}
	// Its length said above the bound, it is refused before a byte of it is read.
	read := &countingReader{r: bytes.NewReader(heavy)}
	r = httptest.NewRequest(http.MethodPost, "/ng/reglages/signatures/image", read)
	r.ContentLength = int64(len(heavy))
	r.Header.Set(headerFileName, "lourde.png")
	r.Header.Set("X-CSRF-Token", tokenTest)
	r.Header.Set("X-Front", "1")
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusRequestEntityTooLarge || read.n != 0 {
		t.Errorf("refusée sur sa longueur : %d, %d octets lus", w.Code, read.n)
	}
	// One byte over: it does not read as the bound itself.
	over := append(imageOf(t, "png", 8, 8), make([]byte, kb256+1-len(imageOf(t, "png", 8, 8)))...)
	if _, said := uploadTest(t, h, "/ng/reglages/signatures/image", string(over), headerFileName, "juste.png"); said != "Image trop lourde : 256 Ko au plus (la vôtre : 257 Ko).\n" {
		t.Errorf("un octet de trop : %q", said)
	}
}

// countingReader counts what is read of a body.
type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func TestWeightSaid(t *testing.T) {
	for n, want := range map[int64]string{1: "1 Ko", 1024: "1 Ko", 1025: "2 Ko", kb256: "256 Ko", kb256 + 1: "257 Ko", 1 << 20: "1,0 Mo", 1258291: "1,2 Mo", 5 << 20: "5,0 Mo"} {
		if got := weightSaid(french, n); got != want {
			t.Errorf("%d : %q, %q attendu", n, got, want)
		}
	}
}

// An image with nothing left to show, neither an address nor a doc: one (a picture pasted from a
// document, whose file: address the policy drops), is not kept in the signature; the others are.
func TestSignatureWithoutEmptyImages(t *testing.T) {
	st := newRecording()
	h := serverWith(t, st)
	edited := `<div>Camille Bernard</div><img src="file:///C:/Images/logo.png" width="120" height="40"><img width="10" height="10" alt="">` +
		`<img dfsrc="doc:Briefcase/logo.png" width="120" height="40" alt="logo"><img src="https://exemple.fr/logo.png" alt="distant">`
	res, _ := submit(t, h, http.MethodPost, "/ng/reglages/signatures", map[string]string{cookieCSRF: tokenTest},
		url.Values{"csrf": {tokenTest}, "id": {"sig-principale"}, "nom": {"Principale"}, "html": {edited}}, nil)
	l, _ := st.Signatures(t.Context())
	if res.StatusCode != http.StatusSeeOther || len(l) == 0 || strings.Count(l[0].HTML, "<img") != 2 || !strings.Contains(l[0].HTML, `dfsrc="doc:Briefcase/logo.png"`) ||
		!strings.Contains(l[0].HTML, `src="https://exemple.fr/logo.png"`) || !strings.Contains(l[0].HTML, "Camille Bernard") {
		t.Errorf("%d : %+v", res.StatusCode, l)
	}
	if same := `<p>Sans image</p>`; withoutEmptyImages(same) != same {
		t.Error("sans image, rien ne change")
	}
}

// serve runs one request.
func serve(h http.Handler, r *http.Request) *http.Response {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Result()
}

// The front shows an image of the briefcase only as an image, told by its bytes, never as a page.
func TestDocImageServed(t *testing.T) {
	st := newRecording()
	h := serverWith(t, st)
	putImage(t, h, "logo.png", imageOf(t, "png", 12, 12))
	res, body := get(t, h, "/ng/enligne/doc/f/Briefcase/logo.png", nil)
	hd := res.Header
	if res.StatusCode != http.StatusOK || hd.Get("Content-Type") != "image/png" || hd.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(hd.Get("Content-Security-Policy"), "sandbox") || hd.Get("Cache-Control") != "private, no-store" || body != string(imageOf(t, "png", 12, 12)) {
		t.Errorf("%d %v", res.StatusCode, hd)
	}
	aid, _ := st.Store.Upload(t.Context(), "page.html", "text/html", strings.NewReader("<script>alert(1)</script>"))
	if _, err := st.SaveFile(t.Context(), mail.FolderFiles, aid, "page.png"); err != nil {
		t.Fatal(err)
	}
	big := append(imageOf(t, "png", 8, 8), make([]byte, maxImageSent)...)
	aid, _ = st.Store.Upload(t.Context(), "grand.png", "image/png", bytes.NewReader(big))
	if _, err := st.SaveFile(t.Context(), mail.FolderFiles, aid, "grand.png"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"Briefcase/page.png", "Briefcase/absent.png", "Inbox/logo.png", "Briefcase/grand.png"} {
		if res, _ := get(t, h, "/ng/enligne/doc/f/"+p, nil); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s : %d", p, res.StatusCode)
		}
	}
}

// Saved, the signature names its image as Classic does: doc: and no address; its size and alt stay.
// One made by Classic, without src, is shown in the editor and the composer from the front.
func TestSignatureKeepsDoc(t *testing.T) {
	st := newRecording()
	h := serverWith(t, st)
	_, got := putImage(t, h, "logo.png", imageOf(t, "png", 120, 40))
	edited := `<div>Camille Bernard</div><div><img src="` + got.Src + `" dfsrc="` + got.Doc + `" width="120" height="40" alt="logo"></div>`
	res, _ := submit(t, h, http.MethodPost, "/ng/reglages/signatures", map[string]string{cookieCSRF: tokenTest},
		url.Values{"csrf": {tokenTest}, "id": {"sig-principale"}, "nom": {"Principale"}, "html": {edited}}, nil)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("enregistrement : %d", res.StatusCode)
	}
	l, _ := st.Signatures(t.Context())
	if !strings.Contains(l[0].HTML, `<img dfsrc="doc:Briefcase/logo.png" width="120" height="40" alt="logo">`) || strings.Contains(l[0].HTML, "/enligne/") {
		t.Errorf("gardée : %s", l[0].HTML)
	}
	_, page := get(t, h, "/ng/reglages/signatures/modifier?id=sig-principale", nil)
	if !strings.Contains(page, `src="/ng/enligne/doc/f/Briefcase/logo.png"`) || !strings.Contains(page, `data-commande="image"`) {
		t.Errorf("éditeur : %.3000s", page[strings.Index(page, "sig-outils"):])
	}
	// As Classic writes it: dfsrc alone.
	if err := st.SaveSignature(t.Context(), mail.Signature{ID: "sig-principale", Name: "Principale", HTML: `<p>Camille</p><img dfsrc="doc:Briefcase/logo.png">`}); err != nil {
		t.Fatal(err)
	}
	_, body := get(t, h, "/ng/nouveau", map[string]string{"HX-Request": "true"})
	if !strings.Contains(body, `dfsrc="doc:Briefcase/logo.png" src="/ng/enligne/doc/f/Briefcase/logo.png"`) || !strings.Contains(body, `data-domaine="exemple.fr"`) {
		t.Errorf("rédaction : %s", body[max(0, strings.Index(body, "data-signature")-50):][:600])
	}
}

var cidOfAccount = regexp.MustCompile(`^[0-9a-f]{24}@exemple\.fr$`)

// Sent, the image goes in the message itself: an upload under its file name and the type read from
// its bytes, called by a new Content-ID at the account's domain; the HTML calls it by cid: alone,
// with its size and alt; the text version has the alt in the signature. A data: image goes the same
// way; one whose file is gone leaves the body.
func TestSignatureImageSent(t *testing.T) {
	st := newRecording()
	h := serverWith(t, st)
	_, got := putImage(t, h, "logo.png", imageOf(t, "png", 120, 40))
	data := "data:image/gif;base64," + base64.StdEncoding.EncodeToString(imageOf(t, "gif", 6, 3))
	body := `<p>Bonjour,</p><div class="signature"><div>Camille</div><img src="` + got.Src + `" dfsrc="` + got.Doc + `" alt="">` +
		`<img src="` + data + `" alt=""><img src="/ng/enligne/doc/f/Briefcase/parti.png" dfsrc="doc:Briefcase/parti.png" alt="parti"></div>`
	res, out := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Signature"}, "corps": {body}})
	if res.StatusCode != http.StatusNoContent || st.sent == nil {
		t.Fatalf("envoi : %d %s", res.StatusCode, out)
	}
	sent := st.sent
	if len(sent.Images) != 2 {
		t.Fatalf("images : %+v — %s", sent.Images, sent.HTML)
	}
	logo, gifUp := st.uploads[sent.Images[0].Upload], st.uploads[sent.Images[1].Upload]
	if logo.name != "logo.png" || logo.kind != "image/png" || gifUp.name != "image.gif" || gifUp.kind != "image/gif" {
		t.Errorf("dépôts : %s %s, %s %s", logo.name, logo.kind, gifUp.name, gifUp.kind)
	}
	for _, i := range sent.Images {
		if !cidOfAccount.MatchString(i.CID) || !strings.Contains(sent.HTML, `src="cid:`+i.CID+`"`) {
			t.Errorf("Content-ID %q dans %s", i.CID, sent.HTML)
		}
	}
	if sent.Images[0].CID == sent.Images[1].CID {
		t.Error("deux images, un seul Content-ID")
	}
	for _, gone := range []string{"/enligne/", "dfsrc", "data:", "Briefcase", "parti"} {
		if strings.Contains(sent.HTML, gone) {
			t.Errorf("%q reste dans le HTML envoyé : %s", gone, sent.HTML)
		}
	}
	if !strings.Contains(sent.HTML, `alt="logo" width="120" height="40"`) || !strings.Contains(sent.HTML, `width="6" height="3"`) {
		t.Errorf("taille et alt : %s", sent.HTML)
	}
	if !strings.Contains(sent.Text, "-- \nCamille") || strings.Contains(sent.Text, "logo") { // the image leaves nothing in the text, not even its alt
		t.Errorf("texte : %q", sent.Text)
	}
	// An image that says its width keeps it, and gets no height it did not have.
	res, _ = sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Petit logo"},
		"corps": {`<div class="signature"><img src="` + got.Src + `" dfsrc="` + got.Doc + `" width="60" alt="logo"></div>`}})
	if res.StatusCode != http.StatusNoContent || !strings.Contains(st.sent.HTML, `width="60"`) || strings.Contains(st.sent.HTML, "height=") || strings.Contains(st.sent.HTML, `width="120"`) {
		t.Errorf("largeur donnée : %s", st.sent.HTML)
	}
	// A data: image alone in the body, outside the signature: it goes the same way, and its alt
	// stays out of the text.
	png := "data:image/png;base64," + base64.StdEncoding.EncodeToString(imageOf(t, "png", 5, 5))
	res, out = sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Photo"},
		"corps": {`<p>Ci-dessous :</p><p><img src="` + png + `" alt="photo"></p>`}})
	if res.StatusCode != http.StatusNoContent || len(st.sent.Images) != 1 || strings.Contains(st.sent.HTML, "data:") || strings.Contains(st.sent.Text, "photo") ||
		st.uploads[st.sent.Images[0].Upload].kind != "image/png" {
		t.Errorf("data: seule : %d %s %+v %q", res.StatusCode, out, st.sent.Images, st.sent.Text)
	}
}

// A reply to a message signed with an image: the quotation leaves its signature and its image, the
// reply carries its own, one image.
func TestReplyToSignedMessage(t *testing.T) {
	st := newRecording()
	h := serverWith(t, st)
	_, got := putImage(t, h, "logo.png", imageOf(t, "png", 120, 40))
	if err := st.SaveSignature(t.Context(), mail.Signature{ID: "sig-principale", Name: "Principale", HTML: `<div>Camille</div><img dfsrc="` + got.Doc + `" width="120" height="40" alt="logo">`}); err != nil {
		t.Fatal(err)
	}
	conv, msg, _ := st.AddMessageHTML(`<p>Pouvez-vous confirmer ?</p><div class="signature"><div>Julien</div><img src="cid:logo-julien@exemple.fr" alt="Julien"></div>`)
	_, page := get(t, h, "/ng/nouveau?type=r&m="+msg, map[string]string{"HX-Request": "true"})
	if strings.Contains(page, "logo-julien") || !strings.Contains(page, "Pouvez-vous confirmer") || !strings.Contains(page, `src="/ng/enligne/doc/f/Briefcase/logo.png"`) {
		t.Fatalf("réponse : %s", page)
	}
	reply := `<p>Oui.</p><div class="signature"><div>Camille</div><img dfsrc="` + got.Doc + `" src="` + got.Src + `" width="120" height="40" alt="logo"></div>` +
		`<blockquote><p>Pouvez-vous confirmer ?</p></blockquote>`
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"lettre@exemple.fr"}, "objet": {"Re: Lettre"}, "corps": {reply}, "origine": {msg}, "rt": {"r"}})
	if res.StatusCode != http.StatusNoContent || len(st.sent.Images) != 1 || strings.Count(st.sent.HTML, "<img") != 1 || strings.Contains(st.sent.HTML, "logo-julien") {
		t.Errorf("%d : %+v %s", res.StatusCode, st.sent, conv)
	}
}

// Saved with a draft, the image becomes a part of the draft, shown from it when it is reopened.
func TestSignatureImageInDraft(t *testing.T) {
	st := newRecording()
	h := serverWith(t, st)
	_, got := putImage(t, h, "logo.png", imageOf(t, "png", 120, 40))
	res, body := sendForm(t, h, "/ng/redaction/brouillon", url.Values{"objet": {"Brouillon signé"},
		"corps": {`<p>À suivre</p><div class="signature"><img src="` + got.Src + `" dfsrc="` + got.Doc + `" width="120" height="40" alt="logo"></div>`}})
	var out map[string]string
	if res.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &out) != nil {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	_, body = get(t, h, "/ng/nouveau?type=brouillon&m="+out["id"], map[string]string{"HX-Request": "true"})
	if !regexp.MustCompile(`<img[^>]* src="/ng/enligne/`+out["id"]+`/pj/[^/"]+"`).MatchString(body) || strings.Contains(body, "/enligne/doc/f/") {
		t.Errorf("rouvert : %s", body)
	}
}

// The same sizes in English: KB and MB, a decimal point.
func TestWeightSaidInEnglish(t *testing.T) {
	for n, want := range map[int64]string{1: "1 KB", 1025: "2 KB", kb256: "256 KB", 1 << 20: "1.0 MB", 1258291: "1.2 MB", 5 << 20: "5.0 MB"} {
		if got := weightSaid(english, n); got != want {
			t.Errorf("%d : %q, %q attendu", n, got, want)
		}
	}
}

// onTheCore is a source that takes uploads as the core's does: only those of a message being written (the others are not offered yet).
type onTheCore struct{ *recording }

func (s onTheCore) Upload(ctx context.Context, name, kind string, body io.Reader) (string, error) {
	if !mail.IsMessageFile(ctx) {
		return "", mail.ErrNotOffered
	}
	return s.recording.Upload(ctx, name, kind, body)
}

// A data: image pasted in the body goes in the message as a file of it, on a source that takes only the files of a message: it is
// not left aside for want of the mark, which the sending of a message has to put on the uploads it makes.
func TestAPastedImageIsAFileOfTheMessageOnTheCore(t *testing.T) {
	st := onTheCore{newRecording()}
	h := serverWith(t, st)
	data := "data:image/png;base64," + base64.StdEncoding.EncodeToString(imageOf(t, "png", 5, 5))
	res, out := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Photo"},
		"corps": {`<p>Voici</p><img src="` + data + `" alt="">`}})
	if res.StatusCode != http.StatusNoContent || st.sent == nil {
		t.Fatalf("envoi : %d %s", res.StatusCode, out)
	}
	if len(st.sent.Images) != 1 || st.uploads[st.sent.Images[0].Upload].name != "image.png" || !strings.Contains(st.sent.HTML, `src="cid:`+st.sent.Images[0].CID+`"`) {
		t.Errorf("images : %+v — %s", st.sent.Images, st.sent.HTML)
	}
}
