// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"html/template"
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/fluid-ng/modules/front/internal/lecture"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Classic sends an HTML message wrapped in a <div style> that carries the account's font, size
// and colour (ZmHtmlEditor._getDivContainerPrefix, through ZmComposeView._getEditorContent), and
// dir="rtl" when the account writes right to left. Its recipients thus read it as it was written.
// The front does the same when a message leaves: sent now, after the 10 s, or at a scheduled time.
// A draft is saved without it, and a draft that has it (Classic's, or a scheduled message
// reopened) loses it on reopening, when it is the account's: sent again, it is wrapped only once.

// composeFont is that wrapper's style.
type composeFont struct {
	Family, Size, Color string
	RTL                 bool
}

// classicFont is what Classic writes when the account has no preference (ZmSetting.COMPOSE_FONT_*,
// and the COS defaults of zimbra-attrs.xml).
var classicFont = composeFont{Family: "arial, helvetica, sans-serif", Size: "12pt", Color: "#000000"}

// The preferences are the account's, which it may write in any way: what goes into a style
// attribute is checked, and a value that does not pass is Classic's default.
var (
	fontFamilySafe = regexp.MustCompile(`^[A-Za-z0-9 ,'-]{1,64}$`)
	fontSizeSafe   = regexp.MustCompile(`^[0-9]{1,2}(\.[0-9]{1,2})?(pt|px)$`)
	fontColorSafe  = regexp.MustCompile(`^(#[0-9A-Fa-f]{3}|#[0-9A-Fa-f]{6}|[A-Za-z]{3,20})$`)
)

// fontOf reads the wrapper's style from the account's preferences.
func fontOf(info mail.Info) composeFont {
	f := classicFont
	if v := strings.TrimSpace(info.FontFamily); fontFamilySafe.MatchString(v) {
		f.Family = v
	}
	if v := strings.TrimSpace(info.FontSize); fontSizeSafe.MatchString(v) {
		f.Size = v
	}
	if v := strings.TrimSpace(info.FontColor); fontColorSafe.MatchString(v) {
		f.Color = v
	}
	f.RTL = info.ComposeRTL
	return f
}

// Style is the wrapper's declarations, in Classic's order.
func (f composeFont) Style() string {
	return "font-family: " + f.Family + "; font-size: " + f.Size + "; color: " + f.Color
}

// Sheet: the colour is not a neutral black or dark grey. The composer then shows the text on a
// light sheet, as reading does such a message (hasItsSheet); a neutral one follows the theme.
func (f composeFont) Sheet() bool { return !lecture.ColorNeutral.MatchString("color: " + f.Color) }

// wrap puts an HTML body in the wrapper. An empty body stays empty.
func (f composeFont) wrap(body string) string {
	if strings.TrimSpace(body) == "" {
		return body
	}
	dir := ""
	if f.RTL {
		dir = ` dir="rtl"`
	}
	return `<div style="` + template.HTMLEscapeString(f.Style()) + `"` + dir + `>` + body + `</div>`
}

// dress wraps a message about to leave in the account's font, cleaned as any sent body. Without
// the preferences, Classic's default font.
func (s *Server) dress(ctx context.Context, red *mail.Compose) {
	if red.Plain || strings.TrimSpace(red.HTML) == "" {
		return
	}
	info, err := s.store.Info(ctx)
	if err != nil {
		s.log.Warn("composing font", "err", err)
	}
	red.HTML = sanitize(policySend, fontOf(info).wrap(red.HTML))
}

// unwrap takes the wrapper off a reopened draft when it is the account's own: a single <div> at
// the top, with that style and nothing else. Another font stays, and goes out inside the new
// wrapper, where it still wins.
func (f composeFont) unwrap(body string) string {
	trimmed := strings.TrimSpace(body)
	nodes, err := html.ParseFragment(strings.NewReader(trimmed), &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body})
	if err != nil {
		return body
	}
	var div *html.Node
	for _, n := range nodes {
		switch {
		case n.Type == html.TextNode && strings.TrimSpace(n.Data) == "":
		case n.Type == html.ElementNode && n.DataAtom == atom.Div && div == nil:
			div = n
		default:
			return body
		}
	}
	if div == nil {
		return body
	}
	style, rtl := "", false
	for _, a := range div.Attr {
		switch {
		case a.Key == "style":
			style = a.Val
		case a.Key == "dir" && strings.EqualFold(a.Val, "rtl"):
			rtl = true
		default:
			return body
		}
	}
	if rtl != f.RTL || !sameDeclarations(style, f.Style()) {
		return body
	}
	start := strings.Index(trimmed, ">")
	end := strings.LastIndex(trimmed, "</div>")
	if !strings.HasPrefix(trimmed, "<div") || start < 0 || end < start {
		return body
	}
	return trimmed[start+1 : end]
}

// sameDeclarations compares two styles the way a browser would read them: spaces, case and the
// last semicolon do not count.
func sameDeclarations(a, b string) bool {
	norm := func(s string) string {
		var out []string
		for _, d := range strings.Split(s, ";") {
			name, value, ok := strings.Cut(d, ":")
			if !ok {
				if strings.TrimSpace(d) != "" {
					out = append(out, "?")
				}
				continue
			}
			value = strings.Join(strings.Fields(strings.ReplaceAll(value, ",", ", ")), " ")
			out = append(out, strings.ToLower(strings.TrimSpace(name))+":"+strings.ToLower(strings.ReplaceAll(value, " ,", ",")))
		}
		return strings.Join(out, ";")
	}
	return norm(a) == norm(b)
}
