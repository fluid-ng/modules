// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"html/template"
	"strings"

	"github.com/fluid-ng/modules/front/internal/lecture"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// markText is a plain text paragraph, escaped, h's words in <mark>.
func markText(h mail.Highlight, text string) template.HTML {
	found := h.Find(text)
	if len(found) == 0 {
		return template.HTML(template.HTMLEscapeString(text))
	}
	var b strings.Builder
	last := 0
	for _, f := range found {
		b.WriteString(template.HTMLEscapeString(text[last:f[0]]))
		b.WriteString(`<mark class="` + lecture.ClassFound + `">`)
		b.WriteString(template.HTMLEscapeString(text[f[0]:f[1]]))
		b.WriteString("</mark>")
		last = f[1]
	}
	b.WriteString(template.HTMLEscapeString(text[last:]))
	return template.HTML(b.String())
}
