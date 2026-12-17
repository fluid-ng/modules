// SPDX-License-Identifier: AGPL-3.0-or-later

package garde

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

var (
	actionRE  = regexp.MustCompile(`(?s)\{\{.*?\}\}`)
	litRE     = regexp.MustCompile("\"(?:[^\"\\\\]|\\\\.)*\"|`[^`]*`")
	nameRE    = regexp.MustCompile(`^\{\{[-\s]*(template|block|define)\s+("(?:[^"\\]|\\.)*"|` + "`[^`]*`" + `)`)
	commentRE = regexp.MustCompile(`^\{\{-?\s*/\*`)
)

// plainAttrs are attributes whose value is an identifier, a path or a keyword, not a text.
var plainAttrs = map[string]bool{
	"class": true, "id": true, "href": true, "src": true, "name": true, "type": true, "for": true, "rel": true,
	"action": true, "method": true, "role": true, "target": true, "style": true, "lang": true, "charset": true,
	"http-equiv": true, "autocomplete": true, "accept": true, "pattern": true, "enctype": true, "inputmode": true,
	"srcset": true, "sizes": true, "media": true, "sandbox": true, "loading": true, "dir": true, "tabindex": true,
	"width": true, "height": true, "viewbox": true, "d": true, "fill": true, "stroke": true, "xmlns": true,
	"data-action": true,
}

// textAttrs are the attributes a person reads or hears. Any letter in one that is not given by an action is a
// text nobody translates. value is one too, on an input that shows it.
var textAttrs = map[string]bool{
	"title": true, "placeholder": true, "alt": true, "label": true, "aria-label": true, "aria-description": true,
	"aria-placeholder": true, "aria-roledescription": true, "aria-valuetext": true, "data-texte": true,
	"data-confirme": true, "data-fait": true, "data-titre": true,
}

// templateKeep is the texts of a template that stay as they are in every language: names of products.
var templateKeep = map[string]bool{"Fluid-NG": true, "Zimbra": true, "ZCS-NG": true}

func plainAttr(name string) bool {
	if plainAttrs[name] || strings.HasPrefix(name, "hx-") {
		return true
	}
	return strings.HasPrefix(name, "aria-") && !textAttrs[name]
}

func hasLetter(s string) bool { return strings.ContainsFunc(s, unicode.IsLetter) }

// ScanTemplate is what a template says that no translation reaches. In a template there is no lexicon: any
// text of a node, and any text attribute, that holds a letter outside the actions is untranslated (what an
// action gives, such as {{t "Open"}}, is marked "_" and has none). The other attributes are read by the
// lexicon, the string literals of the actions too, except the name given to template, block and define,
// and the comments.
func ScanTemplate(name string, src []byte) []Hit {
	var hits []Hit
	line := func(off int) int { return 1 + bytes.Count(src[:off], []byte("\n")) }
	for _, loc := range actionRE.FindAllIndex(src, -1) {
		act := src[loc[0]:loc[1]]
		if commentRE.Match(act) {
			continue
		}
		if m := nameRE.FindIndex(act); m != nil {
			act = act[m[1]:]
		}
		for _, lit := range litRE.FindAll(act, -1) {
			s, err := strconv.Unquote(string(lit))
			if err == nil && French(s) {
				hits = append(hits, Hit{File: name, Line: line(loc[0]), Text: s})
			}
		}
	}
	// What is left once the actions are replaced by a mark that keeps their lines.
	plain := actionRE.ReplaceAllFunc(src, func(a []byte) []byte {
		return append([]byte("_"), bytes.Repeat([]byte("\n"), bytes.Count(a, []byte("\n")))...)
	})
	z := html.NewTokenizer(bytes.NewReader(plain))
	ln, skip := 1, false
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		at := ln
		ln += bytes.Count(z.Raw(), []byte("\n"))
		inCode := skip // the body of a script or a style: only the very next token
		skip = false
		switch tt {
		case html.TextToken:
			if inCode {
				continue
			}
			if s := strings.TrimSpace(string(z.Text())); hasLetter(s) && !templateKeep[s] {
				hits = append(hits, Hit{File: name, Line: at, Text: s})
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			tag, more := z.TagName()
			tagName := string(tag)
			skip = tagName == "script" || tagName == "style"
			var keys, vals []string
			for more {
				var k, v []byte
				k, v, more = z.TagAttr()
				keys, vals = append(keys, string(k)), append(vals, string(v))
			}
			kind := ""
			for i, k := range keys {
				if k == "type" {
					kind = vals[i]
				}
			}
			// The value of an input that shows it is a text; on a button, an option or a hidden field it is only
			// what the form sends.
			shown := tagName == "input" && (kind == "" || kind == "text" || kind == "search" || kind == "email" ||
				kind == "tel" || kind == "url" || kind == "number" || kind == "password" || kind == "submit" ||
				kind == "button" || kind == "reset")
			for i, k := range keys {
				v := vals[i]
				switch {
				case k == "value":
					if shown && hasLetter(v) && !templateKeep[v] {
						hits = append(hits, Hit{File: name, Line: at, Text: k + "=" + v})
					}
				case textAttrs[k]:
					if hasLetter(v) && !templateKeep[v] {
						hits = append(hits, Hit{File: name, Line: at, Text: k + "=" + v})
					}
				case !plainAttr(k) && French(v):
					hits = append(hits, Hit{File: name, Line: at, Text: k + "=" + v})
				}
			}
		}
	}
	return hits
}
