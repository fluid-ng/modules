// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import "html/template"

// Paths drawn for the project (2 px stroke, 24 grid), rendered inline to inherit the text color.
// Decorative: aria-hidden, the label is carried by the parent element.
var traces = map[string]string{
	"inbox":          `<path d="M22 12h-6l-2 3h-4l-2-3H2"/><path d="M5.5 5h13l3.5 7v6a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2v-6z"/>`,
	"flag":           `<path d="M4 22V4"/><path d="M4 4h13l-2 4 2 4H4"/>`,
	"draft":          `<path d="M14 3H6a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9z"/><path d="M14 3v6h6"/>`,
	"sent":           `<path d="M22 2L11 13"/><path d="M22 2l-7 20-4-9-9-4z"/>`,
	"archive":        `<rect x="3" y="4" width="18" height="5" rx="1"/><path d="M5 9v10a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1V9"/><path d="M10 13h4"/>`,
	"junk":           `<circle cx="12" cy="12" r="9"/><path d="M5.6 5.6l12.8 12.8"/>`,
	"folder":         `<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>`,
	"logout":         `<path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4"/><path d="M16 17l5-5-5-5"/><path d="M21 12H9"/>`,
	"trash":          `<path d="M3 6h18"/><path d="M8 6V4h8v2"/><path d="M6 6l1 14h10l1-14"/>`,
	"search":         `<circle cx="11" cy="11" r="7"/><path d="M20 20l-3.5-3.5"/>`,
	"pen":            `<path d="M12 20h9"/><path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4 12.5-12.5z"/>`,
	"reply":          `<path d="M9 14L4 9l5-5"/><path d="M4 9h10a6 6 0 0 1 6 6v5"/>`,
	"forward":        `<path d="M15 14l5-5-5-5"/><path d="M20 9H10a6 6 0 0 0-6 6v5"/>`,
	"image":          `<rect x="3" y="4" width="18" height="16" rx="2"/><circle cx="9" cy="10" r="2"/><path d="M21 16l-5-5L5 20"/>`,
	"clip":           `<path d="M21.4 11.1l-9.2 9.2a6 6 0 0 1-8.5-8.5l9.2-9.2a4 4 0 0 1 5.7 5.7l-9.2 9.2a2 2 0 0 1-2.8-2.8l8.5-8.5"/>`,
	"tagicon":        `<path d="M20.6 13.4l-7.2 7.2a2 2 0 0 1-2.8 0L3 13V3h10l7.6 7.6a2 2 0 0 1 0 2.8z"/><circle cx="7.5" cy="7.5" r="1.5"/>`,
	"moon":           `<path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8z"/>`,
	"bold":           `<path d="M7 5h6a3.5 3.5 0 0 1 0 7H7z"/><path d="M7 12h7a3.5 3.5 0 0 1 0 7H7z"/>`,
	"italic":         `<path d="M14 5h-4M14 19h-4M14 5l-4 14"/>`,
	"list":           `<path d="M9 6h11M9 12h11M9 18h11"/><circle cx="4.5" cy="6" r="1"/><circle cx="4.5" cy="12" r="1"/><circle cx="4.5" cy="18" r="1"/>`,
	"link":           `<path d="M10 14a4 4 0 0 0 5.7 0l3-3a4 4 0 0 0-5.7-5.7l-1 1"/><path d="M14 10a4 4 0 0 0-5.7 0l-3 3a4 4 0 0 0 5.7 5.7l1-1"/>`,
	"min":            `<path d="M5 12h14"/>`,
	"expand":         `<path d="M15 3h6v6"/><path d="M9 21H3v-6"/><path d="M21 3l-7 7"/><path d="M3 21l7-7"/>`,
	"chevron":        `<path d="M6 9l6 6 6-6"/>`,
	"tri":            `<path d="M3 6h11M3 12h8M3 18h5"/><path d="M18 5v14"/><path d="M15 16l3 3 3-3"/>`,
	"copier":         `<rect x="9" y="9" width="12" height="12" rx="2"/><path d="M5 15H4a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1h10a1 1 0 0 1 1 1v1"/>`,
	"entonnoir":      `<path d="M3 4h18l-7 8v6l-4 2v-8z"/>`,
	"fichiers":       `<rect x="3" y="7" width="18" height="13" rx="2"/><path d="M8 7V5a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"/><path d="M3 13h18"/>`,
	"cadenas":        `<rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V7a4 4 0 0 1 8 0v4"/>`,
	"cadenas-ouvert": `<rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V7a4 4 0 0 1 7.75-1.4"/>`,
	"up":             `<path d="M12 15V3"/><path d="M7 8l5-5 5 5"/><path d="M5 21h14"/>`,
	"plusdossier":    `<path d="M12 5v14M5 12h14"/>`,
	"lu":             `<path d="M4 12l5 5L20 6"/>`,
	"nonlu":          `<rect x="3" y="5" width="18" height="14" rx="2"/><path d="M3 7l9 6 9-6"/>`,
	"menu":           `<path d="M4 6h16M4 12h16M4 18h16"/>`,
	"back":           `<path d="M15 6l-6 6 6 6"/>`,
	"next":           `<path d="M9 6l6 6-6 6"/>`,
	"print":          `<path d="M7 9V3h10v6"/><rect x="3" y="9" width="18" height="8" rx="2"/><path d="M7 14h10v7H7z"/>`,
	"valide":         `<path d="M5 12.5l4.5 4.5L19 7.5"/>`,
	"bouclier":       `<path d="M12 3l7 3v5c0 4.6-2.9 8.2-7 10-4.1-1.8-7-5.4-7-10V6z"/>`,
	"tache":          `<rect x="3" y="3" width="18" height="18" rx="4"/><path d="M8 12.5l2.8 2.8L16 9.5"/>`,
	"cal":            `<rect x="3" y="5" width="18" height="16" rx="2"/><path d="M3 10h18M8 3v4M16 3v4"/>`,
	"user":           `<circle cx="12" cy="8" r="4"/><path d="M4 21a8 8 0 0 1 16 0"/>`,
	"invites":        `<circle cx="9" cy="8" r="3.5"/><path d="M2.5 20a6.5 6.5 0 0 1 13 0"/><path d="M15.5 4.6a3.5 3.5 0 0 1 0 6.8"/><path d="M18 14.2a6.5 6.5 0 0 1 3.5 5.8"/>`,
	"invitation":     `<circle cx="9" cy="8" r="3.5"/><path d="M2.5 20a6.5 6.5 0 0 1 13 0"/><path d="M15.5 12.5l2 2 4-4"/>`,
	"gear":           `<circle cx="12" cy="12" r="3"/><path d="M12 2v3M12 19v3M4.2 4.2l2.1 2.1M17.7 17.7l2.1 2.1M2 12h3M19 12h3M4.2 19.8l2.1-2.1M17.7 6.3l2.1-2.1"/>`,
	"close":          `<path d="M6 6l12 12M18 6L6 18"/>`,
	"plus":           `<circle cx="5" cy="12" r="1"/><circle cx="12" cy="12" r="1"/><circle cx="19" cy="12" r="1"/>`,
	"down":           `<path d="M12 3v12"/><path d="M7 10l5 5 5-5"/><path d="M5 21h14"/>`,

	// The composer's formatting bar.
	"underline":   `<path d="M7 4v7a5 5 0 0 0 10 0V4"/><path d="M5 20h14"/>`,
	"strike":      `<path d="M4 12h16"/><path d="M16.5 6.5A4 4 0 0 0 13 4h-2a3.5 3.5 0 0 0-2 6.4"/><path d="M8 17a4 4 0 0 0 3.5 3h1.5a3.5 3.5 0 0 0 3-4.8"/>`,
	"clearformat": `<path d="M4 7V4h14v3"/><path d="M11 4L8 20"/><path d="M5 20h6"/><path d="M15 14l6 6M21 14l-6 6"/>`,
	"textcolor":   `<path d="M6 16L12 3l6 13"/><path d="M8.3 11h7.4"/><path d="M4 21h16"/>`,
	"highlight":   `<path d="M14.5 4.5l5 5L11 18H6v-5z"/><path d="M11.5 7.5l5 5"/><path d="M3 21h18"/>`,
	"outdent":     `<path d="M21 5H11M21 12H11M21 19H11"/><path d="M7 8l-4 4 4 4"/>`,
	"indent":      `<path d="M21 5H11M21 12H11M21 19H11"/><path d="M3 8l4 4-4 4"/>`,
	"listnum":     `<path d="M10 6h11M10 12h11M10 18h11"/><path d="M4 4h1.5v5"/><path d="M3.5 9h4"/><path d="M3.5 15.5a1.5 1.5 0 0 1 3 .5L3.5 20h3.5"/>`,
	"quote":       `<path d="M4 5v14"/><path d="M9 7h11M9 12h11M9 17h7"/>`,
	"alignleft":   `<path d="M3 5h18M3 10h12M3 15h18M3 20h12"/>`,
	"aligncenter": `<path d="M3 5h18M6 10h12M3 15h18M6 20h12"/>`,
	"alignright":  `<path d="M3 5h18M9 10h12M3 15h18M9 20h12"/>`,
	"justify":     `<path d="M3 5h18M3 10h18M3 15h18M3 20h18"/>`,
	"rule":        `<path d="M4 12h16"/><path d="M4 8v8M20 8v8"/>`,
	"undo":        `<path d="M9 14L4 9l5-5"/><path d="M4 9h11a5 5 0 0 1 0 10h-3"/>`,
	"redo":        `<path d="M15 14l5-5-5-5"/><path d="M20 9H9a5 5 0 0 0 0 10h3"/>`,
	"more":        `<circle cx="5" cy="12" r="1"/><circle cx="12" cy="12" r="1"/><circle cx="19" cy="12" r="1"/>`,
	"table":       `<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M3 10h18M3 15h18M9 4v16M15 4v16"/>`,
	"code":        `<path d="M8 7l-5 5 5 5M16 7l5 5-5 5M14 4l-4 16"/>`,
	"pastetext":   `<rect x="5" y="4" width="14" height="17" rx="2"/><path d="M9 4V3h6v1"/><path d="M9 10h6M12 10v7"/>`,
	"ltr":         `<path d="M10 3v11M14 3v11M16 3H8.5a3.5 3.5 0 0 0 0 7H10"/><path d="M4 19h16M17 16l3 3-3 3"/>`,
	"rtl":         `<path d="M10 3v11M14 3v11M16 3H8.5a3.5 3.5 0 0 0 0 7H10"/><path d="M4 19h16M7 16l-3 3 3 3"/>`,
}

func icon(name string) template.HTML {
	return template.HTML(`<svg class="ico" width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" ` +
		`stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">` + traces[name] + `</svg>`)
}
