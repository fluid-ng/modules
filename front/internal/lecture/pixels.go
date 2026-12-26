// SPDX-License-Identifier: AGPL-3.0-or-later

package lecture

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Tracking pixels. A newsletter carries an image nobody sees, whose address names the recipient:
// loading it tells the sender the mail was opened, when, and from where. Remote images are held
// back until the reader asks for them (corps.go), but once shown, the pixel would load with the
// rest. So whatever the reader chose, these remote images go:
// - an <img> drawn at 2 px or less on each side, or at 0 on one, by its style or its attributes; one
// with a class or an id, only at 1 or 2 px (see imageFate);
// - an <img> hidden by its own style (display: none, a maximum width or height of 0) that no
// stylesheet can single out, having neither class nor id: a responsive mail hides its phone
// images that way, with a class that a @media rule shows again;
// - an <img> whose address is the opening counter of a mailing service (openTrackers), and such an
// address in the url() of a style.
// An <img> made invisible where it stands (visibility: hidden, opacity: 0), with neither class nor
// id, loses its address but keeps its place in the layout.
//
// What this does not catch: a pixel without a declared size, served from an address the list does
// not know. Only the image proxy (docs/proxy-images.md) then hides the reader's address, and nothing
// hides the opening itself.

// openTracker is the address of a mailing service's opening counter: a path that names an opening,
// on the service's own hosts, or on any host when the service serves its pixel from its customers'
// own domains and the path alone is distinctive enough not to name an ordinary image.
type openTracker struct {
	host *regexp.Regexp // matched on the host, in lower case; nil: any host
	path *regexp.Regexp // matched on the path and its query, as written; nil: any address of the host
}

func tracker(host, path string) openTracker {
	t := openTracker{}
	if host != "" {
		t.host = regexp.MustCompile(host)
	}
	if path != "" {
		t.path = regexp.MustCompile(path)
	}
	return t
}

// openTrackers is written here, not taken from a third-party list: those that exist target web
// pages, under licences that do not fit or in an ad-blocker's syntax. Each line was checked on the
// service's documentation (the host, the custom domains) and on real pixel tags of public .eml
// files. Never a whole host that also serves the mail's images: *.mjt.lu (tplimg/),
// *.sendgrid.net (cdn.mcauto-images-production), *.cmailNN.com (/ei/), *.hubspotemail.net
// (/hub/), the image. and view. hosts of Salesforce, Klaviyo's CloudFront.
var openTrackers = []openTracker{
	// Mailchimp (*.list-manage.com) and Mandrill (mandrillapp.com, or its customer's tracking
	// domain, documented): /track/open.php?u=…; clicks are /track/click.
	tracker("", `^/track/open\.php\?u=`),
	// Mailjet: <x>.mjt.lu/oo/<token>/<8 hex>/e.gif.
	tracker("", `^/oo/[A-Za-z0-9_-]+/[0-9a-f]{8}/e\.gif$`),
	// SendGrid, on u<n>.ct.sendgrid.net or the customer's link domain (documented): /wf/open?upn=,
	// then /ss/o/u001.…/ho.gif.
	tracker("", `^/wf/open\?upn=`),
	tracker("", `^/ss/o/u001\.[^/]+/[^/]+/[^/]+/ho\.gif$`),
	// Brevo: /tr/op/ (transactional) or /mk/op/ (campaigns), on a host with an « r » label:
	// <x>.r.<xx>.d.sendibt3.com, <x>.r.sp1-brevo.net, or the customer's r.<domain>.
	tracker(`(^|\.)r\.`, `^/(tr|mk)/op/`),
	// HubSpot, on <id>.na1.hubspotlinks.com or the customer's domain: /Cto/<xx>+113/ (marketing),
	// /Cto/<xx>+23284/ (sales), /e3t/Cto/ on a custom domain; clicks are /Ctc/. Then HubSpot Sales'
	// older t.sidekickopen<n>.com/s1t/o/.
	tracker("", `^/(e3t/)?Cto/[A-Za-z0-9_-]{1,4}\+\d+/`),
	tracker(`^t\.sidekickopen\d+\.com$`, `^/s\dt/o/`),
	// Salesforce Marketing Cloud, on cl.exct.net or the customer's click.<domain>: /open.aspx?ffcb10-.
	tracker("", `^/open\.aspx\?ffcb10-`),
	// Klaviyo: ctrk.klclick.com/o/<ULID>.
	tracker(`^ctrk\.klclick\d?\.com$`, `^/o/`),
	// Amazon SES, on <x>.r.<region>.awstrack.me (/I0/) or the customer's redirect domain (/CI0/,
	// documented), followed by the SES message id.
	tracker("", `^/C?I0/01[0-9a-f]{14}-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}-[0-9a-f]{6}/`),
	// Postmark: <x>.pstmrk.it/open?m=….
	tracker(`(^|\.)pstmrk\.it$`, `^/open\?`),
	// SparkPost (spgo.io, or the customer's tracking domain, documented): /q/<22>~~/<…>~/.
	tracker("", `^/q/[A-Za-z0-9_-]{22}~~/[A-Za-z0-9_-]+~/`),
	// MailerLite: <x>.clicks.mlsend.com/td/o/….
	tracker(`\.clicks\.mlsend\d?\.com$`, `^/t[a-z]/o/`),
	// ActiveCampaign: <account>.acemlna.com/lt.php?x=…, the address of its clicks too: only an
	// image is looked at here, never a link.
	tracker(`\.acemln[a-z]\.com$`, `^/lt\.php\?`),
	// Campaign Monitor: <x>.cmail<n>.com/t/<a>-o-<id>-<id>/o.gif.
	tracker("", `^/t/[a-z]{1,2}-o-[a-z]+-[a-z]+/o\.gif$`),
	// Mailgun, always on the customer's tracking domain (email.<domain>): /o/ and its zlib token
	// in base64, which starts eJ; clicks are /c/.
	tracker("", `^/o/eJ[A-Za-z0-9_-]{30,}`),
	// Google Analytics: its email measurement (documented), /collect?…&ea=open; the host serves no image.
	tracker(`^(www\.|ssl\.)?google-analytics\.com$`, `^/collect`),
	// Trackers of sales mail: Mailtrack, Yesware, Streak, Superhuman.
	tracker(`^mailtrack\.io$`, `^/trace/mail/`),
	tracker(`^t\.yesware\.com$`, `^/t/`),
	tracker(`^mailfoogae\.appspot\.com$`, `^/t\?`),
	tracker(`^r\.superhuman\.com$`, ""),
}

// IsOpenTracker says whether a remote image's address is an opening counter.
func IsOpenTracker(raw string) bool {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	target := u.EscapedPath()
	if u.RawQuery != "" {
		target += "?" + u.RawQuery
	}
	for _, t := range openTrackers {
		if (t.host == nil || t.host.MatchString(host)) && (t.path == nil || t.path.MatchString(target)) {
			return true
		}
	}
	return false
}

// Declarations reads a style attribute as the sanitizer writes it back (« name: value; … »), names
// in lower case; the last declaration of a property wins, as in CSS.
func Declarations(style string) map[string]string {
	out := map[string]string{}
	for _, d := range strings.Split(style, ";") {
		name, value, ok := strings.Cut(d, ":")
		if ok {
			out[strings.ToLower(strings.TrimSpace(name))] = strings.ToLower(strings.TrimSpace(value))
		}
	}
	return out
}

// pixelsOf reads a length as drawn on screen, in CSS pixels: a number alone or in px; zero in any
// unit. False for what says nothing of the size (auto, a percentage, em).
func pixelsOf(v string) (float64, bool) {
	v = strings.TrimSpace(strings.ToLower(v))
	number := strings.TrimSuffix(v, "px")
	n, err := strconv.ParseFloat(strings.TrimSpace(number), 64)
	if err == nil {
		return n, n >= 0
	}
	end := strings.IndexFunc(v, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })
	if end > 0 {
		if n, err := strconv.ParseFloat(v[:end], 64); err == nil && n == 0 {
			return 0, true
		}
	}
	return 0, false
}

// side is an image's width or height: its style's when it has one, its attribute's otherwise.
func side(n *html.Node, style map[string]string, name string) (float64, bool) {
	if v, ok := style[name]; ok {
		return pixelsOf(v)
	}
	if v := Attr(n, name); v != "" {
		return pixelsOf(v)
	}
	return 0, false
}

// Fates of an image.
const (
	ImageKept = iota
	ImageGone // the element goes
	ImageBare // the element stays, without its address
)

// ImageFate says what becomes of an <img> of a sanitized body. One with a class or an id goes only
// when drawn at 1 or 2 px on each side: a stylesheet can single it out, and a responsive mail hides
// at a size of 0, or by display: none, the phone's images that a @media rule shows; a pixel drawn,
// no rule would show.
func ImageFate(n *html.Node) int {
	src := strings.ToLower(strings.TrimSpace(Attr(n, "src")))
	if !strings.HasPrefix(src, "http://") && !strings.HasPrefix(src, "https://") && !strings.HasPrefix(src, "//") {
		return ImageKept // in the message (cid:, data:): loading it tells nobody anything
	}
	if IsOpenTracker(Attr(n, "src")) {
		return ImageGone
	}
	style := Declarations(Attr(n, "style"))
	w, wOK := side(n, style, "width")
	h, hOK := side(n, style, "height")
	if Attr(n, "class") != "" || Attr(n, "id") != "" {
		if wOK && hOK && w > 0 && h > 0 && w <= 2 && h <= 2 {
			return ImageGone
		}
		return ImageKept
	}
	if (wOK && w == 0) || (hOK && h == 0) || (wOK && hOK && w <= 2 && h <= 2) {
		return ImageGone
	}
	for _, name := range []string{"max-width", "max-height"} {
		if v, ok := style[name]; ok {
			if m, ok := pixelsOf(v); ok && m == 0 {
				return ImageGone
			}
		}
	}
	switch {
	case style["display"] == "none":
		return ImageGone
	case style["visibility"] == "hidden", style["opacity"] != "" && isZero(style["opacity"]):
		return ImageBare
	}
	return ImageKept
}

// isZero reads an opacity of 0, written 0, 0.0 or 0%.
func isZero(v string) bool {
	n, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(v), "%"), 64)
	return err == nil && n == 0
}

// WithoutTrackerURLs replaces, in CSS, the url() of an opening counter with none: background:
// url(…) no-repeat stays a valid declaration. It also says how many it replaced.
func WithoutTrackerURLs(css string) (string, int) {
	n := 0
	out := CSSURL.ReplaceAllStringFunc(css, func(m string) string {
		if IsOpenTracker(CSSURL.FindStringSubmatch(m)[1]) {
			n++
			return "none"
		}
		return m
	})
	return out, n
}

// WithoutPixels takes the tracking pixels out of a sanitized body, and counts them. A body without
// any comes back as it was, not written again.
func WithoutPixels(propre string) (string, int) {
	if !strings.Contains(propre, "<img") && !strings.Contains(strings.ToLower(propre), "url(") {
		return propre, 0
	}
	body := ParseBody(propre)
	if body == nil {
		return propre, 0
	}
	count := 0
	var gone []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if n.DataAtom == atom.Img {
				switch ImageFate(n) {
				case ImageGone:
					gone = append(gone, n)
					count++
					return
				case ImageBare:
					n.Attr = WithoutAttr(n.Attr, "src")
					count++
				}
			}
			for i, a := range n.Attr {
				if a.Key == "style" {
					if css, k := WithoutTrackerURLs(a.Val); k > 0 {
						n.Attr[i].Val = css
						count += k
					}
				}
			}
		}
		for e := n.FirstChild; e != nil; e = e.NextSibling {
			walk(e)
		}
	}
	walk(body)
	if count == 0 {
		return propre, 0
	}
	for _, n := range gone {
		n.Parent.RemoveChild(n)
	}
	out, err := RenderChildren(body)
	if err != nil {
		return propre, 0
	}
	return out, count
}

// WithoutAttr is attrs without the one named.
func WithoutAttr(attrs []html.Attribute, name string) []html.Attribute {
	out := attrs[:0:0]
	for _, a := range attrs {
		if a.Key != name {
			out = append(out, a)
		}
	}
	return out
}

// RemoteImages is what the reading pane says of a mail's remote images.
type RemoteImages struct {
	Blocked bool // some are held back, tracking pixels apart: the bar offers to show them
	Pixels  int  // the tracking pixels taken out, whether images are shown or not
}
