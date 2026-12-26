// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// The title of the page of a refusal is the refusal, not the page's own fields printed by a format (« {message %!s(bool=false)} »).
func TestTheTitleOfARefusalIsTheRefusal(t *testing.T) {
	_, h := serverAccount(t)
	byMessage := map[string]string{cookieView: "message"}
	res, body := submit(t, h, http.MethodGet, "/ng/recherche?q="+url.QueryEscape(strings.Repeat("a", maxQuery+1)), byMessage, nil, nil)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("a search too long: code %d, want 400", res.StatusCode)
	}
	m := regexp.MustCompile(`<title>(.*?)</title>`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no title in the page: %.300s", body)
	}
	if strings.Contains(m[1], "%!") || strings.HasPrefix(m[1], "{") {
		t.Errorf("title = %q: the page's fields, printed", m[1])
	}
	if !strings.Contains(m[1], "2000") || !strings.HasSuffix(m[1], " — Fluid-NG") {
		t.Errorf("title = %q, want the refusal then « — Fluid-NG »", m[1])
	}
}
