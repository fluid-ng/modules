// SPDX-License-Identifier: AGPL-3.0-or-later

package mcp

import (
	"encoding/base64"
	"net/http"
	"strings"
	"unicode/utf8"
)

// The headers that mirror the body, as the specification spells them. Go's http.Header matches
// names in any case.
const (
	headerMethod  = "Mcp-Method"
	headerVersion = "MCP-Protocol-Version"
	headerName    = "Mcp-Name"
)

// The sentinel that marks a header value encoded in base64, as the specification writes it: case
// matters.
const (
	sentinelPrefix = "=?base64?"
	sentinelSuffix = "?="
)

// checkHeaders compares the headers that mirror the body with it, as the specification's server
// validation asks: so that a proxy routing on a header and this server reading the body never see
// two different requests. Each must be there once, in visible ASCII, and equal its body value;
// Mcp-Name only for a method that names something, decoded first when it is in base64. A message
// names the header, never a value.
func checkHeaders(h http.Header, method, version, name string, named bool) string {
	if msg := mirrors(h, headerMethod, method); msg != "" {
		return msg
	}
	if msg := mirrors(h, headerVersion, version); msg != "" {
		return msg
	}
	return checkName(h, name, named)
}

// checkLegacyHeaders checks the request of an earlier revision. Mcp-Method and Mcp-Name are not
// part of those revisions, so they may be missing; a client may still send them, and then they must
// say what the body says, as in checkHeaders.
func checkLegacyHeaders(h http.Header, method, name string, named bool) string {
	if len(h.Values(headerMethod)) > 0 {
		if msg := mirrors(h, headerMethod, method); msg != "" {
			return msg
		}
	}
	if len(h.Values(headerName)) == 0 {
		return ""
	}
	return checkName(h, name, named)
}

// mirrors checks a header given once, in visible ASCII, against its body value.
func mirrors(h http.Header, key, want string) string {
	v, msg := one(h, key)
	if msg != "" {
		return msg
	}
	if v != want {
		return "Header mismatch: " + key + " does not match the body"
	}
	return ""
}

// checkName checks Mcp-Name: there only for a method that names something, decoded first when it
// is in base64.
func checkName(h http.Header, name string, named bool) string {
	if !named {
		if len(h.Values(headerName)) > 0 {
			return "Header mismatch: " + headerName + " names nothing in this request"
		}
		return ""
	}
	n, msg := one(h, headerName)
	if msg != "" {
		return msg
	}
	decoded, ok := decodeValue(n)
	if !ok {
		return "Header mismatch: " + headerName + " is not a valid base64 value"
	}
	if decoded != name {
		return "Header mismatch: " + headerName + " does not match the body"
	}
	return ""
}

// one reads a header given once, in visible ASCII, space or tab.
func one(h http.Header, key string) (string, string) {
	v := h.Values(key)
	switch {
	case len(v) == 0:
		return "", "Header mismatch: " + key + " is missing"
	case len(v) > 1:
		return "", "Header mismatch: " + key + " is given more than once"
	}
	for i := 0; i < len(v[0]); i++ {
		if c := v[0][i]; c != '\t' && (c < 0x20 || c > 0x7e) {
			return "", "Header mismatch: " + key + " has invalid characters"
		}
	}
	return v[0], ""
}

// decodeValue decodes a value in the sentinel format: standard base64, padded, of UTF-8 text. A
// value without the sentinel is itself.
func decodeValue(v string) (string, bool) {
	if len(v) < len(sentinelPrefix)+len(sentinelSuffix) ||
		!strings.HasPrefix(v, sentinelPrefix) || !strings.HasSuffix(v, sentinelSuffix) {
		return v, true
	}
	b, err := base64.StdEncoding.Strict().DecodeString(v[len(sentinelPrefix) : len(v)-len(sentinelSuffix)])
	if err != nil || !utf8.Valid(b) {
		return "", false
	}
	return string(b), true
}
