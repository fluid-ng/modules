// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"html"
	"net/url"
	"regexp"
)

// A body calls its images by cid: references, which never come as the Content-ID is written.
// Zimbra's HTML (GetMsg, html=1) goes through the OWASP encoder, which writes the @ of an
// attribute as &#64;, while the part's Content-ID (ci) keeps it in clear; and a cid: URL may
// percent-encode its characters (RFC 2392). Every comparison goes through DecodeCID.

// cidReference is a cid: reference in HTML, quoted or not, in an attribute or a url() of CSS.
var cidReference = regexp.MustCompile(`(?i)cid:([^"'\s<>)]+)`)

// DecodeCID gives the Content-ID a cid: reference names, as the browser reads it: the HTML
// entities first, then the %XX of the URL.
func DecodeCID(raw string) string {
	s := html.UnescapeString(raw)
	if d, err := url.PathUnescape(s); err == nil {
		s = d
	}
	return s
}

// CalledCIDs gives the Content-IDs an HTML text calls, decoded.
func CalledCIDs(text string) map[string]bool {
	called := map[string]bool{}
	for _, m := range cidReference.FindAllStringSubmatch(text, -1) {
		called[DecodeCID(m[1])] = true
	}
	return called
}
