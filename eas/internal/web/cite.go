package web

import (
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

var (
	classesQuote = []string{"gmail_quote", "gmail_quote_container", "moz-cite-prefix", "OutlookMessageHeader"}
	idsQuote     = []string{"zwchr", "divRplyFwdMsg", "appendonsend"}
	attribution  = regexp.MustCompile(`(?i)(a écrit|wrote)\s*:\s*$`)
	transfer     = regexp.MustCompile(`(?i)(mail transféré|message transféré|forwarded message)`)
)

func attr(n *html.Node, lookupKey string) string {
	for _, a := range n.Attr {
		if a.Key == lookupKey {
			return a.Val
		}
	}
	return ""
}

func textOf(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		if x.Type == html.TextNode {
			b.WriteString(x.Data)
		}
		for e := x.FirstChild; e != nil; e = e.NextSibling {
			walk(e)
		}
	}
	walk(n)
	return strings.TrimSpace(b.String())
}

// isMarker says whether the node opens a quote, from the trace each client leaves there.
func isMarker(n *html.Node) bool {
	for _, c := range strings.Fields(attr(n, "class")) {
		for _, r := range classesQuote {
			if c == r {
				return true
			}
		}
	}
	id := attr(n, "id")
	for _, r := range idsQuote {
		if id == r {
			return true
		}
	}
	return false
}

// lastOfParent: nothing more to read after this node, at its level. A <blockquote> in the middle
// of a
// message is a real quote in the text, not a quoted reply.
func lastOfParent(n *html.Node) bool {
	for s := n.NextSibling; s != nil; s = s.NextSibling {
		if textOf(s) != "" {
			return false
		}
	}
	return true
}

func searchQuote(n *html.Node) *html.Node {
	for e := n.FirstChild; e != nil; e = e.NextSibling {
		if e.Type != html.ElementNode {
			continue
		}
		if isMarker(e) || (e.DataAtom == atom.Blockquote && lastOfParent(e)) {
			return e
		}
		if t := searchQuote(e); t != nil {
			return t
		}
	}
	return nil
}

// withAttribution goes back up to the « Le … a écrit : » line that precedes a <blockquote>.
func withAttribution(n *html.Node) *html.Node {
	for p := n.PrevSibling; p != nil; p = p.PrevSibling {
		t := textOf(p)
		if t == "" {
			continue
		}
		if attribution.MatchString(t) {
			return p
		}
		break
	}
	return n
}

// contentBefore says whether anything is left to read before the quote.
func contentBefore(root, target *html.Node) bool {
	found, plein := false, false
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		if x == target {
			found = true
		}
		if found {
			return
		}
		if (x.Type == html.TextNode && strings.TrimSpace(x.Data) != "") || x.DataAtom == atom.Img {
			plein = true
		}
		for e := x.FirstChild; e != nil && !found; e = e.NextSibling {
			walk(e)
		}
	}
	walk(root)
	return plein
}

// foldQuoted puts the quoted part of an already sanitized HTML message into a <details>, which
// opens without script. A forwarded message or one reduced to its quote stays whole: it is what
// one came to read.
func foldQuoted(propre string) string {
	doc, err := html.Parse(strings.NewReader(propre))
	if err != nil {
		return propre
	}
	var body *html.Node
	var find func(*html.Node)
	find = func(n *html.Node) {
		if n.DataAtom == atom.Body {
			body = n
		}
		for e := n.FirstChild; e != nil && body == nil; e = e.NextSibling {
			find(e)
		}
	}
	find(doc)
	if body == nil {
		return propre
	}
	target := searchQuote(body)
	if target == nil {
		return propre
	}
	target = withAttribution(target)
	var header strings.Builder
	for n := target; n != nil && header.Len() < 300; n = n.NextSibling {
		header.WriteString(textOf(n))
	}
	if !contentBefore(body, target) || transfer.MatchString(header.String()) {
		return propre
	}
	parent := target.Parent
	details := &html.Node{Type: html.ElementNode, Data: "details", DataAtom: atom.Details,
		Attr: []html.Attribute{{Key: "class", Val: "cite"}}}
	summary := &html.Node{Type: html.ElementNode, Data: "summary", DataAtom: atom.Summary}
	summary.AppendChild(&html.Node{Type: html.TextNode, Data: "Texte cité"})
	details.AppendChild(summary)
	parent.InsertBefore(details, target)
	for n := target; n != nil; {
		next := n.NextSibling
		parent.RemoveChild(n)
		details.AppendChild(n)
		n = next
	}
	var b strings.Builder
	for e := body.FirstChild; e != nil; e = e.NextSibling {
		if err := html.Render(&b, e); err != nil {
			return propre
		}
	}
	return b.String()
}
