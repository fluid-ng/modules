// SPDX-License-Identifier: AGPL-3.0-or-later
package web

import (
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/lecture"
)

// Each <img> of a sanitized body, and whether it stays, goes, or stays without its address.
func TestImageFate(t *testing.T) {
	const src = `src="https://images.exemple.fr/a.gif" `
	for markup, want := range map[string]int{
		`<img ` + src + `width="1" height="1">`:                                              lecture.ImageGone,
		`<img ` + src + `width="2" height="2" alt="">`:                                       lecture.ImageGone,
		`<img ` + src + `width="1px" height="1px">`:                                          lecture.ImageGone,
		`<img ` + src + `style="width:1px;height:1px">`:                                      lecture.ImageGone,
		`<img ` + src + `width="600" height="1" style="width:1px;height:1px">`:               lecture.ImageGone, // the style wins
		`<img ` + src + `width="0">`:                                                         lecture.ImageGone,
		`<img ` + src + `height="0" width="600">`:                                            lecture.ImageGone,
		`<img ` + src + `style="height:0em">`:                                                lecture.ImageGone,
		`<img ` + src + `width="1" height="1" class="pixel">`:                                lecture.ImageGone, // attributes count, class or not
		`<img ` + src + `width="0" height="0" class="w100pc" style="display:block">`:         lecture.ImageKept, // a phone's logo, shown by @media
		`<img ` + src + `width="1" class="pixel">`:                                           lecture.ImageKept,
		`<img ` + src + `width="1" height="1" class="logo" style="width:200px;height:50px">`: lecture.ImageKept, // drawn by its style
		`<img ` + src + `class="p" style="width:1px;height:1px">`:                            lecture.ImageGone,
		`<img src="https://ea.pstmrk.it/open?m=v3_1.abc">`:                                   lecture.ImageGone, // no size: the list
		`<img ` + src + `style="display:none">`:                                              lecture.ImageGone,
		`<img ` + src + `style="DISPLAY: NONE">`:                                             lecture.ImageGone,
		`<img ` + src + `style="max-height:0px">`:                                            lecture.ImageGone,
		`<img ` + src + `style="max-width:0">`:                                               lecture.ImageGone,
		`<img ` + src + `style="visibility:hidden" width="120" height="40">`:                 lecture.ImageBare,
		`<img ` + src + `style="opacity:0">`:                                                 lecture.ImageBare,
		`<img ` + src + `style="opacity:0.0">`:                                               lecture.ImageBare,
		`<img ` + src + `width="3" height="3">`:                                              lecture.ImageKept,
		`<img ` + src + `width="1" height="20">`:                                             lecture.ImageKept, // a rule, one pixel wide
		`<img ` + src + `width="1">`:                                                         lecture.ImageKept, // its height unknown
		`<img ` + src + `width="100%" height="1">`:                                           lecture.ImageKept,
		`<img ` + src + `width="600" height="200">`:                                          lecture.ImageKept,
		`<img ` + src + `style="width:auto;height:auto" width="1" height="1">`:               lecture.ImageKept, // the style says nothing of the size
		`<img ` + src + `style="opacity:0.5">`:                                               lecture.ImageKept,
		`<img ` + src + `style="display:block">`:                                             lecture.ImageKept,
		`<img ` + src + `class="mobile" style="display:none;width:0;max-height:0">`:          lecture.ImageKept, // a @media rule may show it
		`<img ` + src + `id="telephone" style="display:none">`:                               lecture.ImageKept,
		`<img ` + src + `class="cache" style="visibility:hidden">`:                           lecture.ImageKept,
		`<img ` + src + `width="-1" height="-1">`:                                            lecture.ImageKept,
		`<img ` + src + `width="abc" height="1">`:                                            lecture.ImageKept,
		`<img src="cid:logo@exemple" width="1" height="1">`:                                  lecture.ImageKept, // in the message
		`<img src="data:image/gif;base64,R0lGODlhAQABAAAAACw=" width="1" height="1">`:        lecture.ImageKept,
		`<img src="//images.exemple.fr/a.gif" width="1" height="1">`:                         lecture.ImageGone,
	} {
		body := lecture.ParseBody(markup)
		var img = body.FirstChild
		for img != nil && img.Data != "img" {
			img = img.FirstChild
		}
		if img == nil {
			t.Fatalf("%s : pas d'image", markup)
		}
		if got := lecture.ImageFate(img); got != want {
			t.Errorf("%s : %d, %d attendu", markup, got, want)
		}
	}
}

// The pixels go even when images are shown, and only they do; a body without any is not written
// again.
func TestWithoutPixels(t *testing.T) {
	raw := `<p>Bonjour <img src="https://images.exemple.fr/bandeau.jpg" width="560" alt="Bandeau"></p>` +
		`<img src="https://lettre.exemple.fr/o/1.gif" width="1" height="1" alt="">` +
		`<p><img src="https://lettre.exemple.fr/o/2.gif" style="display:none"><img src="https://lettre.exemple.fr/o/3.gif" style="visibility:hidden" width="40" height="10">fin</p>`
	propre, im := lecture.Clean(raw, true)
	if strings.Contains(propre, "/o/1.gif") || strings.Contains(propre, "/o/2.gif") || strings.Contains(propre, "/o/3.gif") ||
		!strings.Contains(propre, "bandeau.jpg") || !strings.Contains(propre, `width="40"`) || im.Pixels != 3 || im.Blocked {
		t.Errorf("%+v : %s", im, propre)
	}
	plain := `<p>Bonjour <img src="https://images.exemple.fr/bandeau.jpg" width="560" alt="Bandeau"> <br/></p>`
	sanitized := lecture.PolicyWithImages.Sanitize(plain)
	if out, n := lecture.WithoutPixels(sanitized); out != sanitized || n != 0 {
		t.Errorf("sans pixel, le corps change : %d %q", n, out)
	}
}

// The bar offers images only when something beyond the pixels is held back; the count says the
// pixels whether or not.
func TestRemoteImagesBar(t *testing.T) {
	pixel := `<img src="https://lettre.exemple.fr/o/1.gif" width="1" height="1">`
	for _, c := range []struct {
		raw     string
		blocked bool
		pixels  int
	}{
		{`<p>Texte seul</p>`, false, 0},
		{`<p><img src="cid:logo@exemple"></p>`, false, 0},
		{`<p><img src="https://images.exemple.fr/a.jpg" width="300"></p>`, true, 0},
		{`<p>Texte</p>` + pixel, false, 1},
		{`<p>Texte</p>` + pixel + pixel, false, 2},
		{`<p><img src="https://images.exemple.fr/a.jpg" width="300"></p>` + pixel, true, 1},
		{`<p style="background:url(https://images.exemple.fr/fond.png)">x</p>` + pixel, true, 1},
	} {
		if _, im := lecture.Clean(c.raw, false); im.Blocked != c.blocked || im.Pixels != c.pixels {
			t.Errorf("%s : %+v, attendu bloquées %v, pixels %d", c.raw, im, c.blocked, c.pixels)
		}
	}
	if french.Nf(1, "%d tracking pixel removed", "%d tracking pixels removed") != "1 pixel de suivi retiré" || french.Nf(2, "%d tracking pixel removed", "%d tracking pixels removed") != "2 pixels de suivi retirés" {
		t.Error("accord du nombre")
	}
}

// The newsletter of the demo: its bar stays for its banner, the line tells its pixel, and the body
// shown with images, through the proxy or not, never names the pixel.
func TestNewsletterPixel(t *testing.T) {
	h := server(t)
	_, page := get(t, h, "/ng/d/2/m/7", nil)
	if !strings.Contains(page, "Afficher les images") || !strings.Contains(page, `<p class="discret msg-pixels"`) || !strings.Contains(page, ">1 pixel de suivi retiré</p>") {
		t.Errorf("volet de lecture : %.3000q", page[max(0, strings.Index(page, "bandeau")-200):])
	}
	_, body := get(t, h, "/ng/d/2/m/7/msg/7/corps?images=1", nil)
	if strings.Contains(body, "lettre.exemple.fr") || !strings.Contains(body, "images.exemple.fr/bandeau.jpg") {
		t.Errorf("corps avec images : %s", body)
	}
	s, err := New(demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.images = loopbackProxy(t, nil)
	_, body = get(t, s.Handler(), "/ng/d/2/m/7/msg/7/corps?images=1", nil)
	if strings.Contains(body, "lettre.exemple.fr") || strings.Count(body, `src="/ng/image/`) != 1 {
		t.Errorf("corps par le proxy : le pixel ne doit pas même passer par lui : %s", body)
	}
}

// The opening counters of the list, in the shapes of real pixels, every token and customer domain
// made up here; and, beside them, what the same services serve that is not one: their images, their
// clicks.
func TestOpenTrackers(t *testing.T) {
	counters := []string{
		"https://lettre.us5.list-manage.com/track/open.php?u=0a1b2c3d4e&id=5f6a7b8c9d&e=0e1f2a3b4c",
		"https://mandrillapp.com/track/open.php?u=12345678&id=00112233445566778899aabbccddeeff",
		"https://suivi.exemple.fr/track/open.php?u=12345678&id=00112233",
		"https://abcde.mjt.lu/oo/AAAAbbbbCCCCddddEEEE/0a1b2c3d/e.gif",
		"https://u1234.ct.sendgrid.net/wf/open?upn=Abc-Def",
		"https://u1234.ct.sendgrid.net/ss/o/u001.AbcDefGhi/450/JklMnoPqr/ho.gif",
		"https://lien.exemple.fr/ss/o/u001.AbcDefGhi/450/JklMnoPqr/ho.gif",
		"https://abcdefg.r.ab.d.sendibt3.com/tr/op/AbcDef",
		"https://ab123.r.sp1-brevo.net/mk/op/sh/AbcDef/GhiJkl",
		"https://r.lettre.exemple.fr/mk/op/sh/AbcDef/GhiJkl",
		"https://abc12.na1.hubspotlinks.com/Cto/AB+113/abcDE01/AbcDef",
		"https://lettre.exemple.fr/e3t/Cto/A1+113/abcDE01/AbcDef",
		"https://t.sidekickopen12.com/Cto/1A+23284/abc-D01/abc",
		"https://t.sidekickopen12.com/s1t/o/5/AbcDef?si=1&pi=2",
		"http://cl.exct.net/open.aspx?ffcb10-fe0a1b2c3d4e5f-fe6a7b",
		"https://click.exemple.fr/open.aspx?ffcb10-fe0a1b2c3d4e5f&d=12345&bmt=0",
		"https://ctrk.klclick.com/o/01AAAAAAAAAAAAAAAAAAAAAAAA",
		"https://abcdefgh.r.eu-west-1.awstrack.me/I0/0102000000000000-00000000-1111-2222-3333-444444444444-000000/AbcDef=123",
		"https://liens.exemple.fr/CI0/0100000000000000-aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee-000000/AbcDef=123",
		"https://ea.pstmrk.it/open?m=v3_1.AbcDefGhi",
		"https://spgo.io/q/AbcdefghijklmnopqrstuV~~/AAAAAAA~/AbcDef",
		"https://clic.exemple.fr/q/AbcdefghijklmnopqrstuV~~/AAAAAAA~/AbcDef",
		"https://abcdef.clicks.mlsend.com/td/o/eyJhYmMiOiIx?signature=0a1b2c3d",
		"https://boutique.acemlna.com/lt.php?x=AbcDef",
		"https://lettre.cmail20.com/t/t-o-abcdef-ghijkl/o.gif",
		"http://email.mg.exemple.fr/o/eJAbcdefghijklmnopqrstuvwxyz0123456789",
		"https://www.google-analytics.com/collect?v=1&tid=UA-1&t=event&ec=email&ea=open",
		"https://mailtrack.io/trace/mail/0a1b2c3d4e5f.png?u=1",
		"https://t.yesware.com/t/0a1b2c3d/4e5f6a7b/spacer.gif",
		"https://mailfoogae.appspot.com/t?sender=AbcDef&type=zerocontent&guid=1",
		"https://r.superhuman.com/AbcDef.gif",
		"//ea.pstmrk.it/open?m=v3_1.AbcDefGhi",
		"HTTPS://EA.PSTMRK.IT/open?m=v3_1.AbcDefGhi",
	}
	for _, u := range counters {
		if !lecture.IsOpenTracker(u) {
			t.Errorf("compteur d'ouverture manqué : %s", u)
		}
	}
	others := []string{
		"https://abcde.mjt.lu/tplimg/abcde/b/120wx/abcde.png",
		"https://cdn.mcauto-images-production.sendgrid.net/abc/600x172.png",
		"https://i1.cmail20.com/ei/t/AB/CD/logo.png",
		"https://hs-123456.f.hubspotemail.net/hub/123456/hubfs/logo.png",
		"https://image.exemple.fr/lib/0a1b2c3d4e/m/1/logo.gif",
		"https://abcdefghijklmn.cloudfront.net/company/abc/images/def.png",
		"https://mcusercontent.com/0a1b2c3d4e5f/images/0a1b2c3d.png",
		"https://gallery.mailchimp.com/0a1b2c3d4e5f/images/0a1b2c3d.jpg",
		"https://img.email1.exemple.fr/im/sh/AbcDef.png?u=AbcDef",
		"https://lettre.us5.list-manage.com/track/click?u=0a1b2c3d4e&id=5f6a7b8c9d",
		"https://abc12.na1.hubspotlinks.com/Ctc/AB+113/abcDE01/AbcDef",
		"http://email.mg.exemple.fr/c/eJAbcdefghijklmnopqrstuvwxyz0123456789",
		"https://images.exemple.fr/o/logo.png",
		"https://images.exemple.fr/o/eJcourt.png",
		"https://www.exemple.fr/tr/op/visuel.png",
		"https://www.exemple.fr/open?id=1",
		"https://www.exemple.fr/q/abc~~/def~/",
		"https://www.exemple.fr/collect",
		"https://exemple.fr/lt.php?x=1",
		"https://t.yesware.com.exemple.fr/t/spacer.gif",
		"cid:logo@exemple",
		"data:image/gif;base64,R0lGODlhAQABAAAAACw=",
		"ftp://ea.pstmrk.it/open?m=1",
		"/track/open.php?u=1",
		"https://%zz/open?m=1",
	}
	for _, u := range others {
		if lecture.IsOpenTracker(u) {
			t.Errorf("pris pour un compteur d'ouverture : %s", u)
		}
	}
}

// A counter in the url() of a style, inline or in the mail's stylesheet, becomes none; the
// background stays a valid declaration, and the other images of the style remain.
func TestTrackerURLsInStyles(t *testing.T) {
	counter := "https://ea.pstmrk.it/open?m=v3_1.AbcDef"
	raw := `<html><head><style>.fond { background: url(` + counter + `) no-repeat; color: red } .logo { background-image: url(https://images.exemple.fr/logo.png) }</style></head>` +
		`<body><table><tr><td style="background: url('` + counter + `') no-repeat; color: blue">a</td></tr></table><div style="background-image: url(https://images.exemple.fr/fond.png)">b</div></body></html>`
	propre, im := lecture.Clean(raw, true)
	if strings.Contains(propre, "pstmrk") || !strings.Contains(propre, "background: none no-repeat") || !strings.Contains(propre, "images.exemple.fr/fond.png") || im.Pixels != 1 {
		t.Errorf("styles en ligne : %+v %s", im, propre)
	}
	sheet := lecture.Sheets(raw, true)
	if strings.Contains(sheet, "pstmrk") || !strings.Contains(sheet, "none") || !strings.Contains(sheet, "images.exemple.fr/logo.png") {
		t.Errorf("feuille : %s", sheet)
	}
	if out, n := lecture.WithoutTrackerURLs("background: url(https://images.exemple.fr/a.png)"); n != 0 || out != "background: url(https://images.exemple.fr/a.png)" {
		t.Errorf("une image ordinaire : %d %s", n, out)
	}
}

// A mail whose only remote image is a pixel offers nothing to show: no bar, the line alone; one
// with an image beside its pixel keeps the bar.
func TestBarPixelOnly(t *testing.T) {
	account, h := serverAccount(t)
	conv, _, _ := account.AddMessageHTML(`<p>Votre commande est partie.</p><img src="https://suivi.exemple.fr/o/1.gif" width="1" height="1">`)
	_, page := get(t, h, "/ng/d/2/m/"+conv, nil)
	if strings.Contains(page, "Afficher les images") || !strings.Contains(page, ">1 pixel de suivi retiré</p>") {
		t.Errorf("pixel seul : %.2500q", page[max(0, strings.Index(page, "commande")-800):])
	}
	conv, _, _ = account.AddMessageHTML(`<p><img src="https://images.exemple.fr/a.jpg" width="300"></p><img src="https://suivi.exemple.fr/o/2.gif" width="1" height="1">`)
	if _, page = get(t, h, "/ng/d/2/m/"+conv, nil); !strings.Contains(page, "Afficher les images") || !strings.Contains(page, ">1 pixel de suivi retiré</p>") {
		t.Error("image et pixel : la barre et la ligne")
	}
}

// A counter alone in a stylesheet's url() is taken out, and counted in the line.
func TestCounterInStylesheetCounted(t *testing.T) {
	account, h := serverAccount(t)
	conv, _, _ := account.AddMessageHTML(`<html><head><style>.fond { background: url(https://ea.pstmrk.it/open?m=v3_1.AbcDef) no-repeat }</style></head>` +
		`<body><p class="fond">Votre facture.</p></body></html>`)
	_, page := get(t, h, "/ng/d/2/m/"+conv, nil)
	if !strings.Contains(page, ">1 pixel de suivi retiré</p>") {
		t.Errorf("compteur de feuille : %.1500q", page[max(0, strings.Index(page, "facture")-900):])
	}
	conv, _, _ = account.AddMessageHTML(`<HTML><HEAD><STYLE>.fond { background: url(https://ea.pstmrk.it/open?m=v3_1.GhiJkl) no-repeat }</STYLE></HEAD>` +
		`<BODY><P CLASS="fond">Votre relevé.</P></BODY></HTML>`)
	if _, page = get(t, h, "/ng/d/2/m/"+conv, nil); !strings.Contains(page, ">1 pixel de suivi retiré</p>") {
		t.Error("une feuille écrite en capitales")
	}
	if _, n := lecture.SheetsCounted(`<style>.a { background: url(https://images.exemple.fr/a.png) }</style>`, true); n != 0 {
		t.Errorf("une image ordinaire comptée : %d", n)
	}
}
