// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"context"
	"errors"
	"html/template"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/microcosm-cc/bluemonday"
	"golang.org/x/net/html/charset"

	"github.com/fluid-ng/modules/front/internal/lecture"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The body shown is the original HTML, not what GetMsg returns: Zimbra's filter (AntiSamy on
// stylesheets, OWASP on inline styles) takes out rem units, class selectors with punctuation,
// opacity, border-radius, and a whole stylesheet if it fails to parse or exceeds 200 KB. That
// breaks newsletters. Two barriers remain:
// 1. an allowlist here (bluemonday): no script, no event handler, no javascript:
// link, no form, styles limited to presentation;
// 2. display in a sandboxed iframe (without allow-scripts), under a CSP that allows
// no script and, by default, no remote image.
//
// Remote images are often used to track reading: they are removed until
// the user has asked for them.
//
// The message's <style> elements are kept, re-read and filtered (stylesheets): many clients
// put in them what is needed to read the mail (p{margin:0}, .MsoNormal{margin:0}), and without them
// each line
// takes the default margins of a paragraph.

// sanitize is the only way to give HTML to a policy: see boundInlineStyles.
func sanitize(policy *bluemonday.Policy, text string) string {
	return policy.Sanitize(lecture.BoundInlineStyles(text))
}

// hasItsSheet says whether the body keeps its own colors. In dark theme, that sheet is
// dimmed: a white page in the middle of the screen dazzles.
func hasItsSheet(rawSource string) bool {
	propre, _ := lecture.Clean(rawSource, false)
	return !lecture.Simple(propre, lecture.Sheets(rawSource, false))
}

// body serves a message's HTML body, for the reading pane's iframe.
func (s *Server) body(w http.ResponseWriter, r *http.Request) {
	m, err := s.store.Message(mail.WithBody(r.Context()), r.PathValue("msg"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	images := r.URL.Query().Get("images") == "1"
	if !images {
		p, err := s.store.ImagePolicy(r.Context())
		images = err == nil && p.Shows(*m)
	}
	s.serveBody(w, r, m, images)
}

// serveBody serves the HTML body of m, the message {msg} of the address or one attached to it, whose
// parts are read from {msg}; images says whether its remote images show. The body of a message read and
// that of a message attached to it go through here alike: same filter, same CSP, same frame.
func (s *Server) serveBody(w http.ResponseWriter, r *http.Request, m *mail.Message, images bool) {
	original := s.originalHTML(r.Context(), r.PathValue("msg"), m)
	propre, sheet := lecture.PaneParts(original, images)
	h := w.Header()
	img := "'self' data:"
	switch {
	case images && s.images != nil:
		// Through the proxy, and nothing else: what the rewriting misses loads nothing.
		proxied := s.proxied(r)
		propre, sheet = proxyBody(propre, proxied), proxyCSS(sheet, proxied)
	case images:
		img += " https: http:"
	}
	// Replaces the interface's CSP: here, no script or connection, only the message's
	// styles, images according to the user's choice; framing allowed on our side.
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src "+img+"; "+
		"font-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'; sandbox allow-popups allow-popups-to-escape-sandbox allow-same-origin")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "private, no-store")
	// These values come from the address and end up in an attribute of the body.
	link := s.prefix + "/d/" + url.PathEscape(r.PathValue("dossier")) + "/m/" + url.PathEscape(r.PathValue("id")) + "/msg/" + url.PathEscape(r.PathValue("msg"))
	found := mail.HighlightOf(strings.TrimSpace(r.URL.Query().Get("r")))
	s.render(w, r, "corps", lecture.BodyView{CSS: template.CSS(sheet), HTML: template.HTML(lecture.ForReading(r.Context(), linkImages(propre, link, m.Inline), found,
		s.detection(lang(r), *m, r.PathValue("dossier"), r.PathValue("id")))),
		Simple: lecture.Simple(propre, sheet), Theme: chosenTheme(r)})
}

// maxOriginalBody bounds what is read of one body. Past it, the filtered version is good enough.
const maxOriginalBody = 8 << 20

// originalHTML reads a message's HTML as it was sent. It falls back on Zimbra's filtered version:
// a mail shown less faithfully is better than no mail.
func (s *Server) originalHTML(ctx context.Context, msg string, m *mail.Message) string {
	if len(m.HTMLParts) == 0 {
		return m.HTML
	}
	bodies := make([]string, len(m.HTMLParts))
	for i, part := range m.HTMLParts {
		body, err := s.readBody(ctx, msg, part)
		if err != nil {
			s.log.Info("original body unavailable", "err", err)
			return m.HTML
		}
		bodies[i] = body
	}
	return strings.Join(bodies, "\n<hr>\n")
}

// readBody reads one HTML part, in UTF-8 whatever it was sent in. The order is the HTML's own, as in a
// browser: the Content-Type, then the document's <meta> in its first kibibyte, then the detection. A part
// whose Content-Type says no charset, or US-ASCII (the default of a MIME text, RFC 2046, 4.1.2), and
// whose first kibibyte has no <meta> charset, that has bytes above 127 and whose bytes form valid UTF-8,
// is read as UTF-8: the browser would take it for windows-1252 and show « gÃ©rer », and US-ASCII is read
// as its superset (valid UTF-8 above 127 is almost never anything else). A part that declares its
// charset, in its header or in its <meta>, is not touched, nor is one that is all 7 bits (a 7-bit text can
// be ISO-2022-JP, said by its <meta>) or invalid UTF-8: it is read as it always was, else as windows-1252.
// Past maxOriginalBody, in bytes or decoded, the part is refused.
func (s *Server) readBody(ctx context.Context, msg, part string) (string, error) {
	p, err := s.store.AttachmentBlob(ctx, msg, part)
	if err != nil {
		return "", err
	}
	defer p.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(p.Body, maxOriginalBody+1))
	if err != nil {
		return "", err
	}
	if len(raw) > maxOriginalBody {
		return "", errors.New("body too large")
	}
	if cs := declaredCharset(p.Type); (cs == "" || cs == "us-ascii" || cs == "ascii") && !metaCharset(raw) && hasHighBit(raw) && utf8.Valid(raw) {
		return string(raw), nil
	}
	ctype := p.Type
	if cs := declaredCharset(ctype); cs == "us-ascii" || cs == "ascii" {
		// US-ASCII says no more than a part with no charset: the <meta> then speaks, as for the shortcut above (htmlindex reads
		// "us-ascii" as windows-1252, which would show « gÃ©rer » for a <meta charset="utf-8"> over UTF-8 bytes).
		ctype = "text/html"
	}
	decoded, err := charset.NewReader(bytes.NewReader(raw), ctype)
	if err != nil {
		return "", err
	}
	body, err := io.ReadAll(io.LimitReader(decoded, maxOriginalBody+1)) // a byte of windows-1252 can take three once decoded
	if err != nil {
		return "", err
	}
	if len(body) > maxOriginalBody {
		return "", errors.New("body too large")
	}
	return string(body), nil
}

// metaCharsetRE finds a charset in a <meta>: <meta charset=…> or <meta http-equiv="Content-Type" content="…; charset=…">.
var metaCharsetRE = regexp.MustCompile(`(?i)<meta[^>]*charset\s*=`)

// metaCharset says whether the first kibibyte of the part (where a browser looks) holds a <meta> that gives a charset.
func metaCharset(raw []byte) bool {
	if len(raw) > 1024 {
		raw = raw[:1024]
	}
	return metaCharsetRE.Match(raw)
}

// hasHighBit says whether a byte is above 127.
func hasHighBit(b []byte) bool {
	for _, c := range b {
		if c >= 0x80 {
			return true
		}
	}
	return false
}

// declaredCharset is the charset a Content-Type says, in lower case; "" when it says none.
func declaredCharset(contentType string) string {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(params["charset"]))
}

var sourceCID = regexp.MustCompile(`src="cid:([^"]+)"`)

// linkImages replaces the body's cid: references, which the browser cannot load, with the address
// of the corresponding part. The others remain, and will load nothing.
func linkImages(propre, link string, inline map[string]string) string {
	return sourceCID.ReplaceAllStringFunc(propre, func(src string) string {
		if part, ok := inline[mail.DecodeCID(sourceCID.FindStringSubmatch(src)[1])]; ok {
			return `src="` + link + "/pj/" + url.PathEscape(part) + `"`
		}
		return src
	})
}

// typesDisplayable: what can open in the browser. Everything else goes to download:
// an attachment is served from the interface's origin, and an HTML or SVG opened as
// is would run its scripts there.
var typesDisplayable = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "application/pdf": true}

// attachment serves an attachment or a body image.
func (s *Server) attachment(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.AttachmentBlob(r.Context(), r.PathValue("msg"), r.PathValue("part"))
	if err != nil {
		s.failure(w, r, err)
		return
	}
	s.serveAttachment(w, r, p)
}
