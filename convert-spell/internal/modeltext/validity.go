// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"strconv"
	"strings"
)

// A browser drops a declaration whose value its property does not take, when it reads the sheet:
// it is not in the cascade at all, and a declaration it would have overridden applies. So a
// declaration overrides another here only when its value is one its property surely takes: a
// keyword every property takes, a value filled in elsewhere (a var() that fails makes the property
// unset, it is not dropped), a value one of this package's readers reads (one it does not read is
// undecided, and its text left out), or a value of a property of keywords that its grammar below
// takes. A property of keywords without a grammar here overrides nothing: both declarations stay,
// and the one that hides counts.

// keywordProperties are the properties whose values are read as they are written, not by a reader
// (applied).
var keywordProperties = setOf(
	"display", "visibility", "overflow", "overflow-x", "overflow-y", "overflow-block",
	"overflow-inline", "clip", "mso-hide", "content-visibility", "white-space", "contain",
	"line-clamp", "backface-visibility", "-webkit-text-security", "text-combine-upright",
	"direction", "unicode-bidi", "dir", "mask", "mask-image", "mask-border", "mask-border-source",
	"mix-blend-mode", "background-blend-mode", "background-repeat", "background-size", "background-clip",
	"position", "float", "writing-mode", "overflow-wrap", "word-wrap", "word-break", "text-wrap",
	"text-wrap-mode", "aspect-ratio", "box-sizing", "font-stretch", "font-width", "font-variation-settings",
	"transform-origin", "transform-origin-x", "transform-origin-y", "transform-origin-z", "-webkit-transform-origin-x",
	"-webkit-transform-origin-y", "-webkit-transform-origin-z", "columns", "column-count", "column-width",
	"font-feature-settings", "font-variant",
	"font-variant-alternates", "font-variant-caps", "text-transform", "table-layout",
	"font-variant-east-asian", "font-variant-numeric", "font-variant-ligatures", "font-variant-position",
	"font-language-override", "white-space-collapse", "quotes", "list-style", "list-style-position",
	"content", "flex-direction", "flex-flow", "flex-wrap", "justify-content", "place-content",
	"-webkit-box-pack", "-webkit-box-direction", "-webkit-box-orient", "-webkit-box-align", "align-items",
	"align-content", "align-self", "place-items", "place-self", "justify-items", "justify-self", "hyphens",
	"initial-letter", "-widens", "-replaced", "flex-shrink", "z-index",
	// font-family is read for its letters (glyphs.go), and takes names of any words: its grammar
	// is below too.
	"font-family",
)

func setOf(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

// grammars are the values each property of keywords takes, as CSS writes them: one keyword of a
// set, or a few of a set each written once, vendor forms browsers take included.
var grammars = map[string]func(string) bool{
	"display":               validDisplay,
	"visibility":            oneOf("visible", "hidden", "collapse"),
	"content-visibility":    oneOf("visible", "auto", "hidden"),
	"backface-visibility":   oneOf("visible", "hidden"),
	"-webkit-text-security": oneOf("none", "disc", "circle", "square"),
	"mso-hide":              oneOf("all", "none"),
	"direction":             oneOf("ltr", "rtl"),
	"unicode-bidi": oneOf("normal", "embed", "isolate", "bidi-override", "isolate-override", "plaintext",
		"-webkit-isolate", "-webkit-isolate-override", "-webkit-plaintext", "-moz-isolate", "-moz-isolate-override", "-moz-plaintext"),
	"overflow":        someOf(2, true, "visible", "hidden", "clip", "scroll", "auto", "overlay"),
	"overflow-x":      oneOf("visible", "hidden", "clip", "scroll", "auto", "overlay"),
	"overflow-y":      oneOf("visible", "hidden", "clip", "scroll", "auto", "overlay"),
	"overflow-block":  oneOf("visible", "hidden", "clip", "scroll", "auto"),
	"overflow-inline": oneOf("visible", "hidden", "clip", "scroll", "auto"),
	"position":        oneOf("static", "relative", "absolute", "fixed", "sticky", "-webkit-sticky"),
	"float":           oneOf("left", "right", "none", "inline-start", "inline-end"),
	"writing-mode": oneOf("horizontal-tb", "vertical-rl", "vertical-lr", "sideways-rl", "sideways-lr",
		"lr", "lr-tb", "rl", "rl-tb", "tb", "tb-rl"),
	"white-space": func(v string) bool {
		return oneOf("normal", "pre", "nowrap", "pre-wrap", "break-spaces", "pre-line")(v) ||
			someOf(2, false, "collapse", "preserve", "preserve-breaks", "preserve-spaces", "break-spaces", "wrap", "nowrap")(v)
	},
	"contain": func(v string) bool {
		return oneOf("none", "strict", "content")(v) || someOf(5, false, "size", "inline-size", "layout", "style", "paint")(v)
	},
	"mix-blend-mode": oneOf("normal", "multiply", "screen", "overlay", "darken", "lighten", "color-dodge",
		"color-burn", "hard-light", "soft-light", "difference", "exclusion", "hue", "saturation", "color",
		"luminosity", "plus-darker", "plus-lighter"),
	"z-index":               func(v string) bool { return v == "auto" || integer(v) },
	"font-family":           validFamilies,
	"overflow-wrap":         oneOf("normal", "break-word", "anywhere"),
	"word-wrap":             oneOf("normal", "break-word", "anywhere"),
	"word-break":            oneOf("normal", "break-all", "keep-all", "break-word", "auto-phrase"),
	"text-wrap-mode":        oneOf("wrap", "nowrap"),
	"text-wrap":             someOf(2, false, "wrap", "nowrap", "auto", "balance", "pretty", "stable", "avoid-orphans"),
	"white-space-collapse":  oneOf("collapse", "discard", "preserve", "preserve-breaks", "preserve-spaces", "break-spaces"),
	"hyphens":               oneOf("none", "manual", "auto"),
	"table-layout":          oneOf("auto", "fixed"),
	"box-sizing":            oneOf("content-box", "border-box"),
	"list-style-position":   oneOf("inside", "outside"),
	"flex-direction":        oneOf("row", "row-reverse", "column", "column-reverse"),
	"flex-wrap":             oneOf("nowrap", "wrap", "wrap-reverse"),
	"-webkit-box-direction": oneOf("normal", "reverse"),
	"-webkit-box-orient":    oneOf("horizontal", "vertical", "inline-axis", "block-axis"),
	"dir":                   oneOf("ltr", "rtl", "auto"),
	"text-combine-upright":  oneOf("none", "all"),
	"text-transform": func(v string) bool {
		return v == "none" || someOf(3, false, "capitalize", "uppercase", "lowercase", "full-width", "full-size-kana", "math-auto")(v)
	},
	"line-clamp": func(v string) bool { return v == "none" || integer(v) },
	"flex-shrink": func(v string) bool {
		_, err := strconv.ParseFloat(v, 64)
		return err == nil && !strings.HasPrefix(v, "-")
	},
	"clip": func(v string) bool { return v == "auto" || strings.HasPrefix(v, "rect(") && strings.HasSuffix(v, ")") },
}

// oneOf takes one keyword of the set.
func oneOf(words ...string) func(string) bool {
	set := setOf(words...)
	return func(v string) bool { return set[v] }
}

// someOf takes one to max keywords of the set, each once, or, when again, the same one twice.
func someOf(max int, again bool, words ...string) func(string) bool {
	set := setOf(words...)
	return func(v string) bool {
		ts := strings.Fields(v)
		if len(ts) == 0 || len(ts) > max {
			return false
		}
		seen := map[string]bool{}
		for _, t := range ts {
			if !set[t] || seen[t] && !again {
				return false
			}
			seen[t] = true
		}
		return true
	}
}

func integer(v string) bool {
	_, err := strconv.Atoi(strings.TrimPrefix(v, "+"))
	return err == nil
}

// validDisplay takes one keyword of the legacy and internal values, or one to three of an outer
// type, an inner type and list-item, each once, as CSS Display writes them.
func validDisplay(v string) bool {
	if oneOf("none", "contents", "inline-block", "inline-table", "inline-flex", "inline-grid", "table-row-group",
		"table-header-group", "table-footer-group", "table-row", "table-cell", "table-column-group",
		"table-column", "table-caption", "ruby-base", "ruby-text", "ruby-base-container", "ruby-text-container",
		"-webkit-box", "-webkit-inline-box", "-moz-box", "-moz-inline-box", "-ms-flexbox", "-ms-inline-flexbox",
		"-webkit-flex", "-webkit-inline-flex")(v) {
		return true
	}
	ts := strings.Fields(v)
	if len(ts) == 0 {
		return false
	}
	var outer, inner, item int
	for _, t := range ts {
		switch t {
		case "block", "inline", "run-in":
			outer++
		case "flow", "flow-root", "table", "flex", "grid", "ruby", "math":
			inner++
		case "list-item":
			item++
		default:
			return false
		}
	}
	if outer > 1 || inner > 1 || item > 1 {
		return false
	}
	// list-item goes with a flow inner type, or none.
	return item == 0 || !strings.Contains(" "+v+" ", " table ") && !strings.Contains(" "+v+" ", " flex ") &&
		!strings.Contains(" "+v+" ", " grid ") && !strings.Contains(" "+v+" ", " ruby ") && !strings.Contains(" "+v+" ", " math ")
}

// validFamilies takes a list of families: each a string alone, or one identifier or more. A
// number, an empty family, a stray quote or bracket is not one.
func validFamilies(v string) bool {
	if strings.TrimSpace(v) == "" {
		return false
	}
	for _, f := range splitTopLevel(v) {
		f = strings.TrimSpace(f)
		switch {
		case f == "":
			return false
		case f[0] == '"' || f[0] == '\'':
			if len(f) < 2 || f[len(f)-1] != f[0] || strings.ContainsRune(f[1:len(f)-1], rune(f[0])) {
				return false
			}
		default:
			for _, w := range strings.Fields(f) {
				if !identifier(w) {
					return false
				}
			}
		}
	}
	return true
}

// splitTopLevel cuts a value on its commas outside strings.
func splitTopLevel(v string) []string {
	var out []string
	quote, start := byte(0), 0
	for i := 0; i < len(v); i++ {
		switch c := v[i]; {
		case c == '\\':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == ',':
			out = append(out, v[start:i])
			start = i + 1
		}
	}
	return append(out, v[start:])
}

// identifier says whether a word is a CSS identifier: a letter, an underscore, a non-ASCII
// character or one hyphen first (two make a custom name, also an identifier), then those and digits.
func identifier(w string) bool {
	rest := strings.TrimPrefix(w, "-")
	if strings.HasPrefix(rest, "-") {
		rest = rest[1:]
		return identRest(rest)
	}
	if rest == "" {
		return false
	}
	c := rest[0]
	if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c >= 0x80 || c == '\\') {
		return false
	}
	return identRest(rest)
}

func identRest(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c >= 0x80 || c == '\\') {
			return false
		}
	}
	return true
}

// overrides says whether a declaration can override another in the cascade: its value is one its
// property surely takes, under a name every engine takes.
func overrides(d decl) bool {
	if d.alias {
		return false
	}
	if d.filled || wide(d.value) || !keywordProperties[d.prop] {
		return true
	}
	if g := grammars[d.prop]; g != nil {
		return g(d.value)
	}
	return false
}
