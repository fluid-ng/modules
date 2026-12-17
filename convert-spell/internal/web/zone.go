// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// The composer's editing frame (docs/editeur-html.md). The page forbids inline styles, and so
// would not show the colours, sizes and alignments of the text being written; the frame is a
// document of its own, which allows them and nothing else. Nothing runs in it: the page drives it
// (sandbox allow-same-origin, without allow-scripts), and its policy refuses scripts anyway.
//
// It loads nothing but the images the composer shows, from their own path (/enligne/): a
// url() in a quoted style, or in HTML pasted from elsewhere, reaches neither another site nor
// another path of the front. What enters it from the server is cleaned first, as for reading
// (policyCompose, policyDraft), and the body is cleaned again at each draft and each send.

// zonePage is the frame: an editable body, and the default typography, inline since the frame
// loads no stylesheet. The theme follows the page's (data-theme, set by the page).
const zonePage = `<!doctype html>
<html lang="{{lang}}"><head><meta charset="utf-8"><title>Message</title><style>
:root { color-scheme: light; color: #16161B; --lien: #3B5BDB; --trait: #E4E4EA; --cite: #555561; }
@media (prefers-color-scheme: dark) {
  :root:not([data-theme="light"]) { color-scheme: dark; color: #EDEDF1; --lien: #8EA2FF; --trait: #2A2A32; --cite: #B0B0BB; }
}
:root[data-theme="dark"] { color-scheme: dark; color: #EDEDF1; --lien: #8EA2FF; --trait: #2A2A32; --cite: #B0B0BB; }
html, body { margin: 0; background: transparent; }
body { min-height: 100vh; box-sizing: border-box; padding: 0 0 24px; outline: none; overflow-wrap: anywhere;
  font: 15px/1.65 Inter, system-ui, -apple-system, "Segoe UI", sans-serif; }
p { margin: 0 0 12px; }
blockquote:not([style*="border: none"]) { margin: 0 0 0 4px; padding-left: 12px; border-left: 3px solid var(--trait); color: var(--cite); } /* a quote, not an indent */
a { color: var(--lien); }
img { max-width: 100%; height: auto; }
img.r-image-envoi { opacity: .45; } /* on its way to the server: shown, not yet part of the message */
.signature { color: var(--cite); font-size: 14px; border-top: 1px solid var(--trait); padding-top: 12px; margin-top: 12px; }
</style></head>
<body class="zone" contenteditable="true" role="textbox" aria-multiline="true" aria-label="Message" spellcheck="true"></body></html>
`

// hostSafe is what a Host may hold to be written in a policy: a name or an address, and a port.
var hostSafe = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]{1,5})?$|^\[[0-9A-Fa-f:.]+\](:[0-9]{1,5})?$`)

// zonePolicy allows the inline styles of the text, and as images only data: (an image pasted, not
// yet sent) and the composer's own path. A Host that cannot be written allows data: alone.
func (s *Server) zonePolicy(r *http.Request) string {
	images := "data:"
	if hostSafe.MatchString(r.Host) {
		scheme := "http://"
		if onHTTPS(r) {
			scheme = "https://"
		}
		images += " " + scheme + r.Host + s.prefix + "/enligne/"
	}
	return "default-src 'none'; style-src 'unsafe-inline'; img-src " + images + "; font-src 'none'; connect-src 'none'; " +
		"form-action 'none'; base-uri 'none'; frame-ancestors 'self'"
}

func (s *Server) composeZone(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", s.zonePolicy(r))
	h.Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, strings.Replace(zonePage, "{{lang}}", lang(r).Code(), 1))
}

// inlineLink is the address the composer shows a body image of message msg from, but for its
// part: a path of its own, the only one the frame may load.
func (s *Server) inlineLink(msg string) string {
	return s.prefix + "/enligne/" + url.PathEscape(msg)
}
