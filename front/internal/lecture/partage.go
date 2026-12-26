// SPDX-License-Identifier: AGPL-3.0-or-later

// Package lecture is what the reading pane and the text a model reads (internal/modeltext) share of a mail's HTML: the same
// parsing, the same quote folds, the same misleading links, the same reading of stylesheets and its bounds. What changes for the
// pane changes for the model. The pane's server (internal/web) and the extractor import it; it imports neither.
package lecture

import (
	"context"
	_ "embed"
	"html/template"
	"strings"
	"sync"

	"github.com/fluid-ng/modules/front/internal/mail"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// BodyOf parses a mail's HTML and returns its <body>, and whether its tags had to be cut to be read.
func BodyOf(text string) (*html.Node, bool) { return bodyOf(text) }

// QuotedStart is where the quoted part of a body starts, as the reading pane folds it: that node
// and the siblings after it. nil when there is none, or once ctx is done.
func QuotedStart(ctx context.Context, body *html.Node) *html.Node { return quotedStart(ctx, body) }

// QuoteFolds are the folds of a body, as the reading pane makes them: the first node of each, up to the node
// where it ends (nil: through the last sibling). The quotes a reply follows stay open, but for the long ones; the last
// quote folds with what follows it. nil when nothing folds, or once ctx is done.
func QuoteFolds(ctx context.Context, body *html.Node) map[*html.Node]*html.Node {
	return quoteFolds(ctx, body)
}

// Misleading says whether a link of that text, toward href, leads to another site than its text
// names, with both sites.
func Misleading(text, href string) (shown, real string, ok bool) { return misleading(text, href) }

// Destination gives the host a link leads to, read through the redirectors that name their target.
func Destination(href string) (string, bool) { return destination(href) }

// Site is a host's registrable domain.
func Site(host string) string { return site(host) }

// PaneView is how the reading pane's iframe shows a mail's HTML, remote images shown: the pane's own
// stylesheet, then the mail's stylesheet and HTML as the pane filters them. It leaves out what the
// pane adds to help read a mail (a quoted reply folded, a misleading link named, the words of a
// search marked): that shows more, and hides nothing the mail chose.
type PaneView struct {
	Sheet  string // the mail's stylesheet in it
	Simple bool   // the mail imposes no color: it is drawn in the theme
	html   string
}

// Pane filters a mail's HTML as the reading pane does, once for every theme.
func Pane(raw string) PaneView {
	propre, sheet := PaneParts(raw, true)
	return PaneView{Sheet: sheet, Simple: Simple(propre, sheet), html: propre}
}

// Document is the document the iframe receives in a theme, "light" or "dark"; empty if it could
// not be written.
func (v PaneView) Document(theme string) string {
	var b strings.Builder
	err := PaneTemplate().Execute(&b, BodyView{CSS: template.CSS(v.Sheet), HTML: template.HTML(v.html),
		Simple: v.Simple, Theme: theme})
	if err != nil {
		return ""
	}
	return b.String()
}

// corpsHTML is the template of the iframe's document: it calls none of the page's functions, which are the server's. The
// reading pane's server adds it to its own set (CorpsTemplate), so that it is defined once.
//
//go:embed templates/corps.html
var corpsHTML string

// CorpsTemplate is the text of the template « corps », for a set of templates that renders the iframe's document itself.
func CorpsTemplate() string { return corpsHTML }

// PaneTemplate is the template of the iframe's document alone.
var PaneTemplate = sync.OnceValue(func() *template.Template {
	return template.Must(template.New("").Parse(corpsHTML)).Lookup("corps")
})

// KeepsText says whether the reading pane keeps the text an element of that name holds, its tags
// taken out or not. It drops what scripts, styles, titles and frames hold. Asked of the pane's own
// filter, once per name HTML knows; a name it does not know, which a mail may make up by the
// thousand, is asked each time.
func KeepsText(name string) bool {
	if v, ok := keepsText.Load(name); ok {
		return v.(bool)
	}
	const probe = "k7q"
	kept := strings.Contains(PolicyWithImages.Sanitize("<"+name+">"+probe+"</"+name+">"), probe)
	if atom.Lookup([]byte(name)) != 0 {
		keepsText.Store(name, kept)
	}
	return kept
}

var keepsText sync.Map

// LoadsRemote says whether a CSS value loads a remote image: the pane keeps it only when the user
// shows remote images. What loads holds a parenthesis, a colon or a slash.
func LoadsRemote(value string) bool {
	return strings.ContainsAny(value, "(:/") && !loadsAllowed(value, false) && loadsAllowed(value, true)
}

// DeceptiveDestination says whether a link leads to a host whose characters can deceive the eye:
// writings that should not be mixed, letters of another writing that pass for Latin ones, punycode
// that does not decode. It gives the host in punycode, or an empty host when the name cannot be
// written without risk (it is then not repeated).
func DeceptiveDestination(href string) (string, bool) { return deceptiveDestination(href) }

// MarkedLinks says how many links of a message's HTML the reading pane marks as leading elsewhere
// than they say (misleading, mail to another address, name that imitates another site). The
// gateway's text is tested against it: one mail, one judgement.
func MarkedLinks(htmlBody string) int {
	propre, _ := Clean(htmlBody, false)
	return strings.Count(ForReading(context.Background(), propre, mail.Highlight{}, nil), " "+ailleurs+"=")
}
