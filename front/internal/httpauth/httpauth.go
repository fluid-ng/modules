// SPDX-License-Identifier: AGPL-3.0-or-later

// Package httpauth gives every 401 of a handler the challenge that RFC 9110 (15.5.2) asks of it.
//
// The front and the console know a user by a session cookie, for which no authentication scheme is registered: a 401 was
// sent without a WWW-Authenticate, which the RFC forbids (« MUST send a WWW-Authenticate header field containing at
// least one challenge »). The code stays 401, so that what reads it (the scripts of the pages) is unchanged, and the
// challenge names a scheme of the product's own, auth-scheme being any token (RFC 9110, 11.1): « Session realm="…" ».
package httpauth

import (
	"net/http"
	"strings"
)

// Challenge is the handler that answers like next, and adds WWW-Authenticate: Session realm="<realm>" to each 401 that does
// not carry one of its own. realm is a plain word (a quoted-string of the RFC, without a quote or a backslash in it).
func Challenge(realm string, next http.Handler) http.Handler {
	value := `Session realm="` + strings.NewReplacer(`"`, "", `\`, "").Replace(realm) + `"`
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&challenger{ResponseWriter: w, value: value}, r)
	})
}

// challenger adds the challenge when the status is 401, before it goes out.
type challenger struct {
	http.ResponseWriter
	value string
}

func (c *challenger) WriteHeader(code int) {
	if code == http.StatusUnauthorized && c.Header().Get("WWW-Authenticate") == "" {
		c.Header().Set("WWW-Authenticate", c.value)
	}
	c.ResponseWriter.WriteHeader(code)
}

// Flush lets a handler that streams do so through the wrapper.
func (c *challenger) Flush() { _ = http.NewResponseController(c.ResponseWriter).Flush() }

// Unwrap gives http.ResponseController the writer underneath (hijack, deadlines).
func (c *challenger) Unwrap() http.ResponseWriter { return c.ResponseWriter }
