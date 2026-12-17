// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
)

// CSRF protection by double submit: a random token in a SameSite=Lax cookie (a link from another
// site brings it, and no new one replaces the open tabs'; a form posted from there does not),
// copied by htmx into the X-CSRF-Token header (hx-headers on <body>), or by an ordinary
// form in the « csrf » field. Any request that modifies something must present the
// two, identical, and come from the same origin.

const cookieCSRF = "front_csrf"

// tokenCSRF returns the browser's token, and sets one if it has none.
func tokenCSRF(w http.ResponseWriter, r *http.Request) string {
	if c, err := r.Cookie(cookieCSRF); err == nil && len(c.Value) >= 32 {
		return c.Value
	}
	return newCSRF(w, r)
}

func newCSRFRaw() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// newCSRF sets a fresh token (at login: the previous one must no longer be used).
func newCSRF(w http.ResponseWriter, r *http.Request) string {
	t := newCSRFRaw()
	http.SetCookie(w, &http.Cookie{Name: cookieCSRF, Value: t, Path: "/", HttpOnly: true, Secure: onHTTPS(r),
		SameSite: http.SameSiteLaxMode})
	return t
}

// verifyCSRF rejects a modifying request without a valid token or coming from elsewhere.
func verifyCSRF(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return false
	}
	c, err := r.Cookie(cookieCSRF)
	if err != nil || len(c.Value) < 32 {
		return false
	}
	presente := r.Header.Get("X-CSRF-Token")
	if presente == "" {
		presente = r.PostFormValue("csrf")
	}
	return subtle.ConstantTimeCompare([]byte(c.Value), []byte(presente)) == 1
}
