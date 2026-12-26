// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// slowCerts makes the directory answer for the certificates only when the returned function is
// called, and the pages wait very little for them.
func (h *harness) slowCerts() (release func()) {
	gate := make(chan struct{})
	h.spy.mu.Lock()
	h.spy.certsGate = gate
	h.spy.mu.Unlock()
	h.server.certWait = 10 * time.Millisecond
	done := false
	release = func() {
		if !done {
			done = true
			close(gate)
		}
	}
	h.t.Cleanup(release)
	return release
}

func (h *harness) waitFor(what string, ok func() bool) {
	h.t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			h.t.Fatalf("%s : toujours pas", what)
		}
	}
}

// readingsEnded: no reading of any sign-in is still under way.
func (h *harness) readingsEnded() bool {
	h.server.mu.Lock()
	defer h.server.mu.Unlock()
	for _, se := range h.server.sessions {
		for _, c := range se.certReads {
			if c.ended.IsZero() {
				return false
			}
		}
	}
	return true
}

// The list shows at once while the servers have not answered: no false zero, one reading for each
// server whoever asks, and the fragment brings the certificates and the counts.
func TestCertificatesPageSlow(t *testing.T) {
	h := newHarness(t).inFrench()
	h.signIn("admin@exemple.test")
	release := h.slowCerts()
	for range 2 {
		res, body := h.get("/ngadmin/certificats")
		if res.StatusCode != http.StatusOK || !strings.Contains(body, "Lecture des certificats…") ||
			!strings.Contains(body, `hx-get="/ngadmin/certificats/lecture" hx-trigger="load" hx-swap="outerHTML"`) ||
			!strings.Contains(body, `href="/ngadmin/certificats?wait=1"`) {
			t.Fatalf("en attente : %d %s", res.StatusCode, body)
		}
		for _, no := range []string{"tout est valide", "expirent d", "expiré", "Aucun certificat lu"} {
			if strings.Contains(body, no) {
				t.Errorf("rien n'est lu, et la page dit %q", no)
			}
		}
	}
	h.waitFor("deux lectures", func() bool { return h.certReads() == 2 })
	release()
	_, body := h.get("/ngadmin/certificats/lecture")
	if !strings.Contains(body, `<div id="certificates-list">`) || !strings.Contains(body, "4 expirent d&#39;ici 20 jours") ||
		strings.Contains(body, "hx-get") || strings.Contains(body, "<nav") {
		t.Errorf("le fragment : %s", body)
	}
	if n := h.certReads(); n != 2 {
		t.Errorf("%d lectures pour deux serveurs, deux pages et le fragment", n)
	}
	// Shown, the reading is forgotten: the next page reads again.
	h.server.certWait = 10 * time.Second
	h.get("/ngadmin/certificats")
	if n := h.certReads(); n != 4 {
		t.Errorf("%d lectures : la lecture montrée a été gardée", n)
	}
}

// Without JavaScript, the link asks the page to wait.
func TestCertificatesPageWaits(t *testing.T) {
	h := newHarness(t).inFrench()
	h.signIn("admin@exemple.test")
	release := h.slowCerts()
	got := make(chan string)
	go func() {
		_, body := h.get("/ngadmin/certificats?wait=1")
		got <- body
	}()
	h.waitFor("deux lectures", func() bool { return h.certReads() == 2 })
	release()
	if body := <-got; strings.Contains(body, "Lecture des certificats") || !strings.Contains(body, "4 expirent") {
		t.Errorf("la page n'a pas attendu : %s", body)
	}
}

// The page of the agent shows at once; the banner of « Obtain a certificate » comes only with what
// was read, by the fragment, from the one reading.
func TestLetsEncryptPageSlowCertificates(t *testing.T) {
	h := leHarness(t, &stubACME{})
	h.spy.mu.Lock()
	h.spy.certs = selfSignedCerts()
	h.spy.mu.Unlock()
	release := h.slowCerts()
	for range 2 {
		res, body := h.get(lePage)
		if res.StatusCode != http.StatusOK || !strings.Contains(body, `hx-get="`+lePage+`/certificats"`) ||
			!strings.Contains(body, "Lecture des certificats…") || !strings.Contains(body, `href="`+lePage+`?wait=1"`) ||
			strings.Contains(body, `id="obtenir-un-certificat"`) || strings.Contains(body, "ne nomme aucun certificat") {
			t.Fatalf("en attente : %d %s", res.StatusCode, body)
		}
	}
	h.waitFor("la lecture", func() bool { return h.certReads() == 1 })
	release()
	_, body := h.get(lePage + "/certificats")
	if !strings.Contains(body, `id="obtenir-un-certificat"`) || !strings.Contains(body, `id="en-service"`) ||
		strings.Contains(body, "hx-get") || strings.Contains(body, "<nav") {
		t.Errorf("le fragment : %s", body)
	}
	if n := h.certReads(); n != 1 {
		t.Errorf("%d lectures pour deux pages et le fragment", n)
	}
	// Another server: the page that refuses takes the whole place, not the card.
	res, _ := h.get("/ngadmin/certificats/archive.exemple.test/letsencrypt/certificats")
	if res.StatusCode != http.StatusConflict || res.Header.Get("HX-Retarget") != "body" {
		t.Errorf("autre serveur : %d %q", res.StatusCode, res.Header.Get("HX-Retarget"))
	}
	if res, _ := h.get(lePage + "/certificats"); res.Header.Get("HX-Retarget") != "" {
		t.Error("fragment détourné")
	}
}

// A command that may change the certificate forgets the reading under way, and a reading nobody
// showed does not last.
func TestCertificateReadingForgotten(t *testing.T) {
	h := leHarness(t, &stubACME{command: leCommand})
	release := h.slowCerts()
	h.get(lePage)
	h.waitFor("la lecture", func() bool { return h.certReads() == 1 })
	if res, _ := h.post(lePage+"/autosigne", url.Values{"csrf": {h.csrf(lePage)}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("auto-signé : %d", res.StatusCode)
	}
	h.get(lePage)
	h.waitFor("une lecture neuve après la commande", func() bool { return h.certReads() == 2 })
	release()
	h.waitFor("la fin des lectures", h.readingsEnded)
	h.later(certReadKept + time.Second)
	h.get(lePage + "/certificats")
	if n := h.certReads(); n != 3 {
		t.Errorf("%d lectures : une lecture ancienne a été montrée", n)
	}
}

// The home page does not wait for a slow reading: the notice comes after, from the same one.
func TestSelfSignedNoticeSlow(t *testing.T) {
	h := newHarness(t).inFrench()
	h.server.HostedOn(mainServer)
	h.server.UseACME(&stubACME{})
	h.signIn("admin@exemple.test")
	h.spy.mu.Lock()
	h.spy.certs = selfSignedCerts()
	h.spy.mu.Unlock()
	release := h.slowCerts()
	res, body := h.get("/ngadmin/domaines")
	if res.StatusCode != http.StatusOK || strings.Contains(body, `id="certificat-autosigne"`) ||
		!strings.Contains(body, `hx-get="/ngadmin/certificats/autosigne" hx-trigger="load"`) {
		t.Fatalf("en attente : %d %s", res.StatusCode, body)
	}
	h.waitFor("la lecture", func() bool { return h.certReads() == 1 })
	release()
	_, body = h.get("/ngadmin/certificats/autosigne")
	if !strings.Contains(body, `<p class="aide" id="certificat-autosigne">`) || !strings.Contains(body, `href="`+lePage+`"`) {
		t.Errorf("le fragment : %q", body)
	}
	if _, body := h.get("/ngadmin/domaines"); !strings.Contains(body, `id="certificat-autosigne"`) || strings.Contains(body, "certificats/autosigne") {
		t.Error("le signalement lu n'est pas gardé")
	}
	if n := h.certReads(); n != 1 {
		t.Errorf("%d lectures", n)
	}
}

// The summary before a deployment does not wait either for the certificate it replaces.
func TestCommercialReplacedSlow(t *testing.T) {
	h := newHarness(t).inFrench()
	h.server.HostedOn(mainServer)
	h.signIn("admin@exemple.test")
	page := "/ngadmin/certificats/" + mainServer + "/commercial"
	post := func(path string, f url.Values) (*http.Response, string) {
		f.Set("csrf", h.csrf(page))
		return h.post(path, f)
	}
	if res, _ := post("/ngadmin/certificats/"+mainServer+"/demande", url.Values{"cn": {mainServer}, "noms": {mainServer}, "taille": {"2048"},
		"digest": {"sha256"}, "certain": {"1"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("demande : %d", res.StatusCode)
	}
	chain, err := h.demoDir().DemoChain(admin.WithToken(context.Background(), h.demoToken()), demoServerID(t, h))
	if err != nil {
		t.Fatal(err)
	}
	release := h.slowCerts()
	res, body := post("/ngadmin/certificats/"+mainServer+"/deployer", url.Values{"pem": {chain}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `hx-get="`+page+`/remplace"`) || strings.Contains(body, "Remplace le certificat en service") {
		t.Fatalf("récapitulatif : %d %s", res.StatusCode, body)
	}
	release()
	if _, body := h.get(page + "/remplace"); !strings.Contains(body, "Remplace le certificat en service") {
		t.Errorf("le fragment : %q", body)
	}
}

// A reading of the certificates that fails does not take away the way to « Obtain a certificate »,
// whether the page waited for it or not.
func TestLetsEncryptPageCertificatesUnread(t *testing.T) {
	h := leHarness(t, &stubACME{})
	h.spy.mu.Lock()
	h.spy.certsErr = http.ErrAbortHandler
	h.spy.mu.Unlock()
	const link = `href="` + leStart + `" id="obtenir-lien">Obtenir un certificat</a>`
	res, body := h.get(lePage)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, link) || strings.Contains(body, `id="obtenir-un-certificat"`) {
		t.Errorf("la page : %d %s", res.StatusCode, body)
	}
	release := h.slowCerts()
	h.get(lePage)
	release()
	if _, body := h.get(lePage + "/certificats"); !strings.Contains(body, link) {
		t.Errorf("le fragment : %s", body)
	}
}
