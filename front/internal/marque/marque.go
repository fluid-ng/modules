// SPDX-License-Identifier: AGPL-3.0-or-later

// Package marque holds the brand of Fluid-NG that the webmail and the console show: the logo, the name,
// and the favicon drawn from the logo.
//
// logo.svg is the whole logo, in one file: replacing it replaces the logo everywhere, in the page and in
// the favicon, and nothing else changes. The pages draw it inline, so the page's stylesheet colors it
// (the .cadre, .vague-a and .vague-b classes); the colors written in the file itself are those it has
// alone, as the favicon. A replacement keeps one root <svg> element, written without an inline style or
// script, and gives its strokes those three classes, or the stylesheets will not color them and the
// favicon will keep its light colors on a dark tab bar. nom.svg is the name, its letters traced from
// Space Grotesk Bold (THIRD_PARTY.md): the interface loads no font for it.
package marque

import (
	"bytes"
	_ "embed"
	"html/template"
	"net/http"
)

//go:embed logo.svg
var logo []byte

//go:embed nom.svg
var nom []byte

// faviconDark is added to the logo, for the favicon only, to keep its dark strokes visible on a dark tab
// bar. The pages do not have it: their stylesheet colors the logo, and their policy refuses an inline style.
const faviconDark = `<style>@media (prefers-color-scheme: dark){.cadre,.vague-b{stroke:#EDEDF1}.vague-a{stroke:#5ED3C3}}</style>`

// favicon is logo.svg with the dark-mode colors of a tab bar, derived from it at each start: the style goes
// right after the opening <svg> tag, whatever the logo draws next.
var favicon = withStyle(logo, faviconDark)

func withStyle(svg []byte, style string) []byte {
	i := bytes.Index(svg, []byte("<svg"))
	if i < 0 {
		return svg
	}
	j := bytes.IndexByte(svg[i:], '>')
	if j < 0 {
		return svg
	}
	j += i + 1
	return append(append(append([]byte{}, svg[:j]...), style...), svg[j:]...)
}

// HTML is what the page header draws: the logo, then the name, which reads « Fluid-NG » to a screen reader.
// The files are embedded in the binary: nothing here comes from a request.
func HTML() template.HTML {
	return template.HTML(`<span class="logo" aria-hidden="true">` + string(bytes.TrimSpace(logo)) +
		`</span><span class="nom" role="img" aria-label="Fluid-NG">` + string(bytes.TrimSpace(nom)) + `</span>`)
}

// ServeFavicon answers with the favicon, an SVG image.
func ServeFavicon(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/svg+xml")
	// Its own policy, over the envelope's: this image holds a style of its own and nothing else is allowed.
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(favicon)
}
