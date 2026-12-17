// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The line a quote opens with is written in the language of the author, and the script that puts a
// signature of a plain text above the quote finds it in both.
func TestQuoteLineInBothLanguages(t *testing.T) {
	src, err := os.ReadFile("static/redaction.js")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`var quote = v\.search\(/(.*)/\);`).FindSubmatch(src)
	if m == nil {
		t.Fatal("the line that places the signature above the quote is no longer readable in redaction.js")
	}
	// The script's expression, which RE2 reads as it is.
	find := regexp.MustCompile(string(m[1]))
	msg := &mail.Message{From: "Jean", Email: "jean@exemple.fr", Date: time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)}
	for _, l := range []*i18n.Lang{french, english} {
		ctx := i18n.With(t.Context(), l)
		for _, q := range []quoting{{Quoting: mail.Quoting{What: mail.QuoteBody}}, {Quoting: mail.Quoting{What: mail.QuoteBody, Headers: true}, forward: true}} {
			text := "Bonjour\n\n" + q.text(ctx, msg, "")
			if !find.MatchString(text) {
				t.Errorf("%s: the quote line is not found: %q", l.Code(), text)
			}
		}
	}
	got := (quoting{}).text(i18n.With(t.Context(), english), msg, "")
	if !strings.HasPrefix(got, "On 3 November 2026 at 10:00, Jean wrote:") {
		t.Errorf("%q", got)
	}
}
