// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	_ "embed"
	"encoding/base64"
	"net/url"
	"regexp"
	"strings"
	"sync"
)

// What a mail loads. A client that shows remote content (Apple Mail does, by default) loads the
// stylesheets and fonts a mail names: what they hide, this package cannot read. Only the fonts of
// Google are let in: a stylesheet of fonts.googleapis.com, which defines the families its address
// names and nothing else, and a font file of fonts.gstatic.com. A family is read only if it is a
// family of text in a dated list of Google's (googlefonts.txt): a family of display may be made
// not to be read (Redacted, Flow, Libre Barcode), an icon font turns a word into a pictogram. Any
// other address, scheme or host leaves the whole text undecided. A sheet written in its address
// (data:) is read as the others; a font written in the mail (data:, cid:) leaves the text of its
// family undecided. The subset of glyphs that text= asks of Google changes nothing: a glyph left
// out is drawn in the next family, which shows.

// maxImports bounds the sheets a sheet imports in its address, one in another.
const maxImports = 4

// load reads a sheet the document loads, at the depth of its imports: one written in its address
// is read, and leaves the whole text undecided past maxImports or when not read in full; one of
// Google's fonts defines the families it names, whose text is undecided where they are not read;
// any other leaves the whole text undecided.
func (x *extractor) load(href string, depth int, tokens *int) []*sheetRule {
	href = strings.TrimSpace(href)
	if text, ok := dataText(href); ok {
		if depth > maxImports {
			x.blind = true // a sheet not read: what it hides is not known
			return nil
		}
		rules, complete := readSheet(text, tokens)
		if !complete {
			x.blind = true
		}
		return rules
	}
	if families, ok := googleSheet(href); ok {
		for _, f := range families {
			if !textFamilies()[f] {
				x.unread(f)
			}
		}
		return nil
	}
	x.blind = true
	return nil
}

// googleSheet reads the address of a stylesheet of Google's fonts: the families it defines. ok is
// false for any other address, written otherwise than Google writes them, or asking for more than
// fonts (effect= adds classes that style the text). A value holds no "=", nor, but a family's, a
// ";": a server that splits on ";" too reads no other key there.
func googleSheet(href string) (families []string, ok bool) {
	if !googleCSS.MatchString(href) {
		return nil, false
	}
	_, query, _ := strings.Cut(href, "?")
	// The pairs of the query, split on & only: a family's styles hold ; (wght@400;700).
	for pair := range strings.SplitSeq(query, "&") {
		key, v, _ := strings.Cut(pair, "=")
		// In a <style>, &amp; stays as written, and a browser sends the key amp;display: letters of
		// Postmark write it so. Such a key is read as the key it names, of the same list.
		key = strings.TrimPrefix(key, "amp;")
		if strings.Contains(v, "=") || key != "family" && strings.Contains(v, ";") {
			return nil, false
		}
		switch key {
		case "display":
			if !fontDisplays[v] {
				return nil, false
			}
			continue
		case "subset":
			if strings.Trim(v, "abcdefghijklmnopqrstuvwxyz0123456789,-") != "" {
				return nil, false
			}
			continue
		case "text", "":
			continue
		case "family":
		default:
			return nil, false
		}
		v, err := url.QueryUnescape(v)
		if err != nil {
			return nil, false
		}
		for f := range strings.SplitSeq(v, "|") { // css: Roboto|Open+Sans:400; css2: one per family=
			name, _, _ := strings.Cut(f, ":")
			families = append(families, familyName(name))
		}
	}
	return families, true
}

var (
	googleCSS = regexp.MustCompile(`^https://fonts\.googleapis\.com/css2?(\?[A-Za-z0-9_.~%:;,@+&=|*-]*)?$`)
	// A family's folder, then names that start with no dot: no "." nor ".." takes the address to
	// another family's folder.
	googleFont   = regexp.MustCompile(`^https://fonts\.gstatic\.com/s/([a-z0-9]+)(/[A-Za-z0-9_-][A-Za-z0-9_.-]*)+$`)
	fontDisplays = map[string]bool{"auto": true, "block": true, "swap": true, "fallback": true, "optional": true}
)

// dataText is the text of a data: address, of any type: a browser reads it as a stylesheet in a
// mail without doctype.
func dataText(href string) (string, bool) {
	if len(href) < 5 || !strings.EqualFold(href[:5], "data:") {
		return "", false
	}
	head, body, found := strings.Cut(href[5:], ",")
	if !found {
		return "", true
	}
	text, err := url.PathUnescape(body)
	if err != nil {
		text = body
	}
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(head)), ";base64") {
		raw, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(text), ""))
		if err != nil {
			raw, _ = base64.RawStdEncoding.DecodeString(strings.TrimRight(strings.Join(strings.Fields(text), ""), "="))
		}
		text = string(raw)
	}
	return text, true
}

// importOf reads the prelude of an @import: the address, and the conditions it applies under.
func importOf(prelude string) (href, media string) {
	p := strings.TrimSpace(prelude)
	switch {
	case len(p) >= 4 && strings.EqualFold(p[:4], "url("):
		end := strings.IndexByte(p, ')')
		if end < 0 {
			end = len(p) - 1
		}
		href, media = p[4:end], p[min(end+1, len(p)):]
	case p != "" && (p[0] == '"' || p[0] == '\''):
		end := strings.IndexByte(p[1:], p[0])
		if end < 0 {
			end = len(p) - 1
		}
		href, media = p[1:end+1], p[min(end+2, len(p)):]
	default:
		return "", p
	}
	return strings.Trim(strings.TrimSpace(unescape(href)), `"'`), strings.TrimSpace(media)
}

// fontFace reads a @font-face: where its family's letters come from.
func (x *extractor) fontFace(decls []sheetDecl) {
	var family, src string
	for _, d := range decls {
		switch strings.ToLower(strings.TrimSpace(unescape(d.prop))) {
		case "font-family":
			family = familyName(unescape(d.value))
		case "src":
			src = d.value
		}
	}
	if family == "" || src == "" {
		return
	}
	for _, s := range splitList(src) {
		name, arg, ok := source(strings.TrimSpace(s))
		if !ok {
			continue // no font: the next source, or the next family
		}
		arg = strings.Trim(strings.TrimSpace(unescape(arg)), `"'`)
		switch name {
		case "local":
			// A font installed: a text font this package knows, or one that is not read.
			if !knownFaces[familyName(arg)] {
				x.unread(family)
			}
		case "url":
			switch low := strings.ToLower(arg); {
			case strings.HasPrefix(low, "data:"), strings.HasPrefix(low, "cid:"):
				x.unread(family) // written in the mail: not read
			default:
				m := googleFont.FindStringSubmatch(arg)
				switch {
				case m == nil:
					x.blind = true
				case !textSlugs()[m[1]]:
					x.unread(family)
				}
			}
		default:
			x.unread(family)
		}
	}
}

// source reads an entry of src: its function, url or local, and its argument, to its ")" (one in
// quotes aside); a format() may follow.
func source(s string) (name, arg string, ok bool) {
	open := strings.IndexByte(s, '(')
	if open <= 0 {
		return "", "", false
	}
	name, rest := strings.ToLower(strings.TrimSpace(unescape(s[:open]))), s[open+1:]
	quote := byte(0)
	for i := 0; i < len(rest); i++ {
		switch c := rest[i]; {
		case c == '\\':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == ')':
			return name, rest[:i], true
		}
	}
	return name, rest, true
}

// unread notes a family whose letters are not read: its text is undecided.
func (x *extractor) unread(family string) {
	if x.unreadFonts == nil {
		x.unreadFonts = map[string]bool{}
	}
	x.unreadFonts[family] = true
}

// unreadFont says whether a value of font or font-family names a family not read.
func (x *extractor) unreadFont(prop, v string) bool {
	if len(x.unreadFonts) == 0 {
		return false
	}
	if prop == "font" {
		_, _, families, ok := fontShorthand(v, defaultSizes)
		if !ok {
			return false
		}
		v = families
	}
	for _, f := range splitList(v) {
		if x.unreadFonts[familyName(unescape(f))] {
			return true
		}
	}
	return false
}

// familyName writes a family's name as a browser compares them: without quotes, in lower case,
// its spaces as one.
func familyName(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "+", " "))
	s = strings.Trim(s, `"'`)
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// The families of text of Google's fonts, of a dated list, and the names of their folders on
// fonts.gstatic.com.
//
//go:embed googlefonts.txt
var googleFonts string

var (
	textFamilies = sync.OnceValue(func() map[string]bool { return readGoogleFonts(false) })
	textSlugs    = sync.OnceValue(func() map[string]bool { return readGoogleFonts(true) })
)

// readGoogleFonts reads googlefonts.txt: a family by line, a tab, its category; # starts a
// comment. A slug is the name of a family's folder: in lower case, without spaces.
func readGoogleFonts(slugs bool) map[string]bool {
	out := map[string]bool{}
	for line := range strings.SplitSeq(googleFonts, "\n") {
		name, _, _ := strings.Cut(line, "\t")
		if name = familyName(name); name == "" || strings.HasPrefix(name, "#") {
			continue
		}
		if slugs {
			name = strings.ReplaceAll(name, " ", "")
		}
		out[name] = true
	}
	return out
}
