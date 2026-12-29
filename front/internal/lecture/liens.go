// SPDX-License-Identifier: AGPL-3.0-or-later

package lecture

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

// Misleading links: a link whose text reads as an address, a domain or a URL, but which leads to
// another site. The reading pane marks it (data-ailleurs, with the site it really leads to, and a
// title), and the body's stylesheet shows that site on hover, on keyboard focus, and always on a
// screen without hover. It is a comfort, not a barrier: the browser still opens the link, and a
// mail built for it can cover its own text.
//
// Sites are compared by their registrable domain (publicsuffix): news.exemple.fr and
// www.exemple.fr are one site. Newsletters send their links through their mailing service, which
// counts the clicks then redirects: those services are not taken for another site (trackers),
// otherwise every newsletter would raise the alert and it would no longer mean anything. A
// redirector that names its target in clear, as a mail filter does, is read through
// (unwrapped).

// ailleurs is the attribute that marks a misleading link, with the site it leads to.
const ailleurs = "data-ailleurs"

// addressText is what a link's whole text must be to read as an address: an optional http(s)
// scheme, a host of two labels or more, an optional port, path, query or fragment.
var addressText = regexp.MustCompile(`(?i)^(https?://)?((?:[\p{L}\p{N}](?:[\p{L}\p{N}-]{0,61}[\p{L}\p{N}])?\.)+\p{L}{2,63})(?::\d{1,5})?(?:[/?#]\S*)?$`)

// fileExtensions are top-level domains that are first file names: rapport.zip, README.md. Such a
// text reads as an address only with a scheme or www.
var fileExtensions = []string{"md", "py", "sh", "pl", "rs", "zip", "mov", "ps"}

// trackers are the registrable domains of the click redirects of mailing services: Mailchimp,
// Mailjet, SendGrid, Mandrill, HubSpot, Constant Contact, Campaign Monitor, Amazon SES, Postmark,
// Salesforce Marketing Cloud, Klaviyo, MailerLite, ActiveCampaign, Brevo, SparkPost. Only
// redirects: a service that also hosts its customers' pages would hide a page set up there.
var trackers = []string{
	"list-manage.com", "mjt.lu", "sendgrid.net", "mandrillapp.com", "hubspotlinks.com", "rs6.net",
	"createsend.com", "createsend1.com", "cmail19.com", "cmail20.com", "awstrack.me", "pstmrk.it",
	"exct.net", "klclick.com", "klclick1.com", "klclick2.com", "klclick3.com", "mlsend.com",
	"acemlna.com", "acemlnb.com", "acemlnc.com", "acemlnd.com", "sendibt2.com", "sendibt3.com",
	"sp1-brevo.net", "sparkpostmail.com",
}

// ForReading prepares a sanitized body for the reading pane, in a single parse: misleading links
// marked, quoted part folded, numbers and dates as links (d, which may be nil), the words of the
// search it was opened from marked.
func ForReading(ctx context.Context, propre string, found mail.Highlight, d *Detection) string {
	l := i18n.From(ctx)
	body, flat := BodyOf(propre)
	if body == nil {
		// Too large to read as a tree: the sanitized message as it is, with a word that its links were not checked.
		return "<p><em>" + html.EscapeString(l.T("This message is too large for its misleading links to be marked.")) + "</em></p>" + withoutTitles(propre)
	}
	titled := dropLinkTitles(body)
	marked := MarkMisleading(l, body)
	folded := Fold(ctx, body)
	linked := linkDetected(l, body, d)
	highlighted := MarkFound(body, found)
	// A body read flattened is shown flattened: as it came, it would hide what was marked.
	if !marked && !folded && !linked && !highlighted && !flat && !titled {
		return propre
	}
	out, err := RenderChildren(body)
	if err != nil {
		return propre
	}
	return out
}

// withoutTitles takes the title attribute off every tag of a sanitized message, by its tokens: what a link says of itself is not
// shown when its links are not checked.
func withoutTitles(propre string) string {
	z := html.NewTokenizer(strings.NewReader(propre))
	var b strings.Builder
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			return b.String()
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			b.Write(z.Raw())
			continue
		}
		t := z.Token()
		t.Attr = slices.DeleteFunc(t.Attr, func(a html.Attribute) bool { return a.Key == "title" })
		b.WriteString(t.String())
	}
}

// MarkMisleading marks the misleading links of a sanitized body. It says whether it marked one.
func MarkMisleading(l *i18n.Lang, body *html.Node) bool {
	marked := false
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.DataAtom == atom.A {
			if shown, real, ok := misleadingLink(l, TextOf(n), Attr(n, "href")); ok {
				n.Attr = slices.DeleteFunc(n.Attr, func(a html.Attribute) bool { return a.Key == "title" || a.Key == ailleurs })
				title := l.Tf("This link leads to %s, not to %s.", real, shown)
				if _, _, phone := PhoneMisleading(TextOf(n), Attr(n, "href")); phone {
					title = l.Tf("This link calls %s, not %s.", real, shown)
				}
				n.Attr = append(n.Attr, html.Attribute{Key: ailleurs, Val: real}, html.Attribute{Key: "title", Val: title})
				marked = true
			} else if host, ok := DeceptiveDestination(Attr(n, "href")); ok {
				// The name itself is in punycode, never as the sender wrote it; when it cannot be
				// written without risk it is not said at all.
				value, title := l.T("a name that imitates another site"), l.T("This link leads to a name that imitates another site.")
				if host != "" {
					value, title = host, l.Tf("This link leads to %s, a name that imitates another site.", host)
				}
				n.Attr = slices.DeleteFunc(n.Attr, func(a html.Attribute) bool { return a.Key == "title" || a.Key == ailleurs })
				n.Attr = append(n.Attr, html.Attribute{Key: ailleurs, Val: value}, html.Attribute{Key: "title", Val: title})
				marked = true
			}
		}
		for e := n.FirstChild; e != nil; e = e.NextSibling {
			walk(e)
		}
	}
	walk(body)
	return marked
}

// misleadingLink is misleading for a web link, and for a mail link whose text shows an address
// other than the one it writes to (MailLink): the site it writes to, or, within the same site, the
// address itself when it is a plain one. Any other address comes from the sender and is not
// repeated: "another address".
func misleadingLink(l *i18n.Lang, text, href string) (shown, real string, ok bool) {
	if v := MailLink(text, href); v.Kind != NotMail {
		if v.Kind != MailOther {
			return "", "", false
		}
		real = v.Site
		switch {
		case real != "":
		case v.Plain:
			real = v.Address
		default:
			real = l.T("another address")
		}
		return v.Written, real, true
	}
	if shown, real, ok := PhoneMisleading(text, href); ok {
		return shown, real, true
	}
	return Misleading(text, href)
}

// misleading says whether a link of that text, toward href, leads to another site than its text
// names. It gives both sites.
func misleading(text, href string) (shown, real string, ok bool) {
	host, ok := hostOfText(text)
	if !ok {
		return "", "", false
	}
	target, ok := destination(href)
	if !ok {
		return "", "", false
	}
	shown, real = site(host), site(target)
	if shown == real || slices.Contains(trackers, real) {
		return "", "", false
	}
	return shown, real, true
}

// hostOfText gives the host a link's text names, when the whole text reads as an address. Format
// characters (zero width space, soft hyphen) are taken out first: they cut a name without showing.
func hostOfText(text string) (string, bool) {
	text = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, text)
	text = strings.TrimLeft(strings.TrimSpace(text), "(«<[\"' ")
	text = strings.TrimRight(text, ".,;:!?)»>]\"'… ")
	if strings.Contains(text, "@") {
		return "", false // an e-mail address: it names a mailbox, not a page
	}
	m := addressText.FindStringSubmatch(text)
	if m == nil {
		return "", false
	}
	host := strings.ToLower(m[2])
	tld := host[strings.LastIndexByte(host, '.')+1:]
	if m[1] == "" && !strings.HasPrefix(host, "www.") && slices.Contains(fileExtensions, tld) {
		return "", false
	}
	ascii, err := idna.Lookup.ToASCII(host)
	if err != nil {
		return "", false
	}
	if _, icann := publicsuffix.PublicSuffix(tld); !icann {
		return "", false // not a top-level domain: rapport.pdf, Node.js
	}
	return ascii, true
}

// destination gives the host a link leads to, read through the redirectors that name their target.
func destination(href string) (string, bool) {
	raw, ok := rawDestination(href)
	if !ok {
		return "", false
	}
	host, err := idna.Lookup.ToASCII(raw)
	if err != nil {
		return "", false
	}
	return host, true
}

// rawDestination is destination before the host is put into punycode: lower case, as the link
// writes it.
func rawDestination(href string) (string, bool) {
	for range 4 {
		u, err := url.Parse(strings.TrimSpace(href))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			return "", false
		}
		next, ok := unwrapped(u, href)
		if !ok {
			return strings.ToLower(u.Hostname()), true
		}
		href = next
	}
	return "", false
}

// unwrapped gives the target of a redirector that names it in clear: Microsoft's Safe Links,
// Google's /url, Proofpoint's URL Defense. They lead where they say, after their check.
func unwrapped(u *url.URL, href string) (string, bool) {
	host := strings.ToLower(u.Hostname())
	switch {
	case strings.HasSuffix(host, ".safelinks.protection.outlook.com"):
		return u.Query().Get("url"), u.Query().Get("url") != ""
	case (host == "www.google.com" || host == "google.com") && u.Path == "/url":
		q := u.Query()
		target := q.Get("q")
		if target == "" {
			target = q.Get("url")
		}
		return target, target != ""
	case host == "urldefense.com":
		_, rest, ok := strings.Cut(href, "/v3/__")
		if !ok {
			return "", false
		}
		target, _, ok := strings.Cut(rest, "__;")
		return target, ok
	}
	return "", false
}

// site is a host's registrable domain: what one owner holds. An address without one, an IP,
// stays as is.
func site(host string) string {
	if s, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
		return s
	}
	return host
}
