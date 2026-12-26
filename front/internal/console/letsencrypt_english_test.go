// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// The Let's Encrypt and certificate pages of a browser that asks for English have no French in them: no
// accented letter outside a tag, whatever the page.
func TestLetsEncryptPagesInEnglishHaveNoFrench(t *testing.T) {
	h := leHarness(t, &stubACME{})
	h.accept = "en"
	accented := regexp.MustCompile(`[^<>]*[éèêàùçôîÉ][^<>]*`)
	for _, path := range []string{lePage, leAccount + "?environnement=staging", "/ngadmin/certificats/" + mainServer + "/commercial",
		"/ngadmin/certificats/" + mainServer + "/letsencrypt/retirer"} {
		res, body := h.get(path)
		if res.StatusCode != 200 {
			t.Errorf("%s : %d", path, res.StatusCode)
		}
		for _, m := range accented.FindAllString(body, -1) {
			if s := strings.TrimSpace(m); s != "" {
				t.Errorf("%s says %.100q", path, s)
			}
		}
	}
}

// The summary pages, in English: the controls of the agent, the request of a commercial certificate, its
// confirmation, and the deployment of the signed chain. No accented letter outside a tag.
func TestSummaryPagesInEnglishHaveNoFrench(t *testing.T) {
	h := leHarness(t, &stubACME{summary: leSummary(), command: leCommand})
	h.accept = "en"
	h.server.HostedOn(mainServer)
	h.later(confirmWindow + time.Minute)
	accented := regexp.MustCompile(`[^<>]*[éèêàùçôîÉ][^<>]*`)
	read := func(what string, res *http.Response, body string, status int) {
		t.Helper()
		if res.StatusCode != status {
			t.Errorf("%s : %d, want %d", what, res.StatusCode, status)
		}
		for _, m := range accented.FindAllString(body, -1) {
			if s := strings.TrimSpace(m); s != "" && !demoData(s) {
				t.Errorf("%s says %.100q", what, s)
			}
		}
	}
	page := "/ngadmin/certificats/" + mainServer + "/commercial"
	post := func(path string, f url.Values) (*http.Response, string) {
		f.Set("csrf", h.csrf(page))
		return h.post(path, f)
	}
	res, body := h.post(leControls, url.Values{"csrf": {h.csrf(lePage)}, "environnement": {"production"}, "taille": {"3072"}, "noms": {"a.exemple.test"}})
	read("the controls of the agent", res, body, http.StatusOK)

	form := url.Values{"cn": {mainServer}, "noms": {mainServer + "\nwebmail.exemple.test"}, "o": {"Example"}, "c": {"FR"}, "taille": {"2048"}, "digest": {"sha256"}}
	res, body = post("/ngadmin/certificats/"+mainServer+"/demande", form)
	read("the request summary", res, body, http.StatusOK)
	sure := confirmWith(form, "x-essai", "123456")
	sure.Set("certain", "1")
	asked := confirmWith(form, "", "")
	asked.Del("confirmer")
	asked.Del("motdepasse")
	asked.Del("code")
	asked.Set("certain", "1")
	res, body = post("/ngadmin/certificats/"+mainServer+"/demande", asked)
	read("the request confirmation", res, body, http.StatusOK)
	if res, _ = post("/ngadmin/certificats/"+mainServer+"/demande", sure); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("the request : %d", res.StatusCode)
	}
	chain, err := h.demoDir().DemoChain(admin.WithToken(context.Background(), h.demoToken()), demoServerID(t, h))
	if err != nil {
		t.Fatal(err)
	}
	res, body = post("/ngadmin/certificats/"+mainServer+"/deployer", url.Values{"pem": {chain}})
	read("the deployment summary", res, body, http.StatusOK)
}
