// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"html/template"
	"net/url"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/lecture"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The numbers and dates of a message read become links, as Classic's phone and date zimlets
// (com_zimbra_phone, com_zimbra_date) make them: a number calls through tel:, and through nothing
// else; a date opens, in the agenda, the form of a new event at that date, filled from the mail,
// which saves nothing by itself. Only text is read, once sanitized (clean): no attribute is written
// again, and what a link of the mail says stays as it is.
//
// The cost is bounded: past maxDetectedText bytes of text read, or maxDetected links made, the
// rest of a long mail stays as it came (TestDetectionBounded, BenchmarkDetection).
const (
	maxDetectedText = 256 << 10
	maxDetected     = 200
)

// readMessage is a message of the thread a reading shows, its numbers and dates as links.
func (s *Server) readMessage(l *i18n.Lang, folder, conv, search string, m mail.Message) MessageView {
	v := viewMessage(s.prefix+"/d/"+url.PathEscape(folder)+"/m/"+url.PathEscape(conv), search, m)
	v.detect = s.detection(l, m, folder, conv)
	return v
}

// detection reads a message of conv, in folder: a date opens the form of an event filled from it.
func (s *Server) detection(l *i18n.Lang, m mail.Message, folder, conv string) *lecture.Detection {
	ref := m.Date
	if ref.IsZero() {
		ref = s.now()
	}
	return &lecture.Detection{L: l, Ref: ref, Text: maxDetectedText, Links: maxDetected, Event: func(day, hour string) string {
		q := url.Values{"d": {day}, "fil": {folder}, "conv": {conv}}
		if hour != "" {
			q.Set("debut", day+"T"+hour)
		}
		return s.prefix + "/agenda?" + q.Encode()
	}}
}

// linkText is a plain text paragraph, escaped, its numbers and dates as links and h's words in
// <mark>.
func linkText(d *lecture.Detection, h mail.Highlight, text string) template.HTML {
	found := d.Find(text)
	if len(found) == 0 {
		return markText(h, text)
	}
	var b strings.Builder
	last := 0
	for _, f := range found {
		b.WriteString(string(markText(h, text[last:f.Start])))
		b.WriteString("<a")
		for _, a := range f.Attributes(d.L) {
			b.WriteString(" " + a.Key)
			if a.Val != "" {
				b.WriteString(`="` + template.HTMLEscapeString(a.Val) + `"`)
			}
		}
		b.WriteString(">" + string(markText(h, text[f.Start:f.End])) + "</a>")
		last = f.End
	}
	b.WriteString(string(markText(h, text[last:])))
	return template.HTML(b.String())
}
