// SPDX-License-Identifier: AGPL-3.0-or-later

package lecture

import (
	"slices"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// dropLinkTitles takes the title off every link and off everything inside one: it is a tooltip under the pointer,
// and the sender may write in it any address (a link, its image, a span in it). The address a link leads to is
// shown by the page itself (front.js, the link bar); the front's own title, which says where a misleading link leads
// (markMisleading), is written after.
func dropLinkTitles(body *html.Node) (dropped bool) {
	var walk func(n *html.Node, inLink bool)
	walk = func(n *html.Node, inLink bool) {
		if n.Type == html.ElementNode {
			inLink = inLink || n.DataAtom == atom.A
			if inLink && hasAttr(n, "title") {
				n.Attr = slices.DeleteFunc(n.Attr, func(a html.Attribute) bool { return a.Key == "title" })
				dropped = true
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, inLink)
		}
	}
	walk(body, false)
	return dropped
}
