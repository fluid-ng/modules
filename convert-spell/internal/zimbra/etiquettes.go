// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

// TagNames decodes tn, the names of an item's labels as Zimbra writes them (TagUtil.encodeTags):
// joined by commas, with a comma or a backslash inside a name escaped by a backslash. Names are
// kept as written, never trimmed; empty ones are dropped. A backslash that ends tn escapes
// nothing and is kept: Zimbra never writes one, since a label's name may not hold a backslash.
//
// The webmail shows labels through it, and the MCP gateway too. Neither decides anything on a
// name: the gateway's perimeter goes by the labels' identifiers.
func TagNames(tn string) []string { return namesTags(tn) }
