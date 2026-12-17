// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
)

// postRaw sends a form with the headers given, and no other.
func (h *harness) postRaw(c *http.Client, path string, form url.Values, headers map[string]string) int {
	h.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := c.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// The token of a session's forms is the session's: a cookie set by another page of the same host,
// or the token of another session, stands for nothing.
func TestCSRFBoundToSession(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	path := "/ngadmin/comptes/camille.bernard@exemple.test"
	tok := h.csrf(path)
	form := func(tok string) url.Values {
		return url.Values{"csrf": {tok}, "champs": {"nomaffiche"}, "nomaffiche": {"Camille B."}}
	}
	same := map[string]string{"Sec-Fetch-Site": "same-origin"}
	// A cookie tossed by a page of the same host, and the same value in the form.
	tossed := strings.Repeat("A", 43)
	u, _ := url.Parse(h.srv.URL + "/ngadmin/")
	h.client.Jar.SetCookies(u, []*http.Cookie{{Name: cookieCSRF, Value: tossed, Path: "/ngadmin/"}})
	if st := h.postRaw(h.client, path, form(tossed), same); st != http.StatusForbidden {
		t.Errorf("cookie posé par une autre page : %d", st)
	}
	// The token of another session.
	other := &harness{t: t, srv: h.srv, spy: h.spy, audit: h.audit, server: h.server}
	jar, _ := cookiejar.New(nil)
	other.client = &http.Client{Jar: jar, CheckRedirect: h.client.CheckRedirect}
	other.signIn("admin@exemple.test")
	if st := h.postRaw(h.client, path, form(other.csrf(path)), same); st != http.StatusForbidden {
		t.Errorf("jeton d'une autre session : %d", st)
	}
	if st := h.postRaw(h.client, path, form(tok), same); st != http.StatusSeeOther {
		t.Errorf("jeton de la session : %d", st)
	}
}

// Without Fetch Metadata, Origin must name the console's host.
func TestOriginWithoutFetchMetadata(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	path := "/ngadmin/comptes/camille.bernard@exemple.test"
	form := url.Values{"csrf": {h.csrf(path)}, "champs": {"nomaffiche"}, "nomaffiche": {"Camille B."}}
	for _, c := range []struct {
		headers map[string]string
		want    int
	}{
		{map[string]string{}, http.StatusForbidden},
		{map[string]string{"Origin": "https://ailleurs.exemple.test"}, http.StatusForbidden},
		{map[string]string{"Origin": "null"}, http.StatusForbidden},
		{map[string]string{"Sec-Fetch-Site": "same-site"}, http.StatusForbidden},
		{map[string]string{"Origin": h.srv.URL}, http.StatusSeeOther},
		{map[string]string{"Sec-Fetch-Site": "same-origin"}, http.StatusSeeOther},
	} {
		if st := h.postRaw(h.client, path, form, c.headers); st != c.want {
			t.Errorf("%v : %d, attendu %d", c.headers, st, c.want)
		}
	}
}
